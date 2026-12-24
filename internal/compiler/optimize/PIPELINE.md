# compiler optimizer provenance

The current semantic reference is `sonolus.py@c45300d46ae53f659d71e0108216e39339434463`
(v1.2.5). Its fused Cython optimizer is checked through final EngineData semantics
in `py_current_golden.json`, across all three Go tiers and the allocation limit.
The Go pass organization retains its historical `1040bc0` provenance:

- `MINIMAL_PASSES`: `VisibleConstants`, `FoldVisibleZeros`, `FoldConstantControl`, `RemoveUnreachable`, `CoalesceFlow`, `RemoveNoOps`, `RemoveUnreachable`, `SpillLateZeros`, `AllocateBasic`, and `RenumberBlocks`.
- `FAST_PASSES`: `VisibleConstants`, `FoldVisibleZeros`, `CoalesceFlow`, `RemoveUnreachable`, `SpillLateZeros`, `TryAllocateBasic`, `CoalesceFlow`, and `RenumberBlocks`. Fast never enters SSA.
- `STANDARD_PASSES`: starts with `VisibleConstants` and `FoldVisibleZeros`, then runs the pipeline based on `sonolus/backend/optimize/optimize.py` (SSA construction/destruction, SCCP, DCE, inlining, associative simplification, switch rewriting, LICM, CSE, copy coalescing), finishing with `SpillLateZeros`, liveness `Allocate`, and `RenumberBlocks`. Go additionally runs `ForwardSingleReads` before SSA destruction, and advanced dead-code elimination before copy coalescing: its interference graph includes writes to dead locals, unlike Py's live-set-only copy graph. The existing cleanup after copy coalescing removes newly dead copies.

The Go IR represents CFG edges and Phi arguments explicitly, so CFG passes also update predecessor IDs and split critical Phi edges before SSA destruction. Phi copies preserve simultaneous assignment by saving old destination values used by other copies before any destination is overwritten. Mode-specific memory has already been normalized by the frontend catalog; `NormalizeBlocks` therefore normalizes CFG order rather than coercing Python `BlockPlace` values.

CoalesceFlow merges unique-predecessor successors within loops while preserving
entry and self-edge boundaries and repairing Phi predecessors. Unreachable-code
elimination folds constant control first in every tier. Degenerate branches and
empty switches retain effectful discriminants through a void Execute.
Empty successors reuse an already evaluated pure condition. A unique incoming
branch edge can also resolve logical negation in the successor's first pure
assignment, before any write invalidates the observation. Shared targets, Phi
edges and effectful expressions remain boundaries; numeric values are not
replaced with Boolean values. These rewrites invalidate cached liveness.
Ordinary DCE traces temporary definitions and Phi inputs from observable roots,
so unobserved Phi cycles do not retain their own definitions.

Temporary Memory allocation is owned by this package. Minimal allocates locals sequentially, Fast falls back to conservative liveness reuse when sequential allocation exceeds 4096 slots, and Standard uses deterministic size-first first-fit coloring of the local interference graph. Backend finalization only accepts allocated final-form IR.

Liveness recognizes complete fixed-slot aggregate overwrites within a block.
A partial or dynamic single store also starts a lifetime when every read follows
it in the same block at the identical address, with unchanged index dependencies
and no intervening memory-changing effect. Standalone DebugLog does not invalidate
the index snapshot, but effects inside its arguments still do. Other partial
writes do not kill the old aggregate. Fast retries first-fit on the same graph
only when its cheap placement exceeds 4096 slots, without entering SSA.
Advanced DCE invalidates
the cached interference graph after removing writes. Its backward worklist
propagates demand only through retained instructions, eliminating cross-block
dead chains and unobserved value cycles in one invocation. Normal inlining preserves
loop-invariant computation outside loops and budgets repeated expressions against
temporary Set/Get costs. Immutable SSA copy chains, including Phi inputs, are
resolved before use counting; mutable local and memory snapshots are not aliases.
Inlining expands newly inserted definitions transitively, caches expansions per
callback, and rechecks the budget against the expanded expression. Phi destruction
materializes constant SSA inputs directly on their selected predecessor edges.
`ForwardSingleReads` moves a value that is used once to its use in the same
block, also when it reads memory that can change. Any store except to another
SSA place and any call with effects keeps the value where it was read, so no
alias analysis of memory is needed. The size and depth limits per replacement
are the same as for inlining, see below.
After SSA destruction and flow coalescing, another bounded InlineVars and ADCE
pair removes snapshots whose repeated condition use has just disappeared.

All inlining modes also bound compile-time tree copying before cloning: at most
16384 expression nodes and 256 levels per replacement, and at most
max(16384, four times the input expression count) copied nodes per callback/pass.
Copies inside cached expansions and dynamic address expressions count too.
Definition expansion has a separate 256-level recursion bound. Exhausting a
budget retains temporary reads and definitions; it does not change the pipeline
level or the 4096-slot storage limit. Owned expression trees remain independent.
This resource policy is informed by the bounded tree lowering in sonolus.py
`c45300d` (v1.2.5), not a port of its SSA arena. The historical pass goldens remain
pinned to `1040bc0`; they do not represent checkpoints in the new Cython pipeline.

Native mutable reads (Get, GetPointed, GetShifted and stack getters) carry
EffectRead, not EffectPure. Frontend materializes these calls at their evaluation
point with Pure=false, so inlining, LICM and CSE cannot move or reuse their values
across writes. JS sideEffectFreeFuncs alone does not imply referential transparency.
Random and RandomInteger carry EffectRead for the same reason (sonolus.py Op.Random
is not pure): every call draws again, so they are never shared or hoisted; the
math/rand intrinsics take this effect from the catalog.

To keep NaN, Inf, and signed-zero behavior consistent across all three tiers,
`VisibleConstants` and `FoldVisibleZeros` (`visible.go`) run before any
block-merging pass. They consume frontend marks (`ir.LocalPlace.Variable` on
`ir.Store.Place`, `ir.Jump.Exit`, and `ir.Branch.Kind` distinguishing
`BranchLoop` and `BranchGuard`) and follow the internal visibility rules of
`@sonolus/sonolus.js-compiler@1.8.2` (`37b0eee`) `ir/optimize/propagate` and
`transform`: helper returns with multiple reachable exits, loop returns
(including `range-over-func`), exits preceded by effects or surviving
control flow, short-circuit branches where both sides can execute, and
constant loop conditions stay opaque, while pure-condition `BranchGuard`
checks emitted by `guardWith` are transparent. Only single basic scalar (number or bool) helper returns carry `Jump.Exit`.
Constants in multi-value, struct, or array returns remain visible only when
bound to a variable before reading; reading a scalar directly from an
effectful expression (`h(a).x`, `h(a)[0]`, `*h(a)`, or value-method scalar
results like `Vec2.Dot`) attaches `Jump.Exit` so it can fold `if`/`switch`
tests but not arithmetic. Preceding side-effect-free writes to outer or local variables (read-only
calls such as `Random` and `Get` do not count as effects in JS) are skipped
on demand when dead (read by nothing live, excluding pure-condition
`BranchGuard` reads, while preserving self-updates inside loops) or when
inlined away as read-once after constant folding settles (at most one read
per path before any effect or change to variables used by that variable, at
least one read reached by no other write, and not a self-dependent variable
in a loop), and fixed array indexing `arr[i]` resolves to its element slot
when `i` is a visible or behind-statements constant. Compiler temporaries (such as
`shortcircuit` and helper result slots) carry behind-statements constants
into `if`/`switch` tests, whereas user variables, parameters, named return
targets, composite literal fields/elements, `new(T)`, and `&` address slots do
not. `FoldVisibleZeros` clears all frontend marks via
`clearFrontendMarks` before later passes run. Thereafter `evaluateRuntime`
refuses to fold `-0`, `simplifyAlgebraChanged` does not drop `Add 0`, and
`SpillLateZeros` materializes any zero discovered by later passes inside
`Multiply`/`Add` into a temporary before allocation. Both `PropagateLikeJS`
and `VisibleConstants` enforce potential-based iteration bounds and return
errors if exceeded. Re-verify these visibility rules whenever upgrading the
`sonolus.js-compiler` baseline.

Backend SNode peephole rules follow `sonolus.js-compiler` commit `37b0eee`, `src/snode/optimize`. They run bottom-up after IR finalization and preserve evaluation of eliminated dynamic arithmetic arguments with `Execute`.

The pinned Python optimizer golden and regeneration harness live under
`internal/compiler/testdata/optimize`. The schema v2 neutral JSON CFG fixture is
parsed independently by Go and Python. Default regeneration produces the current
schema v1 final-tree snapshot. Historical regeneration (`-Historical`) produces a schema v4
snapshot containing canonical text and structured CFG at ToSSA, first SCCP
cleanup, second SCCP, FromSSA, Allocate, and the final Standard EngineData tree.

Equivalent private CFG differences are listed by exact case, checkpoint, JSON
pointer, Go value, Python value, and reason in `py_pass_allowlist.json`.
Unknown differences and stale entries both fail. A fixed input matrix executes
both final trees through `internal/simexec` and compares semantic memory and
ordered effects; Temporary Memory remains non-observable.
