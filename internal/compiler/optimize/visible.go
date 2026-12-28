package optimize

import (
	"fmt"
	"math"
	"slices"

	"github.com/WindowsSov8forUs/sonolus-core-go/core/resource"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/catalog"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/ir"
)

// VisibleConstants repeats JS-visible constant propagation while it removes
// non-loop branches or switches, mirroring the step loop of sonolus.js-compiler
// 1.8.5 ir/optimize. Upgrading the JS baseline requires re-checking these rules.
type VisibleConstants struct{}

func (VisibleConstants) Name() string { return "VisibleConstants" }

func (VisibleConstants) Run(context Context, f *ir.Function) error {
	maxSteps := len(f.Blocks) + 2
	for step := 0; step < maxSteps; step++ {
		if err := foldConstantControl(f, true); err != nil {
			return err
		}
		if err := normalizeReachable(f); err != nil {
			return err
		}
		if err := (PropagateLikeJS{}).Run(context, f); err != nil {
			return err
		}
		folds := false
		for _, b := range f.Blocks {
			switch t := b.Terminator.(type) {
			case ir.Branch:
				_, c := t.Condition.(ir.Const)
				folds = folds || c && t.Kind != ir.BranchLoop
			case ir.Switch:
				_, c := t.Value.(ir.Const)
				folds = folds || c
			}
		}
		if !folds {
			return nil
		}
	}
	return fmt.Errorf("VisibleConstants exceeded %d iterations in %s", maxSteps, f.Name)
}

// FoldVisibleZeros mirrors sonolus.js snode/optimize Multiply and Add on
// constants already visible after VisibleConstants, never feeding its own
// result back into an enclosing call. It clears frontend marks when finished.
type FoldVisibleZeros struct{}

func (FoldVisibleZeros) Name() string { return "FoldVisibleZeros" }

func (FoldVisibleZeros) Run(_ Context, f *ir.Function) error {
	var fold func(ir.Expr) ir.Expr
	fold = func(e ir.Expr) ir.Expr {
		call, ok := e.(ir.RuntimeCall)
		if !ok {
			return e
		}
		original := call
		call.Args = append([]ir.Expr(nil), call.Args...)
		for i := range call.Args {
			call.Args[i] = fold(call.Args[i])
		}
		if out, ok := foldVisible(original, true); ok {
			if c, ok := out.(ir.Const); ok {
				return c
			}
			// Add: drop zero constants, keeping already folded non-constant operands.
			var rest []ir.Expr
			for i, arg := range original.Args {
				if _, ok := arg.(ir.Const); !ok {
					rest = append(rest, call.Args[i])
				}
			}
			if len(rest) == 1 {
				return rest[0]
			}
			call.Args = rest
		}
		return call
	}
	for _, b := range f.Blocks {
		for i, in := range b.Instructions {
			switch v := in.(type) {
			case ir.Store:
				v.Value = fold(v.Value)
				switch p := v.Place.(type) {
				case ir.MemoryPlace:
					p.Index = fold(p.Index)
					v.Place = p
				case ir.IndexedLocalPlace:
					p.Index = fold(p.Index)
					v.Place = p
				}
				b.Instructions[i] = v
			case ir.Eval:
				v.Value = fold(v.Value)
				b.Instructions[i] = v
			}
		}
		switch v := b.Terminator.(type) {
		case ir.Branch:
			v.Condition = fold(v.Condition)
			b.Terminator = v
		case ir.Switch:
			v.Value = fold(v.Value)
			b.Terminator = v
		case ir.Return:
			for i := range v.Value.Slots {
				v.Value.Slots[i] = fold(v.Value.Slots[i])
			}
			b.Terminator = v
		}
	}
	clearFrontendMarks(f)
	return nil
}

func foldVisible(call ir.RuntimeCall, zeros bool) (ir.Expr, bool) {
	if !call.Pure {
		return call, false
	}
	values := make([]float64, 0, len(call.Args))
	for _, arg := range call.Args {
		if c, ok := arg.(ir.Const); ok {
			values = append(values, c.Value)
		}
	}
	if len(values) == len(call.Args) {
		if value, ok := evaluateRuntimeJS(call.Function, values); ok {
			return ir.Const{Value: value}, true
		}
		return call, false
	}
	if !zeros || len(values) == 0 || argumentsHaveEffects(call.Args) {
		return call, false
	}
	switch call.Function {
	case resource.RuntimeFunctionMultiply:
		product := 1.0
		for _, v := range values {
			product *= v
		}
		if product == 0 {
			return ir.Const{Value: 0}, true
		}
	case resource.RuntimeFunctionAdd:
		sum := 0.0
		for _, v := range values {
			sum += v
		}
		if sum == 0 {
			var rest []ir.Expr
			for _, arg := range call.Args {
				if _, ok := arg.(ir.Const); !ok {
					rest = append(rest, arg)
				}
			}
			if len(rest) == 1 {
				return rest[0], true
			}
			call.Args = rest
			return call, true
		}
	}
	return call, false
}

// SpillLateZeros runs immediately before allocation. FoldVisibleZeros has
// removed every zero sonolus.js can see, so a zero remaining in Multiply or Add
// was discovered by a later pass. Spilling it into a temporary stops backend
// peepholes from dropping the other operand, matching sonolus.js.
type SpillLateZeros struct{}

func (SpillLateZeros) Name() string { return "SpillLateZeros" }

func (SpillLateZeros) Run(_ Context, f *ir.Function) error {
	id := -1
	var place ir.LocalPlace
	found := false
	fix := func(e ir.Expr) ir.Expr {
		out, _ := rewriteExprChanged(e, func(v ir.Expr) (ir.Expr, bool) {
			c, ok := v.(ir.RuntimeCall)
			if !ok || c.Function != resource.RuntimeFunctionMultiply && c.Function != resource.RuntimeFunctionAdd {
				return v, false
			}
			args, did := append([]ir.Expr(nil), c.Args...), false
			for i, arg := range args {
				if z, ok := arg.(ir.Const); ok && z.Value == 0 {
					if id < 0 {
						id = len(f.Locals)
						f.Locals = append(f.Locals, ir.Type{Name: "float64", Slots: 1})
						place = ir.LocalPlace{ID: id, Name: "late.zero"}
					}
					args[i], did = ir.Load{Place: place}, true
				}
			}
			if !did {
				return v, false
			}
			found = true
			c.Args = args
			return c, true
		})
		return out
	}
	for _, b := range f.Blocks {
		first := -1
		at := func(i int) {
			if found && first < 0 {
				first = i
			}
		}
		found = false
		for i, in := range b.Instructions {
			switch v := in.(type) {
			case ir.Store:
				v.Value = fix(v.Value)
				switch p := v.Place.(type) {
				case ir.MemoryPlace:
					p.Index = fix(p.Index)
					v.Place = p
				case ir.IndexedLocalPlace:
					p.Index = fix(p.Index)
					v.Place = p
				}
				b.Instructions[i] = v
			case ir.Eval:
				v.Value = fix(v.Value)
				b.Instructions[i] = v
			}
			at(i)
		}
		switch v := b.Terminator.(type) {
		case ir.Branch:
			v.Condition = fix(v.Condition)
			b.Terminator = v
		case ir.Switch:
			v.Value = fix(v.Value)
			b.Terminator = v
		case ir.Return:
			for i := range v.Value.Slots {
				v.Value.Slots[i] = fix(v.Value.Slots[i])
			}
			b.Terminator = v
		}
		at(len(b.Instructions))
		if first >= 0 {
			rest := append([]ir.Instruction{ir.Store{Place: place, Value: ir.Const{}}}, b.Instructions[first:]...)
			b.Instructions = append(b.Instructions[:first:first], rest...)
		}
	}
	return nil
}

// PropagateLikeJS mirrors constant propagation in sonolus.js-compiler 1.8.5
// ir/optimize/propagate. Unassigned locals start as varying because they read
// as 0 at run time.
type PropagateLikeJS struct{}

func (PropagateLikeJS) Name() string { return "PropagateLikeJS" }

type jsCell struct {
	value float64
	kind  int // 0 unassigned, 1 constant, 2 varying, 3 constant behind other statements
	exit  int // 1 + block ID of the exit that delivered the value
}

// jsAccess is an instruction; at is len(Instructions) for the terminator.
type jsAccess struct{ block, at int }

func (a jsAccess) compare(b jsAccess) int {
	if a.block != b.block {
		return a.block - b.block
	}
	return a.at - b.at
}

type jsPropagation struct {
	f       *ir.Function
	indexed []bool // locals with an element chosen at run time
	base    []int
	preds   [][]int
	exits   bool
	reads   [][]jsAccess // per slot, built on demand each round
	writes  [][]jsAccess
	effects [][]int    // per block, instructions sonolus.js moves no value across
	settled bool       // nothing is left to fold, so isMoved may answer
	asked   []jsAccess // stores isMoved was needed for before that

	// Rebuilt with reads and writes. An answer depends on what was asked before
	// it, because a value that depends on itself gets a temporary one: these only
	// keep answers and never change the order of the questions.
	first    []int          // number of the first instruction of each block
	dead     []int8         // answers of isDead per instruction: 1 yes, -1 no
	moved    []int8         // answers of isMoved
	loads    [][]jsLoad     // per store, the slots its value reads
	merged   [][]jsLoad     // per slot, the slots the values of its temporaries read
	variable [][]bool       // per slot and write, whether it is a user variable
	alive    [][]jsAccess   // per slot, stores to variables that isDead kept
	kept     []bool         // whether alive and merged are known
	source   map[[2]int]int // answers of sourceOf for the start of a block
	loops    []int8         // answers of inLoop

	reading, moving blockSearch // of readers and readOnce
	work            []int
}

// jsLoad is a slot that the value of the store at reads.
type jsLoad struct {
	at   jsAccess
	slot int
}

// blockSearch marks blocks without a new map for every search.
type blockSearch struct {
	seen, live []int // the last search that visited the block, or found the slot live at its start
	query      int
}

func measurePropagationPotential(f *ir.Function) int {
	// Weight RuntimeCall by 2 so replacing a call with one of its Load operands
	// (positiveZero) strictly decreases the potential.
	total := 0
	count := func(e ir.Expr) {
		walkExpr(e, func(v ir.Expr) {
			switch v := v.(type) {
			case ir.RuntimeCall:
				total += 2
			case ir.Load:
				total++
				if _, ok := v.Place.(ir.IndexedLocalPlace); ok {
					total++
				}
			}
		})
	}
	for _, b := range f.Blocks {
		for _, in := range b.Instructions {
			switch v := in.(type) {
			case ir.Store:
				count(v.Value)
				addPlaceExpressions(v.Place, count)
				if _, ok := v.Place.(ir.IndexedLocalPlace); ok {
					total++
				}
			case ir.Eval:
				count(v.Value)
			}
		}
		visitTerminator(b.Terminator, count)
		switch t := b.Terminator.(type) {
		case ir.Branch:
			if _, ok := t.Condition.(ir.Const); !ok {
				total++
			}
		case ir.Switch:
			if _, ok := t.Value.(ir.Const); !ok {
				total++
			}
		}
	}
	return total
}

func (PropagateLikeJS) Run(_ Context, f *ir.Function) error {
	p := &jsPropagation{
		f:     f,
		base:  make([]int, len(f.Locals)+1),
		preds: make([][]int, len(f.Blocks)),
		exits: hasExits(f),
	}
	p.reading = blockSearch{seen: make([]int, len(f.Blocks)), live: make([]int, len(f.Blocks))}
	p.moving = blockSearch{seen: make([]int, 2*len(f.Blocks)), live: make([]int, len(f.Blocks))}
	for i, local := range f.Locals {
		p.base[i+1] = p.base[i] + local.Slots
	}
	for i, b := range f.Blocks {
		forEachTerminatorTarget(b.Terminator, func(t int) { p.preds[t] = append(p.preds[t], i) })
	}
	maxRounds := measurePropagationPotential(f) + 1
	for round := 0; round < maxRounds; {
		if p.round() {
			p.settled = false
			round++
			continue
		}
		// sonolus.js moves values only when nothing is left to fold.
		if p.settled {
			return nil
		}
		p.settled = true
		if !slices.ContainsFunc(p.asked, func(store jsAccess) bool { return p.isMoved(store.block, store.at) }) {
			return nil
		}
	}
	return fmt.Errorf("PropagateLikeJS exceeded %d rounds in %s", maxRounds, f.Name)
}

func (p *jsPropagation) key(place ir.Place) int {
	l, ok := place.(ir.LocalPlace)
	if !ok || p.indexed[l.ID] {
		return -1
	}
	return p.base[l.ID] + l.Offset
}

func (p *jsPropagation) round() bool {
	f := p.f
	if p.indexed == nil {
		p.indexed = make([]bool, len(f.Locals))
		for id := range indexedLocalIDs(f) {
			p.indexed[id] = true
		}
	}
	p.reads, p.asked = nil, p.asked[:0]
	total := p.base[len(f.Locals)]
	tracked, carried := make([]bool, total), make([]bool, total)
	any := false
	for _, b := range f.Blocks {
		for _, in := range b.Instructions {
			if st, ok := in.(ir.Store); ok {
				if _, ok := st.Value.(ir.Const); ok {
					if k := p.key(st.Place); k >= 0 {
						tracked[k], any = true, true
					}
				}
			}
		}
	}
	// Non-variable expression temporaries carry behind-statements constants;
	// user variables, parameters, and named return targets do not.
	for grew := p.exits && any; grew; {
		grew = false
		for _, b := range f.Blocks {
			for _, in := range b.Instructions {
				st, ok := in.(ir.Store)
				if !ok {
					continue
				}
				if _, ok := st.Value.(ir.Const); ok {
					continue
				}
				l, ok := st.Place.(ir.LocalPlace)
				if !ok || l.Variable {
					continue
				}
				k := p.key(st.Place)
				if k < 0 || carried[k] {
					continue
				}
				if _, ok := constantBehind(st.Value, func(place ir.Place) (float64, bool) {
					k := p.key(place)
					return 1, k >= 0 && tracked[k]
				}); ok {
					carried[k], tracked[k], grew = true, true, true
				}
			}
		}
	}
	live := p.liveness(tracked)
	state := make([]jsCell, total)
	behind := func(place ir.Place) (float64, bool) {
		if k := p.key(place); k >= 0 && tracked[k] && state[k].kind == 3 {
			return state[k].value, true
		}
		return 0, false
	}
	assign := func(st ir.Store) {
		k := p.key(st.Place)
		if k < 0 || !tracked[k] {
			return
		}
		if c, ok := st.Value.(ir.Const); ok {
			state[k] = jsCell{value: c.Value, kind: 1}
			return
		}
		state[k] = jsCell{kind: 2}
		// Check !l.Variable on this Store too: a named return shares its local ID
		// with the helper's compiler result slot.
		if carried[k] {
			if l, ok := st.Place.(ir.LocalPlace); ok && !l.Variable {
				if value, ok := constantBehind(st.Value, behind); ok {
					state[k] = jsCell{value: value, kind: 3}
				}
			}
		}
	}
	in := make([][]jsCell, len(f.Blocks))
	enter := func(id int) {
		for i, k := range live[id] {
			state[k] = in[id][i]
		}
	}
	in[f.Entry] = make([]jsCell, len(live[f.Entry]))
	for i := range in[f.Entry] {
		in[f.Entry][i].kind = 2
	}
	var only []int
	dirty := make([]bool, len(f.Blocks))
	dirty[f.Entry] = true
	for again := any; again; {
		again = false
		for id, b := range f.Blocks {
			if !dirty[id] {
				continue
			}
			dirty[id] = false
			enter(id)
			for _, instruction := range b.Instructions {
				if st, ok := instruction.(ir.Store); ok {
					assign(st)
				}
			}
			if jump, ok := b.Terminator.(ir.Jump); ok && jump.Exit != nil {
				for _, place := range jump.Exit.Places {
					k := p.key(place)
					if k < 0 || !tracked[k] {
						continue
					}
					state[k].exit = id + 1
					if jump.Exit.Loop {
						state[k] = jsCell{kind: 2}
					} else if state[k].kind == 1 && !p.startsAt(id, jump.Exit, &only) {
						state[k].kind = 3
					}
				}
			}
			forEachTerminatorTarget(b.Terminator, func(target int) {
				changed := false
				if in[target] == nil {
					in[target] = make([]jsCell, len(live[target]))
					for i, k := range live[target] {
						in[target][i] = state[k]
					}
					changed = true
				} else {
					for i, k := range live[target] {
						v, to := state[k], &in[target][i]
						switch {
						case v.kind == 0 || to.kind == 2:
						case to.kind == 0:
							*to, changed = v, true
						case v != *to:
							*to, changed = jsCell{kind: 2}, true
						}
					}
				}
				if changed && !dirty[target] {
					dirty[target] = true
					again = again || target <= id
				}
			})
		}
	}
	changed, resolved := false, false
	apply := func(e ir.Expr) ir.Expr {
		out, did := rewriteExprChanged(e, func(v ir.Expr) (ir.Expr, bool) {
			switch v := v.(type) {
			case ir.Load:
				if element, ok := fixedElement(v.Place, behind); ok {
					resolved = true
					return ir.Load{Place: element}, true
				}
				if k := p.key(v.Place); k >= 0 && tracked[k] && state[k].kind == 1 {
					return ir.Const{Value: state[k].value}, true
				}
			case ir.RuntimeCall:
				if folded, ok := foldVisible(v, false); ok {
					return folded, true
				}
				if zero, ok := positiveZero(v, behind); ok {
					return zero, true
				}
			}
			return v, false
		})
		changed = changed || did
		return out
	}
	test := func(e ir.Expr) ir.Expr {
		e = apply(e)
		if _, ok := e.(ir.Const); ok {
			return e
		}
		if value, ok := constantBehind(e, behind); ok {
			changed = true
			return ir.Const{Value: value}
		}
		return e
	}
	for id, block := range f.Blocks {
		if any && in[id] == nil {
			continue
		}
		if any {
			enter(id)
		}
		for i, instruction := range block.Instructions {
			switch v := instruction.(type) {
			case ir.Store:
				v.Value = apply(v.Value)
				switch place := v.Place.(type) {
				case ir.MemoryPlace:
					place.Index = apply(place.Index)
					v.Place = place
				case ir.IndexedLocalPlace:
					place.Index = apply(place.Index)
					v.Place = place
					if element, ok := fixedElement(place, behind); ok {
						element.Variable = true
						v.Place, changed, resolved = element, true, true
					}
				}
				block.Instructions[i] = v
				if k := p.key(v.Place); k >= 0 && tracked[k] {
					assign(v)
				}
			case ir.Eval:
				v.Value = apply(v.Value)
				block.Instructions[i] = v
			}
		}
		switch v := block.Terminator.(type) {
		case ir.Branch:
			if v.Kind == ir.BranchLoop {
				v.Condition = apply(v.Condition)
			} else {
				v.Condition = test(v.Condition)
			}
			block.Terminator = v
		case ir.Switch:
			v.Value = test(v.Value)
			block.Terminator = v
		case ir.Return:
			for i := range v.Value.Slots {
				v.Value.Slots[i] = apply(v.Value.Slots[i])
			}
			block.Terminator = v
		}
	}
	if resolved {
		p.indexed = nil
	}
	return changed
}

func (p *jsPropagation) liveness(tracked []bool) [][]int {
	f := p.f
	uses, defs := map[int][]int{}, map[int][]int{}
	written, read := make([]int, len(tracked)), make([]int, len(tracked))
	for id, b := range f.Blocks {
		visit := func(e ir.Expr) {
			walkExpr(e, func(v ir.Expr) {
				if l, ok := v.(ir.Load); ok {
					if k := p.key(l.Place); k >= 0 && tracked[k] && written[k] != id+1 && read[k] != id+1 {
						read[k] = id + 1
						uses[k] = append(uses[k], id)
					}
				}
			})
		}
		for _, in := range b.Instructions {
			switch v := in.(type) {
			case ir.Store:
				visit(v.Value)
				addPlaceExpressions(v.Place, visit)
				if k := p.key(v.Place); k >= 0 && tracked[k] && written[k] != id+1 {
					written[k] = id + 1
					defs[k] = append(defs[k], id)
				}
			case ir.Eval:
				visit(v.Value)
			}
		}
		visitTerminator(b.Terminator, visit)
	}
	live := make([][]int, len(f.Blocks))
	defined, seen := make([]int, len(f.Blocks)), make([]int, len(f.Blocks))
	for k := range tracked {
		work := uses[k]
		for _, id := range defs[k] {
			defined[id] = k + 1
		}
		for len(work) > 0 {
			id := work[len(work)-1]
			work = work[:len(work)-1]
			if seen[id] == k+1 {
				continue
			}
			seen[id] = k + 1
			live[id] = append(live[id], k)
			for _, from := range p.preds[id] {
				if seen[from] != k+1 && defined[from] != k+1 {
					work = append(work, from)
				}
			}
		}
	}
	return live
}

// startsAt reports whether nothing sonolus.js would keep lies between
// exit.From/exit.At and the end of block id: it drops stores nobody reads,
// moves values that are read once, and has no counterpart for compiler-inserted
// guards.
func (p *jsPropagation) startsAt(id int, exit *ir.Exit, preds *[]int) bool {
	f := p.f
	if exit.From < 0 {
		return false
	}
	if *preds == nil {
		single := make([]int, len(f.Blocks))
		for i := range single {
			single[i] = -2
		}
		for i, b := range f.Blocks {
			forEachTerminatorTarget(b.Terminator, func(t int) {
				if single[t] == -2 {
					single[t] = i
				} else {
					single[t] = -1
				}
			})
		}
		*preds = single
	}
	for steps := 0; steps <= len(f.Blocks); steps++ {
		from := 0
		if id == exit.From {
			from = exit.At
		}
		for i := from; i < len(f.Blocks[id].Instructions); i++ {
			if st, ok := f.Blocks[id].Instructions[i].(ir.Store); ok && !jsHasEffects(st.Value) {
				if l, ok := st.Place.(ir.LocalPlace); ok {
					l.Variable = false
					if slices.Contains(exit.Places, l) {
						continue
					}
				}
			}
			if !p.isDead(id, i) && !p.isMoved(id, i) {
				return false
			}
		}
		if id == exit.From {
			return true
		}
		if (*preds)[id] < 0 {
			return false
		}
		prev := id
		id = (*preds)[id]
		switch t := f.Blocks[id].Terminator.(type) {
		case ir.Jump:
		case ir.Branch:
			if t.Kind != ir.BranchGuard || t.True != prev || jsHasEffects(t.Condition) {
				return false
			}
		default:
			return false
		}
	}
	return false
}

// isDead reports whether sonolus.js would remove the instruction: a pure
// expression statement or a store whose value is never read again. Reads by
// removed stores do not count; a store that only feeds itself around a loop
// stays, as in sonolus.js.
func (p *jsPropagation) isDead(block, at int) bool {
	if p.reads != nil && p.dead[p.first[block]+at] != 0 {
		return p.dead[p.first[block]+at] > 0
	}
	var key int
	switch instruction := p.f.Blocks[block].Instructions[at].(type) {
	case ir.Eval:
		return !jsHasEffects(instruction.Value)
	case ir.Store:
		if jsHasEffects(instruction.Value) {
			return false
		}
		switch place := instruction.Place.(type) {
		case ir.LocalPlace:
			key = p.slot(place)
		case ir.IndexedLocalPlace:
			key = p.base[place.ID]
		default:
			return false
		}
	default:
		return false
	}
	if p.reads == nil {
		p.indexAccesses()
	}
	id := p.first[block] + at
	if p.dead[id] == 0 {
		p.dead[id] = -1 // reached again through its own readers: a loop
		readers, needed := p.readers(jsAccess{block, at}, key)
		if !needed && !slices.ContainsFunc(readers, func(read jsAccess) bool { return !p.isDead(read.block, read.at) }) {
			p.dead[id] = 1
		}
	}
	return p.dead[id] > 0
}

// isMoved reports whether sonolus.js would move the value of a store to the
// place that reads it, which removes the store: every path reads the value at
// most once, before any effect or change of what the value uses, and some read
// gets it from no other store. In a loop, a variable that uses its own value
// stays.
//
// This is an approximation: sonolus.js may also move a value together with the
// statements in front of it.
func (p *jsPropagation) isMoved(block, at int) bool {
	store := jsAccess{block, at}
	if !p.settled {
		p.asked = append(p.asked, store)
		return false
	}
	if p.reads == nil {
		p.indexAccesses()
	}
	id := p.first[block] + at
	if p.moved[id] == 0 {
		p.moved[id] = -1 // the answer while a value depends on itself
		if p.readOnce(store) {
			p.moved[id] = 1
		}
	}
	return p.moved[id] > 0
}

func (p *jsPropagation) readOnce(store jsAccess) bool {
	st, ok := p.f.Blocks[store.block].Instructions[store.at].(ir.Store)
	if !ok || jsHasEffects(st.Value) {
		return false
	}
	place, ok := st.Place.(ir.LocalPlace)
	if !ok || p.indexed[place.ID] {
		return false
	}
	key := p.slot(place)
	reads, writes := p.reads[key], p.writes[key]
	type position struct {
		jsAccess
		late bool // the value was read already, or an effect or change lies in between
	}
	var readers []jsAccess
	once := func(changed []int) bool {
		p.markLive(&p.moving, reads, writes)
		for work := []position{{jsAccess: jsAccess{store.block, store.at + 1}}}; len(work) > 0; {
			from := work[len(work)-1]
			work = work[:len(work)-1]
			b := p.f.Blocks[from.block]
			end, overwritten := jsAccess{from.block, len(b.Instructions)}, false
			if i := searchAccess(writes, from.jsAccess); i < len(writes) && writes[i].block == from.block {
				end, overwritten = writes[i], true
			}
			effect := end.at
			if i, _ := slices.BinarySearch(p.effects[from.block], from.at); i < len(p.effects[from.block]) {
				effect = min(effect, p.effects[from.block][i])
			}
			for _, slot := range changed {
				alive := p.alive[slot]
				if i := searchAccess(alive, from.jsAccess); i < len(alive) && alive[i].block == from.block {
					effect = min(effect, alive[i].at)
				}
			}
			late := from.late
			for i := searchAccess(reads, from.jsAccess); i < len(reads) && reads[i].compare(end) <= 0; i++ {
				if reads[i].at < len(b.Instructions) && p.isDead(reads[i].block, reads[i].at) {
					continue
				}
				if late || effect < reads[i].at {
					return false
				}
				late = true
				readers = append(readers, reads[i])
			}
			if overwritten {
				continue
			}
			forEachTerminatorTarget(b.Terminator, func(target int) {
				if p.moving.live[target] != p.moving.query {
					return
				}
				next, seen := position{jsAccess{block: target}, late || effect < end.at}, &p.moving.seen[2*target]
				if next.late {
					seen = &p.moving.seen[2*target+1]
				}
				if *seen != p.moving.query {
					*seen = p.moving.query
					work = append(work, next)
				}
			})
		}
		return true
	}
	if !once(nil) || !slices.ContainsFunc(readers, func(read jsAccess) bool { return p.onlyWrite(store, read, key) }) {
		return false
	}
	changed, self := p.changes(store, key)
	return once(changed) && !(self && p.inLoop(store.block))
}

// changes lists the other variables that the value of a store uses,
// directly, through compiler temporaries or through values moved into it, and
// reports whether it uses the variable it is stored to. sonolus.js records what
// a variable uses, not a store, so its other stores count as well.
func (p *jsPropagation) changes(store jsAccess, key int) (slots []int, self bool) {
	seen := make([]bool, len(p.writes))
	var visit func(jsAccess)
	var uses func(jsAccess, int)
	uses = func(at jsAccess, slot int) {
		if seen[slot] {
			return
		}
		seen[slot] = true
		if slot == key {
			self = true
			return
		}
		// A variable may reuse the slot of a temporary, so look at the store
		// that is read here first.
		source := unsearched
		for i, w := range p.writes[slot] {
			if p.variable[slot][i] && !p.isMoved(w.block, w.at) {
				continue
			}
			if source == unsearched {
				source = p.sourceOf(at, slot)
			}
			if source == i || source == noSource {
				visit(w)
				return
			}
		}
		if !p.kept[slot] {
			p.keep(slot)
		}
		for _, load := range p.merged[slot] {
			uses(load.at, load.slot)
		}
		if len(p.alive[slot]) > 0 {
			slots = append(slots, slot)
		}
	}
	visit = func(at jsAccess) {
		for _, load := range p.loads[p.first[at.block]+at.at] {
			uses(load.at, load.slot)
		}
	}
	writes, variable := p.writes[key], p.variable[key]
	own := variable[searchAccess(writes, store)]
	for i, w := range writes {
		if w == store || own && variable[i] && !p.isDead(w.block, w.at) && !p.isMoved(w.block, w.at) {
			visit(w)
		}
	}
	return slots, self
}

// keep fills alive and merged. isDead never depends on isMoved, so its answers
// are final here.
func (p *jsPropagation) keep(slot int) {
	seen := map[int]bool{}
	for i, w := range p.writes[slot] {
		if p.variable[slot][i] {
			if !p.isDead(w.block, w.at) {
				p.alive[slot] = append(p.alive[slot], w)
			}
			continue
		}
		for _, load := range p.loads[p.first[w.block]+w.at] {
			if !seen[load.slot] {
				seen[load.slot] = true
				p.merged[slot] = append(p.merged[slot], load)
			}
		}
	}
	p.kept[slot] = true
}

// inLoop reports whether a block can run again after itself.
func (p *jsPropagation) inLoop(block int) bool {
	if p.loops[block] == 0 {
		p.loops[block] = -1
		seen := make([]bool, len(p.f.Blocks))
		for work := []int{block}; len(work) > 0 && p.loops[block] < 0; {
			id := work[len(work)-1]
			work = work[:len(work)-1]
			for _, prev := range p.preds[id] {
				if prev == block {
					p.loops[block] = 1
				}
				if !seen[prev] {
					seen[prev] = true
					work = append(work, prev)
				}
			}
		}
	}
	return p.loops[block] > 0
}

// onlyWrite reports whether no other write of the slot reaches read.
func (p *jsPropagation) onlyWrite(store, read jsAccess, slot int) bool {
	source := p.sourceOf(read, slot)
	return source == noSource || source >= 0 && p.writes[slot][source] == store
}

const (
	noSource = -1 - iota
	manySources
	unsearched
)

// sourceOf returns the only write of the slot that reaches read.
func (p *jsPropagation) sourceOf(read jsAccess, slot int) int {
	writes := p.writes[slot]
	if len(writes) == 1 {
		return 0
	}
	if i := searchAccess(writes, read); i > 0 && writes[i-1].block == read.block {
		return i - 1
	}
	source, known := p.source[[2]int{read.block, slot}]
	if !known {
		source = noSource
		seen := make([]bool, len(p.f.Blocks))
		for work := []int{read.block}; len(work) > 0 && source != manySources; {
			id := work[len(work)-1]
			work = work[:len(work)-1]
			for _, prev := range p.preds[id] {
				if seen[prev] {
					continue
				}
				seen[prev] = true
				if i := searchAccess(writes, jsAccess{block: prev + 1}); i == 0 || writes[i-1].block != prev {
					work = append(work, prev)
				} else if source == noSource {
					source = i - 1
				} else {
					source = manySources
				}
			}
		}
		p.source[[2]int{read.block, slot}] = source
	}
	return source
}

func searchAccess(list []jsAccess, target jsAccess) int {
	low, high := 0, len(list)
	for low < high {
		middle := (low + high) / 2
		if list[middle].compare(target) < 0 {
			low = middle + 1
		} else {
			high = middle
		}
	}
	return low
}

// jsHasEffects is expressionHasEffects by the rule of sonolus.js, where a call
// that only reads, such as Random, may be dropped or moved.
func jsHasEffects(e ir.Expr) (effects bool) {
	walkExpr(e, func(v ir.Expr) {
		if call, ok := v.(ir.RuntimeCall); ok && !call.Pure {
			simulation, known := catalog.LookupRuntimeSimulation(call.Function)
			effects = effects || !known || simulation.Effect != catalog.EffectRead
		}
	})
	return effects
}

// slot numbers a local slot; all elements of an array accessed through a
// run-time index share one number.
func (p *jsPropagation) slot(place ir.LocalPlace) int {
	if p.indexed[place.ID] {
		return p.base[place.ID]
	}
	return p.base[place.ID] + place.Offset
}

// readers lists the stores to locals that read slot key after the value written
// at store. It stops with needed as soon as anything else reads the value.
func (p *jsPropagation) readers(store jsAccess, key int) (found []jsAccess, needed bool) {
	reads, writes := p.reads[key], p.writes[key]
	p.markLive(&p.reading, reads, writes)
	work := []jsAccess{{store.block, store.at + 1}}
	for left := len(reads); len(work) > 0 && left > 0; {
		from := work[len(work)-1]
		work = work[:len(work)-1]
		b := p.f.Blocks[from.block]
		end := jsAccess{from.block, len(b.Instructions)}
		i := searchAccess(writes, from)
		overwritten := i < len(writes) && writes[i].block == from.block
		if overwritten {
			end = writes[i]
		}
		for i := searchAccess(reads, from); i < len(reads) && reads[i].compare(end) <= 0; i++ {
			if reads[i].at == len(b.Instructions) {
				return nil, true
			}
			reader, ok := b.Instructions[reads[i].at].(ir.Store)
			if _, memory := reader.Place.(ir.MemoryPlace); !ok || memory || jsHasEffects(reader.Value) {
				return nil, true
			}
			if !slices.Contains(found, reads[i]) {
				found = append(found, reads[i])
				left--
			}
		}
		if !overwritten {
			forEachTerminatorTarget(b.Terminator, func(target int) {
				if p.reading.live[target] == p.reading.query && p.reading.seen[target] != p.reading.query {
					p.reading.seen[target] = p.reading.query
					work = append(work, jsAccess{block: target})
				}
			})
		}
	}
	return found, false
}

// markLive marks the blocks at whose start a slot with these reads and writes
// is still read before it is written.
func (p *jsPropagation) markLive(search *blockSearch, reads, writes []jsAccess) {
	search.query++
	work := p.work[:0]
	for i, read := range reads {
		if i > 0 && reads[i-1].block == read.block {
			continue
		}
		if w := searchAccess(writes, jsAccess{block: read.block}); w == len(writes) || read.compare(writes[w]) <= 0 {
			search.live[read.block] = search.query
			work = append(work, read.block)
		}
	}
	for len(work) > 0 {
		id := work[len(work)-1]
		work = work[:len(work)-1]
		for _, from := range p.preds[id] {
			if search.live[from] == search.query {
				continue
			}
			if w := searchAccess(writes, jsAccess{block: from}); w == len(writes) || writes[w].block != from {
				search.live[from] = search.query
				work = append(work, from)
			}
		}
	}
	p.work = work
}

// indexAccesses records where every slot is read and overwritten and where
// effects are. Guards the compiler inserted do not exist in sonolus.js, so
// their reads are left out.
func (p *jsPropagation) indexAccesses() {
	total := p.base[len(p.f.Locals)]
	p.reads, p.writes, p.variable = make([][]jsAccess, total), make([][]jsAccess, total), make([][]bool, total)
	p.alive, p.merged, p.kept = make([][]jsAccess, total), make([][]jsLoad, total), make([]bool, total)
	p.effects = make([][]int, len(p.f.Blocks))
	p.first, p.loops, p.source = make([]int, len(p.f.Blocks)+1), make([]int8, len(p.f.Blocks)), map[[2]int]int{}
	for id, b := range p.f.Blocks {
		p.first[id+1] = p.first[id] + len(b.Instructions)
	}
	instructions := p.first[len(p.f.Blocks)]
	p.dead, p.moved, p.loads = make([]int8, instructions), make([]int8, instructions), make([][]jsLoad, instructions)
	var here jsAccess
	visit := func(e ir.Expr) {
		walkExpr(e, func(v ir.Expr) {
			load, ok := v.(ir.Load)
			if !ok {
				return
			}
			var key int
			switch place := load.Place.(type) {
			case ir.LocalPlace:
				key = p.slot(place)
			case ir.IndexedLocalPlace:
				key = p.base[place.ID]
			default:
				return
			}
			if n := len(p.reads[key]); n == 0 || p.reads[key][n-1] != here {
				p.reads[key] = append(p.reads[key], here)
			}
		})
	}
	for id, b := range p.f.Blocks {
		for at, instruction := range b.Instructions {
			here = jsAccess{id, at}
			switch v := instruction.(type) {
			case ir.Store:
				visit(v.Value)
				walkExpr(v.Value, func(v ir.Expr) {
					load, _ := v.(ir.Load)
					if place, ok := load.Place.(ir.LocalPlace); ok && !p.indexed[place.ID] {
						p.loads[p.first[id]+at] = append(p.loads[p.first[id]+at], jsLoad{here, p.slot(place)})
					}
				})
				addPlaceExpressions(v.Place, visit)
				if place, ok := v.Place.(ir.LocalPlace); ok && !p.indexed[place.ID] {
					slot := p.slot(place)
					p.writes[slot], p.variable[slot] = append(p.writes[slot], here), append(p.variable[slot], place.Variable)
				}
				if _, memory := v.Place.(ir.MemoryPlace); memory || jsHasEffects(v.Value) {
					p.effects[id] = append(p.effects[id], at)
				}
			case ir.Eval:
				visit(v.Value)
				if jsHasEffects(v.Value) {
					p.effects[id] = append(p.effects[id], at)
				}
			}
		}
		here = jsAccess{id, len(b.Instructions)}
		if branch, ok := b.Terminator.(ir.Branch); !ok || branch.Kind != ir.BranchGuard || jsHasEffects(branch.Condition) {
			visitTerminator(b.Terminator, visit)
		}
	}
}

// fixedElement resolves an array element whose index is a known constant.
// sonolus.js always resolves indexes while compiling, so such an element is a
// variable like any other.
func fixedElement(place ir.Place, load func(ir.Place) (float64, bool)) (ir.LocalPlace, bool) {
	indexed, ok := place.(ir.IndexedLocalPlace)
	if !ok {
		return ir.LocalPlace{}, false
	}
	index, ok := constantBehind(indexed.Index, load)
	if !ok || index != math.Trunc(index) || index < 0 || index >= float64(indexed.Length) {
		return ir.LocalPlace{}, false
	}
	return ir.LocalPlace{ID: indexed.ID, Name: indexed.Name, Offset: indexed.Base + int(index)*indexed.Stride + indexed.Offset}, true
}

// constantBehind evaluates operators sonolus.js folds even when an operand is
// an Execute ending in a constant. Functions like Math.floor are excluded.
func constantBehind(e ir.Expr, load func(ir.Place) (float64, bool)) (float64, bool) {
	switch e := e.(type) {
	case ir.Const:
		return e.Value, true
	case ir.Load:
		return load(e.Place)
	case ir.RuntimeCall:
		switch e.Function {
		case resource.RuntimeFunctionAdd, resource.RuntimeFunctionSubtract, resource.RuntimeFunctionMultiply, resource.RuntimeFunctionDivide, resource.RuntimeFunctionNegate, resource.RuntimeFunctionNot,
			resource.RuntimeFunctionEqual, resource.RuntimeFunctionNotEqual, resource.RuntimeFunctionLess, resource.RuntimeFunctionLessOr, resource.RuntimeFunctionGreater, resource.RuntimeFunctionGreaterOr:
			values := make([]float64, len(e.Args))
			for i, arg := range e.Args {
				v, ok := constantBehind(arg, load)
				if !ok {
					return 0, false
				}
				values[i] = v
			}
			return evaluateRuntimeJS(e.Function, values)
		}
	}
	return 0, false
}

// positiveZero keeps a +0 operand when sonolus.js would fold an operator over
// behind-statements constants to -0 and emit 0 into EngineData.
func positiveZero(e ir.RuntimeCall, load func(ir.Place) (float64, bool)) (ir.Expr, bool) {
	if e.Function != resource.RuntimeFunctionNegate && e.Function != resource.RuntimeFunctionMultiply {
		return nil, false
	}
	if value, ok := constantBehind(e, load); !ok || value != 0 || !math.Signbit(value) {
		return nil, false
	}
	for _, arg := range e.Args {
		if l, ok := arg.(ir.Load); ok {
			if value, ok := load(l.Place); ok && value == 0 && !math.Signbit(value) {
				return l, true
			}
		}
	}
	return nil, false
}

func hasExits(f *ir.Function) bool {
	for _, b := range f.Blocks {
		if j, ok := b.Terminator.(ir.Jump); ok && j.Exit != nil {
			return true
		}
	}
	return false
}
