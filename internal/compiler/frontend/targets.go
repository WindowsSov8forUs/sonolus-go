package frontend

import (
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"math"
	"math/bits"
	"reflect"
	"slices"

	"github.com/WindowsSov8forUs/sonolus-core-go/core/resource"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/ir"
	"golang.org/x/tools/go/packages"
)

// maximumLoopAttempts bounds how often settle lowers one loop. Every attempt
// adds at least one target, so real programs need one attempt per link of the
// longest chain of assignments.
const maximumLoopAttempts = 64

// targetHistory identifies the variable or field that owns a finite variant.
type targetHistory struct {
	birth int
	size  int
	tag   ir.Place
	// perPass is set once a target is a variable that every pass of a loop
	// declares anew.
	perPass bool
	// oldest is the lowest birth of this variable and those that refer to it.
	oldest int
	// fixed is set when nothing assigns the variable after its declaration.
	fixed bool
}

// outsideCall reports whether the variable, or one that refers to it, exists
// longer than the inlined call being lowered.
func (history *targetHistory) outsideCall(l *lowerer) bool {
	return len(l.localScopes) != 0 && history.oldest <= l.scopeBirths[len(l.scopeBirths)-1]
}

// targetUse records how many targets a dispatch knew when it was lowered.
type targetUse struct {
	history *targetHistory
	seen    int
	at      lowerPosition
	node    ast.Node
	pkg     *packages.Package
	calls   []inlineCallSite
	// A comparison with nil is right without knowing a variable the pointer can
	// point to.
	nilOnly bool
}

// targetAdd records a target added while a loop was being lowered.
type targetAdd struct {
	history *targetHistory
	index   int
	value   any
	remove  func(int)
}

// passTarget is a target of a finished loop whose variables every pass declares
// anew.
type passTarget struct {
	history *targetHistory
	index   int
	locals  map[int]bool
}

// loopRegion is a loop being lowered. Variants born after it belong to a single
// iteration and are complete before every use.
type loopRegion struct {
	birth  int
	locals int
	reused []int
	// Go gives every pass its own copy of the variables of a for statement.
	perPass map[int]bool
	uses    int
	adds    int
	blocks  int
}

type bindingChange struct {
	frame  *lowerFrame
	object types.Object
	value  lowerValue
}

func (l *lowerer) newTargetHistory(tag lowerValue) *targetHistory {
	if len(tag.places) != 1 {
		return nil
	}
	l.births++
	birth := l.births
	if l.payloadBirth != 0 {
		birth = l.payloadBirth
	}
	return &targetHistory{birth: birth, oldest: birth, tag: tag.places[0]}
}

// targets returns the alternatives a dispatch has to cover.
func (variant *finiteVariant[T]) targets(l *lowerer, node ast.Node) []T {
	if history := variant.history; history != nil && (history.perPass || len(l.regions) != 0) {
		l.targetUses = append(l.targetUses, targetUse{history: history, seen: len(variant.alternatives), at: l.here(), node: node, pkg: l.pkg, calls: append([]inlineCallSite(nil), l.inlineCalls...)})
	}
	return variant.alternatives
}

// include adds a target and lets the loop being lowered know about it.
func (variant *finiteVariant[T]) include(l *lowerer, value T, equal func(T, T) bool) (int, bool) {
	known, history := len(variant.alternatives), variant.history
	index, ok := variant.add(value, equal)
	if !ok || history == nil || len(variant.alternatives) == known {
		return index, ok
	}
	history.size = len(variant.alternatives)
	if history.outsideCall(l) {
		l.keepLocals(targetLocals(value))
		l.keepTargets(value, history)
	}
	if len(l.regions) != 0 && history.birth <= l.regions[len(l.regions)-1].birth {
		l.targetAdds = append(l.targetAdds, targetAdd{history: history, index: index, value: value, remove: func(index int) {
			variant.alternatives = append(variant.alternatives[:index:index], variant.alternatives[index+1:]...)
			history.size = len(variant.alternatives)
		}})
	}
	return index, true
}

// keepLocal stops an inlined call from handing out a local again that a
// variable outside the call still refers to.
func (l *lowerer) keepLocal(id int) {
	if l.keptLocals == nil {
		l.keptLocals = map[int]bool{}
	}
	l.keptLocals[id] = true
	if static := l.staticLocals[id]; static != nil {
		indexes := map[int]bool{}
		collectLocalIDsExpr(static.offset, indexes)
		l.keepLocals(indexes)
	}
}

func (l *lowerer) keepLocals(ids map[int]bool) {
	for id := range ids {
		l.keepLocal(id)
	}
}

// targetWalk follows a value through the variables it refers to.
type targetWalk struct {
	// enter reports whether the targets of a variable are wanted as well.
	enter func(*targetHistory) bool
	// found receives the locals of each of them. history is nil for a value that
	// is not a variable.
	found     func(history *targetHistory, index int, locals map[int]bool)
	callables map[*staticCallable]bool
}

func (walk *targetWalk) follow(value any) {
	switch value := value.(type) {
	case lowerValue:
		if value.pointer != nil {
			value.pointer.follow(walk)
		}
		if value.aggregatePointer != nil {
			value.aggregatePointer.follow(walk)
		}
		if value.containerVariant != nil {
			value.containerVariant.follow(walk)
		}
		if value.interface_ != nil {
			value.interface_.follow(walk)
		}
		if value.aggregate != nil {
			for _, field := range value.aggregate.fields {
				walk.follow(field)
			}
		}
		if value.callableArray != nil {
			for _, element := range value.callableArray.elements {
				walk.follow(element)
			}
		}
		if value.variadic != nil {
			for _, argument := range value.variadic.arguments() {
				walk.follow(argument)
			}
		}
		walk.follow(value.callable)
	case *staticCallable:
		if value == nil || walk.callables[value] {
			return
		}
		if walk.callables == nil {
			walk.callables = map[*staticCallable]bool{}
		}
		walk.callables[value] = true
		value.follow(walk)
		if value.receiver != nil {
			walk.follow(value.receiver.value)
			walk.follow(value.receiver.callable)
		}
		for _, captured := range value.captures {
			walk.follow(captured)
		}
		for _, captured := range value.callables {
			walk.follow(captured)
		}
		for _, operand := range value.operands() {
			walk.follow(operand)
		}
	}
}

func (variant *finiteVariant[T]) follow(walk *targetWalk) {
	if variant.history != nil && !walk.enter(variant.history) {
		return
	}
	for index, target := range variant.alternatives {
		walk.found(variant.history, index, targetLocals(target))
		walk.follow(target)
	}
}

// keepTargets keeps the storage that value, a target of the variable owner,
// refers to, now and after later assignments in the call.
func (l *lowerer) keepTargets(value any, owner *targetHistory) {
	walk := &targetWalk{
		enter: func(history *targetHistory) bool {
			if history.oldest <= owner.oldest {
				return false
			}
			history.oldest = owner.oldest
			return true
		},
		found: func(_ *targetHistory, _ int, locals map[int]bool) { l.keepLocals(locals) },
	}
	walk.follow(value)
}

// outlives reports whether a variable exists longer than one pass of the loop
// being lowered.
func (l *lowerer) outlives(history *targetHistory) bool {
	return history != nil && len(l.regions) != 0 && history.birth <= l.regions[len(l.regions)-1].birth
}

// own allocates storage that belongs to the owner of history although it is
// created where a value is first assigned to it.
func (l *lowerer) own(history *targetHistory, build func() lowerValue) lowerValue {
	if history == nil {
		return build()
	}
	previous, pool := l.payloadBirth, l.localPool
	l.payloadBirth = history.birth
	if l.outlives(history) {
		// A call earlier in the loop writes the locals it has given back again.
		l.localPool = nil
	}
	value := build()
	l.payloadBirth, l.localPool = previous, pool
	ids := map[int]bool{}
	collectValueLocals(value, ids)
	if l.ownedLocals == nil {
		l.ownedLocals = map[int]int{}
	}
	for id := range ids {
		l.ownedLocals[id] = history.birth
		if history.outsideCall(l) {
			l.keepLocal(id)
		}
	}
	return value
}

func (l *lowerer) isPassLocal(region *loopRegion, id int) bool {
	if birth, owned := l.ownedLocals[id]; owned && birth <= region.birth {
		return false
	}
	if id >= region.locals {
		return true
	}
	for _, reused := range region.reused {
		if reused == id {
			return true
		}
	}
	return false
}

func (l *lowerer) dependsOnPass(region *loopRegion, add targetAdd) bool {
	return len(l.passLocals(region, targetLocals(add.value))) != 0
}

// passLocals returns those locals that every pass declares anew.
func (l *lowerer) passLocals(region *loopRegion, locals map[int]bool) map[int]bool {
	maps.DeleteFunc(locals, func(id int, _ bool) bool { return !region.perPass[id] && !l.isPassLocal(region, id) })
	return locals
}

// recordPassTargets remembers what checkPassTargets has to look at: the targets
// added in a loop, and those of the variables of a pass they lead to, which a
// later pass can use as well.
func (l *lowerer) recordPassTargets(region *loopRegion) {
	record := func(history *targetHistory, index int, locals map[int]bool) {
		if locals = l.passLocals(region, locals); history != nil && len(locals) != 0 {
			history.perPass = true
			l.passTargets = append(l.passTargets, passTarget{history: history, index: index, locals: locals})
		}
	}
	entered := map[*targetHistory]bool{}
	walk := &targetWalk{found: record, enter: func(history *targetHistory) bool {
		first := history.birth > region.birth && !entered[history]
		entered[history] = true
		return first
	}}
	for _, add := range l.targetAdds {
		record(add.history, add.index, targetLocals(add.value))
		walk.follow(add.value)
	}
}

// settle lowers a loop until every dispatch in it knows all targets that can
// reach it. A loop is lowered from top to bottom, so a use near the top does not
// know a target assigned further down that the next pass brings back to it. The
// targets found stay known; the incomplete code is dropped.
func (l *lowerer) settle(node ast.Node, lower func()) {
	l.settleLoop(node, nil, lower)
}

// settleValue is settle for a loop that has a result.
func (l *lowerer) settleValue(node ast.Node, lower func() lowerValue) lowerValue {
	var result lowerValue
	l.settle(node, func() { result = lower() })
	return result
}

func (l *lowerer) settleLoop(node ast.Node, variables []types.Object, lower func()) {
	if l.current() == nil {
		lower()
		return
	}
	function := l.builder.Function()
	region := &loopRegion{birth: l.births, locals: len(function.Locals), uses: len(l.targetUses), adds: len(l.targetAdds), blocks: len(function.Blocks), perPass: map[int]bool{}}
	for _, variable := range variables {
		if value, ok := l.lookup(variable); ok {
			collectValueLocals(value, region.perPass)
		}
	}
	checkpoint := l.builder.Checkpoint(l.openLabels())
	errs, writes, changes, guards, scope, state := len(l.errs), len(l.staticWrites), len(l.bindingChanges), len(l.viewGuards), 0, l.scopeState()
	if len(l.localScopes) != 0 {
		scope = len(l.localScopes[len(l.localScopes)-1])
	}
	l.regions = append(l.regions, region)
	defer func() {
		l.regions = l.regions[:len(l.regions)-1]
		if len(l.regions) != 0 {
			outer := l.regions[len(l.regions)-1]
			outer.reused = append(outer.reused, region.reused...)
			return
		}
		l.recordPassTargets(region)
		l.targetUses = slices.DeleteFunc(l.targetUses, func(use targetUse) bool { return !use.history.perPass })
		l.targetAdds, l.bindingChanges = nil, nil
	}()
	for attempt := 1; ; attempt++ {
		lower()
		use, stale, missed := l.missedTarget(region)
		if !missed {
			for _, add := range l.targetAdds[region.adds:] {
				add.history.perPass = add.history.perPass || l.dependsOnPass(region, add)
			}
			return
		}
		l.errs, l.staticWrites = l.errs[:errs], l.staticWrites[:writes]
		l.restoreScopeState(state)
		if stale {
			l.staleTarget(use)
			return
		}
		if attempt == maximumLoopAttempts {
			l.errorAt(node, "loop assigns more targets than can be resolved")
			return
		}
		l.builder.Rewind(checkpoint)
		l.viewGuards = l.viewGuards[:guards]
		l.dropPass(region, scope)
		for index := len(l.bindingChanges) - 1; index >= changes; index-- {
			change := l.bindingChanges[index]
			change.frame.vars[change.object] = change.value
		}
		l.bindingChanges = l.bindingChanges[:changes]
	}
}

// staleTarget reports a use of a variable of an earlier pass.
func (l *lowerer) staleTarget(use targetUse) {
	pkg, calls := l.pkg, l.inlineCalls
	l.pkg, l.inlineCalls = use.pkg, use.calls
	l.errorAt(use.node, "value used here can refer to a variable of an earlier loop pass; copy its value or declare that variable outside the loop")
	l.pkg, l.inlineCalls = pkg, calls
}

// missedTarget finds a dispatch reached by a target it does not know. stale is
// set when that target only exists during one pass of the loop, unless the loop
// is sure to end in that pass.
func (l *lowerer) missedTarget(region *loopRegion) (missedUse targetUse, stale, missed bool) {
	type key struct {
		history *targetHistory
		index   int
	}
	reached, followed := map[key]map[int][][2]int{}, map[key]map[int][][2]int{}
	var constants *branchConstants
	for _, use := range l.targetUses[region.uses:] {
		if use.history.birth > region.birth {
			continue
		}
		for index := use.seen; index < use.history.size; index++ {
			target := key{use.history, index}
			spans, known := reached[target]
			if !known {
				spans = l.reachedBy(use.history.tag, index, nil, nil)
				reached[target] = spans
			}
			if !within(spans, use.at) {
				continue
			}
			var locals map[int]bool
			for _, add := range l.targetAdds[region.adds:] {
				if add.history == use.history && add.index == index {
					locals = l.passLocals(region, targetLocals(add.value))
				}
			}
			if len(locals) != 0 {
				if constants == nil {
					constants = l.constantsWithin(region.blocks)
				}
				spans, known := followed[target]
				if !known {
					spans = l.reachedBy(use.history.tag, index, constants, nil)
					followed[target] = spans
				}
				if !use.nilOnly && within(spans, use.at) {
					return use, true, true
				}
				continue
			}
			if !missed {
				missedUse, missed = use, true
			}
		}
	}
	return missedUse, false, missed
}

// declarePass marks where the variables of a for statement are new ones.
func (l *lowerer) declarePass() {
	if len(l.regions) != 0 {
		for id := range l.regions[len(l.regions)-1].perPass {
			l.builder.Declare(id)
		}
	}
}

// writeStatic ends the path on which a write goes to a package variable.
func (l *lowerer) writeStatic(node ast.Node) {
	l.staticWrites = append(l.staticWrites, targetUse{at: l.here(), node: node, pkg: l.pkg, calls: append([]inlineCallSite(nil), l.inlineCalls...)})
	_ = l.builder.MarkUnreachable()
	l.setCurrent(l.newBlock())
}

// checkStaticWrites reports the writes to package variables that can run. A
// write through a pointer also covers the variables it no longer points to.
func (l *lowerer) checkStaticWrites() {
	if len(l.staticWrites) == 0 {
		return
	}
	constants := l.constantsWithin(1)
	for _, write := range l.staticWrites {
		if _, reached := constants.at(write.at.block); reached {
			pkg, calls := l.pkg, l.inlineCalls
			l.pkg, l.inlineCalls = write.pkg, write.calls
			l.errorAt(write.node, immutablePackageError)
			l.pkg, l.inlineCalls = pkg, calls
		}
	}
}

// checkPassTargets finds uses of a variable of an earlier pass whose storage a
// later pass has written since. missedTarget has already refused the uses that
// did not know the variable when they were lowered.
func (l *lowerer) checkPassTargets() {
	if len(l.errs) != 0 {
		return
	}
	var constants *branchConstants
	reported := map[ast.Node]bool{}
	for _, target := range l.passTargets {
		use, stale := l.staleUse(target, nil)
		if stale && constants == nil {
			constants = l.constantsWithin(1)
		}
		if stale {
			use, stale = l.staleUse(target, constants)
		}
		if stale && !reported[use.node] {
			reported[use.node] = true
			l.staleTarget(use)
		}
	}
}

// staleUse finds a use of a target whose variable was replaced after the target
// was assigned.
func (l *lowerer) staleUse(target passTarget, constants *branchConstants) (targetUse, bool) {
	spans := l.reachedBy(target.history.tag, target.index, constants, target.locals)
	for _, use := range l.targetUses {
		if use.history == target.history && !use.nilOnly && within(spans, use.at) {
			return use, true
		}
	}
	return targetUse{}, false
}

func within(spans map[int][][2]int, at lowerPosition) bool {
	return slices.ContainsFunc(spans[at.block], func(span [2]int) bool { return span[0] <= at.at && at.at <= span[1] })
}

// reachedBy returns, per block, the instruction positions at which a stored tag
// value can still be current. With constants, which constantsWithin finds, a branch
// whose condition they settle is followed to one side only: a flag set together
// with the tag ends the loop. With the variables of a target it returns only the
// positions at which these have been declared anew and written since.
func (l *lowerer) reachedBy(tag ir.Place, value int, constants *branchConstants, variables map[int]bool) map[int][][2]int {
	const (
		assigned = iota
		declared
		replaced
	)
	type state struct{ block, stage int }
	order := diagnosticBlockOrder(l.builder.Function())
	result := map[int][][2]int{}
	entered := [...]map[int]localConstants{{}, {}, {}}
	pending := map[state]bool{}
	wanted, declarations := assigned, map[lowerPosition]bool{}
	if variables != nil {
		wanted = replaced
		for _, declaration := range l.builder.Declarations() {
			if variables[declaration.Local] {
				declarations[lowerPosition{declaration.Block, declaration.At}] = true
			}
		}
	}
	local, isLocal := tag.(ir.LocalPlace)
	same := func(place ir.Place) bool {
		if isLocal {
			other, ok := place.(ir.LocalPlace)
			return ok && other.ID == local.ID && other.Offset == local.Offset
		}
		return samePlace(place, tag)
	}
	next := func(block *ir.Block, from, stage int, known localConstants) {
		for index := from; ; index++ {
			if stage == assigned && declarations[lowerPosition{block.ID, index}] {
				stage = declared
			}
			if index == len(block.Instructions) {
				break
			}
			store, ok := block.Instructions[index].(ir.Store)
			if !ok {
				continue
			}
			if same(store.Place) {
				if stage == wanted {
					result[block.ID] = append(result[block.ID], [2]int{from, index})
				}
				return
			}
			if stage == declared && storesTo(store, variables) {
				stage, from = replaced, index+1
			}
			constants.store(known, store)
		}
		if stage == wanted {
			result[block.ID] = append(result[block.ID], [2]int{from, len(block.Instructions)})
		}
		constants.follow(known, block.Terminator, func(target int, known localConstants) {
			if known.enter(entered[stage], target) {
				pending[state{target, stage}] = true
			}
		})
	}
	assigns := func(instruction ir.Instruction) bool {
		store, ok := instruction.(ir.Store)
		return ok && same(store.Place)
	}
	for _, block := range order {
		if !slices.ContainsFunc(block.Instructions, assigns) {
			continue
		}
		known, reached := constants.at(block.ID)
		if !reached {
			continue
		}
		for index, instruction := range block.Instructions {
			store, ok := instruction.(ir.Store)
			if !ok {
				continue
			}
			constants.store(known, store)
			if !same(store.Place) {
				continue
			}
			if constant, ok := store.Value.(ir.Const); !ok || constant.Value == float64(value) {
				next(block, index+1, assigned, slices.Clone(known))
			}
		}
	}
	for len(pending) != 0 {
		for _, block := range order {
			for stage := range entered {
				if at := (state{block.ID, stage}); pending[at] {
					delete(pending, at)
					next(block, 0, stage, slices.Clone(entered[stage][block.ID]))
				}
			}
		}
	}
	return result
}

func storesTo(store ir.Store, locals map[int]bool) bool {
	switch place := store.Place.(type) {
	case ir.LocalPlace:
		return locals[place.ID]
	case ir.IndexedLocalPlace:
		return locals[place.ID]
	}
	return false
}

type localSlot struct{ id, offset int }

// constantSet has a bit for each constant a slot can have. Without any it can
// have every value.
type constantSet uint64

// falseOrTrue has the first two of branchConstants.constants.
const falseOrTrue constantSet = 1<<0 | 1<<1

// localConstants holds the constants of each slot of branchConstants.tested. nil
// follows every branch to both sides.
type localConstants []constantSet

// branchConstants is what is known about the slots that decide a branch.
type branchConstants struct {
	tested map[localSlot]int
	// constants are the values the bits of a constantSet stand for, 0 and 1 first.
	constants []float64
	// entered holds what is known at the start of every block.
	entered map[int]localConstants
}

// at returns a copy of what is known at the start of a block, and false for a
// block that is never executed.
func (constants *branchConstants) at(block int) (localConstants, bool) {
	if constants == nil {
		return nil, true
	}
	known, reached := constants.entered[block]
	return slices.Clone(known), reached
}

// store records what a store changes.
func (constants *branchConstants) store(known localConstants, store ir.Store) {
	if known == nil {
		return
	}
	switch place := store.Place.(type) {
	case ir.LocalPlace:
		if index, ok := constants.tested[localSlot{place.ID, place.Offset}]; ok {
			known[index] = constants.values(known, store.Value)
		}
	case ir.IndexedLocalPlace:
		for slot, index := range constants.tested {
			if slot.id == place.ID {
				known[index] = 0
			}
		}
	}
}

func (constants *branchConstants) only(value float64) constantSet {
	index := slices.Index(constants.constants, value)
	if index < 0 {
		index = len(constants.constants)
		if index == 64 || math.IsNaN(value) {
			return 0
		}
		constants.constants = append(constants.constants, value)
	}
	return 1 << index
}

// values evaluates what loop conditions are made of.
func (constants *branchConstants) values(known localConstants, expr ir.Expr) constantSet {
	switch expr := expr.(type) {
	case ir.Const:
		return constants.only(expr.Value)
	case ir.Load:
		if place, ok := expr.Place.(ir.LocalPlace); ok {
			if index, ok := constants.tested[localSlot{place.ID, place.Offset}]; ok {
				return known[index]
			}
		}
	case ir.RuntimeCall:
		sets, calls := make([]constantSet, len(expr.Args)), 1
		for index, arg := range expr.Args {
			sets[index] = constants.values(known, arg)
			calls *= bits.OnesCount64(uint64(sets[index]))
			if calls == 0 || calls > 256 {
				return 0
			}
		}
		if expr.Function == resource.RuntimeFunctionAdd && calls > 1 {
			// A loop that counts would find another value in every pass.
			return 0
		}
		args, results := make([]float64, len(sets)), constantSet(0)
		for call := range calls {
			rest := call
			for index, set := range sets {
				count := bits.OnesCount64(uint64(set))
				choice := rest % count
				rest /= count
				for range choice {
					set &= set - 1
				}
				args[index] = constants.constants[bits.TrailingZeros64(uint64(set))]
			}
			result, ok := constantResult(expr.Function, args)
			value := constants.only(result)
			if !ok || value == 0 {
				return 0
			}
			results |= value
		}
		return results
	}
	return 0
}

func constantResult(function resource.RuntimeFunction, args []float64) (float64, bool) {
	truth := false
	switch function {
	case resource.RuntimeFunctionAdd:
		sum := 0.0
		for _, arg := range args {
			sum += arg
		}
		return sum, true
	case resource.RuntimeFunctionAnd:
		truth = !slices.Contains(args, 0)
	case resource.RuntimeFunctionOr:
		truth = slices.ContainsFunc(args, func(arg float64) bool { return arg != 0 })
	case resource.RuntimeFunctionNot:
		truth = args[0] == 0
	case resource.RuntimeFunctionEqual:
		truth = args[0] == args[1]
	case resource.RuntimeFunctionNotEqual:
		truth = args[0] != args[1]
	case resource.RuntimeFunctionLess:
		truth = args[0] < args[1]
	case resource.RuntimeFunctionLessOr:
		truth = args[0] <= args[1]
	case resource.RuntimeFunctionGreater:
		truth = args[0] > args[1]
	case resource.RuntimeFunctionGreaterOr:
		truth = args[0] >= args[1]
	default:
		return 0, false
	}
	if truth {
		return 1, true
	}
	return 0, true
}

// constantsWithin returns what is known at the start of every block. Only the
// blocks made for the loop have all their ways in: an outer loop still being
// lowered can bring anything back changed to the others, and an earlier goto can
// enter the loop there.
func (l *lowerer) constantsWithin(before int) *branchConstants {
	constants := &branchConstants{tested: l.testedSlots(), constants: []float64{0, 1}, entered: map[int]localConstants{}}
	pending := map[int]bool{}
	for id := range before {
		constants.entered[id], pending[id] = make(localConstants, len(constants.tested)), true
	}
	order := diagnosticBlockOrder(l.builder.Function())
	for len(pending) != 0 {
		for _, block := range order {
			if !pending[block.ID] {
				continue
			}
			delete(pending, block.ID)
			known := slices.Clone(constants.entered[block.ID])
			for _, instruction := range block.Instructions {
				if store, ok := instruction.(ir.Store); ok {
					constants.store(known, store)
				}
			}
			constants.follow(known, block.Terminator, func(target int, known localConstants) {
				if known.enter(constants.entered, target) {
					pending[target] = true
				}
			})
		}
	}
	return constants
}

// testedSlots numbers the slots whose values can decide a branch.
func (l *lowerer) testedSlots() map[localSlot]int {
	tested := map[localSlot]int{}
	var test func(ir.Expr)
	test = func(expr ir.Expr) {
		switch expr := expr.(type) {
		case ir.Load:
			if place, ok := expr.Place.(ir.LocalPlace); ok {
				slot := localSlot{place.ID, place.Offset}
				if _, known := tested[slot]; !known {
					tested[slot] = len(tested)
				}
			}
		case ir.RuntimeCall:
			for _, arg := range expr.Args {
				test(arg)
			}
		}
	}
	blocks := l.builder.Function().Blocks
	for _, block := range blocks {
		switch terminator := block.Terminator.(type) {
		case ir.Branch:
			test(terminator.Condition)
		case ir.Switch:
			test(terminator.Value)
		}
	}
	for size := -1; size != len(tested); {
		size = len(tested)
		for _, block := range slices.Backward(blocks) {
			for _, instruction := range slices.Backward(block.Instructions) {
				if store, ok := instruction.(ir.Store); ok {
					if place, ok := store.Place.(ir.LocalPlace); ok {
						if _, known := tested[localSlot{place.ID, place.Offset}]; known {
							test(store.Value)
						}
					}
				}
			}
		}
	}
	return tested
}

// enter adds what another way into a block allows and reports whether the block is
// new or knows less than before.
func (known localConstants) enter(entered map[int]localConstants, target int) bool {
	before, seen := entered[target]
	if !seen {
		entered[target] = slices.Clone(known)
		return true
	}
	changed := false
	for index, set := range before {
		merged := set | known[index]
		if known[index] == 0 {
			merged = 0
		}
		if set != 0 && merged != set {
			before[index] = merged
			changed = true
		}
	}
	return changed
}

// follow visits the blocks a terminator can lead to.
func (constants *branchConstants) follow(known localConstants, terminator ir.Terminator, visit func(int, localConstants)) {
	var condition ir.Expr
	var targets func(float64) int
	switch terminator := terminator.(type) {
	case ir.Switch:
		condition = terminator.Value
		targets = func(value float64) int {
			for _, item := range terminator.Cases {
				if item.Value == value {
					return item.Target
				}
			}
			return terminator.Default
		}
	case ir.Branch:
		condition = terminator.Condition
		targets = func(value float64) int {
			if value == 0 {
				return terminator.False
			}
			return terminator.True
		}
	}
	if known != nil && condition != nil {
		load, _ := condition.(ir.Load)
		place, local := load.Place.(ir.LocalPlace)
		index := constants.tested[localSlot{place.ID, place.Offset}]
		set := constants.values(known, condition)
		if _, branch := terminator.(ir.Branch); branch && local && set == 0 {
			set = falseOrTrue
		}
		for rest := set; rest != 0; rest &= rest - 1 {
			value := constants.constants[bits.TrailingZeros64(uint64(rest))]
			if local {
				// A condition kept in a variable is known on either side.
				known[index] = constants.only(value)
			}
			visit(targets(value), known)
		}
		if set != 0 {
			return
		}
	}
	for _, target := range terminatorTargets(terminator) {
		visit(target, known)
	}
}

func terminatorTargets(terminator ir.Terminator) []int {
	switch value := terminator.(type) {
	case ir.Jump:
		return []int{value.Target}
	case ir.Branch:
		return []int{value.True, value.False}
	case ir.Switch:
		targets := []int{value.Default}
		for _, item := range value.Cases {
			targets = append(targets, item.Target)
		}
		return targets
	}
	return nil
}

// dropPass forgets everything that only existed in the pass just lowered.
func (l *lowerer) dropPass(region *loopRegion, scope int) {
	l.targetUses = l.targetUses[:region.uses]
	kept := l.targetAdds[:region.adds:region.adds]
	pending := append([]targetAdd(nil), l.targetAdds[region.adds:]...)
	for position := 0; position < len(pending); position++ {
		add := pending[position]
		if !l.dependsOnPass(region, add) {
			kept = append(kept, add)
			continue
		}
		add.remove(add.index)
		for later := position + 1; later < len(pending); later++ {
			if pending[later].history == add.history && pending[later].index > add.index {
				pending[later].index--
			}
		}
	}
	l.targetAdds = kept

	function := l.builder.Function()
	free := map[int]bool{}
	for _, id := range region.reused {
		free[id] = l.isPassLocal(region, id)
	}
	length := region.locals
	for id := region.locals; id < len(function.Locals); id++ {
		if l.isPassLocal(region, id) {
			free[id] = true
		} else {
			length = id + 1
		}
	}
	for key, pool := range l.localPool {
		remaining := pool[:0]
		for _, id := range pool {
			if id < region.locals && !free[id] {
				remaining = append(remaining, id)
			}
		}
		l.localPool[key] = remaining
	}
	if l.localPool == nil {
		l.localPool = map[string][]int{}
	}
	for id := length - 1; id >= 0; id-- {
		if free[id] {
			l.forgetLocal(id)
			key := localTypePoolKey(function.Locals[id])
			l.localPool[key] = append(l.localPool[key], id)
		}
	}
	for id := length; id < len(function.Locals); id++ {
		l.forgetLocal(id)
	}
	l.builder.TruncateLocals(length)
	region.reused = nil
	if len(l.localScopes) != 0 {
		last := len(l.localScopes) - 1
		l.localScopes[last] = l.localScopes[last][:scope]
	}
}

func (l *lowerer) forgetLocal(id int) {
	delete(l.staticLocals, id)
	delete(l.keptLocals, id)
	delete(l.ownedLocals, id)
	delete(l.indexCells, id)
}

func (l *lowerer) openLabels() []*ir.Block {
	var blocks []*ir.Block
	for _, frame := range l.frames {
		for _, block := range frame.gotoTargets {
			if block != l.current() && block.Terminator == nil && len(block.Instructions) == 0 {
				blocks = append(blocks, block)
			}
		}
	}
	return blocks
}

// prepareGotoLoops finds the statements a backward goto repeats.
func (l *lowerer) prepareGotoLoops(frame *lowerFrame, body *ast.BlockStmt) {
	labels := map[types.Object]*ast.LabeledStmt{}
	ast.Inspect(body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.LabeledStmt:
			labels[frame.pkg.TypesInfo.Defs[node.Label]] = node
		case *ast.BranchStmt:
			if node.Tok != token.GOTO {
				return true
			}
			if label := labels[frame.pkg.TypesInfo.Uses[node.Label]]; label != nil {
				if l.gotoLoops == nil {
					l.gotoLoops = map[*ast.LabeledStmt]token.Pos{}
				}
				l.gotoLoops[label] = node.Pos()
			}
		}
		return true
	})
}

func (l *lowerer) stmts(stmts []ast.Stmt) {
	for index := 0; index < len(stmts); index++ {
		if l.unreachable(stmts[index:]) {
			continue
		}
		end := index
		for next := index; next <= end; next++ {
			labeled, ok := stmts[next].(*ast.LabeledStmt)
			if !ok {
				continue
			}
			for last := l.gotoLoops[labeled]; end+1 < len(stmts) && stmts[end+1].Pos() <= last; {
				end++
			}
		}
		if labeled, ok := stmts[index].(*ast.LabeledStmt); !ok || l.gotoLoops[labeled] == token.NoPos {
			l.stmt(stmts[index])
			continue
		}
		loop := stmts[index : end+1]
		l.settle(stmts[index], func() {
			for index, stmt := range loop {
				if !l.unreachable(loop[index:]) {
					l.stmt(stmt)
				}
			}
		})
		index = end
	}
}

func targetLocals(value any) map[int]bool {
	ids := map[int]bool{}
	collectTargetLocals(value, ids)
	return ids
}

func collectTargetLocals(value any, ids map[int]bool) {
	switch value := value.(type) {
	case []ir.Place:
		for _, place := range value {
			collectLocalIDsPlace(place, ids)
		}
	case lowerValue:
		collectValueLocals(value, ids)
	case *staticCallable:
		collectCallableLocals(value, ids, map[*staticCallable]bool{})
	}
}

// collectVariantLocals collects the storage of a variant. One without a history
// is no variable, which would answer for its targets itself.
func collectVariantLocals[T any](variant *finiteVariant[T], ids map[int]bool) {
	collectValueLocals(variant.tag, ids)
	if variant.history == nil {
		for _, target := range variant.alternatives {
			collectTargetLocals(target, ids)
		}
	}
}

// collectValueLocals collects the storage of a value itself, not what its
// pointers refer to.
func collectValueLocals(value lowerValue, ids map[int]bool) {
	for _, slot := range value.slots {
		collectLocalIDsExpr(slot, ids)
	}
	for _, place := range value.places {
		collectLocalIDsPlace(place, ids)
	}
	if value.pointer != nil {
		collectVariantLocals(&value.pointer.finiteVariant, ids)
	}
	if value.aggregatePointer != nil {
		collectVariantLocals(value.aggregatePointer, ids)
	}
	if value.containerVariant != nil {
		collectVariantLocals(value.containerVariant, ids)
	}
	if value.interface_ != nil {
		collectValueLocals(value.interface_.tag, ids)
		for _, payload := range value.interface_.alternatives {
			collectValueLocals(payload, ids)
		}
	}
	if value.persistentPointer != nil {
		collectValueLocals(value.persistentPointer.handle, ids)
	}
	if value.aggregate != nil {
		for _, field := range value.aggregate.fields {
			collectValueLocals(field, ids)
		}
	}
	if container := value.container; container != nil {
		if container.dataLocal != nil {
			ids[container.dataLocal.ID] = true
		}
		if container.memoryBaseExpr != nil {
			collectLocalIDsExpr(container.memoryBaseExpr, ids)
		}
		if container.memoryEntity != nil {
			collectLocalIDsExpr(container.memoryEntity, ids)
		}
	}
	if value.variadic != nil {
		for _, argument := range value.variadic.arguments() {
			collectValueLocals(argument, ids)
		}
	}
	if value.callable != nil {
		collectCallableLocals(value.callable, ids, map[*staticCallable]bool{})
	}
	if value.callableArray != nil {
		for _, element := range value.callableArray.elements {
			collectCallableLocals(element, ids, map[*staticCallable]bool{})
		}
	}
}

func collectCallableLocals(callable *staticCallable, ids map[int]bool, visited map[*staticCallable]bool) {
	if callable == nil || visited[callable] {
		return
	}
	visited[callable] = true
	collectVariantLocals(&callable.finiteVariant, ids)
	if callable.receiver != nil {
		collectValueLocals(callable.receiver.value, ids)
		collectCallableLocals(callable.receiver.callable, ids, visited)
	}
	for _, value := range callable.captures {
		collectValueLocals(value, ids)
	}
	for _, captured := range callable.callables {
		collectCallableLocals(captured, ids, visited)
	}
	for _, operand := range callable.operands() {
		collectValueLocals(operand, ids)
	}
}

// adopt gives a variable its own copy of the run-time indexes in an address.
// The indexes belong to the statement that computed the address and change when
// it runs again; with moves set they can change at any time. split lists the
// indexes of a target and rebuilds it with others.
func adopt[T any](l *lowerer, variant *finiteVariant[T], value T, moves bool, split func(T) ([]ir.Expr, func([]ir.Expr) T), same func(T, T) bool, node ast.Node) T {
	indexes, rebuild := split(value)
	outlives, dynamic := l.outlives(variant.history), moves
	for _, index := range indexes {
		if _, constant := index.(ir.Const); !constant {
			dynamic = dynamic || outlives || l.readsIndexCell(index)
		}
	}
	if !dynamic {
		return value
	}
	for _, candidate := range variant.alternatives {
		known, _ := split(candidate)
		cells, sources, ok := l.matchIndexCells(known, indexes)
		if !ok || !same(candidate, rebuild(known)) {
			continue
		}
		if len(cells) > 1 {
			for position, source := range sources {
				sources[position] = l.materialize("pointer.index", scalarValue(source, types.Typ[types.Int]), node).slots[0]
			}
		}
		for position, cell := range cells {
			l.store(cell, scalarValue(sources[position], types.Typ[types.Int]), node)
		}
		return candidate
	}
	owned := make([]ir.Expr, len(indexes))
	for position, index := range indexes {
		owned[position] = index
		if _, constant := index.(ir.Const); constant {
			continue
		}
		known := 0
		for known < position && !reflect.DeepEqual(indexes[known], index) {
			known++
		}
		if known < position {
			owned[position] = owned[known]
			continue
		}
		cell := l.own(variant.history, func() lowerValue { return l.alloc("pointer.index", types.Typ[types.Int]) })
		l.store(cell, scalarValue(index, types.Typ[types.Int]), node)
		if l.indexCells == nil {
			l.indexCells = map[int]bool{}
		}
		l.indexCells[cell.places[0].(ir.LocalPlace).ID] = true
		owned[position] = cell.slots[0]
	}
	return rebuild(owned)
}

func (l *lowerer) adoptPlaces(variant *finiteVariant[[]ir.Place], places []ir.Place, node ast.Node) []ir.Place {
	return adopt(l, variant, places, false, splitPlaces, samePlaces, node)
}

func (l *lowerer) adoptPersistentPointer(variant *finiteVariant[lowerValue], value lowerValue, node ast.Node) lowerValue {
	if value.persistentPointer == nil || len(value.persistentPointer.handle.slots) != 1 {
		return value
	}
	split := func(value lowerValue) ([]ir.Expr, func([]ir.Expr) lowerValue) {
		if value.persistentPointer == nil {
			return nil, nil
		}
		return value.persistentPointer.handle.slots, func(indexes []ir.Expr) lowerValue {
			pointer := *value.persistentPointer
			pointer.handle.slots, pointer.handle.places = indexes, loadedPlaces(indexes)
			pointer.owned = false
			value.persistentPointer = &pointer
			return value
		}
	}
	same := func(left, right lowerValue) bool {
		return left.persistentPointer.storage == right.persistentPointer.storage && left.persistentPointer.target == right.persistentPointer.target
	}
	// A handle in memory changes when that memory is written.
	moves := !value.persistentPointer.owned && !dependsOnLocalsOnly(value.persistentPointer.handle.slots[0])
	return adopt(l, variant, value, moves, split, same, node)
}

func (l *lowerer) adoptContainer(variant *finiteVariant[lowerValue], value lowerValue, node ast.Node) lowerValue {
	split := func(value lowerValue) ([]ir.Expr, func([]ir.Expr) lowerValue) {
		container := *value.container
		indexes, places := splitPlaces(value.places)
		if container.memoryBaseExpr != nil {
			indexes = append(indexes, container.memoryBaseExpr)
		}
		if container.memoryEntity != nil {
			indexes = append(indexes, container.memoryEntity)
		}
		return indexes, func(indexes []ir.Expr) lowerValue {
			if container.memoryEntity != nil {
				container.memoryEntity = indexes[len(indexes)-1]
				indexes = indexes[:len(indexes)-1]
			}
			if container.memoryBaseExpr != nil {
				container.memoryBaseExpr = indexes[len(indexes)-1]
				indexes = indexes[:len(indexes)-1]
			}
			value.places = places(indexes)
			value.slots = make([]ir.Expr, len(value.places))
			for slot, place := range value.places {
				value.slots[slot] = ir.Load{Place: place}
			}
			value.container = &container
			return value
		}
	}
	return adopt(l, variant, value, false, split, sameContainerBacking, node)
}

func splitPlaces(places []ir.Place) ([]ir.Expr, func([]ir.Expr) []ir.Place) {
	var indexes []ir.Expr
	for _, place := range places {
		if index, _ := placeIndex(place); index != nil {
			indexes = append(indexes, index)
		}
	}
	return indexes, func(indexes []ir.Expr) []ir.Place {
		result := append([]ir.Place(nil), places...)
		next := 0
		for slot, place := range places {
			if index, rebuild := placeIndex(place); index != nil {
				result[slot] = rebuild(indexes[next])
				next++
			}
		}
		return result
	}
}

func loadedPlaces(slots []ir.Expr) []ir.Place {
	places := make([]ir.Place, len(slots))
	for slot, value := range slots {
		load, ok := value.(ir.Load)
		if !ok {
			return nil
		}
		places[slot] = load.Place
	}
	return places
}

func placeIndex(place ir.Place) (ir.Expr, func(ir.Expr) ir.Place) {
	switch place := place.(type) {
	case ir.IndexedLocalPlace:
		return place.Index, func(index ir.Expr) ir.Place { place.Index = index; return place }
	case ir.MemoryPlace:
		return place.Index, func(index ir.Expr) ir.Place { place.Index = index; return place }
	}
	return nil, nil
}

func (l *lowerer) readsIndexCell(index ir.Expr) bool {
	return readsLocal(index, l.indexCells)
}

// readsLocal reports whether index reads one of locals.
func readsLocal(index ir.Expr, locals map[int]bool) bool {
	if len(locals) == 0 {
		return false
	}
	ids := map[int]bool{}
	collectLocalIDsExpr(index, ids)
	for id := range ids {
		if locals[id] {
			return true
		}
	}
	return false
}

// matchIndexCells pairs the cells that hold the indexes of a known target with
// the indexes to store in them.
func (l *lowerer) matchIndexCells(known, indexes []ir.Expr) ([]lowerValue, []ir.Expr, bool) {
	if len(known) != len(indexes) {
		return nil, nil, false
	}
	var cells []lowerValue
	var sources []ir.Expr
	for position, index := range indexes {
		if _, constant := index.(ir.Const); constant {
			if !reflect.DeepEqual(known[position], index) {
				return nil, nil, false
			}
			continue
		}
		load, ok := known[position].(ir.Load)
		if !ok {
			return nil, nil, false
		}
		local, ok := load.Place.(ir.LocalPlace)
		if !ok || !l.indexCells[local.ID] {
			return nil, nil, false
		}
		paired := -1
		for candidate, cell := range cells {
			if samePlace(cell.places[0], local) {
				paired = candidate
			}
		}
		if paired >= 0 {
			if !reflect.DeepEqual(sources[paired], index) {
				return nil, nil, false
			}
			continue
		}
		cells = append(cells, lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{load}, places: []ir.Place{local}})
		sources = append(sources, index)
	}
	return cells, sources, len(cells) != 0
}

// adoptable reports whether a copy of the receiver of a catalog method lasts
// longer than the pass being lowered. A container of the pass does not.
func (l *lowerer) adoptable(receiver lowerValue) bool {
	if receiver.container != nil || receiver.stream != nil {
		return false
	}
	ids := map[int]bool{}
	if receiver.containerVariant == nil {
		collectValueLocals(receiver, ids)
		return len(ids) != 0
	}
	for _, container := range receiver.containerVariant.alternatives {
		collectValueLocals(container, ids)
	}
	region := l.regions[len(l.regions)-1]
	for id := range ids {
		if l.isPassLocal(region, id) {
			return false
		}
	}
	return true
}

// adoptReceiver gives a function variable its own copy of a bound receiver. The
// receiver belongs to the method value expression and changes when it runs again,
// or to another function variable and changes with that one.
func (l *lowerer) adoptReceiver(destination, source *staticCallable, node ast.Node) *staticCallable {
	if source.receiver == nil || source.receiver.callable != nil {
		return source
	}
	receiver, owner := source.receiver.value, destination.history
	switch outlives := l.outlives(owner); {
	case outlives && (source.function != nil || l.adoptable(receiver)):
	case source.receiverOwner == nil || source.receiverOwner == owner:
		return source
	case outlives:
		owner = nil
	}
	for _, candidate := range destination.alternatives {
		if owner != nil && candidate.receiverOwner == owner && candidate.function == source.function && candidate.identity == source.identity && sameTypeSubstitutions(candidate.substitutions, source.substitutions) {
			l.storeDescriptor(candidate.receiver.value, receiver, node)
			return candidate
		}
	}
	value := l.own(owner, func() lowerValue {
		return l.newDescriptorCell("bound.receiver", receiver.type_, node)
	})
	l.storeDescriptor(value, receiver, node)
	owned := *source
	owned.receiver = &callArgument{value: value}
	owned.receiverOwner = owner
	return &owned
}

// freezePlaces copies the indexes for which moves returns true, because the
// variables they read can be assigned again while the address is still in use.
func (l *lowerer) freezePlaces(places []ir.Place, moves func(ir.Expr) bool, node ast.Node) []ir.Place {
	indexes, rebuild := splitPlaces(places)
	frozen := false
	copies := append([]ir.Expr(nil), indexes...)
	for position, index := range indexes {
		if !moves(index) {
			continue
		}
		known := 0
		for known < position && !reflect.DeepEqual(indexes[known], index) {
			known++
		}
		if known < position {
			copies[position] = copies[known]
		} else {
			copies[position] = l.materialize("pointer.index", scalarValue(index, types.Typ[types.Int]), node).slots[0]
		}
		frozen = true
	}
	if !frozen {
		return places
	}
	return rebuild(copies)
}

// sameAddress compares two addresses at run time when an index decides.
func (l *lowerer) sameAddress(left, right []ir.Place, node ast.Node) ir.Expr {
	if samePlaces(left, right) {
		return ir.Const{Value: 1}
	}
	if len(left) == 0 || len(left) != len(right) {
		return nil
	}
	leftBase, leftOffset := l.placeOffset(left[0], node)
	rightBase, rightOffset := l.placeOffset(right[0], node)
	_, leftFixed := leftOffset.(ir.Const)
	_, rightFixed := rightOffset.(ir.Const)
	if leftBase != rightBase || leftFixed && rightFixed && leftOffset != rightOffset {
		return nil
	}
	return l.pure(resource.RuntimeFunctionEqual, node, leftOffset, rightOffset)
}

func (l *lowerer) placeOffset(place ir.Place, node ast.Node) (base any, offset ir.Expr) {
	local := func(id int, offset ir.Expr) (any, ir.Expr) {
		if static := l.staticLocals[id]; static != nil {
			return static.variable, l.addOffsets(static.offset, offset, node)
		}
		return id, offset
	}
	switch place := place.(type) {
	case ir.LocalPlace:
		return local(place.ID, ir.Const{Value: float64(place.Offset)})
	case ir.IndexedLocalPlace:
		return local(place.ID, l.linearOffset(place.Index, place.Stride, place.Base+place.Offset, node))
	case ir.MemoryPlace:
		return place.Storage, l.linearOffset(place.Index, max(place.Stride, 1), place.Offset, node)
	}
	return nil, nil
}

func (l *lowerer) linearOffset(index ir.Expr, stride, offset int, node ast.Node) ir.Expr {
	if value, constant := index.(ir.Const); constant {
		return ir.Const{Value: value.Value*float64(stride) + float64(offset)}
	}
	if stride != 1 {
		index = l.pure(resource.RuntimeFunctionMultiply, node, index, ir.Const{Value: float64(stride)})
	}
	return l.addOffsets(index, ir.Const{Value: float64(offset)}, node)
}

func (l *lowerer) addOffsets(left, right ir.Expr, node ast.Node) ir.Expr {
	a, leftFixed := left.(ir.Const)
	b, rightFixed := right.(ir.Const)
	switch {
	case leftFixed && rightFixed:
		return ir.Const{Value: a.Value + b.Value}
	case leftFixed && a.Value == 0:
		return right
	case rightFixed && b.Value == 0:
		return left
	}
	return l.pure(resource.RuntimeFunctionAdd, node, left, right)
}

// detachTargets copies a pointer or container read from a variable that an
// earlier target of the same assignment is about to change.
func (l *lowerer) detachTargets(name string, value lowerValue, targets []ast.Expr, destinations []lowerValue, node ast.Node) lowerValue {
	for index, target := range targets {
		destination := destinations[index]
		if identifier, ok := target.(*ast.Ident); ok {
			destination, _ = l.lookup(l.pkg.TypesInfo.ObjectOf(identifier))
		}
		same := func(part lowerValue) bool {
			return value.pointer != nil && value.pointer == part.pointer || value.aggregatePointer != nil && value.aggregatePointer == part.aggregatePointer ||
				value.containerVariant != nil && value.containerVariant == part.containerVariant
		}
		switch changed := l.changes(destination, same); {
		case changed && value.pointer != nil:
			return l.copyPointerValue(name, value, node)
		case changed && value.aggregatePointer != nil:
			return l.copyAggregatePointerValue(name, value, node)
		case changed && value.containerVariant != nil:
			return l.copyContainerValue(name, value, node)
		}
	}
	return value
}

// detachDestination does the same for the pointer or the entity view a target is
// written through.
func (l *lowerer) detachDestination(destination lowerValue, targets []ast.Expr, destinations []lowerValue, node ast.Node) lowerValue {
	if destination.pointerLoad != nil {
		load := *destination.pointerLoad
		load.pointer = l.detachTargets("assignment.target", lowerValue{type_: types.NewPointer(load.pointee), pointer: load.pointer}, targets, destinations, node).pointer
		destination.pointerLoad = &load
	}
	if destination.aggregateLoad != nil {
		load := *destination.aggregateLoad
		load.pointer = l.detachTargets("assignment.target", lowerValue{aggregatePointer: load.pointer}, targets, destinations, node).aggregatePointer
		destination.aggregateLoad = &load
	}
	if destination.entityField {
		return l.detachEntityField(destination, targets, destinations, node)
	}
	return destination
}

func (l *lowerer) detachEntityField(destination lowerValue, targets []ast.Expr, destinations []lowerValue, node ast.Node) lowerValue {
	written := map[int]bool{}
	for index, target := range targets {
		earlier := destinations[index]
		if identifier, ok := target.(*ast.Ident); ok {
			earlier, _ = l.lookup(l.pkg.TypesInfo.ObjectOf(identifier))
		}
		collectWrittenLocals(earlier, written)
	}
	moves := func(index ir.Expr) bool { return readsLocal(index, written) }
	destination.places = l.freezePlaces(destination.places, moves, node)
	if destination.interface_ != nil {
		destination.interface_ = l.freezeInterface(destination.interface_, moves, node)
	}
	return destination
}

// collectWrittenLocals adds the locals an assignment to destination writes.
func collectWrittenLocals(destination lowerValue, ids map[int]bool) {
	for _, place := range destination.places {
		switch place := place.(type) {
		case ir.LocalPlace:
			ids[place.ID] = true
		case ir.IndexedLocalPlace:
			ids[place.ID] = true
		}
	}
}

// freezeInterface does what freezePlaces does for the tag and the handles of an
// interface kept in memory.
func (l *lowerer) freezeInterface(field *interfaceValue, moves func(ir.Expr) bool, node ast.Node) *interfaceValue {
	frozen := *field
	frozen.alternatives = slices.Clone(field.alternatives)
	cells := []*lowerValue{&frozen.rawTag}
	for index := range frozen.alternatives {
		payload := &frozen.alternatives[index]
		if payload.persistentPointer != nil {
			pointer := *payload.persistentPointer
			payload.persistentPointer = &pointer
			payload = &pointer.handle
		}
		cells = append(cells, payload)
	}
	places := make([]ir.Place, len(cells))
	for index, cell := range cells {
		places[index] = cell.places[0]
	}
	for index, place := range l.freezePlaces(places, moves, node) {
		cells[index].places, cells[index].slots = []ir.Place{place}, []ir.Expr{ir.Load{Place: place}}
	}
	return &frozen
}

// changes reports whether an assignment to destination can change a variable for
// which selected returns true. Through a pointer it can be any.
func (l *lowerer) changes(destination lowerValue, selected func(lowerValue) bool) bool {
	if destination.aggregateLoad != nil {
		return isPointerType(destination.type_) || isContainerType(destination.type_) || l.containsAggregateDescriptor(destination.type_)
	}
	return selected(destination) || destination.aggregate != nil && slices.ContainsFunc(destination.aggregate.fields, func(field lowerValue) bool { return l.changes(field, selected) })
}

func (l *lowerer) loopVariables(statement *ast.ForStmt) []types.Object {
	assignment, ok := statement.Init.(*ast.AssignStmt)
	if !ok || assignment.Tok != token.DEFINE {
		return nil
	}
	var variables []types.Object
	for _, target := range assignment.Lhs {
		if identifier, ok := target.(*ast.Ident); ok {
			variables = append(variables, l.pkg.TypesInfo.Defs[identifier])
		}
	}
	return variables
}

// copyPointerVariable copies a pointer into a new variable. A pointer read from
// level memory is normally kept as the number stored there; a variable that is
// assigned again gets a set of targets, so it can refer to any variable later.
func (l *lowerer) copyPointerVariable(object types.Object, name string, source lowerValue, node ast.Node) lowerValue {
	if source.persistentPointer != nil && l.frames[len(l.frames)-1].reboundValues[object] {
		source = l.finitePersistentPointer(source, node)
	}
	return l.fixPointer(object, l.copyPointerValue(name, source, node))
}

// fixPointer notes whether anything can assign object, the variable of pointer,
// after its declaration.
func (l *lowerer) fixPointer(object types.Object, pointer lowerValue) lowerValue {
	frame := l.frames[len(l.frames)-1]
	if history := pointerHistory(pointer); history != nil {
		history.fixed = !frame.reboundValues[object] && !frame.addressedValues[object]
	}
	return pointer
}

func pointerHistory(value lowerValue) *targetHistory {
	switch {
	case value.pointer != nil:
		return value.pointer.history
	case value.aggregatePointer != nil:
		return value.aggregatePointer.history
	}
	return nil
}

// canChange reports whether pointer is kept in a variable that can be assigned
// while an argument still uses it.
func canChange(pointer lowerValue) bool {
	history := pointerHistory(pointer)
	return history != nil && !history.fixed
}
