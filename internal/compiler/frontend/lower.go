package frontend

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"maps"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"

	"github.com/WindowsSov8forUs/sonolus-core-go/core/resource"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/catalog"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/intrinsic"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/ir"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/mode"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/source"
)

type lowerValue struct {
	type_                  types.Type
	slots                  []ir.Expr
	places                 []ir.Place
	multi                  []lowerValue
	container              *containerValue
	variadic               *variadicValue
	entity                 *entityReferenceValue
	entityField            bool
	callable               *staticCallable
	callableArray          *callableArrayValue
	stream                 *streamValue
	pointer                *pointerValue
	persistentPointer      *persistentPointerValue
	pointerLoad            *pointerLoad
	nilPointer             bool
	interface_             *interfaceValue
	containerVariant       *finiteVariant[lowerValue]
	aggregate              *aggregateValue
	aggregatePointer       *finiteVariant[lowerValue]
	aggregateLoad          *aggregatePointerLoadValue
	levelGlobal            *levelGlobalValue
	static                 *staticPlace
	isCurrentEntity        bool
	isCurrentEntityBaseVal bool
	poisoned               bool
}

type aggregateValue struct {
	fields []lowerValue
}

type aggregatePointerLoadValue struct {
	pointer *finiteVariant[lowerValue]
	path    []aggregatePointerPathStep
}

type aggregatePointerPathStep struct {
	index     int
	dynamic   lowerValue
	isDynamic bool
}

type callableArrayValue struct {
	element   types.Type
	elements  []*staticCallable
	immutable bool
}

type finiteVariant[T any] struct {
	alternatives []T
	tag          lowerValue
	history      *targetHistory
	poisoned     bool
}

func newFiniteVariant[T any](l *lowerer, name string, node ast.Node) finiteVariant[T] {
	tag := l.allocZeroed(name, types.Typ[types.Int], node)
	l.store(tag, scalarValue(ir.Const{Value: -1}, types.Typ[types.Int]), node)
	return finiteVariant[T]{tag: tag, history: l.newTargetHistory(tag)}
}

func (variant *finiteVariant[T]) add(value T, equal func(T, T) bool) (int, bool) {
	for index, candidate := range variant.alternatives {
		if equal(candidate, value) {
			return index, true
		}
	}
	if len(variant.alternatives) >= 256 {
		return -1, false
	}
	variant.alternatives = append(variant.alternatives, value)
	return len(variant.alternatives) - 1, true
}

func indexedCallableVariant(l *lowerer, callables []*staticCallable, tag lowerValue, node ast.Node) *staticCallable {
	if len(callables) > 256 {
		l.errorAt(node, "finite callable variant exceeds 256 alternatives")
		return &staticCallable{finiteVariant: finiteVariant[*staticCallable]{tag: tag}}
	}
	return &staticCallable{finiteVariant: finiteVariant[*staticCallable]{
		alternatives: append([]*staticCallable(nil), callables...),
		tag:          tag,
	}}
}

func (l *lowerer) newCallableCell(name string, callable *staticCallable, node ast.Node) *staticCallable {
	variant := newFiniteVariant[*staticCallable](l, name+".callable", node)
	cell := &staticCallable{finiteVariant: variant}
	if callable != nil {
		l.storeCallableCell(cell, callable, node)
	}
	return cell
}

func (l *lowerer) storeCallableCell(destination, source *staticCallable, node ast.Node) {
	if destination == nil || destination.tag.type_ == nil {
		l.errorAt(node, "callable assignment target is not a mutable local or parameter")
		return
	}
	if source == nil {
		l.errorAt(node, "callable assignment requires a statically finite source")
		return
	}
	if destination == source {
		return
	}
	if source.poisoned {
		destination.poisoned = true
		return
	}
	if source.tag.type_ == nil {
		source = l.adoptReceiver(destination, source, node)
		index, added := destination.include(l, source, sameCallable)
		if !added {
			l.errorAt(node, "finite callable variable exceeds 256 alternatives")
			return
		}
		if destination.resultType == nil {
			destination.resultType = source.resultType
		}
		l.store(destination.tag, scalarValue(ir.Const{Value: float64(index)}, types.Typ[types.Int]), node)
		return
	}
	alternatives := source.targets(l, node)
	if len(alternatives) == 0 {
		l.store(destination.tag, scalarValue(ir.Const{Value: -1}, types.Typ[types.Int]), node)
		return
	}
	tag := l.materialize("callable.assign.tag", source.tag, node)
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(alternatives))
	cases := make([]ir.SwitchCase, len(blocks))
	for index := range blocks {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(tag.slots[0], cases, invalid)
	for index, alternative := range alternatives {
		l.setCurrent(blocks[index])
		l.storeCallableCell(destination, alternative, node)
		l.jump(merge)
	}
	l.setCurrent(invalid)
	l.store(destination.tag, scalarValue(ir.Const{Value: -1}, types.Typ[types.Int]), node)
	l.jump(merge)
	l.setCurrent(merge)
}

func callableArrayType(t types.Type) (*types.Array, bool) {
	if t == nil {
		return nil, false
	}
	array, ok := types.Unalias(t).Underlying().(*types.Array)
	return array, ok && isFunctionType(array.Elem())
}

func (l *lowerer) newCallableArray(name string, t types.Type, node ast.Node) lowerValue {
	array, ok := callableArrayType(t)
	if !ok {
		return lowerValue{}
	}
	result := lowerValue{type_: t, callableArray: &callableArrayValue{element: array.Elem(), elements: make([]*staticCallable, int(array.Len()))}}
	for index := range result.callableArray.elements {
		result.callableArray.elements[index] = l.newCallableCell(fmt.Sprintf("%s.%d", name, index), nil, node)
	}
	return result
}

func (l *lowerer) storeCallableArray(destination, source lowerValue, node ast.Node) {
	if destination.callableArray == nil || source.callableArray == nil || len(destination.callableArray.elements) != len(source.callableArray.elements) {
		l.errorAt(node, "callable array assignment requires identical fixed array types")
		return
	}
	if destination.callableArray.immutable {
		l.errorAt(node, "package callable arrays are immutable")
		return
	}
	for index := range destination.callableArray.elements {
		l.storeCallableCell(destination.callableArray.elements[index], source.callableArray.elements[index], node)
	}
}

func (l *lowerer) copyCallableArray(name string, source lowerValue, node ast.Node) lowerValue {
	result := l.newCallableArray(name, source.type_, node)
	l.storeCallableArray(result, source, node)
	return result
}

func (l *lowerer) rejectFunctionAssignment(node ast.Node) {
	l.errorAt(node, "a function can only be assigned in a statement of its own, to a local variable or an element of a local array")
}

func (l *lowerer) storeCallableArrayElement(array lowerValue, index lowerValue, callable *staticCallable, node ast.Node) {
	if array.callableArray == nil || len(index.slots) != 1 {
		l.rejectFunctionAssignment(node)
		return
	}
	if array.callableArray.immutable {
		l.errorAt(node, "package callable arrays are immutable")
		return
	}
	if constantIndex, constantOK := index.slots[0].(ir.Const); constantOK {
		position := int(constantIndex.Value)
		if float64(position) != constantIndex.Value || position < 0 || position >= len(array.callableArray.elements) {
			l.errorAt(node, "callable array index is out of bounds")
			return
		}
		l.storeCallableCell(array.callableArray.elements[position], callable, node)
		return
	}
	index = l.materialize("callable.array.assign.index", index, node)
	inBounds := l.pure(resource.RuntimeFunctionAnd, node,
		l.pure(resource.RuntimeFunctionGreaterOr, node, index.slots[0], ir.Const{}),
		l.pure(resource.RuntimeFunctionLess, node, index.slots[0], ir.Const{Value: float64(len(array.callableArray.elements))}))
	l.guard(node, inBounds)
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(array.callableArray.elements))
	cases := make([]ir.SwitchCase, len(blocks))
	for position := range blocks {
		blocks[position] = l.newBlock()
		cases[position] = ir.SwitchCase{Value: float64(position), Target: blocks[position].ID}
	}
	_ = l.builder.Switch(index.slots[0], cases, invalid)
	for position, block := range blocks {
		l.setCurrent(block)
		l.storeCallableCell(array.callableArray.elements[position], callable, node)
		l.jump(merge)
	}
	l.setCurrent(invalid)
	_ = l.builder.MarkUnreachable()
	l.setCurrent(merge)
}

func (l *lowerer) packageCallableArray(object types.Object, node ast.Node) (lowerValue, bool) {
	variable, ok := object.(*types.Var)
	if !ok || variable.Pkg() == nil || variable.IsField() {
		return lowerValue{}, false
	}
	if declaration := l.packagePointers[variable]; declaration != nil {
		l.usesPackageInitialization = l.usesPackageInitialization || declaration.RequiresInitialization
		storage, read, write := levelGlobalStorageAccess(declaration, l.mode, l.phase)
		return l.lowerPersistentPackagePointer(declaration, storage, read, write), true
	}
	if _, ok := callableArrayType(l.resolveType(variable.Type())); !ok {
		return lowerValue{}, false
	}
	owner := l.packages[variable.Pkg()]
	if owner == nil {
		return lowerValue{}, false
	}
	initializer, exists := variableInitializer(owner, variable)
	if !exists {
		l.errorAt(node, "package callable array %s requires a static initializer", variable.Name())
		return lowerValue{}, true
	}
	previous := l.pkg
	l.pkg = owner
	value := l.expr(initializer)
	l.pkg = previous
	if value.callableArray == nil {
		l.errorAt(node, "package callable array %s requires a statically finite initializer", variable.Name())
		return lowerValue{}, true
	}
	value.type_ = l.resolveType(variable.Type())
	value.callableArray.immutable = true
	return value, true
}

func (l *lowerer) lowerStaticRuntimeValue(value source.StaticValue, target types.Type, node ast.Node) (lowerValue, bool) {
	target = l.resolveType(target)
	switch value.Kind {
	case source.StaticConstant:
		expression, ok := constantExpr(value.Exact)
		if !ok {
			return lowerValue{}, false
		}
		return lowerValue{type_: target, slots: []ir.Expr{expression}}, true
	case source.StaticNil:
		return l.zeroRuntimeValue(target), true
	case source.StaticArray:
		array, ok := types.Unalias(target).Underlying().(*types.Array)
		if !ok || len(value.Elements) != int(array.Len()) {
			return lowerValue{}, false
		}
		result := lowerValue{type_: target}
		for _, element := range value.Elements {
			lowered, ok := l.lowerStaticRuntimeValue(element, array.Elem(), node)
			if !ok {
				return lowerValue{}, false
			}
			result.slots = append(result.slots, lowered.slots...)
		}
		return result, true
	case source.StaticStruct:
		structure, ok := types.Unalias(target).Underlying().(*types.Struct)
		if !ok {
			return lowerValue{}, false
		}
		fields := make(map[*types.Var]source.StaticValue, len(value.Fields))
		for _, field := range value.Fields {
			fields[field.Field] = field.Value
		}
		result := lowerValue{type_: target}
		for index := 0; index < structure.NumFields(); index++ {
			field := structure.Field(index)
			static, exists := fields[field]
			if !exists {
				return lowerValue{}, false
			}
			lowered, ok := l.lowerStaticRuntimeValue(static, field.Type(), node)
			if !ok {
				return lowerValue{}, false
			}
			result.slots = append(result.slots, lowered.slots...)
		}
		return result, true
	default:
		return lowerValue{}, false
	}
}

func (l *lowerer) packageStaticValue(object types.Object, node ast.Node) (lowerValue, bool) {
	variable, ok := object.(*types.Var)
	if !ok || variable.Pkg() == nil || variable.IsField() {
		return lowerValue{}, false
	}
	target := l.resolveType(variable.Type())
	if variable.Parent() != variable.Pkg().Scope() {
		return lowerValue{}, false
	}
	owner := l.packages[variable.Pkg()]
	if owner == nil {
		return lowerValue{}, false
	}
	storageType := target
	if p, ok := types.Unalias(target).(*types.Pointer); ok {
		storageType = p.Elem()
	}
	if handleStorage(storageType, false) && !resourceStruct(target) {
		l.errorAt(node, unsupportedHandle)
		return l.placeholderValue(target, node), true
	}
	if l.containsAggregateDescriptor(target) {
		l.errorAt(node, "%s", scopePackageDescriptorVarError(variable.Name()))
		return l.placeholderValue(target, node), true
	}
	switch underlying := types.Unalias(target).Underlying().(type) {
	case *types.Basic, *types.Struct:
	case *types.Array:
		if isFunctionType(underlying.Elem()) {
			return lowerValue{}, false
		}
	default:
		if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, target); bad {
			l.errorAt(node, "%s", msg)
			return l.placeholderValue(target, node), true
		}
		return lowerValue{}, false
	}
	binding, err := source.NewASTTracer(owner).EvalObject(variable)
	if err != nil {
		if resourceStruct(target) {
			l.errorAt(node, unsupportedHandle)
			return l.placeholderValue(target, node), true
		}
		l.errorAt(node, "%s", scopePackageConstInitError(variable.Name()))
		return l.placeholderValue(target, node), true
	}
	if binding.Value.Kind == source.StaticPointer && binding.Value.Pointer != nil && binding.Value.Pointer.Object != nil {
		if declaration := l.packageGlobals[binding.Value.Pointer.Object]; declaration != nil && len(binding.Value.Pointer.Path) == 0 {
			l.usesPackageInitialization = l.usesPackageInitialization || declaration.RequiresInitialization
			storage, read, write := levelGlobalStorageAccess(declaration, l.mode, l.phase)
			return l.lowerPersistentPackagePointer(declaration, storage, read, write), true
		}
	}
	value, ok := l.lowerStaticRuntimeValue(binding.Value, target, node)
	if !ok {
		if resourceStruct(target) {
			l.errorAt(node, unsupportedHandle)
		} else if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, target); bad {
			l.errorAt(node, "%s", msg)
		} else {
			l.errorAt(node, "%s", scopePackageConstInitError(variable.Name()))
		}
		return l.placeholderValue(target, node), true
	}
	value.static = &staticPlace{variable: variable, offset: ir.Const{}}
	return value, true
}

// staticPlace is the position of a value in a package variable. The variable has
// no storage in a callback: taking an address copies only the part addressed, and
// the position tells whether two such copies stand for the same address.
type staticPlace struct {
	variable *types.Var
	offset   ir.Expr
}

func (l *lowerer) staticPart(base *staticPlace, index ir.Expr, stride, offset int, node ast.Node) *staticPlace {
	if base == nil {
		return nil
	}
	return &staticPlace{variable: base.variable, offset: l.addOffsets(base.offset, l.linearOffset(index, stride, offset, node), node)}
}

func (l *lowerer) keepStatic(local lowerValue, static *staticPlace) {
	if l.staticLocals == nil {
		l.staticLocals = map[int]*staticPlace{}
	}
	l.staticLocals[local.places[0].(ir.LocalPlace).ID] = static
}

const immutablePackageError = "package static values are immutable in callbacks; copy the value to a local variable or use level storage"

func (l *lowerer) staticDestination(places []ir.Place) bool {
	if len(l.staticLocals) == 0 || len(places) == 0 {
		return false
	}
	switch p := places[0].(type) {
	case ir.LocalPlace:
		return l.staticLocals[p.ID] != nil
	case ir.IndexedLocalPlace:
		return l.staticLocals[p.ID] != nil
	}
	return false
}

// indexArithmeticConstantArray indexes a non-addressable array of one-slot
// constants that form an arithmetic progression, such as a resource handle
// array (IDs are consecutive in declaration order), as first + index*step
// instead of copying the whole table into temporary memory first.
func (l *lowerer) indexArithmeticConstantArray(base lowerValue, array *types.Array, index lowerValue, node *ast.IndexExpr) (lowerValue, bool) {
	length := int(array.Len())
	if len(base.places) != 0 || length < 2 || len(base.slots) != length || l.runtimeTypeOf(types.NewArray(array.Elem(), 1)).Slots != 1 {
		return lowerValue{}, false
	}
	if _, exists := l.entityBinding(array.Elem()); exists {
		return lowerValue{}, false
	}
	values := make([]float64, length)
	for position, slot := range base.slots {
		constant, ok := slot.(ir.Const)
		if !ok {
			return lowerValue{}, false
		}
		values[position] = constant.Value
	}
	step := values[1] - values[0]
	for position, value := range values {
		if values[0]+float64(position)*step != value {
			return lowerValue{}, false
		}
	}
	index = l.materialize("array.index", index, node.Index)
	inBounds := l.pure(resource.RuntimeFunctionAnd, node,
		l.pure(resource.RuntimeFunctionGreaterOr, node, index.slots[0], ir.Const{}),
		l.pure(resource.RuntimeFunctionLess, node, index.slots[0], ir.Const{Value: float64(length)}))
	l.guard(node, inBounds)
	offset := index.slots[0]
	if step != 1 {
		offset = l.pure(resource.RuntimeFunctionMultiply, node, offset, ir.Const{Value: step})
	}
	element := ir.Expr(offset)
	if values[0] != 0 {
		element = l.pure(resource.RuntimeFunctionAdd, node, ir.Const{Value: values[0]}, offset)
	}
	return lowerValue{type_: array.Elem(), slots: []ir.Expr{element}, entityField: base.entityField, static: l.staticPart(base.static, index.slots[0], 1, 0, node)}, true
}

func (l *lowerer) indexImmutablePackageArray(base lowerValue, array *types.Array, index lowerValue, node ast.Node) lowerValue {
	index = l.materialize("package.array.index", index, node)
	inBounds := l.pure(resource.RuntimeFunctionAnd, node,
		l.pure(resource.RuntimeFunctionGreaterOr, node, index.slots[0], ir.Const{}),
		l.pure(resource.RuntimeFunctionLess, node, index.slots[0], ir.Const{Value: float64(array.Len())}))
	l.guard(node, inBounds)
	elementType := array.Elem()
	elementSlots := l.runtimeTypeOf(types.NewArray(elementType, 1)).Slots
	result := l.allocZeroed("package.array.value", elementType, node)
	static := l.staticPart(base.static, index.slots[0], elementSlots, 0, node)
	if elementSlots == 0 {
		result.static = static
		return result
	}
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, int(array.Len()))
	cases := make([]ir.SwitchCase, len(blocks))
	for position := range blocks {
		blocks[position] = l.newBlock()
		cases[position] = ir.SwitchCase{Value: float64(position), Target: blocks[position].ID}
	}
	_ = l.builder.Switch(index.slots[0], cases, invalid)
	for position, block := range blocks {
		l.setCurrent(block)
		start := position * elementSlots
		l.store(result, lowerValue{type_: elementType, slots: base.slots[start : start+elementSlots]}, node)
		l.jump(merge)
	}
	l.setCurrent(invalid)
	_ = l.builder.MarkUnreachable()
	l.setCurrent(merge)
	result.static = static
	l.keepStatic(result, static)
	if binding, exists := l.entityBinding(elementType); exists {
		result.entity = &entityReferenceValue{binding: binding}
	}
	return result
}

type interfaceValue struct {
	finiteVariant[lowerValue]
	persistent bool
	rawTag     lowerValue
	variable   bool
}

type persistentInterfaceCandidate struct {
	name  string
	type_ types.Type
}

func persistentInterfaceCandidates(packages map[*types.Package]*packages.Package, interfaceType *types.Interface) []persistentInterfaceCandidate {
	var candidates []persistentInterfaceCandidate
	seen := map[string]bool{}
	for _, pkg := range packages {
		for _, named := range packageNamedTypes(pkg) {
			pointer := types.NewPointer(named)
			if !types.Implements(pointer, interfaceType) {
				continue
			}
			name := types.TypeString(pointer, func(owner *types.Package) string { return owner.Path() })
			if seen[name] {
				continue
			}
			seen[name] = true
			candidates = append(candidates, persistentInterfaceCandidate{name: name, type_: pointer})
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].name < candidates[j].name })
	return candidates
}

type pointerValue struct {
	finiteVariant[[]ir.Place]
}

type persistentPointerValue struct {
	handle  lowerValue
	storage string
	target  *LevelGlobalFieldDeclaration
	read    bool
	write   bool
	// owned marks a handle in a cell nothing writes again: variables may share it.
	owned bool
}

func levelGlobalDeclarationHasDescriptors(declaration *LevelGlobalFieldDeclaration) bool {
	if declaration == nil {
		return false
	}
	if declaration.PersistentKind != "" || declaration.ContainerKind != "" {
		return true
	}
	for _, child := range declaration.Fields {
		if levelGlobalDeclarationHasDescriptors(child) {
			return true
		}
	}
	for _, child := range declaration.Elements {
		if levelGlobalDeclarationHasDescriptors(child) {
			return true
		}
	}
	return false
}

func (l *lowerer) finitePersistentPointer(value lowerValue, node ast.Node) lowerValue {
	persistent := value.persistentPointer
	if persistent == nil || persistent.target == nil || len(persistent.handle.slots) != 1 {
		return value
	}
	handle := persistent.handle
	if !persistent.owned {
		handle = l.materialize("persistent.pointer.snapshot", scalarValue(handle.slots[0], types.Typ[types.Int]), node)
	}
	base := l.pure(resource.RuntimeFunctionSubtract, node, handle.slots[0], ir.Const{Value: 1})
	places := make([]ir.Place, persistent.target.Size)
	for offset := range places {
		places[offset] = l.memory(persistent.storage, base, 1, offset, persistent.read, persistent.write, node)
	}
	tag := scalarValue(l.pure(resource.RuntimeFunctionIf, node,
		l.pure(resource.RuntimeFunctionEqual, node, handle.slots[0], ir.Const{}), ir.Const{}, ir.Const{Value: 1}), types.Typ[types.Int])
	return lowerValue{type_: value.type_, pointer: &pointerValue{finiteVariant: finiteVariant[[]ir.Place]{
		alternatives: [][]ir.Place{nil, places}, tag: tag,
	}}}
}

// pointerLoad is a value read through a pointer variable: the slots
// [offset, offset+size) of its target, or the part the indexes select from there.
type pointerLoad struct {
	pointer *pointerValue
	pointee types.Type
	offset  int
	size    int
	indexes []pointerIndex
}

type pointerIndex struct {
	index  ir.Expr
	length int
	stride int
	offset int
}

func (l *lowerer) persistentPointerAddress(value lowerValue, storage string, node ast.Node) (ir.Expr, bool) {
	if value.nilPointer {
		return ir.Const{}, true
	}
	if value.persistentPointer != nil {
		if value.persistentPointer.storage != storage || len(value.persistentPointer.handle.slots) != 1 {
			l.errorAt(node, "persistent pointer assignment requires the same semantic memory storage")
			return nil, false
		}
		return value.persistentPointer.handle.slots[0], true
	}
	if value.levelGlobal != nil {
		if value.levelGlobal.storage != storage {
			l.errorAt(node, "persistent pointer assignment requires the same semantic memory storage")
			return nil, false
		}
		return l.pure(resource.RuntimeFunctionAdd, node, value.levelGlobal.base, ir.Const{Value: 1}), true
	}
	if value.pointer != nil && len(value.pointer.finiteVariant.tag.slots) == 1 {
		return l.selectPersistentPointerAddress(value.pointer.finiteVariant.tag.slots[0], value.pointer.targets(l, node), storage, node)
	}
	if value.aggregatePointer != nil && len(value.aggregatePointer.tag.slots) == 1 {
		addresses := make([]ir.Expr, len(value.aggregatePointer.targets(l, node)))
		for index, alternative := range value.aggregatePointer.alternatives {
			address, ok := l.persistentPointerAddress(alternative, storage, node)
			if !ok {
				return nil, false
			}
			addresses[index] = address
		}
		return l.selectPersistentPointerAddress(value.aggregatePointer.tag.slots[0], addresses, storage, node)
	}
	if len(value.places) == 0 {
		l.errorAt(node, "address of a local variable cannot be stored in level or entity storage")
		return nil, false
	}
	first, ok := value.places[0].(ir.MemoryPlace)
	if !ok || first.Storage != storage || first.Stride != 1 {
		l.errorAt(node, "address outside %s cannot be stored in level or entity storage", storage)
		return nil, false
	}
	for _, raw := range value.places {
		place, placeOK := raw.(ir.MemoryPlace)
		if !placeOK || place.Storage != storage || place.Stride != 1 {
			l.errorAt(node, "persistent pointer target must use one contiguous %s layout", storage)
			return nil, false
		}
	}
	address := ir.Expr(first.Index)
	if first.Offset != 0 {
		address = l.pure(resource.RuntimeFunctionAdd, node, address, ir.Const{Value: float64(first.Offset)})
	}
	return l.pure(resource.RuntimeFunctionAdd, node, address, ir.Const{Value: 1}), true
}

func (l *lowerer) selectPersistentPointerAddress(tag ir.Expr, alternatives any, storage string, node ast.Node) (ir.Expr, bool) {
	var addresses []ir.Expr
	switch values := alternatives.(type) {
	case [][]ir.Place:
		addresses = make([]ir.Expr, len(values))
		for index, places := range values {
			if len(places) == 0 {
				addresses[index] = ir.Const{}
				continue
			}
			first, ok := places[0].(ir.MemoryPlace)
			if !ok || first.Storage != storage || first.Stride != 1 {
				l.errorAt(node, "persistent pointer target must use one contiguous %s layout", storage)
				return nil, false
			}
			for _, raw := range places {
				place, ok := raw.(ir.MemoryPlace)
				if !ok || place.Storage != storage || place.Stride != 1 {
					l.errorAt(node, "persistent pointer target must use one contiguous %s layout", storage)
					return nil, false
				}
			}
			address := ir.Expr(first.Index)
			if first.Offset != 0 {
				address = l.pure(resource.RuntimeFunctionAdd, node, address, ir.Const{Value: float64(first.Offset)})
			}
			addresses[index] = l.pure(resource.RuntimeFunctionAdd, node, address, ir.Const{Value: 1})
		}
	case []ir.Expr:
		addresses = values
	default:
		l.errorAt(node, "persistent pointer target has unsupported dynamic alternatives")
		return nil, false
	}
	result := ir.Expr(ir.Const{})
	for index := len(addresses) - 1; index >= 0; index-- {
		result = l.pure(resource.RuntimeFunctionIf, node,
			l.pure(resource.RuntimeFunctionEqual, node, tag, ir.Const{Value: float64(index)}), addresses[index], result)
	}
	return result, true
}

func (l *lowerer) storePersistentPointer(destination, source lowerValue, node ast.Node) {
	if destination.persistentPointer == nil || len(destination.persistentPointer.handle.places) != 1 {
		l.errorAt(node, "persistent pointer assignment target is not writable")
		return
	}
	encoded, ok := l.persistentPointerAddress(source, destination.persistentPointer.storage, node)
	if !ok {
		return
	}
	l.store(destination.persistentPointer.handle, scalarValue(encoded, types.Typ[types.Int]), node)
}

func (l *lowerer) copyPersistentPointer(name string, source lowerValue, node ast.Node) lowerValue {
	pointer := source.persistentPointer
	if pointer == nil || len(pointer.handle.slots) != 1 {
		return source
	}
	handle := l.alloc(name+".handle", types.Typ[types.Int])
	l.store(handle, scalarValue(pointer.handle.slots[0], types.Typ[types.Int]), node)
	return lowerValue{type_: source.type_, persistentPointer: &persistentPointerValue{
		handle: handle, storage: pointer.storage, target: pointer.target, read: pointer.read, write: pointer.write,
	}}
}

// isFixed reports whether an expression reads nothing.
func isFixed(expression ir.Expr) bool {
	switch expression := expression.(type) {
	case ir.Const:
		return true
	case ir.RuntimeCall:
		return expression.Pure && !slices.ContainsFunc(expression.Args, func(argument ir.Expr) bool { return !isFixed(argument) })
	}
	return false
}

// ownHandles gives a value read from memory its own copy of the handles that say
// what it points to, so that writing that memory does not move the value.
func (l *lowerer) ownHandles(value lowerValue, node ast.Node) lowerValue {
	if pointer := value.persistentPointer; pointer != nil && !pointer.owned && len(pointer.handle.slots) == 1 {
		if isFixed(pointer.handle.slots[0]) {
			return value
		}
		value = l.copyPersistentPointer("pointer", value, node)
		value.persistentPointer.owned = true
		return value
	}
	if value.interface_ == nil || !value.interface_.persistent || isLocalLoad(value.interface_.rawTag.slots[0]) {
		return value
	}
	variant := *value.interface_
	variant.rawTag = l.materialize("interface.tag", variant.rawTag, node)
	variant.tag = scalarValue(l.pure(resource.RuntimeFunctionSubtract, node, variant.rawTag.slots[0], ir.Const{Value: 1}), types.Typ[types.Int])
	variant.alternatives = slices.Clone(variant.alternatives)
	var handle lowerValue
	for index, payload := range variant.alternatives {
		pointer := payload.persistentPointer
		if handle.slots == nil {
			handle = lowerValue{type_: types.Typ[types.Int], slots: payload.slots, places: payload.places}
			if pointer != nil {
				handle = pointer.handle
			}
			handle = l.materialize("interface.handle", handle, node)
		}
		if pointer != nil {
			copied := *pointer
			copied.handle, copied.owned = handle, true
			payload.persistentPointer = &copied
		} else {
			payload.slots, payload.places = handle.slots, handle.places
		}
		variant.alternatives[index] = payload
	}
	value.interface_ = &variant
	return value
}

func (l *lowerer) loadPersistentPointer(value lowerValue, pointer *types.Pointer, node ast.Node) lowerValue {
	return l.loadPersistentPointerIf(nil, value, pointer, node)
}

// loadPersistentPointerIf is loadPersistentPointer for one of several targets:
// the handle of a target that is not selected may not be set yet.
func (l *lowerer) loadPersistentPointerIf(selected ir.Expr, value lowerValue, pointer *types.Pointer, node ast.Node) lowerValue {
	persistent := value.persistentPointer
	if persistent == nil || len(persistent.handle.slots) != 1 || persistent.target == nil {
		l.errorAt(node, "persistent pointer has no target layout")
		return zeroValue(pointer.Elem())
	}
	handle := persistent.handle
	if !persistent.owned {
		handle = l.materialize("persistent.pointer.handle", scalarValue(handle.slots[0], types.Typ[types.Int]), node)
	}
	valid := l.pure(resource.RuntimeFunctionNotEqual, node, handle.slots[0], ir.Const{})
	if selected != nil {
		valid = l.pure(resource.RuntimeFunctionOr, node, l.pure(resource.RuntimeFunctionNot, node, selected), valid)
	}
	l.guardWith(node, valid, "nil pointer dereference", true)
	base := l.pure(resource.RuntimeFunctionSubtract, node, handle.slots[0], ir.Const{Value: 1})
	return l.lowerLevelGlobalValue(node, persistent.target, persistent.storage, base, persistent.read, persistent.write)
}

func (l *lowerer) mergePointerValue(destination lowerValue, source lowerValue, node ast.Node) lowerValue {
	if source.persistentPointer != nil {
		source = l.finitePersistentPointer(source, node)
	}
	if destination.pointer == nil {
		variant := newFiniteVariant[[]ir.Place](l, "pointer.variant", node)
		index, ok := variant.include(l, slices.Clone(destination.places), samePlaces)
		if !ok {
			l.errorAt(node, "finite pointer variant exceeds 256 alternatives")
			return destination
		}
		l.store(variant.tag, scalarValue(ir.Const{Value: float64(index)}, types.Typ[types.Int]), node)
		destination.pointer = &pointerValue{finiteVariant: variant}
		destination.places = nil
	}
	if source.pointer == destination.pointer {
		return destination
	}
	addAlternative := func(places []ir.Place) int {
		places = l.adoptPlaces(&destination.pointer.finiteVariant, places, node)
		for index, candidate := range destination.pointer.alternatives {
			if samePlaces(candidate, places) {
				return index
			}
		}
		index, ok := destination.pointer.include(l, slices.Clone(places), samePlaces)
		if !ok {
			l.errorAt(node, "finite pointer variant exceeds 256 alternatives")
		}
		return index
	}
	if source.pointer == nil {
		index := addAlternative(source.places)
		l.store(destination.pointer.tag, scalarValue(ir.Const{Value: float64(index)}, types.Typ[types.Int]), node)
		return destination
	}
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(source.pointer.targets(l, node)))
	cases := make([]ir.SwitchCase, len(blocks))
	for index := range blocks {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(source.pointer.tag.slots[0], cases, invalid)
	for index, places := range source.pointer.alternatives {
		l.setCurrent(blocks[index])
		mapped := addAlternative(places)
		l.store(destination.pointer.tag, scalarValue(ir.Const{Value: float64(mapped)}, types.Typ[types.Int]), node)
		l.jump(merge)
	}
	l.setCurrent(invalid)
	_ = l.builder.MarkUnreachable()
	l.setCurrent(merge)
	return destination
}

func (l *lowerer) newPointerCell(name string, pointerType types.Type, node ast.Node) lowerValue {
	variant := newFiniteVariant[[]ir.Place](l, name+".tag", node)
	return lowerValue{type_: pointerType, pointer: &pointerValue{finiteVariant: variant}}
}

func (l *lowerer) copyPointerValue(name string, source lowerValue, node ast.Node) lowerValue {
	if source.persistentPointer != nil {
		return l.copyPersistentPointer(name, source, node)
	}
	destination := l.newPointerCell(name, source.type_, node)
	if !isStaticPointer(source) {
		l.errorAt(node, "pointer local requires a finite static target set")
		return destination
	}
	return l.mergePointerValue(destination, source, node)
}

func (l *lowerer) newInterfaceValue(name string, interfaceType types.Type, node ast.Node) lowerValue {
	return l.newInterfaceValueAs(name, interfaceType, node, false)
}

func (l *lowerer) newInterfaceVarValue(name string, interfaceType types.Type, node ast.Node) lowerValue {
	return l.newInterfaceValueAs(name, interfaceType, node, true)
}

func (l *lowerer) newInterfaceValueAs(name string, interfaceType types.Type, node ast.Node, variable bool) lowerValue {
	variant := newFiniteVariant[lowerValue](l, name+".tag", node)
	return lowerValue{type_: interfaceType, interface_: &interfaceValue{finiteVariant: variant, variable: variable}}
}

func (l *lowerer) persistentInterfaceValue(node ast.Node, declaration *LevelGlobalFieldDeclaration, storage string, base ir.Expr, read, write bool) lowerValue {
	placeAt := func(offset int) ir.Place {
		index := base
		if offset != 0 {
			index = l.pure(resource.RuntimeFunctionAdd, node, base, ir.Const{Value: float64(offset)})
		}
		return l.memory(storage, index, 1, 0, read, write, node)
	}
	tagPlace, handlePlace := placeAt(0), placeAt(1)
	rawTag := lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{ir.Load{Place: tagPlace}}, places: []ir.Place{tagPlace}}
	rawHandle := lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{ir.Load{Place: handlePlace}}, places: []ir.Place{handlePlace}}
	return l.persistentInterfaceFromHandles(node, declaration.Type, declaration.GoName, declaration.Kind, storage, rawTag, rawHandle, read, write)
}

func (l *lowerer) persistentInterfaceFromHandles(node ast.Node, interfaceValueType types.Type, name, kind, targetStorage string, rawTag, rawHandle lowerValue, read, write bool) lowerValue {
	tag := lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{l.pure(resource.RuntimeFunctionSubtract, node, rawTag.slots[0], ir.Const{Value: 1})}}
	interfaceType, _ := types.Unalias(interfaceValueType).Underlying().(*types.Interface)
	if interfaceType == nil {
		l.errorAt(node, "persistent interface field has invalid type %s", interfaceValueType)
		return zeroValue(interfaceValueType)
	}
	candidates := persistentInterfaceCandidates(l.packages, interfaceType)
	alternatives := make([]lowerValue, 0, len(candidates))
	for _, candidate := range candidates {
		pointer := candidate.type_.(*types.Pointer)
		if binding, exists := l.entityBinding(pointer); exists {
			if len(alternatives) >= 256 {
				l.errorAt(node, "persistent interface %s exceeds 256 concrete pointer alternatives", interfaceValueType)
				break
			}
			alternatives = append(alternatives, lowerValue{
				type_: pointer, slots: rawHandle.slots, places: rawHandle.places,
				entity: &entityReferenceValue{binding: binding},
			})
			continue
		}
		target, err := persistentLevelGlobalTypeNode(pointer.Elem(), name+"."+candidate.name, kind, targetStorage)
		if err != nil {
			continue
		}
		if len(alternatives) >= 256 {
			l.errorAt(node, "persistent interface %s exceeds 256 concrete pointer alternatives", interfaceValueType)
			break
		}
		alternatives = append(alternatives, lowerValue{type_: candidate.type_, persistentPointer: &persistentPointerValue{
			handle: rawHandle, storage: targetStorage, target: target, read: read, write: write,
		}})
	}
	return lowerValue{type_: interfaceValueType, interface_: &interfaceValue{
		finiteVariant: finiteVariant[lowerValue]{alternatives: alternatives, tag: tag}, persistent: true, rawTag: rawTag,
	}}
}

func (l *lowerer) archetypePersistentInterfaceValue(node ast.Node, declaration *FieldDeclaration, value lowerValue) lowerValue {
	if declaration.PersistentKind != "interface" || len(value.slots) != 2 || len(value.places) != 2 {
		l.errorAt(node, "archetype interface field %s has an invalid persistent layout", declaration.SourcePath)
		return zeroValue(declaration.Type)
	}
	targetStorage, ok := packageGlobalStorage(l.mode)
	if !ok {
		l.errorAt(node, "archetype interface field %s has no persistent target storage in %s mode", declaration.SourcePath, l.mode)
		return zeroValue(declaration.Type)
	}
	targetKind := "memory"
	if l.mode == mode.ModePreview {
		targetKind = "data"
	}
	_, read, write := levelGlobalStorageAccess(&LevelGlobalFieldDeclaration{Kind: targetKind, Storage: targetStorage}, l.mode, l.phase)
	rawTag := lowerValue{type_: types.Typ[types.Int], slots: value.slots[:1], places: value.places[:1]}
	rawHandle := lowerValue{type_: types.Typ[types.Int], slots: value.slots[1:], places: value.places[1:]}
	result := l.persistentInterfaceFromHandles(node, declaration.Type, declaration.SourcePath, "package", targetStorage, rawTag, rawHandle, read, write)
	result.entityField = value.entityField
	return result
}

func (l *lowerer) storeInterfaceValue(destination, source lowerValue, node ast.Node) lowerValue {
	if destination.interface_ == nil {
		destination = l.newInterfaceValue("interface", destination.type_, node)
	}
	variant := destination.interface_
	if source.isCurrentEntity {
		l.reportCurrentEntityError(node)
		variant.poisoned = true
		destination.poisoned = true
		return destination
	}
	if source.poisoned || (source.interface_ != nil && source.interface_.poisoned) {
		variant.poisoned = true
		destination.poisoned = true
		return destination
	}
	storeNil := func() {
		if variant.persistent {
			l.store(variant.rawTag, scalarValue(ir.Const{}, types.Typ[types.Int]), node)
			for _, payload := range variant.alternatives {
				if payload.persistentPointer != nil {
					l.store(payload.persistentPointer.handle, scalarValue(ir.Const{}, types.Typ[types.Int]), node)
					break
				}
			}
		} else {
			l.store(variant.tag, scalarValue(ir.Const{Value: -1}, types.Typ[types.Int]), node)
		}
	}
	if source.nilPointer && (variant.persistent || source.type_ == types.Typ[types.UntypedNil]) {
		storeNil()
		return destination
	}
	storeConcrete := func(value lowerValue) {
		if value.callable != nil || isFunctionType(value.type_) {
			l.errorAt(node, "%s", scopeFunctionStorageError("interface "+scopeTypeString(l.pkg.Types, destination.type_)))
			variant.poisoned = true
			destination.poisoned = true
			return
		}
		if _, view := l.entityBinding(value.type_); view && value.nilPointer {
			value = l.zeroOf(value.type_, node)
		}
		if value.type_ == nil || isInterfaceType(value.type_) || isContainerValue(value) || value.entity == nil && l.containsEntityView(value.type_) {
			if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, value.type_); bad {
				l.errorAt(node, "%s", msg)
			} else {
				l.errorAt(node, "finite static interface requires a non-escaping concrete runtime value")
			}
			variant.poisoned = true
			destination.poisoned = true
			return
		}
		index := -1
		for candidate, payload := range variant.alternatives {
			if payload.type_ != nil && types.Identical(payload.type_, value.type_) {
				index = candidate
				break
			}
		}
		if index < 0 {
			if variant.persistent {
				l.errorAt(node, "%s cannot be stored in level or entity storage; store a pointer to a package or level object instead", scopeTypeString(l.pkg.Types, value.type_))
				variant.poisoned = true
				destination.poisoned = true
				return
			}
			payload := l.own(variant.history, func() lowerValue {
				if value.persistentPointer != nil {
					return l.copyPersistentPointer("interface.value", value, node)
				}
				return l.newDescriptorCell("interface.value", value.type_, node)
			})
			if variant.variable {
				payload = markVariable(payload)
			}
			var ok bool
			index, ok = variant.include(l, payload, func(left, right lowerValue) bool {
				return left.type_ != nil && right.type_ != nil && types.Identical(left.type_, right.type_)
			})
			if !ok {
				l.errorAt(node, "finite static interface exceeds 256 concrete alternatives")
				variant.poisoned = true
				destination.poisoned = true
				return
			}
		}
		payload := variant.alternatives[index]
		l.storeDescriptor(payload, value, node)
		if variant.persistent {
			l.store(variant.rawTag, scalarValue(ir.Const{Value: float64(index + 1)}, types.Typ[types.Int]), node)
		} else {
			l.store(variant.tag, scalarValue(ir.Const{Value: float64(index)}, types.Typ[types.Int]), node)
		}
	}
	if source.interface_ == nil {
		storeConcrete(source)
		return destination
	}
	sourceVariant := source.interface_
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(sourceVariant.targets(l, node)))
	cases := make([]ir.SwitchCase, len(blocks))
	for index := range blocks {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(sourceVariant.tag.slots[0], cases, invalid)
	for index, alternative := range sourceVariant.alternatives {
		l.setCurrent(blocks[index])
		storeConcrete(alternative)
		l.jump(merge)
	}
	l.setCurrent(invalid)
	storeNil()
	l.jump(merge)
	l.setCurrent(merge)
	return destination
}

type streamValue struct {
	kind       string
	valueSlots int
	base       ir.Expr
	width      int
	length     int
}

type levelGlobalValue struct {
	declaration *LevelGlobalFieldDeclaration
	storage     string
	base        ir.Expr
	read        bool
	write       bool
}

func levelGlobalChild(declaration *LevelGlobalFieldDeclaration, record *types.Struct, index int) *LevelGlobalFieldDeclaration {
	for _, child := range declaration.Fields {
		if child.Object == record.Field(index) {
			return child
		}
	}
	if len(declaration.Fields) == record.NumFields() {
		return declaration.Fields[index]
	}
	return nil
}

func (l *lowerer) attachLevelGlobalAggregate(value lowerValue, node ast.Node) lowerValue {
	global := value.levelGlobal
	if global == nil {
		return value
	}
	children := global.declaration.Fields
	if len(children) == 0 {
		children = global.declaration.Elements
	}
	if len(children) == 0 {
		return value
	}
	fields := make([]lowerValue, len(children))
	for index, child := range children {
		base := global.base
		if child.RelativeOffset != 0 {
			base = l.pure(resource.RuntimeFunctionAdd, node, base, ir.Const{Value: float64(child.RelativeOffset)})
		}
		fields[index] = l.lowerLevelGlobalValue(node, child, global.storage, base, global.read, global.write)
		fields[index] = l.attachLevelGlobalAggregate(fields[index], node)
	}
	value.aggregate = &aggregateValue{fields: fields}
	return value
}

func (l *lowerer) lowerLevelGlobalValue(node ast.Node, declaration *LevelGlobalFieldDeclaration, storage string, base ir.Expr, read, write bool) lowerValue {
	placeAt := func(offset int) ir.Place {
		index := base
		if offset != 0 {
			index = l.pure(resource.RuntimeFunctionAdd, node, base, ir.Const{Value: float64(offset)})
		}
		return l.memory(storage, index, 1, 0, read, write, node)
	}
	if declaration.PersistentKind == "pointer" {
		place := placeAt(0)
		handle := lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{ir.Load{Place: place}}, places: []ir.Place{place}}
		return lowerValue{type_: declaration.Type, persistentPointer: &persistentPointerValue{
			handle: handle, storage: storage, target: declaration.Target, read: read, write: write,
		}}
	}
	if declaration.PersistentKind == "interface" {
		return l.persistentInterfaceValue(node, declaration, storage, base, read, write)
	}
	if declaration.ContainerKind != "" {
		place := placeAt(0)
		_, key, element, _ := containerTypes(declaration.Type)
		memoryBase := l.pure(resource.RuntimeFunctionAdd, node, base, ir.Const{Value: 1})
		return lowerValue{
			type_: declaration.Type, slots: []ir.Expr{ir.Load{Place: place}}, places: []ir.Place{place},
			container: &containerValue{
				kind: declaration.ContainerKind, capacity: declaration.Capacity,
				stride: declaration.KeySize + declaration.ElementSize, keySize: declaration.KeySize,
				element: element, key: key, memoryStorage: storage, memoryBaseExpr: memoryBase,
				memoryRead: read, memoryWrite: write,
			},
		}
	}
	if declaration.Size == 0 && !isScopeZeroSizeType(declaration.Type) {
		if containsScopeEntityView(declaration.Type) {
			l.errorAt(node, "%s", scopeEntityViewStorageError(declaration.GoName))
		} else if elem := zeroSizePointerElem(declaration.Type); elem != nil {
			l.errorAt(node, "%s", scopeZeroSizePointerTargetError(l.pkg.Types, elem))
		} else if handleStorage(declaration.Type, false) {
			l.errorAt(node, "%s", unsupportedHandle)
		} else {
			l.errorAt(node, "%s", scopeStorageUnsupportedError(l.pkg.Types, declaration.Type))
		}
		return l.placeholderValue(declaration.Type, node)
	}
	value := lowerValue{type_: declaration.Type, slots: make([]ir.Expr, declaration.Size), places: make([]ir.Place, declaration.Size)}
	if len(declaration.Fields) != 0 || len(declaration.Elements) != 0 {
		value.levelGlobal = &levelGlobalValue{declaration: declaration, storage: storage, base: base, read: read, write: write}
	}
	for slot := range declaration.Size {
		place := placeAt(slot)
		value.places[slot], value.slots[slot] = place, ir.Load{Place: place}
	}
	return value
}

func (l *lowerer) lowerPersistentPackagePointer(declaration *LevelGlobalFieldDeclaration, storage string, read, write bool) lowerValue {
	return lowerValue{type_: types.NewPointer(declaration.Type), persistentPointer: &persistentPointerValue{
		handle:  lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{ir.Const{Value: float64(declaration.Offset + 1)}}},
		storage: storage, target: declaration, read: read, write: write,
	}}
}

func (l *lowerer) initializePackageGlobals(node ast.Node) {
	initialization := l.packageInitialization
	if l.phase != "preprocess" || initialization == nil {
		return
	}
	flagPlace := l.memory(initialization.Storage, ir.Const{}, 1, initialization.FlagOffset, true, true, node)
	initialize, continuation := l.newBlock(), l.newBlock()
	condition := l.pure(resource.RuntimeFunctionEqual, node, ir.Load{Place: flagPlace}, ir.Const{})
	_ = l.builder.Branch(condition, initialize, continuation)
	l.setCurrent(initialize)

	seen := map[*LevelGlobalFieldDeclaration]bool{}
	var visit func(*LevelGlobalFieldDeclaration)
	visit = func(declaration *LevelGlobalFieldDeclaration) {
		if declaration == nil || seen[declaration] {
			return
		}
		seen[declaration] = true
		if declaration.PersistentKind == "pointer" && declaration.InitialTarget != nil {
			if target := l.packageGlobals[declaration.InitialTarget]; target != nil {
				place := l.memory(declaration.Storage, ir.Const{}, 1, declaration.Offset, false, true, node)
				l.store(lowerValue{type_: types.Typ[types.Int], places: []ir.Place{place}, slots: []ir.Expr{ir.Load{Place: place}}}, scalarValue(ir.Const{Value: float64(target.Offset + 1)}, types.Typ[types.Int]), node)
			}
		}
		if declaration.PersistentKind == "interface" && declaration.InitialInterfaceTarget != nil {
			interfaceType, ok := types.Unalias(declaration.InitialInterfaceType).Underlying().(*types.Interface)
			if ok {
				candidates := persistentInterfaceCandidates(l.packages, interfaceType)
				targetType := types.NewPointer(declaration.InitialInterfaceTarget.Type)
				tag, matched := 0, false
				for _, candidate := range candidates {
					pointer := candidate.type_.(*types.Pointer)
					if _, err := persistentLevelGlobalTypeNode(pointer.Elem(), declaration.GoName+"."+candidate.name, declaration.Kind, declaration.Storage); err != nil {
						continue
					}
					tag++
					if types.Identical(candidate.type_, targetType) {
						matched = true
						break
					}
				}
				if matched {
					if target := l.packageGlobals[declaration.InitialInterfaceTarget]; target != nil {
						for offset, value := range []float64{float64(tag), float64(target.Offset + 1)} {
							place := l.memory(declaration.Storage, ir.Const{}, 1, declaration.Offset+offset, false, true, node)
							l.store(lowerValue{type_: types.Typ[types.Int], places: []ir.Place{place}, slots: []ir.Expr{ir.Load{Place: place}}}, scalarValue(ir.Const{Value: value}, types.Typ[types.Int]), node)
						}
					}
				}
			}
		}
		if declaration.HasInitialValue && declaration.InitialValue.Exact != nil && !staticZero(declaration.InitialValue) {
			if expression, ok := constantExpr(declaration.InitialValue.Exact); ok {
				place := l.memory(declaration.Storage, ir.Const{}, 1, declaration.Offset, false, true, node)
				l.store(lowerValue{type_: declaration.Type, places: []ir.Place{place}, slots: []ir.Expr{ir.Load{Place: place}}}, lowerValue{type_: declaration.Type, slots: []ir.Expr{expression}}, node)
			}
		}
		for _, child := range declaration.Fields {
			visit(child)
		}
		for _, child := range declaration.Elements {
			visit(child)
		}
	}
	for _, declaration := range initialization.Roots {
		visit(declaration)
	}
	l.store(lowerValue{type_: types.Typ[types.Int], places: []ir.Place{flagPlace}, slots: []ir.Expr{ir.Load{Place: flagPlace}}}, scalarValue(ir.Const{Value: 1}, types.Typ[types.Int]), node)
	l.jump(continuation)
	l.setCurrent(continuation)
}

type entityReferenceValue struct {
	binding archetypeBinding
	origin  *viewOrigin // nil for a view read from memory
}

// viewOrigin records whether an entity view can be nil.
type viewOrigin struct {
	none bool // it is nil or comes from memory
	from []*viewOrigin
}

func (o *viewOrigin) add(view lowerValue) {
	if view.entity == nil || view.entity.origin == nil {
		o.none = true
	} else if !slices.Contains(o.from, view.entity.origin) {
		o.from = append(o.from, view.entity.origin)
	}
}

func (o *viewOrigin) canBeNil(seen map[*viewOrigin]bool) bool {
	if o == nil || o.none {
		return true
	}
	if seen[o] {
		return false
	}
	seen[o] = true
	return slices.ContainsFunc(o.from, func(from *viewOrigin) bool { return from.canBeNil(seen) })
}

// viewGuard is the block that tests a view before its fields are used.
type viewGuard struct {
	block  *ir.Block
	origin *viewOrigin
}

type variadicValue struct {
	element   types.Type
	elements  []lowerValue
	callables []*staticCallable
	constFP   string
	allConst  bool
	// array holds the elements when the parameter is written or selects pointers.
	array *lowerValue
}

type staticCallable struct {
	finiteVariant[*staticCallable]
	identity        string
	function        *types.Func
	index           []int // of a method expression: where function is in the receiver type
	interfaceMethod *types.Func
	literal         *ast.FuncLit
	pkg             *packages.Package
	receiver        *callArgument
	receiverOwner   *targetHistory
	captures        map[types.Object]lowerValue
	callables       map[types.Object]*staticCallable
	substitutions   map[*types.TypeParam]types.Type
	yield           *rangeYield
	iterator        *containerIterator
	streamIter      *streamIterator
	touchIter       *touchIterator
	resultType      types.Type
	frozenTag       bool
	isExtendYield   bool
	intrinsic       func(*ast.CallExpr, *callArgument, []callArgument) lowerValue
}

// operands returns the values an iterator uses when it is called.
func (callable *staticCallable) operands() []lowerValue {
	switch {
	case callable.iterator != nil:
		return []lowerValue{callable.iterator.receiver}
	case callable.streamIter != nil:
		return []lowerValue{callable.streamIter.receiver, {slots: []ir.Expr{callable.streamIter.start}}}
	}
	return nil
}

// arguments returns the elements of a variadic parameter, also as the array that
// holds them.
func (variadic *variadicValue) arguments() []lowerValue {
	values := slices.Clone(variadic.elements)
	for _, callable := range variadic.callables {
		values = append(values, lowerValue{callable: callable})
	}
	if variadic.array != nil {
		values = append(values, *variadic.array)
	}
	return values
}

type containerIterator struct {
	receiver lowerValue
	offsets  []int
	types    []types.Type
	index    bool
	desc     bool
}

type streamIterator struct {
	receiver lowerValue
	kind     string
	start    ir.Expr
	desc     bool
	frame    bool
}

type touchIterator struct {
	index     bool
	touchType types.Type
}

// rangeYield is the yield function of a loop over an iterator function. It runs the
// loop body, which is a part of the function that contains the loop: owner to
// callStack are the state there.
type rangeYield struct {
	statement      *ast.RangeStmt
	active         lowerValue
	label          string
	owner          *lowerFrame
	pkg            *packages.Package
	labels         map[string]labeledTargets
	callStack      map[any]bool
	activeFrameIdx map[any]int
	// exit is the number, from 1 on, of the way in exits the body took out of the
	// loop. It has no storage if the iterator then has nothing left to run.
	exit  lowerValue
	exits []loopExit
	// stopped makes yield return false. Blocks from firstBlock on belong to the body.
	stopped    *ir.Block
	firstBlock int
}

// loopExit is a way out of a loop body other than its end, break and continue.
type loopExit struct {
	target *ir.Block
	// returning is the function that returns, if one does.
	returning *lowerFrame
}

type callArgument struct {
	value    lowerValue
	callable *staticCallable
}

func scalarValue(expr ir.Expr, t types.Type) lowerValue {
	return lowerValue{type_: t, slots: []ir.Expr{expr}}
}

func streamLeafType(t types.Type) (*types.Named, int, bool) {
	length := 1
	outer := true
	for {
		if array, ok := types.Unalias(t).Underlying().(*types.Array); ok {
			if outer {
				length = int(array.Len())
				outer = false
			}
			t = array.Elem()
			continue
		}
		named, ok := namedType(t)
		if !ok || (typeID(named) != rootID("Stream") && typeID(named) != rootID("StreamData")) {
			return nil, 0, false
		}
		return named, length, true
	}
}

func streamHandleSlots(l *lowerer, node ast.Node, base ir.Expr, width int) []ir.Expr {
	result := make([]ir.Expr, width)
	for offset := range result {
		result[offset] = base
		if offset != 0 {
			result[offset] = l.pure(resource.RuntimeFunctionAdd, node, base, ir.Const{Value: float64(offset)})
		}
	}
	return result
}

func indexedStreamValue(l *lowerer, node ast.Node, stream *streamValue, element types.Type, offset ir.Expr) *streamValue {
	base := stream.base
	if constant, ok := offset.(ir.Const); !ok || constant.Value != 0 {
		base = l.pure(resource.RuntimeFunctionAdd, node, base, offset)
	}
	length := 1
	if array, ok := types.Unalias(element).Underlying().(*types.Array); ok {
		length = int(array.Len())
	}
	return &streamValue{kind: stream.kind, valueSlots: stream.valueSlots, base: base, width: stream.width / stream.length, length: length}
}

func lowerStreamValue(l *lowerer, node ast.Node, t types.Type, stream *streamValue) lowerValue {
	value := lowerValue{type_: t, stream: stream}
	if stream.length == 1 {
		value.slots = streamHandleSlots(l, node, stream.base, stream.width)
	}
	return value
}

type recursiveCallKey struct {
	target any
	args   string
}

func (l *lowerer) callTypeArgument(call *ast.CallExpr, index int) (types.Type, bool) {
	var expressions []ast.Expr
	switch function := call.Fun.(type) {
	case *ast.IndexExpr:
		expressions = []ast.Expr{function.Index}
	case *ast.IndexListExpr:
		expressions = function.Indices
	}
	if index < 0 || index >= len(expressions) {
		return nil, false
	}
	value := l.typeOf(expressions[index])
	return value, value != nil
}

type containerValue struct {
	kind           string
	capacity       int
	stride         int
	keySize        int
	element        types.Type
	key            types.Type
	dataLocal      *ir.LocalPlace
	memoryStorage  string
	memoryBase     int
	memoryBaseExpr ir.Expr
	memoryEntity   ir.Expr
	memoryRead     bool
	memoryWrite    bool
}

type archetypeBinding struct {
	id          int
	declaration *ArchetypeDeclaration
}

type inlineCallSite struct {
	function string
	pos      ir.SourcePos
}

type lowerFrame struct {
	pkg               *packages.Package
	vars              map[types.Object]lowerValue
	callables         map[types.Object]*staticCallable
	results           []*ast.Ident // named results
	hasExplicitReturn bool
	gotoTargets       map[*types.Label]*ir.Block
	deferredCalls     map[*ast.DeferStmt]*deferredCall
	deferOrder        []*deferredCall
	hasGoto           bool
	mutableCallables  map[types.Object]bool
	mutableValues     map[types.Object]bool
	writtenValues     map[types.Object]bool
	reboundValues     map[types.Object]bool
	checkedAsserts    map[ast.Expr]assertionCheck
	addressedValues   map[types.Object]bool
	valueReads        map[types.Object]int
	result            lowerValue
	callableResult    *staticCallable
	interfaceResult   bool
	isHelper          bool
	hadConstStopIf    bool
	loops             int
	start             lowerPosition
	returnBlock       *ir.Block
}

type deferredCall struct {
	active   lowerValue // 0 when unregistered, or the 1-based target index to invoke
	repeated bool
	targets  []deferredTarget // multiple entries when a statement is lowered per type-switch branch
}

type deferredTarget struct {
	call     *ast.CallExpr
	callable *staticCallable
	args     []callArgument
	pkg      *packages.Package
}

type labeledTargets struct {
	breakTarget    *ir.Block
	continueTarget *ir.Block
}

type lowerer struct {
	staticLocals map[int]*staticPlace
	staticWrites []targetUse
	// entityBaseUses marks embedded archetype base selections (view.Base)
	// whose parent addresses them or selects a field (entityViewBase).
	entityBaseUses            map[*ast.SelectorExpr]bool
	mode                      mode.Mode
	phase                     string
	packages                  map[*types.Package]*packages.Package
	pkg                       *packages.Package
	builder                   *ir.Builder
	frames                    []*lowerFrame
	callStack                 map[any]bool
	resourceIDs               map[*types.Var][]int
	assignedStreams           map[*types.Var]bool
	streamSize                int
	configuration             *ConfigurationDeclaration
	levelGlobalFields         map[*types.Var]*LevelGlobalFieldDeclaration
	packageGlobals            map[*source.StaticObject]*LevelGlobalFieldDeclaration
	packagePointers           map[*types.Var]*LevelGlobalFieldDeclaration
	packageInitialization     *PackageInitializationDeclaration
	usesPackageInitialization bool
	currentArchetype          *ArchetypeDeclaration
	archetypes                map[*types.Named]archetypeBinding
	breaks                    []*ir.Block
	continues                 []*ir.Block
	labels                    map[string]labeledTargets
	fallthroughs              []*ir.Block
	inlineCalls               []inlineCallSite
	localPool                 map[string][]int
	localScopes               [][]int
	scopeBirths               []int
	births                    int
	payloadBirth              int
	regions                   []*loopRegion
	targetUses                []targetUse
	passTargets               []passTarget
	targetAdds                []targetAdd
	bindingChanges            []bindingChange
	viewGuards                []viewGuard
	ownedLocals               map[int]int
	keptLocals                map[int]bool
	indexCells                map[int]bool
	gotoLoops                 map[*ast.LabeledStmt]token.Pos
	gotoUsed                  map[*ir.Block]bool
	yields                    []*rangeYield
	callStarts                []lowerPosition
	typeSubstitutions         []map[*types.TypeParam]types.Type
	checkedScopes             map[string]bool
	typeNumbers               typeutil.Map
	usedPlaceholder           bool
	failedScopes              []string
	activeFrameIdx            map[any]int
	expansions                int
	expansionLimitHit         bool
	dynamicDepth              int
	checks                    RuntimeChecks
	errs                      []error
}

func (l *lowerer) pushLabel(name string, breakTarget, continueTarget *ir.Block) func() {
	if name == "" {
		return func() {}
	}
	if l.labels == nil {
		l.labels = map[string]labeledTargets{}
	}
	previous, existed := l.labels[name]
	l.labels[name] = labeledTargets{breakTarget: breakTarget, continueTarget: continueTarget}
	return func() {
		if existed {
			l.labels[name] = previous
		} else {
			delete(l.labels, name)
		}
	}
}

func (l *lowerer) prepareControlFlow(frame *lowerFrame, body *ast.BlockStmt) {
	l.prepareGotoLoops(frame, body)
	frame.gotoTargets = map[*types.Label]*ir.Block{}
	ast.Inspect(body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			if len(node.Results) > 0 {
				frame.hasExplicitReturn = true
			}
		case *ast.LabeledStmt:
			label, _ := frame.pkg.TypesInfo.Defs[node.Label].(*types.Label)
			if label != nil {
				frame.gotoTargets[label] = l.newBlock()
			}
		}
		return true
	})
}

// unreachable reports whether control reaches the first of stmts neither from
// the statement before it nor through a label. A goto to that label may follow
// it, when a later label is reached.
func (l *lowerer) unreachable(stmts []ast.Stmt) bool {
	if l.current() == nil || l.current().Terminator == nil {
		return l.current() == nil
	}
	reached := token.Pos(math.MaxInt)
	for before := token.NoPos; before != reached; {
		before = reached
		for _, stmt := range stmts {
			for labeled, ok := stmt.(*ast.LabeledStmt); ok; labeled, ok = labeled.Stmt.(*ast.LabeledStmt) {
				if labeled.Pos() < reached && (l.gotoUsed[l.gotoTarget(labeled.Label, true)] || l.gotoLoops[labeled] >= reached) {
					reached = stmt.Pos()
				}
			}
		}
	}
	return reached != stmts[0].Pos()
}

func (l *lowerer) gotoTarget(identifier *ast.Ident, definition bool) *ir.Block {
	for index := len(l.frames) - 1; index >= 0; index-- {
		frame := l.frames[index]
		var object types.Object
		if definition {
			object = frame.pkg.TypesInfo.Defs[identifier]
		} else {
			object = frame.pkg.TypesInfo.Uses[identifier]
		}
		label, _ := object.(*types.Label)
		if label == nil {
			continue
		}
		if target := frame.gotoTargets[label]; target != nil {
			return target
		}
	}
	return nil
}

func (l *lowerer) prepareDeferredCalls(frame *lowerFrame, body *ast.BlockStmt) {
	frame.deferredCalls = map[*ast.DeferStmt]*deferredCall{}
	var statements func([]ast.Stmt, bool)
	statements = func(items []ast.Stmt, repeated bool) {
		for _, item := range items {
			switch statement := item.(type) {
			case *ast.BlockStmt:
				statements(statement.List, repeated)
			case *ast.DeferStmt:
				call := &deferredCall{active: l.allocZeroed("defer.active", types.Typ[types.Bool], statement), repeated: repeated}
				frame.deferredCalls[statement] = call
				frame.deferOrder = append(frame.deferOrder, call)
			case *ast.IfStmt:
				statements(statement.Body.List, repeated)
				if statement.Else != nil {
					statements([]ast.Stmt{statement.Else}, repeated)
				}
			case *ast.ForStmt:
				statements(statement.Body.List, true)
			case *ast.RangeStmt:
				statements(statement.Body.List, true)
			case *ast.SwitchStmt:
				for _, clause := range statement.Body.List {
					statements(clause.(*ast.CaseClause).Body, repeated)
				}
			case *ast.TypeSwitchStmt:
				for _, clause := range statement.Body.List {
					statements(clause.(*ast.CaseClause).Body, repeated)
				}
			case *ast.SelectStmt:
				for _, clause := range statement.Body.List {
					statements(clause.(*ast.CommClause).Body, repeated)
				}
			case *ast.LabeledStmt:
				statements([]ast.Stmt{statement.Stmt}, repeated)
			case *ast.BranchStmt:
				if statement.Tok == token.GOTO {
					frame.hasGoto = true
				}
			}
		}
	}
	statements(body.List, false)
}

func (l *lowerer) prepareCallableMutability(frame *lowerFrame, body *ast.BlockStmt) {
	frame.mutableCallables = map[types.Object]bool{}
	ast.Inspect(body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.AssignStmt:
			if node.Tok != token.ASSIGN {
				return true
			}
			for _, target := range node.Lhs {
				identifier, ok := target.(*ast.Ident)
				if !ok {
					continue
				}
				object := frame.pkg.TypesInfo.ObjectOf(identifier)
				if object != nil && isFunctionType(l.resolveType(object.Type())) {
					frame.mutableCallables[object] = true
				}
			}
		}
		return true
	})
}

func (l *lowerer) prepareValueParameterUsage(frame *lowerFrame, body *ast.BlockStmt) {
	frame.mutableValues = map[types.Object]bool{}
	frame.writtenValues = map[types.Object]bool{}
	frame.reboundValues = map[types.Object]bool{}
	frame.checkedAsserts = checkedAssertions(frame.pkg, body)
	frame.addressedValues = map[types.Object]bool{}
	frame.valueReads = map[types.Object]int{}
	markMutable := func(expr ast.Expr) {
		identifier := assignedRootIdentifier(expr)
		if identifier == nil {
			return
		}
		if object, ok := frame.pkg.TypesInfo.ObjectOf(identifier).(*types.Var); ok {
			frame.mutableValues[object] = true
			frame.writtenValues[object] = true
		}
	}
	// Nested closures share captured variables. Object identities keep their own
	// parameters and shadowed locals distinct from the enclosing frame's values.
	ast.Inspect(body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.AssignStmt:
			for _, target := range node.Lhs {
				markMutable(target)
				// ":=" also assigns the variables that exist already.
				if identifier, ok := target.(*ast.Ident); ok && frame.pkg.TypesInfo.Defs[identifier] == nil {
					if object := frame.pkg.TypesInfo.ObjectOf(identifier); object != nil {
						frame.reboundValues[object] = true
					}
				}
			}
		case *ast.RangeStmt:
			if node.Tok == token.ASSIGN {
				for _, target := range []ast.Expr{node.Key, node.Value} {
					markMutable(target)
					if identifier, ok := target.(*ast.Ident); ok && identifier.Name != "_" {
						if object := frame.pkg.TypesInfo.ObjectOf(identifier); object != nil {
							frame.reboundValues[object] = true
						}
					}
				}
			}
		case *ast.IncDecStmt:
			markMutable(node.X)
		case *ast.UnaryExpr:
			if node.Op == token.AND {
				markMutable(node.X)
				if identifier, ok := node.X.(*ast.Ident); ok {
					if object := frame.pkg.TypesInfo.ObjectOf(identifier); object != nil {
						frame.addressedValues[object] = true
					}
				}
			}
		case *ast.CallExpr:
			if node.Ellipsis.IsValid() {
				if identifier := assignedRootIdentifier(node.Args[len(node.Args)-1]); identifier != nil {
					if object, ok := frame.pkg.TypesInfo.ObjectOf(identifier).(*types.Var); ok {
						frame.mutableValues[object] = true
					}
				}
			}
		case *ast.SelectorExpr:
			// A method with a pointer receiver takes the address of its operand.
			if selection := frame.pkg.TypesInfo.Selections[node]; selection != nil && selection.Kind() == types.MethodVal {
				if method, ok := selection.Obj().(*types.Func); ok && isPointerType(method.Signature().Recv().Type()) && !isPointerType(selection.Recv()) {
					markMutable(node.X)
				}
			}
		case *ast.Ident:
			if object, ok := frame.pkg.TypesInfo.Uses[node].(*types.Var); ok {
				frame.valueReads[object]++
			}
		}
		return true
	})
}

// assertionCheck tells what follows a "v, ok := x.(T)".
type assertionCheck int

const (
	assertionUnchecked assertionCheck = iota
	// assertionGuarded: v is out of reach after a failure.
	assertionGuarded
	// assertionAsserted: the program asserts ok. Without runtime checks a failure
	// goes on, and the first use of v has to stop the callback.
	assertionAsserted
)

// checkedAssertions finds the "v, ok := x.(T)" that are the head of "if …; ok",
// or whose next statement leaves unless ok holds or asserts it.
func checkedAssertions(pkg *packages.Package, body *ast.BlockStmt) map[ast.Expr]assertionCheck {
	checked := map[ast.Expr]assertionCheck{}
	assertion := func(statement ast.Stmt) (*ast.TypeAssertExpr, types.Object, types.Object) {
		assign, ok := statement.(*ast.AssignStmt)
		if !ok || assign.Tok != token.DEFINE || len(assign.Lhs) != 2 || len(assign.Rhs) != 1 {
			return nil, nil, nil
		}
		expr, ok := assign.Rhs[0].(*ast.TypeAssertExpr)
		if !ok {
			return nil, nil, nil
		}
		return expr, pkg.TypesInfo.Defs[assign.Lhs[0].(*ast.Ident)], pkg.TypesInfo.ObjectOf(assign.Lhs[1].(*ast.Ident))
	}
	var implies func(condition ast.Expr, ok types.Object, want bool) bool
	implies = func(condition ast.Expr, ok types.Object, want bool) bool {
		switch condition := condition.(type) {
		case *ast.Ident:
			return want && pkg.TypesInfo.Uses[condition] == ok
		case *ast.UnaryExpr:
			return condition.Op == token.NOT && implies(condition.X, ok, !want)
		case *ast.BinaryExpr:
			// "a && b" holds only if both do, "a || b" fails only if both do. The
			// right side is evaluated once the left one is settled.
			return condition.Op == token.LAND && want && implies(condition.X, ok, want) ||
				condition.Op == token.LOR && !want && implies(condition.X, ok, want)
		}
		return false
	}
	uses := func(node ast.Node, object types.Object) bool {
		found := false
		ast.Inspect(node, func(node ast.Node) bool {
			identifier, ok := node.(*ast.Ident)
			found = found || ok && pkg.TypesInfo.Uses[identifier] == object
			return !found
		})
		return found
	}
	leaves := func(block *ast.BlockStmt) bool {
		if len(block.List) == 0 {
			return false
		}
		switch last := block.List[len(block.List)-1].(type) {
		case *ast.ReturnStmt:
			return true
		case *ast.BranchStmt:
			return last.Tok == token.BREAK || last.Tok == token.CONTINUE
		}
		return false
	}
	scan := func(statements []ast.Stmt) {
		for index := 0; index+1 < len(statements); index++ {
			expr, value, ok := assertion(statements[index])
			if value == nil || ok == nil {
				continue
			}
			switch next := statements[index+1].(type) {
			case *ast.ExprStmt:
				if call, asserts := calledFunction(pkg, next.X, "Assert"); asserts && implies(call.Args[0], ok, true) {
					checked[expr] = assertionAsserted
				}
			case *ast.IfStmt:
				if next.Init == nil && next.Else == nil && implies(next.Cond, ok, false) && leaves(next.Body) && !uses(next.Body, value) {
					checked[expr] = assertionGuarded
				}
			}
		}
	}
	ast.Inspect(body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.BlockStmt:
			scan(node.List)
		case *ast.CaseClause:
			scan(node.Body)
		case *ast.IfStmt:
			if expr, value, ok := assertion(node.Init); value != nil && ok != nil && implies(node.Cond, ok, true) && (node.Else == nil || !uses(node.Else, value)) {
				checked[expr] = assertionGuarded
			}
		}
		return true
	})
	return checked
}

func assignedRootIdentifier(expr ast.Expr) *ast.Ident {
	switch value := expr.(type) {
	case *ast.Ident:
		return value
	case *ast.SelectorExpr:
		return assignedRootIdentifier(value.X)
	case *ast.IndexExpr:
		return assignedRootIdentifier(value.X)
	case *ast.IndexListExpr:
		return assignedRootIdentifier(value.X)
	case *ast.StarExpr:
		return assignedRootIdentifier(value.X)
	default:
		return nil
	}
}

func (l *lowerer) callableBinding(object types.Object, name string, callable *staticCallable, node ast.Node) *staticCallable {
	frame := l.frames[len(l.frames)-1]
	if callable != nil && (callable.tag.type_ == nil || callable.frozenTag) && !frame.mutableCallables[object] {
		return callable
	}
	return l.newCallableCell(name, callable, node)
}

func (l *lowerer) deferredCall(statement *ast.DeferStmt) (*lowerFrame, *deferredCall) {
	for index := len(l.frames) - 1; index >= 0; index-- {
		frame := l.frames[index]
		if call := frame.deferredCalls[statement]; call != nil {
			return frame, call
		}
	}
	return nil, nil
}

func (l *lowerer) runDeferredCalls(frame *lowerFrame) {
	for index := len(frame.deferOrder) - 1; index >= 0; index-- {
		deferred := frame.deferOrder[index]
		if len(deferred.targets) == 0 {
			continue
		}
		next := l.newBlock()
		blocks := make([]*ir.Block, len(deferred.targets))
		cases := make([]ir.SwitchCase, len(deferred.targets))
		for i := range blocks {
			blocks[i] = l.newBlock()
			cases[i] = ir.SwitchCase{Value: float64(i + 1), Target: blocks[i].ID}
		}
		if len(blocks) == 1 {
			_ = l.builder.Branch(deferred.active.slots[0], blocks[0], next)
		} else {
			_ = l.builder.Switch(deferred.active.slots[0], cases, next)
		}
		for i, target := range deferred.targets {
			l.setCurrent(blocks[i])
			previous := l.pkg
			l.pkg = target.pkg
			value := l.inlineStaticCallable(target.call, target.callable, target.args)
			l.pkg = previous
			for _, expression := range value.slots {
				if call, ok := expression.(ir.RuntimeCall); ok && !call.Pure {
					_ = l.builder.Eval(expression)
				}
			}
			l.jump(next)
		}
		l.setCurrent(next)
	}
}

func sourcePos(pkg *packages.Package, pos token.Pos) ir.SourcePos {
	p := pkg.Fset.Position(pos)
	return ir.SourcePos{File: canonicalSourceFile(pkg, p.Filename), Line: p.Line, Column: p.Column}
}

func canonicalSourceFile(pkg *packages.Package, filename string) string {
	file := filepath.ToSlash(filename)
	if pkg == nil || pkg.Module == nil || pkg.Module.Dir == "" {
		return file
	}
	relative, err := filepath.Rel(pkg.Module.Dir, filename)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return file
	}
	return filepath.ToSlash(relative)
}

func (l *lowerer) errorAt(node ast.Node, format string, args ...any) {
	p := l.pkg.Fset.Position(node.Pos())
	message := fmt.Sprintf("%s:%d:%d: callback %s", canonicalSourceFile(l.pkg, p.Filename), p.Line, p.Column, l.builder.Function().Name)
	for i := len(l.inlineCalls) - 1; i >= 0; i-- {
		call := l.inlineCalls[i]
		message += fmt.Sprintf(": inlined from %s:%d:%d (%s)", call.pos.File, call.pos.Line, call.pos.Column, call.function)
	}
	l.errs = append(l.errs, fmt.Errorf("%s: %s", message, fmt.Sprintf(format, args...)))
}

func (l *lowerer) newBlock() *ir.Block        { return l.builder.NewBlock() }
func (l *lowerer) current() *ir.Block         { return l.builder.Current() }
func (l *lowerer) setCurrent(block *ir.Block) { _ = l.builder.SetCurrent(block) }

func (l *lowerer) jump(target *ir.Block) {
	_ = l.builder.JumpIfOpen(target)
}

func (l *lowerer) dynamic(fn func()) {
	l.dynamicDepth++
	defer func() { l.dynamicDepth-- }()
	fn()
}

func irTypeOf(t types.Type) ir.Type { return irTypeWithin(t, nil) }

// irTypeWithin lays out t; enclosing lists the types it is a part of. A pointer
// back to one of them is one slot.
func irTypeWithin(t types.Type, enclosing []types.Type) ir.Type {
	if t == nil {
		return ir.Type{Name: "void"}
	}
	t = types.Unalias(t)
	if named, ok := namedType(t); ok && (typeID(named) == rootID("Stream") || typeID(named) == rootID("StreamData")) && named.TypeArgs().Len() == 1 {
		value := irTypeWithin(named.TypeArgs().At(0), enclosing)
		return ir.Type{Name: t.String(), Slots: value.Slots, Fields: value.Fields}
	}
	if pointer, ok := t.(*types.Pointer); ok {
		if slices.ContainsFunc(enclosing, func(outer types.Type) bool { return types.Identical(outer, pointer.Elem()) }) {
			return ir.Type{Name: t.String(), Slots: 1}
		}
		return irTypeWithin(pointer.Elem(), enclosing)
	}
	if tuple, ok := t.(*types.Tuple); ok {
		out := ir.Type{Name: t.String()}
		for i := 0; i < tuple.Len(); i++ {
			item := irTypeWithin(tuple.At(i).Type(), enclosing)
			out.Fields = append(out.Fields, ir.Field{Name: tuple.At(i).Name(), Offset: out.Slots, Type: item})
			out.Slots += item.Slots
		}
		return out
	}
	if basic, ok := t.Underlying().(*types.Basic); ok {
		return ir.Type{Name: basic.Name(), Slots: 1}
	}
	if array, ok := t.Underlying().(*types.Array); ok {
		e := irTypeWithin(array.Elem(), enclosing)
		return ir.Type{Name: t.String(), Slots: int(array.Len()) * e.Slots}
	}
	if st, ok := t.Underlying().(*types.Struct); ok {
		if id := typeID(t); id == rootID("Sprite") || id == rootID("Clip") || id == rootID("Effect") || id == rootID("Text") || id == rootID("Icon") || id == rootID("Bucket") {
			return ir.Type{Name: t.String(), Slots: 1}
		}
		out := ir.Type{Name: t.String()}
		for i := 0; i < st.NumFields(); i++ {
			ft := irTypeWithin(st.Field(i).Type(), append(slices.Clip(enclosing), t))
			out.Fields = append(out.Fields, ir.Field{Name: st.Field(i).Name(), Offset: out.Slots, Type: ft})
			out.Slots += ft.Slots
		}
		return out
	}
	return ir.Type{Name: t.String(), Slots: 1}
}

func (l *lowerer) runtimeTypeOf(t types.Type) ir.Type {
	var build func(types.Type, bool) ir.Type
	build = func(value types.Type, nested bool) ir.Type {
		value = l.resolveType(value)
		value = types.Unalias(value)
		if _, pointer := value.(*types.Pointer); pointer {
			if _, exists := l.entityBinding(value); exists {
				return entityViewType(value)
			}
			if nested {
				return ir.Type{Name: value.String(), Slots: 1}
			}
		}
		if nested && isInterfaceType(value) {
			return ir.Type{Name: value.String(), Slots: 1}
		}
		if array, ok := value.Underlying().(*types.Array); ok {
			element := build(array.Elem(), true)
			return ir.Type{Name: value.String(), Slots: int(array.Len()) * element.Slots}
		}
		if tuple, ok := value.(*types.Tuple); ok {
			result := ir.Type{Name: value.String()}
			for item := range tuple.Variables() {
				itemType := build(item.Type(), true)
				result.Fields = append(result.Fields, ir.Field{Name: item.Name(), Offset: result.Slots, Type: itemType})
				result.Slots += itemType.Slots
			}
			return result
		}
		if structure, ok := value.Underlying().(*types.Struct); ok && (l.containsEntityView(value) || l.containsAggregateDescriptor(value)) {
			result := ir.Type{Name: value.String()}
			for index := 0; index < structure.NumFields(); index++ {
				fieldType := build(structure.Field(index).Type(), true)
				result.Fields = append(result.Fields, ir.Field{Name: structure.Field(index).Name(), Offset: result.Slots, Type: fieldType})
				result.Slots += fieldType.Slots
			}
			return result
		}
		return irTypeOf(value)
	}
	return build(t, false)
}

// typeOf is the type of expression in the instance that is being lowered.
func (l *lowerer) typeOf(expression ast.Expr) types.Type {
	return l.resolveType(typeWithin(l.pkg, expression))
}

// typeWithin returns the type of an expression of pkg. A call that the lowerer makes
// up, such as that of the comparator of SortFunc, has only the type of its function.
func typeWithin(pkg *packages.Package, expression ast.Expr) types.Type {
	call, ok := expression.(*ast.CallExpr)
	if !ok || pkg.TypesInfo.Types[call].Type != nil {
		return pkg.TypesInfo.TypeOf(expression)
	}
	if function := pkg.TypesInfo.TypeOf(call.Fun); function != nil {
		if signature, ok := function.Underlying().(*types.Signature); ok && signature.Results().Len() == 1 {
			return signature.Results().At(0).Type()
		}
	}
	return nil
}

func (l *lowerer) resolveType(t types.Type) types.Type {
	if t == nil {
		return nil
	}
	value := types.Unalias(t)
	if parameter, ok := value.(*types.TypeParam); ok {
		for index := len(l.typeSubstitutions) - 1; index >= 0; index-- {
			if replacement := l.typeSubstitutions[index][parameter]; replacement != nil {
				return l.resolveType(replacement)
			}
		}
		return value
	}
	switch typed := value.(type) {
	case *types.Pointer:
		element := l.resolveType(typed.Elem())
		if types.Identical(element, typed.Elem()) {
			return typed
		}
		return types.NewPointer(element)
	case *types.Array:
		element := l.resolveType(typed.Elem())
		if types.Identical(element, typed.Elem()) {
			return typed
		}
		return types.NewArray(element, typed.Len())
	case *types.Slice:
		element := l.resolveType(typed.Elem())
		if types.Identical(element, typed.Elem()) {
			return typed
		}
		return types.NewSlice(element)
	case *types.Map:
		key, element := l.resolveType(typed.Key()), l.resolveType(typed.Elem())
		if types.Identical(key, typed.Key()) && types.Identical(element, typed.Elem()) {
			return typed
		}
		return types.NewMap(key, element)
	case *types.Chan:
		element := l.resolveType(typed.Elem())
		if types.Identical(element, typed.Elem()) {
			return typed
		}
		return types.NewChan(typed.Dir(), element)
	case *types.Named:
		if typed.TypeArgs().Len() == 0 {
			return typed
		}
		arguments := make([]types.Type, typed.TypeArgs().Len())
		changed := false
		for index := range arguments {
			arguments[index] = l.resolveType(typed.TypeArgs().At(index))
			changed = changed || !types.Identical(arguments[index], typed.TypeArgs().At(index))
		}
		if !changed {
			return typed
		}
		instance, err := types.Instantiate(nil, typed.Origin(), arguments, true)
		if err != nil {
			return typed
		}
		return instance
	case *types.Struct:
		fields := make([]*types.Var, typed.NumFields())
		tags := make([]string, typed.NumFields())
		changed := false
		for index := range fields {
			field := typed.Field(index)
			fieldType := l.resolveType(field.Type())
			fields[index] = types.NewField(field.Pos(), field.Pkg(), field.Name(), fieldType, field.Embedded())
			tags[index] = typed.Tag(index)
			changed = changed || !types.Identical(fieldType, field.Type())
		}
		if changed {
			return types.NewStruct(fields, tags)
		}
	case *types.Tuple:
		variables := make([]*types.Var, typed.Len())
		changed := false
		for index := range variables {
			variable := typed.At(index)
			variableType := l.resolveType(variable.Type())
			variables[index] = types.NewVar(variable.Pos(), variable.Pkg(), variable.Name(), variableType)
			changed = changed || !types.Identical(variableType, variable.Type())
		}
		if changed {
			return types.NewTuple(variables...)
		}
	case *types.Signature:
		parameters, results := l.resolveType(typed.Params()).(*types.Tuple), l.resolveType(typed.Results()).(*types.Tuple)
		if parameters != typed.Params() || results != typed.Results() {
			return types.NewSignatureType(nil, nil, nil, parameters, results, typed.Variadic())
		}
	}
	return value
}

func (l *lowerer) collectTypeSubstitutions(pattern, actual types.Type, substitutions map[*types.TypeParam]types.Type) {
	if pattern == nil || actual == nil {
		return
	}
	pattern = types.Unalias(pattern)
	actual = l.resolveType(actual)
	actual = types.Unalias(actual)
	if parameter, ok := pattern.(*types.TypeParam); ok {
		if existing := substitutions[parameter]; existing == nil || types.Identical(existing, actual) {
			substitutions[parameter] = actual
		}
		return
	}
	switch pattern := pattern.(type) {
	case *types.Pointer:
		if actual, ok := actual.(*types.Pointer); ok {
			l.collectTypeSubstitutions(pattern.Elem(), actual.Elem(), substitutions)
		}
	case *types.Array:
		if actual, ok := actual.Underlying().(*types.Array); ok && pattern.Len() == actual.Len() {
			l.collectTypeSubstitutions(pattern.Elem(), actual.Elem(), substitutions)
		}
	case *types.Slice:
		if actual, ok := actual.Underlying().(*types.Slice); ok {
			l.collectTypeSubstitutions(pattern.Elem(), actual.Elem(), substitutions)
		}
	case *types.Map:
		if actual, ok := actual.Underlying().(*types.Map); ok {
			l.collectTypeSubstitutions(pattern.Key(), actual.Key(), substitutions)
			l.collectTypeSubstitutions(pattern.Elem(), actual.Elem(), substitutions)
		}
	case *types.Named:
		actualNamed, ok := actual.(*types.Named)
		if !ok || pattern.Origin() != actualNamed.Origin() || pattern.TypeArgs().Len() != actualNamed.TypeArgs().Len() {
			return
		}
		for index := 0; index < pattern.TypeArgs().Len(); index++ {
			l.collectTypeSubstitutions(pattern.TypeArgs().At(index), actualNamed.TypeArgs().At(index), substitutions)
		}
	case *types.Struct:
		actualStruct, ok := actual.Underlying().(*types.Struct)
		if !ok || pattern.NumFields() != actualStruct.NumFields() {
			return
		}
		for index := 0; index < pattern.NumFields(); index++ {
			l.collectTypeSubstitutions(pattern.Field(index).Type(), actualStruct.Field(index).Type(), substitutions)
		}
	}
}

func (l *lowerer) inferCallTypeSubstitutions(signature, callSignature *types.Signature, args []callArgument) map[*types.TypeParam]types.Type {
	substitutions := map[*types.TypeParam]types.Type{}
	argument := 0
	if signature.Recv() != nil && len(args) != 0 {
		l.collectTypeSubstitutions(signature.Recv().Type(), args[0].value.type_, substitutions)
		argument++
	}
	for index := 0; index < signature.Params().Len() && argument < len(args); index++ {
		parameter := signature.Params().At(index).Type()
		if signature.Variadic() && index == signature.Params().Len()-1 {
			slice, _ := types.Unalias(parameter).Underlying().(*types.Slice)
			for ; argument < len(args); argument++ {
				if args[argument].value.type_ != nil {
					l.collectTypeSubstitutions(slice.Elem(), args[argument].value.type_, substitutions)
				}
			}
			break
		}
		if args[argument].value.type_ != nil {
			l.collectTypeSubstitutions(parameter, args[argument].value.type_, substitutions)
		}
		argument++
	}
	if callSignature != nil {
		offset := 0
		if signature.Recv() != nil && callSignature.Params().Len() == signature.Params().Len()+1 {
			l.collectTypeSubstitutions(signature.Recv().Type(), callSignature.Params().At(0).Type(), substitutions)
			offset = 1
		}
		for index := 0; index < signature.Params().Len() && index+offset < callSignature.Params().Len(); index++ {
			l.collectTypeSubstitutions(signature.Params().At(index).Type(), callSignature.Params().At(index+offset).Type(), substitutions)
		}
		for index := 0; index < signature.Results().Len() && index < callSignature.Results().Len(); index++ {
			l.collectTypeSubstitutions(signature.Results().At(index).Type(), callSignature.Results().At(index).Type(), substitutions)
		}
	}
	return substitutions
}

func callableInstance(pkg *packages.Package, expression ast.Expr) (types.Instance, bool) {
	switch expression := expression.(type) {
	case *ast.IndexExpr:
		return callableInstance(pkg, expression.X)
	case *ast.IndexListExpr:
		return callableInstance(pkg, expression.X)
	case *ast.Ident:
		instance, ok := pkg.TypesInfo.Instances[expression]
		return instance, ok
	case *ast.SelectorExpr:
		instance, ok := pkg.TypesInfo.Instances[expression.Sel]
		return instance, ok
	default:
		return types.Instance{}, false
	}
}

func (l *lowerer) containsEntityView(t types.Type) bool {
	return containsType(t, func(part types.Type) bool {
		_, exists := l.entityBinding(part)
		return exists
	})
}

// containsType reports whether matches returns true for t or a type inside its
// arrays and structs.
func containsType(t types.Type, matches func(types.Type) bool) bool {
	var inspect func(types.Type, map[types.Type]bool) bool
	inspect = func(value types.Type, visiting map[types.Type]bool) bool {
		if value == nil {
			return false
		}
		value = types.Unalias(value)
		if matches(value) {
			return true
		}
		if visiting[value] {
			return false
		}
		visiting[value] = true
		defer delete(visiting, value)
		switch underlying := value.Underlying().(type) {
		case *types.Array:
			return inspect(underlying.Elem(), visiting)
		case *types.Tuple:
			for item := range underlying.Variables() {
				if inspect(item.Type(), visiting) {
					return true
				}
			}
		case *types.Struct:
			for index := 0; index < underlying.NumFields(); index++ {
				if inspect(underlying.Field(index).Type(), visiting) {
					return true
				}
			}
		}
		return false
	}
	return inspect(t, map[types.Type]bool{})
}

func (l *lowerer) containsAggregateDescriptor(t types.Type) bool {
	if t == nil {
		return false
	}
	root := types.Unalias(l.resolveType(t))
	if _, pointer := root.(*types.Pointer); pointer || isContainerType(root) || isInterfaceType(root) {
		return false
	}
	var inspect func(types.Type, map[types.Type]bool) bool
	inspect = func(value types.Type, visiting map[types.Type]bool) bool {
		if value == nil {
			return false
		}
		value = types.Unalias(value)
		if _, pointer := value.(*types.Pointer); pointer {
			_, entity := l.entityBinding(value)
			return !entity
		}
		if isContainerType(value) {
			return true
		}
		if isInterfaceType(value) {
			return true
		}
		if visiting[value] {
			return false
		}
		visiting[value] = true
		defer delete(visiting, value)
		switch underlying := value.Underlying().(type) {
		case *types.Array:
			return inspect(underlying.Elem(), visiting)
		case *types.Struct:
			for index := 0; index < underlying.NumFields(); index++ {
				if inspect(underlying.Field(index).Type(), visiting) {
					return true
				}
			}
		}
		return false
	}
	return inspect(t, map[types.Type]bool{})
}

func (l *lowerer) attachAggregate(value lowerValue, node ast.Node) lowerValue {
	return l.attachAggregateShape(value, node, false)
}

func (l *lowerer) attachAggregateShape(value lowerValue, node ast.Node, full bool) lowerValue {
	if !full && !l.containsAggregateDescriptor(value.type_) {
		return value
	}
	var itemTypes []types.Type
	switch underlying := types.Unalias(value.type_).Underlying().(type) {
	case *types.Struct:
		itemTypes = make([]types.Type, underlying.NumFields())
		for index := range itemTypes {
			itemTypes[index] = underlying.Field(index).Type()
		}
	case *types.Array:
		itemTypes = make([]types.Type, int(underlying.Len()))
		for index := range itemTypes {
			itemTypes[index] = underlying.Elem()
		}
	default:
		return value
	}
	fields := make([]lowerValue, len(itemTypes))
	offset := 0
	for index, itemType := range itemTypes {
		fieldType := l.resolveType(itemType)
		size := l.runtimeTypeOf(fieldType).Slots
		if isPointerType(fieldType) {
			if _, entity := l.entityBinding(fieldType); !entity {
				size = 1
			}
		}
		field := lowerValue{type_: fieldType, slots: value.slots[offset : offset+size]}
		if len(value.places) != 0 {
			field.places = value.places[offset : offset+size]
		}
		if binding, exists := l.entityBinding(fieldType); exists {
			field.entity = &entityReferenceValue{binding: binding}
		} else {
			switch {
			case isPointerType(fieldType):
				if l.isAggregatePointerType(fieldType) {
					variant := finiteVariant[lowerValue]{alternatives: []lowerValue{{type_: fieldType, nilPointer: true}}, tag: field, history: l.newTargetHistory(field)}
					field.slots = nil
					field.places = nil
					field.aggregatePointer = &variant
					l.store(variant.tag, scalarValue(ir.Const{}, types.Typ[types.Int]), node)
				} else {
					variant := finiteVariant[[]ir.Place]{alternatives: [][]ir.Place{nil}, tag: field, history: l.newTargetHistory(field)}
					field.slots = nil
					field.places = nil
					field.pointer = &pointerValue{finiteVariant: variant}
					l.store(variant.tag, scalarValue(ir.Const{}, types.Typ[types.Int]), node)
				}
			case isContainerType(fieldType):
				variant := finiteVariant[lowerValue]{tag: field, history: l.newTargetHistory(field)}
				field.slots = nil
				field.places = nil
				field.containerVariant = &variant
				l.store(variant.tag, scalarValue(ir.Const{Value: -1}, types.Typ[types.Int]), node)
			case isInterfaceType(fieldType):
				variant := finiteVariant[lowerValue]{tag: field, history: l.newTargetHistory(field)}
				field.slots = nil
				field.places = nil
				field.interface_ = &interfaceValue{finiteVariant: variant}
				l.store(variant.tag, scalarValue(ir.Const{Value: -1}, types.Typ[types.Int]), node)
			default:
				field = l.attachAggregateShape(field, node, full)
			}
		}
		fields[index] = field
		offset += size
	}
	value.aggregate = &aggregateValue{fields: fields}
	return value
}

func (l *lowerer) newAggregateCell(name string, t types.Type, node ast.Node) lowerValue {
	return l.attachAggregate(l.allocZeroed(name, t, node), node)
}

func (l *lowerer) newFullAggregateCell(name string, t types.Type, node ast.Node) lowerValue {
	return l.attachAggregateShape(l.allocZeroed(name, t, node), node, true)
}

func (l *lowerer) storeAggregate(destination, source lowerValue, node ast.Node) {
	if destination.aggregate == nil && source.aggregate != nil {
		destination = l.attachLevelGlobalAggregate(destination, node)
	}
	if destination.aggregate == nil || source.aggregate == nil {
		if destination.type_ != nil && source.type_ != nil && types.Identical(destination.type_, source.type_) && len(destination.slots) == len(source.slots) {
			l.store(destination, source, node)
			return
		}
		l.errorAt(node, "aggregate descriptor assignment requires identical struct types")
		return
	}
	if len(destination.aggregate.fields) != len(source.aggregate.fields) {
		l.errorAt(node, "aggregate descriptor assignment requires identical struct types")
		return
	}
	for index := range destination.aggregate.fields {
		dst, src := destination.aggregate.fields[index], source.aggregate.fields[index]
		l.storeDescriptor(dst, src, node)
	}
}

func (l *lowerer) copyAggregate(name string, source lowerValue, node ast.Node) lowerValue {
	destination := l.newAggregateCell(name, source.type_, node)
	l.storeAggregate(destination, source, node)
	return destination
}

func (l *lowerer) isAggregatePointerType(t types.Type) bool {
	pointer, ok := types.Unalias(l.resolveType(t)).(*types.Pointer)
	return ok && l.containsAggregateDescriptor(pointer.Elem())
}

func (l *lowerer) newHelperResultCell(name string, t types.Type, node ast.Node) lowerValue {
	t = l.resolveType(t)
	if isFunctionType(t) || isInterfaceType(t) {
		if isInterfaceType(t) {
			return l.newInterfaceValue(name+".interface", t, node)
		}
		return lowerValue{type_: t}
	}
	if _, callableArray := callableArrayType(t); callableArray {
		return l.newCallableArray(name+".callable", t, node)
	}
	if binding, entityView := l.entityBinding(t); entityView {
		return l.newEntityViewLocal(name+".entity", t, binding, node)
	}
	if l.isAggregatePointerType(t) {
		return l.newAggregatePointerCell(name+".aggregate.pointer", t, node)
	}
	if isPointerType(t) {
		return l.newPointerCell(name+".pointer", t, node)
	}
	if isContainerType(t) {
		return l.newContainerCell(name+".container", t, node)
	}
	if l.containsAggregateDescriptor(t) {
		return l.newAggregateCell(name+".aggregate", t, node)
	}
	return l.allocZeroed(name, t, node)
}

// needsDescriptor reports whether a value of t is more than its slots.
func (l *lowerer) needsDescriptor(t types.Type) bool {
	_, callableArray := callableArrayType(t)
	return callableArray || isFunctionType(t) || isInterfaceType(t) || isPointerType(t) || isContainerType(t) || l.containsAggregateDescriptor(t)
}

// namedResults reports whether the results of a function have names.
func namedResults(t *ast.FuncType) bool {
	return t.Results != nil && len(t.Results.List) != 0 && len(t.Results.List[0].Names) != 0
}

func (l *lowerer) newDescriptorMultiResult(name string, t types.Type, node ast.Node) (lowerValue, bool) {
	tuple, ok := types.Unalias(l.resolveType(t)).(*types.Tuple)
	if !ok {
		return lowerValue{}, false
	}
	needsDescriptor := false
	for index := 0; index < tuple.Len(); index++ {
		needsDescriptor = needsDescriptor || l.needsDescriptor(l.resolveType(tuple.At(index).Type()))
	}
	if !needsDescriptor {
		return lowerValue{}, false
	}
	result := lowerValue{type_: t, multi: make([]lowerValue, tuple.Len())}
	for index := range result.multi {
		result.multi[index] = l.newHelperResultCell(fmt.Sprintf("%s.%d", name, index), tuple.At(index).Type(), node)
	}
	return result, true
}

func isAggregatePointerValue(value lowerValue) bool {
	return value.persistentPointer != nil && levelGlobalDeclarationHasDescriptors(value.persistentPointer.target) || value.aggregatePointer != nil || value.aggregate != nil && isPointerType(value.type_)
}

func sameAggregatePointerTarget(left, right lowerValue) bool {
	if left.nilPointer || right.nilPointer {
		return left.nilPointer && right.nilPointer
	}
	if left.persistentPointer != nil || right.persistentPointer != nil {
		return left.persistentPointer != nil && right.persistentPointer != nil &&
			left.persistentPointer.storage == right.persistentPointer.storage &&
			reflect.DeepEqual(left.persistentPointer.handle.slots, right.persistentPointer.handle.slots) &&
			samePlaces(left.persistentPointer.handle.places, right.persistentPointer.handle.places)
	}
	return left.aggregate != nil && left.aggregate == right.aggregate
}

func (l *lowerer) newAggregatePointerCell(name string, pointerType types.Type, node ast.Node) lowerValue {
	variant := newFiniteVariant[lowerValue](l, name+".aggregate.pointer", node)
	return lowerValue{type_: pointerType, aggregatePointer: &variant}
}

func (l *lowerer) mergeAggregatePointerValue(destination, source lowerValue, node ast.Node) lowerValue {
	if destination.aggregatePointer == nil {
		cell := l.newAggregatePointerCell("aggregate.pointer.variant", destination.type_, node)
		destination.aggregatePointer = cell.aggregatePointer
		if destination.aggregate != nil || destination.nilPointer {
			index, ok := destination.aggregatePointer.include(l, destination, sameAggregatePointerTarget)
			if !ok {
				l.errorAt(node, "finite aggregate pointer variant exceeds 256 alternatives")
				return destination
			}
			l.store(destination.aggregatePointer.tag, scalarValue(ir.Const{Value: float64(index)}, types.Typ[types.Int]), node)
		}
		destination.aggregate = nil
		destination.nilPointer = false
		destination.slots = nil
		destination.places = nil
	}
	variant := destination.aggregatePointer
	addAlternative := func(value lowerValue) int {
		value = l.adoptPersistentPointer(variant, value, node)
		index, ok := variant.include(l, value, sameAggregatePointerTarget)
		if !ok {
			l.errorAt(node, "finite aggregate pointer variant exceeds 256 alternatives")
			return -1
		}
		return index
	}
	if source.aggregatePointer == nil {
		if source.aggregate == nil && source.persistentPointer == nil && !source.nilPointer {
			l.errorAt(node, "aggregate pointer assignment requires an aggregate address or nil")
			return destination
		}
		index := addAlternative(source)
		if index >= 0 {
			l.store(variant.tag, scalarValue(ir.Const{Value: float64(index)}, types.Typ[types.Int]), node)
		}
		return destination
	}
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(source.aggregatePointer.targets(l, node)))
	cases := make([]ir.SwitchCase, len(blocks))
	for index := range blocks {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(source.aggregatePointer.tag.slots[0], cases, invalid)
	for index, alternative := range source.aggregatePointer.alternatives {
		l.setCurrent(blocks[index])
		mapped := addAlternative(alternative)
		if mapped >= 0 {
			l.store(variant.tag, scalarValue(ir.Const{Value: float64(mapped)}, types.Typ[types.Int]), node)
		}
		l.jump(merge)
	}
	l.setCurrent(invalid)
	_ = l.builder.MarkUnreachable()
	l.setCurrent(merge)
	return destination
}

func (l *lowerer) copyAggregatePointerValue(name string, source lowerValue, node ast.Node) lowerValue {
	destination := l.newAggregatePointerCell(name, source.type_, node)
	return l.mergeAggregatePointerValue(destination, source, node)
}

// zeroOf is the zero value of t.
func (l *lowerer) zeroOf(t types.Type, node ast.Node) lowerValue {
	value := l.typed(lowerValue{type_: t, nilPointer: isPointerType(t)}, t)
	switch {
	case value.nilPointer && l.isAggregatePointerType(t):
		return l.copyAggregatePointerValue("zero", value, node)
	case value.nilPointer || value.entity != nil:
		return value
	case l.needsDescriptor(t):
		return l.newDescriptorCell("zero", t, node)
	default:
		return l.zeroRuntimeValue(t)
	}
}

func (l *lowerer) newDescriptorCell(name string, t types.Type, node ast.Node) lowerValue {
	t = l.resolveType(t)
	if binding, exists := l.entityBinding(t); exists {
		view := l.newEntityViewLocal(name, t, binding, node)
		view.entity.origin.none = true
		return view
	}
	if l.containsAggregateDescriptor(t) {
		return l.newAggregateCell(name, t, node)
	}
	if isInterfaceType(t) {
		return l.newInterfaceValue(name, t, node)
	}
	if isPointerType(t) {
		if l.isAggregatePointerType(t) {
			return l.newAggregatePointerCell(name, t, node)
		}
		return l.newPointerCell(name, t, node)
	}
	if isContainerType(t) {
		return l.newContainerCell(name, t, node)
	}
	return l.allocZeroed(name, t, node)
}

func (l *lowerer) storeDescriptor(destination, source lowerValue, node ast.Node) {
	switch {
	case destination.interface_ != nil:
		l.storeInterfaceValue(destination, source, node)
	case destination.persistentPointer != nil:
		l.storePersistentPointer(destination, source, node)
	case destination.aggregatePointer != nil || isAggregatePointerValue(source):
		if destination.aggregatePointer == nil || (!isAggregatePointerValue(source) && !source.nilPointer) {
			l.errorAt(node, "descriptor aggregate pointer assignment requires an aggregate address or nil")
			return
		}
		l.mergeAggregatePointerValue(destination, source, node)
	case destination.aggregate != nil || source.aggregate != nil:
		l.storeAggregate(destination, source, node)
	case destination.entity != nil || source.entity != nil:
		l.storeEntityView(destination, source, node)
	case destination.interface_ != nil || source.interface_ != nil:
		if destination.interface_ == nil {
			l.errorAt(node, "descriptor interface assignment requires an interface destination")
			return
		}
		l.storeInterfaceValue(destination, source, node)
	case destination.pointer != nil || isStaticPointer(source):
		if destination.pointer == nil || !isStaticPointer(source) {
			l.errorAt(node, "descriptor pointer assignment requires a finite pointer source")
			return
		}
		l.mergePointerValue(destination, source, node)
	case destination.containerVariant != nil || isContainerValue(source):
		if destination.containerVariant == nil || !isContainerValue(source) {
			l.errorAt(node, "descriptor container assignment requires a container source")
			return
		}
		l.mergeContainerValue(destination, source, node)
	default:
		l.store(destination, source, node)
	}
}

func aggregatePath(value lowerValue, path []int) (lowerValue, bool) {
	for _, index := range path {
		if value.aggregate == nil || index < 0 || index >= len(value.aggregate.fields) {
			return lowerValue{}, false
		}
		value = value.aggregate.fields[index]
	}
	return value, true
}

func (l *lowerer) indexAggregateArray(base lowerValue, array *types.Array, index lowerValue, node, indexNode ast.Node) lowerValue {
	index = l.materialize("aggregate.array.index", index, indexNode)
	condition := l.pure(resource.RuntimeFunctionAnd, node,
		l.pure(resource.RuntimeFunctionGreaterOr, node, index.slots[0], ir.Const{}),
		l.pure(resource.RuntimeFunctionLess, node, index.slots[0], ir.Const{Value: float64(array.Len())}))
	l.guard(node, condition)
	result := l.newDescriptorCell("aggregate.array.value", array.Elem(), node)
	switch element := types.Unalias(l.resolveType(array.Elem())); element.Underlying().(type) {
	case *types.Struct, *types.Array:
		if !isContainerType(element) {
			result = l.newFullAggregateCell("aggregate.array.value", array.Elem(), node)
		}
	}
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(base.aggregate.fields))
	cases := make([]ir.SwitchCase, len(blocks))
	for position := range blocks {
		blocks[position] = l.newBlock()
		cases[position] = ir.SwitchCase{Value: float64(position), Target: blocks[position].ID}
	}
	_ = l.builder.Switch(index.slots[0], cases, invalid)
	for position, block := range blocks {
		l.setCurrent(block)
		l.storeDescriptor(result, base.aggregate.fields[position], node)
		l.jump(merge)
	}
	l.setCurrent(invalid)
	_ = l.builder.MarkUnreachable()
	l.setCurrent(merge)
	load := aggregatePointerLoadValue{pointer: &finiteVariant[lowerValue]{alternatives: []lowerValue{base}, tag: scalarValue(ir.Const{}, types.Typ[types.Int])}}
	if base.aggregateLoad != nil {
		load = *base.aggregateLoad
	}
	load.path = append(append([]aggregatePointerPathStep(nil), load.path...), aggregatePointerPathStep{dynamic: index, isDynamic: true})
	result.aggregateLoad = &load
	return result
}

func (l *lowerer) loadAggregatePointer(value lowerValue, pointer *types.Pointer, node ast.Node) lowerValue {
	if value.aggregatePointer == nil || len(value.aggregatePointer.tag.slots) != 1 {
		l.errorAt(node, "dynamic aggregate pointer has no target tag")
		return zeroValue(pointer.Elem())
	}
	if len(value.aggregatePointer.targets(l, node)) == 1 && value.aggregatePointer.alternatives[0].persistentPointer != nil {
		l.guardWith(node, l.pure(resource.RuntimeFunctionEqual, node, value.aggregatePointer.tag.slots[0], ir.Const{}), "invalid aggregate pointer target", true)
		loaded := l.loadPersistentPointer(value.aggregatePointer.alternatives[0], pointer, node)
		return l.attachLevelGlobalAggregate(loaded, node)
	}
	result := l.newFullAggregateCell("aggregate.pointer.load", pointer.Elem(), node)
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(value.aggregatePointer.alternatives))
	cases := make([]ir.SwitchCase, len(blocks))
	for index := range blocks {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(value.aggregatePointer.tag.slots[0], cases, invalid)
	for index, target := range value.aggregatePointer.alternatives {
		l.setCurrent(blocks[index])
		if target.nilPointer {
			l.terminateRuntime(node, "nil pointer dereference")
			continue
		}
		if target.persistentPointer != nil {
			loaded := l.loadPersistentPointer(target, pointer, node)
			if loaded.levelGlobal == nil {
				l.errorAt(node, "persistent aggregate pointer target has no structured layout")
			} else {
				loaded = l.attachLevelGlobalAggregate(loaded, node)
				l.storeAggregate(result, loaded, node)
			}
		} else if target.aggregate == nil {
			l.errorAt(node, "dynamic aggregate pointer target has no aggregate descriptor")
		} else {
			l.storeAggregate(result, target, node)
		}
		l.jump(merge)
	}
	l.setCurrent(invalid)
	_ = l.builder.MarkUnreachable()
	l.setCurrent(merge)
	result.aggregateLoad = &aggregatePointerLoadValue{pointer: value.aggregatePointer}
	return result
}

func (l *lowerer) storeAggregatePointerLoad(load *aggregatePointerLoadValue, source lowerValue, node ast.Node) {
	if load == nil || load.pointer == nil || len(load.pointer.tag.slots) != 1 {
		l.errorAt(node, "dynamic aggregate pointer assignment has no target tag")
		return
	}
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(load.pointer.targets(l, node)))
	cases := make([]ir.SwitchCase, len(blocks))
	for index := range blocks {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(load.pointer.tag.slots[0], cases, invalid)
	for index, target := range load.pointer.alternatives {
		l.setCurrent(blocks[index])
		if target.nilPointer {
			l.terminateRuntime(node, "nil pointer dereference")
			continue
		}
		l.storeAggregatePointerPath(target, load.path, source, node, true)
		l.jump(merge)
	}
	l.setCurrent(invalid)
	_ = l.builder.MarkUnreachable()
	l.setCurrent(merge)
}

func (l *lowerer) storeAggregatePointerPath(value lowerValue, path []aggregatePointerPathStep, source lowerValue, node ast.Node, dereference bool) {
	if value.persistentPointer != nil && (dereference || len(path) != 0) {
		pointer, ok := types.Unalias(value.type_).(*types.Pointer)
		if !ok {
			l.errorAt(node, "persistent aggregate pointer target has invalid type")
			return
		}
		value = l.loadPersistentPointer(value, pointer, node)
		value = l.attachLevelGlobalAggregate(value, node)
	}
	if len(path) == 0 {
		l.storeDescriptor(value, source, node)
		return
	}
	step := path[0]
	if step.isDynamic && value.aggregate == nil {
		element, ok := l.aggregateElement(value, step.dynamic, node)
		if !ok {
			l.errorAt(node, "dynamic aggregate pointer assignment path is invalid")
			return
		}
		l.storeAggregatePointerPath(element, path[1:], source, node, false)
		return
	}
	if !step.isDynamic {
		child, ok := l.aggregateChild(value, step.index)
		if !ok {
			l.errorAt(node, "dynamic aggregate pointer assignment path is invalid")
			return
		}
		l.storeAggregatePointerPath(child, path[1:], source, node, false)
		return
	}
	if len(step.dynamic.slots) != 1 {
		l.errorAt(node, "dynamic aggregate pointer array path has no index")
		return
	}
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(value.aggregate.fields))
	cases := make([]ir.SwitchCase, len(blocks))
	for index := range blocks {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(step.dynamic.slots[0], cases, invalid)
	for index, block := range blocks {
		l.setCurrent(block)
		l.storeAggregatePointerPath(value.aggregate.fields[index], path[1:], source, node, false)
		l.jump(merge)
	}
	l.setCurrent(invalid)
	_ = l.builder.MarkUnreachable()
	l.setCurrent(merge)
}

func (l *lowerer) addressAggregatePointerLoad(load *aggregatePointerLoadValue, pointerType types.Type, node ast.Node) lowerValue {
	if load == nil || load.pointer == nil || len(load.pointer.tag.slots) != 1 {
		l.errorAt(node, "dynamic aggregate pointer address has no target tag")
		return zeroValue(pointerType)
	}
	alternatives := make([]lowerValue, len(load.pointer.targets(l, node)))
	for index, target := range load.pointer.alternatives {
		if pointer, ok := types.Unalias(target.type_).(*types.Pointer); ok && target.persistentPointer != nil {
			selected := l.pure(resource.RuntimeFunctionEqual, node, load.pointer.tag.slots[0], ir.Const{Value: float64(index)})
			target = l.attachLevelGlobalAggregate(l.loadPersistentPointerIf(selected, target, pointer, node), node)
		}
		alternatives[index] = l.addressAggregatePointerPath(target, load.path, pointerType, node)
	}
	return l.addressVariant(alternatives, load.pointer.tag, pointerType, node)
}

func (l *lowerer) addressAggregatePointerPath(value lowerValue, path []aggregatePointerPathStep, pointerType types.Type, node ast.Node) lowerValue {
	if value.nilPointer {
		return lowerValue{type_: pointerType, nilPointer: true}
	}
	if value.persistentPointer != nil && len(path) != 0 {
		pointer, ok := types.Unalias(value.type_).(*types.Pointer)
		if !ok {
			l.errorAt(node, "persistent aggregate pointer target has invalid type")
			return zeroValue(pointerType)
		}
		value = l.loadPersistentPointer(value, pointer, node)
		value = l.attachLevelGlobalAggregate(value, node)
	}
	if len(path) == 0 {
		if value.levelGlobal != nil {
			handle := scalarValue(l.pure(resource.RuntimeFunctionAdd, node, value.levelGlobal.base, ir.Const{Value: 1}), types.Typ[types.Int])
			return lowerValue{type_: pointerType, persistentPointer: &persistentPointerValue{
				handle: handle, storage: value.levelGlobal.storage, target: value.levelGlobal.declaration,
				read: value.levelGlobal.read, write: value.levelGlobal.write,
			}}
		}
		if value.persistentPointer != nil {
			l.errorAt(node, "address of a persistent pointer field is not supported")
			return zeroValue(pointerType)
		}
		if len(value.places) != len(value.slots) || len(value.places) == 0 && !l.isZeroSizeType(value.type_) {
			l.errorAt(node, "address operand is not representable as a DSL place")
			return zeroValue(pointerType)
		}
		if value.places == nil {
			value.places = []ir.Place{}
		}
		value.type_ = pointerType
		return l.freezePointerValue(value, node)
	}
	step := path[0]
	if step.isDynamic && value.aggregate == nil {
		element, ok := l.aggregateElement(value, step.dynamic, node)
		if !ok {
			l.errorAt(node, "dynamic aggregate pointer address path is invalid")
			return zeroValue(pointerType)
		}
		return l.addressAggregatePointerPath(element, path[1:], pointerType, node)
	}
	if !step.isDynamic {
		child, ok := l.aggregateChild(value, step.index)
		if !ok {
			l.errorAt(node, "dynamic aggregate pointer address path is invalid")
			return zeroValue(pointerType)
		}
		return l.addressAggregatePointerPath(child, path[1:], pointerType, node)
	}
	if len(step.dynamic.slots) != 1 {
		l.errorAt(node, "dynamic aggregate pointer address array path has no index")
		return zeroValue(pointerType)
	}
	alternatives := make([]lowerValue, len(value.aggregate.fields))
	for index := range value.aggregate.fields {
		alternatives[index] = l.addressAggregatePointerPath(value.aggregate.fields[index], path[1:], pointerType, node)
	}
	return l.addressVariant(alternatives, step.dynamic, pointerType, node)
}

// addressVariant combines the addresses that tag selects from into one pointer.
func (l *lowerer) addressVariant(alternatives []lowerValue, tag lowerValue, pointerType types.Type, node ast.Node) lowerValue {
	// The pointer may be reassigned while this address is still in use.
	tag = l.materialize("pointer.address.tag", tag, node)
	descriptors, simple := l.isAggregatePointerType(pointerType), true
	places := make([][]ir.Place, len(alternatives))
	for index, alternative := range alternatives {
		if alternative.pointer != nil || alternative.aggregatePointer != nil || !descriptors && alternative.persistentPointer != nil {
			simple = false
		}
		places[index] = alternative.places
	}
	if simple && descriptors {
		return lowerValue{type_: pointerType, aggregatePointer: &finiteVariant[lowerValue]{alternatives: alternatives, tag: tag}}
	}
	if simple {
		return lowerValue{type_: pointerType, pointer: &pointerValue{finiteVariant: finiteVariant[[]ir.Place]{alternatives: places, tag: tag}}}
	}
	// An array index inside a target selects again: resolve both choices here.
	result := l.newDescriptorCell("pointer.address", pointerType, node)
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(alternatives))
	cases := make([]ir.SwitchCase, len(blocks))
	for index := range blocks {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(tag.slots[0], cases, invalid)
	for index, block := range blocks {
		l.setCurrent(block)
		l.storeDescriptor(result, alternatives[index], node)
		l.jump(merge)
	}
	l.setCurrent(invalid)
	_ = l.builder.MarkUnreachable()
	l.setCurrent(merge)
	return result
}

// aggregateChild selects a struct field or a fixed array element. Loads give
// every level a descriptor, but parts of a target without pointers, containers
// or interfaces have none and are cut out of its places.
func (l *lowerer) aggregateChild(value lowerValue, index int) (lowerValue, bool) {
	if value.aggregate != nil {
		if index < 0 || index >= len(value.aggregate.fields) {
			return lowerValue{}, false
		}
		return value.aggregate.fields[index], true
	}
	var childType types.Type
	offset := 0
	switch underlying := types.Unalias(l.resolveType(value.type_)).Underlying().(type) {
	case *types.Struct:
		if index < 0 || index >= underlying.NumFields() {
			return lowerValue{}, false
		}
		for field := range index {
			offset += l.runtimeTypeOf(underlying.Field(field).Type()).Slots
		}
		childType = l.resolveType(underlying.Field(index).Type())
	case *types.Array:
		if index < 0 || int64(index) >= underlying.Len() {
			return lowerValue{}, false
		}
		childType = l.resolveType(underlying.Elem())
		offset = index * l.runtimeTypeOf(childType).Slots
	default:
		return lowerValue{}, false
	}
	size := l.runtimeTypeOf(childType).Slots
	if len(value.places) != len(value.slots) || offset+size > len(value.places) {
		return lowerValue{}, false
	}
	child := lowerValue{type_: childType, slots: value.slots[offset : offset+size], places: value.places[offset : offset+size]}
	if binding, exists := l.entityBinding(childType); exists {
		child.entity = &entityReferenceValue{binding: binding}
	}
	return child, true
}

// aggregateElement selects a run-time element of a fixed array without
// descriptors. The load that produced index has checked it.
func (l *lowerer) aggregateElement(value, index lowerValue, node ast.Node) (lowerValue, bool) {
	array, ok := types.Unalias(l.resolveType(value.type_)).Underlying().(*types.Array)
	if !ok || len(index.slots) != 1 || len(value.places) == 0 && !l.isZeroSizeType(value.type_) {
		return lowerValue{}, false
	}
	size := l.runtimeTypeOf(array.Elem()).Slots
	element := lowerValue{type_: l.resolveType(array.Elem()), slots: make([]ir.Expr, size), places: make([]ir.Place, size)}
	for offset := range size {
		place := l.dynamicArrayPlace(value.places[0], index.slots[0], int(array.Len()), size, offset, node)
		if place == nil {
			return lowerValue{}, false
		}
		element.places[offset], element.slots[offset] = place, ir.Load{Place: place}
	}
	if binding, exists := l.entityBinding(element.type_); exists {
		element.entity = &entityReferenceValue{binding: binding}
	}
	return element, true
}

// isZeroSizeType reports whether t is a struct or array that holds no data.
// Such a value has no places, but its address and methods are valid. A value
// whose declaration was rejected has no type.
func (l *lowerer) isZeroSizeType(t types.Type) bool {
	if t == nil {
		return false
	}
	t = types.Unalias(l.resolveType(t))
	switch t.Underlying().(type) {
	case *types.Struct, *types.Array:
		return !isContainerType(t) && l.runtimeTypeOf(t).Slots == 0
	}
	return false
}

// zeroRuntimeValue is the zero value of t in memory. Nil entity views and unassigned buckets use -1.
func (l *lowerer) zeroRuntimeValue(t types.Type) lowerValue {
	t = l.resolveType(t)
	usesMinusOne := func(part types.Type) bool {
		_, view := l.entityBinding(part)
		return view || !isPointerType(part) && typeID(part) == rootID("Bucket")
	}
	slots := []ir.Expr{}
	var add func(types.Type)
	add = func(part types.Type) {
		part = l.resolveType(part)
		if usesMinusOne(part) {
			slots = append(slots, ir.Const{Value: -1})
			return
		}
		if containsType(part, usesMinusOne) {
			switch underlying := part.Underlying().(type) {
			case *types.Struct:
				for field := range underlying.Fields() {
					add(field.Type())
				}
				return
			case *types.Array:
				for range underlying.Len() {
					add(underlying.Elem())
				}
				return
			case *types.Tuple:
				for item := range underlying.Variables() {
					add(item.Type())
				}
				return
			}
		}
		for range l.runtimeTypeOf(types.NewArray(part, 1)).Slots {
			slots = append(slots, ir.Const{})
		}
	}
	if containsType(t, usesMinusOne) {
		add(t)
	} else {
		for range l.runtimeTypeOf(t).Slots {
			slots = append(slots, ir.Const{})
		}
	}
	return lowerValue{type_: t, slots: slots}
}

func zeroValue(t types.Type) lowerValue {
	typ := irTypeOf(t)
	slots := make([]ir.Expr, typ.Slots)
	for i := range slots {
		slots[i] = ir.Const{}
	}
	return lowerValue{type_: t, slots: slots}
}

func namedResourceHandle(t types.Type) string {
	switch typeID(t) {
	case rootID("Sprite"):
		return "Sprite"
	case rootID("Clip"):
		return "Clip"
	case rootID("Effect"):
		return "Effect"
	case rootID("Text"):
		return "Text"
	case rootID("Icon"):
		return "Icon"
	default:
		return ""
	}
}

func containedResourceHandle(t types.Type, visiting map[types.Type]bool) string {
	t = types.Unalias(t)
	if kind := namedResourceHandle(t); kind != "" {
		return kind
	}
	if visiting[t] {
		return ""
	}
	visiting[t] = true
	defer delete(visiting, t)
	switch underlying := t.Underlying().(type) {
	case *types.Array:
		return containedResourceHandle(underlying.Elem(), visiting)
	case *types.Struct:
		for i := 0; i < underlying.NumFields(); i++ {
			if kind := containedResourceHandle(underlying.Field(i).Type(), visiting); kind != "" {
				return kind
			}
		}
	}
	return ""
}

func containsResourceHandle(t types.Type) string {
	return containedResourceHandle(t, map[types.Type]bool{})
}

func constantExpr(value constant.Value) (ir.Expr, bool) {
	if value == nil {
		return nil, false
	}
	if value.Kind() == constant.Bool {
		if constant.BoolVal(value) {
			return ir.Const{Value: 1}, true
		}
		return ir.Const{}, true
	}
	if value.Kind() == constant.Int || value.Kind() == constant.Float {
		f, _ := constant.Float64Val(constant.ToFloat(value))
		return ir.Const{Value: f}, true
	}
	return nil, false
}

func (l *lowerer) alloc(name string, t types.Type) lowerValue {
	t = l.resolveType(t)
	typ := l.runtimeTypeOf(t)
	poolKey := localTypePoolKey(typ)
	var value ir.Value
	var id int
	if pool := l.localPool[poolKey]; len(pool) != 0 {
		id = pool[len(pool)-1]
		l.localPool[poolKey] = pool[:len(pool)-1]
		value = l.builder.ReuseLocal(id, name, typ)
		if len(l.regions) != 0 {
			region := l.regions[len(l.regions)-1]
			region.reused = append(region.reused, id)
		}
	} else {
		id = len(l.builder.Function().Locals)
		value = l.builder.NewLocal(name, typ)
	}
	if len(l.localScopes) != 0 {
		last := len(l.localScopes) - 1
		l.localScopes[last] = append(l.localScopes[last], id)
	}
	return lowerValue{type_: t, slots: value.Slots, places: ir.Places(value)}
}

func (l *lowerer) beginInlineLocalScope() {
	if l.localPool == nil {
		l.localPool = map[string][]int{}
	}
	l.localScopes = append(l.localScopes, nil)
	l.scopeBirths = append(l.scopeBirths, l.births)
}

func (l *lowerer) endInlineLocalScope(result lowerValue) {
	last := len(l.localScopes) - 1
	locals := l.localScopes[last]
	l.localScopes = l.localScopes[:last]
	l.scopeBirths = l.scopeBirths[:last]
	if len(result.multi) != 0 || result.callable != nil || result.callableArray != nil || result.pointer != nil || result.pointerLoad != nil || result.container != nil || result.containerVariant != nil || result.interface_ != nil || result.entity != nil || result.variadic != nil || result.stream != nil || result.levelGlobal != nil || result.aggregate != nil || result.aggregatePointer != nil || result.aggregateLoad != nil {
		return
	}
	escaped := map[int]bool{}
	for _, slot := range result.slots {
		collectLocalIDsExpr(slot, escaped)
	}
	for _, place := range result.places {
		collectLocalIDsPlace(place, escaped)
	}
	for id, static := range l.staticLocals {
		if escaped[id] {
			collectLocalIDsExpr(static.offset, escaped)
		}
	}
	released := map[int]bool{}
	for _, id := range locals {
		if id < 0 || id >= len(l.builder.Function().Locals) || escaped[id] || released[id] || l.keptLocals[id] {
			continue
		}
		released[id] = true
		l.forgetLocal(id)
		typ := l.builder.Function().Locals[id]
		key := localTypePoolKey(typ)
		l.localPool[key] = append(l.localPool[key], id)
	}
}

func localTypePoolKey(typ ir.Type) string {
	var builder strings.Builder
	var write func(ir.Type)
	write = func(value ir.Type) {
		fmt.Fprintf(&builder, "%d:%s:%d[", len(value.Name), value.Name, value.Slots)
		for _, field := range value.Fields {
			fmt.Fprintf(&builder, "%d:%s:%d=", len(field.Name), field.Name, field.Offset)
			write(field.Type)
		}
		builder.WriteByte(']')
	}
	write(typ)
	return builder.String()
}

func collectLocalIDsExpr(expr ir.Expr, ids map[int]bool) {
	switch value := expr.(type) {
	case ir.Load:
		collectLocalIDsPlace(value.Place, ids)
	case ir.RuntimeCall:
		for _, argument := range value.Args {
			collectLocalIDsExpr(argument, ids)
		}
	}
}

func collectLocalIDsPlace(place ir.Place, ids map[int]bool) {
	switch value := place.(type) {
	case ir.LocalPlace:
		ids[value.ID] = true
	case ir.IndexedLocalPlace:
		ids[value.ID] = true
		collectLocalIDsExpr(value.Index, ids)
	case ir.MemoryPlace:
		collectLocalIDsExpr(value.Index, ids)
	}
}

func entityViewType(t types.Type) ir.Type {
	return ir.Type{Name: "entity-view:" + t.String(), Slots: 1}
}

func (l *lowerer) allocEntityView(name string, value lowerValue, node ast.Node) lowerValue {
	if value.entity == nil || len(value.slots) != 1 {
		l.errorAt(node, "EntityRef.Get view requires exactly one entity index slot")
		return lowerValue{}
	}
	typ := entityViewType(value.type_)
	local := l.builder.NewLocal(name, typ)
	result := lowerValue{
		type_: value.type_, slots: local.Slots, places: ir.Places(local),
		entity: &entityReferenceValue{binding: value.entity.binding, origin: &viewOrigin{}},
	}
	result.entity.origin.add(value)
	if err := l.builder.Store(result.places, ir.Value{Type: typ, Slots: value.slots}, sourcePos(l.pkg, node.Pos())); err != nil {
		l.errorAt(node, "%v", err)
	}
	return result
}

func (l *lowerer) newEntityViewLocal(name string, t types.Type, binding archetypeBinding, node ast.Node) lowerValue {
	typ := entityViewType(t)
	local := l.builder.NewLocal(name, typ)
	result := lowerValue{
		type_: t, slots: local.Slots, places: ir.Places(local),
		entity: &entityReferenceValue{binding: binding, origin: &viewOrigin{}},
	}
	if err := l.builder.Store(result.places, ir.Value{Type: typ, Slots: []ir.Expr{ir.Const{Value: -1}}}, sourcePos(l.pkg, node.Pos())); err != nil {
		l.errorAt(node, "%v", err)
	}
	return result
}

// entityBinding returns the archetype of an EntityRef.Get view of type t. A view
// is a pointer: an archetype itself is plain data.
func (l *lowerer) entityBinding(t types.Type) (archetypeBinding, bool) {
	if !isPointerType(t) {
		return archetypeBinding{}, false
	}
	return l.archetype(t)
}

// archetype returns the archetype that t, or the type t points to, declares.
func (l *lowerer) archetype(t types.Type) (archetypeBinding, bool) {
	named, ok := namedType(t)
	if !ok {
		return archetypeBinding{}, false
	}
	binding, exists := l.archetypes[named]
	return binding, exists
}

func (l *lowerer) storeEntityView(dst, src lowerValue, node ast.Node) {
	if dst.entity == nil || len(dst.places) != 1 {
		l.errorAt(node, "EntityRef.Get view assignment requires one local entity index")
		return
	}
	if dst.entity.origin != nil {
		dst.entity.origin.add(src)
	}
	if src.nilPointer {
		if err := l.builder.Store(dst.places, ir.Value{Type: entityViewType(dst.type_), Slots: []ir.Expr{ir.Const{Value: -1}}}, sourcePos(l.pkg, node.Pos())); err != nil {
			l.errorAt(node, "%v", err)
		}
		return
	}
	if src.entity == nil || len(src.slots) != 1 {
		l.errorAt(node, "EntityRef.Get view assignment requires one local entity index")
		return
	}
	if dst.entity.binding.declaration != src.entity.binding.declaration {
		l.errorAt(node, "EntityRef.Get view assignment cannot change target archetype from %s to %s", dst.entity.binding.declaration.Name, src.entity.binding.declaration.Name)
		return
	}
	if err := l.builder.Store(dst.places, ir.Value{Type: entityViewType(dst.type_), Slots: src.slots}, sourcePos(l.pkg, node.Pos())); err != nil {
		l.errorAt(node, "%v", err)
	}
}

func (l *lowerer) allocZeroed(name string, t types.Type, node ast.Node) lowerValue {
	value := l.alloc(name, t)
	l.store(value, l.zeroRuntimeValue(t), node)
	return value
}

func (l *lowerer) indexedLocal(base ir.LocalPlace, index ir.Expr, length, stride, offset int, node ast.Node) ir.Place {
	place, err := l.builder.IndexedLocal(base, index, length, stride, offset)
	if err != nil {
		l.errorAt(node, "%v", err)
		return nil
	}
	return place
}

func (l *lowerer) memory(storage string, index ir.Expr, stride, offset int, read, write bool, node ast.Node) ir.Place {
	place, err := l.builder.Memory(storage, index, stride, offset, read, write)
	if err != nil {
		l.errorAt(node, "%v", err)
		return nil
	}
	return place
}

func (l *lowerer) bind(obj types.Object, v lowerValue) { l.frames[len(l.frames)-1].vars[obj] = v }

func (l *lowerer) bindCallable(obj types.Object, callable *staticCallable) {
	l.frames[len(l.frames)-1].callables[obj] = callable
}

func (l *lowerer) lookupCallable(obj types.Object) (*staticCallable, bool) {
	for i := len(l.frames) - 1; i >= 0; i-- {
		if callable, ok := l.frames[i].callables[obj]; ok {
			return callable, true
		}
	}
	return nil, false
}

func (l *lowerer) captureBindings(literal *ast.FuncLit) (map[types.Object]lowerValue, map[types.Object]*staticCallable) {
	used := map[types.Object]bool{}
	ast.Inspect(literal.Body, func(node ast.Node) bool {
		if identifier, ok := node.(*ast.Ident); ok {
			used[l.pkg.TypesInfo.Uses[identifier]] = true
		}
		return true
	})
	values := map[types.Object]lowerValue{}
	callables := map[types.Object]*staticCallable{}
	for _, frame := range l.frames {
		for object, value := range frame.vars {
			if !used[object] {
				continue
			}
			if value.container != nil && value.containerVariant != nil {
				value.container = nil
				value.slots = nil
				value.places = nil
			}
			values[object] = value
		}
		for object, callable := range frame.callables {
			if used[object] {
				callables[object] = callable
			}
		}
	}
	return values, callables
}

func (l *lowerer) captureTypeSubstitutions() map[*types.TypeParam]types.Type {
	result := map[*types.TypeParam]types.Type{}
	for _, substitutions := range l.typeSubstitutions {
		for parameter, replacement := range substitutions {
			result[parameter] = l.resolveType(replacement)
		}
	}
	return result
}

func (l *lowerer) callableTypeSubstitutions(fn *types.Func, expression ast.Expr) map[*types.TypeParam]types.Type {
	result := l.captureTypeSubstitutions()
	instance, exists := callableInstance(l.pkg, expression)
	if !exists {
		return result
	}
	signature := fn.Origin().Type().(*types.Signature)
	for index := 0; index < signature.TypeParams().Len() && index < instance.TypeArgs.Len(); index++ {
		result[signature.TypeParams().At(index)] = l.resolveType(instance.TypeArgs.At(index))
	}
	return result
}

func cloneValueBindings(values map[types.Object]lowerValue) map[types.Object]lowerValue {
	result := make(map[types.Object]lowerValue, len(values))
	for object, value := range values {
		result[object] = value
	}
	return result
}

func cloneCallableBindings(values map[types.Object]*staticCallable) map[types.Object]*staticCallable {
	result := make(map[types.Object]*staticCallable, len(values))
	for object, value := range values {
		result[object] = value
	}
	return result
}

func sameCallable(left, right *staticCallable) bool {
	return sameCallableWithin(left, right, map[[2]*staticCallable]bool{})
}

// sameCallableWithin takes the pairs in compared, which it is asked about again
// inside themselves, for equal.
func sameCallableWithin(left, right *staticCallable, compared map[[2]*staticCallable]bool) bool {
	if left == nil || right == nil {
		return left == right
	}
	if left == right {
		return true
	}
	if left.tag.type_ != nil || right.tag.type_ != nil {
		return false
	}
	pair := [2]*staticCallable{left, right}
	if compared[pair] {
		return true
	}
	compared[pair] = true
	if !reflect.DeepEqual(left.iterator, right.iterator) || !reflect.DeepEqual(left.streamIter, right.streamIter) || !reflect.DeepEqual(left.touchIter, right.touchIter) {
		return false
	}
	captured := func(left, right *staticCallable) bool {
		if left == nil || right == nil || left.tag.type_ == nil || right.tag.type_ == nil {
			return sameCallableWithin(left, right, compared)
		}
		// Two function variables, the same one when it was captured twice.
		return left == right || reflect.DeepEqual(left.tag, right.tag) && slices.EqualFunc(left.alternatives, right.alternatives, func(left, right *staticCallable) bool {
			return sameCallableWithin(left, right, compared)
		})
	}
	if !maps.EqualFunc(left.callables, right.callables, captured) {
		return false
	}
	if left.identity != "" || right.identity != "" {
		return left.identity == right.identity && reflect.DeepEqual(left.receiver, right.receiver) && reflect.DeepEqual(left.captures, right.captures)
	}
	if left.intrinsic != nil || right.intrinsic != nil {
		return false
	}
	return left.function == right.function && left.literal == right.literal && left.yield == right.yield && reflect.DeepEqual(left.receiver, right.receiver) && reflect.DeepEqual(left.captures, right.captures) && sameTypeSubstitutions(left.substitutions, right.substitutions)
}

func sameTypeSubstitutions(left, right map[*types.TypeParam]types.Type) bool {
	if len(left) != len(right) {
		return false
	}
	for parameter, leftType := range left {
		rightType := right[parameter]
		if rightType == nil || !types.Identical(leftType, rightType) {
			return false
		}
	}
	return true
}

func (l *lowerer) rebind(obj types.Object, v lowerValue) {
	for i := len(l.frames) - 1; i >= 0; i-- {
		if previous, ok := l.frames[i].vars[obj]; ok {
			// A container variable stays bound to its targets once it has several.
			if len(l.regions) != 0 && (v.containerVariant == nil || v.containerVariant != previous.containerVariant) {
				l.bindingChanges = append(l.bindingChanges, bindingChange{frame: l.frames[i], object: obj, value: previous})
			}
			l.frames[i].vars[obj] = v
			return
		}
	}
	l.bind(obj, v)
}

// needsCell reports whether a variable that holds pointer needs a cell of its
// own. A nil one does: it can still be read through, which terminates.
func needsCell(pointer lowerValue) bool {
	return pointer.nilPointer || canChange(pointer)
}

func (l *lowerer) bindParameter(obj *types.Var, value lowerValue, name string, node ast.Node) {
	parameterType := l.resolveType(obj.Type())
	if isInterfaceType(parameterType) {
		// The parameter owns its interface cell, even when its concrete payload
		// aliases an object also reachable through the caller's interface.
		l.bind(obj, l.storeInterfaceValue(l.newInterfaceVarValue(name, parameterType, node), value, node))
		return
	}
	if value.isCurrentEntity && l.frames[len(l.frames)-1].reboundValues[obj] {
		l.reportCurrentEntityError(node)
		value.isCurrentEntity = false
	}
	if l.isAggregatePointerType(parameterType) && (isAggregatePointerValue(value) || value.nilPointer) {
		value.type_ = parameterType
		frame := l.frames[len(l.frames)-1]
		if frame.reboundValues[obj] || needsCell(value) {
			bound := l.fixPointer(obj, l.copyAggregatePointerValue(name, value, node))
			bound.isCurrentEntity = value.isCurrentEntity
			l.bind(obj, bound)
		} else {
			l.bind(obj, value)
		}
		return
	}
	if value.aggregate != nil {
		value.type_ = parameterType
		if isPointerType(parameterType) {
			l.bind(obj, value)
		} else {
			l.bind(obj, l.copyAggregateVar(name, value, node))
		}
		return
	}
	if value.entity != nil {
		l.bind(obj, l.allocEntityView(name, value, node))
		return
	}
	if value.callableArray != nil {
		l.bind(obj, l.copyCallableArray(name, value, node))
		return
	}
	if _, pointer := types.Unalias(parameterType).(*types.Pointer); pointer {
		value.type_ = parameterType
		frame := l.frames[len(l.frames)-1]
		if !frame.reboundValues[obj] && !frame.addressedValues[obj] && !needsCell(value) {
			l.bind(obj, value)
			return
		}
		bound := l.copyPointerVariable(obj, name, value, node)
		bound.isCurrentEntity = value.isCurrentEntity
		l.bind(obj, bound)
		return
	}
	if isContainerValue(value) {
		l.bind(obj, l.copyContainerValue(name, value, node))
		return
	}
	if value.variadic != nil || value.interface_ != nil {
		l.bind(obj, value)
		return
	}
	frame := l.frames[len(l.frames)-1]
	// A constant argument does not make a writable Go parameter constant.
	// Initialize its storage here, before lowering any branch or loop body.
	// Generic runtime values use the same path with their instantiated layout.
	value.type_ = parameterType
	if !frame.mutableValues[obj] && frame.valueReads[obj] <= 1 {
		l.bind(obj, value)
		return
	}
	allConstant := len(value.slots) != 0
	for _, slot := range value.slots {
		if _, ok := slot.(ir.Const); !ok {
			allConstant = false
			break
		}
	}
	if allConstant && !frame.mutableValues[obj] {
		l.bind(obj, value)
		return
	}
	local := l.allocVar(name, parameterType)
	l.store(local, value, node)
	l.bind(obj, local)
}

// bindVariadic binds a variadic parameter. "f(values...)" shares the elements of
// values with the caller.
func (l *lowerer) bindVariadic(object types.Object, parameterType types.Type, args []callArgument, node ast.Node) {
	for _, arg := range args {
		if arg.value.isCurrentEntity {
			l.reportCurrentEntityError(node)
			break
		}
	}
	if len(args) == 1 && args[0].value.variadic != nil {
		forwarded := args[0].value
		if l.frames[len(l.frames)-1].writtenValues[object] && forwarded.variadic.allConst {
			copied := *forwarded.variadic
			copied.allConst = false
			forwarded.variadic = &copied
		}
		l.bind(object, forwarded)
		return
	}
	slice, _ := types.Unalias(parameterType).Underlying().(*types.Slice)
	element := l.resolveType(slice.Elem())
	descriptor := isPointerType(element) || isInterfaceType(element) || l.containsAggregateDescriptor(element)
	_, functions := callableArrayType(element)
	frame := l.frames[len(l.frames)-1]
	assigned := frame.mutableValues[object]
	stored := len(args) != 0 && !isFunctionType(element) && !functions && !isContainerType(element) && !l.containsEntityView(element) && (descriptor || assigned)
	constFP, allConst := "", false
	if !frame.writtenValues[object] {
		constFP, allConst = l.recursionCallFingerprint(args)
	}
	variadic := &variadicValue{element: slice.Elem(), elements: make([]lowerValue, len(args)), callables: make([]*staticCallable, len(args)), constFP: constFP, allConst: allConst}
	for index, arg := range args {
		if isContainerValue(arg.value) && assigned {
			// Unlike copyArgument, this does not note which container it is: an
			// assignment to the element could not change that note.
			arg.value = l.mergeContainerValue(l.newContainerCell(object.Name(), arg.value.type_, node), arg.value, node)
		} else if !stored {
			arg = l.copyArgument(object.Name(), arg, node)
		}
		variadic.elements[index], variadic.callables[index] = arg.value, arg.callable
	}
	l.bind(object, lowerValue{type_: parameterType, variadic: variadic})
	if !stored {
		return
	}
	array := l.newDescriptorCell(object.Name(), types.NewArray(element, int64(len(args))), node)
	if array.aggregate == nil {
		array = markVariable(array)
	}
	for index, arg := range args {
		part := lowerValue{type_: element}
		if array.aggregate != nil {
			part = array.aggregate.fields[index]
		} else {
			size := len(array.slots) / len(args)
			part.slots, part.places = array.slots[index*size:(index+1)*size], array.places[index*size:(index+1)*size]
		}
		l.storeDescriptor(part, arg.value, node)
		variadic.elements[index] = part
	}
	variadic.array = &array
}

// isFunctionTarget reports whether target holds a function or an array of
// functions. These have no slots, so an ordinary store would do nothing.
func (l *lowerer) isFunctionTarget(target ast.Expr) bool {
	t := l.typeOf(target)
	_, array := callableArrayType(t)
	return array || isFunctionType(t)
}

func isFunctionType(t types.Type) bool {
	if t == nil {
		return false
	}
	_, ok := types.Unalias(t).Underlying().(*types.Signature)
	return ok
}
func (l *lowerer) lookup(obj types.Object) (lowerValue, bool) {
	for i := len(l.frames) - 1; i >= 0; i-- {
		if v, ok := l.frames[i].vars[obj]; ok {
			v.static = nil // The variable has a value of its own.
			return v, true
		}
	}
	return lowerValue{}, false
}

func (l *lowerer) store(dst, src lowerValue, node ast.Node) {
	if dst.static != nil {
		l.errorAt(node, immutablePackageError)
		return
	}
	if l.staticDestination(dst.places) {
		l.writeStatic(node)
		return
	}
	if dst.pointerLoad != nil {
		l.storePointerLoad(dst.pointerLoad, src, node)
		return
	}
	if dst.aggregateLoad != nil {
		l.storeAggregatePointerLoad(dst.aggregateLoad, src, node)
		return
	}
	if dst.poisoned || src.poisoned {
		return
	}
	if len(dst.places) != len(src.slots) {
		if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, dst.type_); bad {
			l.errorAt(node, "%s", msg)
			return
		}
		if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, src.type_); bad {
			l.errorAt(node, "%s", msg)
			return
		}
		if isContainerType(dst.type_) || isContainerType(src.type_) {
			l.errorAt(node, "%s", scopeContainerClearError())
			return
		}
		if isFunctionType(dst.type_) || isFunctionType(src.type_) {
			l.errorAt(node, "%s", scopeFunctionStorageError("this assignment target"))
			return
		}
		if handleStorage(dst.type_, false) || handleStorage(src.type_, false) {
			l.errorAt(node, unsupportedHandle)
			return
		}
		l.errorAt(node, "assignment layout mismatch: %d places for %d slots", len(dst.places), len(src.slots))
		return
	}
	for _, p := range dst.places {
		if p == nil {
			l.errorAt(node, "value is not assignable")
			return
		}
	}
	valueType := l.runtimeTypeOf(src.type_)
	if src.entity != nil {
		valueType = entityViewType(src.type_)
	}
	if err := l.builder.Store(dst.places, ir.Value{Type: valueType, Slots: src.slots}, sourcePos(l.pkg, node.Pos())); err != nil {
		if handleStorage(src.type_, false) {
			l.errorAt(node, unsupportedHandle)
		} else {
			l.errorAt(node, "%v", err)
		}
	}
}

func (l *lowerer) storePointerLoad(load *pointerLoad, src lowerValue, node ast.Node) {
	l.dispatchPointer(load.pointer, node, func(target []ir.Place) {
		places, ok := l.pointerLoadPlaces(load, target, node)
		if !ok || len(places) == 0 {
			return
		}
		if l.staticDestination(places) {
			l.writeStatic(node)
			return
		}
		if err := l.builder.Store(places, ir.Value{Type: l.runtimeTypeOf(src.type_), Slots: src.slots}, sourcePos(l.pkg, node.Pos())); err != nil {
			l.errorAt(node, "%v", err)
		}
	})
}

// dispatchPointer runs visit for the target a pointer variable refers to.
func (l *lowerer) dispatchPointer(pointer *pointerValue, node ast.Node, visit func([]ir.Place)) {
	if pointer == nil || len(pointer.tag.slots) != 1 {
		l.errorAt(node, "dynamic pointer has no target tag")
		return
	}
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(pointer.targets(l, node)))
	cases := make([]ir.SwitchCase, len(blocks))
	for index := range blocks {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(pointer.tag.slots[0], cases, invalid)
	for index, target := range pointer.alternatives {
		l.setCurrent(blocks[index])
		if target == nil {
			l.terminateRuntime(node, "nil pointer dereference")
			continue
		}
		visit(target)
		l.jump(merge)
	}
	l.setCurrent(invalid)
	_ = l.builder.MarkUnreachable()
	l.setCurrent(merge)
}

// part selects a field or a fixed element of the loaded value.
func (load *pointerLoad) part(offset, size int) *pointerLoad {
	result := *load
	result.size = size
	if last := len(load.indexes) - 1; last >= 0 {
		result.indexes = append([]pointerIndex(nil), load.indexes...)
		result.indexes[last].offset += offset
	} else {
		result.offset += offset
	}
	return &result
}

// pointerLoadPlaces applies the path of a load to one target of its pointer.
func (l *lowerer) pointerLoadPlaces(load *pointerLoad, target []ir.Place, node ast.Node) ([]ir.Place, bool) {
	places := make([]ir.Place, load.size)
	if load.size == 0 {
		return places, true
	}
	last := len(load.indexes) - 1
	size := load.size
	if last >= 0 {
		size = load.indexes[0].length * load.indexes[0].stride
	}
	if len(target) != l.runtimeTypeOf(load.pointee).Slots || load.offset < 0 || load.offset+size > len(target) {
		l.errorAt(node, "dynamic pointer target has invalid layout")
		return nil, false
	}
	if last < 0 {
		copy(places, target[load.offset:])
		return places, true
	}
	base := target[load.offset]
	for _, step := range load.indexes[:last] {
		base = l.dynamicArrayPlace(base, step.index, step.length, step.stride, step.offset, node)
	}
	step := load.indexes[last]
	for slot := range places {
		places[slot] = l.dynamicArrayPlace(base, step.index, step.length, step.stride, step.offset+slot, node)
	}
	return places, true
}

func (l *lowerer) addressPointerLoad(load *pointerLoad, pointerType types.Type, node ast.Node) lowerValue {
	if len(load.pointer.tag.slots) != 1 {
		l.errorAt(node, "dynamic pointer address has no target tag")
		return zeroValue(pointerType)
	}
	alternatives := make([][]ir.Place, len(load.pointer.targets(l, node)))
	for index, target := range load.pointer.alternatives {
		if target == nil {
			continue
		}
		if places, ok := l.pointerLoadPlaces(load, target, node); ok {
			alternatives[index] = l.freezePlaces(places, l.readsIndexCell, node)
		}
	}
	return lowerValue{
		type_: pointerType,
		pointer: &pointerValue{finiteVariant: finiteVariant[[]ir.Place]{
			alternatives: alternatives,
			// The pointer may be reassigned while this address is still in use.
			tag: l.materialize("pointer.address.tag", load.pointer.tag, node),
		}},
	}
}

// loadPointerIndex reads an array element at a run-time index through a pointer.
func (l *lowerer) loadPointerIndex(load *pointerLoad, array *types.Array, index lowerValue, node ast.Node) lowerValue {
	index = l.materialize("pointer.index", index, node)
	condition := l.pure(resource.RuntimeFunctionAnd, node,
		l.pure(resource.RuntimeFunctionGreaterOr, node, index.slots[0], ir.Const{}),
		l.pure(resource.RuntimeFunctionLess, node, index.slots[0], ir.Const{Value: float64(array.Len())}))
	l.guard(node, condition)
	stride := l.runtimeTypeOf(types.NewArray(array.Elem(), 1)).Slots
	element := *load
	element.size = stride
	element.indexes = append(append([]pointerIndex(nil), load.indexes...), pointerIndex{index: index.slots[0], length: int(array.Len()), stride: stride})
	return l.readPointerLoad("pointer.index.load", &element, array.Elem(), node)
}

func (l *lowerer) readPointerLoad(name string, load *pointerLoad, valueType types.Type, node ast.Node) lowerValue {
	result := l.allocZeroed(name, valueType, node)
	l.dispatchPointer(load.pointer, node, func(target []ir.Place) {
		places, ok := l.pointerLoadPlaces(load, target, node)
		if !ok {
			return
		}
		slots := make([]ir.Expr, len(places))
		for slot, place := range places {
			slots[slot] = placeValue(place)
		}
		if err := l.builder.Store(result.places, ir.Value{Type: l.runtimeTypeOf(valueType), Slots: slots}, sourcePos(l.pkg, node.Pos())); err != nil {
			l.errorAt(node, "%v", err)
		}
	})
	result.type_ = valueType
	result.pointerLoad = load
	return result
}

func (l *lowerer) loadPointer(value lowerValue, pointer *types.Pointer, node ast.Node) lowerValue {
	size := l.runtimeTypeOf(pointer.Elem()).Slots
	return l.readPointerLoad("pointer.load", &pointerLoad{pointer: value.pointer, pointee: pointer.Elem(), size: size}, pointer.Elem(), node)
}

var binaryRuntime = map[token.Token]resource.RuntimeFunction{
	token.ADD: resource.RuntimeFunctionAdd, token.SUB: resource.RuntimeFunctionSubtract,
	token.MUL: resource.RuntimeFunctionMultiply, token.QUO: resource.RuntimeFunctionDivide,
	token.REM: resource.RuntimeFunctionRem, token.EQL: resource.RuntimeFunctionEqual,
	token.NEQ: resource.RuntimeFunctionNotEqual, token.LSS: resource.RuntimeFunctionLess,
	token.LEQ: resource.RuntimeFunctionLessOr, token.GTR: resource.RuntimeFunctionGreater,
	token.GEQ: resource.RuntimeFunctionGreaterOr,
}

func runtimeBasicKind(t types.Type) (types.BasicKind, bool) {
	if t == nil {
		return types.Invalid, false
	}
	basic, ok := types.Unalias(t).Underlying().(*types.Basic)
	if !ok {
		return types.Invalid, false
	}
	switch basic.Kind() {
	case types.Bool, types.Int, types.Int64, types.Float64:
		return basic.Kind(), true
	default:
		return basic.Kind(), false
	}
}

func isRuntimeIntegerKind(kind types.BasicKind) bool {
	return kind == types.Int || kind == types.Int64
}

func isPointerType(t types.Type) bool {
	_, ok := types.Unalias(t).(*types.Pointer)
	return ok
}

func isInterfaceType(t types.Type) bool {
	if t == nil {
		return false
	}
	if _, typeParameter := types.Unalias(t).(*types.TypeParam); typeParameter {
		return false
	}
	_, ok := types.Unalias(t).Underlying().(*types.Interface)
	return ok
}

func isStaticPointer(value lowerValue) bool {
	return value.entity == nil && (value.nilPointer || isPointerType(value.type_) && (value.persistentPointer != nil || value.aggregate != nil || value.aggregatePointer != nil || value.pointer != nil || value.places != nil && len(value.places) == len(value.slots)))
}

func samePlace(left, right ir.Place) bool {
	if l, ok := left.(ir.LocalPlace); ok {
		l.Variable = false
		left = l
	}
	if r, ok := right.(ir.LocalPlace); ok {
		r.Variable = false
		right = r
	}
	return reflect.DeepEqual(left, right)
}

func samePlaces(left, right []ir.Place) bool {
	if len(left) != len(right) || (left == nil) != (right == nil) {
		return false
	}
	for i := range left {
		if !samePlace(left[i], right[i]) {
			return false
		}
	}
	return true
}

type lowerPosition struct{ block, at int }

func (l *lowerer) here() lowerPosition {
	block, at := l.builder.Position()
	return lowerPosition{block: block, at: at}
}

func (l *lowerer) callStart() lowerPosition {
	if len(l.callStarts) == 0 {
		return l.here()
	}
	return l.callStarts[len(l.callStarts)-1]
}

func (l *lowerer) enterLoop() func() {
	frame := l.frames[len(l.frames)-1]
	frame.loops++
	return func() { frame.loops-- }
}

// collectReturnPlaces extracts the local destination slots for a single scalar
// return or short-circuit value, clearing Variable on the exit descriptor.
func collectReturnPlaces(v lowerValue) []ir.LocalPlace {
	if v.entity != nil || v.callable != nil || v.callableArray != nil || v.pointer != nil || v.aggregatePointer != nil || v.container != nil || v.containerVariant != nil {
		return nil
	}
	var out []ir.LocalPlace
	for _, place := range v.places {
		if local, ok := place.(ir.LocalPlace); ok {
			local.Variable = false
			out = append(out, local)
		}
	}
	return out
}

func (l *lowerer) jumpExit(target *ir.Block, loop bool, start lowerPosition, places []ir.LocalPlace) {
	if len(places) == 0 {
		l.jump(target)
		return
	}
	exit := &ir.Exit{
		Places: places,
		Loop:   loop,
		From:   start.block,
		At:     start.at,
	}
	_ = l.builder.JumpExitIfOpen(target, exit)
}

// isScalarResult reports whether a helper result is a single number or bool.
// sonolus.js returns several values as an object whose properties are variables,
// so only scalar results are constants behind the statements of the helper.
func isScalarResult(t types.Type) bool {
	if t == nil {
		return false
	}
	_, ok := types.Unalias(t).Underlying().(*types.Basic)
	return ok
}

func (l *lowerer) returnJump(frame *lowerFrame) {
	if !frame.isHelper {
		l.jump(frame.returnBlock)
		return
	}
	result := frame.result
	if len(frame.results) == 1 {
		result = frame.vars[l.pkg.TypesInfo.Defs[frame.results[0]]]
	}
	if !isScalarResult(result.type_) {
		l.jump(frame.returnBlock)
		return
	}
	l.jumpExit(frame.returnBlock, frame.loops > 0, frame.start, collectReturnPlaces(result))
}

// markVariable marks write targets (places) only; loads (slots) are left untouched.
func markVariable(v lowerValue) lowerValue {
	if len(v.places) != 0 {
		places := make([]ir.Place, len(v.places))
		for i, place := range v.places {
			if local, ok := place.(ir.LocalPlace); ok {
				local.Variable = true
				place = local
			}
			places[i] = place
		}
		v.places = places
	}
	if v.aggregate != nil {
		fields := make([]lowerValue, len(v.aggregate.fields))
		for i, field := range v.aggregate.fields {
			fields[i] = markVariable(field)
		}
		v.aggregate = &aggregateValue{fields: fields}
	}
	return v
}

func (l *lowerer) allocVar(name string, t types.Type) lowerValue {
	return markVariable(l.alloc(name, t))
}

func (l *lowerer) allocVarZeroed(name string, t types.Type, node ast.Node) lowerValue {
	value := l.allocVar(name, t)
	l.store(value, l.zeroRuntimeValue(t), node)
	return value
}

func (l *lowerer) newAggregateVarCell(name string, t types.Type, node ast.Node) lowerValue {
	return l.attachAggregate(l.allocVarZeroed(name, t, node), node)
}

func (l *lowerer) copyAggregateVar(name string, source lowerValue, node ast.Node) lowerValue {
	destination := l.newAggregateVarCell(name, source.type_, node)
	l.storeAggregate(destination, source, node)
	return destination
}

func constantBool(pkg *packages.Package, expression ast.Expr) (bool, bool) {
	typed, ok := pkg.TypesInfo.Types[expression]
	if !ok || typed.Value == nil || typed.Value.Kind() != constant.Bool {
		return false, false
	}
	return constant.BoolVal(typed.Value), true
}

func foldBinaryConstants(op token.Token, left, right float64, resultType types.Type) (float64, bool) {
	switch op {
	case token.ADD:
		return left + right, true
	case token.SUB:
		return left - right, true
	case token.MUL:
		return left * right, true
	case token.QUO:
		if right == 0 {
			return 0, false
		}
		result := left / right
		if kind, ok := runtimeBasicKind(resultType); ok && isRuntimeIntegerKind(kind) {
			result = math.Trunc(result)
		}
		return result, true
	case token.REM:
		if right == 0 {
			return 0, false
		}
		return math.Mod(left, right), true
	case token.EQL:
		if left == right {
			return 1, true
		}
		return 0, true
	case token.NEQ:
		if left != right {
			return 1, true
		}
		return 0, true
	case token.LSS:
		if left < right {
			return 1, true
		}
		return 0, true
	case token.LEQ:
		if left <= right {
			return 1, true
		}
		return 0, true
	case token.GTR:
		if left > right {
			return 1, true
		}
		return 0, true
	case token.GEQ:
		if left >= right {
			return 1, true
		}
		return 0, true
	default:
		return 0, false
	}
}

// expr lowers an expression whose value is read. sonolus.js leaves the
// statements of h(a).x in front of the property it reads, so a scalar taken out
// of an operand that emitted statements is a constant behind them.
func (l *lowerer) expr(expr ast.Expr) lowerValue {
	return l.read(l.base(expr), expr)
}

// read makes the result of base a value.
func (l *lowerer) read(value lowerValue, node ast.Node) lowerValue {
	if value.levelGlobal != nil && value.aggregate == nil && l.containsAggregateDescriptor(value.type_) {
		// The slots of a pointer field hold a handle there, not a tag.
		return l.attachLevelGlobalAggregate(value, node)
	}
	return value
}

// base is expr for the operand of a selector or an index, of which only a part
// is read.
func (l *lowerer) base(expr ast.Expr) lowerValue {
	start := l.here()
	value := l.ownHandles(l.operand(expr), expr)
	switch expr.(type) {
	case *ast.SelectorExpr, *ast.IndexExpr, *ast.StarExpr:
		return l.behind(value, start, expr)
	}
	return value
}

// behind marks a scalar result as delivered after the statements emitted since
// start. The result is a value, not a place.
func (l *lowerer) behind(value lowerValue, start lowerPosition, node ast.Node) lowerValue {
	if l.here() == start || len(value.slots) != 1 || !isScalarResult(value.type_) || !dependsOnLocalsOnly(value.slots[0]) {
		return value
	}
	result := l.alloc("behind", value.type_)
	l.store(result, value, node)
	next := l.newBlock()
	l.jumpExit(next, false, start, collectReturnPlaces(result))
	l.setCurrent(next)
	return lowerValue{type_: value.type_, slots: result.slots}
}

func dependsOnLocalsOnly(expression ir.Expr) bool {
	switch expression := expression.(type) {
	case ir.Const:
		return true
	case ir.Load:
		if place, ok := expression.Place.(ir.IndexedLocalPlace); ok {
			return dependsOnLocalsOnly(place.Index)
		}
		_, ok := expression.Place.(ir.LocalPlace)
		return ok
	case ir.RuntimeCall:
		return expression.Pure && !slices.ContainsFunc(expression.Args, func(argument ir.Expr) bool { return !dependsOnLocalsOnly(argument) })
	}
	return false
}

const bitwiseError = "runtime bitwise operators are not supported; use arithmetic or a compile-time constant"

func bitwise(op token.Token) bool {
	switch op {
	case token.AND, token.OR, token.XOR, token.SHL, token.SHR, token.AND_NOT,
		token.AND_ASSIGN, token.OR_ASSIGN, token.XOR_ASSIGN, token.SHL_ASSIGN, token.SHR_ASSIGN, token.AND_NOT_ASSIGN:
		return true
	}
	return false
}

// operand lowers an expression that may be assigned to or addressed.
func (l *lowerer) operand(expr ast.Expr) lowerValue {
	_, isCall := expr.(*ast.CallExpr)
	if typed, ok := l.pkg.TypesInfo.Types[expr]; ok && typed.Value != nil && !isCall {
		value, representable := constantExpr(typed.Value)
		if !representable {
			if named, ok := namedType(typed.Type); ok && (typeID(named) == rootID("EaseDirection") || typeID(named) == rootID("EaseCurve")) {
				l.errorAt(expr, "%s", easeError)
			} else if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, l.resolveType(typed.Type)); bad {
				l.errorAt(expr, "%s", msg)
			} else {
				l.errorAt(expr, "constant is not representable at runtime")
			}
			return l.placeholderValue(typed.Type, expr)
		}
		return lowerValue{type_: typed.Type, slots: []ir.Expr{value}}
	}
	switch n := expr.(type) {
	case *ast.BasicLit:
		v := l.pkg.TypesInfo.Types[n].Value
		expr, ok := constantExpr(v)
		if !ok {
			if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, l.typeOf(n)); bad {
				l.errorAt(n, "%s", msg)
			} else {
				l.errorAt(n, "constant is not representable at runtime")
			}
			return lowerValue{}
		}
		return lowerValue{type_: l.typeOf(n), slots: []ir.Expr{expr}}
	case *ast.Ident:
		if _, ok := l.pkg.TypesInfo.Uses[n].(*types.Nil); ok {
			return lowerValue{type_: l.typeOf(n), nilPointer: true}
		}
		obj := l.pkg.TypesInfo.ObjectOf(n)
		if v, ok := l.lookup(obj); ok {
			if v.container != nil && v.containerVariant != nil {
				v.containerVariant.targets(l, n)
			}
			return v
		}
		if value, ok := l.checkPackageVarScope(obj, n); ok {
			return value
		}
		if value, ok := l.packageCallableArray(obj, n); ok {
			return value
		}
		if value, ok := l.packageStaticValue(obj, n); ok {
			return value
		}
		if c, ok := obj.(*types.Const); ok {
			expr, representable := constantExpr(c.Val())
			if !representable {
				if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, l.resolveType(c.Type())); bad {
					l.errorAt(n, "%s", msg)
				} else {
					l.errorAt(n, "constant %s is not representable at runtime", c.Name())
				}
				return lowerValue{}
			}
			return lowerValue{type_: c.Type(), slots: []ir.Expr{expr}}
		}
		idType := l.typeOf(n)
		if _, isFn := obj.(*types.Func); isFn || isFunctionType(idType) {
			l.errorAt(n, "%s", scopeFunctionStorageError("this value"))
			return l.placeholderValue(idType, n)
		}
		if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, idType); bad {
			l.errorAt(n, "%s", msg)
			return l.placeholderValue(idType, n)
		}
		l.errorAt(n, "unsupported identifier %s", n.Name)
	case *ast.StarExpr:
		v := l.expr(n.X)
		if v.persistentPointer != nil {
			pointer, ok := types.Unalias(v.type_).(*types.Pointer)
			if !ok {
				l.errorAt(n, "dereference operand is not a pointer")
				return zeroValue(l.typeOf(n))
			}
			return l.attachLevelGlobalAggregate(l.loadPersistentPointer(v, pointer, n), n)
		}
		if v.aggregate != nil {
			pointer, ok := types.Unalias(v.type_).(*types.Pointer)
			if !ok {
				l.errorAt(n, "dereference operand is not a pointer")
				return zeroValue(l.typeOf(n))
			}
			v.type_ = pointer.Elem()
			return derefCurrentEntity(v)
		}
		if v.aggregatePointer != nil {
			pointer, ok := types.Unalias(v.type_).(*types.Pointer)
			if !ok {
				l.errorAt(n, "dereference operand is not a pointer")
				return zeroValue(l.typeOf(n))
			}
			return l.loadAggregatePointer(v, pointer, n)
		}
		if v.entity != nil {
			l.errorAt(n, "EntityRef.Get views cannot be explicitly dereferenced")
			return zeroValue(l.typeOf(n))
		}
		pointer, ok := types.Unalias(v.type_).(*types.Pointer)
		if !ok {
			l.errorAt(n, "dereference operand is not a pointer")
			return zeroValue(l.typeOf(n))
		}
		if v.nilPointer {
			return l.panics(n, "nil pointer dereference", pointer.Elem())
		}
		if v.pointer != nil {
			return l.loadPointer(v, pointer, n)
		}
		if len(v.places) != len(v.slots) {
			l.errorAt(n, "pointer alias has %d places for %d slots", len(v.places), len(v.slots))
			return zeroValue(l.typeOf(n))
		}
		v.type_ = pointer.Elem()
		return derefCurrentEntity(v)
	case *ast.UnaryExpr:
		if n.Op == token.XOR {
			l.errorAt(n, bitwiseError)
			return l.placeholderValue(l.typeOf(n), n)
		}
		if n.Op == token.AND && resourceStruct(l.typeOf(n.X)) && !l.isZeroSizeType(l.typeOf(n.X)) {
			l.errorAt(n, unsupportedHandle)
			return lowerValue{type_: l.typeOf(n), nilPointer: true}
		}
		upcast := n.Op == token.AND && l.markEntityBaseUse(n.X)
		lowerOperand := l.expr
		if n.Op == token.AND {
			lowerOperand = l.operand
		}
		v := lowerOperand(n.X)
		if v.poisoned {
			return l.placeholderValue(l.typeOf(n), n)
		}
		if v.entity != nil && upcast && len(v.slots) == 1 {
			// &view.Base: a view of the same entity typed as its base
			return lowerValue{type_: l.typeOf(n), slots: v.slots, entity: v.entity}
		}
		if v.entity != nil {
			l.errorAt(n, "EntityRef.Get views cannot be addressed or used with unary operators")
			return zeroValue(l.typeOf(n))
		}
		if n.Op == token.AND {
			if v.entityField {
				l.errorAt(n, "EntityRef.Get fields cannot be addressed")
				return zeroValue(l.typeOf(n))
			}
			if v.levelGlobal != nil {
				handle := scalarValue(l.pure(resource.RuntimeFunctionAdd, n, v.levelGlobal.base, ir.Const{Value: 1}), types.Typ[types.Int])
				return lowerValue{type_: l.typeOf(n), persistentPointer: &persistentPointerValue{
					handle: handle, storage: v.levelGlobal.storage, target: v.levelGlobal.declaration,
					read: v.levelGlobal.read, write: v.levelGlobal.write,
				}}
			}
			if v.pointerLoad != nil {
				return l.addressPointerLoad(v.pointerLoad, l.typeOf(n), n)
			}
			if v.aggregateLoad != nil {
				return l.addressAggregatePointerLoad(v.aggregateLoad, l.typeOf(n), n)
			}
			v = l.materializeAddressableVar("address", v, n.X)
			if v.places == nil && l.isZeroSizeType(v.type_) {
				v.places = []ir.Place{}
			}
			if len(v.places) != len(v.slots) || v.places == nil {
				if handleStorage(v.type_, false) {
					l.errorAt(n, unsupportedHandle)
				} else {
					l.errorAt(n, "address operand is not representable as a DSL place")
				}
				return zeroValue(l.typeOf(n))
			}
			wasCurrentBase := (v.isCurrentEntity || v.isCurrentEntityBaseVal) && isArchetypeStruct(v.type_)
			v = l.freezePointerValue(v, n)
			v.type_ = l.typeOf(n)
			v.isCurrentEntity = wasCurrentBase
			v.isCurrentEntityBaseVal = false
			return v
		}
		if len(v.slots) != 1 {
			l.errorAt(n, "unary operator requires scalar value")
			return lowerValue{}
		}
		switch n.Op {
		case token.ADD:
			return v
		case token.SUB:
			return lowerValue{type_: v.type_, slots: []ir.Expr{ir.RuntimeCall{Function: resource.RuntimeFunctionNegate, Args: v.slots, Result: irTypeOf(v.type_), Pure: true, Pos: sourcePos(l.pkg, n.Pos())}}}
		case token.NOT:
			return lowerValue{type_: v.type_, slots: []ir.Expr{ir.RuntimeCall{Function: resource.RuntimeFunctionNot, Args: v.slots, Result: irTypeOf(v.type_), Pure: true, Pos: sourcePos(l.pkg, n.Pos())}}}
		default:
			l.errorAt(n, "unsupported unary operation %s", n.Op)
			return zeroValue(l.typeOf(n))
		}
	case *ast.BinaryExpr:
		if bitwise(n.Op) {
			l.errorAt(n, bitwiseError)
			return l.placeholderValue(l.typeOf(n), n)
		}
		if n.Op == token.LAND || n.Op == token.LOR {
			return l.shortCircuit(n)
		}
		if n.Op == token.EQL || n.Op == token.NEQ {
			if isFunctionType(l.typeOf(n.X)) {
				return l.functionIsNil(n, n.X)
			}
			if isFunctionType(l.typeOf(n.Y)) {
				return l.functionIsNil(n, n.Y)
			}
		}
		a := l.expr(n.X)
		if a.poisoned {
			return l.placeholderValue(l.typeOf(n), n)
		}
		aCur := a.isCurrentEntity
		if a.entity != nil {
			a = l.allocEntityView("binary.left.entity", a, n.X)
		} else {
			a = l.materialize("binary.left", a, n.X)
		}
		b := l.expr(n.Y)
		if b.poisoned {
			return l.placeholderValue(l.typeOf(n), n)
		}
		bCur := b.isCurrentEntity
		if n.Op == token.EQL || n.Op == token.NEQ {
			target := l.typeOf(n.X)
			if !isInterfaceType(target) {
				target = l.typeOf(n.Y)
			}
			a, b = l.boxed(n.X, a, target), l.boxed(n.Y, b, target)
		}
		if b.entity != nil {
			b = l.allocEntityView("binary.right.entity", b, n.Y)
		} else {
			b = l.materialize("binary.right", b, n.Y)
		}
		if (aCur && !b.nilPointer) || (bCur && !a.nilPointer) {
			l.reportCurrentEntityError(n)
			return zeroValue(l.typeOf(n))
		}
		if n.Op == token.EQL || n.Op == token.NEQ {
			var variant *interfaceValue
			if a.interface_ != nil && b.nilPointer {
				variant = a.interface_
			} else if b.interface_ != nil && a.nilPointer {
				variant = b.interface_
			}
			if variant != nil {
				equal := l.pure(resource.RuntimeFunctionEqual, n, variant.tag.slots[0], ir.Const{Value: -1})
				if n.Op == token.NEQ {
					equal = l.pure(resource.RuntimeFunctionNot, n, equal)
				}
				return lowerValue{type_: l.typeOf(n), slots: []ir.Expr{equal}}
			}
		}
		if (n.Op == token.EQL || n.Op == token.NEQ) && isStaticPointer(a) && isStaticPointer(b) {
			equal := l.targetEqual(a, b, n)
			if n.Op == token.NEQ {
				equal = l.pure(resource.RuntimeFunctionNot, n, equal)
			}
			return lowerValue{type_: l.typeOf(n), slots: []ir.Expr{equal}}
		}
		if a.entity != nil && b.entity != nil && (n.Op == token.EQL || n.Op == token.NEQ) {
			if a.entity.binding.declaration != b.entity.binding.declaration {
				l.errorAt(n, "EntityRef.Get view comparison requires the same target archetype")
				return zeroValue(l.typeOf(n))
			}
			op := binaryRuntime[n.Op]
			return lowerValue{type_: l.typeOf(n), slots: []ir.Expr{ir.RuntimeCall{Function: op, Args: []ir.Expr{a.slots[0], b.slots[0]}, Result: irTypeOf(l.typeOf(n)), Pure: true, Pos: sourcePos(l.pkg, n.Pos())}}}
		}
		if (n.Op == token.EQL || n.Op == token.NEQ) && (a.entity != nil && b.nilPointer || b.entity != nil && a.nilPointer) {
			view := a
			if view.entity == nil {
				view = b
			}
			equal := l.pure(resource.RuntimeFunctionLess, n, view.slots[0], ir.Const{})
			if n.Op == token.NEQ {
				equal = l.pure(resource.RuntimeFunctionNot, n, equal)
			}
			return lowerValue{type_: l.typeOf(n), slots: []ir.Expr{equal}}
		}
		if a.entity != nil || b.entity != nil {
			l.errorAt(n, "EntityRef.Get views cannot be compared or used with binary operators")
			return zeroValue(l.typeOf(n))
		}
		if len(a.slots) == 1 && len(b.slots) == 1 {
			left, leftConstant := a.slots[0].(ir.Const)
			right, rightConstant := b.slots[0].(ir.Const)
			if leftConstant && rightConstant {
				resultType := l.typeOf(n)
				if value, folded := foldBinaryConstants(n.Op, left.Value, right.Value, resultType); folded {
					return lowerValue{type_: resultType, slots: []ir.Expr{ir.Const{Value: value}}}
				}
			}
		}
		if (n.Op == token.EQL || n.Op == token.NEQ) && (len(a.slots) == len(b.slots) && len(a.slots) != 1 || l.containsAggregateDescriptor(a.type_)) && types.Comparable(a.type_) && types.Comparable(b.type_) {
			equal, ok := l.valueEqual(ir.Const{Value: 1}, a, b, n)
			if !ok {
				l.errorAt(n, "unsupported comparison of %s", l.resolveType(a.type_))
				return zeroValue(l.typeOf(n))
			}
			if n.Op == token.NEQ {
				equal = l.pure(resource.RuntimeFunctionNot, n, equal)
			}
			return lowerValue{type_: l.typeOf(n), slots: []ir.Expr{equal}}
		}
		op, ok := binaryRuntime[n.Op]
		if !ok || len(a.slots) != 1 || len(b.slots) != 1 {
			if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, a.type_); bad {
				l.errorAt(n, "%s", msg)
				return lowerValue{}
			}
			if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, b.type_); bad {
				l.errorAt(n, "%s", msg)
				return lowerValue{}
			}
			l.errorAt(n, "unsupported binary operation %s", n.Op)
			return lowerValue{}
		}
		resultType := l.typeOf(n)
		_, resultTypeParameter := types.Unalias(resultType).(*types.TypeParam)
		if (resultTypeParameter || irTypeOf(resultType).Slots != 1) && len(a.slots) == 1 {
			resultType = a.type_
		}
		if (n.Op == token.QUO || n.Op == token.REM) && !l.requireIntegerDivisor(n, b.slots[0], resultType, n.Op) {
			return zeroValue(resultType)
		}
		result := ir.Expr(ir.RuntimeCall{Function: op, Args: []ir.Expr{a.slots[0], b.slots[0]}, Result: irTypeOf(resultType), Pure: true, Pos: sourcePos(l.pkg, n.Pos())})
		if n.Op == token.QUO {
			if kind, supported := runtimeBasicKind(resultType); !supported {
				if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, resultType); bad {
					l.errorAt(n, "%s", msg)
				} else {
					l.errorAt(n, "runtime arithmetic does not support %s", resultType)
				}
				return zeroValue(resultType)
			} else if isRuntimeIntegerKind(kind) {
				result = ir.RuntimeCall{Function: resource.RuntimeFunctionTrunc, Args: []ir.Expr{result}, Result: irTypeOf(resultType), Pure: true, Pos: sourcePos(l.pkg, n.Pos())}
			}
		}
		return lowerValue{type_: resultType, slots: []ir.Expr{result}}
	case *ast.CompositeLit:
		return l.composite(n)
	case *ast.SelectorExpr:
		if l.pkg.TypesInfo.Selections[n] == nil {
			if value, ok := l.checkPackageVarScope(l.pkg.TypesInfo.ObjectOf(n.Sel), n); ok {
				return value
			}
		}
		if value, ok := l.packageCallableArray(l.pkg.TypesInfo.ObjectOf(n.Sel), n); ok {
			return value
		}
		if value, ok := l.packageStaticValue(l.pkg.TypesInfo.ObjectOf(n.Sel), n); ok {
			return value
		}
		sel := l.pkg.TypesInfo.Selections[n]
		if sel == nil {
			if c, ok := l.pkg.TypesInfo.ObjectOf(n.Sel).(*types.Const); ok {
				expr, representable := constantExpr(c.Val())
				if !representable {
					l.errorAt(n, "constant %s is not representable at runtime", c.Name())
					return lowerValue{}
				}
				return lowerValue{type_: c.Type(), slots: []ir.Expr{expr}}
			}
			l.errorAt(n, "package symbol %s must be called", n.Sel.Name)
			return lowerValue{}
		}
		if field, ok := sel.Obj().(*types.Var); ok {
			if l.configuration != nil {
				if id, exists := l.configuration.OptionIDs[field]; exists {
					if l.mode == mode.ModeTutorial {
						return lowerValue{type_: field.Type(), slots: []ir.Expr{ir.Const{Value: l.configuration.Defaults[field]}}}
					}
					storage := "LevelOption"
					if l.mode == mode.ModePreview {
						storage = "PreviewOption"
					}
					place, err := l.builder.Memory(storage, ir.Const{}, 0, id, true, false)
					if err != nil {
						l.errorAt(n, "%v", err)
						return zeroValue(field.Type())
					}
					return lowerValue{type_: field.Type(), slots: []ir.Expr{ir.Load{Place: place}}, places: []ir.Place{place}}
				}
			}
			if ids, exists := l.resourceIDs[field]; exists {
				value := lowerValue{type_: l.typeOf(n)}
				if named, length, ok := streamLeafType(field.Type()); ok && length != 0 && len(ids) != 0 {
					value.stream = &streamValue{kind: typeID(named), valueSlots: irTypeOf(named.TypeArgs().At(0)).Slots, base: ir.Const{Value: float64(ids[0])}, width: len(ids), length: length}
					if length == 1 {
						value.slots = streamHandleSlots(l, n, value.stream.base, value.stream.width)
					}
				} else {
					value.slots = make([]ir.Expr, len(ids))
					for i, id := range ids {
						value.slots[i] = ir.Const{Value: float64(id)}
					}
				}
				return value
			}
			if declaration, exists := l.levelGlobalFields[field]; exists {
				storage, read, write := levelGlobalStorageAccess(declaration, l.mode, l.phase)
				return l.lowerLevelGlobalValue(n, declaration, storage, ir.Const{Value: float64(declaration.Offset)}, read, write)
			}
			l.markEntityBaseUse(n.X)
			base := l.base(n.X)
			if base.entity != nil {
				if binding, ok := l.embeddedArchetype(field); ok {
					return l.entityViewBase(n, base, binding)
				}
				return l.entityReferenceField(n, field, base)
			}
			value, ok := l.describedField(n, n.Sel.Name, base, sel.Index(), l.typeOf(n))
			if !ok {
				value = l.flatField(n, n.Sel.Name, value, sel.Index(), l.typeOf(n))
			}
			result := l.storedField(n, field, value)
			result.isCurrentEntityBaseVal = (base.isCurrentEntity || base.isCurrentEntityBaseVal) && field.Embedded() && isArchetypeStruct(field.Type())
			return result
		}
		l.errorAt(n, "unsupported selector %s", n.Sel.Name)
		return zeroValue(l.typeOf(n))
	case *ast.IndexExpr:
		base, index := l.base(n.X), l.expr(n.Index)
		if base.type_ == nil || index.type_ == nil {
			return lowerValue{}
		}
		return l.element(n, base, index)
	case *ast.TypeAssertExpr:
		if n.Type == nil {
			l.errorAt(n, "type assertions are only valid in a static type switch")
			return lowerValue{}
		}
		value := l.expr(n.X)
		target := l.typeOf(n.Type)
		if isInterfaceType(target) {
			value = l.boxed(n.X, value, l.typeOf(n.X))
		}
		if value.interface_ != nil {
			result, ok := l.interfaceAssertion(n, value, target, false, assertionUnchecked)
			_ = ok
			return result
		}
		if value.type_ == nil || target == nil || (!types.AssignableTo(value.type_, target) && !types.Identical(value.type_, target)) {
			if value.type_ == nil || target == nil {
				return zeroValue(target)
			}
			return l.panics(n, fmt.Sprintf("type assertion from %s to %s failed", value.type_, target), target)
		}
		value.type_ = target
		return value
	case *ast.CallExpr:
		return l.call(n)
	}
	return zeroValue(l.typeOf(expr))
}

// element selects an element of an array, a variadic parameter or a stream array.
func (l *lowerer) element(n *ast.IndexExpr, base, index lowerValue) lowerValue {
	if base.poisoned || index.poisoned {
		return l.placeholderValue(l.typeOf(n), n)
	}
	if base.variadic != nil && base.variadic.array != nil {
		base = *base.variadic.array
	}
	if pointer, ok := types.Unalias(base.type_).(*types.Pointer); ok && base.nilPointer {
		return l.panics(n, "nil pointer dereference", l.typeOf(n))
	} else if ok && base.aggregatePointer != nil {
		base = l.loadAggregatePointer(base, pointer, n)
	} else if ok && base.persistentPointer != nil {
		base = l.loadPersistentPointer(base, pointer, n)
	}
	if base.aggregate != nil && base.levelGlobal == nil {
		arrayType := base.type_
		if pointer, ok := types.Unalias(arrayType).(*types.Pointer); ok {
			arrayType = pointer.Elem()
		}
		array, ok := types.Unalias(arrayType).Underlying().(*types.Array)
		if !ok {
			l.errorAt(n, "descriptor aggregate indexing requires an array")
			return lowerValue{}
		}
		constantIndex, constantOK := index.slots[0].(ir.Const)
		if !constantOK {
			return l.indexAggregateArray(base, array, index, n, n.Index)
		}
		position := int(constantIndex.Value)
		if float64(position) != constantIndex.Value || position < 0 || position >= len(base.aggregate.fields) {
			return l.panics(n.Index, "array index is out of bounds", array.Elem())
		}
		result := base.aggregate.fields[position]
		if base.aggregateLoad != nil {
			load := *base.aggregateLoad
			load.path = append(append([]aggregatePointerPathStep(nil), load.path...), aggregatePointerPathStep{index: position})
			result.aggregateLoad = &load
		}
		return result
	}
	if base.variadic != nil {
		return l.indexVariadic(n, base, index)
	}
	if base.callableArray != nil {
		if len(index.slots) != 1 {
			l.errorAt(n.Index, "callable array index must be scalar")
			return lowerValue{}
		}
		if constantIndex, constantOK := index.slots[0].(ir.Const); constantOK {
			position := int(constantIndex.Value)
			if float64(position) != constantIndex.Value || position < 0 || position >= len(base.callableArray.elements) {
				l.terminateRuntime(n.Index, "array index is out of bounds")
				return lowerValue{type_: base.callableArray.element, callable: nilCallable()}
			}
			return lowerValue{type_: base.callableArray.element, callable: base.callableArray.elements[position]}
		}
		index = l.materialize("callable.array.index", index, n.Index)
		inBounds := l.pure(resource.RuntimeFunctionAnd, n,
			l.pure(resource.RuntimeFunctionGreaterOr, n, index.slots[0], ir.Const{}),
			l.pure(resource.RuntimeFunctionLess, n, index.slots[0], ir.Const{Value: float64(len(base.callableArray.elements))}))
		l.guard(n, inBounds)
		return lowerValue{type_: base.callableArray.element, callable: indexedCallableVariant(l, base.callableArray.elements, index, n)}
	}
	if base.levelGlobal != nil && len(base.levelGlobal.declaration.Elements) != 0 {
		array, ok := types.Unalias(base.type_).Underlying().(*types.Array)
		if !ok || len(index.slots) != 1 {
			l.errorAt(n, "nested level global array index must be scalar")
			return lowerValue{}
		}
		global := base.levelGlobal
		if constant, ok := index.slots[0].(ir.Const); ok {
			position := int(constant.Value)
			if position < 0 || position >= len(global.declaration.Elements) {
				return l.panics(n, "array index is out of bounds", array.Elem())
			}
			element := global.declaration.Elements[position]
			baseExpr := global.base
			if element.RelativeOffset != 0 {
				baseExpr = l.pure(resource.RuntimeFunctionAdd, n, baseExpr, ir.Const{Value: float64(element.RelativeOffset)})
			}
			return l.lowerLevelGlobalValue(n, element, global.storage, baseExpr, global.read, global.write)
		}
		index = l.materialize("levelGlobal.index", index, n.Index)
		inBounds := l.pure(resource.RuntimeFunctionAnd, n,
			l.pure(resource.RuntimeFunctionGreaterOr, n, index.slots[0], ir.Const{}),
			l.pure(resource.RuntimeFunctionLess, n, index.slots[0], ir.Const{Value: float64(array.Len())}))
		l.guard(n, inBounds)
		offset := l.pure(resource.RuntimeFunctionMultiply, n, index.slots[0], ir.Const{Value: float64(global.declaration.ElementStride)})
		baseExpr := l.pure(resource.RuntimeFunctionAdd, n, global.base, offset)
		return l.lowerLevelGlobalValue(n, global.declaration.Elements[0], global.storage, baseExpr, global.read, global.write)
	}
	if pointer, ok := types.Unalias(base.type_).(*types.Pointer); ok {
		if array, isArray := types.Unalias(pointer.Elem()).Underlying().(*types.Array); isArray {
			if base.pointer != nil {
				if len(index.slots) != 1 {
					l.errorAt(n, "array index must be scalar")
					return zeroValue(array.Elem())
				}
				return l.loadPointerIndex(&pointerLoad{pointer: base.pointer, pointee: pointer.Elem()}, array, index, n)
			} else {
				base.type_ = pointer.Elem()
			}
		}
	}
	arr, ok := types.Unalias(base.type_).Underlying().(*types.Array)
	if !ok || len(index.slots) != 1 {
		if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, base.type_); bad {
			l.errorAt(n, "%s", msg)
			return lowerValue{}
		}
		if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, index.type_); bad {
			l.errorAt(n, "%s", msg)
			return lowerValue{}
		}
		l.errorAt(n, "only array indexing is supported")
		return lowerValue{}
	}
	handleSize := l.runtimeTypeOf(types.NewArray(arr.Elem(), 1)).Slots
	if arr.Len() == 0 {
		return l.panics(n.Index, "array index is out of bounds", arr.Elem())
	}
	if base.stream != nil {
		handleSize = base.stream.width / base.stream.length
	}
	if c, ok := index.slots[0].(ir.Const); ok {
		size := handleSize
		start := int(c.Value) * size
		if start < 0 || int(c.Value) >= int(arr.Len()) {
			return l.panics(n, "array index is out of bounds", arr.Elem())
		}
		if base.stream != nil {
			stream := indexedStreamValue(l, n, base.stream, arr.Elem(), ir.Const{Value: float64(start)})
			return lowerStreamValue(l, n, arr.Elem(), stream)
		}
		if start+size > len(base.slots) || (base.places != nil && start+size > len(base.places)) {
			if !base.poisoned || len(l.errs) == 0 {
				if handleStorage(base.type_, false) {
					l.errorAt(n, "%s", unsupportedHandle)
				} else {
					l.errorAt(n, "array element layout mismatch: need %d slots, have %d", start+size, len(base.slots))
				}
			}
			return l.placeholderValue(arr.Elem(), n)
		}
		v := lowerValue{type_: arr.Elem(), slots: base.slots[start : start+size], entityField: base.entityField, stream: base.stream, static: l.staticPart(base.static, ir.Const{}, 0, start, n)}
		if base.places != nil {
			v.places = base.places[start : start+size]
		}
		if base.pointerLoad != nil {
			v.pointerLoad = base.pointerLoad.part(start, size)
		}
		if binding, exists := l.entityBinding(arr.Elem()); exists {
			v.entity = &entityReferenceValue{binding: binding}
		}
		return v
	}
	if base.stream != nil {
		index = l.materialize("stream.index", index, n.Index)
		inBounds := l.pure(resource.RuntimeFunctionAnd, n,
			l.pure(resource.RuntimeFunctionGreaterOr, n, index.slots[0], ir.Const{}),
			l.pure(resource.RuntimeFunctionLess, n, index.slots[0], ir.Const{Value: float64(arr.Len())}))
		l.guard(n, inBounds)
		offset := l.pure(resource.RuntimeFunctionMultiply, n, index.slots[0], ir.Const{Value: float64(handleSize)})
		stream := indexedStreamValue(l, n, base.stream, arr.Elem(), offset)
		return lowerStreamValue(l, n, arr.Elem(), stream)
	}
	if base.pointerLoad != nil {
		return l.loadPointerIndex(base.pointerLoad, arr, index, n)
	}
	if value, ok := l.indexArithmeticConstantArray(base, arr, index, n); ok {
		return value
	}
	if value, ok := l.indexConstantROMArray(base, arr, index, n); ok {
		return value
	}
	if base.static != nil && len(base.places) == 0 {
		return l.indexImmutablePackageArray(base, arr, index, n)
	}
	index = l.materialize("array.index", index, n.Index)
	if len(base.places) != len(base.slots) || len(base.places) == 0 {
		base = l.materializeAddressable("array.index", base, n.X)
	}
	inBounds := l.pure(resource.RuntimeFunctionAnd, n,
		l.pure(resource.RuntimeFunctionGreaterOr, n, index.slots[0], ir.Const{}),
		l.pure(resource.RuntimeFunctionLess, n, index.slots[0], ir.Const{Value: float64(arr.Len())}))
	l.guard(n, inBounds)
	size := l.runtimeTypeOf(types.NewArray(arr.Elem(), 1)).Slots
	v := lowerValue{type_: arr.Elem(), slots: make([]ir.Expr, size), places: make([]ir.Place, size), entityField: base.entityField, static: l.staticPart(base.static, index.slots[0], size, 0, n)}
	for offset := 0; offset < size; offset++ {
		place := l.dynamicArrayPlace(base.places[0], index.slots[0], int(arr.Len()), size, offset, n)
		if place == nil {
			return zeroValue(arr.Elem())
		}
		v.places[offset], v.slots[offset] = place, ir.Load{Place: place}
	}
	if binding, exists := l.entityBinding(arr.Elem()); exists {
		v.entity = &entityReferenceValue{binding: binding}
	}
	return v
}

func (l *lowerer) interfaceAssertion(node ast.Node, value lowerValue, target types.Type, commaOK bool, check assertionCheck) (lowerValue, lowerValue) {
	variant := value.interface_
	result := l.newDescriptorCell("interface.assert.value", target, node)
	ok := l.allocZeroed("interface.assert.ok", types.Typ[types.Bool], node)
	var matches ir.Expr = ir.Const{}
	matching := make([]bool, len(variant.alternatives))
	for index, alternative := range variant.alternatives {
		if types.AssignableTo(alternative.type_, target) || types.Identical(alternative.type_, target) {
			matching[index] = true
			matches = l.pure(resource.RuntimeFunctionOr, node, matches, l.pure(resource.RuntimeFunctionEqual, node, variant.tag.slots[0], ir.Const{Value: float64(index)}))
		}
	}
	if !commaOK {
		l.guardWith(node, matches, "static interface type assertion failed", true)
	}
	if commaOK && check != assertionAsserted && (result.pointer != nil || result.aggregatePointer != nil) {
		switch {
		case check == assertionUnchecked || !slices.Contains(matching, true):
			l.storeDescriptor(result, lowerValue{type_: target, nilPointer: true}, node)
		// Nothing reads the result after a failure. Any of its targets will do,
		// and nil would add a case to every later use.
		case result.pointer != nil:
			l.store(result.pointer.tag, scalarValue(ir.Const{}, types.Typ[types.Int]), node)
		default:
			l.store(result.aggregatePointer.tag, scalarValue(ir.Const{}, types.Typ[types.Int]), node)
		}
	}
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(variant.targets(l, node)))
	cases := make([]ir.SwitchCase, len(blocks))
	for index := range blocks {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(variant.tag.slots[0], cases, invalid)
	for index, alternative := range variant.alternatives {
		l.setCurrent(blocks[index])
		if matching[index] {
			l.storeDescriptor(result, alternative, node)
			l.store(ok, scalarValue(ir.Const{Value: 1}, types.Typ[types.Bool]), node)
		}
		l.jump(merge)
	}
	l.setCurrent(invalid)
	if commaOK {
		l.jump(merge)
	} else {
		_ = l.builder.MarkUnreachable()
	}
	l.setCurrent(merge)
	return result, ok
}

func (l *lowerer) requireIntegerDivisor(node ast.Node, divisor ir.Expr, resultType types.Type, operation token.Token) bool {
	kind, supported := runtimeBasicKind(resultType)
	if !supported {
		l.errorAt(node, "runtime arithmetic does not support %s", resultType)
		return false
	}
	if !isRuntimeIntegerKind(kind) {
		return true
	}
	message := "integer division by zero"
	if operation == token.REM || operation == token.REM_ASSIGN {
		message = "integer remainder by zero"
	}
	l.guardWith(node, l.pure(resource.RuntimeFunctionNotEqual, node, divisor, ir.Const{}), message, true)
	return true
}

// valueEqual compares two values of one type and adds the result to equal, which can
// be nil. It goes field by field: a pointer variable holds the number of its target
// and a pointer in level memory an address, so equal pointers can hold two numbers.
func (l *lowerer) valueEqual(equal ir.Expr, left, right lowerValue, node ast.Node) (ir.Expr, bool) {
	and := func(condition ir.Expr) ir.Expr {
		if equal == nil {
			return condition
		}
		return l.pure(resource.RuntimeFunctionAnd, node, equal, condition)
	}
	t := types.Unalias(l.resolveType(left.type_))
	switch {
	case left.interface_ != nil && right.interface_ != nil:
		condition, ok := l.interfaceEqual(left.interface_, right.interface_, node)
		if !ok {
			return nil, false
		}
		return and(condition), true
	case left.interface_ != nil && right.nilPointer:
		return and(l.pure(resource.RuntimeFunctionEqual, node, left.interface_.tag.slots[0], ir.Const{Value: -1})), true
	case left.nilPointer && right.interface_ != nil:
		return and(l.pure(resource.RuntimeFunctionEqual, node, right.interface_.tag.slots[0], ir.Const{Value: -1})), true
	case left.interface_ != nil || right.interface_ != nil:
		return nil, false
	case left.entity != nil && right.nilPointer:
		return and(l.pure(resource.RuntimeFunctionLess, node, left.slots[0], ir.Const{})), true
	case left.nilPointer && right.entity != nil:
		return and(l.pure(resource.RuntimeFunctionLess, node, right.slots[0], ir.Const{})), true
	case left.entity != nil && right.entity != nil:
		return and(l.pure(resource.RuntimeFunctionEqual, node, left.slots[0], right.slots[0])), true
	case isStaticPointer(left) && isStaticPointer(right):
		return and(l.targetEqual(left, right, node)), true
	case l.containsAggregateDescriptor(t):
		count := 0
		record, _ := t.Underlying().(*types.Struct)
		if record != nil {
			count = record.NumFields()
		} else if array, ok := t.Underlying().(*types.Array); ok {
			count = int(array.Len())
		}
		for index := range count {
			if record != nil && record.Field(index).Name() == "_" {
				continue
			}
			leftChild, leftOK := l.aggregateChild(left, index)
			rightChild, rightOK := l.aggregateChild(right, index)
			if !leftOK || !rightOK {
				return nil, false
			}
			var ok bool
			if equal, ok = l.valueEqual(equal, leftChild, rightChild, node); !ok {
				return nil, false
			}
		}
		return equal, true
	}
	if len(left.slots) != len(right.slots) {
		return nil, false
	}
	return l.slotsEqual(equal, left.slots, right.slots, t, node), true
}

// slotsEqual compares two values of type t that hold no descriptors and adds the
// result to equal, which can be nil. Go ignores blank fields.
func (l *lowerer) slotsEqual(equal ir.Expr, left, right []ir.Expr, t types.Type, node ast.Node) ir.Expr {
	blank := l.blankSlots(nil, t)
	for index := range left {
		if index < len(blank) && blank[index] {
			continue
		}
		condition := l.pure(resource.RuntimeFunctionEqual, node, left[index], right[index])
		if equal != nil {
			condition = l.pure(resource.RuntimeFunctionAnd, node, equal, condition)
		}
		equal = condition
	}
	return equal
}

// blankSlots appends for every slot of t whether it belongs to a blank field.
func (l *lowerer) blankSlots(blank []bool, t types.Type) []bool {
	switch underlying := types.Unalias(l.resolveType(t)).Underlying().(type) {
	case *types.Struct:
		for index := range underlying.NumFields() {
			field, start := underlying.Field(index), len(blank)
			blank = l.blankSlots(blank, field.Type())
			for slot := start; slot < len(blank) && field.Name() == "_"; slot++ {
				blank[slot] = true
			}
		}
	case *types.Array:
		for range underlying.Len() {
			blank = l.blankSlots(blank, underlying.Elem())
		}
	default:
		blank = append(blank, make([]bool, l.runtimeTypeOf(t).Slots)...)
	}
	return blank
}

// interfaceEqual compares two interfaces: both nil, or one type and equal values.
func (l *lowerer) interfaceEqual(left, right *interfaceValue, node ast.Node) (ir.Expr, bool) {
	is := func(variant *interfaceValue, index int) ir.Expr {
		return l.pure(resource.RuntimeFunctionEqual, node, variant.tag.slots[0], ir.Const{Value: float64(index)})
	}
	result := l.pure(resource.RuntimeFunctionAnd, node, is(left, -1), is(right, -1))
	rightTargets := right.targets(l, node)
	for leftIndex, leftValue := range left.targets(l, node) {
		for rightIndex, rightValue := range rightTargets {
			if !types.Identical(l.resolveType(leftValue.type_), l.resolveType(rightValue.type_)) {
				continue
			}
			if !types.Comparable(leftValue.type_) {
				return nil, false
			}
			condition, ok := l.valueEqual(l.pure(resource.RuntimeFunctionAnd, node, is(left, leftIndex), is(right, rightIndex)), leftValue, rightValue, node)
			if !ok {
				return nil, false
			}
			result = l.pure(resource.RuntimeFunctionOr, node, result, condition)
		}
	}
	return result, true
}

// targetEqual compares two pointers by what they point at.
func (l *lowerer) targetEqual(left, right lowerValue, node ast.Node) ir.Expr {
	uses := len(l.targetUses)
	var equal ir.Expr
	if l.isAggregatePointerType(left.type_) || l.isAggregatePointerType(right.type_) {
		equal = l.aggregatePointerEqual(left, right, node)
	} else {
		equal = l.pointerEqual(left, right, node)
	}
	if left.nilPointer || right.nilPointer {
		for index := uses; index < len(l.targetUses); index++ {
			l.targetUses[index].nilOnly = true
		}
	}
	return equal
}

// comparedAddress is the address in storage that a pointer holds, or -1 for a
// target outside it: a pointer kept in storage never equals such a target.
func (l *lowerer) comparedAddress(value lowerValue, storage string, node ast.Node) (ir.Expr, bool) {
	var targets []lowerValue
	var tag ir.Expr
	switch {
	case value.pointer != nil:
		for _, places := range value.pointer.targets(l, node) {
			targets = append(targets, lowerValue{type_: value.type_, places: places, nilPointer: len(places) == 0})
		}
		tag = value.pointer.tag.slots[0]
	case value.aggregatePointer != nil:
		targets, tag = value.aggregatePointer.targets(l, node), value.aggregatePointer.tag.slots[0]
	default:
		outside := false
		switch {
		case value.nilPointer || value.levelGlobal != nil:
		case value.persistentPointer != nil && value.persistentPointer.storage != storage:
			handle := value.persistentPointer.handle.slots[0]
			return l.pure(resource.RuntimeFunctionIf, node, l.pure(resource.RuntimeFunctionEqual, node, handle, ir.Const{}), ir.Const{}, ir.Const{Value: -1}), true
		case value.persistentPointer != nil:
		case len(value.places) == 0:
			outside = true
		default:
			place, memory := value.places[0].(ir.MemoryPlace)
			outside = !memory || place.Storage != storage
		}
		if outside {
			return ir.Const{Value: -1}, true
		}
		return l.persistentPointerAddress(value, storage, node)
	}
	addresses := make([]ir.Expr, len(targets))
	for index, target := range targets {
		address, ok := l.comparedAddress(target, storage, node)
		if !ok {
			return nil, false
		}
		addresses[index] = address
	}
	return l.selectPersistentPointerAddress(tag, addresses, storage, node)
}

func (l *lowerer) pointerEqual(left, right lowerValue, node ast.Node) ir.Expr {
	if left.persistentPointer != nil || right.persistentPointer != nil {
		storage := ""
		if left.persistentPointer != nil {
			storage = left.persistentPointer.storage
		} else {
			storage = right.persistentPointer.storage
		}
		leftAddress, leftOK := l.comparedAddress(left, storage, node)
		rightAddress, rightOK := l.comparedAddress(right, storage, node)
		if !leftOK || !rightOK {
			return ir.Const{}
		}
		return l.pure(resource.RuntimeFunctionEqual, node, leftAddress, rightAddress)
	}
	leftTargets, rightTargets := [][]ir.Place{left.places}, [][]ir.Place{right.places}
	var leftTag, rightTag ir.Expr
	if left.pointer != nil {
		leftTargets = left.pointer.targets(l, node)
		leftTag = left.pointer.tag.slots[0]
	}
	if right.pointer != nil {
		rightTargets = right.pointer.targets(l, node)
		rightTag = right.pointer.tag.slots[0]
	}
	result := ir.Expr(ir.Const{})
	for leftIndex, leftPlaces := range leftTargets {
		for rightIndex, rightPlaces := range rightTargets {
			condition := l.sameAddress(leftPlaces, rightPlaces, node)
			if condition == nil {
				continue
			}
			if leftTag != nil {
				condition = l.pure(resource.RuntimeFunctionAnd, node, condition, l.pure(resource.RuntimeFunctionEqual, node, leftTag, ir.Const{Value: float64(leftIndex)}))
			}
			if rightTag != nil {
				condition = l.pure(resource.RuntimeFunctionAnd, node, condition, l.pure(resource.RuntimeFunctionEqual, node, rightTag, ir.Const{Value: float64(rightIndex)}))
			}
			result = l.pure(resource.RuntimeFunctionOr, node, result, condition)
		}
	}
	return result
}

func (l *lowerer) aggregatePointerEqual(left, right lowerValue, node ast.Node) ir.Expr {
	targets := func(value lowerValue) ([]lowerValue, ir.Expr) {
		if value.aggregatePointer != nil {
			return value.aggregatePointer.targets(l, node), value.aggregatePointer.tag.slots[0]
		}
		return []lowerValue{value}, nil
	}
	leftTargets, leftTag := targets(left)
	rightTargets, rightTag := targets(right)
	result := ir.Expr(ir.Const{})
	for leftIndex, leftTarget := range leftTargets {
		for rightIndex, rightTarget := range rightTargets {
			condition := ir.Expr(ir.Const{Value: 1})
			if leftTarget.persistentPointer != nil || rightTarget.persistentPointer != nil {
				storage := ""
				if leftTarget.persistentPointer != nil {
					storage = leftTarget.persistentPointer.storage
				} else {
					storage = rightTarget.persistentPointer.storage
				}
				leftAddress, leftOK := l.comparedAddress(leftTarget, storage, node)
				rightAddress, rightOK := l.comparedAddress(rightTarget, storage, node)
				if !leftOK || !rightOK {
					continue
				}
				condition = l.pure(resource.RuntimeFunctionEqual, node, leftAddress, rightAddress)
			} else if !sameAggregatePointerTarget(leftTarget, rightTarget) {
				continue
			}
			if leftTag != nil {
				condition = l.pure(resource.RuntimeFunctionAnd, node, condition, l.pure(resource.RuntimeFunctionEqual, node, leftTag, ir.Const{Value: float64(leftIndex)}))
			}
			if rightTag != nil {
				condition = l.pure(resource.RuntimeFunctionAnd, node, condition, l.pure(resource.RuntimeFunctionEqual, node, rightTag, ir.Const{Value: float64(rightIndex)}))
			}
			result = l.pure(resource.RuntimeFunctionOr, node, result, condition)
		}
	}
	return result
}

func (l *lowerer) dynamicArrayPlace(base ir.Place, index ir.Expr, length, stride, offset int, node ast.Node) ir.Place {
	scale := func(value ir.Expr, factor int) ir.Expr {
		if factor == 1 {
			return value
		}
		return l.pure(resource.RuntimeFunctionMultiply, node, value, ir.Const{Value: float64(factor)})
	}
	add := func(values ...ir.Expr) ir.Expr {
		filtered := make([]ir.Expr, 0, len(values))
		for _, value := range values {
			if constant, ok := value.(ir.Const); ok && constant.Value == 0 {
				continue
			}
			filtered = append(filtered, value)
		}
		if len(filtered) == 0 {
			return ir.Const{}
		}
		if len(filtered) == 1 {
			return filtered[0]
		}
		return l.pure(resource.RuntimeFunctionAdd, node, filtered...)
	}
	switch place := base.(type) {
	case ir.LocalPlace:
		return l.indexedLocal(place, index, length, stride, offset, node)
	case ir.IndexedLocalPlace:
		combined := add(scale(place.Index, place.Stride), scale(index, stride), ir.Const{Value: float64(place.Offset + offset)})
		localSlots := l.builder.Function().Locals[place.ID].Slots
		return l.indexedLocal(ir.LocalPlace{ID: place.ID, Name: place.Name, Offset: place.Base}, combined, localSlots-place.Base, 1, 0, node)
	case ir.MemoryPlace:
		combined := add(scale(place.Index, place.Stride), scale(index, stride))
		return l.memory(place.Storage, combined, 1, place.Offset+offset, place.Read, place.Write, node)
	default:
		l.errorAt(node, "dynamic array index does not support place %T", base)
		return nil
	}
}

func (l *lowerer) composite(n *ast.CompositeLit) lowerValue {
	t := l.typeOf(n)
	if kind := containsResourceHandle(t); kind != "" {
		l.errorAt(n, "%s resource handle aggregates can only come from declared resource fields"+handleHelp, kind)
		return zeroValue(t)
	}
	if id := typeID(t); id == rootID("Stream") || id == rootID("StreamData") {
		l.errorAt(n, emptyHandle)
		return l.zeroRuntimeValue(t)
	}
	if array, ok := callableArrayType(t); ok {
		out := l.newCallableArray("literal.callable", t, n)
		index := 0
		for _, element := range n.Elts {
			valueExpression := element
			if keyed, keyedOK := element.(*ast.KeyValueExpr); keyedOK {
				constantIndex := l.pkg.TypesInfo.Types[keyed.Key].Value
				if constantIndex == nil {
					l.errorAt(keyed.Key, "callable array literal index must be a representable constant")
					continue
				}
				index64, exact := constant.Int64Val(constantIndex)
				if !exact {
					l.errorAt(keyed.Key, "callable array literal index must be a representable constant")
					continue
				}
				index = int(index64)
				valueExpression = keyed.Value
			}
			if index < 0 || index >= int(array.Len()) {
				l.errorAt(valueExpression, "callable array literal index is out of bounds")
				index++
				continue
			}
			if identifier, nilValue := valueExpression.(*ast.Ident); nilValue && l.pkg.TypesInfo.Types[identifier].IsNil() {
				index++
				continue
			}
			callable, callableOK := l.staticCallable(valueExpression)
			if !callableOK {
				l.errorAt(valueExpression, "callable array element requires a statically finite target")
				index++
				continue
			}
			l.storeCallableCell(out.callableArray.elements[index], callable, valueExpression)
			index++
		}
		return out
	}
	if array, ok := types.Unalias(t).Underlying().(*types.Array); ok {
		if pointer, ok := types.Unalias(array.Elem()).(*types.Pointer); ok {
			for _, element := range n.Elts {
				if keyed, ok := element.(*ast.KeyValueExpr); ok {
					element = keyed.Value
				}
				if _, implicit := element.(*ast.CompositeLit); implicit {
					l.errorAt(element, "an element of type *%s must be written as &%[1]s{...}", types.TypeString(pointer.Elem(), types.RelativeTo(l.pkg.Types)))
					return l.placeholderValue(t, n)
				}
			}
		}
	}
	if l.containsAggregateDescriptor(t) {
		return l.aggregateComposite(n, t)
	}
	out := l.zeroRuntimeValue(t)
	if typeID(t) == rootID("Bucket") {
		return out
	}
	if st, ok := types.Unalias(t).Underlying().(*types.Struct); ok {
		values := make([]lowerValue, st.NumFields())
		for i := range values {
			values[i] = l.zeroRuntimeValue(st.Field(i).Type())
		}
		pos := 0
		for _, elt := range n.Elts {
			if kv, ok := elt.(*ast.KeyValueExpr); ok {
				name := kv.Key.(*ast.Ident).Name
				for i := 0; i < st.NumFields(); i++ {
					if st.Field(i).Name() == name {
						value := l.typed(l.expr(kv.Value), st.Field(i).Type())
						if value.isCurrentEntity {
							l.reportCurrentEntityError(kv.Value)
							break
						}
						if value.entity != nil {
							binding, allowed := l.entityBinding(st.Field(i).Type())
							if !allowed || binding.declaration != value.entity.binding.declaration {
								l.errorAt(kv.Value, "EntityRef.Get view struct field must keep one static archetype target")
								break
							}
							values[i] = value
						} else {
							values[i] = l.materializeVar("literal.field", value, kv.Value)
						}
						break
					}
				}
			} else if pos < len(values) {
				value := l.typed(l.expr(elt), st.Field(pos).Type())
				if value.isCurrentEntity {
					l.reportCurrentEntityError(elt)
					pos++
					continue
				}
				if value.entity != nil {
					binding, allowed := l.entityBinding(st.Field(pos).Type())
					if !allowed || binding.declaration != value.entity.binding.declaration {
						l.errorAt(elt, "EntityRef.Get view struct field must keep one static archetype target")
					} else {
						values[pos] = value
					}
				} else {
					values[pos] = l.materializeVar("literal.field", value, elt)
				}
				pos++
			}
		}
		out.slots = out.slots[:0]
		for _, v := range values {
			out.slots = append(out.slots, v.slots...)
		}
		return out
	}
	if array, ok := types.Unalias(t).Underlying().(*types.Array); ok {
		elementSlots := l.runtimeTypeOf(types.NewArray(array.Elem(), 1)).Slots
		index := 0
		for _, elt := range n.Elts {
			valueExpr := elt
			if kv, ok := elt.(*ast.KeyValueExpr); ok {
				constantIndex := l.pkg.TypesInfo.Types[kv.Key].Value
				if constantIndex == nil {
					l.errorAt(kv.Key, "array literal index must be constant")
					continue
				}
				index64, exact := constant.Int64Val(constantIndex)
				if !exact {
					l.errorAt(kv.Key, "array literal index is not representable")
					continue
				}
				index = int(index64)
				valueExpr = kv.Value
			}
			value := l.typed(l.expr(valueExpr), array.Elem())
			if value.isCurrentEntity {
				l.reportCurrentEntityError(valueExpr)
				index++
				continue
			}
			if value.entity != nil {
				binding, allowed := l.entityBinding(array.Elem())
				if !allowed || binding.declaration != value.entity.binding.declaration {
					l.errorAt(valueExpr, "EntityRef.Get view array element must keep one static archetype target")
					index++
					continue
				}
			}
			value = l.materializeVar("literal.element", value, valueExpr)
			start := index * elementSlots
			if start < 0 || start+elementSlots > len(out.slots) || len(value.slots) != elementSlots {
				if handleStorage(t, false) {
					l.errorAt(n, unsupportedHandle)
					return out
				}
				l.errorAt(valueExpr, "array literal element layout is invalid")
				continue
			}
			copy(out.slots[start:start+elementSlots], value.slots)
			index++
		}
		return out
	}
	if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, t); bad {
		l.errorAt(n, "%s", msg)
		return out
	}
	l.errorAt(n, "unsupported composite literal type %s", t)
	return out
}

func (l *lowerer) aggregateComposite(n *ast.CompositeLit, t types.Type) lowerValue {
	structure, structureOK := types.Unalias(t).Underlying().(*types.Struct)
	_, arrayOK := types.Unalias(t).Underlying().(*types.Array)
	result := l.newAggregateVarCell("literal.aggregate", t, n)
	position := 0
	for _, element := range n.Elts {
		valueExpression := ast.Expr(element)
		fieldIndex := position
		if keyed, ok := element.(*ast.KeyValueExpr); ok {
			switch {
			case structureOK:
				identifier, identifierOK := keyed.Key.(*ast.Ident)
				if !identifierOK {
					l.errorAt(keyed.Key, "struct literal field name must be an identifier")
					continue
				}
				fieldIndex = -1
				for index := 0; index < structure.NumFields(); index++ {
					if structure.Field(index).Name() == identifier.Name {
						fieldIndex = index
						break
					}
				}
				if fieldIndex < 0 {
					l.errorAt(keyed.Key, "unknown struct literal field %s", identifier.Name)
					continue
				}
			case arrayOK:
				constantIndex := l.pkg.TypesInfo.Types[keyed.Key].Value
				if constantIndex == nil {
					l.errorAt(keyed.Key, "array literal index must be constant")
					continue
				}
				index64, exact := constant.Int64Val(constantIndex)
				if !exact {
					l.errorAt(keyed.Key, "array literal index is not representable")
					continue
				}
				fieldIndex = int(index64)
			default:
				l.errorAt(n, "descriptor aggregate literal requires a struct or array type")
				continue
			}
			valueExpression = keyed.Value
		} else {
			position++
		}
		if fieldIndex < 0 || fieldIndex >= len(result.aggregate.fields) {
			l.errorAt(valueExpression, "descriptor aggregate literal index is out of bounds")
			continue
		}
		destination := result.aggregate.fields[fieldIndex]
		source := l.expr(valueExpression)
		if source.isCurrentEntity {
			l.reportCurrentEntityError(valueExpression)
			continue
		}
		switch {
		case destination.aggregate != nil:
			l.storeAggregate(destination, source, valueExpression)
		case destination.entity != nil:
			l.storeEntityView(destination, source, valueExpression)
		case destination.interface_ != nil:
			l.storeInterfaceValue(destination, source, valueExpression)
		case destination.aggregatePointer != nil:
			if !isAggregatePointerValue(source) && !source.nilPointer {
				l.errorAt(valueExpression, "aggregate pointer item requires an aggregate address or nil")
				continue
			}
			l.mergeAggregatePointerValue(destination, source, valueExpression)
		case destination.pointer != nil:
			if !isStaticPointer(source) {
				l.errorAt(valueExpression, "pointer aggregate item requires a finite pointer source")
				continue
			}
			l.mergePointerValue(destination, source, valueExpression)
		case destination.containerVariant != nil:
			if !isContainerValue(source) {
				l.errorAt(valueExpression, "%s", scopeContainerClearError())
				continue
			}
			l.mergeContainerValue(destination, source, valueExpression)
		default:
			l.store(destination, source, valueExpression)
		}
	}
	return result
}

func (l *lowerer) indexVariadic(n *ast.IndexExpr, base, index lowerValue) lowerValue {
	if len(index.slots) != 1 {
		l.errorAt(n.Index, "variadic index must be scalar")
		return zeroValue(l.typeOf(n))
	}
	elements := base.variadic.elements
	if isFunctionType(base.variadic.element) {
		callables := base.variadic.callables
		if constantIndex, ok := index.slots[0].(ir.Const); ok {
			i := int(constantIndex.Value)
			if float64(i) != constantIndex.Value || i < 0 || i >= len(callables) {
				l.terminateRuntime(n.Index, "variadic index is out of bounds")
				return lowerValue{type_: base.variadic.element, callable: nilCallable()}
			}
			return lowerValue{type_: base.variadic.element, callable: callables[i]}
		}
		if len(callables) == 0 {
			l.terminateRuntime(n.Index, "variadic index is out of bounds")
			return lowerValue{type_: base.variadic.element, callable: nilCallable()}
		}
		index = l.materialize("variadic.callable.index", index, n.Index)
		inBounds := l.pure(resource.RuntimeFunctionAnd, n,
			l.pure(resource.RuntimeFunctionGreaterOr, n, index.slots[0], ir.Const{}),
			l.pure(resource.RuntimeFunctionLess, n, index.slots[0], ir.Const{Value: float64(len(callables))}))
		l.guard(n, inBounds)
		return lowerValue{type_: base.variadic.element, callable: indexedCallableVariant(l, callables, index, n)}
	}
	if constantIndex, ok := index.slots[0].(ir.Const); ok {
		i := int(constantIndex.Value)
		if float64(i) != constantIndex.Value || i < 0 || i >= len(elements) {
			return l.panics(n.Index, "variadic index is out of bounds", base.variadic.element)
		}
		return elements[i]
	}
	if len(elements) == 0 {
		return l.panics(n.Index, "variadic index is out of bounds", base.variadic.element)
	}
	index = l.materialize("variadic.index", index, n.Index)
	inBounds := l.pure(resource.RuntimeFunctionAnd, n,
		l.pure(resource.RuntimeFunctionGreaterOr, n, index.slots[0], ir.Const{}),
		l.pure(resource.RuntimeFunctionLess, n, index.slots[0], ir.Const{Value: float64(len(elements))}))
	l.guard(n, inBounds)
	size := irTypeOf(base.variadic.element).Slots
	backing := l.builder.NewLocal("variadic.data", ir.Type{Name: base.type_.String() + ".args", Slots: len(elements) * size})
	places := ir.Places(backing)
	for i, element := range elements {
		start := i * size
		if len(element.slots) != size {
			if handleStorage(base.variadic.element, false) {
				l.errorAt(n, unsupportedHandle)
				return zeroValue(base.variadic.element)
			}
			l.errorAt(n, "variadic element %d has %d slots; expected %d", i, len(element.slots), size)
			continue
		}
		if err := l.builder.Store(places[start:start+size], ir.Value{Type: irTypeOf(base.variadic.element), Slots: element.slots}, sourcePos(l.pkg, n.Pos())); err != nil {
			l.errorAt(n, "%v", err)
		}
	}
	first := places[0].(ir.LocalPlace)
	result := lowerValue{type_: base.variadic.element, slots: make([]ir.Expr, size), places: make([]ir.Place, size)}
	for offset := 0; offset < size; offset++ {
		place := l.indexedLocal(first, index.slots[0], len(elements), size, offset, n)
		result.places[offset], result.slots[offset] = place, ir.Load{Place: place}
	}
	return result
}

// functionIsNil lowers the comparison of function with nil.
func (l *lowerer) functionIsNil(n *ast.BinaryExpr, function ast.Expr) lowerValue {
	resultType := l.typeOf(n)
	callable, ok := l.staticCallable(function)
	if !ok {
		l.errorAt(function, "comparison with nil requires a statically known function")
		return zeroValue(resultType)
	}
	equal := ir.Expr(ir.Const{})
	if tag, known := constantTag(callable); known {
		if tag == -1 {
			equal = ir.Const{Value: 1}
		}
	} else {
		cell := callable
		if slices.ContainsFunc(callable.alternatives, func(alternative *staticCallable) bool { return alternative.tag.type_ != nil }) {
			cell = l.newCallableCell("function.nil", callable, n)
		}
		equal = l.pure(resource.RuntimeFunctionEqual, n, cell.tag.slots[0], ir.Const{Value: -1})
	}
	if value, constant := equal.(ir.Const); constant && n.Op == token.NEQ {
		equal = ir.Const{Value: 1 - value.Value}
	} else if n.Op == token.NEQ {
		equal = l.pure(resource.RuntimeFunctionNot, n, equal)
	}
	return lowerValue{type_: resultType, slots: []ir.Expr{equal}}
}

// constantTag returns the tag of a function known at compile time: -1 for nil.
func constantTag(callable *staticCallable) (float64, bool) {
	if callable.tag.type_ == nil {
		return 0, true
	}
	tag, constant := callable.tag.slots[0].(ir.Const)
	return tag.Value, constant
}

func (l *lowerer) shortCircuit(n *ast.BinaryExpr) lowerValue {
	if left, ok := constantBool(l.pkg, n.X); ok {
		if (n.Op == token.LAND && !left) || (n.Op == token.LOR && left) {
			value := 0.0
			if left {
				value = 1
			}
			return lowerValue{type_: l.typeOf(n), slots: []ir.Expr{ir.Const{Value: value}}}
		}
		return l.expr(n.Y)
	}
	start := l.here()
	result := l.alloc("shortcircuit", l.typeOf(n))
	places := collectReturnPlaces(result)
	left := l.materialize("shortcircuit.left", l.expr(n.X), n.X)
	if !l.scalarCondition(n.X, left) {
		return zeroValue(l.typeOf(n))
	}
	rightBlock, shortBlock, merge := l.newBlock(), l.newBlock(), l.newBlock()
	if n.Op == token.LAND {
		_ = l.builder.Branch(left.slots[0], rightBlock, shortBlock)
	} else {
		_ = l.builder.Branch(left.slots[0], shortBlock, rightBlock)
	}
	l.setCurrent(shortBlock)
	l.store(result, left, n.X)
	l.jumpExit(merge, false, start, places)
	l.setCurrent(rightBlock)
	var right lowerValue
	l.dynamic(func() { right = l.expr(n.Y) })
	if !l.scalarCondition(n.Y, right) {
		return zeroValue(l.typeOf(n))
	}
	l.store(result, right, n.Y)
	l.jumpExit(merge, false, start, places)
	l.setCurrent(merge)
	return result
}

func calledFunc(pkg *packages.Package, call *ast.CallExpr) *types.Func {
	obj := calledObject(pkg, call.Fun)
	fn, _ := obj.(*types.Func)
	return fn
}

func nilCallable() *staticCallable {
	return &staticCallable{finiteVariant: finiteVariant[*staticCallable]{tag: scalarValue(ir.Const{Value: -1}, types.Typ[types.Int])}, frozenTag: true}
}

func (l *lowerer) staticCallable(expr ast.Expr) (*staticCallable, bool) {
	if l.pkg.TypesInfo.Types[expr].IsNil() {
		return nilCallable(), true
	}
	if literal, ok := expr.(*ast.FuncLit); ok {
		captures, callables := l.captureBindings(literal)
		return &staticCallable{literal: literal, pkg: l.pkg, captures: captures, callables: callables, substitutions: l.captureTypeSubstitutions()}, true
	}
	if indexed, ok := expr.(*ast.IndexExpr); ok {
		collection := l.typeOf(indexed.X)
		_, callableArray := callableArrayType(collection)
		if slice, ok := types.Unalias(collection).Underlying().(*types.Slice); callableArray || ok && isFunctionType(l.resolveType(slice.Elem())) {
			value := l.expr(indexed)
			return value.callable, value.callable != nil
		}
	}
	if selector, ok := expr.(*ast.SelectorExpr); ok {
		if selection := l.pkg.TypesInfo.Selections[selector]; selection != nil && selection.Kind() == types.MethodExpr {
			fn, _ := selection.Obj().(*types.Func)
			if fn == nil {
				return nil, false
			}
			if symbol, exists := catalog.LookupObject(fn); exists {
				return l.catalogCallable(symbol, nil, fn), true
			}
			callable := &staticCallable{function: fn, index: selection.Index(), pkg: l.packages[fn.Pkg()], substitutions: l.callableTypeSubstitutions(fn, selector)}
			if signature, ok := fn.Type().(*types.Signature); ok && signature.Recv() != nil {
				if _, interfaceReceiver := types.Unalias(signature.Recv().Type()).Underlying().(*types.Interface); interfaceReceiver {
					callable.interfaceMethod = fn
				}
			}
			return callable, true
		} else if selection != nil && selection.Kind() == types.MethodVal {
			fn, _ := selection.Obj().(*types.Func)
			if fn == nil {
				return nil, false
			}
			receiverValue := l.callReceiver(selector, fn)
			if receiverValue.container != nil {
				receiverValue = directContainerAlternative(receiverValue)
			} else if receiverValue.containerVariant != nil {
				receiverValue = l.copyContainerValue("bound.container", receiverValue, selector)
			} else if isStaticPointer(receiverValue) {
				if receiverValue.aggregatePointer != nil || receiverValue.aggregate != nil && isPointerType(receiverValue.type_) {
					receiverValue = l.copyAggregatePointerValue("bound.aggregate.pointer", receiverValue, selector)
				} else {
					receiverValue = l.copyPointerValue("bound.pointer", receiverValue, selector)
				}
			} else if receiverValue.entity != nil {
				receiverValue = l.allocEntityView("bound.entity", receiverValue, selector)
			}
			if symbol, exists := catalog.LookupObject(fn); exists {
				return l.catalogCallable(symbol, &callArgument{value: receiverValue}, nil), true
			}
			receiver := callArgument{value: receiverValue}
			return &staticCallable{function: fn, pkg: l.packages[fn.Pkg()], receiver: &receiver, substitutions: l.callableTypeSubstitutions(fn, selector)}, true
		}
	}
	if call, ok := expr.(*ast.CallExpr); ok {
		value := l.call(call)
		if value.callable != nil {
			return value.callable, true
		}
		return nil, false
	}
	object := calledObject(l.pkg, expr)
	if callable, ok := l.lookupCallable(object); ok {
		return callable, true
	}
	if variable, ok := object.(*types.Var); ok && variable.Pkg() != nil && isFunctionType(l.resolveType(variable.Type())) {
		owner := l.packages[variable.Pkg()]
		if owner == nil {
			return nil, false
		}
		initializer, exists := variableInitializer(owner, variable)
		if !exists {
			return nil, false
		}
		previous := l.pkg
		l.pkg = owner
		callable, resolved := l.staticCallable(initializer)
		l.pkg = previous
		return callable, resolved
	}
	fn, ok := object.(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Type().(*types.Signature).Recv() != nil {
		return nil, false
	}
	if symbol, exists := catalog.LookupObject(fn); exists {
		recipe := catalog.LookupRecipe(symbol)
		if supportsRecipe(recipe) && recipe.Kind != catalog.RecipeCompileTime && recipe.Kind != catalog.RecipeForbidden {
			return l.catalogCallable(symbol, nil, nil), true
		}
	}
	if symbol, exists := intrinsic.LookupObject(fn); exists && symbol.Kind == intrinsic.RuntimeFunction {
		return &staticCallable{identity: symbol.Package + "." + symbol.Name, intrinsic: func(call *ast.CallExpr, _ *callArgument, args []callArgument) lowerValue {
			values := make([]lowerValue, len(args))
			for index, argument := range args {
				if argument.callable != nil {
					l.errorAt(call, "intrinsic function value does not accept callable arguments")
					return zeroValue(l.typeOf(call))
				}
				values[index] = argument.value
			}
			return l.standardCall(call, symbol, values)
		}}, true
	}
	return &staticCallable{function: fn, pkg: l.packages[fn.Pkg()], substitutions: l.callableTypeSubstitutions(fn, expr)}, true
}

// catalogCallable makes a function value of a Sonolus API. A method expression
// passes method and takes its receiver from the first argument.
func (l *lowerer) catalogCallable(symbol *catalog.Symbol, bound *callArgument, method *types.Func) *staticCallable {
	return &staticCallable{identity: symbol.Key(), receiver: bound, intrinsic: func(call *ast.CallExpr, receiver *callArgument, args []callArgument) lowerValue {
		if symbol.Internal {
			l.errorAt(call, "Sonolus API %s is not part of the public callback catalog", symbol.Key())
			return zeroValue(l.typeOf(call))
		}
		if !catalog.AllowsMode(symbol, string(l.mode)) {
			l.errorAt(call, "Sonolus API %s is not available in %s mode", symbol.Key(), l.mode)
			return zeroValue(l.typeOf(call))
		}
		if !catalog.AllowsPhase(symbol, l.phase) {
			l.errorAt(call, "Sonolus API %s cannot write during %s callback", symbol.Key(), l.phase)
			return zeroValue(l.typeOf(call))
		}
		var actualReceiver *lowerValue
		if receiver != nil {
			actualReceiver = &receiver.value
		} else if symbol.Receiver != "" {
			if len(args) == 0 || args[0].callable != nil {
				l.errorAt(call, "Sonolus method expression %s requires an explicit receiver", symbol.Key())
				return zeroValue(l.typeOf(call))
			}
			value := l.valueReceiver(call, method, args[0].value, nil)
			actualReceiver = &value
			args = args[1:]
		}
		if actualReceiver != nil && isContainerValue(*actualReceiver) {
			switch symbol.Key() {
			case "sonolus.VarArray.SortFunc":
				if len(args) != 1 || args[0].callable == nil {
					l.errorAt(call, "VarArray.SortFunc method value requires one static comparator")
					return lowerValue{}
				}
				return l.dispatchContainerValue(call, *actualReceiver, func(alternative lowerValue) lowerValue {
					return l.settleValue(call, func() lowerValue { return l.sortContainerValue(call, alternative, args[0].callable) })
				})
			case "sonolus.VarArray.IndexMinFunc", "sonolus.VarArray.IndexMaxFunc", "sonolus.VarArray.MinFunc", "sonolus.VarArray.MaxFunc":
				if len(args) != 1 || args[0].callable == nil {
					l.errorAt(call, "VarArray.%s method value requires one static comparator", symbol.Name)
					return zeroValue(l.typeOf(call))
				}
				return l.dispatchContainerValue(call, *actualReceiver, func(alternative lowerValue) lowerValue {
					return l.settleValue(call, func() lowerValue { return l.extremeContainerValue(call, alternative, args[0].callable, symbol.Name) })
				})
			case "sonolus.VarArray.Extend":
				if len(args) != 1 || args[0].callable == nil {
					l.errorAt(call, "VarArray.Extend method value requires one static sequence")
					return lowerValue{}
				}
				return l.dispatchContainerValue(call, *actualReceiver, func(alternative lowerValue) lowerValue {
					return l.extendContainerValue(call, alternative, args[0].callable)
				})
			}
		}
		values := make([]lowerValue, 0, len(args)+1)
		if actualReceiver != nil {
			values = append(values, *actualReceiver)
		}
		for _, argument := range args {
			if argument.callable != nil {
				l.errorAt(call, "Sonolus API %s does not accept a callable argument through this method value", symbol.Key())
				return zeroValue(l.typeOf(call))
			}
			if argument.value.variadic != nil {
				values = append(values, argument.value.variadic.elements...)
				continue
			}
			values = append(values, argument.value)
		}
		return l.lowerCatalogRecipe(call, symbol, values)
	}}
}

// spreadCall evaluates the argument of f(g()) where g returns several values.
func (l *lowerer) spreadCall(call *ast.CallExpr) ([]lowerValue, bool) {
	if len(call.Args) != 1 {
		return nil, false
	}
	if _, ok := types.Unalias(l.typeOf(call.Args[0])).(*types.Tuple); !ok {
		return nil, false
	}
	return l.splitMultiValue(l.expr(call.Args[0]), call.Args[0]), true
}

// splitMultiValue separates the results of a multi-value call.
func (l *lowerer) splitMultiValue(combined lowerValue, node ast.Node) []lowerValue {
	if len(combined.multi) != 0 {
		return append([]lowerValue(nil), combined.multi...)
	}
	tuple, ok := types.Unalias(l.resolveType(combined.type_)).(*types.Tuple)
	if !ok {
		l.errorAt(node, "expected one statically typed multi-value result")
		return nil
	}
	values := make([]lowerValue, tuple.Len())
	offset := 0
	for i := range values {
		// Split by the returned types: blank targets have no type in an
		// ordinary assignment but still consume their full result layout.
		typ := l.resolveType(tuple.At(i).Type())
		size := l.runtimeTypeOf(typ).Slots
		if offset+size > len(combined.slots) {
			l.errorAt(node, "internal type-layout inconsistency while expanding a multi-value result: result has %d slots, value %d requires slots [%d:%d]", len(combined.slots), i+1, offset, offset+size)
			return nil
		}
		values[i] = lowerValue{type_: typ, slots: combined.slots[offset : offset+size]}
		if binding, view := l.entityBinding(typ); view {
			values[i].entity = &entityReferenceValue{binding: binding}
		}
		offset += size
	}
	if offset != len(combined.slots) {
		l.errorAt(node, "internal type-layout inconsistency while expanding a multi-value result: consumed %d of %d result slots", offset, len(combined.slots))
		return nil
	}
	return values
}

func (l *lowerer) userCallArguments(call *ast.CallExpr, receiver []callArgument) []callArgument {
	args := append([]callArgument(nil), receiver...)
	if values, ok := l.spreadCall(call); ok {
		results, _ := types.Unalias(l.typeOf(call.Args[0])).(*types.Tuple)
		for index, value := range values {
			if results != nil && isFunctionType(results.At(index).Type()) {
				if value.callable == nil {
					l.errorAt(call.Args[0], "function argument must have one statically known callable target")
					continue
				}
				args = append(args, callArgument{callable: value.callable})
				continue
			}
			args = append(args, callArgument{value: l.materializeVar("call.arg", value, call.Args[0])})
		}
		return args
	}
	for i, argument := range call.Args {
		if call.Ellipsis.IsValid() && i == len(call.Args)-1 {
			if value, ok := l.variadicParameter(argument); ok {
				args = append(args, callArgument{value: value})
			} else {
				l.errorAt(argument, "%s", ellipsisError)
			}
			continue
		}
		if isFunctionType(l.typeOf(argument)) || l.pkg.TypesInfo.Types[argument].IsNil() && isFunctionType(l.parameterType(call, i)) {
			callable, ok := l.staticCallable(argument)
			if !ok {
				l.errorAt(argument, "function argument must have one statically known callable target")
				continue
			}
			args = append(args, callArgument{callable: callable})
			continue
		}
		args = append(args, callArgument{value: l.materializeVar("call.arg", l.typed(l.expr(argument), l.parameterType(call, i)), argument)})
	}
	return args
}

const ellipsisError = "only a whole variadic parameter can be passed on with ...; write the arguments one by one"

// variadicParameter returns the value of a variadic parameter named by expr.
func (l *lowerer) variadicParameter(expr ast.Expr) (lowerValue, bool) {
	name, ok := ast.Unparen(expr).(*ast.Ident)
	if !ok {
		return lowerValue{}, false
	}
	value, _ := l.lookup(l.pkg.TypesInfo.Uses[name])
	return value, value.variadic != nil
}

// variadicElements returns the values that xs... passes to a Sonolus function: the
// elements of a variadic parameter, or of an array sliced at constant positions.
func (l *lowerer) variadicElements(argument ast.Expr) []lowerValue {
	slice, sliced := ast.Unparen(argument).(*ast.SliceExpr)
	if !sliced {
		value, ok := l.variadicParameter(argument)
		if !ok {
			l.errorAt(argument, "%s", ellipsisError)
			return nil
		}
		return value.variadic.elements
	}
	bounds := [3]int64{} // the constants of xs[low:high:max]
	base, ok := l.variadicParameter(slice.X)
	if array := arrayWithin(l.typeOf(slice.X)); array != nil {
		operand := slice.X
		if isPointerType(l.typeOf(operand)) {
			// p[a:b] reads *p, even when it has no elements.
			operand = &ast.StarExpr{Star: operand.Pos(), X: operand}
		}
		base = l.expr(operand)
		bounds[1] = array.Len()
	} else if ok {
		bounds[1] = int64(len(base.variadic.elements))
	} else {
		l.errorAt(argument, "%s", ellipsisError)
		return nil
	}
	bounds[2] = bounds[1]
	for index, bound := range []ast.Expr{slice.Low, slice.High, slice.Max} {
		if bound == nil {
			continue
		}
		value := l.pkg.TypesInfo.Types[bound].Value
		if value == nil {
			l.errorAt(bound, "a slice passed with ... requires constant bounds")
			return nil
		}
		bounds[index], _ = constant.Int64Val(constant.ToInt(value))
	}
	if base.variadic != nil {
		if bounds[0] > bounds[1] || bounds[1] > bounds[2] || bounds[2] > int64(len(base.variadic.elements)) {
			l.panics(slice, "slice bounds out of range", l.typeOf(slice))
			return nil
		}
		return base.variadic.elements[bounds[0]:bounds[1]]
	}
	elements := []lowerValue{}
	for position := bounds[0]; position < bounds[1]; position++ {
		index := scalarValue(ir.Const{Value: float64(position)}, types.Typ[types.Int])
		elements = append(elements, l.element(&ast.IndexExpr{X: slice.X, Index: slice.X}, base, index))
	}
	return elements
}

// copyArgument gives an argument that is used later its own copy of the variable
// it comes from.
func (l *lowerer) copyArgument(name string, argument callArgument, node ast.Node) callArgument {
	switch value := argument.value; {
	case argument.callable != nil:
		if argument.callable.tag.type_ != nil && !argument.callable.frozenTag {
			argument.callable = l.newCallableCell(name, argument.callable, node)
		}
	case value.callableArray != nil:
		argument.value = l.copyCallableArray(name, value, node)
	case value.pointer != nil || value.persistentPointer != nil:
		argument.value = l.copyPointerValue(name, value, node)
	case value.aggregatePointer != nil:
		argument.value = l.copyAggregatePointerValue(name, value, node)
	case value.entity != nil:
		argument.value = l.allocEntityView(name, value, node)
	case isContainerValue(value):
		argument.value = l.copyContainerValue(name, value, node)
	case value.aggregate != nil && !isPointerType(value.type_):
		argument.value = l.copyAggregateVar(name, value, node)
	}
	return argument
}

// parameterType returns the type of the parameter that takes an argument of call.
func (l *lowerer) parameterType(call *ast.CallExpr, argument int) types.Type {
	signature, ok := l.typeOf(call.Fun).Underlying().(*types.Signature)
	if !ok {
		return nil
	}
	last := signature.Params().Len() - 1
	if signature.Variadic() && argument >= last {
		return signature.Params().At(last).Type().(*types.Slice).Elem()
	}
	return signature.Params().At(argument).Type()
}

func (l *lowerer) call(n *ast.CallExpr) lowerValue {
	l.callStarts = append(l.callStarts, l.here())
	defer func() { l.callStarts = l.callStarts[:len(l.callStarts)-1] }()
	if typed := l.pkg.TypesInfo.Types[n]; typed.Value != nil {
		if value, representable := constantExpr(typed.Value); representable {
			return lowerValue{type_: l.resolveType(typed.Type), slots: []ir.Expr{value}}
		}
	}
	if tv := l.pkg.TypesInfo.Types[n.Fun]; tv.IsType() {
		if typed := l.pkg.TypesInfo.Types[n]; typed.Value != nil {
			value, representable := constantExpr(typed.Value)
			if !representable {
				l.errorAt(n, "constant conversion is not representable at runtime")
				return lowerValue{}
			}
			return lowerValue{type_: typed.Type, slots: []ir.Expr{value}}
		}
		target := l.typeOf(n)
		if isFunctionType(target) {
			callable, ok := l.staticCallable(n.Args[0])
			if !ok {
				l.errorAt(n, "function conversion to %s requires a statically known callable target", target)
				return lowerValue{type_: target}
			}
			return lowerValue{type_: target, callable: callable}
		}
		value := l.expr(n.Args[0])
		if types.Identical(l.typeOf(n.Args[0]), target) {
			if !isInterfaceType(target) {
				value.type_ = target
			}
			return value
		}
		if _, plain := types.Unalias(target).(*types.Pointer); plain && value.entity == nil && isPointerType(value.type_) {
			value.type_ = target
			return value
		}
		if value.entity != nil || l.containsEntityView(value.type_) {
			l.errorAt(n, "EntityRef.Get views cannot be converted or stored in interfaces")
			return zeroValue(target)
		}
		if _, interfaceTarget := types.Unalias(target).Underlying().(*types.Interface); interfaceTarget {
			return value
		}
		if value.nilPointer && isPointerType(target) {
			value.type_ = target
			return value
		}
		if len(value.slots) != l.runtimeTypeOf(target).Slots {
			if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, target); bad {
				l.errorAt(n, "%s", msg)
			} else if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, value.type_); bad {
				l.errorAt(n, "%s", msg)
			} else {
				l.errorAt(n, "conversion from %s to %s changes runtime layout", value.type_, target)
			}
			return zeroValue(target)
		}
		targetKind, targetSupported := runtimeBasicKind(target)
		sourceKind, sourceSupported := runtimeBasicKind(value.type_)
		_, sourceTypeParameter := types.Unalias(value.type_).(*types.TypeParam)
		if targetKind != types.Invalid || sourceKind != types.Invalid || sourceTypeParameter {
			if !targetSupported || (!sourceSupported && !sourceTypeParameter) {
				if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, target); bad {
					l.errorAt(n, "%s", msg)
				} else if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, value.type_); bad {
					l.errorAt(n, "%s", msg)
				} else {
					l.errorAt(n, "runtime conversion from %s to %s is not supported", value.type_, target)
				}
				return zeroValue(target)
			}
			if isRuntimeIntegerKind(targetKind) && (sourceKind == types.Float64 || sourceTypeParameter) {
				// Conversion must not replace the operand binding's shared slot.
				value.slots = []ir.Expr{ir.RuntimeCall{Function: resource.RuntimeFunctionTrunc, Args: []ir.Expr{value.slots[0]}, Result: irTypeOf(target), Pure: true, Pos: sourcePos(l.pkg, n.Pos())}}
			}
		}
		value.type_ = target
		return value
	}
	funExpr := n.Fun
	if literal, ok := funExpr.(*ast.FuncLit); ok {
		captures, callables := l.captureBindings(literal)
		return l.inlineStaticCallable(n, &staticCallable{literal: literal, pkg: l.pkg, captures: captures, callables: callables, substitutions: l.captureTypeSubstitutions()}, l.userCallArguments(n, nil))
	}
	if selector, ok := funExpr.(*ast.SelectorExpr); ok {
		if selection := l.pkg.TypesInfo.Selections[selector]; selection != nil && selection.Kind() == types.MethodExpr {
			if callable, resolved := l.staticCallable(selector); resolved {
				return l.inlineStaticCallable(n, callable, l.userCallArguments(n, nil))
			}
		}
	}
	if _, directFunction := calledObject(l.pkg, funExpr).(*types.Func); !directFunction {
		if callable, ok := l.staticCallable(funExpr); ok && callable != nil {
			return l.inlineStaticCallable(n, callable, l.userCallArguments(n, nil))
		}
	}
	if object := calledObject(l.pkg, n.Fun); object != nil {
		if _, function := object.(*types.Func); !function {
			if callable, ok := l.staticCallable(n.Fun); ok {
				return l.inlineStaticCallable(n, callable, l.userCallArguments(n, nil))
			}
		}
	}
	if object := calledObject(l.pkg, n.Fun); object != nil {
		if builtin, ok := object.(*types.Builtin); ok {
			return l.builtinCall(n, builtin)
		}
	}
	fn := calledFunc(l.pkg, n)
	if fn == nil {
		if isFunctionType(l.typeOf(n.Fun)) {
			if field, ok := calledObject(l.pkg, n.Fun).(*types.Var); ok && field.IsField() {
				l.errorAt(n, "%s", scopeFunctionStorageError("struct field "+field.Name()))
				return zeroValue(l.typeOf(n))
			}
			_ = l.expr(n.Fun)
			if len(l.errs) == 0 {
				l.errorAt(n, "call requires a statically finite callable target")
			}
			return zeroValue(l.typeOf(n))
		}
		l.errorAt(n, "callback call target must be a statically declared function")
		return zeroValue(l.typeOf(n))
	}
	var devirtualizedReceiver *lowerValue
	if selector, ok := n.Fun.(*ast.SelectorExpr); ok {
		if signature, ok := fn.Type().(*types.Signature); ok && signature.Recv() != nil {
			if _, interfaceReceiver := types.Unalias(signature.Recv().Type()).Underlying().(*types.Interface); interfaceReceiver {
				value := l.expr(selector.X)
				if index := l.pkg.TypesInfo.Selections[selector].Index(); len(index) > 1 {
					value = l.embeddedField(selector, fn.Name(), value, index[:len(index)-1])
				}
				value = l.materialize("interface.receiver", value, selector.X)
				if value.interface_ != nil {
					return l.inlineInterfaceMethodAlternatives(n, fn, value, l.userCallArguments(n, nil))
				}
				if value.type_ != nil && !isInterfaceType(value.type_) {
					if method, receiver := l.concreteMethod(n, fn, value); method != nil {
						if receiver.interface_ != nil {
							return l.inlineInterfaceMethodAlternatives(n, method, receiver, l.userCallArguments(n, nil))
						}
						fn = method
						devirtualizedReceiver = &receiver
					}
				}
			}
		}
	}
	if symbol, ok := catalog.LookupObject(fn); ok {
		if symbol.Internal {
			l.errorAt(n, "Sonolus API %s is not part of the public callback catalog", symbol.Key())
			return zeroValue(l.typeOf(n))
		}
		if !catalog.AllowsMode(symbol, string(l.mode)) {
			l.errorAt(n, "Sonolus API %s is not available in %s mode", symbol.Key(), l.mode)
			return zeroValue(l.typeOf(n))
		}
		if !catalog.AllowsPhase(symbol, l.phase) {
			l.errorAt(n, "Sonolus API %s cannot write during %s callback", symbol.Key(), l.phase)
			return zeroValue(l.typeOf(n))
		}
		if symbol.Key() == "sonolus.Ease" {
			return l.easeCall(n)
		}
		if symbol.Key() == "sonolus/play.debugAPI.Terminate" {
			if err := l.builder.MarkUnreachable(); err != nil {
				l.errorAt(n, "%v", err)
			}
			l.setCurrent(l.newBlock())
			return lowerValue{}
		}
		switch symbol.Key() {
		case "sonolus.Zero":
			target, exists := l.callTypeArgument(n, 0)
			if !exists {
				l.errorAt(n, "Zero requires a concrete type argument")
				return lowerValue{}
			}
			if isPointerType(target) {
				return lowerValue{type_: target, nilPointer: true}
			}
			if isInterfaceType(target) {
				return l.newInterfaceVarValue("zero", target, n)
			}
			if containsResourceHandle(target) == "" && l.containsAggregateDescriptor(target) {
				return l.newAggregateVarCell("zero", target, n)
			}
			if isFunctionType(target) || isInterfaceType(target) || isContainerType(target) || l.isCompileTimeOnlyValueType(target) || containsResourceHandle(target) != "" {
				if isContainerType(target) {
					l.errorAt(n, "%s", scopeContainerClearError())
				} else {
					l.errorAt(n, "Zero does not support compile-time-only type %s", target)
				}
				return l.placeholderValue(target, n)
			}
			return l.zeroRuntimeValue(target)
		case "sonolus.SlotsOf":
			target, exists := l.callTypeArgument(n, 0)
			if !exists {
				l.errorAt(n, "SlotsOf requires a concrete type argument")
				return lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{ir.Const{}}}
			}
			slots, err := layoutSize(target)
			if err != nil {
				l.errorAt(n, "SlotsOf[%s]: %v", target, err)
				return lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{ir.Const{}}}
			}
			return lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{ir.Const{Value: float64(slots)}}}
		case "sonolus.RuntimeChecksEnabled":
			if len(n.Args) != 0 {
				l.errorAt(n, "RuntimeChecksEnabled does not accept arguments")
			}
			enabled := 0.0
			if l.checks != RuntimeChecksNone {
				enabled = 1
			}
			return lowerValue{type_: types.Typ[types.Bool], slots: []ir.Expr{ir.Const{Value: enabled}}}
		case "sonolus.Unreachable":
			if len(n.Args) != 1 {
				l.errorAt(n, "Unreachable requires one message")
				return lowerValue{}
			}
			messageValue := l.pkg.TypesInfo.Types[n.Args[0]].Value
			if messageValue == nil || messageValue.Kind() != constant.String {
				l.errorAt(n.Args[0], "Unreachable message must be a compile-time string")
				return lowerValue{}
			}
			l.errorAt(n, "%s", constant.StringVal(messageValue))
			return lowerValue{}
		case "sonolus.Terminate", "sonolus.Notify":
			if len(n.Args) != 1 {
				l.errorAt(n, "%s requires one message", symbol.Name)
				return lowerValue{}
			}
			messageValue := l.pkg.TypesInfo.Types[n.Args[0]].Value
			if messageValue == nil || messageValue.Kind() != constant.String {
				l.errorAt(n.Args[0], "%s message must be a compile-time string", symbol.Name)
				return lowerValue{}
			}
			message := constant.StringVal(messageValue)
			if symbol.Name == "Notify" {
				l.notifyRuntime(n, message)
			} else {
				l.terminateRuntime(n, message)
			}
			return lowerValue{}
		case "sonolus.Assert", "sonolus.Require", "sonolus.StaticAssert":
			if len(n.Args) != 2 {
				l.errorAt(n, "%s needs a condition and a constant message, written one by one; store the condition in a variable first", symbol.Name)
				return lowerValue{}
			}
			messageValue := l.pkg.TypesInfo.Types[n.Args[1]].Value
			if messageValue == nil || messageValue.Kind() != constant.String {
				l.errorAt(n.Args[1], "%s message must be a compile-time string", symbol.Name)
				return lowerValue{}
			}
			condition := l.expr(n.Args[0])
			if len(condition.slots) != 1 {
				l.errorAt(n.Args[0], "%s condition must be scalar", symbol.Name)
				return lowerValue{}
			}
			message := constant.StringVal(messageValue)
			if symbol.Name == "StaticAssert" {
				value, ok := condition.slots[0].(ir.Const)
				if !ok {
					l.errorAt(n.Args[0], "StaticAssert condition must be a compile-time constant")
				} else if value.Value == 0 {
					l.errorAt(n, "%s", message)
				}
				return lowerValue{}
			}
			if value, ok := condition.slots[0].(ir.Const); ok {
				if value.Value == 0 {
					l.terminateRuntime(n, message)
				}
				return lowerValue{}
			}
			l.guardWith(n, condition.slots[0], message, symbol.Name == "Require")
			return lowerValue{}
		case "sonolus.VarArray.SortFunc":
			return l.sortContainerCall(n, fn)
		case "sonolus.VarArray.IndexMinFunc", "sonolus.VarArray.IndexMaxFunc", "sonolus.VarArray.MinFunc", "sonolus.VarArray.MaxFunc":
			return l.extremeContainerCall(n, fn, symbol.Name)
		case "sonolus.VarArray.Extend":
			return l.extendContainerCall(n, fn)
		case "sonolus.SortLinkedEntities", "sonolus.SortDoublyLinkedEntities":
			return l.settleValue(n, func() lowerValue {
				return l.sortLinkedEntitiesCall(n, symbol.Name == "SortDoublyLinkedEntities")
			})
		}
	}
	_, catalogFunction := catalog.LookupObject(fn)
	_, intrinsicFunction := intrinsic.LookupObject(fn)
	if !catalogFunction && !intrinsicFunction {
		if fn.Pkg() != nil && (fn.Pkg().Path() == "math" || fn.Pkg().Path() == "math/rand") {
			l.errorAt(n, "standard library symbol %s is not a Sonolus intrinsic", fn.FullName())
			return zeroValue(l.typeOf(n))
		}
		receiver := make([]callArgument, 0, 1)
		if sel, ok := n.Fun.(*ast.SelectorExpr); ok && l.pkg.TypesInfo.Selections[sel] != nil && !l.isFacadeReceiver(sel.X) {
			if devirtualizedReceiver != nil {
				receiver = append(receiver, callArgument{value: *devirtualizedReceiver})
			} else {
				receiver = append(receiver, callArgument{value: l.callReceiver(sel, fn)})
			}
		}
		return l.inlineCallArguments(n, fn, l.userCallArguments(n, receiver))
	}
	args := make([]lowerValue, 0, len(n.Args)+1)
	if sel, ok := n.Fun.(*ast.SelectorExpr); ok && l.pkg.TypesInfo.Selections[sel] != nil {
		if !l.isFacadeReceiver(sel.X) {
			args = append(args, l.callReceiver(sel, fn))
		}
	}
	if values, ok := l.spreadCall(n); ok {
		for _, value := range values {
			args = append(args, l.materializeVar("call.arg", value, n.Args[0]))
		}
	} else {
		for index, arg := range n.Args {
			if n.Ellipsis.IsValid() && index == len(n.Args)-1 {
				for _, value := range l.variadicElements(arg) {
					args = append(args, l.materializeVar("call.arg", value, arg))
				}
				continue
			}
			args = append(args, l.materializeVar("call.arg", l.typed(l.expr(arg), l.parameterType(n, index)), arg))
		}
	}
	if symbol, ok := catalog.LookupObject(fn); ok {
		return l.lowerCatalogRecipe(n, symbol, args)
	}
	if symbol, ok := intrinsic.LookupObject(fn); ok {
		if symbol.Kind != intrinsic.RuntimeFunction {
			l.errorAt(n, "constant intrinsic cannot be called")
			return lowerValue{}
		}
		return l.standardCall(n, symbol, args)
	}
	return zeroValue(l.typeOf(n))
}

// standardCall calls a function of math or math/rand, directly or through a
// function value.
func (l *lowerer) standardCall(n *ast.CallExpr, symbol intrinsic.Symbol, args []lowerValue) lowerValue {
	if symbol.Package == "math" && symbol.Name == "Round" && len(args) == 1 && len(args[0].slots) == 1 {
		value := args[0].slots[0]
		magnitude := l.pure(resource.RuntimeFunctionFloor, n,
			l.pure(resource.RuntimeFunctionAdd, n,
				l.pure(resource.RuntimeFunctionAbs, n, value),
				ir.Const{Value: 0.5},
			),
		)
		return scalarValue(l.pure(resource.RuntimeFunctionMultiply, n,
			l.pure(resource.RuntimeFunctionSign, n, value),
			magnitude,
		), l.typeOf(n))
	}
	if symbol.Package == "math/rand" && symbol.Name == "Intn" && len(args) == 1 && len(args[0].slots) == 1 {
		if value, ok := args[0].slots[0].(ir.Const); ok && value.Value <= 0 {
			if len(n.Args) == 1 && l.pkg.TypesInfo.Types[n.Args[0]].Value != nil {
				l.errorAt(n.Args[0], "rand.Intn constant bound must be positive")
				return zeroValue(l.typeOf(n))
			}
			return l.panics(n, "rand.Intn bound must be positive", l.typeOf(n))
		} else if !ok {
			l.guardWith(n,
				l.pure(resource.RuntimeFunctionGreater, n, args[0].slots[0], ir.Const{}),
				"rand.Intn bound must be positive",
				true,
			)
		}
	}
	// math/rand draws are not pure: their catalog effect keeps each call
	// at its evaluation point.
	simulation, known := catalog.LookupRuntimeSimulation(symbol.Runtime)
	return l.runtimeCall(n, symbol.Runtime, known && simulation.Effect == catalog.EffectPure, symbol.Prefix, args, symbol.Suffix...)
}

func (l *lowerer) lowerCatalogRecipe(n *ast.CallExpr, symbol *catalog.Symbol, args []lowerValue) lowerValue {
	recipe := catalog.LookupRecipe(symbol)
	if recipe.Kind != catalog.RecipeContainer {
		for _, arg := range args {
			if arg.entity != nil {
				l.errorAt(n, "EntityRef.Get views can only be passed to inlined user helpers or local catalog containers")
				return zeroValue(l.typeOf(n))
			}
		}
	}
	if !supportsRecipe(recipe) {
		l.errorAt(n, "Sonolus API %s references unimplemented %s recipe %q", symbol.Key(), recipe.Kind, recipe.Operation)
		return zeroValue(l.typeOf(n))
	}
	switch recipe.Kind {
	case catalog.RecipeAggregate:
		return l.behind(l.aggregateCall(n, recipe.Operation, args), l.callStart(), n)
	case catalog.RecipeResource:
		return l.resourceCall(n, recipe.Operation, args)
	case catalog.RecipeContainer:
		return l.containerCall(n, recipe.Operation, args)
	case catalog.RecipeMemory:
		return l.memoryCall(n, recipe, args)
	case catalog.RecipeRuntime:
		return l.runtimeCall(n, recipe.Runtime, symbol.Effect == catalog.EffectPure, recipe.Prefix, args)
	default:
		l.errorAt(n, "Sonolus API %s cannot be lowered in callbacks: %s", symbol.Key(), recipe.Reason)
		return zeroValue(l.typeOf(n))
	}
}

// callConcreteMethod calls the method of the type of value that implements method.
func (l *lowerer) callConcreteMethod(call *ast.CallExpr, method *types.Func, value lowerValue, args []callArgument) lowerValue {
	concrete, receiver := l.concreteMethod(call, method, value)
	if concrete == nil {
		l.errorAt(call, "concrete type %s does not implement interface method %s", value.type_, method.Name())
		return zeroValue(l.typeOf(call))
	}
	if receiver.interface_ == nil {
		return l.inlineCallArguments(call, concrete, append([]callArgument{{value: receiver}}, args...))
	}
	// The embedded interface can hold a value of the same type again.
	key := [2]string{value.type_.String(), method.Name()}
	if l.callStack[key] {
		l.errorAt(call, "recursive call to %s through an interface embedded in %s is not supported", method.Name(), value.type_)
		return zeroValue(l.typeOf(call))
	}
	failed := len(l.errs)
	l.callStack[key] = true
	returned := l.inlineInterfaceMethodAlternatives(call, concrete, receiver, args)
	if len(l.errs) == failed { // Types that hold each other would fail again in every order.
		delete(l.callStack, key)
	}
	return returned
}

func (l *lowerer) inlineInterfaceMethodAlternatives(call *ast.CallExpr, method *types.Func, value lowerValue, args []callArgument) lowerValue {
	variant, resultType := value.interface_, l.typeOf(call)
	if value.poisoned || (variant != nil && variant.poisoned) {
		return l.placeholderValue(resultType, call)
	}
	if variant == nil || len(variant.tag.slots) != 1 {
		l.errorAt(call, "static interface variant has no alternatives")
		return zeroValue(resultType)
	}
	if len(variant.targets(l, call)) == 0 {
		return l.nilInterfaceCall(call)
	}
	var result lowerValue
	if resultType != nil {
		result = l.newDescriptorCell("interface.call.result", resultType, call)
	}
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(variant.alternatives))
	cases := make([]ir.SwitchCase, len(blocks))
	for index := range blocks {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(variant.tag.slots[0], cases, invalid)
	for index, alternative := range variant.alternatives {
		l.setCurrent(blocks[index])
		returned := l.callConcreteMethod(call, method, alternative, args)
		if resultType != nil {
			l.storeDescriptor(result, returned, call)
		}
		l.jump(merge)
	}
	l.setCurrent(invalid)
	l.terminateRuntime(call, "nil interface method call")
	l.setCurrent(merge)
	return result
}

// describedField selects the field at path, of type field, in a value with a
// descriptor. It returns false and base, read if it was a persistent pointer,
// when base has none.
func (l *lowerer) describedField(n ast.Node, name string, base lowerValue, path []int, field types.Type) (lowerValue, bool) {
	if base.nilPointer {
		return l.panics(n, "nil pointer dereference", field), true
	}
	if base.persistentPointer != nil {
		pointer, ok := types.Unalias(base.type_).(*types.Pointer)
		if !ok {
			l.errorAt(n, "persistent pointer selector requires a pointer receiver")
			return zeroValue(field), true
		}
		base = l.loadPersistentPointer(base, pointer, n)
		base.type_ = pointer.Elem()
	}
	if base.levelGlobal != nil {
		global := base.levelGlobal
		declaration, baseExpr := global.declaration, global.base
		currentType := base.type_
		for step, index := range path {
			record, ok := types.Unalias(currentType).Underlying().(*types.Struct)
			if !ok || index < 0 || index >= record.NumFields() {
				l.errorAt(n, "level global selector %s cannot be derived from %s", name, currentType)
				return lowerValue{}, true
			}
			child := levelGlobalChild(declaration, record, index)
			if child == nil {
				l.errorAt(n, "level global selector %s has no layout descriptor", name)
				return lowerValue{}, true
			}
			if child.RelativeOffset != 0 {
				baseExpr = l.pure(resource.RuntimeFunctionAdd, n, baseExpr, ir.Const{Value: float64(child.RelativeOffset)})
			}
			declaration, currentType = child, child.Type
			if step+1 < len(path) && declaration.PersistentKind == "pointer" {
				next := l.lowerLevelGlobalValue(n, declaration, global.storage, baseExpr, global.read, global.write)
				next.type_ = record.Field(index).Type()
				return l.describedField(n, name, next, path[step+1:], field)
			}
		}
		return l.lowerLevelGlobalValue(n, declaration, global.storage, baseExpr, global.read, global.write), true
	}
	if base.aggregatePointer != nil {
		pointer, ok := types.Unalias(base.type_).(*types.Pointer)
		if !ok {
			l.errorAt(n, "aggregate pointer selector requires a pointer receiver")
			return zeroValue(field), true
		}
		base = l.loadAggregatePointer(base, pointer, n)
		base.type_ = pointer.Elem()
	}
	if base.aggregate != nil {
		if pointer, ok := types.Unalias(base.type_).(*types.Pointer); ok {
			base.type_ = pointer.Elem()
		}
		value := base
		var loadPath []aggregatePointerPathStep
		if base.aggregateLoad != nil {
			loadPath = append(loadPath, base.aggregateLoad.path...)
		}
		for step, index := range path {
			// Stepping into an embedded entity view, pointer, or level/package object restarts field selection there.
			if step > 0 && value.entity != nil && len(value.slots) == 1 {
				if object := fieldAtPath(value.type_, path[step:]); object != nil {
					return l.selectEntityView(n, object, value), true
				}
			}
			if step > 0 && (value.aggregatePointer != nil || value.persistentPointer != nil || value.levelGlobal != nil) {
				if rest, ok := l.describedField(n, name, value, path[step:], field); ok {
					return rest, true
				}
			}
			if value.aggregate == nil && isPointerType(value.type_) {
				return l.flatField(n, name, value, path[step:], field), true
			}
			if value.aggregate == nil { // The rest of the path has no descriptors.
				value = l.flatField(n, name, value, path[step:], field)
				for _, rest := range path[step:] {
					loadPath = append(loadPath, aggregatePointerPathStep{index: rest})
				}
				break
			}
			if index < 0 || index >= len(value.aggregate.fields) {
				l.errorAt(n, "selector %s has no aggregate descriptor", name)
				return zeroValue(field), true
			}
			value = value.aggregate.fields[index]
			loadPath = append(loadPath, aggregatePointerPathStep{index: index})
		}
		if base.aggregateLoad != nil {
			load := *base.aggregateLoad
			load.path = loadPath
			value.aggregateLoad = &load
		}
		return value, true
	}
	return base, false
}

// flatField selects the field at path, of type field, in the slots of base.
func (l *lowerer) flatField(n ast.Node, name string, base lowerValue, path []int, field types.Type) lowerValue {
	if base.type_ == nil {
		l.errorAt(n, "selector %s base has no runtime type", name)
		return zeroValue(field)
	}
	base.isCurrentEntity = false
	base.isCurrentEntityBaseVal = false
	if pointer, ok := types.Unalias(base.type_).(*types.Pointer); ok {
		if base.pointer != nil {
			base = l.loadPointer(base, pointer, n)
		} else {
			base.type_ = pointer.Elem()
		}
	}
	if base.type_ == nil {
		l.errorAt(n, "selector %s base has no runtime type", name)
		return zeroValue(field)
	}
	if len(path) > 1 {
		current := base.type_
		for step, at := range path[:len(path)-1] {
			record, ok := types.Unalias(current).Underlying().(*types.Struct)
			if !ok || at < 0 || at >= record.NumFields() {
				break
			}
			current = record.Field(at).Type()
			if binding, ok := l.entityBinding(current); ok {
				view := l.flatField(n, name, base, path[:step+1], current)
				view.type_, view.entity = current, &entityReferenceValue{binding: binding}
				object := fieldAtPath(current, path[step+1:])
				if object == nil {
					return zeroValue(field)
				}
				return l.selectEntityView(n, object, view)
			}
		}
	}
	offset := 0
	st, _ := types.Unalias(base.type_).Underlying().(*types.Struct)
	for _, index := range path {
		if st == nil || index < 0 || index >= st.NumFields() {
			l.errorAt(n, "selector %s cannot be derived from runtime type %s", name, base.type_)
			return zeroValue(field)
		}
		for i := 0; i < index; i++ {
			offset += l.runtimeTypeOf(st.Field(i).Type()).Slots
		}
		base.type_ = st.Field(index).Type()
		st, _ = types.Unalias(base.type_).Underlying().(*types.Struct)
	}
	size := l.runtimeTypeOf(base.type_).Slots
	if offset < 0 || offset+size > len(base.slots) {
		l.errorAt(n, "selector %s layout %d:%d exceeds %s runtime slots %d", name, offset, size, base.type_, len(base.slots))
		return zeroValue(field)
	}
	base.slots = base.slots[offset : offset+size]
	base.static = l.staticPart(base.static, ir.Const{}, 0, offset, n)
	if base.places != nil {
		base.places = base.places[offset : offset+size]
	}
	if base.pointerLoad != nil {
		base.pointerLoad = base.pointerLoad.part(offset, size)
	}
	base.entity = nil
	if binding, exists := l.entityBinding(base.type_); exists {
		base.entity = &entityReferenceValue{binding: binding}
	}
	return base
}

// fieldAtPath follows embedded struct or pointer steps from t and returns the final field.
func fieldAtPath(t types.Type, path []int) *types.Var {
	var field *types.Var
	for _, index := range path {
		if pointer, ok := types.Unalias(t).(*types.Pointer); ok {
			t = pointer.Elem()
		}
		record, ok := types.Unalias(t).Underlying().(*types.Struct)
		if !ok || index < 0 || index >= record.NumFields() {
			return nil
		}
		field = record.Field(index)
		t = field.Type()
	}
	return field
}

func (l *lowerer) selectEntityView(n ast.Node, object *types.Var, view lowerValue) lowerValue {
	if sel, ok := n.(*ast.SelectorExpr); ok {
		if binding, ok := l.embeddedArchetype(object); ok {
			return l.entityViewBase(sel, view, binding)
		}
	}
	return l.entityReferenceField(n, object, view)
}

// embeddedField selects the embedded field at path in value. The bases and the
// mixins of an EntityRef.Get view have no view of their own: their methods take
// the view.
func (l *lowerer) embeddedField(n ast.Node, name string, value lowerValue, path []int) lowerValue {
	for _, index := range path {
		if value.type_ == nil || value.entity != nil { // Selecting a value without a type was an error.
			return value
		}
		owner := types.Unalias(l.resolveType(value.type_))
		if pointer, ok := owner.(*types.Pointer); ok {
			owner = types.Unalias(pointer.Elem())
		}
		record, ok := owner.Underlying().(*types.Struct)
		if !ok || index >= record.NumFields() {
			l.errorAt(n, "selector %s cannot be derived from runtime type %s", name, value.type_)
			return value
		}
		field := record.Field(index)
		wasCurrentBase := (value.isCurrentEntity || value.isCurrentEntityBaseVal) && field.Embedded() && isArchetypeStruct(field.Type())
		selected, ok := l.describedField(n, name, value, []int{index}, field.Type())
		if !ok {
			selected = l.flatField(n, name, selected, []int{index}, field.Type())
		}
		value = l.ownHandles(l.storedField(n, field, selected), n)
		value.isCurrentEntityBaseVal = wasCurrentBase
	}
	return value
}

// methodReceiver is the receiver that method, found at index in the type of
// value, takes when it is called on value.
func (l *lowerer) methodReceiver(n ast.Node, method *types.Func, value lowerValue, index []int) lowerValue {
	if len(index) < 2 {
		return value
	}
	value = l.embeddedField(n, method.Name(), value, index[:len(index)-1])
	if value.type_ == nil || value.interface_ != nil {
		return value
	}
	if !isPointerType(method.Signature().Recv().Type()) || isPointerType(value.type_) {
		value = l.read(value, n)
	}
	return l.adaptReceiver(n, method, value)
}

// concreteMethod finds the method of the type of value that implements method,
// and its receiver.
func (l *lowerer) concreteMethod(n ast.Node, method *types.Func, value lowerValue) (*types.Func, lowerValue) {
	object, index, _ := types.LookupFieldOrMethod(value.type_, true, method.Pkg(), method.Name())
	concrete, _ := object.(*types.Func)
	if concrete == nil {
		return nil, value
	}
	return concrete, l.valueReceiver(n, concrete, l.methodReceiver(n, concrete, value, index), index)
}

// valueReceiver gives a method with a value receiver its own copy. A longer
// index leads to an embedded field, which methodReceiver has copied.
func (l *lowerer) valueReceiver(n ast.Node, method *types.Func, value lowerValue, index []int) lowerValue {
	if len(index) > 1 || value.entity != nil || value.interface_ != nil || isPointerType(method.Signature().Recv().Type()) {
		return value
	}
	return l.adaptReceiver(n, method, value)
}

func (l *lowerer) callReceiver(selector *ast.SelectorExpr, fn *types.Func) lowerValue {
	if t := l.typeOf(selector.X); isFunctionType(t) {
		l.errorAt(selector, "a function type cannot have methods here; use a function or an interface")
		return l.placeholderValue(t, selector)
	}
	if index := l.pkg.TypesInfo.Selections[selector].Index(); len(index) > 1 {
		return l.methodReceiver(selector, fn, l.base(selector.X), index)
	}
	signature, _ := fn.Type().(*types.Signature)
	lowerReceiver := l.expr
	if signature != nil && signature.Recv() != nil && isPointerType(signature.Recv().Type()) && !isPointerType(l.typeOf(selector.X)) {
		lowerReceiver = l.operand
	}
	return l.adaptReceiver(selector.X, fn, lowerReceiver(selector.X))
}

// adaptReceiver makes receiver the pointer or the value that fn takes.
func (l *lowerer) adaptReceiver(n ast.Node, fn *types.Func, receiver lowerValue) lowerValue {
	signature, _ := fn.Type().(*types.Signature)
	if receiver.poisoned || isContainerValue(receiver) || receiver.stream != nil {
		return receiver
	}
	if signature == nil || signature.Recv() == nil {
		return l.materializeVar("call.receiver", receiver, n)
	}
	declared := types.Unalias(signature.Recv().Type())
	if receiver.nilPointer && !isPointerType(declared) {
		return l.panics(n, "nil pointer dereference", l.resolveType(declared))
	}
	if pointer, ok := declared.(*types.Pointer); ok {
		wasCurrent := (receiver.isCurrentEntity || receiver.isCurrentEntityBaseVal) && isArchetypeStruct(pointer.Elem())
		if _, alreadyPointer := types.Unalias(receiver.type_).(*types.Pointer); !alreadyPointer {
			if receiver.levelGlobal != nil {
				handle := scalarValue(l.pure(resource.RuntimeFunctionAdd, n, receiver.levelGlobal.base, ir.Const{Value: 1}), types.Typ[types.Int])
				receiver = lowerValue{type_: pointer, persistentPointer: &persistentPointerValue{
					handle: handle, storage: receiver.levelGlobal.storage, target: receiver.levelGlobal.declaration,
					read: receiver.levelGlobal.read, write: receiver.levelGlobal.write,
				}}
				return receiver
			}
			if receiver.pointerLoad != nil {
				return l.addressPointerLoad(receiver.pointerLoad, pointer, n)
			}
			if receiver.aggregateLoad != nil {
				return l.addressAggregatePointerLoad(receiver.aggregateLoad, pointer, n)
			}
			receiver = l.materializeAddressableVar("call.receiver", receiver, n)
			receiver.type_ = pointer
		}
		receiver.isCurrentEntity = wasCurrent
		receiver.isCurrentEntityBaseVal = false
		return receiver
	}
	if pointer, ok := types.Unalias(receiver.type_).(*types.Pointer); ok {
		if receiver.persistentPointer != nil {
			receiver = l.loadPersistentPointer(receiver, pointer, n)
			receiver.type_ = pointer.Elem()
			if l.containsAggregateDescriptor(receiver.type_) {
				receiver = l.attachLevelGlobalAggregate(receiver, n)
			}
		} else if receiver.aggregatePointer != nil {
			receiver = l.loadAggregatePointer(receiver, pointer, n)
			return l.copyAggregateVar("call.receiver", receiver, n)
		}
		if receiver.aggregate != nil {
			receiver.type_ = pointer.Elem()
			return l.copyAggregateVar("call.receiver", receiver, n)
		}
		if receiver.pointer != nil {
			receiver = l.loadPointer(receiver, pointer, n)
		} else {
			receiver.type_ = pointer.Elem()
		}
	}
	if receiver.aggregate != nil {
		return l.copyAggregateVar("call.receiver", receiver, n)
	}
	copy := l.allocVar("call.receiver", l.resolveType(signature.Recv().Type()))
	l.store(copy, receiver, n)
	return copy
}

func (l *lowerer) builtinCall(n *ast.CallExpr, builtin *types.Builtin) lowerValue {
	if builtin.Name() == "new" {
		if len(n.Args) != 1 {
			l.errorAt(n, "Go builtin new requires one argument")
			return zeroValue(l.typeOf(n))
		}
		pointer, ok := types.Unalias(l.typeOf(n)).(*types.Pointer)
		if !ok {
			l.errorAt(n, "Go builtin new result is not a pointer")
			return zeroValue(l.typeOf(n))
		}
		element := pointer.Elem()
		var initial *lowerValue
		if !l.pkg.TypesInfo.Types[n.Args[0]].IsType() {
			value := l.expr(n.Args[0])
			initial = &value
		}
		if l.containsAggregateDescriptor(element) {
			value := l.newAggregateVarCell("new.aggregate", element, n)
			if initial != nil {
				l.storeAggregate(value, *initial, n)
			}
			value.type_ = l.typeOf(n)
			return value
		}
		if isPointerType(element) || isFunctionType(element) || isInterfaceType(element) || isContainerType(element) || l.isCompileTimeOnlyValueType(element) || containsResourceHandle(element) != "" {
			l.errorAt(n, "Go builtin new does not support compile-time-only element type %s", element)
			return zeroValue(l.typeOf(n))
		}
		value := l.allocVarZeroed("new", element, n)
		if len(value.places) == 0 {
			l.errorAt(n, "Go builtin new requires a non-empty runtime layout")
			return zeroValue(l.typeOf(n))
		}
		if initial != nil {
			l.store(value, *initial, n)
		}
		value.type_ = l.typeOf(n)
		return l.freezePointerValue(value, n)
	}
	if builtin.Name() == "min" || builtin.Name() == "max" {
		if len(n.Args) == 0 {
			l.errorAt(n, "Go builtin %s requires at least one argument", builtin.Name())
			return zeroValue(l.typeOf(n))
		}
		arguments, spread := l.spreadCall(n)
		if !spread {
			for _, argument := range n.Args {
				arguments = append(arguments, l.materializeVar("builtin.arg", l.expr(argument), argument))
			}
		}
		values := make([]ir.Expr, 0, len(arguments))
		for _, value := range arguments {
			if len(value.slots) != 1 {
				l.errorAt(n, "Go builtin %s only supports scalar numeric arguments", builtin.Name())
				return zeroValue(l.typeOf(n))
			}
			values = append(values, value.slots[0])
		}
		function := resource.RuntimeFunctionMin
		if builtin.Name() == "max" {
			function = resource.RuntimeFunctionMax
		}
		result := values[0]
		for _, value := range values[1:] {
			result = l.pure(function, n, result, value)
		}
		return lowerValue{type_: l.typeOf(n), slots: []ir.Expr{result}}
	}
	if builtin.Name() != "len" && builtin.Name() != "cap" {
		l.errorAt(n, "Go builtin %s is not supported by the frozen callback subset", builtin.Name())
		return zeroValue(l.typeOf(n))
	}
	if len(n.Args) != 1 {
		l.errorAt(n, "Go builtin %s requires one argument", builtin.Name())
		return zeroValue(l.typeOf(n))
	}
	value := l.expr(n.Args[0])
	result := lowerValue{type_: l.typeOf(n)}
	if value.poisoned {
		return l.placeholderValue(result.type_, n)
	}
	if value.variadic != nil {
		result.slots = []ir.Expr{ir.Const{Value: float64(len(value.variadic.elements))}}
		return result
	}
	if array, ok := types.Unalias(value.type_).Underlying().(*types.Array); ok {
		result.slots = []ir.Expr{ir.Const{Value: float64(array.Len())}}
		return result
	}
	if pointer, ok := types.Unalias(value.type_).(*types.Pointer); ok {
		if array, arrayOK := types.Unalias(pointer.Elem()).Underlying().(*types.Array); arrayOK {
			result.slots = []ir.Expr{ir.Const{Value: float64(array.Len())}}
			return result
		}
	}
	if isContainerValue(value) {
		return l.dispatchContainerValue(n, value, func(alternative lowerValue) lowerValue {
			if builtin.Name() == "len" {
				return lowerValue{type_: result.type_, slots: []ir.Expr{alternative.slots[0]}}
			}
			return lowerValue{type_: result.type_, slots: []ir.Expr{ir.Const{Value: float64(alternative.container.capacity)}}}
		})
	}
	l.errorAt(n, "Go builtin %s is only supported for fixed arrays, pointers to fixed arrays, and catalog containers", builtin.Name())
	return zeroValue(l.typeOf(n))
}

// typed gives value, which is assigned to t, that type if it is nil.
func (l *lowerer) typed(value lowerValue, t types.Type) lowerValue {
	if !value.nilPointer {
		return value
	}
	t = l.resolveType(t)
	if binding, view := l.entityBinding(t); view {
		return lowerValue{type_: t, slots: l.zeroRuntimeValue(t).slots, entity: &entityReferenceValue{binding: binding}}
	}
	if isPointerType(t) {
		value.type_ = t
	}
	return value
}

func (l *lowerer) materialize(name string, value lowerValue, node ast.Node) lowerValue {
	return l.materializeAs(name, value, node, false)
}

func (l *lowerer) materializeVar(name string, value lowerValue, node ast.Node) lowerValue {
	return l.materializeAs(name, value, node, true)
}

func (l *lowerer) materializeAs(name string, value lowerValue, node ast.Node, variable bool) lowerValue {
	if value.poisoned {
		return value
	}
	if value.interface_ != nil {
		// Freeze the tag and payload before evaluating later arguments or RHSs.
		return l.storeInterfaceValue(l.newInterfaceValueAs(name, value.type_, node, variable), value, node)
	}
	if isContainerValue(value) || value.stream != nil || value.aggregate != nil || len(value.slots) == 0 {
		return value
	}
	if value.entity != nil && len(value.slots) == 1 {
		return l.allocEntityView(name, value, node)
	}
	if _, ok := types.Unalias(value.type_).(*types.Pointer); ok {
		return value
	}
	allConstant := true
	for _, slot := range value.slots {
		if _, ok := slot.(ir.Const); !ok {
			allConstant = false
			break
		}
	}
	if allConstant {
		return value
	}
	local := l.alloc(name, value.type_)
	if variable {
		local = markVariable(local)
	}
	l.store(local, value, node)
	return local
}

func (l *lowerer) materializeAddressable(name string, value lowerValue, node ast.Node) lowerValue {
	return l.materializeAddressableAs(name, value, node, false)
}

func (l *lowerer) materializeAddressableVar(name string, value lowerValue, node ast.Node) lowerValue {
	return l.materializeAddressableAs(name, value, node, true)
}

func (l *lowerer) materializeAddressableAs(name string, value lowerValue, node ast.Node, variable bool) lowerValue {
	if value.poisoned {
		return value
	}
	if value.aggregate != nil {
		return value
	}
	if len(value.places) == len(value.slots) && len(value.places) != 0 {
		return value
	}
	if isContainerValue(value) || len(value.slots) == 0 {
		return value
	}
	local := l.alloc(name, value.type_)
	if variable {
		local = markVariable(local)
	}
	l.store(local, value, node)
	if value.static != nil {
		l.keepStatic(local, value.static)
	}
	return local
}

func (l *lowerer) ensureAssignable(value lowerValue, expression ast.Expr) lowerValue {
	if value.static != nil || len(value.places) != 0 {
		return value
	}
	identifier, ok := expression.(*ast.Ident)
	if !ok {
		return value
	}
	object := l.pkg.TypesInfo.ObjectOf(identifier)
	if object == nil {
		object = l.pkg.TypesInfo.Defs[identifier]
	}
	if object == nil || len(value.slots) == 0 {
		return value
	}
	local := l.allocVar(identifier.Name, object.Type())
	l.store(local, value, identifier)
	l.rebind(object, local)
	return local
}

func (l *lowerer) freezePointerValue(value lowerValue, node ast.Node) lowerValue {
	detached := false
	for i, raw := range value.places {
		var index ir.Expr
		switch place := raw.(type) {
		case ir.IndexedLocalPlace:
			index = place.Index
		case ir.MemoryPlace:
			index = place.Index
		default:
			continue
		}
		if _, constant := index.(ir.Const); constant {
			continue
		}
		if !detached {
			// Selectors and fixed indexes share descriptor slices with their parent.
			// Freezing owns its replacements, but still addresses the same pointee.
			value.places = append([]ir.Place(nil), value.places...)
			value.slots = append([]ir.Expr(nil), value.slots...)
			detached = true
		}
		frozen := l.materialize("pointer.index", lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{index}}, node)
		switch place := raw.(type) {
		case ir.IndexedLocalPlace:
			place.Index = frozen.slots[0]
			value.places[i] = place
			value.slots[i] = ir.Load{Place: place}
		case ir.MemoryPlace:
			place.Index = frozen.slots[0]
			value.places[i] = place
			value.slots[i] = ir.Load{Place: place}
		}
	}
	return value
}

// embeddedArchetype reports whether field embeds an archetype declaration.
func (l *lowerer) embeddedArchetype(field *types.Var) (archetypeBinding, bool) {
	if !field.Embedded() {
		return archetypeBinding{}, false
	}
	named, ok := namedType(field.Type())
	if !ok {
		return archetypeBinding{}, false
	}
	binding, exists := l.archetypes[named]
	return binding, exists
}

// markEntityBaseUse records that expression, when it selects an embedded
// archetype base, is addressed or has a field selected by its parent: the
// two uses entityViewBase accepts.
func (l *lowerer) markEntityBaseUse(expression ast.Expr) bool {
	selector, ok := expression.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	selection := l.pkg.TypesInfo.Selections[selector]
	if selection == nil || selection.Kind() != types.FieldVal {
		return false
	}
	field, ok := selection.Obj().(*types.Var)
	if !ok {
		return false
	}
	if _, ok := l.embeddedArchetype(field); !ok {
		return false
	}
	if l.entityBaseUses == nil {
		l.entityBaseUses = map[*ast.SelectorExpr]bool{}
	}
	l.entityBaseUses[selector] = true
	return true
}

// entityViewBase lowers view.Base, an embedded archetype base selected on an
// EntityRef.Get view, as a view of the same entity typed as that base: an
// upcast, as sonolus.py passes another entity where its base class is
// expected. Field access keeps the per-storage rules of entityReferenceField.
// A Go value copy of another entity's base has no view representation, so
// the selection must be addressed (&view.Base) or have a field selected.
func (l *lowerer) entityViewBase(n *ast.SelectorExpr, view lowerValue, base archetypeBinding) lowerValue {
	if !l.entityBaseUses[n] {
		l.errorAt(n, "embedded archetype base %s of an EntityRef.Get view must be addressed (&view.%s) or have a field selected", base.declaration.Name, n.Sel.Name)
		return zeroValue(l.typeOf(n))
	}
	if len(view.slots) != 1 {
		l.errorAt(n, "EntityRef.Get view requires exactly one entity index slot")
		return zeroValue(l.typeOf(n))
	}
	inMRO := false
	for _, member := range view.entity.binding.declaration.MRO {
		inMRO = inMRO || member == base.declaration
	}
	if !inMRO {
		l.errorAt(n, "archetype %s does not inherit %s", view.entity.binding.declaration.Name, base.declaration.Name)
		return zeroValue(l.typeOf(n))
	}
	return lowerValue{type_: l.typeOf(n), slots: view.slots, entity: &entityReferenceValue{binding: base, origin: view.entity.origin}}
}

// entityArchetype tests the archetype of a referenced entity. present must hold
// too: it is false for a negative index, whose info is read from entity 0. The
// info of an index past the last entity reads as zeros, so archetype 0 also has
// to find the index there.
func (l *lowerer) entityArchetype(reference lowerValue, node ast.Node) (present ir.Expr, is func(id int) ir.Expr) {
	index, stride := reference.slots[0], 3
	if l.mode == mode.ModePreview {
		stride = 2
	}
	info := func(offset int) ir.Expr {
		at := l.pure(resource.RuntimeFunctionMax, node, index, ir.Const{})
		return ir.Load{Place: l.memory("EntityInfo", at, stride, offset, true, false, node)}
	}
	return l.pure(resource.RuntimeFunctionGreaterOr, node, index, ir.Const{}), func(id int) ir.Expr {
		matches := l.pure(resource.RuntimeFunctionEqual, node, info(1), ir.Const{Value: float64(id)})
		if id != 0 {
			return matches
		}
		return l.pure(resource.RuntimeFunctionAnd, node, matches, l.pure(resource.RuntimeFunctionEqual, node, info(0), index))
	}
}

// guardView terminates the callback when a field of a nil entity view is used.
func (l *lowerer) guardView(node ast.Node, view lowerValue) {
	const message = "nil pointer dereference"
	if index, constant := view.slots[0].(ir.Const); constant {
		if index.Value == -1 {
			l.terminateRuntime(node, message)
		}
		return
	}
	block := l.current()
	l.guardWith(node, l.pure(resource.RuntimeFunctionNotEqual, node, view.slots[0], ir.Const{Value: -1}), message, true)
	l.viewGuards = append(l.viewGuards, viewGuard{block: block, origin: view.entity.origin})
}

// dropViewGuards removes the tests of views that turned out to be never nil.
func (l *lowerer) dropViewGuards() {
	for _, guard := range l.viewGuards {
		if branch, ok := guard.block.Terminator.(ir.Branch); ok && !guard.origin.canBeNil(map[*viewOrigin]bool{}) {
			guard.block.Terminator = ir.Jump{Target: branch.True}
		}
	}
}

func (l *lowerer) entityReferenceField(node ast.Node, object *types.Var, reference lowerValue) lowerValue {
	if reference.entity == nil || len(reference.slots) != 1 {
		l.errorAt(node, "EntityRef.Get view requires exactly one entity index slot")
		return l.placeholderValue(object.Type(), node)
	}
	var declaration *FieldDeclaration
	for _, candidate := range reference.entity.binding.declaration.Fields {
		if candidate.Object == object {
			declaration = candidate
			break
		}
	}
	if declaration == nil {
		l.errorAt(node, "field %s of archetype %s has no archetype tag, so it cannot be used through EntityRef.Get; add one, for example `archetype:\"shared\"`", object.Name(), reference.entity.binding.declaration.Name)
		return l.placeholderValue(object.Type(), node)
	}
	l.guardView(node, reference)
	storage := ""
	read, write := false, false
	switch declaration.Storage {
	case "imported", "data":
		storage = "EntityDataArray"
		read = true
		write = l.phase == "preprocess"
	case "shared":
		storage = "EntitySharedMemoryArray"
		read = true
		write = l.phase == "preprocess" || l.phase == "updateSequential"
		if l.mode == mode.ModePlay {
			write = write || l.phase == "touch"
		}
	case "memory":
		l.errorAt(node, "EntityRef.Get cannot access memory field %s.%s", reference.entity.binding.declaration.Name, declaration.GoName)
		return l.placeholderValue(declaration.Type, node)
	case "exported":
		l.errorAt(node, "EntityRef.Get cannot access exported field %s.%s", reference.entity.binding.declaration.Name, declaration.GoName)
		return l.placeholderValue(declaration.Type, node)
	default:
		l.errorAt(node, "EntityRef.Get field %s.%s has unsupported storage %q", reference.entity.binding.declaration.Name, declaration.GoName, declaration.Storage)
		return l.placeholderValue(declaration.Type, node)
	}
	if declaration.ContainerKind != "" {
		// A container value keeps this address, so it must not follow a view that is
		// assigned again.
		reference = l.allocEntityView("container.entity", reference, node)
	}
	value := lowerValue{type_: declaration.Type, slots: make([]ir.Expr, declaration.Size), places: make([]ir.Place, declaration.Size), entityField: true}
	for offset := 0; offset < declaration.Size; offset++ {
		place := l.memory(storage, reference.slots[0], 32, declaration.Offset+offset, read, write, node)
		value.places[offset] = place
		value.slots[offset] = ir.Load{Place: place}
	}
	if declaration.ContainerKind != "" {
		_, key, element, _ := containerTypes(declaration.Type)
		stride := declaration.KeySize + declaration.ElementSize
		value.container = &containerValue{
			kind: declaration.ContainerKind, capacity: declaration.Capacity, stride: stride,
			keySize: declaration.KeySize, element: element, key: key,
			memoryStorage: storage, memoryBase: declaration.Offset + 1, memoryEntity: reference.slots[0],
			memoryRead: read, memoryWrite: write,
		}
	}
	if declaration.PersistentKind == "interface" {
		return l.archetypePersistentInterfaceValue(node, declaration, value)
	}
	return value
}

const easeError = "an Ease direction or curve cannot be stored or passed on; write it as a constant in the call, e.g. sonolus.Ease(sonolus.EaseIn, sonolus.EaseSine, x), and choose between calls with if or switch"

func (l *lowerer) easeCall(n *ast.CallExpr) lowerValue {
	if len(n.Args) != 3 {
		l.errorAt(n, "%s", easeError)
		return zeroValue(l.typeOf(n))
	}
	constantString := func(expr ast.Expr) (string, bool) {
		value := l.pkg.TypesInfo.Types[expr].Value
		if value == nil || value.Kind() != constant.String {
			return "", false
		}
		return constant.StringVal(value), true
	}
	direction, okDirection := constantString(n.Args[0])
	curve, okCurve := constantString(n.Args[1])
	if !okDirection || !okCurve {
		if len(l.errs) == 0 {
			l.errorAt(n, "%s", easeError)
		}
		return zeroValue(l.typeOf(n))
	}
	name := "Ease" + direction + curve
	var runtime resource.RuntimeFunction
	for _, symbol := range catalog.Symbols {
		if symbol.Package == "sonolus/native" && symbol.Name == name && symbol.Runtime != "" {
			runtime = symbol.Runtime
			break
		}
	}
	if runtime == "" {
		l.errorAt(n, "unsupported Ease combination %s/%s", direction, curve)
		return zeroValue(l.typeOf(n))
	}
	value := l.expr(n.Args[2])
	return l.runtimeCall(n, runtime, true, nil, []lowerValue{value})
}

func (l *lowerer) isFacadeReceiver(expr ast.Expr) bool {
	var object types.Object
	switch value := expr.(type) {
	case *ast.Ident:
		object = l.pkg.TypesInfo.ObjectOf(value)
	case *ast.SelectorExpr:
		if l.pkg.TypesInfo.Selections[value] == nil {
			object = l.pkg.TypesInfo.ObjectOf(value.Sel)
		}
	}
	if object == nil {
		return false
	}
	symbol, ok := catalog.LookupObject(object)
	return ok && symbol.Kind == catalog.KindVariable && irTypeOf(object.Type()).Slots == 0
}

func facadeReceiverName(expr ast.Expr) string {
	switch value := expr.(type) {
	case *ast.Ident:
		return value.Name
	case *ast.SelectorExpr:
		return value.Sel.Name
	default:
		return ""
	}
}

// Trace receiver copies within a straight-line path, including a helper
// return and a successful bounds check. A merge or dynamic store ends it.
func (l *lowerer) knownHandle(expr ir.Expr) (float64, bool) {
	block := l.current()
	ins := block.Instructions
	for {
		if c, ok := expr.(ir.Const); ok {
			return c.Value, true
		}
		load, ok := expr.(ir.Load)
		if !ok {
			return 0, false
		}
		place, ok := load.Place.(ir.LocalPlace)
		if !ok {
			return 0, false
		}
		for {
			if len(ins) == 0 {
				var prev *ir.Block
				for _, b := range l.builder.Function().Blocks {
					switch t := b.Terminator.(type) {
					case ir.Jump:
						if t.Target != block.ID {
							continue
						}
					case ir.Branch:
						if t.True != block.ID && t.False != block.ID {
							continue
						}
						if t.Kind != ir.BranchGuard {
							return 0, false
						}
					case ir.Switch:
						if t.Default == block.ID {
							return 0, false
						}
						for _, c := range t.Cases {
							if c.Target == block.ID {
								return 0, false
							}
						}
						continue
					default:
						continue
					}
					if prev != nil || b.ID >= block.ID {
						return 0, false
					}
					prev = b
				}
				if prev == nil {
					return 0, false
				}
				block, ins = prev, prev.Instructions
				continue
			}
			last := len(ins) - 1
			st, ok := ins[last].(ir.Store)
			ins = ins[:last]
			if !ok {
				continue
			}
			switch p := st.Place.(type) {
			case ir.IndexedLocalPlace:
				if p.ID == place.ID {
					return 0, false
				}
				continue
			case ir.LocalPlace:
				if p.ID != place.ID || p.Offset != place.Offset {
					continue
				}
				expr = st.Value
			default:
				continue
			}
			break
		}
	}
}

func (l *lowerer) memoryCall(n *ast.CallExpr, recipe catalog.Recipe, args []lowerValue) lowerValue {
	storage, offset := recipe.Storage, recipe.Offset
	if selector, ok := n.Fun.(*ast.SelectorExpr); ok {
		if receiver := facadeReceiverName(selector.X); receiver != "" {
			switch receiver {
			case "SafeArea":
				switch l.mode {
				case mode.ModePlay, mode.ModeWatch:
					offset = 5
				case mode.ModePreview:
					offset = 2
				case mode.ModeTutorial:
					offset = 3
				}
			case "TutorialData":
				storage = "TutorialData"
			case "SkinTransform":
				storage = "SkinTransform"
			case "ParticleTransform":
				storage = "ParticleTransform"
			}
		}
	}
	index := ir.Expr(ir.Const{})
	if recipe.IndexArg >= 0 {
		if recipe.IndexArg >= len(args) || len(args[recipe.IndexArg].slots) != 1 {
			l.errorAt(n, "memory recipe requires a scalar index argument")
			return zeroValue(l.typeOf(n))
		}
		index = args[recipe.IndexArg].slots[0]
		if storage == "LevelBucket" {
			if id, ok := l.knownHandle(index); ok && id == -1 && !args[recipe.IndexArg].poisoned {
				l.errorAt(n, "cannot use an unassigned Bucket; select a bucket from a BucketsResource before accessing its window")
				return l.placeholderValue(l.typeOf(n), n)
			}
		}
		if recipe.JudgmentIndex {
			if judgment, ok := index.(ir.Const); ok {
				if judgment.Value < 1 || judgment.Value > 3 || judgment.Value != math.Trunc(judgment.Value) {
					l.errorAt(n, "judgment must be JudgmentPerfect, JudgmentGreat or JudgmentGood, got %v", judgment.Value)
					return zeroValue(l.typeOf(n))
				}
				index = ir.Const{Value: judgment.Value - 1}
			} else {
				index = l.pure(resource.RuntimeFunctionSubtract, n, index, ir.Const{Value: 1})
			}
		}
	}
	if recipe.Write {
		valueArg := recipe.IndexArg + 1
		if valueArg < 0 {
			valueArg = 0
		}
		if valueArg >= len(args) {
			l.errorAt(n, "memory write recipe requires a value argument")
			return lowerValue{}
		}
		value := args[valueArg]
		places := make([]ir.Place, len(value.slots))
		for i := range places {
			places[i] = l.memory(storage, index, recipe.Stride, memorySlotOffset(storage, offset, i), true, true, n)
		}
		if err := l.builder.Store(places, ir.Value{Type: irTypeOf(value.type_), Slots: value.slots}, sourcePos(l.pkg, n.Pos())); err != nil {
			l.errorAt(n, "%v", err)
		}
		return lowerValue{}
	}
	t := l.typeOf(n)
	result := l.zeroRuntimeValue(t)
	result.places = make([]ir.Place, len(result.slots))
	for i := range result.slots {
		place := l.memory(storage, index, recipe.Stride, memorySlotOffset(storage, offset, i), true, false, n)
		result.places[i] = place
		result.slots[i] = ir.Load{Place: place}
	}
	return result
}

func memorySlotOffset(storage string, base, slot int) int {
	if storage == "SkinTransform" || storage == "ParticleTransform" {
		offsets := [...]int{0, 1, 3, 4, 5, 7, 12, 13, 15}
		if slot < len(offsets) {
			return base + offsets[slot]
		}
	}
	return base + slot
}

func containerTypes(t types.Type) (kind string, key, element types.Type, ok bool) {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return "", nil, nil, false
	}
	id := typeID(named)
	args := named.TypeArgs()
	switch id {
	case rootID("VarArray"), rootID("ArraySet"):
		if args.Len() == 1 {
			return named.Obj().Name(), nil, args.At(0), true
		}
	case rootID("ArrayMap"):
		if args.Len() == 2 {
			return named.Obj().Name(), args.At(0), args.At(1), true
		}
	}
	return "", nil, nil, false
}

func isContainerType(t types.Type) bool {
	_, _, _, ok := containerTypes(t)
	return ok
}

func (l *lowerer) isCompileTimeOnlyValueType(t types.Type) bool {
	named, ok := namedType(t)
	if !ok {
		return false
	}
	id := typeID(named)
	switch id {
	case rootID("Configuration"), rootID("UIConfig"), rootID("ROMValues"), rootID("LevelFile"), rootID("StreamResource"),
		rootID("LevelMemoryResource"), rootID("LevelDataResource"),
		rootID("Stream"), rootID("StreamData"), rootID("SliderOptionConfig"), rootID("ToggleOptionConfig"), rootID("SelectOptionConfig"),
		rootID("SkinResource"), rootID("EffectResource"), rootID("ParticleResource"), rootID("BucketsResource"), rootID("InstructionResource"), rootID("InstructionIconResource"),
		rootID("AnyArchetype"):
		return true
	}
	for _, candidate := range []string{"Archetype", "CallbackOrders", "GlobalCallbacks"} {
		if id == markerID(l.mode, candidate) {
			return true
		}
	}
	return false
}

func sameContainerBacking(a, b lowerValue) bool {
	if a.container == nil || b.container == nil {
		return false
	}
	if a.container.kind != b.container.kind || a.container.capacity != b.container.capacity || a.container.stride != b.container.stride {
		return false
	}
	if a.container.dataLocal != nil || b.container.dataLocal != nil {
		if a.container.dataLocal == nil || b.container.dataLocal == nil || a.container.dataLocal.ID != b.container.dataLocal.ID {
			return false
		}
	}
	if len(a.places) == 0 || len(b.places) == 0 {
		return false
	}
	if a.container.dataLocal == nil {
		return a.container.memoryStorage == b.container.memoryStorage && a.container.memoryBase == b.container.memoryBase &&
			reflect.DeepEqual(a.container.memoryBaseExpr, b.container.memoryBaseExpr) && reflect.DeepEqual(a.container.memoryEntity, b.container.memoryEntity) &&
			samePlaces(a.places, b.places)
	}
	ap, aok := a.places[0].(ir.LocalPlace)
	bp, bok := b.places[0].(ir.LocalPlace)
	return aok && bok && ap.ID == bp.ID && ap.Offset == bp.Offset
}

func isContainerValue(value lowerValue) bool {
	return value.container != nil || value.containerVariant != nil
}

func directContainerAlternative(value lowerValue) lowerValue {
	value.containerVariant = nil
	return value
}

func (l *lowerer) newContainerCell(name string, containerType types.Type, node ast.Node) lowerValue {
	variant := newFiniteVariant[lowerValue](l, name+".container", node)
	return lowerValue{type_: containerType, containerVariant: &variant}
}

func (l *lowerer) copyContainerValue(name string, source lowerValue, node ast.Node) lowerValue {
	destination := l.newContainerCell(name, source.type_, node)
	if source.container == nil {
		return l.mergeContainerValue(destination, source, node)
	}
	alternative := directContainerAlternative(source)
	index, ok := destination.containerVariant.include(l, alternative, sameContainerBacking)
	if !ok {
		l.errorAt(node, "finite container variant exceeds 256 alternatives")
		return destination
	}
	l.store(destination.containerVariant.tag, scalarValue(ir.Const{Value: float64(index)}, types.Typ[types.Int]), node)
	result := source
	result.containerVariant = destination.containerVariant
	return result
}

func (l *lowerer) mergeContainerValue(destination, source lowerValue, node ast.Node) lowerValue {
	if source.poisoned || (source.containerVariant != nil && source.containerVariant.poisoned) {
		if destination.containerVariant == nil {
			cell := l.newContainerCell("container.variant", destination.type_, node)
			destination.containerVariant = cell.containerVariant
		}
		destination.containerVariant.poisoned = true
		destination.poisoned = true
		return destination
	}
	if !isContainerValue(source) {
		l.errorAt(node, "%s", scopeContainerClearError())
		return destination
	}
	if destination.containerVariant == nil {
		cell := l.newContainerCell("container.variant", destination.type_, node)
		destination.containerVariant = cell.containerVariant
		if destination.container != nil {
			index, ok := destination.containerVariant.include(l, directContainerAlternative(destination), sameContainerBacking)
			if !ok {
				l.errorAt(node, "finite container variant exceeds 256 alternatives")
				return destination
			}
			l.store(destination.containerVariant.tag, scalarValue(ir.Const{Value: float64(index)}, types.Typ[types.Int]), node)
		}
	}
	variant := destination.containerVariant
	destination.container = nil
	destination.slots = nil
	destination.places = nil
	addAlternative := func(value lowerValue) int {
		value = l.adoptContainer(variant, directContainerAlternative(value), node)
		index, ok := variant.include(l, value, sameContainerBacking)
		if !ok {
			l.errorAt(node, "finite container variant exceeds 256 alternatives")
			return -1
		}
		return index
	}
	if source.container != nil {
		index := addAlternative(source)
		if index >= 0 {
			l.store(variant.tag, scalarValue(ir.Const{Value: float64(index)}, types.Typ[types.Int]), node)
		}
		return destination
	}
	if source.containerVariant == nil || len(source.containerVariant.tag.slots) != 1 {
		l.errorAt(node, "finite container source has no runtime tag")
		return destination
	}
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(source.containerVariant.targets(l, node)))
	cases := make([]ir.SwitchCase, len(blocks))
	for index := range blocks {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(source.containerVariant.tag.slots[0], cases, invalid)
	for index, alternative := range source.containerVariant.alternatives {
		l.setCurrent(blocks[index])
		mapped := addAlternative(alternative)
		if mapped >= 0 {
			l.store(variant.tag, scalarValue(ir.Const{Value: float64(mapped)}, types.Typ[types.Int]), node)
		}
		l.jump(merge)
	}
	l.setCurrent(invalid)
	l.store(variant.tag, scalarValue(ir.Const{Value: -1}, types.Typ[types.Int]), node)
	l.jump(merge)
	l.setCurrent(merge)
	return destination
}

func (l *lowerer) dispatchContainerValue(call *ast.CallExpr, receiver lowerValue, invoke func(lowerValue) lowerValue) lowerValue {
	if receiver.container != nil {
		return invoke(receiver)
	}
	variant := receiver.containerVariant
	if receiver.poisoned || (variant != nil && variant.poisoned) {
		return l.placeholderValue(l.typeOf(call), call)
	}
	if variant == nil || len(variant.tag.slots) != 1 || len(variant.targets(l, call)) == 0 {
		l.errorAt(call, "finite container variant has no alternatives")
		return zeroValue(l.typeOf(call))
	}
	resultType := l.typeOf(call)
	if isFunctionType(resultType) {
		alternatives := make([]*staticCallable, len(variant.alternatives))
		for index, alternative := range variant.alternatives {
			value := invoke(alternative)
			if value.callable == nil {
				l.errorAt(call, "container iterator alternative %d is not callable", index)
				continue
			}
			alternatives[index] = value.callable
		}
		frozenTag := l.materialize("container.iterator.tag", variant.tag, call)
		callable := indexedCallableVariant(l, alternatives, frozenTag, call)
		callable.frozenTag = true
		return lowerValue{type_: resultType, callable: callable}
	}
	var result lowerValue
	if resultType != nil && l.runtimeTypeOf(resultType).Slots != 0 {
		result = l.allocZeroed("container.variant.result", resultType, call)
		if binding, ok := l.entityBinding(resultType); ok {
			result.entity = &entityReferenceValue{binding: binding}
		}
	}
	merge, invalid := l.newBlock(), l.newBlock()
	blocks := make([]*ir.Block, len(variant.alternatives))
	cases := make([]ir.SwitchCase, len(blocks))
	for index := range blocks {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(variant.tag.slots[0], cases, invalid)
	for index, alternative := range variant.alternatives {
		l.setCurrent(blocks[index])
		value := invoke(alternative)
		if len(result.places) != 0 {
			l.store(result, value, call)
		}
		l.jump(merge)
	}
	l.setCurrent(invalid)
	l.terminateRuntime(call, "use of a container without a value")
	l.setCurrent(merge)
	return result
}

// elementHasDescriptor reports whether a container key or element of type t has
// a pointer, interface, container, or function. Container slots cannot hold these.
// Views from EntityRef.Get are entity indexes, so they are fine.
func (l *lowerer) elementHasDescriptor(t types.Type) bool {
	return t != nil && (l.containsAggregateDescriptor(types.NewArray(t, 1)) || containsType(t, isFunctionType))
}

// holdsDescriptors reports whether the constructor of c has reported its key or
// element type. Calls of its methods then add no errors.
func (l *lowerer) holdsDescriptors(c *containerValue) bool {
	return l.elementHasDescriptor(c.key) || l.elementHasDescriptor(c.element)
}

func (l *lowerer) containerCall(n *ast.CallExpr, operation string, args []lowerValue) lowerValue {
	if strings.HasSuffix(operation, ".new") {
		if len(args) != 1 || len(args[0].slots) != 1 {
			l.errorAt(n, "container constructor requires one constant capacity")
			return lowerValue{}
		}
		capacityValue, constantCapacity := args[0].slots[0].(ir.Const)
		capacity := int(capacityValue.Value)
		if !constantCapacity || capacity <= 0 || float64(capacity) != capacityValue.Value {
			l.errorAt(n.Args[0], "container capacity must be a positive integer constant")
			return lowerValue{}
		}
		resultType := l.typeOf(n)
		kind, key, element, ok := containerTypes(resultType)
		if !ok {
			l.errorAt(n, "invalid container result type %s", resultType)
			return lowerValue{}
		}
		for _, held := range []types.Type{key, element} {
			if l.elementHasDescriptor(held) {
				l.errorAt(n, "%s", scopeContainerElementDescriptorError(l.pkg.Types, held))
			}
		}
		keySize := 0
		if key != nil {
			keySize = irTypeOf(key).Slots
		}
		if key != nil {
			keySize = l.runtimeTypeOf(types.NewArray(key, 1)).Slots
		}
		stride := keySize + l.runtimeTypeOf(types.NewArray(element, 1)).Slots
		size := l.allocZeroed("container.size", types.Typ[types.Int], n)
		backingType := ir.Type{Name: resultType.String() + ".backing", Slots: capacity * stride}
		backing := l.builder.NewLocal("container.data", backingType)
		result := lowerValue{type_: resultType, slots: append(append([]ir.Expr{}, size.slots...), backing.Slots...), places: append(append([]ir.Place{}, size.places...), ir.Places(backing)...)}
		var dataLocal *ir.LocalPlace
		if places := ir.Places(backing); len(places) != 0 {
			first, _ := places[0].(ir.LocalPlace)
			dataLocal = &first
		}
		result.container = &containerValue{kind: kind, capacity: capacity, stride: stride, keySize: keySize, element: element, key: key, dataLocal: dataLocal}
		return result
	}
	for i := 1; i < len(args); i++ {
		if args[i].isCurrentEntity {
			l.reportCurrentEntityError(n)
			return l.placeholderValue(l.typeOf(n), n)
		}
	}
	if len(args) != 0 && args[0].container == nil && args[0].containerVariant != nil {
		receiver := args[0]
		if made := receiver.containerVariant.alternatives; len(made) != 0 && l.holdsDescriptors(made[0].container) {
			return l.placeholderValue(l.typeOf(n), n)
		}
		return l.dispatchContainerValue(n, receiver, func(alternative lowerValue) lowerValue {
			direct := append([]lowerValue(nil), args...)
			direct[0] = alternative
			return l.containerCall(n, operation, direct)
		})
	}
	if len(args) == 0 || args[0].container == nil {
		l.errorAt(n, "container method receiver has no backing layout")
		return lowerValue{}
	}
	receiver, c := args[0], args[0].container
	if l.holdsDescriptors(c) {
		return l.placeholderValue(l.typeOf(n), n)
	}
	size := receiver.slots[0]
	scalar := func(expr ir.Expr, t types.Type) lowerValue { return lowerValue{type_: t, slots: []ir.Expr{expr}} }
	indexInRange := func(index ir.Expr, allowEnd bool) ir.Expr {
		upper := resource.RuntimeFunctionLess
		if allowEnd {
			upper = resource.RuntimeFunctionLessOr
		}
		return l.pure(resource.RuntimeFunctionAnd, n,
			l.pure(resource.RuntimeFunctionGreaterOr, n, index, ir.Const{}),
			l.pure(upper, n, index, size))
	}
	hasCapacity := func() ir.Expr {
		return l.pure(resource.RuntimeFunctionLess, n, size, ir.Const{Value: float64(c.capacity)})
	}
	indexValue := func(index ir.Expr, offset, count int, t types.Type) lowerValue {
		return l.containerElement(n, c, index, offset, count, t)
	}
	swap := func(left, right ir.Expr) {
		leftValue := l.materialize("container.swap", indexValue(left, 0, c.stride, c.element), n)
		rightValue := l.materialize("container.swap", indexValue(right, 0, c.stride, c.element), n)
		l.store(indexValue(left, 0, c.stride, c.element), rightValue, n)
		l.store(indexValue(right, 0, c.stride, c.element), leftValue, n)
	}
	switch operation {
	case "varArray.len", "arrayMap.len", "arraySet.len":
		return scalar(size, l.typeOf(n))
	case "varArray.capacity", "arrayMap.capacity", "arraySet.capacity":
		return scalar(ir.Const{Value: float64(c.capacity)}, l.typeOf(n))
	case "varArray.isFull", "arrayMap.isFull", "arraySet.isFull":
		return scalar(l.pure(resource.RuntimeFunctionEqual, n, size, ir.Const{Value: float64(c.capacity)}), l.typeOf(n))
	case "varArray.get", "varArray.getUnchecked":
		if len(args) == 2 {
			if operation == "varArray.get" {
				l.guard(n, indexInRange(args[1].slots[0], false))
			}
			return indexValue(args[1].slots[0], 0, c.stride, c.element)
		}
	case "varArray.set", "varArray.setUnchecked":
		if len(args) == 3 {
			if operation == "varArray.set" {
				l.guard(n, indexInRange(args[1].slots[0], false))
			}
			l.store(indexValue(args[1].slots[0], 0, c.stride, c.element), args[2], n)
			return lowerValue{}
		}
	case "varArray.append", "varArray.appendUnchecked":
		if len(args) == 2 {
			if operation == "varArray.append" {
				l.guard(n, hasCapacity())
			}
			l.store(indexValue(size, 0, c.stride, c.element), args[1], n)
			l.store(lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{size}, places: receiver.places[:1]}, scalar(l.pure(resource.RuntimeFunctionAdd, n, size, ir.Const{Value: 1}), types.Typ[types.Int]), n)
			return lowerValue{}
		}
	case "varArray.pop":
		l.guard(n, l.pure(resource.RuntimeFunctionGreater, n, size, ir.Const{}))
		newSize := l.pure(resource.RuntimeFunctionSubtract, n, size, ir.Const{Value: 1})
		result := l.materialize("container.popped", indexValue(newSize, 0, c.stride, c.element), n)
		l.store(lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{size}, places: receiver.places[:1]}, scalar(newSize, types.Typ[types.Int]), n)
		return result
	case "varArray.removeAt":
		if len(args) == 2 {
			l.guard(n, indexInRange(args[1].slots[0], false))
			result := l.materialize("container.removed", indexValue(args[1].slots[0], 0, c.stride, c.element), n)
			l.containerRemoveAt(n, receiver, args[1])
			return result
		}
	case "varArray.remove":
		if len(args) == 2 {
			index, found := l.containerFind(n, receiver, args[1], 0, c.stride)
			remove, done := l.newBlock(), l.newBlock()
			_ = l.builder.Branch(found.slots[0], remove, done)
			l.setCurrent(remove)
			l.containerRemoveAt(n, receiver, index)
			l.jump(done)
			l.setCurrent(done)
			return found
		}
	case "varArray.index":
		if len(args) == 2 {
			index, found := l.containerFind(n, receiver, args[1], 0, c.stride)
			return scalar(l.pure(resource.RuntimeFunctionIf, n, found.slots[0], index.slots[0], ir.Const{Value: -1}), types.Typ[types.Int])
		}
	case "varArray.lastIndex":
		if len(args) == 2 {
			index := l.allocZeroed("container.find.last.index", types.Typ[types.Int], n)
			result := l.alloc("container.find.last.result", types.Typ[types.Int])
			l.store(result, scalar(ir.Const{Value: -1}, types.Typ[types.Int]), n)
			header, body, match, next, exit := l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock()
			l.jump(header)
			l.setCurrent(header)
			_ = l.builder.Branch(l.pure(resource.RuntimeFunctionLess, n, index.slots[0], size), body, exit)
			l.setCurrent(body)
			candidate := indexValue(index.slots[0], 0, c.stride, c.element)
			equal := l.slotsEqual(ir.Const{Value: 1}, candidate.slots, args[1].slots, c.element, n)
			_ = l.builder.Branch(equal, match, next)
			l.setCurrent(match)
			l.store(result, index, n)
			l.jump(next)
			l.setCurrent(next)
			l.store(index, scalar(l.pure(resource.RuntimeFunctionAdd, n, index.slots[0], ir.Const{Value: 1}), types.Typ[types.Int]), n)
			l.jump(header)
			l.setCurrent(exit)
			return result
		}
	case "varArray.count":
		if len(args) == 2 {
			index := l.allocZeroed("container.count.index", types.Typ[types.Int], n)
			count := l.allocZeroed("container.count.value", types.Typ[types.Int], n)
			header, body, match, next, exit := l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock()
			l.jump(header)
			l.setCurrent(header)
			_ = l.builder.Branch(l.pure(resource.RuntimeFunctionLess, n, index.slots[0], size), body, exit)
			l.setCurrent(body)
			candidate := indexValue(index.slots[0], 0, c.stride, c.element)
			equal := l.slotsEqual(ir.Const{Value: 1}, candidate.slots, args[1].slots, c.element, n)
			_ = l.builder.Branch(equal, match, next)
			l.setCurrent(match)
			l.store(count, scalar(l.pure(resource.RuntimeFunctionAdd, n, count.slots[0], ir.Const{Value: 1}), types.Typ[types.Int]), n)
			l.jump(next)
			l.setCurrent(next)
			l.store(index, scalar(l.pure(resource.RuntimeFunctionAdd, n, index.slots[0], ir.Const{Value: 1}), types.Typ[types.Int]), n)
			l.jump(header)
			l.setCurrent(exit)
			return count
		}
	case "varArray.swap", "varArray.swapUnchecked":
		if len(args) == 3 {
			if operation == "varArray.swap" {
				l.guard(n, indexInRange(args[1].slots[0], false))
				l.guard(n, indexInRange(args[2].slots[0], false))
			}
			swap(args[1].slots[0], args[2].slots[0])
			return lowerValue{}
		}
	case "varArray.reverse", "varArray.shuffle":
		index := l.allocZeroed("container.reorder.index", types.Typ[types.Int], n)
		header, body, exit := l.newBlock(), l.newBlock(), l.newBlock()
		l.jump(header)
		l.setCurrent(header)
		limit := l.pure(resource.RuntimeFunctionDivide, n, size, ir.Const{Value: 2})
		if operation == "varArray.shuffle" {
			limit = size
		}
		_ = l.builder.Branch(l.pure(resource.RuntimeFunctionLess, n, index.slots[0], limit), body, exit)
		l.setCurrent(body)
		other := l.pure(resource.RuntimeFunctionSubtract, n, l.pure(resource.RuntimeFunctionSubtract, n, size, ir.Const{Value: 1}), index.slots[0])
		if operation == "varArray.shuffle" {
			other = l.builder.RuntimeCall(resource.RuntimeFunctionRandomInteger, []ir.Expr{index.slots[0], size}, irTypeOf(types.Typ[types.Int]), false, sourcePos(l.pkg, n.Pos()))
		}
		swap(index.slots[0], other)
		l.store(index, scalar(l.pure(resource.RuntimeFunctionAdd, n, index.slots[0], ir.Const{Value: 1}), types.Typ[types.Int]), n)
		l.jump(header)
		l.setCurrent(exit)
		return lowerValue{}
	case "varArray.values":
		return lowerValue{type_: l.typeOf(n), callable: &staticCallable{iterator: &containerIterator{receiver: receiver, offsets: []int{0}, types: []types.Type{c.element}}}}
	case "varArray.valuesReversed":
		return lowerValue{type_: l.typeOf(n), callable: &staticCallable{iterator: &containerIterator{receiver: receiver, offsets: []int{0}, types: []types.Type{c.element}, desc: true}}}
	case "varArray.items":
		return lowerValue{type_: l.typeOf(n), callable: &staticCallable{iterator: &containerIterator{receiver: receiver, offsets: []int{0}, types: []types.Type{c.element}, index: true}}}
	case "arrayMap.keys":
		return lowerValue{type_: l.typeOf(n), callable: &staticCallable{iterator: &containerIterator{receiver: receiver, offsets: []int{0}, types: []types.Type{c.key}}}}
	case "arrayMap.values":
		return lowerValue{type_: l.typeOf(n), callable: &staticCallable{iterator: &containerIterator{receiver: receiver, offsets: []int{c.keySize}, types: []types.Type{c.element}}}}
	case "arrayMap.items":
		return lowerValue{type_: l.typeOf(n), callable: &staticCallable{iterator: &containerIterator{receiver: receiver, offsets: []int{0, c.keySize}, types: []types.Type{c.key, c.element}}}}
	case "arraySet.values":
		return lowerValue{type_: l.typeOf(n), callable: &staticCallable{iterator: &containerIterator{receiver: receiver, offsets: []int{0}, types: []types.Type{c.element}}}}
	case "varArray.clear", "arrayMap.clear", "arraySet.clear":
		l.store(lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{size}, places: receiver.places[:1]}, scalar(ir.Const{}, types.Typ[types.Int]), n)
		return lowerValue{}
	case "varArray.contains", "arraySet.contains":
		if len(args) == 2 {
			_, found := l.containerFind(n, receiver, args[1], 0, c.stride)
			return found
		}
	case "arrayMap.contains":
		if len(args) == 2 {
			_, found := l.containerFind(n, receiver, args[1], 0, c.keySize)
			return found
		}
	case "arrayMap.get":
		if len(args) == 2 {
			index, found := l.containerFind(n, receiver, args[1], 0, c.keySize)
			l.guard(n, found.slots[0])
			return indexValue(index.slots[0], c.keySize, c.stride-c.keySize, c.element)
		}
	case "arrayMap.getOK", "arrayMap.pop":
		if len(args) == 2 {
			index, found := l.containerFind(n, receiver, args[1], 0, c.keySize)
			result := l.allocZeroed("map.lookup", l.typeOf(n), n)
			present, done := l.newBlock(), l.newBlock()
			_ = l.builder.Branch(found.slots[0], present, done)
			l.setCurrent(present)
			value := l.materialize("map.value", indexValue(index.slots[0], c.keySize, c.stride-c.keySize, c.element), n)
			combined := lowerValue{type_: result.type_, slots: append(append([]ir.Expr(nil), value.slots...), ir.Const{Value: 1})}
			l.store(result, combined, n)
			if operation == "arrayMap.pop" {
				l.containerRemoveAt(n, receiver, index)
			}
			l.jump(done)
			l.setCurrent(done)
			return result
		}
	case "arrayMap.set":
		if len(args) == 3 {
			index, found := l.containerFind(n, receiver, args[1], 0, c.keySize)
			existing, newEntry, merge := l.newBlock(), l.newBlock(), l.newBlock()
			_ = l.builder.Branch(found.slots[0], existing, newEntry)
			l.setCurrent(existing)
			l.store(indexValue(index.slots[0], c.keySize, c.stride-c.keySize, c.element), args[2], n)
			l.jump(merge)
			l.setCurrent(newEntry)
			l.guard(n, hasCapacity())
			l.store(indexValue(size, 0, c.keySize, c.key), args[1], n)
			l.store(indexValue(size, c.keySize, c.stride-c.keySize, c.element), args[2], n)
			l.store(lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{size}, places: receiver.places[:1]}, scalar(l.pure(resource.RuntimeFunctionAdd, n, size, ir.Const{Value: 1}), types.Typ[types.Int]), n)
			l.jump(merge)
			l.setCurrent(merge)
			return lowerValue{}
		}
	case "arraySet.add":
		if len(args) == 2 {
			_, found := l.containerFind(n, receiver, args[1], 0, c.stride)
			result := l.alloc("set.added", types.Typ[types.Bool])
			exists, add, merge := l.newBlock(), l.newBlock(), l.newBlock()
			_ = l.builder.Branch(found.slots[0], exists, add)
			l.setCurrent(exists)
			l.store(result, scalar(ir.Const{}, types.Typ[types.Bool]), n)
			l.jump(merge)
			l.setCurrent(add)
			l.guard(n, hasCapacity())
			l.store(indexValue(size, 0, c.stride, c.element), args[1], n)
			l.store(lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{size}, places: receiver.places[:1]}, scalar(l.pure(resource.RuntimeFunctionAdd, n, size, ir.Const{Value: 1}), types.Typ[types.Int]), n)
			l.store(result, scalar(ir.Const{Value: 1}, types.Typ[types.Bool]), n)
			l.jump(merge)
			l.setCurrent(merge)
			return result
		}
	case "varArray.insert":
		if len(args) == 3 {
			l.guard(n, l.pure(resource.RuntimeFunctionAnd, n, indexInRange(args[1].slots[0], true), hasCapacity()))
			l.containerInsert(n, receiver, args[1], args[2])
			return lowerValue{}
		}
	case "arraySet.remove":
		if len(args) == 2 {
			index, found := l.containerFind(n, receiver, args[1], 0, c.stride)
			result := l.alloc("set.removed", types.Typ[types.Bool])
			remove, missing, merge := l.newBlock(), l.newBlock(), l.newBlock()
			_ = l.builder.Branch(found.slots[0], remove, missing)
			l.setCurrent(remove)
			l.containerRemoveAt(n, receiver, index)
			l.store(result, scalar(ir.Const{Value: 1}, types.Typ[types.Bool]), n)
			l.jump(merge)
			l.setCurrent(missing)
			l.store(result, scalar(ir.Const{}, types.Typ[types.Bool]), n)
			l.jump(merge)
			l.setCurrent(merge)
			return result
		}
	case "arrayMap.delete":
		if len(args) == 2 {
			index, found := l.containerFind(n, receiver, args[1], 0, c.keySize)
			result := l.alloc("map.deleted", types.Typ[types.Bool])
			remove, missing, merge := l.newBlock(), l.newBlock(), l.newBlock()
			_ = l.builder.Branch(found.slots[0], remove, missing)
			l.setCurrent(remove)
			l.containerRemoveAt(n, receiver, index)
			l.store(result, scalar(ir.Const{Value: 1}, types.Typ[types.Bool]), n)
			l.jump(merge)
			l.setCurrent(missing)
			l.store(result, scalar(ir.Const{}, types.Typ[types.Bool]), n)
			l.jump(merge)
			l.setCurrent(merge)
			return result
		}
	}
	l.errorAt(n, "internal catalog inconsistency: container recipe %s has no lowering for receiver %s with %d arguments", operation, c.kind, len(args)-1)
	return zeroValue(l.typeOf(n))
}

func (l *lowerer) sortContainerCall(n *ast.CallExpr, fn *types.Func) lowerValue {
	if len(n.Args) != 1 {
		l.errorAt(n, "VarArray.SortFunc requires one comparator")
		return lowerValue{}
	}
	selector, ok := n.Fun.(*ast.SelectorExpr)
	if !ok {
		l.errorAt(n, "VarArray.SortFunc requires a method receiver")
		return lowerValue{}
	}
	receiver := l.callReceiver(selector, fn)
	comparator, ok := l.staticCallable(n.Args[0])
	if !ok {
		l.errorAt(n.Args[0], "VarArray.SortFunc comparator must be statically callable")
		return lowerValue{}
	}
	return l.dispatchContainerValue(n, receiver, func(alternative lowerValue) lowerValue {
		return l.settleValue(n, func() lowerValue { return l.sortContainerValue(n, alternative, comparator) })
	})
}

func (l *lowerer) sortContainerValue(n *ast.CallExpr, receiver lowerValue, comparator *staticCallable) lowerValue {
	if receiver.container == nil || receiver.container.kind != "VarArray" {
		l.errorAt(n, "VarArray.SortFunc receiver has no container backing")
		return lowerValue{}
	}
	c := receiver.container
	// The comparator is called with its own signature, not the one of SortFunc.
	comparison := &ast.CallExpr{Fun: n.Args[len(n.Args)-1]}
	if c.capacity > 16 {
		return l.mergeSortContainerValue(n, comparison, receiver, comparator)
	}
	index := l.allocZeroed("container.sort.index", types.Typ[types.Int], n)
	cursor := l.allocZeroed("container.sort.cursor", types.Typ[types.Int], n)
	l.store(index, lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{ir.Const{Value: 1}}}, n)
	outer, loadKey, inner, compare, shift, insert, advance, exit := l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock()
	l.jump(outer)
	l.setCurrent(outer)
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionLess, n, index.slots[0], receiver.slots[0]), loadKey, exit)
	l.setCurrent(loadKey)
	key := l.materialize("sort.key", l.containerElement(n, c, index.slots[0], 0, c.stride, c.element), n)
	l.store(cursor, index, n)
	l.jump(inner)
	l.setCurrent(inner)
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionGreater, n, cursor.slots[0], ir.Const{}), compare, insert)
	l.setCurrent(compare)
	previousIndex := l.pure(resource.RuntimeFunctionSubtract, n, cursor.slots[0], ir.Const{Value: 1})
	previous := l.materialize("sort.previous", l.containerElement(n, c, previousIndex, 0, c.stride, c.element), n)
	less := l.inlineStaticCallable(comparison, comparator, []callArgument{{value: key}, {value: previous}})
	if len(less.slots) != 1 {
		l.errorAt(n, "VarArray.SortFunc comparator must return bool")
		l.jump(exit)
		l.setCurrent(exit)
		return lowerValue{}
	}
	_ = l.builder.Branch(less.slots[0], shift, insert)
	l.setCurrent(shift)
	l.store(l.containerElement(n, c, cursor.slots[0], 0, c.stride, c.element), previous, n)
	l.store(cursor, lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{previousIndex}}, n)
	l.jump(inner)
	l.setCurrent(insert)
	l.store(l.containerElement(n, c, cursor.slots[0], 0, c.stride, c.element), key, n)
	l.jump(advance)
	l.setCurrent(advance)
	l.store(index, lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{l.pure(resource.RuntimeFunctionAdd, n, index.slots[0], ir.Const{Value: 1})}}, n)
	l.jump(outer)
	l.setCurrent(exit)
	return lowerValue{}
}

func (l *lowerer) extremeContainerCall(n *ast.CallExpr, fn *types.Func, operation string) lowerValue {
	if len(n.Args) != 1 {
		l.errorAt(n, "VarArray.%s requires one comparator", operation)
		return zeroValue(l.typeOf(n))
	}
	selector, ok := n.Fun.(*ast.SelectorExpr)
	if !ok {
		l.errorAt(n, "VarArray.%s requires a method receiver", operation)
		return zeroValue(l.typeOf(n))
	}
	receiver := l.callReceiver(selector, fn)
	comparator, ok := l.staticCallable(n.Args[0])
	if !ok {
		l.errorAt(n.Args[0], "VarArray.%s comparator must be statically callable", operation)
		return zeroValue(l.typeOf(n))
	}
	return l.dispatchContainerValue(n, receiver, func(alternative lowerValue) lowerValue {
		return l.settleValue(n, func() lowerValue { return l.extremeContainerValue(n, alternative, comparator, operation) })
	})
}

func (l *lowerer) extremeContainerValue(n *ast.CallExpr, receiver lowerValue, comparator *staticCallable, operation string) lowerValue {
	if receiver.container == nil || receiver.container.kind != "VarArray" {
		l.errorAt(n, "VarArray.%s receiver has no container backing", operation)
		return zeroValue(l.typeOf(n))
	}
	wantsIndex := strings.HasPrefix(operation, "Index")
	wantsMax := strings.Contains(operation, "Max")
	if !wantsIndex {
		l.guardWith(n, l.pure(resource.RuntimeFunctionGreater, n, receiver.slots[0], ir.Const{}), "VarArray."+operation+" requires a non-empty array", true)
	}
	best := l.alloc("container.extreme.best", types.Typ[types.Int])
	cursor := l.alloc("container.extreme.index", types.Typ[types.Int])
	l.store(best, lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{ir.Const{Value: -1}}}, n)
	l.store(cursor, lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{ir.Const{}}}, n)
	header, seed, update, advance, exit := l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock()
	l.jump(header)
	l.setCurrent(header)
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionLess, n, cursor.slots[0], receiver.slots[0]), seed, exit)
	l.setCurrent(seed)
	missing := l.pure(resource.RuntimeFunctionLess, n, best.slots[0], ir.Const{})
	haveBest, evaluate := l.newBlock(), l.newBlock()
	_ = l.builder.Branch(missing, update, haveBest)
	l.setCurrent(haveBest)
	l.jump(evaluate)
	l.setCurrent(evaluate)
	candidate := l.materialize("extreme.candidate", l.containerElement(n, receiver.container, cursor.slots[0], 0, receiver.container.stride, receiver.container.element), n)
	current := l.materialize("extreme.current", l.containerElement(n, receiver.container, best.slots[0], 0, receiver.container.stride, receiver.container.element), n)
	arguments := []callArgument{{value: candidate}, {value: current}}
	if wantsMax {
		arguments[0], arguments[1] = arguments[1], arguments[0]
	}
	typedComparator := *comparator
	typedComparator.resultType = types.Typ[types.Bool]
	less := l.inlineStaticCallable(n, &typedComparator, arguments)
	if len(less.slots) != 1 {
		l.errorAt(n, "VarArray.%s comparator must return bool", operation)
		l.jump(exit)
		l.setCurrent(exit)
		return zeroValue(l.typeOf(n))
	}
	_ = l.builder.Branch(less.slots[0], update, advance)
	l.setCurrent(update)
	l.store(best, cursor, n)
	l.jump(advance)
	l.setCurrent(advance)
	l.store(cursor, lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{l.pure(resource.RuntimeFunctionAdd, n, cursor.slots[0], ir.Const{Value: 1})}}, n)
	l.jump(header)
	l.setCurrent(exit)
	if wantsIndex {
		return best
	}
	return l.containerElement(n, receiver.container, best.slots[0], 0, receiver.container.stride, receiver.container.element)
}

func (l *lowerer) sortLinkedEntitiesCall(n *ast.CallExpr, doubly bool) lowerValue {
	expected := 4
	if doubly {
		expected = 5
	}
	if len(n.Args) != expected {
		l.errorAt(n, "linked entity sort requires %d arguments", expected)
		return zeroValue(l.typeOf(n))
	}
	head := l.materialize("linked.head", l.expr(n.Args[0]), n.Args[0])
	if len(head.slots) != 1 {
		l.errorAt(n.Args[0], "linked entity sort head must be a one-slot EntityRef")
		return zeroValue(l.typeOf(n))
	}
	named, ok := namedType(head.type_)
	if !ok || typeID(named) != rootID("EntityRef") || named.TypeArgs().Len() != 1 {
		l.errorAt(n.Args[0], "linked entity sort head must be EntityRef[T]")
		return zeroValue(l.typeOf(n))
	}
	element := named.TypeArgs().At(0)
	binding, exists := l.archetype(element)
	if !exists {
		l.errorAt(n.Args[0], "linked entity sort target %s is not an archetype declared in %s mode", element, l.mode)
		return zeroValue(l.typeOf(n))
	}
	callables := make([]*staticCallable, expected-1)
	for index := 1; index < expected; index++ {
		callable, callableOK := l.staticCallable(n.Args[index])
		if !callableOK {
			l.errorAt(n.Args[index], "linked entity sort accessor must be statically callable")
			return zeroValue(l.typeOf(n))
		}
		callables[index-1] = callable
	}
	less, next, setNext := callables[0], callables[1], callables[2]
	var setPrevious *staticCallable
	if doubly {
		setPrevious = callables[3]
	}
	refType := head.type_
	ref := func(expression ir.Expr) lowerValue { return lowerValue{type_: refType, slots: []ir.Expr{expression}} }
	view := func(reference lowerValue) lowerValue {
		return lowerValue{type_: types.NewPointer(element), slots: []ir.Expr{reference.slots[0]}, entity: &entityReferenceValue{binding: binding, origin: &viewOrigin{}}}
	}
	nextOf := func(reference lowerValue) lowerValue {
		value := l.inlineStaticCallable(n, next, []callArgument{{value: view(reference)}})
		if len(value.slots) != 1 {
			l.errorAt(n, "linked entity next accessor must return EntityRef[T]")
			return ref(ir.Const{Value: -1})
		}
		value.type_ = refType
		return value
	}
	setNextOf := func(reference, value lowerValue) {
		l.inlineStaticCallable(n, setNext, []callArgument{{value: view(reference)}, {value: value}})
	}
	lessThan := func(left, right lowerValue) ir.Expr {
		result := l.inlineStaticCallable(n, less, []callArgument{{value: view(left)}, {value: view(right)}})
		if len(result.slots) != 1 {
			l.errorAt(n, "linked entity comparator must return bool")
			return ir.Const{}
		}
		return result.slots[0]
	}
	result := l.alloc("linked.result", refType)
	l.store(result, head, n)
	width := l.alloc("linked.width", types.Typ[types.Int])
	l.store(width, scalarValue(ir.Const{Value: 1}, types.Typ[types.Int]), n)
	pass, passBody, done := l.newBlock(), l.newBlock(), l.newBlock()
	l.jump(pass)
	l.setCurrent(pass)
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionGreaterOr, n, result.slots[0], ir.Const{}), passBody, done)
	l.setCurrent(passBody)
	current := l.alloc("linked.current", refType)
	newHead := l.alloc("linked.newHead", refType)
	tail := l.alloc("linked.tail", refType)
	merges := l.allocZeroed("linked.merges", types.Typ[types.Int], n)
	l.store(current, result, n)
	l.store(newHead, ref(ir.Const{Value: -1}), n)
	l.store(tail, ref(ir.Const{Value: -1}), n)
	outer, splitLeft, splitRight, merge, appendLeft, appendRight, appended, nextRun, finishPass := l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock()
	l.jump(outer)
	l.setCurrent(outer)
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionGreaterOr, n, current.slots[0], ir.Const{}), splitLeft, finishPass)
	l.setCurrent(splitLeft)
	l.store(merges, scalarValue(l.pure(resource.RuntimeFunctionAdd, n, merges.slots[0], ir.Const{Value: 1}), types.Typ[types.Int]), n)
	left := l.alloc("linked.left", refType)
	right := l.alloc("linked.right", refType)
	rest := l.alloc("linked.rest", refType)
	l.store(left, current, n)
	leftTail := l.alloc("linked.leftTail", refType)
	l.store(leftTail, left, n)
	leftCount := l.alloc("linked.leftCount", types.Typ[types.Int])
	l.store(leftCount, scalarValue(ir.Const{Value: 1}, types.Typ[types.Int]), n)
	leftLoop, leftAdvance, leftDone := l.newBlock(), l.newBlock(), l.newBlock()
	l.jump(leftLoop)
	l.setCurrent(leftLoop)
	leftNext := l.materialize("linked.leftNext", nextOf(leftTail), n)
	leftMore := l.pure(resource.RuntimeFunctionAnd, n,
		l.pure(resource.RuntimeFunctionLess, n, leftCount.slots[0], width.slots[0]),
		l.pure(resource.RuntimeFunctionGreaterOr, n, leftNext.slots[0], ir.Const{}))
	_ = l.builder.Branch(leftMore, leftAdvance, leftDone)
	l.setCurrent(leftAdvance)
	l.store(leftTail, leftNext, n)
	l.store(leftCount, scalarValue(l.pure(resource.RuntimeFunctionAdd, n, leftCount.slots[0], ir.Const{Value: 1}), types.Typ[types.Int]), n)
	l.jump(leftLoop)
	l.setCurrent(leftDone)
	l.store(right, leftNext, n)
	setNextOf(leftTail, ref(ir.Const{Value: -1}))
	l.jump(splitRight)
	l.setCurrent(splitRight)
	rightTail := l.alloc("linked.rightTail", refType)
	l.store(rightTail, right, n)
	rightCount := l.alloc("linked.rightCount", types.Typ[types.Int])
	l.store(rightCount, scalarValue(ir.Const{Value: 1}, types.Typ[types.Int]), n)
	rightLoop, rightAdvance, rightDone, noRight := l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock()
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionGreaterOr, n, right.slots[0], ir.Const{}), rightLoop, noRight)
	l.setCurrent(rightLoop)
	rightNext := l.materialize("linked.rightNext", nextOf(rightTail), n)
	rightMore := l.pure(resource.RuntimeFunctionAnd, n,
		l.pure(resource.RuntimeFunctionLess, n, rightCount.slots[0], width.slots[0]),
		l.pure(resource.RuntimeFunctionGreaterOr, n, rightNext.slots[0], ir.Const{}))
	_ = l.builder.Branch(rightMore, rightAdvance, rightDone)
	l.setCurrent(rightAdvance)
	l.store(rightTail, rightNext, n)
	l.store(rightCount, scalarValue(l.pure(resource.RuntimeFunctionAdd, n, rightCount.slots[0], ir.Const{Value: 1}), types.Typ[types.Int]), n)
	l.jump(rightLoop)
	l.setCurrent(rightDone)
	l.store(rest, rightNext, n)
	setNextOf(rightTail, ref(ir.Const{Value: -1}))
	l.jump(merge)
	l.setCurrent(noRight)
	l.store(rest, ref(ir.Const{Value: -1}), n)
	l.jump(merge)
	l.setCurrent(merge)
	leftValid := l.pure(resource.RuntimeFunctionGreaterOr, n, left.slots[0], ir.Const{})
	rightValid := l.pure(resource.RuntimeFunctionGreaterOr, n, right.slots[0], ir.Const{})
	chooseRightCheck, chooseLeftCheck := l.newBlock(), l.newBlock()
	_ = l.builder.Branch(leftValid, chooseRightCheck, appendRight)
	l.setCurrent(chooseRightCheck)
	_ = l.builder.Branch(rightValid, chooseLeftCheck, appendLeft)
	l.setCurrent(chooseLeftCheck)
	_ = l.builder.Branch(lessThan(right, left), appendRight, appendLeft)
	l.setCurrent(appendLeft)
	chosen := l.alloc("linked.chosen", refType)
	l.store(chosen, left, n)
	l.store(left, nextOf(left), n)
	l.jump(appended)
	l.setCurrent(appendRight)
	l.store(chosen, right, n)
	l.store(right, nextOf(right), n)
	l.jump(appended)
	l.setCurrent(appended)
	firstAppend, appendTail := l.newBlock(), l.newBlock()
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionLess, n, tail.slots[0], ir.Const{}), firstAppend, appendTail)
	l.setCurrent(firstAppend)
	l.store(newHead, chosen, n)
	l.jump(appendTail)
	l.setCurrent(appendTail)
	setTail, afterTail := l.newBlock(), l.newBlock()
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionGreaterOr, n, tail.slots[0], ir.Const{}), setTail, afterTail)
	l.setCurrent(setTail)
	setNextOf(tail, chosen)
	l.jump(afterTail)
	l.setCurrent(afterTail)
	l.store(tail, chosen, n)
	remaining := l.pure(resource.RuntimeFunctionOr, n,
		l.pure(resource.RuntimeFunctionGreaterOr, n, left.slots[0], ir.Const{}),
		l.pure(resource.RuntimeFunctionGreaterOr, n, right.slots[0], ir.Const{}))
	_ = l.builder.Branch(remaining, merge, nextRun)
	l.setCurrent(nextRun)
	l.store(current, rest, n)
	l.jump(outer)
	l.setCurrent(finishPass)
	setNextDone, afterTerminate := l.newBlock(), l.newBlock()
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionGreaterOr, n, tail.slots[0], ir.Const{}), setNextDone, afterTerminate)
	l.setCurrent(setNextDone)
	setNextOf(tail, ref(ir.Const{Value: -1}))
	l.jump(afterTerminate)
	l.setCurrent(afterTerminate)
	l.store(result, newHead, n)
	morePasses := l.pure(resource.RuntimeFunctionGreater, n, merges.slots[0], ir.Const{Value: 1})
	continuePass := l.newBlock()
	_ = l.builder.Branch(morePasses, continuePass, done)
	l.setCurrent(continuePass)
	l.store(width, scalarValue(l.pure(resource.RuntimeFunctionMultiply, n, width.slots[0], ir.Const{Value: 2}), types.Typ[types.Int]), n)
	l.jump(pass)
	l.setCurrent(done)
	if setPrevious != nil {
		previous := l.alloc("linked.previous", refType)
		cursor := l.alloc("linked.previousCursor", refType)
		l.store(previous, ref(ir.Const{Value: -1}), n)
		l.store(cursor, result, n)
		header, body, exit := l.newBlock(), l.newBlock(), l.newBlock()
		l.jump(header)
		l.setCurrent(header)
		_ = l.builder.Branch(l.pure(resource.RuntimeFunctionGreaterOr, n, cursor.slots[0], ir.Const{}), body, exit)
		l.setCurrent(body)
		following := l.materialize("linked.following", nextOf(cursor), n)
		l.inlineStaticCallable(n, setPrevious, []callArgument{{value: view(cursor)}, {value: previous}})
		l.store(previous, cursor, n)
		l.store(cursor, following, n)
		l.jump(header)
		l.setCurrent(exit)
	}
	return result
}

func (l *lowerer) diagnosticText(n ast.Node, message string) string {
	position := l.pkg.Fset.Position(n.Pos())
	file := canonicalSourceFile(l.pkg, position.Filename)
	text := fmt.Sprintf("%s/%s/%s:%s:%d:%d: %s", l.mode, l.phase, l.builder.Function().Name, file, position.Line, position.Column, message)
	for i := len(l.inlineCalls) - 1; i >= 0; i-- {
		call := l.inlineCalls[i]
		text += fmt.Sprintf("\ninlined from %s:%d:%d (%s)", filepath.ToSlash(call.pos.File), call.pos.Line, call.pos.Column, call.function)
	}
	return text
}

func (l *lowerer) guard(n ast.Node, condition ir.Expr) {
	l.guardWith(n, condition, "runtime check failed", false)
}

func (l *lowerer) terminateRuntime(n ast.Node, message string) {
	l.notifyRuntime(n, message)
	_ = l.builder.MarkUnreachable()
	l.setCurrent(l.newBlock())
}

// panics ends the callback at node, which only panics in Go, and may be behind a
// check that keeps it from running. The result, of type t, is for the code after it.
func (l *lowerer) panics(node ast.Node, message string, t types.Type) lowerValue {
	l.terminateRuntime(node, message)
	value := l.zeroOf(t, node)
	if len(value.places) == 0 && len(value.slots) != 0 && value.entity == nil {
		return l.allocZeroed("unreached", t, node)
	}
	return value
}

// nilInterfaceCall is a method call on an interface that is always nil.
func (l *lowerer) nilInterfaceCall(call *ast.CallExpr) lowerValue {
	const message = "nil interface method call"
	if t := l.typeOf(call); t != nil {
		return l.panics(call, message, t)
	}
	l.terminateRuntime(call, message)
	return lowerValue{}
}

func (l *lowerer) notifyRuntime(n ast.Node, message string) {
	if l.checks == RuntimeChecksNotify {
		log := l.builder.RuntimeCall(resource.RuntimeFunctionDebugLog, []ir.Expr{ir.Const{}}, ir.Type{Name: "void"}, false, sourcePos(l.pkg, n.Pos()))
		log.Diagnostic = l.diagnosticText(n, message)
		pause := l.builder.RuntimeCall(resource.RuntimeFunctionDebugPause, nil, ir.Type{Name: "void"}, false, sourcePos(l.pkg, n.Pos()))
		_ = l.builder.Eval(log)
		_ = l.builder.Eval(pause)
	}
}

func (l *lowerer) guardWith(n ast.Node, condition ir.Expr, message string, required bool) {
	if value, ok := condition.(ir.Const); ok {
		if value.Value != 0 {
			return
		}
		if l.checks != RuntimeChecksNone || required {
			l.terminateRuntime(n, message)
		}
		return
	}
	if l.checks == RuntimeChecksNone && !required {
		return
	}
	valid, invalid := l.newBlock(), l.newBlock()
	_ = l.builder.BranchWithKind(condition, valid, invalid, ir.BranchGuard)
	l.setCurrent(invalid)
	l.terminateRuntime(n, message)
	l.setCurrent(valid)
}

func (l *lowerer) containerSizeValue(receiver lowerValue) lowerValue {
	return lowerValue{type_: types.Typ[types.Int], slots: receiver.slots[:1], places: receiver.places[:1]}
}

func (l *lowerer) containerRemoveAt(n ast.Node, receiver, index lowerValue) {
	c := receiver.container
	cursor := l.alloc("container.remove.index", types.Typ[types.Int])
	l.store(cursor, index, n)
	header, body, exit := l.newBlock(), l.newBlock(), l.newBlock()
	l.jump(header)
	l.setCurrent(header)
	last := l.pure(resource.RuntimeFunctionSubtract, n, receiver.slots[0], ir.Const{Value: 1})
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionLess, n, cursor.slots[0], last), body, exit)
	l.setCurrent(body)
	next := l.pure(resource.RuntimeFunctionAdd, n, cursor.slots[0], ir.Const{Value: 1})
	source := l.containerElement(n, c, next, 0, c.stride, types.Typ[types.Float64])
	target := l.containerElement(n, c, cursor.slots[0], 0, c.stride, types.Typ[types.Float64])
	if err := l.builder.Store(target.places, ir.Value{Type: ir.Type{Name: "container.entry", Slots: c.stride}, Slots: source.slots}, sourcePos(l.pkg, n.Pos())); err != nil {
		l.errorAt(n, "%v", err)
	}
	l.store(cursor, lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{next}}, n)
	l.jump(header)
	l.setCurrent(exit)
	l.store(l.containerSizeValue(receiver), lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{last}}, n)
}

func (l *lowerer) containerInsert(n ast.Node, receiver, index, value lowerValue) {
	c := receiver.container
	cursor := l.alloc("container.insert.index", types.Typ[types.Int])
	l.store(cursor, l.containerSizeValue(receiver), n)
	header, body, exit := l.newBlock(), l.newBlock(), l.newBlock()
	l.jump(header)
	l.setCurrent(header)
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionGreater, n, cursor.slots[0], index.slots[0]), body, exit)
	l.setCurrent(body)
	previous := l.pure(resource.RuntimeFunctionSubtract, n, cursor.slots[0], ir.Const{Value: 1})
	source := l.containerElement(n, c, previous, 0, c.stride, c.element)
	target := l.containerElement(n, c, cursor.slots[0], 0, c.stride, c.element)
	l.store(target, source, n)
	l.store(cursor, lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{previous}}, n)
	l.jump(header)
	l.setCurrent(exit)
	l.store(l.containerElement(n, c, index.slots[0], 0, c.stride, c.element), value, n)
	l.store(l.containerSizeValue(receiver), lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{l.pure(resource.RuntimeFunctionAdd, n, receiver.slots[0], ir.Const{Value: 1})}}, n)
}

func (l *lowerer) containerElement(n ast.Node, c *containerValue, index ir.Expr, offset, count int, t types.Type) lowerValue {
	v := lowerValue{type_: t, slots: make([]ir.Expr, count), places: make([]ir.Place, count)}
	for i := 0; i < count; i++ {
		var p ir.Place
		if c.dataLocal != nil {
			p = l.indexedLocal(*c.dataLocal, index, c.capacity, c.stride, offset+i, n)
		} else if c.memoryEntity != nil {
			combined := l.pure(resource.RuntimeFunctionAdd, n,
				l.pure(resource.RuntimeFunctionMultiply, n, c.memoryEntity, ir.Const{Value: 32}),
				l.pure(resource.RuntimeFunctionMultiply, n, index, ir.Const{Value: float64(c.stride)}))
			p = l.memory(c.memoryStorage, combined, 1, c.memoryBase+offset+i, c.memoryRead, c.memoryWrite, n)
		} else if c.memoryBaseExpr != nil {
			combined := l.pure(resource.RuntimeFunctionAdd, n, c.memoryBaseExpr,
				l.pure(resource.RuntimeFunctionAdd, n,
					l.pure(resource.RuntimeFunctionMultiply, n, index, ir.Const{Value: float64(c.stride)}),
					ir.Const{Value: float64(offset + i)}))
			p = l.memory(c.memoryStorage, combined, 1, 0, c.memoryRead, c.memoryWrite, n)
		} else {
			p = l.memory(c.memoryStorage, index, c.stride, c.memoryBase+offset+i, c.memoryRead, c.memoryWrite, n)
		}
		v.places[i], v.slots[i] = p, ir.Load{Place: p}
	}
	if binding, exists := l.entityBinding(t); exists {
		v.entity = &entityReferenceValue{binding: binding}
	}
	return v
}

func (l *lowerer) containerFind(n ast.Node, receiver, needle lowerValue, offset, count int) (lowerValue, lowerValue) {
	c := receiver.container
	index := l.alloc("container.find.index", types.Typ[types.Int])
	found := l.alloc("container.find.found", types.Typ[types.Bool])
	l.store(index, lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{ir.Const{}}}, n)
	l.store(found, lowerValue{type_: types.Typ[types.Bool], slots: []ir.Expr{ir.Const{}}}, n)
	header, body, match, next, exit := l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock()
	l.jump(header)
	l.setCurrent(header)
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionLess, n, index.slots[0], receiver.slots[0]), body, exit)
	l.setCurrent(body)
	candidate := l.containerElement(n, c, index.slots[0], offset, count, needle.type_)
	equal := l.slotsEqual(ir.Const{Value: 1}, candidate.slots[:count], needle.slots[:count], needle.type_, n)
	_ = l.builder.Branch(equal, match, next)
	l.setCurrent(match)
	l.store(found, lowerValue{type_: types.Typ[types.Bool], slots: []ir.Expr{ir.Const{Value: 1}}}, n)
	l.jump(exit)
	l.setCurrent(next)
	l.store(index, lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{l.pure(resource.RuntimeFunctionAdd, n, index.slots[0], ir.Const{Value: 1})}}, n)
	l.jump(header)
	l.setCurrent(exit)
	return index, found
}

func (l *lowerer) resourceCall(n *ast.CallExpr, operation string, args []lowerValue) lowerValue {
	if operation == "touch.values" || operation == "touch.items" {
		if len(args) != 0 {
			l.errorAt(n, "%s does not accept arguments", operation)
			return lowerValue{}
		}
		sequenceType := l.typeOf(n)
		sequence, ok := types.Unalias(sequenceType).Underlying().(*types.Signature)
		if !ok || sequence.Params().Len() != 1 {
			l.errorAt(n, "%s has an invalid iterator signature", operation)
			return lowerValue{}
		}
		yield, ok := types.Unalias(sequence.Params().At(0).Type()).Underlying().(*types.Signature)
		touchIndex := 0
		if operation == "touch.items" {
			touchIndex = 1
		}
		if !ok || yield.Params().Len() <= touchIndex {
			l.errorAt(n, "%s has an invalid yield signature", operation)
			return lowerValue{}
		}
		return lowerValue{type_: sequenceType, callable: &staticCallable{touchIter: &touchIterator{index: operation == "touch.items", touchType: yield.Params().At(touchIndex).Type()}}}
	}
	if strings.HasPrefix(operation, "stream.") || strings.HasPrefix(operation, "streamData.") {
		if len(args) > 0 {
			if args[0].poisoned {
				return l.placeholderValue(l.typeOf(n), n)
			}
			if len(args[0].slots) == 0 || strings.HasPrefix(operation, "streamData.") && len(args[0].slots) != 1 {
				l.errorAt(n, unsupportedHandle)
				return l.placeholderValue(l.typeOf(n), n)
			}
			if id, ok := l.knownHandle(args[0].slots[0]); ok && id == 0 {
				l.errorAt(n, emptyHandle)
				return l.placeholderValue(l.typeOf(n), n)
			}
			if call, ok := ast.Unparen(n.Fun).(*ast.SelectorExpr); ok {
				if sel, ok := ast.Unparen(call.X).(*ast.SelectorExpr); ok {
					if f, ok := l.pkg.TypesInfo.ObjectOf(sel.Sel).(*types.Var); ok && f.IsField() && l.resourceIDs[f] == nil {
						if _, global := l.levelGlobalFields[f]; (global || l.currentArchetype != nil && isArchetypeBase(l.typeOf(sel.X), l.mode)) && !l.assignedStreams[f.Origin()] {
							l.errorAt(n, emptyHandle)
							return zeroValue(l.typeOf(n))
						}
					}
				}
			}
		}
	}
	if strings.HasPrefix(operation, "stream.") {
		if len(args) == 0 || len(args[0].slots) == 0 {
			l.errorAt(n, "%s requires a stream receiver", operation)
			return zeroValue(l.typeOf(n))
		}
		receiver := args[0]
		iteratorKind := ""
		descending, frame := false, false
		switch operation {
		case "stream.itemsFrom", "stream.itemsFromDescending", "stream.itemsSincePreviousFrame":
			iteratorKind = "items"
		case "stream.keysFrom", "stream.keysFromDescending", "stream.keysSincePreviousFrame":
			iteratorKind = "keys"
		case "stream.valuesFrom", "stream.valuesFromDescending", "stream.valuesSincePreviousFrame":
			iteratorKind = "values"
		}
		if iteratorKind != "" {
			descending = strings.HasSuffix(operation, "Descending")
			frame = strings.HasSuffix(operation, "SincePreviousFrame")
			if (!frame && (len(args) != 2 || len(args[1].slots) != 1)) || (frame && len(args) != 1) {
				l.errorAt(n, "%s has invalid arguments", operation)
				return lowerValue{}
			}
			start := ir.Expr(ir.Const{})
			if !frame {
				start = args[1].slots[0]
			}
			return lowerValue{type_: l.typeOf(n), callable: &staticCallable{streamIter: &streamIterator{receiver: receiver, kind: iteratorKind, start: start, desc: descending, frame: frame}}}
		}
		if len(args) < 2 || len(args[1].slots) != 1 {
			l.errorAt(n, "%s requires a stream receiver and key", operation)
			return zeroValue(l.typeOf(n))
		}
		key := args[1].slots[0]
		if operation == "stream.set" {
			if l.mode != mode.ModePlay {
				l.errorAt(n, "stream writes are only available in play mode")
				return lowerValue{}
			}
			if len(args) != 3 || len(args[0].slots) != len(args[2].slots) {
				l.errorAt(n, "invalid resource handle: stream Set value layout does not match stream layout; use a stream element with at least one slot")
				return lowerValue{}
			}
			for index, id := range receiver.slots {
				call := l.builder.RuntimeCall(resource.RuntimeFunctionStreamSet, []ir.Expr{id, key, args[2].slots[index]}, ir.Type{Name: "void"}, false, sourcePos(l.pkg, n.Pos()))
				_ = l.builder.Eval(call)
			}
			return lowerValue{}
		}
		if l.mode != mode.ModeWatch {
			l.errorAt(n, "stream queries are only available in watch mode")
			return zeroValue(l.typeOf(n))
		}
		switch operation {
		case "stream.has":
			return scalarValue(l.streamHas(n, receiver, key), types.Typ[types.Bool])
		case "stream.previousKey", "stream.nextKey":
			return scalarValue(l.streamKey(n, receiver, key, operation == "stream.nextKey"), l.typeOf(n))
		case "stream.get":
			return l.streamValueAt(n, receiver, key, l.typeOf(n))
		case "stream.previousKeyOrDefault", "stream.nextKeyOrDefault":
			if len(args) != 3 || len(args[2].slots) != 1 {
				l.errorAt(n, "%s requires key and fallback", operation)
				return zeroValue(l.typeOf(n))
			}
			next := strings.Contains(operation, "next")
			candidate := l.streamKey(n, receiver, key, next)
			comparison := l.pure(resource.RuntimeFunctionLess, n, candidate, key)
			if next {
				comparison = l.pure(resource.RuntimeFunctionGreater, n, candidate, key)
			}
			return scalarValue(l.pure(resource.RuntimeFunctionIf, n, comparison, candidate, args[2].slots[0]), l.typeOf(n))
		case "stream.hasPreviousKey", "stream.hasNextKey":
			next := strings.Contains(operation, "Next")
			candidate := l.streamKey(n, receiver, key, next)
			comparison := resource.RuntimeFunctionLess
			if next {
				comparison = resource.RuntimeFunctionGreater
			}
			return scalarValue(l.pure(comparison, n, candidate, key), types.Typ[types.Bool])
		case "stream.previousKeyInclusive", "stream.nextKeyInclusive":
			next := strings.Contains(operation, "next")
			candidate := l.streamKey(n, receiver, key, next)
			return scalarValue(l.pure(resource.RuntimeFunctionIf, n, l.streamHas(n, receiver, key), key, candidate), l.typeOf(n))
		case "stream.getPrevious", "stream.getNext", "stream.getPreviousInclusive", "stream.getNextInclusive":
			next := strings.Contains(operation, "Next")
			candidate := l.streamKey(n, receiver, key, next)
			if strings.HasSuffix(operation, "Inclusive") {
				candidate = l.pure(resource.RuntimeFunctionIf, n, l.streamHas(n, receiver, key), key, candidate)
			}
			return l.streamValueAt(n, receiver, candidate, l.typeOf(n))
		}
	}
	if strings.HasPrefix(operation, "streamData.") {
		if len(args) == 0 || len(args[0].slots) != 1 {
			l.errorAt(n, "%s requires a StreamData receiver", operation)
			return zeroValue(l.typeOf(n))
		}
		id := args[0].slots[0]
		switch operation {
		case "streamData.set":
			if l.mode != mode.ModePlay {
				l.errorAt(n, "StreamData writes are only available in play mode")
				return lowerValue{}
			}
			if len(args) != 2 {
				l.errorAt(n, "StreamData.Set requires one value")
				return lowerValue{}
			}
			for index, value := range args[1].slots {
				for _, key := range []float64{float64(index) - 0.5, float64(index), float64(index) + 0.5} {
					stored := value
					if key != float64(index) {
						stored = ir.Const{}
					}
					_ = l.builder.Eval(l.builder.RuntimeCall(resource.RuntimeFunctionStreamSet, []ir.Expr{id, ir.Const{Value: key}, stored}, ir.Type{Name: "void"}, false, sourcePos(l.pkg, n.Pos())))
				}
			}
			return lowerValue{}
		case "streamData.get":
			if l.mode != mode.ModeWatch {
				l.errorAt(n, "StreamData reads are only available in watch mode")
				return zeroValue(l.typeOf(n))
			}
			result := zeroValue(l.typeOf(n))
			for index := range result.slots {
				result.slots[index] = l.builder.RuntimeCall(resource.RuntimeFunctionStreamGetValue, []ir.Expr{id, ir.Const{Value: float64(index)}}, ir.Type{Name: "stream.data", Slots: 1}, false, sourcePos(l.pkg, n.Pos()))
			}
			return result
		}
	}
	if operation == "archetype.id" {
		if len(args) != 0 {
			l.errorAt(n, "ArchetypeID does not accept runtime arguments")
			return zeroValue(l.typeOf(n))
		}
		target, ok := l.callTypeArgument(n, 0)
		binding, exists := l.archetype(target)
		if !ok || !exists {
			l.errorAt(n, "ArchetypeID target %s is not an archetype declared in %s mode", target, l.mode)
			return zeroValue(l.typeOf(n))
		}
		if binding.id < 0 || binding.declaration.Abstract {
			l.errorAt(n, "ArchetypeID target %s is abstract and has no runtime ID", target)
			return zeroValue(l.typeOf(n))
		}
		return scalarValue(ir.Const{Value: float64(binding.id)}, l.typeOf(n))
	}
	if operation == "archetype.key" {
		if len(args) != 0 {
			l.errorAt(n, "ArchetypeKey does not accept runtime arguments")
			return zeroValue(l.typeOf(n))
		}
		target, ok := l.callTypeArgument(n, 0)
		binding, exists := l.archetype(target)
		if !ok || !exists {
			l.errorAt(n, "ArchetypeKey target %s is not an archetype declared in %s mode", target, l.mode)
			return zeroValue(l.typeOf(n))
		}
		if binding.declaration.Abstract {
			l.errorAt(n, "ArchetypeKey target %s is abstract and has no single runtime key", target)
			return zeroValue(l.typeOf(n))
		}
		key := -1.0
		if binding.declaration.HasKey {
			key = binding.declaration.Key
		}
		return scalarValue(ir.Const{Value: key}, l.typeOf(n))
	}
	if operation == "entity.currentRef" {
		if len(args) != 0 {
			l.errorAt(n, "CurrentEntityRef does not accept runtime arguments")
			return zeroValue(l.typeOf(n))
		}
		if l.currentArchetype == nil {
			l.errorAt(n, "CurrentEntityRef is only available in archetype callbacks")
			return zeroValue(l.typeOf(n))
		}
		target, ok := l.callTypeArgument(n, 0)
		binding, exists := l.archetype(target)
		anyTarget := typeID(target) == rootID("AnyArchetype")
		if !ok || (!exists && !anyTarget) {
			l.errorAt(n, "CurrentEntityRef target %s is not an archetype declared in %s mode", target, l.mode)
			return zeroValue(l.typeOf(n))
		}
		assignable := anyTarget
		if exists {
			for _, member := range l.currentArchetype.MRO {
				if member == binding.declaration {
					assignable = true
					break
				}
			}
		}
		if !assignable {
			l.errorAt(n, "CurrentEntityRef target %s is not a base of current archetype %s", target, l.currentArchetype.Name)
			return zeroValue(l.typeOf(n))
		}
		place := l.memory("CurrentEntityInfo", ir.Const{}, 0, 0, true, false, n)
		return lowerValue{type_: l.typeOf(n), slots: []ir.Expr{ir.Load{Place: place}}}
	}
	if operation == "entityRef.as" {
		if len(args) != 1 || len(args[0].slots) != 1 {
			l.errorAt(n, "EntityRefAs requires a one-slot entity reference")
			return zeroValue(l.typeOf(n))
		}
		return lowerValue{type_: l.typeOf(n), slots: []ir.Expr{args[0].slots[0]}}
	}
	if operation == "entityRef.key" {
		if len(args) != 1 || len(args[0].slots) != 1 {
			l.errorAt(n, "EntityRef.Key requires a one-slot entity reference")
			return zeroValue(l.typeOf(n))
		}
		present, archetype := l.entityArchetype(args[0], n)
		key := ir.Expr(ir.Const{Value: -1})
		candidates := make([]archetypeBinding, 0, len(l.archetypes))
		for _, candidate := range l.archetypes {
			if candidate.id >= 0 {
				candidates = append(candidates, candidate)
			}
		}
		sort.Slice(candidates, func(i, j int) bool { return candidates[i].id > candidates[j].id })
		for _, candidate := range candidates {
			key = l.pure(resource.RuntimeFunctionIf, n, archetype(candidate.id), ir.Const{Value: candidate.declaration.Key}, key)
		}
		key = l.pure(resource.RuntimeFunctionIf, n, present, key, ir.Const{Value: -1})
		return lowerValue{type_: l.typeOf(n), slots: []ir.Expr{key}}
	}
	if operation == "entityRef.matches" {
		if len(args) != 2 || len(args[0].slots) != 1 || len(args[1].slots) != 1 {
			l.errorAt(n, "EntityRefMatches requires an entity reference and strict flag")
			return zeroValue(l.typeOf(n))
		}
		target, ok := l.callTypeArgument(n, 0)
		binding, exists := l.archetype(target)
		anyTarget := typeID(target) == rootID("AnyArchetype")
		if !ok || (!exists && !anyTarget) {
			l.errorAt(n, "EntityRefMatches target %s is not an archetype declared in %s mode", target, l.mode)
			return zeroValue(l.typeOf(n))
		}
		present, archetype := l.entityArchetype(args[0], n)
		var strict ir.Expr = ir.Const{}
		if exists {
			strict = archetype(binding.id)
		}
		var derived ir.Expr = ir.Const{}
		candidates := make([]archetypeBinding, 0, len(l.archetypes))
		for _, candidate := range l.archetypes {
			candidates = append(candidates, candidate)
		}
		sort.Slice(candidates, func(i, j int) bool { return candidates[i].id < candidates[j].id })
		for _, candidate := range candidates {
			if candidate.id < 0 {
				continue
			}
			if anyTarget {
				derived = l.pure(resource.RuntimeFunctionOr, n, derived, archetype(candidate.id))
				continue
			}
			for _, member := range candidate.declaration.MRO {
				if member == binding.declaration {
					derived = l.pure(resource.RuntimeFunctionOr, n, derived, archetype(candidate.id))
					break
				}
			}
		}
		if anyTarget {
			strict = derived
		}
		result := l.pure(resource.RuntimeFunctionIf, n, args[1].slots[0], strict, derived)
		result = l.pure(resource.RuntimeFunctionAnd, n, present, result)
		return lowerValue{type_: types.Typ[types.Bool], slots: []ir.Expr{result}}
	}
	if operation == "entityRef.get" || operation == "entityRef.getUnchecked" || operation == "entityRef.getAs" {
		if len(args) != 1 || len(args[0].slots) != 1 {
			l.errorAt(n, "%s requires a one-slot entity reference", operation)
			return zeroValue(l.typeOf(n))
		}
		target := l.typeOf(n)
		if pointer, ok := types.Unalias(target).(*types.Pointer); ok {
			target = pointer.Elem()
		}
		binding, exists := l.archetype(target)
		if !exists {
			l.errorAt(n, "%s target %s is not an archetype declared in %s mode", operation, target, l.mode)
			return zeroValue(l.typeOf(n))
		}
		if operation != "entityRef.getUnchecked" {
			present, archetype := l.entityArchetype(args[0], n)
			var matches ir.Expr = ir.Const{}
			candidates := make([]archetypeBinding, 0, len(l.archetypes))
			for _, candidate := range l.archetypes {
				candidates = append(candidates, candidate)
			}
			sort.Slice(candidates, func(i, j int) bool { return candidates[i].id < candidates[j].id })
			for _, candidate := range candidates {
				if candidate.id < 0 {
					continue
				}
				for _, member := range candidate.declaration.MRO {
					if member == binding.declaration {
						matches = l.pure(resource.RuntimeFunctionOr, n, matches, archetype(candidate.id))
						break
					}
				}
			}
			valid := l.pure(resource.RuntimeFunctionAnd, n, present, matches)
			l.guardWith(n, valid, "EntityRef target does not match requested archetype", false)
		}
		return lowerValue{
			type_: l.typeOf(n), slots: []ir.Expr{args[0].slots[0]},
			entity: &entityReferenceValue{binding: binding, origin: &viewOrigin{}},
		}
	}
	if operation == "archetype.spawn" {
		if len(args) != 1 {
			l.errorAt(n, "Spawn requires one archetype value")
			return lowerValue{}
		}
		named, ok := namedType(args[0].type_)
		binding, exists := l.archetypes[named]
		if !ok || !exists || binding.id < 0 {
			l.errorAt(n, "Spawn argument type %s is not an archetype declared in %s mode", args[0].type_, l.mode)
			return lowerValue{}
		}
		callArgs := []ir.Expr{ir.Const{Value: float64(binding.id)}}
		fields := l.archetypeFields(n, args[0])
		for _, field := range binding.declaration.Fields {
			if field.Storage != "memory" {
				continue
			}
			value := fields[field.Object]
			if len(value.slots) != field.Size {
				l.errorAt(n, "Spawn data layout for %s is incomplete", binding.declaration.Name)
				return lowerValue{}
			}
			callArgs = append(callArgs, value.slots...)
		}
		call := l.builder.RuntimeCall(resource.RuntimeFunctionSpawn, callArgs, ir.Type{Name: "void"}, false, sourcePos(l.pkg, n.Pos()))
		_ = l.builder.Eval(call)
		return lowerValue{}
	}
	if operation == "instruction.show" || operation == "instruction.clear" {
		value := ir.Expr(ir.Const{Value: -1})
		if operation == "instruction.show" {
			if len(args) != 1 || len(args[0].slots) != 1 {
				l.errorAt(n, "instruction show requires one text handle")
				return lowerValue{}
			}
			value = args[0].slots[0]
		}
		place := l.memory("TutorialInstruction", ir.Const{}, 0, 0, true, true, n)
		if err := l.builder.Store([]ir.Place{place}, ir.Value{Type: ir.Type{Name: "instruction", Slots: 1}, Slots: []ir.Expr{value}}, sourcePos(l.pkg, n.Pos())); err != nil {
			l.errorAt(n, "%v", err)
		}
		return lowerValue{}
	}
	flat := func(indices ...int) ([]ir.Expr, bool) {
		var out []ir.Expr
		for _, index := range indices {
			if index >= len(args) {
				l.errorAt(n, "resource operation %s argument mismatch", operation)
				return nil, false
			}
			out = append(out, args[index].slots...)
		}
		return out, true
	}
	var runtime resource.RuntimeFunction
	pure := false
	var callArgs []ir.Expr
	var returns bool
	// ZIndex variants pass four sort keys; the single-z forms repeat z.
	zKeys := func(arg lowerValue) (ir.Expr, ir.Expr, ir.Expr, ir.Expr, bool) {
		switch len(arg.slots) {
		case 1:
			return arg.slots[0], arg.slots[0], arg.slots[0], arg.slots[0], true
		case 4:
			return arg.slots[0], arg.slots[1], arg.slots[2], arg.slots[3], true
		}
		return nil, nil, nil, nil, false
	}
	switch strings.TrimSuffix(operation, "Z") {
	case "sprite.draw":
		values, ok := flat(0, 1)
		if !ok || len(values) != 9 || len(args) < 4 {
			l.errorAt(n, "sprite draw layout mismatch")
			return lowerValue{}
		}
		z1, z2, z3, z4, zok := zKeys(args[2])
		if !zok {
			l.errorAt(n, "sprite draw layout mismatch")
			return lowerValue{}
		}
		alpha := args[3].slots[0]
		callArgs = append(values, z1, alpha, z2, z3, z4)
		runtime = resource.RuntimeFunctionDraw
	case "sprite.drawCurvedB", "sprite.drawCurvedT", "sprite.drawCurvedL", "sprite.drawCurvedR":
		values, ok := flat(0, 1)
		if !ok || len(values) != 9 || len(args) != 6 || len(args[2].slots) != 2 {
			l.errorAt(n, "single-edge curved sprite draw layout mismatch")
			return lowerValue{}
		}
		z1, z2, z3, z4, zok := zKeys(args[4])
		if !zok {
			l.errorAt(n, "single-edge curved sprite draw layout mismatch")
			return lowerValue{}
		}
		control, segments, alpha := args[2].slots, args[3].slots[0], args[5].slots[0]
		callArgs = append(values, z1, alpha, segments, control[0], control[1], z2, z3, z4)
		runtime = map[string]resource.RuntimeFunction{
			"sprite.drawCurvedB": resource.RuntimeFunctionDrawCurvedB,
			"sprite.drawCurvedT": resource.RuntimeFunctionDrawCurvedT,
			"sprite.drawCurvedL": resource.RuntimeFunctionDrawCurvedL,
			"sprite.drawCurvedR": resource.RuntimeFunctionDrawCurvedR,
		}[strings.TrimSuffix(operation, "Z")]
	case "sprite.drawCurvedBT", "sprite.drawCurvedLR":
		values, ok := flat(0, 1)
		if !ok || len(values) != 9 || len(args) != 7 || len(args[2].slots) != 2 || len(args[3].slots) != 2 {
			l.errorAt(n, "two-edge curved sprite draw layout mismatch")
			return lowerValue{}
		}
		z1, z2, z3, z4, zok := zKeys(args[5])
		if !zok {
			l.errorAt(n, "two-edge curved sprite draw layout mismatch")
			return lowerValue{}
		}
		first, second := args[2].slots, args[3].slots
		segments, alpha := args[4].slots[0], args[6].slots[0]
		callArgs = append(values, z1, alpha, segments, first[0], first[1], second[0], second[1], z2, z3, z4)
		if strings.TrimSuffix(operation, "Z") == "sprite.drawCurvedBT" {
			runtime = resource.RuntimeFunctionDrawCurvedBT
		} else {
			runtime = resource.RuntimeFunctionDrawCurvedLR
		}
	case "judgment.judge":
		values, ok := flat(1, 2, 0)
		if !ok || len(values) != 8 {
			l.errorAt(n, "judgment window layout mismatch")
			return lowerValue{}
		}
		callArgs = values
		runtime = resource.RuntimeFunctionJudge
		pure, returns = true, true
	case "sprite.exists":
		callArgs, _ = flat(0)
		runtime = resource.RuntimeFunctionHasSkinSprite
		pure, returns = true, true
	case "clip.exists":
		callArgs, _ = flat(0)
		runtime = resource.RuntimeFunctionHasEffectClip
		pure, returns = true, true
	case "particle.exists":
		callArgs, _ = flat(0)
		runtime = resource.RuntimeFunctionHasParticleEffect
		pure, returns = true, true
	case "clip.play":
		callArgs, _ = flat(0, 1)
		runtime = resource.RuntimeFunctionPlay
	case "clip.playScheduled":
		callArgs, _ = flat(0, 1, 2)
		runtime = resource.RuntimeFunctionPlayScheduled
	case "clip.playLooped":
		callArgs, _ = flat(0)
		runtime = resource.RuntimeFunctionPlayLooped
		returns = true
	case "clip.playLoopedScheduled":
		callArgs, _ = flat(0, 1)
		runtime = resource.RuntimeFunctionPlayLoopedScheduled
		returns = true
	case "loop.stop":
		callArgs, _ = flat(0)
		runtime = resource.RuntimeFunctionStopLooped
	case "loop.stopScheduled":
		callArgs, _ = flat(0, 1)
		runtime = resource.RuntimeFunctionStopLoopedScheduled
	case "particle.spawn":
		callArgs, _ = flat(0, 1, 2, 3)
		runtime = resource.RuntimeFunctionSpawnParticleEffect
		returns = true
	case "particle.move":
		callArgs, _ = flat(0, 1)
		runtime = resource.RuntimeFunctionMoveParticleEffect
	case "particle.destroy":
		callArgs, _ = flat(0)
		runtime = resource.RuntimeFunctionDestroyParticleEffect
	default:
		l.errorAt(n, "unknown resource recipe %s", operation)
		return lowerValue{}
	}
	callResult := ir.Type{Name: "void"}
	if returns {
		callResult = irTypeOf(l.typeOf(n))
	}
	call := l.builder.RuntimeCall(runtime, callArgs, callResult, pure, sourcePos(l.pkg, n.Pos()))
	if !returns {
		if !pure {
			_ = l.builder.Eval(call)
		}
		return lowerValue{}
	}
	resultType := l.typeOf(n)
	if pure {
		return lowerValue{type_: resultType, slots: []ir.Expr{call}}
	}
	result := l.alloc("runtime.result", resultType)
	if err := l.builder.Store(result.places, ir.Value{Type: irTypeOf(resultType), Slots: []ir.Expr{call}}, sourcePos(l.pkg, n.Pos())); err != nil {
		l.errorAt(n, "%v", err)
	}
	return result
}

func (l *lowerer) pure(op resource.RuntimeFunction, pos ast.Node, args ...ir.Expr) ir.Expr {
	return l.builder.RuntimeCall(op, args, ir.Type{Name: "number", Slots: 1}, true, sourcePos(l.pkg, pos.Pos()))
}

func (l *lowerer) aggregateCall(n *ast.CallExpr, operation string, args []lowerValue) lowerValue {
	result := lowerValue{type_: l.typeOf(n)}
	if result.type_ == nil {
		l.errorAt(n, "aggregate operation %s has no result", operation)
		return result
	}
	require := func(index, slots int) bool {
		if index >= len(args) || len(args[index].slots) != slots {
			l.errorAt(n, "aggregate operation %s received an invalid layout", operation)
			return false
		}
		return true
	}
	op := func(fn resource.RuntimeFunction, values ...ir.Expr) ir.Expr { return l.pure(fn, n, values...) }
	add := func(a, b ir.Expr) ir.Expr { return op(resource.RuntimeFunctionAdd, a, b) }
	sub := func(a, b ir.Expr) ir.Expr { return op(resource.RuntimeFunctionSubtract, a, b) }
	mul := func(a, b ir.Expr) ir.Expr { return op(resource.RuntimeFunctionMultiply, a, b) }
	div := func(a, b ir.Expr) ir.Expr { return op(resource.RuntimeFunctionDivide, a, b) }
	rotate := func(x, y, angle ir.Expr) []ir.Expr {
		c, s := op(resource.RuntimeFunctionCos, angle), op(resource.RuntimeFunctionSin, angle)
		return []ir.Expr{sub(mul(x, c), mul(y, s)), add(mul(x, s), mul(y, c))}
	}
	identityTransform := func() []ir.Expr {
		return []ir.Expr{ir.Const{Value: 1}, ir.Const{}, ir.Const{}, ir.Const{}, ir.Const{Value: 1}, ir.Const{}, ir.Const{}, ir.Const{}, ir.Const{Value: 1}}
	}
	compose := func(a, b []ir.Expr) []ir.Expr {
		result := make([]ir.Expr, 9)
		for row := range 3 {
			for column := range 3 {
				result[row*3+column] = add(add(mul(b[row*3], a[column]), mul(b[row*3+1], a[3+column])), mul(b[row*3+2], a[6+column]))
			}
		}
		return result
	}
	translateTransform := func(value []ir.Expr, x, y ir.Expr) []ir.Expr {
		return compose(value, []ir.Expr{ir.Const{Value: 1}, ir.Const{}, x, ir.Const{}, ir.Const{Value: 1}, y, ir.Const{}, ir.Const{}, ir.Const{Value: 1}})
	}
	scaleTransform := func(value []ir.Expr, x, y ir.Expr) []ir.Expr {
		return compose(value, []ir.Expr{x, ir.Const{}, ir.Const{}, ir.Const{}, y, ir.Const{}, ir.Const{}, ir.Const{}, ir.Const{Value: 1}})
	}
	rotateTransform := func(value []ir.Expr, angle ir.Expr) []ir.Expr {
		c, s := op(resource.RuntimeFunctionCos, angle), op(resource.RuntimeFunctionSin, angle)
		return compose(value, []ir.Expr{c, op(resource.RuntimeFunctionNegate, s), ir.Const{}, s, c, ir.Const{}, ir.Const{}, ir.Const{}, ir.Const{Value: 1}})
	}
	shearXTransform := func(value []ir.Expr, amount ir.Expr) []ir.Expr {
		return compose(value, []ir.Expr{ir.Const{Value: 1}, amount, ir.Const{}, ir.Const{}, ir.Const{Value: 1}, ir.Const{}, ir.Const{}, ir.Const{}, ir.Const{Value: 1}})
	}
	shearYTransform := func(value []ir.Expr, amount ir.Expr) []ir.Expr {
		return compose(value, []ir.Expr{ir.Const{Value: 1}, ir.Const{}, ir.Const{}, amount, ir.Const{Value: 1}, ir.Const{}, ir.Const{}, ir.Const{}, ir.Const{Value: 1}})
	}
	simplePerspectiveXTransform := func(value []ir.Expr, x ir.Expr) []ir.Expr {
		return compose(value, []ir.Expr{ir.Const{Value: 1}, ir.Const{}, ir.Const{}, ir.Const{}, ir.Const{Value: 1}, ir.Const{}, div(ir.Const{Value: 1}, x), ir.Const{}, ir.Const{Value: 1}})
	}
	simplePerspectiveYTransform := func(value []ir.Expr, y ir.Expr) []ir.Expr {
		return compose(value, []ir.Expr{ir.Const{Value: 1}, ir.Const{}, ir.Const{}, ir.Const{}, ir.Const{Value: 1}, ir.Const{}, ir.Const{}, div(ir.Const{Value: 1}, y), ir.Const{Value: 1}})
	}
	perspectiveXTransform := func(value []ir.Expr, foreground ir.Expr, vanishing []ir.Expr) []ir.Expr {
		distance := sub(vanishing[0], foreground)
		value = simplePerspectiveXTransform(value, distance)
		value = shearYTransform(value, div(vanishing[1], distance))
		return translateTransform(value, foreground, ir.Const{})
	}
	perspectiveYTransform := func(value []ir.Expr, foreground ir.Expr, vanishing []ir.Expr) []ir.Expr {
		distance := sub(vanishing[1], foreground)
		value = simplePerspectiveYTransform(value, distance)
		value = shearXTransform(value, div(vanishing[0], distance))
		return translateTransform(value, ir.Const{}, foreground)
	}
	inversePerspectiveXTransform := func(value []ir.Expr, foreground ir.Expr, vanishing []ir.Expr) []ir.Expr {
		distance := sub(vanishing[0], foreground)
		value = translateTransform(value, op(resource.RuntimeFunctionNegate, foreground), ir.Const{})
		value = shearYTransform(value, op(resource.RuntimeFunctionNegate, div(vanishing[1], distance)))
		return simplePerspectiveXTransform(value, op(resource.RuntimeFunctionNegate, distance))
	}
	inversePerspectiveYTransform := func(value []ir.Expr, foreground ir.Expr, vanishing []ir.Expr) []ir.Expr {
		distance := sub(vanishing[1], foreground)
		value = translateTransform(value, ir.Const{}, op(resource.RuntimeFunctionNegate, foreground))
		value = shearXTransform(value, op(resource.RuntimeFunctionNegate, div(vanishing[0], distance)))
		return simplePerspectiveYTransform(value, op(resource.RuntimeFunctionNegate, distance))
	}
	normalizeTransform := func(value []ir.Expr) []ir.Expr {
		l.guardWith(n, op(resource.RuntimeFunctionNotEqual, value[8], ir.Const{}), "cannot normalize transform with A22 == 0", false)
		result := make([]ir.Expr, 9)
		for index := range 8 {
			result[index] = div(value[index], value[8])
		}
		result[8] = ir.Const{Value: 1}
		return result
	}
	transformVec := func(value []ir.Expr, x, y ir.Expr) []ir.Expr {
		resultX := add(add(mul(value[0], x), mul(value[1], y)), value[2])
		resultY := add(add(mul(value[3], x), mul(value[4], y)), value[5])
		weight := add(add(mul(value[6], x), mul(value[7], y)), value[8])
		return []ir.Expr{div(resultX, weight), div(resultY, weight)}
	}
	rectToQuad := func(value []ir.Expr) []ir.Expr {
		return []ir.Expr{value[3], value[2], value[3], value[0], value[1], value[0], value[1], value[2]}
	}
	switch operation {
	case "easing.linstep", "easing.smoothstep", "easing.smootherstep", "easing.stepStart", "easing.stepEnd":
		if !require(0, 1) {
			break
		}
		value := args[0].slots[0]
		switch operation {
		case "easing.linstep":
			result.slots = []ir.Expr{op(resource.RuntimeFunctionClamp, value, ir.Const{}, ir.Const{Value: 1})}
		case "easing.smoothstep":
			value = op(resource.RuntimeFunctionClamp, value, ir.Const{}, ir.Const{Value: 1})
			result.slots = []ir.Expr{mul(mul(value, value), sub(ir.Const{Value: 3}, mul(ir.Const{Value: 2}, value)))}
		case "easing.smootherstep":
			value = op(resource.RuntimeFunctionClamp, value, ir.Const{}, ir.Const{Value: 1})
			polynomial := add(mul(value, sub(mul(value, ir.Const{Value: 6}), ir.Const{Value: 15})), ir.Const{Value: 10})
			result.slots = []ir.Expr{mul(mul(mul(value, value), value), polynomial)}
		case "easing.stepStart":
			result.slots = []ir.Expr{op(resource.RuntimeFunctionGreaterOr, value, ir.Const{})}
		case "easing.stepEnd":
			result.slots = []ir.Expr{op(resource.RuntimeFunctionGreaterOr, value, ir.Const{Value: 1})}
		}
	case "entity.key":
		if len(args) != 0 {
			l.errorAt(n, "Entity.Key does not accept arguments")
			break
		}
		if l.currentArchetype == nil {
			l.errorAt(n, "Entity.Key is only available in archetype callbacks")
			break
		}
		result.slots = []ir.Expr{ir.Const{Value: l.currentArchetype.Key}}
	case "mode.isPlay", "mode.isWatch", "mode.isPreview", "mode.isTutorial", "mode.isPreprocessing":
		if len(args) != 0 {
			l.errorAt(n, "%s does not accept arguments", operation)
			break
		}
		matches := false
		switch operation {
		case "mode.isPlay":
			matches = l.mode == mode.ModePlay
		case "mode.isWatch":
			matches = l.mode == mode.ModeWatch
		case "mode.isPreview":
			matches = l.mode == mode.ModePreview
		case "mode.isTutorial":
			matches = l.mode == mode.ModeTutorial
		case "mode.isPreprocessing":
			matches = l.phase == "preprocess"
		}
		if matches {
			result.slots = []ir.Expr{ir.Const{Value: 1}}
		} else {
			result.slots = []ir.Expr{ir.Const{}}
		}
	case "touch.get":
		if !require(0, 1) {
			break
		}
		result = l.touchValue(n, args[0].slots[0], result.type_, true)
	case "screen.rect":
		aspect := ir.Load{Place: l.memory("RuntimeEnvironment", ir.Const{}, 0, 1, true, false, n)}
		receiver := ""
		if selector, ok := n.Fun.(*ast.SelectorExpr); ok {
			receiver = facadeReceiverName(selector.X)
		}
		if receiver == "Screen" {
			result.slots = []ir.Expr{ir.Const{Value: 1}, aspect, ir.Const{Value: -1}, op(resource.RuntimeFunctionNegate, aspect)}
			break
		}
		base := 0
		switch l.mode {
		case mode.ModePlay, mode.ModeWatch:
			base = 5
		case mode.ModePreview:
			base = 2
		case mode.ModeTutorial:
			base = 3
		}
		xMin := ir.Load{Place: l.memory("RuntimeEnvironment", ir.Const{}, 0, base, true, false, n)}
		xMax := ir.Load{Place: l.memory("RuntimeEnvironment", ir.Const{}, 0, base+1, true, false, n)}
		yMin := ir.Load{Place: l.memory("RuntimeEnvironment", ir.Const{}, 0, base+2, true, false, n)}
		yMax := ir.Load{Place: l.memory("RuntimeEnvironment", ir.Const{}, 0, base+3, true, false, n)}
		result.slots = []ir.Expr{yMax, xMax, yMin, xMin}
	case "time.previous", "time.offsetAdjusted":
		now := ir.Load{Place: l.memory("RuntimeUpdate", ir.Const{}, 0, 0, true, false, n)}
		offset := 1
		storage := "RuntimeUpdate"
		if operation == "time.offsetAdjusted" {
			offset = 3
			storage = "RuntimeEnvironment"
		}
		other := ir.Load{Place: l.memory(storage, ir.Const{}, 0, offset, true, false, n)}
		result.slots = []ir.Expr{op(resource.RuntimeFunctionSubtract, now, other)}
	case "range.new":
		if require(0, 1) && require(1, 1) {
			result.slots = []ir.Expr{args[0].slots[0], args[1].slots[0]}
		}
	case "range.length":
		if require(0, 2) {
			result.slots = []ir.Expr{sub(args[0].slots[1], args[0].slots[0])}
		}
	case "range.isEmpty":
		if require(0, 2) {
			result.slots = []ir.Expr{op(resource.RuntimeFunctionGreater, args[0].slots[0], args[0].slots[1])}
		}
	case "range.mid":
		if require(0, 2) {
			result.slots = []ir.Expr{div(add(args[0].slots[0], args[0].slots[1]), ir.Const{Value: 2})}
		}
	case "range.contains":
		if require(0, 2) && require(1, 1) {
			result.slots = []ir.Expr{op(resource.RuntimeFunctionAnd,
				op(resource.RuntimeFunctionLessOr, args[0].slots[0], args[1].slots[0]),
				op(resource.RuntimeFunctionLessOr, args[1].slots[0], args[0].slots[1]))}
		}
	case "range.containsRange":
		if require(0, 2) && require(1, 2) {
			result.slots = []ir.Expr{op(resource.RuntimeFunctionAnd,
				op(resource.RuntimeFunctionLessOr, args[0].slots[0], args[1].slots[0]),
				op(resource.RuntimeFunctionLessOr, args[1].slots[1], args[0].slots[1]))}
		}
	case "range.add", "range.sub", "range.mul", "range.div":
		if require(0, 2) && require(1, 1) {
			operationByName := map[string]resource.RuntimeFunction{
				"range.add": resource.RuntimeFunctionAdd, "range.sub": resource.RuntimeFunctionSubtract,
				"range.mul": resource.RuntimeFunctionMultiply, "range.div": resource.RuntimeFunctionDivide,
			}
			function := operationByName[operation]
			result.slots = []ir.Expr{op(function, args[0].slots[0], args[1].slots[0]), op(function, args[0].slots[1], args[1].slots[0])}
		}
	case "range.intersect":
		if require(0, 2) && require(1, 2) {
			result.slots = []ir.Expr{
				op(resource.RuntimeFunctionMax, args[0].slots[0], args[1].slots[0]),
				op(resource.RuntimeFunctionMin, args[0].slots[1], args[1].slots[1]),
			}
		}
	case "range.shrink", "range.expand":
		if require(0, 2) && require(1, 1) {
			if operation == "range.shrink" {
				result.slots = []ir.Expr{add(args[0].slots[0], args[1].slots[0]), sub(args[0].slots[1], args[1].slots[0])}
			} else {
				result.slots = []ir.Expr{sub(args[0].slots[0], args[1].slots[0]), add(args[0].slots[1], args[1].slots[0])}
			}
		}
	case "range.lerp", "range.lerpClamped":
		if require(0, 2) && require(1, 1) {
			function := resource.RuntimeFunctionLerp
			if operation == "range.lerpClamped" {
				function = resource.RuntimeFunctionLerpClamped
			}
			result.slots = []ir.Expr{op(function, args[0].slots[0], args[0].slots[1], args[1].slots[0])}
		}
	case "range.unlerp", "range.unlerpClamped":
		if require(0, 2) && require(1, 1) {
			function := resource.RuntimeFunctionUnlerp
			if operation == "range.unlerpClamped" {
				function = resource.RuntimeFunctionUnlerpClamped
			}
			result.slots = []ir.Expr{op(function, args[0].slots[0], args[0].slots[1], args[1].slots[0])}
		}
	case "range.clamp":
		if require(0, 2) && require(1, 1) {
			result.slots = []ir.Expr{op(resource.RuntimeFunctionClamp, args[1].slots[0], args[0].slots[0], args[0].slots[1])}
		}
	case "vec2.new":
		if require(0, 1) && require(1, 1) {
			result.slots = []ir.Expr{args[0].slots[0], args[1].slots[0]}
		}
	case "vec2.unit":
		if require(0, 1) {
			result.slots = []ir.Expr{op(resource.RuntimeFunctionCos, args[0].slots[0]), op(resource.RuntimeFunctionSin, args[0].slots[0])}
		}
	case "vec2.add", "vec2.sub":
		if require(0, 2) && require(1, 2) {
			op := resource.RuntimeFunctionAdd
			if operation == "vec2.sub" {
				op = resource.RuntimeFunctionSubtract
			}
			result.slots = []ir.Expr{l.pure(op, n, args[0].slots[0], args[1].slots[0]), l.pure(op, n, args[0].slots[1], args[1].slots[1])}
		}
	case "vec2.mul", "vec2.div":
		if require(0, 2) && require(1, 1) {
			op := resource.RuntimeFunctionMultiply
			if operation == "vec2.div" {
				op = resource.RuntimeFunctionDivide
			}
			result.slots = []ir.Expr{l.pure(op, n, args[0].slots[0], args[1].slots[0]), l.pure(op, n, args[0].slots[1], args[1].slots[0])}
		}
	case "vec2.mulVec", "vec2.divVec":
		if require(0, 2) && require(1, 2) {
			function := resource.RuntimeFunctionMultiply
			if operation == "vec2.divVec" {
				function = resource.RuntimeFunctionDivide
			}
			result.slots = []ir.Expr{op(function, args[0].slots[0], args[1].slots[0]), op(function, args[0].slots[1], args[1].slots[1])}
		}
	case "vec2.negate":
		if require(0, 2) {
			result.slots = []ir.Expr{op(resource.RuntimeFunctionNegate, args[0].slots[0]), op(resource.RuntimeFunctionNegate, args[0].slots[1])}
		}
	case "vec2.lerp", "vec2.lerpClamped":
		if require(0, 2) && require(1, 2) && require(2, 1) {
			function := resource.RuntimeFunctionLerp
			if operation == "vec2.lerpClamped" {
				function = resource.RuntimeFunctionLerpClamped
			}
			result.slots = []ir.Expr{
				op(function, args[0].slots[0], args[1].slots[0], args[2].slots[0]),
				op(function, args[0].slots[1], args[1].slots[1], args[2].slots[0]),
			}
		}
	case "vec2.dot":
		if require(0, 2) && require(1, 2) {
			result.slots = []ir.Expr{l.pure(resource.RuntimeFunctionAdd, n, l.pure(resource.RuntimeFunctionMultiply, n, args[0].slots[0], args[1].slots[0]), l.pure(resource.RuntimeFunctionMultiply, n, args[0].slots[1], args[1].slots[1]))}
		}
	case "vec2.magnitudeSquared", "vec2.magnitude":
		if require(0, 2) {
			square := l.pure(resource.RuntimeFunctionAdd, n, l.pure(resource.RuntimeFunctionMultiply, n, args[0].slots[0], args[0].slots[0]), l.pure(resource.RuntimeFunctionMultiply, n, args[0].slots[1], args[0].slots[1]))
			if operation == "vec2.magnitude" {
				square = l.pure(resource.RuntimeFunctionPower, n, square, ir.Const{Value: 0.5})
			}
			result.slots = []ir.Expr{square}
		}
	case "vec2.angle":
		if require(0, 2) {
			result.slots = []ir.Expr{l.pure(resource.RuntimeFunctionArctan2, n, args[0].slots[1], args[0].slots[0])}
		}
	case "vec2.orthogonal":
		if require(0, 2) {
			result.slots = []ir.Expr{l.pure(resource.RuntimeFunctionNegate, n, args[0].slots[1]), args[0].slots[0]}
		}
	case "vec2.normalize", "vec2.normalizeOrZero":
		if require(0, 2) {
			x, y := args[0].slots[0], args[0].slots[1]
			magnitude := op(resource.RuntimeFunctionPower, add(mul(x, x), mul(y, y)), ir.Const{Value: 0.5})
			zero := op(resource.RuntimeFunctionAnd, op(resource.RuntimeFunctionEqual, x, ir.Const{}), op(resource.RuntimeFunctionEqual, y, ir.Const{}))
			if operation == "vec2.normalizeOrZero" {
				magnitude = add(magnitude, zero)
			} else {
				l.guard(n, op(resource.RuntimeFunctionNot, zero))
			}
			result.slots = []ir.Expr{div(x, magnitude), div(y, magnitude)}
		}
	case "vec2.rotate":
		if require(0, 2) && require(1, 1) {
			result.slots = rotate(args[0].slots[0], args[0].slots[1], args[1].slots[0])
		}
	case "vec2.rotateAbout":
		if require(0, 2) && require(1, 2) && require(2, 1) {
			rotated := rotate(sub(args[0].slots[0], args[1].slots[0]), sub(args[0].slots[1], args[1].slots[1]), args[2].slots[0])
			result.slots = []ir.Expr{add(rotated[0], args[1].slots[0]), add(rotated[1], args[1].slots[1])}
		}
	case "vec2.angleDiff", "vec2.signedAngleDiff":
		if require(0, 2) && require(1, 2) {
			a := op(resource.RuntimeFunctionArctan2, args[0].slots[1], args[0].slots[0])
			b := op(resource.RuntimeFunctionArctan2, args[1].slots[1], args[1].slots[0])
			diff := sub(op(resource.RuntimeFunctionMod, add(sub(a, b), ir.Const{Value: 3.141592653589793}), ir.Const{Value: 6.283185307179586}), ir.Const{Value: 3.141592653589793})
			if operation == "vec2.angleDiff" {
				diff = op(resource.RuntimeFunctionAbs, diff)
			}
			result.slots = []ir.Expr{diff}
		}
	case "rect.fromCenter":
		if require(0, 2) && require(1, 2) {
			halfWidth, halfHeight := div(args[1].slots[0], ir.Const{Value: 2}), div(args[1].slots[1], ir.Const{Value: 2})
			result.slots = []ir.Expr{add(args[0].slots[1], halfHeight), add(args[0].slots[0], halfWidth), sub(args[0].slots[1], halfHeight), sub(args[0].slots[0], halfWidth)}
		}
	case "rect.fromMargin":
		if require(0, 1) && require(1, 1) && require(2, 1) && require(3, 1) {
			result.slots = []ir.Expr{args[0].slots[0], args[1].slots[0], op(resource.RuntimeFunctionNegate, args[2].slots[0]), op(resource.RuntimeFunctionNegate, args[3].slots[0])}
		}
	case "rect.width":
		if require(0, 4) {
			result.slots = []ir.Expr{l.pure(resource.RuntimeFunctionSubtract, n, args[0].slots[1], args[0].slots[3])}
		}
	case "rect.height":
		if require(0, 4) {
			result.slots = []ir.Expr{l.pure(resource.RuntimeFunctionSubtract, n, args[0].slots[0], args[0].slots[2])}
		}
	case "rect.center":
		if require(0, 4) {
			result.slots = []ir.Expr{l.pure(resource.RuntimeFunctionDivide, n, l.pure(resource.RuntimeFunctionAdd, n, args[0].slots[3], args[0].slots[1]), ir.Const{Value: 2}), l.pure(resource.RuntimeFunctionDivide, n, l.pure(resource.RuntimeFunctionAdd, n, args[0].slots[2], args[0].slots[0]), ir.Const{Value: 2})}
		}
	case "rect.bl", "rect.tl", "rect.tr", "rect.br":
		if require(0, 4) {
			switch operation {
			case "rect.bl":
				result.slots = []ir.Expr{args[0].slots[3], args[0].slots[2]}
			case "rect.tl":
				result.slots = []ir.Expr{args[0].slots[3], args[0].slots[0]}
			case "rect.tr":
				result.slots = []ir.Expr{args[0].slots[1], args[0].slots[0]}
			case "rect.br":
				result.slots = []ir.Expr{args[0].slots[1], args[0].slots[2]}
			}
		}
	case "rect.top", "rect.right", "rect.bottom", "rect.left":
		if require(0, 4) {
			centerX := div(add(args[0].slots[3], args[0].slots[1]), ir.Const{Value: 2})
			centerY := div(add(args[0].slots[2], args[0].slots[0]), ir.Const{Value: 2})
			switch operation {
			case "rect.top":
				result.slots = []ir.Expr{centerX, args[0].slots[0]}
			case "rect.right":
				result.slots = []ir.Expr{args[0].slots[1], centerY}
			case "rect.bottom":
				result.slots = []ir.Expr{centerX, args[0].slots[2]}
			case "rect.left":
				result.slots = []ir.Expr{args[0].slots[3], centerY}
			}
		}
	case "rect.translate":
		if require(0, 4) && require(1, 2) {
			result.slots = []ir.Expr{l.pure(resource.RuntimeFunctionAdd, n, args[0].slots[0], args[1].slots[1]), l.pure(resource.RuntimeFunctionAdd, n, args[0].slots[1], args[1].slots[0]), l.pure(resource.RuntimeFunctionAdd, n, args[0].slots[2], args[1].slots[1]), l.pure(resource.RuntimeFunctionAdd, n, args[0].slots[3], args[1].slots[0])}
		}
	case "rect.scale":
		if require(0, 4) && require(1, 1) {
			for _, slot := range args[0].slots {
				result.slots = append(result.slots, l.pure(resource.RuntimeFunctionMultiply, n, slot, args[1].slots[0]))
			}
		}
	case "rect.scaleVec":
		if require(0, 4) && require(1, 2) {
			result.slots = []ir.Expr{mul(args[0].slots[0], args[1].slots[1]), mul(args[0].slots[1], args[1].slots[0]), mul(args[0].slots[2], args[1].slots[1]), mul(args[0].slots[3], args[1].slots[0])}
		}
	case "rect.scaleAbout", "rect.scaleCentered":
		if require(0, 4) && require(1, 2) && (operation == "rect.scaleCentered" || require(2, 2)) {
			var pivot []ir.Expr
			if operation == "rect.scaleCentered" {
				pivot = []ir.Expr{div(add(args[0].slots[3], args[0].slots[1]), ir.Const{Value: 2}), div(add(args[0].slots[2], args[0].slots[0]), ir.Const{Value: 2})}
			} else {
				pivot = args[2].slots
			}
			sx, sy := args[1].slots[0], args[1].slots[1]
			result.slots = []ir.Expr{
				add(mul(sub(args[0].slots[0], pivot[1]), sy), pivot[1]),
				add(mul(sub(args[0].slots[1], pivot[0]), sx), pivot[0]),
				add(mul(sub(args[0].slots[2], pivot[1]), sy), pivot[1]),
				add(mul(sub(args[0].slots[3], pivot[0]), sx), pivot[0]),
			}
		}
	case "rect.expand", "rect.shrink":
		if require(0, 4) && require(1, 2) {
			x, y := args[1].slots[0], args[1].slots[1]
			if operation == "rect.shrink" {
				x, y = op(resource.RuntimeFunctionNegate, x), op(resource.RuntimeFunctionNegate, y)
			}
			result.slots = []ir.Expr{add(args[0].slots[0], y), add(args[0].slots[1], x), sub(args[0].slots[2], y), sub(args[0].slots[3], x)}
		}
	case "rect.toQuad":
		if require(0, 4) {
			t, r, b, left := args[0].slots[0], args[0].slots[1], args[0].slots[2], args[0].slots[3]
			result.slots = []ir.Expr{left, b, left, t, r, t, r, b}
		}
	case "rect.contains":
		if require(0, 4) && require(1, 2) {
			x, y := args[1].slots[0], args[1].slots[1]
			result.slots = []ir.Expr{op(resource.RuntimeFunctionAnd,
				op(resource.RuntimeFunctionAnd, op(resource.RuntimeFunctionGreaterOr, x, args[0].slots[3]), op(resource.RuntimeFunctionLessOr, x, args[0].slots[1])),
				op(resource.RuntimeFunctionAnd, op(resource.RuntimeFunctionGreaterOr, y, args[0].slots[2]), op(resource.RuntimeFunctionLessOr, y, args[0].slots[0])))}
		}
	case "quad.center":
		if require(0, 8) {
			result.slots = []ir.Expr{div(add(add(args[0].slots[0], args[0].slots[2]), add(args[0].slots[4], args[0].slots[6])), ir.Const{Value: 4}), div(add(add(args[0].slots[1], args[0].slots[3]), add(args[0].slots[5], args[0].slots[7])), ir.Const{Value: 4})}
		}
	case "quad.translate":
		if require(0, 8) && require(1, 2) {
			for i, value := range args[0].slots {
				result.slots = append(result.slots, add(value, args[1].slots[i%2]))
			}
		}
	case "quad.scale":
		if require(0, 8) && require(1, 1) {
			for _, value := range args[0].slots {
				result.slots = append(result.slots, mul(value, args[1].slots[0]))
			}
		}
	case "quad.scaleVec":
		if require(0, 8) && require(1, 2) {
			for index, value := range args[0].slots {
				result.slots = append(result.slots, mul(value, args[1].slots[index%2]))
			}
		}
	case "quad.scaleAbout", "quad.scaleCentered":
		if require(0, 8) && require(1, 2) && (operation == "quad.scaleCentered" || require(2, 2)) {
			var pivot []ir.Expr
			if operation == "quad.scaleCentered" {
				pivot = []ir.Expr{div(add(add(args[0].slots[0], args[0].slots[2]), add(args[0].slots[4], args[0].slots[6])), ir.Const{Value: 4}), div(add(add(args[0].slots[1], args[0].slots[3]), add(args[0].slots[5], args[0].slots[7])), ir.Const{Value: 4})}
			} else {
				pivot = args[2].slots
			}
			for index, value := range args[0].slots {
				axis := index % 2
				result.slots = append(result.slots, add(mul(sub(value, pivot[axis]), args[1].slots[axis]), pivot[axis]))
			}
		}
	case "quad.rotate":
		if require(0, 8) && require(1, 1) {
			for i := 0; i < 8; i += 2 {
				result.slots = append(result.slots, rotate(args[0].slots[i], args[0].slots[i+1], args[1].slots[0])...)
			}
		}
	case "quad.rotateAbout", "quad.rotateCentered":
		if require(0, 8) && require(1, 1) && (operation == "quad.rotateCentered" || require(2, 2)) {
			var pivot []ir.Expr
			if operation == "quad.rotateCentered" {
				pivot = []ir.Expr{div(add(add(args[0].slots[0], args[0].slots[2]), add(args[0].slots[4], args[0].slots[6])), ir.Const{Value: 4}), div(add(add(args[0].slots[1], args[0].slots[3]), add(args[0].slots[5], args[0].slots[7])), ir.Const{Value: 4})}
			} else {
				pivot = args[2].slots
			}
			for index := 0; index < 8; index += 2 {
				rotated := rotate(sub(args[0].slots[index], pivot[0]), sub(args[0].slots[index+1], pivot[1]), args[1].slots[0])
				result.slots = append(result.slots, add(rotated[0], pivot[0]), add(rotated[1], pivot[1]))
			}
		}
	case "quad.permute":
		if require(0, 8) && require(1, 1) {
			value := l.alloc("quad.permute", result.type_)
			exit := l.newBlock()
			blocks := []*ir.Block{l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock()}
			cases := make([]ir.SwitchCase, 4)
			for i := range blocks {
				cases[i] = ir.SwitchCase{Value: float64(i), Target: blocks[i].ID}
			}
			rotation := op(resource.RuntimeFunctionMod, args[1].slots[0], ir.Const{Value: 4})
			_ = l.builder.Switch(rotation, cases, blocks[0])
			orders := [4][4]int{{0, 1, 2, 3}, {3, 0, 1, 2}, {2, 3, 0, 1}, {1, 2, 3, 0}}
			for i, block := range blocks {
				l.setCurrent(block)
				var slots []ir.Expr
				for _, corner := range orders[i] {
					slots = append(slots, args[0].slots[corner*2:corner*2+2]...)
				}
				l.store(value, lowerValue{type_: result.type_, slots: slots}, n)
				l.jump(exit)
			}
			l.setCurrent(exit)
			result = value
		}
	case "quad.contains":
		if require(0, 8) && require(1, 2) {
			px, py := args[1].slots[0], args[1].slots[1]
			var inside ir.Expr = ir.Const{}
			for i := 0; i < 4; i++ {
				j := (i + 3) % 4
				xi, yi := args[0].slots[i*2], args[0].slots[i*2+1]
				xj, yj := args[0].slots[j*2], args[0].slots[j*2+1]
				straddles := op(resource.RuntimeFunctionNotEqual, op(resource.RuntimeFunctionGreater, yi, py), op(resource.RuntimeFunctionGreater, yj, py))
				intersection := add(div(mul(sub(xj, xi), sub(py, yi)), sub(yj, yi)), xi)
				crosses := op(resource.RuntimeFunctionAnd, straddles, op(resource.RuntimeFunctionLess, px, intersection))
				inside = op(resource.RuntimeFunctionNotEqual, inside, crosses)
			}
			result.slots = []ir.Expr{inside}
		}
	case "quad.top":
		if require(0, 8) {
			result.slots = []ir.Expr{div(add(args[0].slots[2], args[0].slots[4]), ir.Const{Value: 2}), div(add(args[0].slots[3], args[0].slots[5]), ir.Const{Value: 2})}
		}
	case "quad.right":
		if require(0, 8) {
			result.slots = []ir.Expr{div(add(args[0].slots[4], args[0].slots[6]), ir.Const{Value: 2}), div(add(args[0].slots[5], args[0].slots[7]), ir.Const{Value: 2})}
		}
	case "quad.bottom":
		if require(0, 8) {
			result.slots = []ir.Expr{div(add(args[0].slots[0], args[0].slots[6]), ir.Const{Value: 2}), div(add(args[0].slots[1], args[0].slots[7]), ir.Const{Value: 2})}
		}
	case "quad.left":
		if require(0, 8) {
			result.slots = []ir.Expr{div(add(args[0].slots[0], args[0].slots[2]), ir.Const{Value: 2}), div(add(args[0].slots[1], args[0].slots[3]), ir.Const{Value: 2})}
		}
	case "transform.identity":
		if len(args) == 0 {
			result.slots = identityTransform()
		}
	case "transform.translate":
		if require(0, 9) && require(1, 2) {
			result.slots = translateTransform(args[0].slots, args[1].slots[0], args[1].slots[1])
		}
	case "transform.scale":
		if require(0, 9) && require(1, 2) {
			result.slots = scaleTransform(args[0].slots, args[1].slots[0], args[1].slots[1])
		}
	case "transform.rotate":
		if require(0, 9) && require(1, 1) {
			result.slots = rotateTransform(args[0].slots, args[1].slots[0])
		}
	case "transform.compose", "transform.composeBefore":
		if require(0, 9) && require(1, 9) {
			if operation == "transform.compose" {
				result.slots = compose(args[0].slots, args[1].slots)
			} else {
				result.slots = compose(args[1].slots, args[0].slots)
			}
		}
	case "transform.scaleAbout":
		if require(0, 9) && require(1, 2) && require(2, 2) {
			result.slots = translateTransform(args[0].slots, op(resource.RuntimeFunctionNegate, args[2].slots[0]), op(resource.RuntimeFunctionNegate, args[2].slots[1]))
			result.slots = scaleTransform(result.slots, args[1].slots[0], args[1].slots[1])
			result.slots = translateTransform(result.slots, args[2].slots[0], args[2].slots[1])
		}
	case "transform.rotateAbout":
		if require(0, 9) && require(1, 1) && require(2, 2) {
			result.slots = translateTransform(args[0].slots, op(resource.RuntimeFunctionNegate, args[2].slots[0]), op(resource.RuntimeFunctionNegate, args[2].slots[1]))
			result.slots = rotateTransform(result.slots, args[1].slots[0])
			result.slots = translateTransform(result.slots, args[2].slots[0], args[2].slots[1])
		}
	case "transform.shearX", "transform.shearY":
		if require(0, 9) && require(1, 1) {
			if operation == "transform.shearX" {
				result.slots = shearXTransform(args[0].slots, args[1].slots[0])
			} else {
				result.slots = shearYTransform(args[0].slots, args[1].slots[0])
			}
		}
	case "transform.simplePerspectiveX", "transform.simplePerspectiveY":
		if require(0, 9) && require(1, 1) {
			if operation == "transform.simplePerspectiveX" {
				result.slots = simplePerspectiveXTransform(args[0].slots, args[1].slots[0])
			} else {
				result.slots = simplePerspectiveYTransform(args[0].slots, args[1].slots[0])
			}
		}
	case "transform.perspectiveX", "transform.perspectiveY", "transform.inversePerspectiveX", "transform.inversePerspectiveY":
		if require(0, 9) && require(1, 1) && require(2, 2) {
			switch operation {
			case "transform.perspectiveX":
				result.slots = perspectiveXTransform(args[0].slots, args[1].slots[0], args[2].slots)
			case "transform.perspectiveY":
				result.slots = perspectiveYTransform(args[0].slots, args[1].slots[0], args[2].slots)
			case "transform.inversePerspectiveX":
				result.slots = inversePerspectiveXTransform(args[0].slots, args[1].slots[0], args[2].slots)
			case "transform.inversePerspectiveY":
				result.slots = inversePerspectiveYTransform(args[0].slots, args[1].slots[0], args[2].slots)
			}
		}
	case "transform.normalize":
		if require(0, 9) {
			result.slots = normalizeTransform(args[0].slots)
		}
	case "transform.vec":
		if require(0, 9) && require(1, 2) {
			result.slots = transformVec(args[0].slots, args[1].slots[0], args[1].slots[1])
		}
	case "transform.quad":
		if require(0, 9) && require(1, 8) {
			for i := 0; i < 8; i += 2 {
				result.slots = append(result.slots, transformVec(args[0].slots, args[1].slots[i], args[1].slots[i+1])...)
			}
		}
	case "transform.rect":
		if require(0, 9) && require(1, 4) {
			quad := rectToQuad(args[1].slots)
			for index := 0; index < 8; index += 2 {
				result.slots = append(result.slots, transformVec(args[0].slots, quad[index], quad[index+1])...)
			}
		}
	case "invertibleTransform.identity":
		if len(args) == 0 {
			result.slots = append(identityTransform(), identityTransform()...)
		}
	case "invertibleTransform.translate", "invertibleTransform.scale", "invertibleTransform.scaleAbout", "invertibleTransform.rotate", "invertibleTransform.rotateAbout", "invertibleTransform.shearX", "invertibleTransform.shearY", "invertibleTransform.simplePerspectiveX", "invertibleTransform.simplePerspectiveY", "invertibleTransform.perspectiveX", "invertibleTransform.perspectiveY":
		if !require(0, 18) {
			break
		}
		forward, inverse := args[0].slots[:9], args[0].slots[9:]
		switch operation {
		case "invertibleTransform.translate":
			if require(1, 2) {
				forward = translateTransform(forward, args[1].slots[0], args[1].slots[1])
				inverse = compose(translateTransform(identityTransform(), op(resource.RuntimeFunctionNegate, args[1].slots[0]), op(resource.RuntimeFunctionNegate, args[1].slots[1])), inverse)
			}
		case "invertibleTransform.scale":
			if require(1, 2) {
				forward = scaleTransform(forward, args[1].slots[0], args[1].slots[1])
				inverse = compose(scaleTransform(identityTransform(), div(ir.Const{Value: 1}, args[1].slots[0]), div(ir.Const{Value: 1}, args[1].slots[1])), inverse)
			}
		case "invertibleTransform.scaleAbout":
			if require(1, 2) && require(2, 2) {
				forward = translateTransform(forward, op(resource.RuntimeFunctionNegate, args[2].slots[0]), op(resource.RuntimeFunctionNegate, args[2].slots[1]))
				forward = scaleTransform(forward, args[1].slots[0], args[1].slots[1])
				forward = translateTransform(forward, args[2].slots[0], args[2].slots[1])
				inverseScale := translateTransform(identityTransform(), op(resource.RuntimeFunctionNegate, args[2].slots[0]), op(resource.RuntimeFunctionNegate, args[2].slots[1]))
				inverseScale = scaleTransform(inverseScale, div(ir.Const{Value: 1}, args[1].slots[0]), div(ir.Const{Value: 1}, args[1].slots[1]))
				inverseScale = translateTransform(inverseScale, args[2].slots[0], args[2].slots[1])
				inverse = compose(inverseScale, inverse)
			}
		case "invertibleTransform.rotate":
			if require(1, 1) {
				forward = rotateTransform(forward, args[1].slots[0])
				inverse = compose(rotateTransform(identityTransform(), op(resource.RuntimeFunctionNegate, args[1].slots[0])), inverse)
			}
		case "invertibleTransform.rotateAbout":
			if require(1, 1) && require(2, 2) {
				forward = translateTransform(forward, op(resource.RuntimeFunctionNegate, args[2].slots[0]), op(resource.RuntimeFunctionNegate, args[2].slots[1]))
				forward = rotateTransform(forward, args[1].slots[0])
				forward = translateTransform(forward, args[2].slots[0], args[2].slots[1])
				inverseRotate := translateTransform(identityTransform(), op(resource.RuntimeFunctionNegate, args[2].slots[0]), op(resource.RuntimeFunctionNegate, args[2].slots[1]))
				inverseRotate = rotateTransform(inverseRotate, op(resource.RuntimeFunctionNegate, args[1].slots[0]))
				inverseRotate = translateTransform(inverseRotate, args[2].slots[0], args[2].slots[1])
				inverse = compose(inverseRotate, inverse)
			}
		case "invertibleTransform.shearX", "invertibleTransform.shearY":
			if require(1, 1) {
				if operation == "invertibleTransform.shearX" {
					forward = shearXTransform(forward, args[1].slots[0])
					inverse = compose(shearXTransform(identityTransform(), op(resource.RuntimeFunctionNegate, args[1].slots[0])), inverse)
				} else {
					forward = shearYTransform(forward, args[1].slots[0])
					inverse = compose(shearYTransform(identityTransform(), op(resource.RuntimeFunctionNegate, args[1].slots[0])), inverse)
				}
			}
		case "invertibleTransform.simplePerspectiveX", "invertibleTransform.simplePerspectiveY":
			if require(1, 1) {
				if operation == "invertibleTransform.simplePerspectiveX" {
					forward = simplePerspectiveXTransform(forward, args[1].slots[0])
					inverse = compose(simplePerspectiveXTransform(identityTransform(), op(resource.RuntimeFunctionNegate, args[1].slots[0])), inverse)
				} else {
					forward = simplePerspectiveYTransform(forward, args[1].slots[0])
					inverse = compose(simplePerspectiveYTransform(identityTransform(), op(resource.RuntimeFunctionNegate, args[1].slots[0])), inverse)
				}
			}
		case "invertibleTransform.perspectiveX", "invertibleTransform.perspectiveY":
			if require(1, 1) && require(2, 2) {
				if operation == "invertibleTransform.perspectiveX" {
					forward = perspectiveXTransform(forward, args[1].slots[0], args[2].slots)
					inverse = compose(inversePerspectiveXTransform(identityTransform(), args[1].slots[0], args[2].slots), inverse)
				} else {
					forward = perspectiveYTransform(forward, args[1].slots[0], args[2].slots)
					inverse = compose(inversePerspectiveYTransform(identityTransform(), args[1].slots[0], args[2].slots), inverse)
				}
			}
		}
		result.slots = append(append([]ir.Expr(nil), forward...), inverse...)
	case "invertibleTransform.normalize":
		if require(0, 18) {
			result.slots = append(normalizeTransform(args[0].slots[:9]), normalizeTransform(args[0].slots[9:])...)
		}
	case "invertibleTransform.compose", "invertibleTransform.composeBefore":
		if require(0, 18) && require(1, 18) {
			left, right := args[0].slots, args[1].slots
			if operation == "invertibleTransform.composeBefore" {
				left, right = right, left
			}
			result.slots = append(compose(left[:9], right[:9]), compose(right[9:], left[9:])...)
		}
	case "invertibleTransform.vec", "invertibleTransform.inverseVec":
		if require(0, 18) && require(1, 2) {
			matrix := args[0].slots[:9]
			if operation == "invertibleTransform.inverseVec" {
				matrix = args[0].slots[9:]
			}
			result.slots = transformVec(matrix, args[1].slots[0], args[1].slots[1])
		}
	case "invertibleTransform.quad", "invertibleTransform.inverseQuad":
		if require(0, 18) && require(1, 8) {
			matrix := args[0].slots[:9]
			if operation == "invertibleTransform.inverseQuad" {
				matrix = args[0].slots[9:]
			}
			for index := 0; index < 8; index += 2 {
				result.slots = append(result.slots, transformVec(matrix, args[1].slots[index], args[1].slots[index+1])...)
			}
		}
	case "invertibleTransform.rect", "invertibleTransform.inverseRect":
		if require(0, 18) && require(1, 4) {
			matrix := args[0].slots[:9]
			if operation == "invertibleTransform.inverseRect" {
				matrix = args[0].slots[9:]
			}
			quad := rectToQuad(args[1].slots)
			for index := 0; index < 8; index += 2 {
				result.slots = append(result.slots, transformVec(matrix, quad[index], quad[index+1])...)
			}
		}
	case "transform.perspectiveApproach":
		if require(0, 1) && require(1, 1) {
			distance := op(resource.RuntimeFunctionMax, op(resource.RuntimeFunctionLerp, args[0].slots[0], ir.Const{Value: 1}, args[1].slots[0]), ir.Const{Value: 1e-6})
			result.slots = []ir.Expr{op(resource.RuntimeFunctionRemap, div(ir.Const{Value: 1}, args[0].slots[0]), ir.Const{Value: 1}, ir.Const{}, ir.Const{Value: 1}, div(ir.Const{Value: 1}, distance))}
		}
	default:
		l.errorAt(n, "unknown aggregate recipe %s", operation)
	}
	if len(result.slots) != irTypeOf(result.type_).Slots {
		l.errorAt(n, "aggregate recipe %s returned %d slots; expected %d", operation, len(result.slots), irTypeOf(result.type_).Slots)
	}
	return result
}

func (l *lowerer) inlineStaticCallable(call *ast.CallExpr, callable *staticCallable, args []callArgument) lowerValue {
	if len(callable.substitutions) != 0 {
		l.typeSubstitutions = append(l.typeSubstitutions, callable.substitutions)
		defer func() { l.typeSubstitutions = l.typeSubstitutions[:len(l.typeSubstitutions)-1] }()
	}
	if callable.intrinsic != nil {
		return callable.intrinsic(call, callable.receiver, args)
	}
	if callable.tag.type_ != nil {
		return l.inlineCallableAlternatives(call, callable, args)
	}
	if callable.yield != nil {
		return l.inlineRangeYield(call, callable.yield, args)
	}
	if callable.iterator != nil || callable.streamIter != nil || callable.touchIter != nil {
		if len(args) != 1 || !isAllowedIteratorYield(args[0].callable) {
			l.errorAt(call, "%s", scopeIteratorDirectCallError())
			return zeroValue(l.typeOf(call))
		}
	}
	if callable.iterator != nil {
		l.settle(call, func() { l.inlineContainerIterator(call, callable.iterator, args) })
		return lowerValue{}
	}
	if callable.streamIter != nil {
		l.settle(call, func() { l.inlineStreamIterator(call, callable.streamIter, args) })
		return lowerValue{}
	}
	if callable.touchIter != nil {
		l.settle(call, func() { l.inlineTouchIterator(call, callable.touchIter, args) })
		return lowerValue{}
	}
	if callable.interfaceMethod != nil {
		return l.inlineInterfaceMethodExpression(call, callable.interfaceMethod, args)
	}
	if callable.literal != nil {
		return l.inlineLiteralArguments(call, callable, args)
	}
	if callable.function != nil {
		if callable.receiver != nil {
			receiver := l.valueReceiver(call, callable.function, callable.receiver.value, nil)
			args = append([]callArgument{{value: receiver}}, args...)
		} else if callable.index != nil && len(args) != 0 {
			receiver := l.valueReceiver(call, callable.function, l.methodReceiver(call, callable.function, args[0].value, callable.index), callable.index)
			args = append([]callArgument{{value: receiver}}, args[1:]...)
		}
		return l.inlineCallArgumentsAs(call, callable.function, args, callable.resultType)
	}
	l.errorAt(call, "static callable has no function body")
	return zeroValue(l.typeOf(call))
}

func (l *lowerer) inlineInterfaceMethodExpression(call *ast.CallExpr, method *types.Func, args []callArgument) lowerValue {
	if len(args) == 0 || args[0].callable != nil {
		l.errorAt(call, "interface method expression %s requires an explicit receiver", method.FullName())
		return zeroValue(l.typeOf(call))
	}
	receiver := args[0].value
	remaining := args[1:]
	if receiver.interface_ != nil {
		return l.inlineInterfaceMethodAlternatives(call, method, receiver, remaining)
	}
	if receiver.poisoned {
		return l.placeholderValue(l.typeOf(call), call)
	}
	if receiver.type_ == nil || isInterfaceType(receiver.type_) {
		if receiver.nilPointer {
			return l.nilInterfaceCall(call)
		}
		l.errorAt(call, "interface method expression %s requires a finite concrete receiver", method.FullName())
		return zeroValue(l.typeOf(call))
	}
	return l.callConcreteMethod(call, method, receiver, remaining)
}

func (l *lowerer) extendContainerCall(n *ast.CallExpr, fn *types.Func) lowerValue {
	if len(n.Args) != 1 {
		l.errorAt(n, "VarArray.Extend requires one sequence")
		return lowerValue{}
	}
	selector, ok := n.Fun.(*ast.SelectorExpr)
	if !ok {
		l.errorAt(n, "VarArray.Extend requires a method receiver")
		return lowerValue{}
	}
	receiver := l.callReceiver(selector, fn)
	sequence, ok := l.staticCallable(n.Args[0])
	if !ok {
		l.errorAt(n.Args[0], "VarArray.Extend sequence must be statically callable")
		return lowerValue{}
	}
	return l.dispatchContainerValue(n, receiver, func(alternative lowerValue) lowerValue {
		return l.extendContainerValue(n, alternative, sequence)
	})
}

func (l *lowerer) extendContainerValue(n *ast.CallExpr, receiver lowerValue, sequence *staticCallable) lowerValue {
	if receiver.container == nil || receiver.container.kind != "VarArray" {
		l.errorAt(n, "VarArray.Extend receiver has no container backing")
		return lowerValue{}
	}
	c := receiver.container
	bufferSize := l.allocZeroed("container.extend.size", types.Typ[types.Int], n)
	backing := l.builder.NewLocal("container.extend.data", ir.Type{Name: "container.extend.backing", Slots: c.capacity * c.stride})
	first, _ := ir.Places(backing)[0].(ir.LocalPlace)
	buffer := lowerValue{
		type_:     receiver.type_,
		slots:     append(append([]ir.Expr(nil), bufferSize.slots...), backing.Slots...),
		places:    append(append([]ir.Place(nil), bufferSize.places...), ir.Places(backing)...),
		container: &containerValue{kind: "VarArray", capacity: c.capacity, stride: c.stride, element: c.element, dataLocal: &first},
	}
	yield := &staticCallable{isExtendYield: true, intrinsic: func(call *ast.CallExpr, _ *callArgument, arguments []callArgument) lowerValue {
		if len(arguments) != 1 || arguments[0].callable != nil {
			l.errorAt(call, "VarArray.Extend sequence must yield one value")
			return scalarValue(ir.Const{}, types.Typ[types.Bool])
		}
		condition := l.pure(resource.RuntimeFunctionLess, call, buffer.slots[0], ir.Const{Value: float64(c.capacity)})
		l.guardWith(call, condition, "VarArray.Extend sequence exceeds receiver capacity", true)
		l.store(l.containerElement(call, buffer.container, buffer.slots[0], 0, c.stride, c.element), arguments[0].value, call)
		l.store(l.containerSizeValue(buffer), scalarValue(l.pure(resource.RuntimeFunctionAdd, call, buffer.slots[0], ir.Const{Value: 1}), types.Typ[types.Int]), call)
		return scalarValue(ir.Const{Value: 1}, types.Typ[types.Bool])
	}}
	l.inlineStaticCallable(n, sequence, []callArgument{{callable: yield}})
	originalSize := l.materialize("container.extend.originalSize", l.containerSizeValue(receiver), n)
	total := l.pure(resource.RuntimeFunctionAdd, n, originalSize.slots[0], buffer.slots[0])
	l.guardWith(n, l.pure(resource.RuntimeFunctionLessOr, n, total, ir.Const{Value: float64(c.capacity)}), "VarArray.Extend exceeds receiver capacity", true)
	index := l.allocZeroed("container.extend.index", types.Typ[types.Int], n)
	header, body, exit := l.newBlock(), l.newBlock(), l.newBlock()
	l.jump(header)
	l.setCurrent(header)
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionLess, n, index.slots[0], buffer.slots[0]), body, exit)
	l.setCurrent(body)
	destination := l.pure(resource.RuntimeFunctionAdd, n, originalSize.slots[0], index.slots[0])
	value := l.containerElement(n, buffer.container, index.slots[0], 0, c.stride, c.element)
	l.store(l.containerElement(n, c, destination, 0, c.stride, c.element), value, n)
	l.store(index, scalarValue(l.pure(resource.RuntimeFunctionAdd, n, index.slots[0], ir.Const{Value: 1}), types.Typ[types.Int]), n)
	l.jump(header)
	l.setCurrent(exit)
	l.store(l.containerSizeValue(receiver), scalarValue(total, types.Typ[types.Int]), n)
	return lowerValue{}
}

func (l *lowerer) streamHas(node ast.Node, receiver lowerValue, key ir.Expr) ir.Expr {
	return l.builder.RuntimeCall(resource.RuntimeFunctionStreamHas, []ir.Expr{receiver.slots[0], key}, irTypeOf(types.Typ[types.Bool]), false, sourcePos(l.pkg, node.Pos()))
}

func (l *lowerer) streamKey(node ast.Node, receiver lowerValue, key ir.Expr, next bool) ir.Expr {
	function := resource.RuntimeFunctionStreamGetPreviousKey
	if next {
		function = resource.RuntimeFunctionStreamGetNextKey
	}
	return l.builder.RuntimeCall(function, []ir.Expr{receiver.slots[0], key}, irTypeOf(types.Typ[types.Float64]), false, sourcePos(l.pkg, node.Pos()))
}

func (l *lowerer) streamValueAt(node ast.Node, receiver lowerValue, key ir.Expr, resultType types.Type) lowerValue {
	result := lowerValue{type_: resultType, slots: make([]ir.Expr, len(receiver.slots))}
	for index, id := range receiver.slots {
		result.slots[index] = l.builder.RuntimeCall(resource.RuntimeFunctionStreamGetValue, []ir.Expr{id, key}, ir.Type{Name: "stream.value", Slots: 1}, false, sourcePos(l.pkg, node.Pos()))
	}
	return result
}

func (l *lowerer) touchValue(node ast.Node, index ir.Expr, touchType types.Type, checked bool) lowerValue {
	if checked {
		count := ir.Load{Place: l.memory("RuntimeUpdate", ir.Const{}, 0, 3, true, false, node)}
		valid := l.pure(resource.RuntimeFunctionAnd, node,
			l.pure(resource.RuntimeFunctionGreaterOr, node, index, ir.Const{}),
			l.pure(resource.RuntimeFunctionLess, node, index, count))
		l.guard(node, valid)
	}
	slots := l.runtimeTypeOf(touchType).Slots
	result := lowerValue{type_: touchType, slots: make([]ir.Expr, slots), places: make([]ir.Place, slots)}
	for slot := range slots {
		place := l.memory("RuntimeTouch", index, slots, slot, true, false, node)
		result.places[slot], result.slots[slot] = place, ir.Load{Place: place}
	}
	return result
}

func (l *lowerer) inlineTouchIterator(call *ast.CallExpr, iterator *touchIterator, args []callArgument) lowerValue {
	if len(args) != 1 || args[0].callable == nil {
		l.errorAt(call, "touch iterator requires one yield callable")
		return lowerValue{}
	}
	count := l.materialize("touch.iterator.count", scalarValue(ir.Load{Place: l.memory("RuntimeUpdate", ir.Const{}, 0, 3, true, false, call)}, types.Typ[types.Int]), call)
	index := l.allocZeroed("touch.iterator.index", types.Typ[types.Int], call)
	header, body, advance, exit := l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock()
	l.jump(header)
	l.setCurrent(header)
	_ = l.builder.Branch(l.pure(resource.RuntimeFunctionLess, call, index.slots[0], count.slots[0]), body, exit)
	l.setCurrent(body)
	yielded := []callArgument{{value: l.touchValue(call, index.slots[0], iterator.touchType, false)}}
	if iterator.index {
		yielded = append([]callArgument{{value: scalarValue(index.slots[0], types.Typ[types.Int])}}, yielded...)
	}
	keepGoing := l.inlineStaticCallable(call, args[0].callable, yielded)
	if len(keepGoing.slots) != 1 {
		l.errorAt(call, "touch iterator yield must return bool")
		l.jump(exit)
		l.setCurrent(exit)
		return lowerValue{}
	}
	_ = l.builder.Branch(keepGoing.slots[0], advance, exit)
	l.setCurrent(advance)
	l.store(index, scalarValue(l.pure(resource.RuntimeFunctionAdd, call, index.slots[0], ir.Const{Value: 1}), types.Typ[types.Int]), call)
	l.jump(header)
	l.setCurrent(exit)
	return lowerValue{}
}

func (l *lowerer) inlineStreamIterator(call *ast.CallExpr, iterator *streamIterator, args []callArgument) lowerValue {
	if len(args) != 1 || args[0].callable == nil {
		l.errorAt(call, "stream iterator requires one yield callable")
		return lowerValue{}
	}
	if l.mode != mode.ModeWatch {
		l.errorAt(call, "stream iterators are only available in watch mode")
		return lowerValue{}
	}
	start := iterator.start
	var end ir.Expr
	if iterator.frame {
		now := ir.Load{Place: l.memory("RuntimeUpdate", ir.Const{}, 0, 0, true, false, call)}
		delta := ir.Load{Place: l.memory("RuntimeUpdate", ir.Const{}, 0, 1, true, false, call)}
		start = l.pure(resource.RuntimeFunctionSubtract, call, now, delta)
		end = now
	}
	current := l.alloc("stream.iterator.key", types.Typ[types.Float64])
	first := l.streamKey(call, iterator.receiver, start, !iterator.desc)
	if !iterator.frame {
		first = l.pure(resource.RuntimeFunctionIf, call, l.streamHas(call, iterator.receiver, start), start, first)
	}
	l.store(current, scalarValue(first, types.Typ[types.Float64]), call)
	header, body, advance, exit := l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock()
	l.jump(header)
	l.setCurrent(header)
	condition := l.streamHas(call, iterator.receiver, current.slots[0])
	if iterator.frame {
		condition = l.pure(resource.RuntimeFunctionAnd, call, condition, l.pure(resource.RuntimeFunctionLessOr, call, current.slots[0], end))
	}
	_ = l.builder.Branch(condition, body, exit)
	l.setCurrent(body)
	streamNamed, _ := namedType(iterator.receiver.type_)
	valueType := streamNamed.TypeArgs().At(0)
	value := l.streamValueAt(call, iterator.receiver, current.slots[0], valueType)
	var yielded []callArgument
	switch iterator.kind {
	case "items":
		yielded = []callArgument{{value: scalarValue(current.slots[0], types.Typ[types.Float64])}, {value: value}}
	case "keys":
		yielded = []callArgument{{value: scalarValue(current.slots[0], types.Typ[types.Float64])}}
	case "values":
		yielded = []callArgument{{value: value}}
	}
	keepGoing := l.inlineStaticCallable(call, args[0].callable, yielded)
	if len(keepGoing.slots) != 1 {
		l.errorAt(call, "stream iterator yield must return bool")
		l.jump(exit)
		l.setCurrent(exit)
		return lowerValue{}
	}
	_ = l.builder.Branch(keepGoing.slots[0], advance, exit)
	l.setCurrent(advance)
	next := l.streamKey(call, iterator.receiver, current.slots[0], !iterator.desc)
	progress := l.pure(resource.RuntimeFunctionGreater, call, next, current.slots[0])
	if iterator.desc {
		progress = l.pure(resource.RuntimeFunctionLess, call, next, current.slots[0])
	}
	progressBlock := l.newBlock()
	_ = l.builder.Branch(progress, progressBlock, exit)
	l.setCurrent(progressBlock)
	l.store(current, scalarValue(next, types.Typ[types.Float64]), call)
	l.jump(header)
	l.setCurrent(exit)
	return lowerValue{}
}

func (l *lowerer) inlineContainerIterator(call *ast.CallExpr, iterator *containerIterator, args []callArgument) lowerValue {
	if len(args) != 1 || args[0].callable == nil {
		l.errorAt(call, "container iterator requires one yield callable")
		return lowerValue{}
	}
	index := l.allocZeroed("container.iterator.index", types.Typ[types.Int], call)
	if iterator.desc {
		l.store(index, scalarValue(l.pure(resource.RuntimeFunctionSubtract, call, iterator.receiver.slots[0], ir.Const{Value: 1}), types.Typ[types.Int]), call)
	}
	header, body, exit := l.newBlock(), l.newBlock(), l.newBlock()
	l.jump(header)
	l.setCurrent(header)
	condition := l.pure(resource.RuntimeFunctionLess, call, index.slots[0], iterator.receiver.slots[0])
	if iterator.desc {
		condition = l.pure(resource.RuntimeFunctionGreaterOr, call, index.slots[0], ir.Const{})
	}
	_ = l.builder.Branch(condition, body, exit)
	l.setCurrent(body)
	values := make([]callArgument, 0, len(iterator.offsets)+1)
	if iterator.index {
		values = append(values, callArgument{value: scalarValue(index.slots[0], types.Typ[types.Int])})
	}
	for i, offset := range iterator.offsets {
		size := l.runtimeTypeOf(types.NewArray(iterator.types[i], 1)).Slots
		values = append(values, callArgument{value: l.containerElement(call, iterator.receiver.container, index.slots[0], offset, size, iterator.types[i])})
	}
	keepGoing := l.inlineStaticCallable(call, args[0].callable, values)
	next, stop := l.newBlock(), l.newBlock()
	if len(keepGoing.slots) != 1 {
		l.errorAt(call, "container iterator yield must return bool")
		l.jump(exit)
		l.setCurrent(exit)
		return lowerValue{}
	}
	_ = l.builder.Branch(keepGoing.slots[0], next, stop)
	l.setCurrent(next)
	advance := resource.RuntimeFunctionAdd
	if iterator.desc {
		advance = resource.RuntimeFunctionSubtract
	}
	l.store(index, lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{l.pure(advance, call, index.slots[0], ir.Const{Value: 1})}}, call)
	l.jump(header)
	l.setCurrent(stop)
	l.jump(exit)
	l.setCurrent(exit)
	return lowerValue{}
}

func (l *lowerer) inlineCallableAlternatives(call *ast.CallExpr, callable *staticCallable, args []callArgument) lowerValue {
	resultType := l.typeOf(call)
	if isFunctionType(resultType) || isContainerType(resultType) || isPointerType(resultType) {
		l.errorAt(call, "runtime callable selection cannot return compile-time-only values")
		return zeroValue(resultType)
	}
	if len(callable.targets(l, call)) == 0 {
		l.terminateRuntime(call, "call of nil function")
		l.setCurrent(l.newBlock())
		return zeroValue(resultType)
	}
	valid := l.pure(resource.RuntimeFunctionAnd, call,
		l.pure(resource.RuntimeFunctionGreaterOr, call, callable.tag.slots[0], ir.Const{}),
		l.pure(resource.RuntimeFunctionLess, call, callable.tag.slots[0], ir.Const{Value: float64(len(callable.alternatives))}))
	l.guardWith(call, valid, "call of nil function", true)
	var result lowerValue
	if resultType != nil {
		result = l.allocZeroed("callable.result", resultType, call)
	}
	merge := l.newBlock()
	invalid := l.newBlock()
	blocks := make([]*ir.Block, len(callable.alternatives))
	cases := make([]ir.SwitchCase, len(blocks))
	for i := range blocks {
		blocks[i] = l.newBlock()
		cases[i] = ir.SwitchCase{Value: float64(i), Target: blocks[i].ID}
	}
	_ = l.builder.Switch(callable.tag.slots[0], cases, invalid)
	for i, alternative := range callable.alternatives {
		l.setCurrent(blocks[i])
		value := l.inlineStaticCallable(call, alternative, args)
		if resultType != nil {
			if value.type_ == nil {
				value.type_ = resultType
			}
			l.store(result, value, call)
		}
		l.jump(merge)
	}
	l.setCurrent(invalid)
	_ = l.builder.MarkUnreachable()
	l.setCurrent(merge)
	return result
}

func (l *lowerer) inlineRangeYield(call *ast.CallExpr, yield *rangeYield, args []callArgument) lowerValue {
	statement := yield.statement
	targets := []ast.Expr{}
	if statement.Key != nil {
		targets = append(targets, statement.Key)
	}
	if statement.Value != nil {
		targets = append(targets, statement.Value)
	}
	if len(args) < len(targets) {
		l.errorAt(call, "range-over-func yielded %d values; expected %d", len(args), len(targets))
		return lowerValue{type_: types.Typ[types.Bool], slots: []ir.Expr{ir.Const{}}}
	}
	if len(yield.active.slots) == 1 {
		l.guardWith(call, yield.active.slots[0], "range-over-func producer called yield after it returned false", false)
	}
	yield.firstBlock = len(l.builder.Function().Blocks)
	restore := l.enterRangeBody(yield)
	var yielded *types.Tuple // nil for a loop over a container
	if sequence, ok := l.typeOf(statement.X).Underlying().(*types.Signature); ok {
		yielded = sequence.Params().At(0).Type().Underlying().(*types.Signature).Params()
	}
	for i, target := range targets {
		if args[i].callable != nil {
			l.errorAt(call, "range-over-func cannot yield callable values")
			continue
		}
		value := args[i].value
		if yielded != nil && value.interface_ == nil {
			if parameter := l.resolveType(yielded.At(i).Type()); isInterfaceType(parameter) {
				value = l.storeInterfaceValue(l.newInterfaceVarValue("range.value", parameter, call), value, call)
			}
		}
		// Unlike a loop over an array, Go assigns these one after the other.
		l.assignRangeValue(target, statement.Tok, value)
	}
	defer l.renewGotoTargets(yield.owner, statement.Body)()
	result := l.alloc("range.yield", types.Typ[types.Bool])
	continued, broken, merge := l.newBlock(), l.newBlock(), l.newBlock()
	yield.stopped = broken
	restoreLabel := l.pushLabel(yield.label, broken, continued)
	l.breaks = append(l.breaks, broken)
	l.continues = append(l.continues, continued)
	l.dynamic(func() { l.stmts(statement.Body.List) })
	l.jump(continued)
	l.breaks = l.breaks[:len(l.breaks)-1]
	l.continues = l.continues[:len(l.continues)-1]
	restoreLabel()
	restore()
	l.setCurrent(continued)
	l.store(result, lowerValue{type_: types.Typ[types.Bool], slots: []ir.Expr{ir.Const{Value: 1}}}, call)
	l.jump(merge)
	l.setCurrent(broken)
	if len(yield.active.places) == 1 {
		l.store(yield.active, lowerValue{type_: types.Typ[types.Bool], slots: []ir.Expr{ir.Const{}}}, call)
	}
	l.store(result, lowerValue{type_: types.Typ[types.Bool], slots: []ir.Expr{ir.Const{}}}, call)
	l.jump(merge)
	l.setCurrent(merge)
	return result
}

// enterRangeBody goes from an iterator function back to the function with the loop.
func (l *lowerer) enterRangeBody(yield *rangeYield) func() {
	pkg, labels, callStack, activeFrameIdx := l.pkg, l.labels, l.callStack, l.activeFrameIdx
	l.pkg, l.labels, l.callStack, l.activeFrameIdx = yield.pkg, yield.labels, yield.callStack, yield.activeFrameIdx
	l.frames, l.yields = append(l.frames, yield.owner), append(l.yields, yield)
	return func() {
		l.frames, l.yields = l.frames[:len(l.frames)-1], l.yields[:len(l.yields)-1]
		l.pkg, l.labels, l.callStack, l.activeFrameIdx = pkg, labels, callStack, activeFrameIdx
	}
}

// rangeFunc lowers a loop over an iterator function.
func (l *lowerer) rangeFunc(n *ast.RangeStmt, label string, callable *staticCallable) {
	yield := &rangeYield{
		statement: n, label: label, owner: l.frames[len(l.frames)-1], pkg: l.pkg,
		labels: maps.Clone(l.labels), callStack: maps.Clone(l.callStack), activeFrameIdx: maps.Clone(l.activeFrameIdx),
	}
	yield.active = l.allocZeroed("range.yield.active", types.Typ[types.Bool], n)
	l.store(yield.active, scalarValue(ir.Const{Value: 1}, types.Typ[types.Bool]), n)
	if leavesLoop(n, label) && l.runsAfterYield(callable) {
		yield.exit = l.allocZeroed("range.exit", types.Typ[types.Int], n)
	}
	l.inlineStaticCallable(&ast.CallExpr{Fun: n.X}, callable, []callArgument{{callable: &staticCallable{yield: yield}}})
	if len(yield.exits) == 0 {
		return
	}
	done, blocks, cases := l.newBlock(), make([]*ir.Block, len(yield.exits)), make([]ir.SwitchCase, len(yield.exits))
	for index := range yield.exits {
		blocks[index] = l.newBlock()
		cases[index] = ir.SwitchCase{Value: float64(index + 1), Target: blocks[index].ID}
	}
	_ = l.builder.Switch(yield.exit.slots[0], cases, done)
	for index, exit := range yield.exits {
		l.setCurrent(blocks[index])
		l.leave(exit, n)
	}
	l.setCurrent(done)
}

// leave goes to exit. If that ends a loop over an iterator function, the iterator
// finishes first: its yield returns false, and rangeFunc goes on to exit.
func (l *lowerer) leave(exit loopExit, node ast.Node) {
	if l.current() == nil || l.current().Terminator != nil {
		return
	}
	for index := len(l.yields) - 1; index >= 0 && exit.target.ID < l.yields[index].firstBlock; index-- {
		yield := l.yields[index]
		if len(yield.exit.places) == 0 {
			continue
		}
		number := slices.Index(yield.exits, exit)
		if number < 0 {
			number = len(yield.exits)
			yield.exits = append(yield.exits, exit)
		}
		l.store(yield.exit, scalarValue(ir.Const{Value: float64(number + 1)}, types.Typ[types.Int]), node)
		l.jump(yield.stopped)
		return
	}
	if exit.returning != nil {
		l.returnJump(exit.returning)
		return
	}
	l.jump(exit.target)
}

// leavesLoop reports whether a loop body has a statement that goes somewhere else
// than to the next pass or behind the loop.
func leavesLoop(n *ast.RangeStmt, label string) bool {
	returns, inside, used := false, map[string]bool{}, map[string]bool{}
	ast.Inspect(n.Body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			returns = true
		case *ast.LabeledStmt:
			inside[node.Label.Name] = true
		case *ast.BranchStmt:
			if node.Label != nil && (node.Label.Name != label || node.Tok == token.GOTO) {
				used[node.Label.Name] = true
			}
		}
		return true
	})
	maps.DeleteFunc(used, func(name string, _ bool) bool { return inside[name] })
	return returns || len(used) != 0
}

// runsAfterYield reports whether an iterator function can run code after yield
// returned false. "if !yield(v) { return }" runs none in a function without defer.
func (l *lowerer) runsAfterYield(callable *staticCallable) bool {
	if len(callable.alternatives) != 0 {
		return slices.ContainsFunc(callable.alternatives, l.runsAfterYield)
	}
	var pkg *packages.Package
	var function *ast.FuncType
	var body *ast.BlockStmt
	if callable.literal != nil {
		pkg, function, body = callable.pkg, callable.literal.Type, callable.literal.Body
	} else if callable.function != nil {
		pkg = l.packages[callable.function.Pkg()]
		if declaration := findFuncDecl(pkg, callable.function); declaration != nil {
			function, body = declaration.Type, declaration.Body
		}
	} else if callable.interfaceMethod == nil {
		return false
	}
	if pkg == nil || body == nil || len(function.Params.List) != 1 || len(function.Params.List[0].Names) != 1 {
		return true
	}
	yield := pkg.TypesInfo.Defs[function.Params.List[0].Names[0]]
	deferred, uses := false, 0
	ast.Inspect(body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.DeferStmt:
			deferred = true
		case *ast.Ident:
			if pkg.TypesInfo.Uses[node] == yield {
				uses++
			}
		}
		return true
	})
	ast.Inspect(body, func(node ast.Node) bool {
		if _, literal := node.(*ast.FuncLit); literal {
			return false
		}
		if statement, ok := node.(*ast.IfStmt); ok && len(statement.Body.List) == 1 {
			_, returns := statement.Body.List[0].(*ast.ReturnStmt)
			if condition, ok := statement.Cond.(*ast.UnaryExpr); ok && returns && condition.Op == token.NOT {
				if call, ok := condition.X.(*ast.CallExpr); ok && calledObject(pkg, call.Fun) == yield {
					uses--
				}
			}
		}
		return true
	})
	return deferred || uses != 0
}

func (l *lowerer) inlineLiteralArguments(call *ast.CallExpr, callable *staticCallable, args []callArgument) lowerValue {
	if len(l.inlineCalls) >= 256 {
		l.errorAt(call, "closure inline depth exceeds 256 calls")
		return zeroValue(l.typeOf(call))
	}
	if !l.checkExpansionLimit(call) {
		return l.placeholderValue(l.typeOf(call), call)
	}
	literal := callable.literal
	oldPkg := l.pkg
	if callable.pkg != nil {
		l.pkg = callable.pkg
	}
	defer func() { l.pkg = oldPkg }()
	sig, ok := l.typeOf(literal).Underlying().(*types.Signature)
	if !ok {
		l.errorAt(call, "immediate closure has no static signature")
		return lowerValue{}
	}
	recursionKey, prevFrameIdx, active, recOK := l.checkRecursion(call, literal, false, sig, args)
	if !recOK {
		return l.placeholderValue(l.resolveType(typeWithin(oldPkg, call)), call)
	}
	if !l.checkFuncScopeLiteral(l.pkg, literal, sig) {
		return l.placeholderValue(l.resolveType(typeWithin(oldPkg, call)), call)
	}
	if active {
		l.callStack[recursionKey] = true
	}
	l.callStack[literal] = true
	defer func() {
		if active {
			delete(l.callStack, recursionKey)
		} else {
			delete(l.callStack, literal)
		}
	}()
	l.beginInlineLocalScope()
	frame := &lowerFrame{
		pkg:  l.pkg,
		vars: cloneValueBindings(callable.captures), callables: cloneCallableBindings(callable.callables),
		isHelper: true, start: l.callStart(), returnBlock: l.newBlock(),
	}
	l.prepareControlFlow(frame, literal.Body)
	l.prepareDeferredCalls(frame, literal.Body)
	l.prepareCallableMutability(frame, literal.Body)
	l.prepareValueParameterUsage(frame, literal.Body)
	resultType := callable.resultType
	if resultType == nil {
		resultType = l.resolveType(typeWithin(oldPkg, call))
	}
	if !namedResults(literal.Type) {
		l.newFrameResult(frame, "closure", resultType, call)
	}
	l.activeFrameIdx[literal] = len(l.frames)
	l.frames = append(l.frames, frame)
	l.inlineCalls = append(l.inlineCalls, inlineCallSite{function: "immediate closure", pos: sourcePos(l.pkg, call.Pos())})
	defer func() {
		if active {
			l.activeFrameIdx[literal] = prevFrameIdx
		} else {
			delete(l.activeFrameIdx, literal)
		}
		l.inlineCalls = l.inlineCalls[:len(l.inlineCalls)-1]
		l.frames = l.frames[:len(l.frames)-1]
	}()
	l.declareResults(frame, literal.Type.Results)
	arg := 0
	parameterIndex := 0
	for fieldIndex, field := range literal.Type.Params.List {
		if len(field.Names) == 0 {
			arg++
			parameterIndex++
			continue
		}
		for _, name := range field.Names {
			if sig.Variadic() && fieldIndex == len(literal.Type.Params.List)-1 {
				obj, _ := l.pkg.TypesInfo.Defs[name].(*types.Var)
				parameterType := l.resolveType(obj.Type())
				l.bindVariadic(obj, parameterType, args[arg:], call)
				arg = len(args)
				parameterIndex++
				continue
			}
			if arg >= len(args) {
				l.errorAt(call, "immediate closure argument count mismatch")
				break
			}
			if obj, ok := l.pkg.TypesInfo.Defs[name].(*types.Var); ok {
				if isFunctionType(l.resolveType(obj.Type())) {
					if args[arg].callable == nil {
						l.errorAt(call, "function parameter %s requires a static callable", name.Name)
					} else {
						l.bindCallable(obj, l.callableBinding(obj, name.Name, args[arg].callable, call))
					}
				} else {
					l.bindParameter(obj, args[arg].value, name.Name, call)
				}
			}
			arg++
			parameterIndex++
		}
	}
	minimumArgs := sig.Params().Len()
	if sig.Variadic() {
		minimumArgs--
	}
	if arg != len(args) || parameterIndex != sig.Params().Len() || len(args) < minimumArgs || (!sig.Variadic() && sig.Params().Len() != len(args)) {
		l.errorAt(call, "immediate closure argument count mismatch")
	}
	l.stmts(literal.Body.List)
	l.jump(frame.returnBlock)
	l.setCurrent(frame.returnBlock)
	l.runDeferredCalls(frame)
	result := l.functionResult(frame, resultType)
	l.endInlineLocalScope(result)
	return result
}

func (l *lowerer) runtimeCall(n *ast.CallExpr, op resource.RuntimeFunction, pure bool, prefix []float64, args []lowerValue, suffix ...float64) lowerValue {
	flat := make([]ir.Expr, 0)
	for _, p := range prefix {
		flat = append(flat, ir.Const{Value: p})
	}
	for _, arg := range args {
		flat = append(flat, arg.slots...)
	}
	for _, p := range suffix {
		flat = append(flat, ir.Const{Value: p})
	}
	if l.streamSize > 1 && (op == resource.RuntimeFunctionStreamSet || op == resource.RuntimeFunctionStreamHas || op == resource.RuntimeFunctionStreamGetValue || op == resource.RuntimeFunctionStreamGetPreviousKey || op == resource.RuntimeFunctionStreamGetNextKey) {
		if len(flat) == 0 {
			l.errorAt(n, "low-level stream API requires a stream ID")
		} else if id, ok := flat[0].(ir.Const); !ok {
			l.errorAt(n, "dynamic low-level stream ID may overlap typed stream IDs 1..%d", l.streamSize-1)
		} else if id.Value >= 1 && id.Value < float64(l.streamSize) {
			l.errorAt(n, "low-level stream ID %v overlaps typed stream IDs 1..%d", id.Value, l.streamSize-1)
		}
	}
	t := l.typeOf(n)
	resultType := l.runtimeTypeOf(t)
	call := l.builder.RuntimeCall(op, flat, resultType, pure, sourcePos(l.pkg, n.Pos()))
	if t == nil || resultType.Slots == 0 {
		_ = l.builder.Eval(call)
		return lowerValue{}
	}
	out := l.zeroRuntimeValue(t)
	if len(out.slots) != 1 {
		l.errorAt(n, "runtime call %s cannot directly return a multi-slot value", op)
		return out
	}
	if pure {
		out.slots[0] = call
		return out
	}
	result := l.alloc("runtime.result", t)
	if err := l.builder.Store(result.places, ir.Value{Type: resultType, Slots: []ir.Expr{call}}, sourcePos(l.pkg, n.Pos())); err != nil {
		l.errorAt(n, "%v", err)
	}
	return result
}

func (l *lowerer) inlineCall(n *ast.CallExpr, fn *types.Func, args []lowerValue) lowerValue {
	arguments := make([]callArgument, len(args))
	for i, value := range args {
		arguments[i].value = value
	}
	return l.inlineCallArguments(n, fn, arguments)
}

func (l *lowerer) storeHelperResultCell(destination, source lowerValue, node ast.Node) lowerValue {
	switch {
	case destination.aggregatePointer != nil:
		if !isAggregatePointerValue(source) && !source.nilPointer {
			l.errorAt(node, "aggregate pointer helper must return an aggregate address or nil")
			return destination
		}
		return l.mergeAggregatePointerValue(destination, source, node)
	case destination.aggregate != nil:
		if source.aggregate == nil {
			l.errorAt(node, "aggregate helper must return a local struct with pointer or container fields")
			return destination
		}
		l.storeAggregate(destination, source, node)
		return destination
	case destination.callableArray != nil:
		if source.callableArray == nil {
			l.errorAt(node, "callable array helper return requires a fixed callable array")
			return destination
		}
		l.storeCallableArray(destination, source, node)
		return destination
	case destination.entity != nil:
		if source.entity == nil && !source.nilPointer {
			l.errorAt(node, "EntityRef.Get view helper must return an entity view")
			return destination
		}
		l.storeEntityView(destination, source, node)
		return destination
	case destination.pointer != nil:
		if !isStaticPointer(source) {
			l.errorAt(node, "pointer helper must return a statically known address")
			return destination
		}
		return l.mergePointerValue(destination, source, node)
	case destination.container != nil || destination.containerVariant != nil:
		if !isContainerValue(source) {
			l.errorAt(node, "container helper must return a catalog container with static backing storage")
			return destination
		}
		return l.mergeContainerValue(destination, source, node)
	case destination.interface_ != nil:
		return l.storeInterfaceValue(destination, source, node)
	case isFunctionType(destination.type_):
		l.errorAt(node, "function values cannot be returned as part of a multi-value helper result")
		return destination
	default:
		if len(source.multi) != 0 {
			l.errorAt(node, "nested multi-value helper result is not supported")
			return destination
		}
		source = l.materialize("return.value", source, node)
		l.store(destination, source, node)
		return destination
	}
}

func (l *lowerer) storeMultiHelperReturn(frame *lowerFrame, statement *ast.ReturnStmt) {
	if len(statement.Results) == 0 {
		return
	}
	var values []lowerValue
	if len(statement.Results) == 1 {
		value := l.expr(statement.Results[0])
		if len(value.multi) != 0 {
			values = value.multi
		} else {
			values = []lowerValue{value}
		}
	} else {
		values = make([]lowerValue, len(statement.Results))
		for index, expression := range statement.Results {
			values[index] = l.expr(expression)
		}
	}
	if len(values) != len(frame.result.multi) {
		l.errorAt(statement, "multi-value helper return produced %d values; expected %d", len(values), len(frame.result.multi))
		return
	}
	for index := range values {
		if values[index].isCurrentEntity {
			l.reportCurrentEntityError(statement)
			return
		}
		frame.result.multi[index] = l.storeHelperResultCell(frame.result.multi[index], values[index], statement.Results[0])
	}
}

func (l *lowerer) inlineCallArguments(n *ast.CallExpr, fn *types.Func, args []callArgument) lowerValue {
	return l.inlineCallArgumentsAs(n, fn, args, nil)
}

func (l *lowerer) inlineCallArgumentsAs(n *ast.CallExpr, fn *types.Func, args []callArgument, overrideResult types.Type) lowerValue {
	if len(l.inlineCalls) >= 256 {
		l.errorAt(n, "helper inline depth exceeds 256 calls")
		return zeroValue(l.typeOf(n))
	}
	if !l.checkExpansionLimit(n) {
		return l.placeholderValue(l.typeOf(n), n)
	}
	pkg := l.packages[fn.Pkg()]
	if pkg == nil {
		if recv := fn.Signature().Recv(); recv != nil && handleStorage(recv.Type(), false) {
			if len(args) == 0 || !args[0].value.poisoned {
				l.errorAt(n, unsupportedHandle)
			}
			return l.placeholderValue(l.typeOf(n), n)
		}
		l.errorAt(n, "function %s has no source body", fn.FullName())
		return zeroValue(l.typeOf(n))
	}
	decl := findFuncDecl(pkg, fn)
	if decl == nil || decl.Body == nil {
		l.errorAt(n, "function %s has no source body", fn.FullName())
		return zeroValue(l.typeOf(n))
	}
	resultType := overrideResult
	if resultType == nil {
		resultType = l.typeOf(n)
	}
	sig := fn.Type().(*types.Signature)
	sourceSig := fn.Origin().Type().(*types.Signature)
	expectedArgs := sig.Params().Len()
	if sig.Recv() != nil {
		expectedArgs++
	}
	minimumArgs := expectedArgs
	if sig.Variadic() {
		minimumArgs--
	}
	if len(args) < minimumArgs || (!sig.Variadic() && len(args) != expectedArgs) {
		l.errorAt(n, "helper %s received %d arguments; expected %d", fn.FullName(), len(args), expectedArgs)
		return zeroValue(resultType)
	}
	callSig, _ := l.typeOf(n.Fun).Underlying().(*types.Signature)
	if callSig == nil {
		callSig = sig
	}
	substitutions := l.inferCallTypeSubstitutions(sourceSig, callSig, args)
	if instance, exists := callableInstance(l.pkg, n.Fun); exists {
		for index := 0; index < sourceSig.TypeParams().Len() && index < instance.TypeArgs.Len(); index++ {
			substitutions[sourceSig.TypeParams().At(index)] = l.resolveType(instance.TypeArgs.At(index))
		}
	}
	l.typeSubstitutions = append(l.typeSubstitutions, substitutions)
	defer func() { l.typeSubstitutions = l.typeSubstitutions[:len(l.typeSubstitutions)-1] }()
	isGeneric := (sourceSig.TypeParams() != nil && sourceSig.TypeParams().Len() > 0)
	if recv := sourceSig.Recv(); recv != nil {
		rt := recv.Type()
		if ptr, ok := types.Unalias(rt).(*types.Pointer); ok {
			rt = ptr.Elem()
		}
		if named, ok := types.Unalias(rt).(*types.Named); ok && named.Origin().TypeParams() != nil && named.Origin().TypeParams().Len() > 0 {
			isGeneric = true
		}
	}
	target := l.scopeCacheKey(fn, sourceSig)
	recursionKey, prevFrameIdx, active, recOK := l.checkRecursion(n, target, isGeneric, sourceSig, args)
	if !recOK {
		return l.placeholderValue(resultType, n)
	}
	oldPkg := l.pkg
	l.pkg = pkg
	defer func() { l.pkg = oldPkg }()
	l.inlineCalls = append(l.inlineCalls, inlineCallSite{function: fn.FullName(), pos: sourcePos(oldPkg, n.Pos())})
	defer func() { l.inlineCalls = l.inlineCalls[:len(l.inlineCalls)-1] }()
	if !l.checkFuncScope(pkg, fn, decl.Name, decl.Type, decl.Body, sourceSig) {
		return l.placeholderValue(resultType, n)
	}
	l.beginInlineLocalScope()
	frame := &lowerFrame{pkg: pkg, vars: map[types.Object]lowerValue{}, callables: map[types.Object]*staticCallable{}, isHelper: true, start: l.callStart()}
	if !namedResults(decl.Type) {
		l.newFrameResult(frame, fn.Name(), resultType, n)
	}
	frame.returnBlock = l.newBlock()
	l.prepareControlFlow(frame, decl.Body)
	l.prepareDeferredCalls(frame, decl.Body)
	l.prepareCallableMutability(frame, decl.Body)
	l.prepareValueParameterUsage(frame, decl.Body)
	l.activeFrameIdx[target] = len(l.frames)
	l.frames = append(l.frames, frame)
	if active {
		l.callStack[recursionKey] = true
	}
	l.callStack[target] = true
	defer func() {
		if active {
			delete(l.callStack, recursionKey)
			l.activeFrameIdx[target] = prevFrameIdx
		} else {
			delete(l.callStack, target)
			delete(l.activeFrameIdx, target)
		}
		l.frames = l.frames[:len(l.frames)-1]
	}()
	l.declareResults(frame, decl.Type.Results)
	arg := 0
	if sourceSig.Recv() != nil {
		if args[arg].value.entity != nil {
			l.bindParameter(sourceSig.Recv(), args[arg].value, sourceSig.Recv().Name(), n)
		} else {
			receiver := args[arg].value
			receiver.type_ = l.resolveType(sourceSig.Recv().Type())
			if isPointerType(receiver.type_) && (frame.reboundValues[sourceSig.Recv()] || needsCell(receiver)) {
				l.bindParameter(sourceSig.Recv(), receiver, sourceSig.Recv().Name(), n)
			} else {
				if receiver.isCurrentEntity && frame.reboundValues[sourceSig.Recv()] {
					l.reportCurrentEntityError(n)
					receiver.isCurrentEntity = false
				}
				frame.vars[sourceSig.Recv()] = receiver
			}
		}
		arg++
	}
	for i := 0; i < sourceSig.Params().Len(); i++ {
		parameter := sourceSig.Params().At(i)
		if sourceSig.Variadic() && i == sourceSig.Params().Len()-1 {
			parameterType := l.resolveType(parameter.Type())
			l.bindVariadic(parameter, parameterType, args[arg:], n)
			arg = len(args)
			continue
		}
		if arg >= len(args) {
			break
		}
		if isFunctionType(l.resolveType(parameter.Type())) {
			if args[arg].callable == nil {
				l.errorAt(n, "function parameter %s requires a static callable", parameter.Name())
			} else {
				l.bindCallable(parameter, l.callableBinding(parameter, parameter.Name(), args[arg].callable, n))
			}
		} else {
			l.bindParameter(parameter, args[arg].value, parameter.Name(), n)
		}
		arg++
	}
	l.stmts(decl.Body.List)
	l.jump(frame.returnBlock)
	l.setCurrent(frame.returnBlock)
	l.runDeferredCalls(frame)
	result := l.functionResult(frame, resultType)
	l.endInlineLocalScope(result)
	return result
}

// declareVariable declares name as a variable with the zero value of its type.
func (l *lowerer) declareVariable(name *ast.Ident) {
	obj := l.pkg.TypesInfo.Defs[name]
	objectType := l.resolveType(obj.Type())
	if _, entityView := l.entityBinding(objectType); entityView {
		l.bind(obj, l.newDescriptorCell(name.Name, objectType, name))
		return
	}
	if isInterfaceType(objectType) {
		l.bind(obj, l.newInterfaceVarValue(name.Name+".interface", objectType, name))
		return
	}
	if isFunctionType(objectType) {
		l.bindCallable(obj, l.newCallableCell(name.Name, nil, name))
		return
	}
	if _, callableArray := callableArrayType(objectType); callableArray {
		l.bind(obj, l.newCallableArray(name.Name, objectType, name))
		return
	}
	if l.containsAggregateDescriptor(objectType) {
		l.bind(obj, l.newAggregateVarCell(name.Name, objectType, name))
		return
	}
	if isPointerType(objectType) {
		value := lowerValue{type_: objectType, nilPointer: true}
		if l.isAggregatePointerType(objectType) {
			l.bind(obj, l.copyAggregatePointerValue(name.Name, value, name))
		} else {
			l.bind(obj, l.copyPointerValue(name.Name, value, name))
		}
		return
	}
	l.bind(obj, l.allocVarZeroed(name.Name, objectType, name))
}

// declareResults declares the named results of the function of frame. They are
// variables: return assigns to them, and the caller gets what they hold then.
func (l *lowerer) declareResults(frame *lowerFrame, fields *ast.FieldList) {
	if fields == nil {
		return
	}
	for _, field := range fields.List {
		for _, name := range field.Names {
			l.declareVariable(name)
			frame.results = append(frame.results, name)
		}
	}
}

// functionResult is what the function of frame returns.
func (l *lowerer) functionResult(frame *lowerFrame, resultType types.Type) lowerValue {
	if len(frame.results) == 0 {
		if isFunctionType(resultType) {
			return lowerValue{type_: resultType, callable: frame.callableResult}
		}
		return frame.result
	}
	values, flat := make([]lowerValue, len(frame.results)), true
	for index, name := range frame.results {
		object := l.pkg.TypesInfo.Defs[name]
		objectType := l.resolveType(object.Type())
		if isFunctionType(objectType) {
			values[index] = lowerValue{type_: objectType, callable: frame.callables[object]}
		} else {
			values[index] = frame.vars[object]
		}
		flat = flat && !l.needsDescriptor(objectType)
	}
	if len(values) == 1 {
		return values[0]
	}
	if !flat {
		return lowerValue{type_: resultType, multi: values}
	}
	result := lowerValue{type_: resultType}
	for _, value := range values {
		result.slots, result.places = append(result.slots, value.slots...), append(result.places, value.places...)
	}
	return result
}

// newFrameResult allocates the unnamed results of the function of frame.
func (l *lowerer) newFrameResult(frame *lowerFrame, name string, resultType types.Type, node ast.Node) {
	if result, ok := l.newDescriptorMultiResult(name+".result", resultType, node); ok {
		frame.result = result
	} else if isFunctionType(resultType) {
		frame.result = lowerValue{type_: resultType}
		frame.callableResult = l.newCallableCell(name+".callable.result", nil, node)
	} else if resultType != nil {
		frame.result = l.newHelperResultCell(name+".result", resultType, node)
		frame.interfaceResult = isInterfaceType(resultType)
	}
}

func (l *lowerer) stmt(stmt ast.Stmt) {
	if l.current() == nil {
		return
	}
	switch n := stmt.(type) {
	case *ast.BlockStmt:
		l.stmts(n.List)
	case *ast.ExprStmt:
		v := l.expr(n.X)
		for _, e := range v.slots {
			if c, ok := e.(ir.RuntimeCall); ok && !c.Pure {
				_ = l.builder.Eval(e)
			}
		}
	case *ast.DeclStmt:
		decl, ok := n.Decl.(*ast.GenDecl)
		if !ok {
			l.errorAt(n, "only local var declarations are supported by the frozen callback subset")
			return
		}
		if decl.Tok == token.CONST || decl.Tok == token.TYPE {
			return
		}
		if decl.Tok != token.VAR {
			l.errorAt(n, "only local var, const, and type declarations are supported by the callback subset")
			return
		}
		for _, spec := range decl.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				l.errorAt(spec, "unsupported local declaration %T", spec)
				continue
			}
			if len(vs.Values) != 0 {
				l.assign(&ast.AssignStmt{Lhs: identifiersAsExprs(vs.Names), Tok: token.DEFINE, Rhs: vs.Values})
				continue
			}
			for _, name := range vs.Names {
				if kind := containsResourceHandle(l.resolveType(l.pkg.TypesInfo.Defs[name].Type())); kind != "" {
					l.errorAt(name, "%s resource handle aggregates cannot be declared without a resource value"+handleHelp, kind)
					obj := l.pkg.TypesInfo.Defs[name]
					l.bind(obj, l.placeholderValue(obj.Type(), name))
					continue
				}
				l.declareVariable(name)
			}
		}
	case *ast.AssignStmt:
		l.assign(n)
	case *ast.IncDecStmt:
		dst := l.ensureAssignable(l.operand(n.X), n.X)
		op := resource.RuntimeFunctionAdd
		if n.Tok == token.DEC {
			op = resource.RuntimeFunctionSubtract
		}
		if len(dst.slots) != 1 {
			l.errorAt(n, "%s requires a scalar value", n.Tok)
			return
		}
		src := lowerValue{type_: dst.type_, slots: []ir.Expr{ir.RuntimeCall{Function: op, Args: []ir.Expr{dst.slots[0], ir.Const{Value: 1}}, Result: irTypeOf(dst.type_), Pure: true, Pos: sourcePos(l.pkg, n.Pos())}}}
		l.store(dst, src, n)
	case *ast.IfStmt:
		l.ifStmt(n)
	case *ast.ForStmt:
		l.forStmt(n, "")
	case *ast.RangeStmt:
		l.rangeStmt(n, "")
	case *ast.SwitchStmt:
		l.switchStmt(n, "")
	case *ast.TypeSwitchStmt:
		l.typeSwitchStmt(n, "")
	case *ast.LabeledStmt:
		if target := l.gotoTarget(n.Label, true); target != nil {
			l.jump(target)
			l.setCurrent(target)
		}
		switch statement := n.Stmt.(type) {
		case *ast.ForStmt:
			l.forStmt(statement, n.Label.Name)
		case *ast.RangeStmt:
			l.rangeStmt(statement, n.Label.Name)
		case *ast.SwitchStmt:
			l.switchStmt(statement, n.Label.Name)
		case *ast.TypeSwitchStmt:
			l.typeSwitchStmt(statement, n.Label.Name)
		default:
			l.stmt(statement)
		}
	case *ast.BranchStmt:
		if n.Label != nil {
			if n.Tok == token.GOTO {
				target := l.gotoTarget(n.Label, false)
				if target == nil {
					l.errorAt(n, "goto label %s is not declared in this function", n.Label.Name)
				} else {
					if l.gotoUsed == nil {
						l.gotoUsed = map[*ir.Block]bool{}
					}
					l.gotoUsed[target] = true
					l.leave(loopExit{target: target}, n)
				}
				break
			}
			targets, ok := l.labels[n.Label.Name]
			if !ok {
				l.errorAt(n, "branch label %s is not an active loop or switch", n.Label.Name)
				break
			}
			switch n.Tok {
			case token.BREAK:
				if targets.breakTarget == nil {
					l.errorAt(n, "label %s cannot be used with break", n.Label.Name)
				} else {
					l.leave(loopExit{target: targets.breakTarget}, n)
				}
			case token.CONTINUE:
				if targets.continueTarget == nil {
					l.errorAt(n, "label %s does not name a loop", n.Label.Name)
				} else {
					l.leave(loopExit{target: targets.continueTarget}, n)
				}
			default:
				l.errorAt(n, "unsupported labeled branch %s", n.Tok)
			}
			break
		}
		switch n.Tok {
		case token.BREAK:
			if len(l.breaks) == 0 {
				l.errorAt(n, "break is not inside a loop or switch")
			} else {
				l.jump(l.breaks[len(l.breaks)-1])
			}
		case token.CONTINUE:
			if len(l.continues) == 0 {
				l.errorAt(n, "continue is not inside a loop")
			} else {
				l.jump(l.continues[len(l.continues)-1])
			}
		case token.FALLTHROUGH:
			if len(l.fallthroughs) == 0 || l.fallthroughs[len(l.fallthroughs)-1] == nil {
				l.errorAt(n, "fallthrough is not inside a non-final expression switch case")
			} else {
				l.jump(l.fallthroughs[len(l.fallthroughs)-1])
			}
		default:
			l.errorAt(n, "unsupported branch %s", n.Tok)
		}
	case *ast.DeferStmt:
		frame, deferred := l.deferredCall(n)
		if frame == nil || deferred == nil {
			l.errorAt(n, "defer statement is not owned by the active function")
			return
		}
		if deferred.repeated || frame.hasGoto {
			l.errorAt(n, "defer in loops or functions containing goto requires a runtime defer stack")
			return
		}
		callable, ok := l.staticCallable(n.Call.Fun)
		if !ok {
			l.errorAt(n.Call.Fun, "defer requires a statically finite callable target")
			return
		}
		target := deferredTarget{
			call:     n.Call,
			callable: l.newCallableCell("defer.target", callable, n.Call.Fun),
			args:     l.userCallArguments(n.Call, nil),
			pkg:      l.pkg,
		}
		for index, argument := range target.args {
			target.args[index] = l.copyArgument("defer.argument", argument, n.Call)
		}
		deferred.targets = append(deferred.targets, target)
		l.store(deferred.active, scalarValue(ir.Const{Value: float64(len(deferred.targets))}, types.Typ[types.Bool]), n)
	case *ast.ReturnStmt:
		frame := l.frames[len(l.frames)-1]
		l.storeReturn(frame, n)
		l.leave(loopExit{target: frame.returnBlock, returning: frame}, n)
	case *ast.EmptyStmt:
	default:
		l.errorAt(n, "unsupported callback statement %T", n)
	}
}

// storeReturn stores the values of a return statement of the function of frame.
func (l *lowerer) storeReturn(frame *lowerFrame, n *ast.ReturnStmt) {
	if len(frame.results) != 0 {
		if len(n.Results) != 0 {
			l.assign(&ast.AssignStmt{Lhs: identifiersAsExprs(frame.results), TokPos: n.Pos(), Tok: token.ASSIGN, Rhs: n.Results})
		} else if !frame.hasExplicitReturn {
			for _, name := range frame.results {
				obj := l.pkg.TypesInfo.Defs[name]
				t := l.resolveType(obj.Type())
				if !frame.mutableValues[obj] && (namedResourceHandle(t) != "" || typeID(t) == rootID("Stream") || typeID(t) == rootID("StreamData")) {
					l.errorAt(n, emptyHandle)
					frame.vars[obj] = l.placeholderValue(t, n)
					break
				}
			}
		}
		return
	}
	if len(frame.result.multi) != 0 {
		l.storeMultiHelperReturn(frame, n)
		return
	}
	if isFunctionType(frame.result.type_) {
		if len(n.Results) == 0 {
			return
		}
		if len(n.Results) != 1 {
			l.errorAt(n, "callable helper return requires exactly one result")
		} else if callable, ok := l.staticCallable(n.Results[0]); !ok {
			l.errorAt(n.Results[0], "callable helper return requires a statically known target")
		} else {
			l.storeCallableCell(frame.callableResult, callable, n.Results[0])
		}
		return
	}
	if frame.interfaceResult {
		if len(n.Results) == 0 {
			return
		}
		if len(n.Results) != 1 {
			l.errorAt(n, "static interface helper return requires exactly one result")
		} else {
			frame.result = l.storeInterfaceValue(frame.result, l.expr(n.Results[0]), n.Results[0])
		}
		return
	}
	if frame.result.aggregate != nil {
		if len(n.Results) == 0 {
			return
		}
		if len(n.Results) != 1 {
			l.errorAt(n, "aggregate helper return requires exactly one result")
		} else {
			value := l.expr(n.Results[0])
			if value.aggregate == nil {
				l.errorAt(n.Results[0], "aggregate helper must return a local struct with pointer or container fields")
			} else {
				l.storeAggregate(frame.result, value, n.Results[0])
			}
		}
		return
	}
	for _, result := range n.Results {
		if isFunctionType(l.typeOf(result)) {
			l.errorAt(result, "function values cannot be returned from callbacks or helpers")
			return
		}
	}
	if frame.result.callableArray != nil {
		if len(n.Results) == 0 {
			return
		}
		if len(n.Results) != 1 {
			l.errorAt(n, "callable array helper return requires exactly one result")
		} else {
			value := l.expr(n.Results[0])
			if value.callableArray == nil {
				l.errorAt(n.Results[0], "callable array helper return requires a fixed callable array")
			} else {
				l.storeCallableArray(frame.result, value, n.Results[0])
			}
		}
		return
	}
	if frame.result.entity != nil {
		if len(n.Results) != 1 {
			l.errorAt(n, "EntityRef.Get view helper return requires exactly one result")
		} else {
			value := l.expr(n.Results[0])
			if value.isCurrentEntity {
				l.reportCurrentEntityError(n.Results[0])
				return
			}
			if value.entity == nil && !value.nilPointer {
				l.errorAt(n.Results[0], "EntityRef.Get view helper must return an entity view")
			} else {
				l.storeEntityView(frame.result, value, n.Results[0])
			}
		}
		return
	}
	if frame.result.aggregatePointer != nil {
		if len(n.Results) == 0 {
			if len(frame.result.aggregatePointer.alternatives) == 0 {
				l.errorAt(n, "named aggregate pointer result has no address or nil value")
			}
		} else if len(n.Results) != 1 {
			l.errorAt(n, "aggregate pointer helper return requires exactly one result")
		} else {
			value := l.expr(n.Results[0])
			if value.isCurrentEntity {
				l.reportCurrentEntityError(n.Results[0])
				return
			}
			if !isAggregatePointerValue(value) && !value.nilPointer {
				l.errorAt(n.Results[0], "aggregate pointer helper must return an aggregate address or nil")
			} else {
				frame.result = l.mergeAggregatePointerValue(frame.result, value, n.Results[0])
			}
		}
		return
	}
	if isPointerType(frame.result.type_) {
		if len(n.Results) == 0 {
			return
		}
		if len(n.Results) != 1 {
			l.errorAt(n, "pointer helper return requires exactly one result")
		} else {
			value := l.expr(n.Results[0])
			if value.isCurrentEntity {
				l.reportCurrentEntityError(n.Results[0])
				return
			}
			if !isStaticPointer(value) {
				l.errorAt(n.Results[0], "pointer helper must return a statically known address")
			} else {
				if len(frame.result.places) == 0 && frame.result.pointer == nil {
					frame.result = value
				} else if frame.result.pointer == nil && samePlaces(frame.result.places, value.places) {
					frame.result = value
				} else {
					frame.result = l.mergePointerValue(frame.result, value, n.Results[0])
				}
			}
		}
		return
	}
	if isContainerType(frame.result.type_) {
		if len(n.Results) > 1 {
			l.errorAt(n, "container helper return requires exactly one result")
		} else if len(n.Results) == 1 {
			value := l.expr(n.Results[0])
			if !isContainerValue(value) {
				l.errorAt(n.Results[0], "container helper must return a catalog container with static backing storage")
			} else {
				frame.result = l.mergeContainerValue(frame.result, value, n.Results[0])
			}
		} else if frame.result.container == nil && (frame.result.containerVariant == nil || len(frame.result.containerVariant.alternatives) == 0) {
			l.errorAt(n, "named container result has no static backing storage")
		}
		return
	}
	if len(n.Results) > 0 {
		combined := lowerValue{type_: frame.result.type_}
		for _, result := range n.Results {
			value := l.expr(result)
			if value.stream != nil && value.type_ != nil && l.runtimeTypeOf(value.type_).Slots != len(value.slots) {
				l.errorAt(result, unsupportedHandle)
				return
			}
			if value.entity != nil {
				l.errorAt(result, "EntityRef.Get views cannot escape through helper returns")
				return
			}
			value = l.materialize("return.value", value, result)
			if value.variadic != nil {
				l.errorAt(result, "variadic helper parameters cannot escape through return")
				return
			}
			combined.slots = append(combined.slots, value.slots...)
		}
		l.store(frame.result, combined, n)
	}
}

func (l *lowerer) typeSwitchStmt(statement *ast.TypeSwitchStmt, label string) {
	if statement.Init != nil {
		l.stmt(statement.Init)
	}
	var assertion *ast.TypeAssertExpr
	switch assignment := statement.Assign.(type) {
	case *ast.ExprStmt:
		assertion, _ = assignment.X.(*ast.TypeAssertExpr)
	case *ast.AssignStmt:
		if len(assignment.Rhs) == 1 {
			assertion, _ = assignment.Rhs[0].(*ast.TypeAssertExpr)
		}
	}
	if assertion == nil || assertion.Type != nil {
		l.errorAt(statement, "type switch must use a static interface or type-parameter value")
		return
	}
	value := l.expr(assertion.X)
	if value.interface_ != nil {
		variant := value.interface_
		exit, invalid := l.newBlock(), l.newBlock()
		restoreLabel := l.pushLabel(label, exit, nil)
		defer restoreLabel()
		blocks := make([]*ir.Block, len(variant.targets(l, statement)))
		cases := make([]ir.SwitchCase, len(blocks))
		for index := range blocks {
			blocks[index] = l.newBlock()
			cases[index] = ir.SwitchCase{Value: float64(index), Target: blocks[index].ID}
		}
		_ = l.builder.Switch(variant.tag.slots[0], cases, invalid)
		run := func(value lowerValue, matches func(ast.Expr) bool) {
			var selected *ast.CaseClause
			for _, item := range statement.Body.List {
				clause := item.(*ast.CaseClause)
				if slices.ContainsFunc(clause.List, matches) {
					selected = clause
					break
				}
				if len(clause.List) == 0 {
					selected = clause
				}
			}
			if selected != nil {
				if implicit := l.pkg.TypesInfo.Implicits[selected]; implicit != nil {
					l.bindCase(implicit, value, assertion.X, selected)
				}
				l.breaks = append(l.breaks, exit)
				restore := l.renewGotoTargets(l.frames[len(l.frames)-1], &ast.BlockStmt{List: selected.Body})
				l.dynamic(func() { l.stmts(selected.Body) })
				restore()
				l.breaks = l.breaks[:len(l.breaks)-1]
			}
			l.jump(exit)
		}
		for index, alternative := range variant.alternatives {
			l.setCurrent(blocks[index])
			run(alternative, func(expression ast.Expr) bool {
				target := l.typeOf(expression)
				return target != nil && (types.AssignableTo(alternative.type_, target) || types.Identical(alternative.type_, target))
			})
		}
		l.setCurrent(invalid)
		run(value, func(expression ast.Expr) bool { return l.pkg.TypesInfo.Types[expression].IsNil() })
		l.setCurrent(exit)
		return
	}
	var selected, fallback *ast.CaseClause
	for _, item := range statement.Body.List {
		clause := item.(*ast.CaseClause)
		if len(clause.List) == 0 {
			fallback = clause
			continue
		}
		for _, expression := range clause.List {
			target := l.typeOf(expression)
			if target != nil && value.type_ != nil && (types.AssignableTo(value.type_, target) || types.Identical(value.type_, target)) {
				selected = clause
				break
			}
		}
		if selected != nil {
			break
		}
	}
	if selected == nil {
		selected = fallback
	}
	if selected == nil {
		return
	}
	if implicit := l.pkg.TypesInfo.Implicits[selected]; implicit != nil {
		l.bindCase(implicit, value, assertion.X, selected)
	}
	exit := l.newBlock()
	restoreLabel := l.pushLabel(label, exit, nil)
	defer restoreLabel()
	l.breaks = append(l.breaks, exit)
	l.stmts(selected.Body)
	l.breaks = l.breaks[:len(l.breaks)-1]
	l.jump(exit)
	l.setCurrent(exit)
}

// bindCase binds the variable of a type switch clause. It is a copy: neither
// assigning the interface nor the variable changes the other.
func (l *lowerer) bindCase(object types.Object, value lowerValue, source ast.Expr, node ast.Node) {
	frame, name := l.frames[len(l.frames)-1], object.Name()
	call, own := source.(*ast.CallExpr)
	own = own && !l.pkg.TypesInfo.Types[call.Fun].IsType()
	if target := l.resolveType(object.Type()); isInterfaceType(target) && frame.mutableValues[object] {
		if value.interface_ == nil {
			cell := l.newInterfaceVarValue(name, target, node)
			l.storeDescriptor(cell, value, node)
			frame.vars[object] = cell
			return
		}
	}
	constant := len(value.slots) != 0 && !slices.ContainsFunc(value.slots, func(slot ir.Expr) bool { _, ok := slot.(ir.Const); return !ok })
	if (own || constant) && !frame.mutableValues[object] {
		frame.vars[object] = value
		return
	}
	switch {
	case value.interface_ != nil:
		value = l.materializeVar(name, value, node)
	case value.entity != nil:
		value = l.allocEntityView(name, value, node)
	case isAggregatePointerValue(value):
		value = l.copyAggregatePointerValue(name, value, node)
	case isContainerValue(value):
		value = l.copyContainerValue(name, value, node)
	case isStaticPointer(value):
		value = l.copyPointerVariable(object, name, value, node)
	case value.aggregate != nil:
		value = l.copyAggregateVar(name, value, node)
	case len(value.slots) != 0:
		local := l.allocVar(name, value.type_)
		l.store(local, value, node)
		value = local
	}
	frame.vars[object] = value
}

func fallsThrough(body []ast.Stmt) bool {
	for index := len(body) - 1; index >= 0; index-- {
		statement := body[index]
		for {
			labeled, ok := statement.(*ast.LabeledStmt)
			if !ok {
				break
			}
			statement = labeled.Stmt
		}
		if _, empty := statement.(*ast.EmptyStmt); empty {
			continue
		}
		branch, ok := statement.(*ast.BranchStmt)
		return ok && branch.Tok == token.FALLTHROUGH
	}
	return false
}

func staticSwitchClause(pkg *packages.Package, n *ast.SwitchStmt) (*ast.CaseClause, bool) {
	for _, raw := range n.Body.List {
		clause := raw.(*ast.CaseClause)
		if fallsThrough(clause.Body) {
			return nil, false
		}
	}
	var tag constant.Value
	if n.Tag != nil {
		tag = pkg.TypesInfo.Types[n.Tag].Value
		if tag == nil {
			return nil, false
		}
	}
	var fallback *ast.CaseClause
	for _, raw := range n.Body.List {
		clause := raw.(*ast.CaseClause)
		if len(clause.List) == 0 {
			fallback = clause
			continue
		}
		for _, expression := range clause.List {
			value := pkg.TypesInfo.Types[expression].Value
			if value == nil {
				return nil, false
			}
			if tag == nil {
				if value.Kind() != constant.Bool {
					return nil, false
				}
				if constant.BoolVal(value) {
					return clause, true
				}
			} else if constant.Compare(tag, token.EQL, value) {
				return clause, true
			}
		}
	}
	return fallback, true
}

func (l *lowerer) switchStmt(n *ast.SwitchStmt, label string) {
	if n.Init != nil {
		l.stmt(n.Init)
	}
	if clause, ok := staticSwitchClause(l.pkg, n); ok {
		if clause == nil {
			return
		}
		exit := l.newBlock()
		restoreLabel := l.pushLabel(label, exit, nil)
		l.breaks = append(l.breaks, exit)
		l.stmts(clause.Body)
		l.jump(exit)
		l.breaks = l.breaks[:len(l.breaks)-1]
		restoreLabel()
		l.setCurrent(exit)
		return
	}
	allConstant := n.Tag != nil && runtimeScalarTag(l.typeOf(n.Tag))
	for _, raw := range n.Body.List {
		for _, expression := range raw.(*ast.CaseClause).List {
			if l.pkg.TypesInfo.Types[expression].Value == nil {
				allConstant = false
			}
		}
	}
	if !allConstant {
		l.dynamicSwitchStmt(n, label)
		return
	}
	value := l.materialize("switch.tag", l.expr(n.Tag), n.Tag)
	if len(value.slots) != 1 { // The tag has been reported.
		return
	}
	exit := l.newBlock()
	term := ir.Switch{Value: value.slots[0], Default: exit.ID}
	caseBlocks := make([]*ir.Block, len(n.Body.List))
	for i, raw := range n.Body.List {
		clause := raw.(*ast.CaseClause)
		caseBlocks[i] = l.newBlock()
		if clause.List == nil {
			term.Default = caseBlocks[i].ID
			continue
		}
		for _, expression := range clause.List {
			caseValue := l.expr(expression)
			if len(caseValue.slots) != 1 {
				l.errorAt(expression, "switch case must be scalar")
				continue
			}
			constantValue, ok := caseValue.slots[0].(ir.Const)
			if !ok {
				l.errorAt(expression, "switch case must be constant")
				continue
			}
			term.Cases = append(term.Cases, ir.SwitchCase{Value: constantValue.Value, Target: caseBlocks[i].ID})
		}
	}
	defaultBlock := exit
	for _, block := range caseBlocks {
		if block.ID == term.Default {
			defaultBlock = block
			break
		}
	}
	_ = l.builder.Switch(term.Value, term.Cases, defaultBlock)
	restoreLabel := l.pushLabel(label, exit, nil)
	defer restoreLabel()
	l.breaks = append(l.breaks, exit)
	for i, raw := range n.Body.List {
		l.setCurrent(caseBlocks[i])
		var fallthroughTarget *ir.Block
		if i+1 < len(caseBlocks) {
			fallthroughTarget = caseBlocks[i+1]
		}
		l.fallthroughs = append(l.fallthroughs, fallthroughTarget)
		l.dynamic(func() { l.stmts(raw.(*ast.CaseClause).Body) })
		l.fallthroughs = l.fallthroughs[:len(l.fallthroughs)-1]
		l.jump(exit)
	}
	l.breaks = l.breaks[:len(l.breaks)-1]
	l.setCurrent(exit)
}

func (l *lowerer) dynamicSwitchStmt(n *ast.SwitchStmt, label string) {
	exit := l.newBlock()
	restoreLabel := l.pushLabel(label, exit, nil)
	defer restoreLabel()
	caseBlocks := make([]*ir.Block, len(n.Body.List))
	var defaultBlock *ir.Block
	for i, raw := range n.Body.List {
		caseBlocks[i] = l.newBlock()
		if raw.(*ast.CaseClause).List == nil {
			defaultBlock = caseBlocks[i]
		}
	}
	if defaultBlock == nil {
		defaultBlock = exit
	}
	var tag lowerValue
	currentEntity := false
	if n.Tag != nil {
		tag = l.expr(n.Tag)
		currentEntity = tag.isCurrentEntity
		tag = l.materialize("switch.tag", l.boxed(n.Tag, tag, l.typeOf(n.Tag)), n.Tag)
		if tag.aggregate != nil {
			tag = l.copyAggregate("switch.tag", tag, n.Tag)
		} else if isPointerType(tag.type_) && tag.entity == nil && !tag.nilPointer {
			tag = l.copyArgument("switch.tag", callArgument{value: tag}, n.Tag).value
		}
	}
	for i, raw := range n.Body.List {
		clause := raw.(*ast.CaseClause)
		if clause.List == nil {
			continue
		}
		for _, expression := range clause.List {
			condition := l.expr(expression)
			if n.Tag != nil {
				target := l.typeOf(n.Tag)
				if !isInterfaceType(target) {
					target = l.typeOf(expression)
				}
				condition = l.boxed(expression, condition, target)
				equal, ok := l.valueEqual(nil, l.boxed(n.Tag, tag, target), condition, expression)
				if !ok && (currentEntity || condition.isCurrentEntity) {
					l.reportCurrentEntityError(expression)
					continue
				}
				if !ok {
					l.errorAt(expression, "unsupported comparison of %s", l.resolveType(tag.type_))
					continue
				}
				condition = lowerValue{type_: types.Typ[types.Bool], slots: []ir.Expr{equal}}
			}
			if !l.scalarCondition(expression, condition) {
				continue
			}
			next := l.newBlock()
			_ = l.builder.Branch(condition.slots[0], caseBlocks[i], next)
			l.setCurrent(next)
		}
	}
	l.jump(defaultBlock)
	l.breaks = append(l.breaks, exit)
	for i, raw := range n.Body.List {
		l.setCurrent(caseBlocks[i])
		var fallthroughTarget *ir.Block
		if i+1 < len(caseBlocks) {
			fallthroughTarget = caseBlocks[i+1]
		}
		l.fallthroughs = append(l.fallthroughs, fallthroughTarget)
		l.dynamic(func() { l.stmts(raw.(*ast.CaseClause).Body) })
		l.fallthroughs = l.fallthroughs[:len(l.fallthroughs)-1]
		l.jump(exit)
	}
	l.breaks = l.breaks[:len(l.breaks)-1]
	l.setCurrent(exit)
}

func isLocalLoad(expression ir.Expr) bool {
	load, ok := expression.(ir.Load)
	if !ok {
		return false
	}
	switch load.Place.(type) {
	case ir.LocalPlace, ir.IndexedLocalPlace:
		return true
	}
	return false
}

// runsUserCode reports whether evaluating expr may run a function written in
// the engine, which can assign to the variables it captures.
func (l *lowerer) runsUserCode(expr ast.Expr) bool {
	found := false
	ast.Inspect(expr, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || found {
			return !found
		}
		if l.pkg.TypesInfo.Types[call.Fun].IsType() {
			return true
		}
		if _, builtin := calledObject(l.pkg, call.Fun).(*types.Builtin); builtin {
			return true
		}
		library := false
		if fn := calledFunc(l.pkg, call); fn != nil {
			_, library = catalog.LookupObject(fn)
			if !library {
				_, library = intrinsic.LookupObject(fn)
			}
		}
		found = !library || slices.ContainsFunc(call.Args, func(argument ast.Expr) bool {
			return isFunctionType(l.typeOf(argument))
		})
		return !found
	})
	return found
}

// isResult reports whether name declares a result of the current function,
// which can be blank.
func (l *lowerer) isResult(name *ast.Ident) bool {
	return slices.Contains(l.frames[len(l.frames)-1].results, name)
}

func (l *lowerer) assign(n *ast.AssignStmt) {
	if len(n.Lhs) > 1 {
		hasFunc := false
		for _, lhs := range n.Lhs {
			if blankExpr(lhs) {
				continue
			}
			lt := l.typeOf(lhs)
			_, isArr := callableArrayType(lt)
			if isFunctionType(lt) || isArr {
				hasFunc = true
				break
			}
		}
		if hasFunc {
			prevErrs := len(l.errs)
			if len(n.Rhs) == 1 {
				_ = l.expr(n.Rhs[0])
			}
			if len(n.Rhs) != 1 || len(l.errs) == prevErrs {
				l.errorAt(n, "%s", scopeMultiFunctionAssignError())
			}
			for _, lhs := range n.Lhs {
				id, ok := lhs.(*ast.Ident)
				if !ok || id.Name == "_" {
					continue
				}
				obj := l.pkg.TypesInfo.Defs[id]
				if obj == nil {
					continue
				}
				ot := l.resolveType(obj.Type())
				if isFunctionType(ot) {
					cell := l.newCallableCell(id.Name, nil, id)
					cell.poisoned = true
					l.bindCallable(obj, cell)
				} else {
					l.bind(obj, l.placeholderValue(ot, id))
				}
			}
			return
		}
	}
	if bitwise(n.Tok) {
		l.errorAt(n, bitwiseError)
		return
	}
	if len(n.Lhs) == 1 && len(n.Rhs) == 1 {
		if _, callableArray := callableArrayType(l.typeOf(n.Lhs[0])); callableArray {
			identifier, ok := n.Lhs[0].(*ast.Ident)
			if !ok {
				l.errorAt(n.Lhs[0], "whole callable arrays can only be assigned to local variables")
				return
			}
			source := l.expr(n.Rhs[0])
			if source.callableArray == nil {
				l.errorAt(n.Rhs[0], "callable array assignment requires a statically finite fixed array")
				return
			}
			switch n.Tok {
			case token.DEFINE:
				object := l.pkg.TypesInfo.Defs[identifier]
				if object == nil {
					l.errorAt(identifier, "callable array declaration has no object identity")
					return
				}
				l.bind(object, l.copyCallableArray(identifier.Name, source, n))
			case token.ASSIGN:
				destination := l.operand(n.Lhs[0])
				l.storeCallableArray(destination, source, n)
			default:
				l.errorAt(n, "unsupported callable array assignment %s", n.Tok)
			}
			return
		}
	}
	if len(n.Lhs) == 1 && len(n.Rhs) == 1 && blankExpr(n.Lhs[0]) && !l.isResult(n.Lhs[0].(*ast.Ident)) && isFunctionType(l.typeOf(n.Rhs[0])) {
		// go/types records no type for a blank target.
		if _, ok := l.staticCallable(n.Rhs[0]); !ok {
			l.errorAt(n.Rhs[0], "function assignment requires a statically finite callable target")
		}
		return
	}
	if len(n.Lhs) == 1 && len(n.Rhs) == 1 && isFunctionType(l.typeOf(n.Lhs[0])) {
		if indexed, ok := n.Lhs[0].(*ast.IndexExpr); ok {
			array := l.expr(indexed.X)
			index := l.expr(indexed.Index)
			if array.callableArray == nil {
				l.rejectFunctionAssignment(n)
				return
			}
			callable, callableOK := l.staticCallable(n.Rhs[0])
			if !callableOK {
				l.errorAt(n.Rhs[0], "function assignment requires a statically finite callable target")
				return
			}
			if n.Tok != token.ASSIGN {
				l.errorAt(n, "callable array elements only support ordinary assignment")
				return
			}
			l.storeCallableArrayElement(array, index, callable, n)
			return
		}
		identifier, ok := n.Lhs[0].(*ast.Ident)
		if !ok {
			l.errorAt(n.Lhs[0], "%s", scopeFunctionStorageError(scopeNodeText(l.pkg.Fset, n.Lhs[0])))
			return
		}
		callable, ok := l.staticCallable(n.Rhs[0])
		if !ok {
			l.errorAt(n.Rhs[0], "function variable initializer must have one statically known callable target")
			return
		}
		switch n.Tok {
		case token.DEFINE:
			object := l.pkg.TypesInfo.Defs[identifier]
			if object == nil {
				l.errorAt(identifier, "static callable declaration has no object identity")
				return
			}
			l.bindCallable(object, l.callableBinding(object, identifier.Name, callable, n))
		case token.ASSIGN:
			object := l.pkg.TypesInfo.ObjectOf(identifier)
			existing, exists := l.lookupCallable(object)
			if !exists || existing.tag.type_ == nil {
				l.errorAt(n, "callable assignment target is not a mutable local or parameter")
				return
			}
			l.storeCallableCell(existing, callable, n)
		default:
			l.errorAt(n, "unsupported callable assignment %s", n.Tok)
		}
		return
	}
	compound := map[token.Token]resource.RuntimeFunction{
		token.ADD_ASSIGN: resource.RuntimeFunctionAdd, token.SUB_ASSIGN: resource.RuntimeFunctionSubtract,
		token.MUL_ASSIGN: resource.RuntimeFunctionMultiply, token.QUO_ASSIGN: resource.RuntimeFunctionDivide,
		token.REM_ASSIGN: resource.RuntimeFunctionRem,
	}
	if op, ok := compound[n.Tok]; ok {
		if len(n.Lhs) != 1 || len(n.Rhs) != 1 {
			l.errorAt(n, "compound assignment requires one value")
			return
		}
		dst := l.ensureAssignable(l.operand(n.Lhs[0]), n.Lhs[0])
		left := dst
		if len(dst.slots) == 1 && isLocalLoad(dst.slots[0]) && l.runsUserCode(n.Rhs[0]) {
			// Like u = u + h(), sonolus.js reads a local before h runs. Entity
			// memory is read after it, so u += h() keeps that order there.
			left = l.materialize("compound.left", dst, n.Lhs[0])
		}
		rhs := l.materialize("compound.right", l.expr(n.Rhs[0]), n.Rhs[0])
		if len(dst.slots) != 1 || len(rhs.slots) != 1 {
			l.errorAt(n, "compound assignment requires scalar values")
			return
		}
		if (n.Tok == token.QUO_ASSIGN || n.Tok == token.REM_ASSIGN) && !l.requireIntegerDivisor(n, rhs.slots[0], dst.type_, n.Tok) {
			return
		}
		result := ir.Expr(ir.RuntimeCall{Function: op, Args: []ir.Expr{left.slots[0], rhs.slots[0]}, Result: irTypeOf(dst.type_), Pure: true, Pos: sourcePos(l.pkg, n.Pos())})
		if n.Tok == token.QUO_ASSIGN {
			if kind, supported := runtimeBasicKind(dst.type_); !supported {
				l.errorAt(n, "runtime arithmetic does not support %s", dst.type_)
				return
			} else if isRuntimeIntegerKind(kind) {
				result = ir.RuntimeCall{Function: resource.RuntimeFunctionTrunc, Args: []ir.Expr{result}, Result: irTypeOf(dst.type_), Pure: true, Pos: sourcePos(l.pkg, n.Pos())}
			}
		}
		value := lowerValue{type_: dst.type_, slots: []ir.Expr{result}}
		l.store(dst, value, n)
		return
	}
	destinations := make([]lowerValue, len(n.Lhs))
	skipStore := make([]bool, len(n.Lhs))
	newObjects := make([]types.Object, len(n.Lhs))
	for i, lhs := range n.Lhs {
		identifier, ok := lhs.(*ast.Ident)
		switch {
		case ok && identifier.Name == "_" && !l.isResult(identifier):
			skipStore[i] = true
		case ok && n.Tok == token.ASSIGN:
		case ok:
			// Identifier destinations have no evaluation side effects. Resolve
			// them after the RHS so container assignments can rebind backing.
			newObjects[i] = l.pkg.TypesInfo.Defs[identifier]
		default:
			destinations[i] = l.operand(lhs)
		}
	}
	var values []lowerValue
	if len(n.Lhs) == 2 && len(n.Rhs) == 1 {
		if assertion, ok := n.Rhs[0].(*ast.TypeAssertExpr); ok && assertion.Type != nil {
			source := l.expr(assertion.X)
			target := l.typeOf(assertion.Type)
			if isInterfaceType(target) {
				source = l.boxed(assertion.X, source, l.typeOf(assertion.X))
			}
			if source.interface_ != nil {
				value, present := l.interfaceAssertion(assertion, source, target, true, l.frames[len(l.frames)-1].checkedAsserts[assertion])
				values = []lowerValue{l.materialize("assignment.rhs", value, assertion), present}
			} else {
				matches := source.type_ != nil && target != nil && (types.AssignableTo(source.type_, target) || types.Identical(source.type_, target))
				value := l.zeroOf(target, assertion)
				if matches {
					value = source
					value.type_ = target
				}
				boolean := 0.0
				if matches {
					boolean = 1
				}
				values = []lowerValue{l.materialize("assignment.rhs", value, assertion), {type_: types.Typ[types.Bool], slots: []ir.Expr{ir.Const{Value: boolean}}}}
			}
		}
	}
	if values == nil {
		values = make([]lowerValue, len(n.Rhs))
		for i, rhs := range n.Rhs {
			values[i] = l.expr(rhs)
			if values[i].variadic != nil {
				l.errorAt(rhs, "variadic helper parameters cannot be assigned or stored")
				return
			}
			if len(n.Lhs) > 1 {
				values[i] = l.materialize("assignment.rhs", values[i], rhs)
				if i > 0 {
					values[i] = l.detachTargets("assignment.rhs", values[i], n.Lhs[:i], destinations[:i], rhs)
					if values[i].aggregate != nil && !isPointerType(values[i].type_) {
						values[i] = l.copyAggregate("assignment.rhs", values[i], rhs)
					}
				}
			}
		}
	}
	if len(values) == 1 && len(n.Lhs) > 1 {
		values = l.splitMultiValue(values[0], n)
		if values == nil {
			return
		}
	}
	if len(values) != len(n.Lhs) {
		l.errorAt(n, "multiple assignment requires one value per target or one statically typed multi-value result")
		return
	}
	for i, lhs := range n.Lhs {
		if !skipStore[i] {
			values[i] = l.typed(values[i], l.typeOf(lhs))
		}
	}
	for i := 1; i < len(n.Lhs); i++ {
		destinations[i] = l.detachDestination(destinations[i], n.Lhs[:i], destinations[:i], n.Lhs[i])
	}
	for i, object := range newObjects {
		if object == nil {
			continue
		}
		objectType := l.resolveType(object.Type())
		if isFunctionType(objectType) {
			l.rejectFunctionAssignment(n.Lhs[i])
			return
		}
		if values[i].interface_ != nil {
			identifier := n.Lhs[i].(*ast.Ident)
			value := l.storeInterfaceValue(l.newInterfaceVarValue(identifier.Name+".interface", objectType, identifier), values[i], identifier)
			l.bind(object, value)
			skipStore[i] = true
			continue
		}
		if isInterfaceType(objectType) {
			identifier := n.Lhs[i].(*ast.Ident)
			value := l.storeInterfaceValue(l.newInterfaceVarValue(identifier.Name+".interface", objectType, identifier), values[i], identifier)
			l.bind(object, value)
			skipStore[i] = true
			continue
		}
		if values[i].isCurrentEntity && l.frames[len(l.frames)-1].reboundValues[object] {
			l.reportCurrentEntityError(n.Lhs[i])
			values[i].isCurrentEntity = false
		}
		if l.isAggregatePointerType(objectType) && (isAggregatePointerValue(values[i]) || values[i].nilPointer) {
			frame := l.frames[len(l.frames)-1]
			values[i].type_ = objectType
			if frame.reboundValues[object] || values[i].aggregatePointer != nil || values[i].nilPointer {
				identifier := n.Lhs[i].(*ast.Ident)
				bound := l.fixPointer(object, l.copyAggregatePointerValue(identifier.Name, values[i], identifier))
				bound.isCurrentEntity = values[i].isCurrentEntity
				l.bind(object, bound)
			} else {
				l.bind(object, values[i])
			}
			skipStore[i] = true
			continue
		}
		if isStaticPointer(values[i]) {
			values[i].type_ = objectType
			identifier := n.Lhs[i].(*ast.Ident)
			bound := l.copyPointerVariable(object, identifier.Name, values[i], identifier)
			bound.isCurrentEntity = values[i].isCurrentEntity
			l.bind(object, bound)
			skipStore[i] = true
			continue
		}
		if values[i].entity != nil {
			identifier := n.Lhs[i].(*ast.Ident)
			if !types.Identical(objectType, values[i].type_) {
				l.errorAt(identifier, "EntityRef.Get views cannot be stored in interfaces or converted variables")
				skipStore[i] = true
				continue
			}
			l.bind(object, l.allocEntityView(identifier.Name, values[i], identifier))
			skipStore[i] = true
			continue
		}
		if isContainerValue(values[i]) {
			identifier := n.Lhs[i].(*ast.Ident)
			l.bind(object, l.copyContainerValue(identifier.Name, values[i], identifier))
			skipStore[i] = true
			continue
		}
		if values[i].aggregate != nil {
			identifier := n.Lhs[i].(*ast.Ident)
			l.bind(object, l.copyAggregateVar(identifier.Name, values[i], identifier))
			skipStore[i] = true
			continue
		}
		identifier := n.Lhs[i].(*ast.Ident)
		destination := l.allocVar(identifier.Name, objectType)
		if values[i].poisoned || len(destination.places) != len(values[i].slots) && handleStorage(objectType, false) {
			if !values[i].poisoned {
				l.errorAt(identifier, unsupportedHandle)
			}
			destination.poisoned = true
		}
		l.bind(object, destination)
		destinations[i] = destination
	}
	for i, lhs := range n.Lhs {
		if skipStore[i] || destinations[i].poisoned {
			continue
		}
		if newObjects[i] == nil {
			if values[i].isCurrentEntity || destinations[i].isCurrentEntity {
				l.reportCurrentEntityError(lhs)
				continue
			}
			if identifier, ok := lhs.(*ast.Ident); ok {
				if obj := l.pkg.TypesInfo.ObjectOf(identifier); obj != nil {
					if existing, exists := l.lookup(obj); exists && existing.isCurrentEntity {
						l.reportCurrentEntityError(lhs)
						continue
					}
				}
			}
		}
		if newObjects[i] == nil && l.isFunctionTarget(lhs) {
			l.rejectFunctionAssignment(lhs)
			continue
		}
		if identifier, ok := lhs.(*ast.Ident); ok {
			object := l.pkg.TypesInfo.ObjectOf(identifier)
			if object == nil {
				object = l.pkg.TypesInfo.Defs[identifier]
			}
			if object != nil && isInterfaceType(l.resolveType(object.Type())) {
				existing, exists := l.lookup(object)
				if !exists || existing.interface_ == nil {
					existing = l.newInterfaceVarValue(identifier.Name+".interface", object.Type(), identifier)
				}
				existing = l.storeInterfaceValue(existing, values[i], lhs)
				l.rebind(object, existing)
				continue
			}
		}
		if values[i].interface_ != nil {
			if destinations[i].aggregateLoad != nil {
				l.storeAggregatePointerLoad(destinations[i].aggregateLoad, values[i], lhs)
				continue
			}
			if destinations[i].interface_ != nil {
				l.storeInterfaceValue(destinations[i], values[i], lhs)
				continue
			}
			identifier, ok := lhs.(*ast.Ident)
			if !ok {
				l.errorAt(lhs, "finite static interface values can only be assigned to local variables")
				continue
			}
			object := l.pkg.TypesInfo.ObjectOf(identifier)
			if object == nil {
				object = l.pkg.TypesInfo.Defs[identifier]
			}
			if object == nil || !isInterfaceType(l.resolveType(object.Type())) {
				l.errorAt(lhs, "finite static interface assignment requires an interface local")
				continue
			}
			values[i].type_ = object.Type()
			l.rebind(object, values[i])
			continue
		}
		if identifier, ok := lhs.(*ast.Ident); ok && destinations[i].aggregate == nil && destinations[i].aggregatePointer == nil {
			object := l.pkg.TypesInfo.ObjectOf(identifier)
			if object == nil {
				object = l.pkg.TypesInfo.Defs[identifier]
			}
			if existing, exists := l.lookup(object); exists {
				if existing.aggregate != nil || existing.aggregatePointer != nil {
					destinations[i] = existing
				}
			}
		}
		if destinations[i].aggregateLoad != nil {
			l.storeAggregatePointerLoad(destinations[i].aggregateLoad, values[i], lhs)
			continue
		}
		if destinations[i].levelGlobal != nil && values[i].levelGlobal != nil {
			l.store(destinations[i], values[i], lhs)
			continue
		}
		if (destinations[i].aggregate != nil || destinations[i].levelGlobal != nil) && values[i].aggregate != nil {
			l.storeAggregate(destinations[i], values[i], lhs)
			continue
		}
		if destinations[i].interface_ != nil {
			l.storeInterfaceValue(destinations[i], values[i], lhs)
			continue
		}
		if destinations[i].persistentPointer != nil && isStaticPointer(values[i]) {
			l.storePersistentPointer(destinations[i], values[i], lhs)
			continue
		}
		if destinations[i].aggregatePointer != nil && (isAggregatePointerValue(values[i]) || values[i].nilPointer) {
			l.mergeAggregatePointerValue(destinations[i], values[i], lhs)
			continue
		}
		if destinations[i].pointer != nil && isStaticPointer(values[i]) {
			l.mergePointerValue(destinations[i], values[i], lhs)
			continue
		}
		if destinations[i].containerVariant != nil && isContainerValue(values[i]) {
			l.mergeContainerValue(destinations[i], values[i], lhs)
			continue
		}
		if identifier, ok := lhs.(*ast.Ident); ok && values[i].nilPointer {
			object := l.pkg.TypesInfo.ObjectOf(identifier)
			if object == nil {
				object = l.pkg.TypesInfo.Defs[identifier]
			}
			if existing, exists := l.lookup(object); exists && existing.entity != nil {
				l.storeEntityView(existing, values[i], lhs)
				continue
			}
		}
		if isStaticPointer(values[i]) {
			identifier, ok := lhs.(*ast.Ident)
			if !ok {
				l.errorAt(lhs, "pointer aliases can only be assigned to local variables")
				continue
			}
			object := l.pkg.TypesInfo.ObjectOf(identifier)
			if object == nil {
				object = l.pkg.TypesInfo.Defs[identifier]
			}
			existing, exists := l.lookup(object)
			if !exists || !isStaticPointer(existing) {
				l.errorAt(lhs, "pointer alias assignment target has no static address binding")
				continue
			}
			if existing.pointer != nil {
				if existing.pointer == values[i].pointer {
					continue
				}
				existing = l.mergePointerValue(existing, values[i], lhs)
				l.rebind(object, existing)
				continue
			}
			if l.dynamicDepth != 0 {
				if existing.pointer == values[i].pointer && existing.pointer != nil || existing.pointer == nil && values[i].pointer == nil && samePlaces(existing.places, values[i].places) {
					continue
				}
				existing = l.mergePointerValue(existing, values[i], lhs)
				l.rebind(object, existing)
				continue
			}
			l.rebind(object, l.copyPointerValue(identifier.Name, values[i], identifier))
			continue
		}
		if identifier, ok := lhs.(*ast.Ident); ok && values[i].entity == nil {
			if object := l.pkg.TypesInfo.ObjectOf(identifier); object != nil {
				if existing, exists := l.lookup(object); exists && existing.entity != nil {
					l.errorAt(lhs, "EntityRef.Get view locals can only be assigned another EntityRef.Get view")
					continue
				}
			}
		}
		if isContainerValue(values[i]) {
			identifier, ok := lhs.(*ast.Ident)
			if !ok {
				l.errorAt(lhs, "container values can only be assigned to local variables")
				continue
			}
			object := l.pkg.TypesInfo.ObjectOf(identifier)
			if object == nil {
				object = l.pkg.TypesInfo.Defs[identifier]
			}
			if object == nil {
				l.errorAt(lhs, "container assignment target has no object identity")
				continue
			}
			existing, exists := l.lookup(object)
			if !exists || !isContainerValue(existing) {
				l.errorAt(lhs, "container assignment target has no container binding")
				continue
			}
			if existing.containerVariant != nil {
				existing = l.mergeContainerValue(existing, values[i], lhs)
				l.rebind(object, existing)
				continue
			}
			l.rebind(object, l.copyContainerValue(identifier.Name, values[i], identifier))
			continue
		}
		if values[i].entity != nil {
			identifier, ok := lhs.(*ast.Ident)
			if !ok {
				destination := destinations[i]
				if destination.entity == nil {
					l.errorAt(lhs, "%s cannot be stored in level or entity storage; use EntityRef[T] instead", scopeTypeString(l.pkg.Types, values[i].type_))
					continue
				}
				if destination.entity.binding.declaration != values[i].entity.binding.declaration {
					l.errorAt(lhs, "EntityRef.Get view storage must keep one static archetype target")
					continue
				}
				l.store(destination, values[i], lhs)
				continue
			}
			object := l.pkg.TypesInfo.ObjectOf(identifier)
			if object == nil {
				object = l.pkg.TypesInfo.Defs[identifier]
			}
			if object == nil {
				l.errorAt(lhs, "EntityRef.Get proxy assignment target has no object identity")
				continue
			}
			existing, exists := l.lookup(object)
			if !exists || existing.entity == nil {
				l.errorAt(lhs, "EntityRef.Get views can only be assigned to entity-view local variables")
				continue
			}
			l.storeEntityView(existing, values[i], lhs)
			continue
		}
		if len(destinations[i].places) == 0 {
			destinations[i] = l.operand(lhs)
		}
		if destinations[i].static != nil {
			l.errorAt(lhs, immutablePackageError)
			continue
		}
		if len(destinations[i].places) == 0 {
			if identifier, ok := lhs.(*ast.Ident); ok {
				object := l.pkg.TypesInfo.ObjectOf(identifier)
				if object == nil {
					object = l.pkg.TypesInfo.Defs[identifier]
				}
				if object != nil {
					if current, exists := l.lookup(object); exists && len(current.slots) != 0 {
						local := l.allocVar(identifier.Name, object.Type())
						l.store(local, current, identifier)
						l.rebind(object, local)
						destinations[i] = local
					}
				}
			}
		}
		l.store(destinations[i], values[i], lhs)
	}
}

func identifiersAsExprs(ids []*ast.Ident) []ast.Expr {
	result := make([]ast.Expr, len(ids))
	for i, id := range ids {
		result[i] = id
	}
	return result
}

// scalarCondition reports whether a lowered condition is a single slot. A
// condition whose lowering failed (for example indexing an unsupported
// runtime slice) yields no slots; that is reported instead of crashing, unless
// an earlier diagnostic already explains it.
func (l *lowerer) scalarCondition(expression ast.Expr, condition lowerValue) bool {
	if len(condition.slots) == 1 {
		return true
	}
	if len(l.errs) == 0 {
		l.errorAt(expression, "condition requires a scalar boolean value")
	}
	return false
}

func (l *lowerer) ifStmt(n *ast.IfStmt) {
	if n.Init != nil {
		l.stmt(n.Init)
	}
	if condition, ok := constantBool(l.pkg, n.Cond); ok {
		if condition {
			l.stmts(n.Body.List)
		} else if n.Else != nil {
			l.stmt(n.Else)
		}
		return
	}
	cond := l.expr(n.Cond)
	if !l.scalarCondition(n.Cond, cond) {
		return
	}
	if len(cond.slots) == 1 {
		if constant, ok := cond.slots[0].(ir.Const); ok {
			l.noteIfStopCondition()
			if constant.Value != 0 {
				l.stmts(n.Body.List)
			} else if n.Else != nil {
				l.stmt(n.Else)
			}
			return
		}
	}
	thenBlock, elseBlock, merge := l.newBlock(), l.newBlock(), l.newBlock()
	_ = l.builder.Branch(cond.slots[0], thenBlock, elseBlock)
	l.setCurrent(thenBlock)
	l.dynamic(func() { l.stmts(n.Body.List) })
	l.jump(merge)
	l.setCurrent(elseBlock)
	if n.Else != nil {
		l.dynamic(func() { l.stmt(n.Else) })
	}
	l.jump(merge)
	l.setCurrent(merge)
}

func (l *lowerer) forStmt(n *ast.ForStmt, label string) {
	defer l.enterLoop()()
	if n.Init != nil {
		l.stmt(n.Init)
	}
	if n.Cond != nil {
		if condition, ok := constantBool(l.pkg, n.Cond); ok && !condition {
			return
		}
	}
	l.settleLoop(n, l.loopVariables(n), func() { l.forLoop(n, label) })
}

func (l *lowerer) forLoop(n *ast.ForStmt, label string) {
	header, body, post, exit := l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock()
	restoreLabel := l.pushLabel(label, exit, post)
	defer restoreLabel()
	l.jump(header)
	l.setCurrent(header)
	if n.Cond == nil {
		l.jump(body)
	} else {
		c := l.expr(n.Cond)
		if !l.scalarCondition(n.Cond, c) {
			c.slots = []ir.Expr{ir.Const{}}
		}
		_ = l.builder.BranchWithKind(c.slots[0], body, exit, ir.BranchLoop)
	}
	l.breaks = append(l.breaks, exit)
	l.continues = append(l.continues, post)
	l.setCurrent(body)
	l.dynamic(func() { l.stmts(n.Body.List) })
	l.jump(post)
	l.setCurrent(post)
	l.declarePass()
	if n.Post != nil {
		l.dynamic(func() { l.stmt(n.Post) })
	}
	l.jump(header)
	l.breaks = l.breaks[:len(l.breaks)-1]
	l.continues = l.continues[:len(l.continues)-1]
	l.setCurrent(exit)
}

// arrayWithin returns the array type t is or points to.
func arrayWithin(t types.Type) *types.Array {
	if t == nil {
		return nil
	}
	if pointer, ok := types.Unalias(t).Underlying().(*types.Pointer); ok {
		t = pointer.Elem()
	}
	array, _ := types.Unalias(t).Underlying().(*types.Array)
	return array
}

// calls reports whether evaluating an expression calls a function. A conversion or a
// call with a constant result is not a call.
func (l *lowerer) calls(expression ast.Expr) bool {
	found := false
	ast.Inspect(expression, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			found = found || l.pkg.TypesInfo.Types[node].Value == nil && !l.pkg.TypesInfo.Types[node.Fun].IsType()
		}
		return !found
	})
	return found
}

func (l *lowerer) rangeStmt(n *ast.RangeStmt, label string) {
	leave := l.enterLoop()
	defer func() { leave() }()
	if signature, ok := types.Unalias(l.typeOf(n.X)).Underlying().(*types.Signature); ok && signature.Params().Len() == 1 && signature.Results().Len() == 0 {
		yieldSignature, yieldOK := types.Unalias(signature.Params().At(0).Type()).Underlying().(*types.Signature)
		if yieldOK && yieldSignature.Results().Len() == 1 {
			if resultKind, supported := runtimeBasicKind(yieldSignature.Results().At(0).Type()); supported && resultKind == types.Bool && yieldSignature.Params().Len() <= 2 {
				callable, callableOK := l.staticCallable(n.X)
				if !callableOK {
					l.errorAt(n.X, "range-over-func requires one statically known sequence target")
					return
				}
				l.rangeFunc(n, label, callable)
				return
			}
		}
	}
	before, evaluated := l.current(), n.Value != nil || arrayWithin(l.typeOf(n.X)) == nil || l.calls(n.X)
	if !evaluated {
		// Without a second variable Go only takes the length from the type.
		l.setCurrent(l.newBlock())
	}
	collection := l.expr(n.X)
	if !evaluated {
		l.setCurrent(before)
	}
	if collection.stream != nil && collection.stream.length > 1 && !blankExpr(n.Value) {
		l.errorAt(n.X, unsupportedHandle)
		return
	}
	if collection.type_ == nil {
		return
	}
	var pointerArray *types.Array
	var pointerCollection lowerValue
	if pointer, ok := types.Unalias(collection.type_).(*types.Pointer); ok {
		if array, arrayOK := types.Unalias(pointer.Elem()).Underlying().(*types.Array); arrayOK {
			pointerArray = array
			if !blankExpr(n.Value) {
				if collection.nilPointer && array.Len() != 0 {
					l.terminateRuntime(n.X, "nil pointer dereference")
					return
				}
				// The pointer is read once, the array in every pass.
				switch {
				case collection.pointer != nil || collection.persistentPointer != nil:
					collection = l.copyPointerValue("range.pointer", collection, n.X)
				case collection.aggregatePointer != nil:
					collection = l.copyAggregatePointerValue("range.pointer", collection, n.X)
				}
			}
			pointerCollection = collection
		}
	}
	if collection.container == nil && collection.containerVariant != nil {
		slice, ok := types.Unalias(collection.type_).Underlying().(*types.Slice)
		if !ok {
			l.errorAt(n.X, "finite container variant has no slice element layout")
			return
		}
		callables := make([]*staticCallable, len(collection.containerVariant.targets(l, n)))
		for index, alternative := range collection.containerVariant.alternatives {
			iterator := &containerIterator{receiver: alternative, index: true}
			if n.Value != nil {
				iterator.offsets = []int{0}
				iterator.types = []types.Type{slice.Elem()}
			}
			callables[index] = &staticCallable{iterator: iterator}
		}
		frozenTag := l.materialize("range.container.tag", collection.containerVariant.tag, n)
		callable := indexedCallableVariant(l, callables, frozenTag, n)
		l.rangeFunc(n, label, callable)
		return
	}
	if kind, ok := runtimeBasicKind(collection.type_); ok && isRuntimeIntegerKind(kind) {
		l.integerRangeStmt(n, collection, label)
		return
	}
	// The loop sees what its body writes to an array it ranges over by pointer and
	// to a variadic parameter, which is a slice.
	live := pointerArray != nil
	if collection.variadic != nil && collection.variadic.array != nil {
		collection, live = *collection.variadic.array, true
	}
	array, ok := types.Unalias(collection.type_).Underlying().(*types.Array)
	if pointerArray != nil {
		array, ok = pointerArray, true
	}
	if !ok && collection.container == nil && collection.variadic == nil {
		if msg, bad := unsupportedCallbackTypeReason(l.pkg.Types, collection.type_); bad {
			l.errorAt(n.X, "%s", msg)
			return
		}
		l.errorAt(n.X, "range is only supported for integers, fixed arrays or pointers to fixed arrays, variadic parameters, and catalog containers")
		return
	}
	unroll := collection.container == nil && collection.stream == nil && !inMemory(collection)
	var length ir.Expr
	var elementType types.Type
	arrayLength := 0
	if ok {
		if collection.callableArray != nil && !blankExpr(n.Value) {
			collection = l.copyCallableArray("range.callable", collection, n.X)
		} else if collection.aggregate != nil && !live && !blankExpr(n.Value) {
			collection = l.copyAggregate("range.aggregate", collection, n.X)
		} else if !live && !blankExpr(n.Value) {
			snapshot := l.alloc("range.array", collection.type_)
			l.store(snapshot, collection, n.X)
			collection = snapshot
		}
		length = ir.Const{Value: float64(array.Len())}
		elementType = array.Elem()
		arrayLength = int(array.Len())
	} else if collection.variadic != nil {
		length = ir.Const{Value: float64(len(collection.variadic.elements))}
		elementType = collection.variadic.element
		arrayLength = len(collection.variadic.elements)
		if arrayLength > 0 && !isFunctionType(elementType) {
			size := l.runtimeTypeOf(types.NewArray(elementType, 1)).Slots
			backing := l.builder.NewLocal("range.variadic", ir.Type{Name: collection.type_.String() + ".range", Slots: arrayLength * size})
			collection.places = ir.Places(backing)
			collection.slots = make([]ir.Expr, len(collection.places))
			for i, element := range collection.variadic.elements {
				start := i * size
				if len(element.slots) != size && handleStorage(elementType, false) {
					l.errorAt(n, unsupportedHandle)
					return
				}
				if err := l.builder.Store(collection.places[start:start+size], ir.Value{Type: irTypeOf(elementType), Slots: element.slots}, sourcePos(l.pkg, n.Pos())); err != nil {
					l.errorAt(n, "%v", err)
				}
			}
			for i, place := range collection.places {
				collection.slots[i] = ir.Load{Place: place}
			}
		}
	} else {
		lengthValue := l.materialize("range.length", lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{collection.slots[0]}}, n.X)
		length = lengthValue.slots[0]
		slice, sliceOK := types.Unalias(collection.type_).Underlying().(*types.Slice)
		if !sliceOK {
			l.errorAt(n.X, "catalog container has no slice element layout")
			return
		}
		elementType = slice.Elem()
	}
	if unroll {
		leave()
		leave = func() {}
		if !ok && len(collection.places) != 0 {
			collection.type_, collection.variadic = types.NewArray(elementType, int64(arrayLength)), nil
		}
		l.unrolledRange(n, label, collection, arrayLength)
		return
	}
	l.settle(n, func() {
		l.collectionLoop(n, label, collection, pointerCollection, pointerArray, array, length, elementType, arrayLength)
	})
}

// inMemory reports whether an array, or an array a pointer can refer to, is stored
// outside the callback, wherever its own elements point. sonolus.js reads such an
// array in a loop.
func inMemory(value lowerValue) bool {
	if value.levelGlobal != nil || value.persistentPointer != nil {
		return true
	}
	if value.pointerLoad != nil {
		return inMemory(lowerValue{pointer: value.pointerLoad.pointer})
	}
	if value.aggregateLoad != nil {
		return inMemory(lowerValue{aggregatePointer: value.aggregateLoad.pointer})
	}
	if value.pointer != nil {
		return slices.ContainsFunc(value.pointer.alternatives, func(target []ir.Place) bool {
			return len(target) != 0 && isMemoryPlace(target[0])
		})
	}
	if value.aggregatePointer != nil {
		return slices.ContainsFunc(value.aggregatePointer.alternatives, inMemory)
	}
	if len(value.places) != 0 {
		return isMemoryPlace(value.places[0])
	}
	if len(value.slots) != 0 {
		load, ok := value.slots[0].(ir.Load)
		return ok && isMemoryPlace(load.Place)
	}
	return false
}

func isMemoryPlace(place ir.Place) bool {
	_, memory := place.(ir.MemoryPlace)
	return memory
}

// unrolledRange lowers the body once per element. Like sonolus.js, the index and
// constant elements are constants in it.
func (l *lowerer) unrolledRange(n *ast.RangeStmt, label string, collection lowerValue, length int) {
	exit, frame := l.newBlock(), l.frames[len(l.frames)-1]
	element := &ast.IndexExpr{X: n.X, Index: n.X}
	defer l.renewGotoTargets(frame, n.Body)()
	for position := range length {
		errs, next := len(l.errs), l.newBlock()
		index := scalarValue(ir.Const{Value: float64(position)}, types.Typ[types.Int])
		restoreLabel := l.pushLabel(label, exit, next)
		targets, values := []ast.Expr{n.Key}, []lowerValue{index}
		if !blankExpr(n.Value) {
			targets, values = append(targets, n.Value), append(values, l.element(element, collection, index))
		}
		l.assignRangeValues(targets, n.Tok, values)
		if position != 0 {
			l.renewGotoTargets(frame, n.Body)
		}
		l.breaks = append(l.breaks, exit)
		l.continues = append(l.continues, next)
		l.dynamic(func() { l.stmts(n.Body.List) })
		l.jump(next)
		l.breaks = l.breaks[:len(l.breaks)-1]
		l.continues = l.continues[:len(l.continues)-1]
		restoreLabel()
		l.setCurrent(next)
		if len(l.errs) != errs {
			break
		}
	}
	l.jump(exit)
	l.setCurrent(exit)
}

// renewGotoTargets gives the labels of a body lowered again blocks of their own.
func (l *lowerer) renewGotoTargets(frame *lowerFrame, body *ast.BlockStmt) func() {
	previous := maps.Clone(frame.gotoTargets)
	ast.Inspect(body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.LabeledStmt:
			if label, _ := frame.pkg.TypesInfo.Defs[node.Label].(*types.Label); label != nil {
				frame.gotoTargets[label] = l.newBlock()
			}
		}
		return true
	})
	return func() { frame.gotoTargets = previous }
}

func (l *lowerer) collectionLoop(n *ast.RangeStmt, label string, collection, pointerCollection lowerValue, pointerArray, array *types.Array, length ir.Expr, elementType types.Type, arrayLength int) {
	index := l.alloc("range.index", types.Typ[types.Int])
	l.store(index, lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{ir.Const{}}}, n)
	header, body, post, exit := l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock()
	restoreLabel := l.pushLabel(label, exit, post)
	defer restoreLabel()
	l.jump(header)
	l.setCurrent(header)
	condition := ir.RuntimeCall{Function: resource.RuntimeFunctionLess, Args: []ir.Expr{index.slots[0], length}, Result: irTypeOf(types.Typ[types.Bool]), Pure: true, Pos: sourcePos(l.pkg, n.Pos())}
	_ = l.builder.BranchWithKind(condition, body, exit, ir.BranchLoop)
	l.setCurrent(body)
	targets, values := []ast.Expr{n.Key}, []lowerValue{index}
	if !blankExpr(n.Value) {
		size := l.runtimeTypeOf(types.NewArray(elementType, 1)).Slots
		var element lowerValue
		if collection.callableArray != nil {
			element = lowerValue{type_: elementType, callable: indexedCallableVariant(l, collection.callableArray.elements, index, n)}
		} else if collection.aggregate != nil {
			element = l.indexAggregateArray(collection, array, index, n, n.X)
		} else if collection.variadic != nil && isFunctionType(elementType) {
			element = lowerValue{type_: elementType, callable: indexedCallableVariant(l, collection.variadic.callables, index, n)}
		} else if collection.variadic != nil && arrayLength == 0 {
			element = l.zeroRuntimeValue(elementType)
		} else if pointerArray != nil {
			element = l.attachLevelGlobalAggregate(l.element(&ast.IndexExpr{X: n.X, Index: n.X}, pointerCollection, index), n)
		} else if size == 0 {
			element = l.zeroRuntimeValue(elementType)
		} else if collection.container != nil {
			element = l.containerElement(n, collection.container, index.slots[0], 0, size, elementType)
		} else {
			element = lowerValue{type_: elementType, slots: make([]ir.Expr, size), places: make([]ir.Place, size)}
			if len(collection.places) == 0 {
				l.errorAt(n.X, "ranged array must be addressable")
				return
			}
			switch first := collection.places[0].(type) {
			case ir.LocalPlace:
				for offset := 0; offset < size; offset++ {
					place := l.indexedLocal(first, index.slots[0], arrayLength, size, offset, n)
					element.places[offset], element.slots[offset] = place, ir.Load{Place: place}
				}
			case ir.MemoryPlace:
				baseIndex := first.Index
				if _, constant := baseIndex.(ir.Const); !constant {
					baseIndex = l.materialize("range.memory.index", scalarValue(baseIndex, types.Typ[types.Int]), n.X).slots[0]
				}
				baseAddress := baseIndex
				if first.Stride > 0 {
					baseAddress = l.pure(resource.RuntimeFunctionMultiply, n.X, baseAddress, ir.Const{Value: float64(first.Stride)})
				}
				if first.Offset != 0 {
					baseAddress = l.pure(resource.RuntimeFunctionAdd, n.X, baseAddress, ir.Const{Value: float64(first.Offset)})
				}
				elementOffset := l.pure(resource.RuntimeFunctionMultiply, n, index.slots[0], ir.Const{Value: float64(size)})
				address := l.pure(resource.RuntimeFunctionAdd, n, baseAddress, elementOffset)
				for offset := 0; offset < size; offset++ {
					place := l.memory(first.Storage, address, 0, offset, first.Read, first.Write, n)
					element.places[offset], element.slots[offset] = place, ir.Load{Place: place}
				}
			default:
				l.errorAt(n.X, "range does not support array place %T", collection.places[0])
				return
			}
		}
		targets, values = append(targets, n.Value), append(values, element)
	}
	l.assignRangeValues(targets, n.Tok, values)
	l.breaks = append(l.breaks, exit)
	l.continues = append(l.continues, post)
	l.dynamic(func() { l.stmts(n.Body.List) })
	l.jump(post)
	l.setCurrent(post)
	next := lowerValue{type_: types.Typ[types.Int], slots: []ir.Expr{ir.RuntimeCall{Function: resource.RuntimeFunctionAdd, Args: []ir.Expr{index.slots[0], ir.Const{Value: 1}}, Result: irTypeOf(types.Typ[types.Int]), Pure: true, Pos: sourcePos(l.pkg, n.Pos())}}}
	l.store(index, next, n)
	l.jump(header)
	l.breaks = l.breaks[:len(l.breaks)-1]
	l.continues = l.continues[:len(l.continues)-1]
	l.setCurrent(exit)
}

func (l *lowerer) integerRangeStmt(n *ast.RangeStmt, length lowerValue, label string) {
	if !blankExpr(n.Value) {
		l.errorAt(n.Value, "integer range does not produce a second iteration value")
		return
	}
	length = l.materialize("range.length", length, n.X)
	l.settle(n, func() { l.integerLoop(n, length, label) })
}

func (l *lowerer) integerLoop(n *ast.RangeStmt, length lowerValue, label string) {
	index := l.alloc("range.index", length.type_)
	l.store(index, lowerValue{type_: length.type_, slots: []ir.Expr{ir.Const{}}}, n)
	header, body, post, exit := l.newBlock(), l.newBlock(), l.newBlock(), l.newBlock()
	restoreLabel := l.pushLabel(label, exit, post)
	defer restoreLabel()
	l.jump(header)
	l.setCurrent(header)
	condition := ir.RuntimeCall{Function: resource.RuntimeFunctionLess, Args: []ir.Expr{index.slots[0], length.slots[0]}, Result: irTypeOf(types.Typ[types.Bool]), Pure: true, Pos: sourcePos(l.pkg, n.Pos())}
	_ = l.builder.BranchWithKind(condition, body, exit, ir.BranchLoop)
	l.setCurrent(body)
	l.assignRangeValues([]ast.Expr{n.Key}, n.Tok, []lowerValue{index})
	l.breaks = append(l.breaks, exit)
	l.continues = append(l.continues, post)
	l.dynamic(func() { l.stmts(n.Body.List) })
	l.jump(post)
	l.setCurrent(post)
	next := lowerValue{type_: length.type_, slots: []ir.Expr{ir.RuntimeCall{Function: resource.RuntimeFunctionAdd, Args: []ir.Expr{index.slots[0], ir.Const{Value: 1}}, Result: irTypeOf(length.type_), Pure: true, Pos: sourcePos(l.pkg, n.Pos())}}}
	l.store(index, next, n)
	l.jump(header)
	l.breaks = l.breaks[:len(l.breaks)-1]
	l.continues = l.continues[:len(l.continues)-1]
	l.setCurrent(exit)
}

func blankExpr(expr ast.Expr) bool {
	if expr == nil {
		return true
	}
	identifier, ok := expr.(*ast.Ident)
	return ok && identifier.Name == "_"
}

// assignRangeValues assigns the values of one pass. Like an assignment, it evaluates
// all targets before it writes the first one.
func (l *lowerer) assignRangeValues(targets []ast.Expr, op token.Token, values []lowerValue) {
	destinations := make([]lowerValue, len(targets))
	for i, target := range targets {
		if op != token.DEFINE && !blankExpr(target) {
			destinations[i] = l.detachDestination(l.operand(target), targets[:i], destinations[:i], target)
		}
	}
	for i, target := range targets {
		switch {
		case blankExpr(target):
		case op == token.DEFINE:
			l.assignRangeValue(target, op, values[i])
		default:
			l.storeRangeValue(destinations[i], values[i], target)
		}
	}
}

func (l *lowerer) storeRangeValue(destination, value lowerValue, target ast.Expr) {
	if destination.isCurrentEntity || value.isCurrentEntity {
		l.reportCurrentEntityError(target)
		return
	}
	if l.isFunctionTarget(target) {
		l.rejectFunctionAssignment(target)
	} else if destination.aggregateLoad != nil {
		l.storeAggregatePointerLoad(destination.aggregateLoad, value, target)
	} else if destination.aggregate != nil || destination.interface_ != nil || destination.pointer != nil || destination.containerVariant != nil || value.aggregate != nil || isStaticPointer(value) || isContainerValue(value) {
		l.storeDescriptor(destination, value, target)
	} else {
		l.store(destination, value, target)
	}
}

func (l *lowerer) assignRangeValue(target ast.Expr, op token.Token, value lowerValue) {
	if op != token.DEFINE {
		if !blankExpr(target) {
			l.storeRangeValue(l.operand(target), value, target)
		}
		return
	}
	identifier, ok := target.(*ast.Ident)
	if !ok {
		l.errorAt(target, "range declaration target must be an identifier")
		return
	}
	object := l.pkg.TypesInfo.Defs[identifier]
	if object == nil {
		l.errorAt(target, "range declaration has no type object")
		return
	}
	if value.entity != nil {
		l.bind(object, l.allocEntityView(identifier.Name, value, identifier))
		return
	}
	if value.callable != nil {
		l.bindCallable(object, value.callable)
		return
	}
	if value.interface_ != nil {
		l.bind(object, l.materializeVar(identifier.Name+".interface", value, identifier))
		return
	}
	if isAggregatePointerValue(value) {
		l.bind(object, l.copyAggregatePointerValue(identifier.Name, value, identifier))
		return
	}
	if value.aggregate != nil {
		l.bind(object, l.copyAggregateVar(identifier.Name, value, identifier))
		return
	}
	if isStaticPointer(value) {
		l.bind(object, l.copyPointerValue(identifier.Name, value, identifier))
		return
	}
	if isContainerValue(value) {
		l.bind(object, l.copyContainerValue(identifier.Name, value, identifier))
		return
	}
	local := l.allocVar(identifier.Name, object.Type())
	l.bind(object, local)
	l.store(local, value, target)
}

type syntheticCallbackNode struct{ pos token.Pos }

func (n syntheticCallbackNode) Pos() token.Pos { return n.pos }
func (n syntheticCallbackNode) End() token.Pos { return n.pos }

func lowerSyntheticPackagePreprocess(packagesByTypes map[*types.Package]*packages.Package, pkg *packages.Package, packageGlobals map[*source.StaticObject]*LevelGlobalFieldDeclaration, packageInitialization *PackageInitializationDeclaration, m mode.Mode, name string, pos token.Pos) (*ir.Function, []error) {
	builder := ir.NewBuilder(name, ir.Type{Name: "void"})
	l := &lowerer{
		mode: m, phase: "preprocess", packages: packagesByTypes, pkg: pkg, builder: builder,
		callStack: map[any]bool{}, packageGlobals: packageGlobals, packageInitialization: packageInitialization,
	}
	entry := l.newBlock()
	_ = builder.SetEntry(entry)
	l.setCurrent(entry)
	l.initializePackageGlobals(syntheticCallbackNode{pos: pos})
	_ = builder.Return(ir.Value{Type: ir.Type{Name: "void"}})
	if l.usedPlaceholder && len(l.errs) == 0 {
		l.errorAt(syntheticCallbackNode{pos: pos}, "internal compiler error: placeholder value used without a diagnostic")
	}
	if len(l.errs) != 0 {
		sort.SliceStable(l.errs, func(i, j int) bool { return l.errs[i].Error() < l.errs[j].Error() })
		return nil, l.errs
	}
	l.dropViewGuards()
	result, err := builder.Finish()
	if err != nil {
		return nil, []error{fmt.Errorf("callback %s: %w", name, err)}
	}
	if runtimeErrs := validateRuntimeCalls(result); len(runtimeErrs) != 0 {
		for i := range runtimeErrs {
			runtimeErrs[i] = fmt.Errorf("callback %s: %w", name, runtimeErrs[i])
		}
		return nil, runtimeErrs
	}
	return result, nil
}

func lowerCallback(packagesByTypes map[*types.Package]*packages.Package, pkg *packages.Package, decl *ast.FuncDecl, fn *types.Func, fields []*FieldDeclaration, resources *ModeResources, configuration *ConfigurationDeclaration, levelGlobalFields map[*types.Var]*LevelGlobalFieldDeclaration, packageGlobals map[*source.StaticObject]*LevelGlobalFieldDeclaration, packagePointers map[*types.Var]*LevelGlobalFieldDeclaration, packageInitialization *PackageInitializationDeclaration, currentArchetype *ArchetypeDeclaration, archetypes map[*types.Named]archetypeBinding, m mode.Mode, phase string, checks RuntimeChecks) (*ir.Function, bool, []error) {
	if decl == nil {
		return nil, false, nil
	}
	resultType := ir.Type{Name: "void"}
	sig := fn.Type().(*types.Signature)
	if sig.Results().Len() == 1 {
		resultType = irTypeOf(sig.Results().At(0).Type())
	}
	builder := ir.NewBuilder(fn.FullName(), resultType)
	resourceIDs := map[*types.Var][]int{}
	if resources != nil {
		resourceIDs = resources.FieldIDs
	}
	l := &lowerer{mode: m, phase: phase, checks: checks, packages: packagesByTypes, pkg: pkg, builder: builder, callStack: map[any]bool{}, activeFrameIdx: map[any]int{}, resourceIDs: resourceIDs, assignedStreams: resources.assignedStreams, streamSize: resources.StreamSize, configuration: configuration, levelGlobalFields: levelGlobalFields, packageGlobals: packageGlobals, packagePointers: packagePointers, packageInitialization: packageInitialization, currentArchetype: currentArchetype, archetypes: archetypes}
	self := l.scopeCacheKey(fn, fn.Origin().Type().(*types.Signature))
	l.callStack[self], l.activeFrameIdx[self] = true, 0
	if !l.checkFuncScope(pkg, fn, decl.Name, decl.Type, decl.Body, sig) {
		sort.SliceStable(l.errs, func(i, j int) bool { return l.errs[i].Error() < l.errs[j].Error() })
		return nil, false, l.errs
	}
	entry := l.newBlock()
	_ = builder.SetEntry(entry)
	l.setCurrent(entry)
	l.initializePackageGlobals(decl)
	frame := &lowerFrame{pkg: pkg, vars: map[types.Object]lowerValue{}, callables: map[types.Object]*staticCallable{}, returnBlock: l.newBlock()}
	l.prepareControlFlow(frame, decl.Body)
	l.prepareDeferredCalls(frame, decl.Body)
	l.prepareCallableMutability(frame, decl.Body)
	l.prepareValueParameterUsage(frame, decl.Body)
	l.frames = append(l.frames, frame)
	if sig.Recv() != nil {
		stored := make(map[*types.Var]*FieldDeclaration, len(fields))
		for _, field := range fields {
			stored[field.Object] = field
		}
		owner := sig.Recv().Type()
		if pointer, ok := types.Unalias(owner).(*types.Pointer); ok {
			owner = pointer.Elem()
		}
		receiver := l.currentEntity(decl, owner, stored)
		receiver.type_ = sig.Recv().Type()
		receiver.isCurrentEntity = true
		if frame.reboundValues[sig.Recv()] {
			l.reportCurrentEntityError(decl)
			receiver.isCurrentEntity = false
		}
		frame.vars[sig.Recv()] = receiver
	}
	if namedResults(decl.Type) {
		l.declareResults(frame, decl.Type.Results)
	} else if sig.Results().Len() == 1 {
		frame.result = l.allocZeroed("result", sig.Results().At(0).Type(), decl)
	}
	l.stmts(decl.Body.List)
	l.jump(frame.returnBlock)
	l.setCurrent(frame.returnBlock)
	l.runDeferredCalls(frame)
	if result := l.functionResult(frame, nil); result.slots != nil {
		_ = builder.Return(ir.Value{Type: resultType, Slots: result.slots})
	} else {
		_ = builder.Return(ir.Value{Type: resultType})
	}
	l.checkStaticWrites()
	l.checkPassTargets()
	if l.usedPlaceholder && len(l.errs) == 0 {
		l.errorAt(decl, "internal compiler error: placeholder value used without a diagnostic")
	}
	sort.SliceStable(l.errs, func(i, j int) bool { return l.errs[i].Error() < l.errs[j].Error() })
	if len(l.errs) > 0 {
		return nil, l.usesPackageInitialization, l.errs
	}
	l.dropViewGuards()
	result, err := builder.Finish()
	if err != nil {
		return nil, l.usesPackageInitialization, []error{fmt.Errorf("callback %s: %w", fn.FullName(), err)}
	}
	if runtimeErrs := validateRuntimeCalls(result); len(runtimeErrs) != 0 {
		for i := range runtimeErrs {
			runtimeErrs[i] = fmt.Errorf("callback %s: %w", fn.FullName(), runtimeErrs[i])
		}
		return nil, l.usesPackageInitialization, runtimeErrs
	}
	return result, l.usesPackageInitialization, nil
}

// currentEntity is the current entity as a value of t, its archetype or a
// struct embedded in it. It is laid out like any other value of t; a field
// without a storage class has unstored places.
func (l *lowerer) currentEntity(node ast.Node, t types.Type, stored map[*types.Var]*FieldDeclaration) lowerValue {
	value := lowerValue{type_: t, slots: []ir.Expr{}, places: []ir.Place{}}
	var fields []lowerValue
	for field := range t.Underlying().(*types.Struct).Fields() {
		var part lowerValue
		if declaration := stored[field]; declaration != nil {
			part = l.currentEntityField(node, declaration)
		} else if isEmbeddedStruct(field) {
			part = l.currentEntity(node, field.Type(), stored)
		} else {
			part = l.unstoredValue(field)
		}
		fields = append(fields, part)
		value.slots = append(value.slots, part.slots...)
		value.places = append(value.places, part.places...)
	}
	if l.containsAggregateDescriptor(t) {
		value.aggregate = &aggregateValue{fields: fields}
	}
	return value
}

func (l *lowerer) currentEntityField(node ast.Node, field *FieldDeclaration) lowerValue {
	storage, read, write := archetypeStorageAccess(field.Storage, l.mode, l.phase)
	value := lowerValue{type_: field.Type, slots: make([]ir.Expr, field.Size), places: make([]ir.Place, field.Size)}
	for offset := range field.Size {
		place := l.memory(storage, ir.Const{}, 0, field.Offset+offset, read, write, node)
		value.places[offset], value.slots[offset] = place, ir.Load{Place: place}
	}
	if field.PersistentKind == "interface" {
		return l.archetypePersistentInterfaceValue(node, field, value)
	}
	if field.ContainerKind != "" {
		_, key, element, _ := containerTypes(field.Type)
		value.container = &containerValue{kind: field.ContainerKind, capacity: field.Capacity, stride: field.KeySize + field.ElementSize, keySize: field.KeySize, element: element, key: key, memoryStorage: storage, memoryBase: field.Offset + 1, memoryRead: read, memoryWrite: write}
	}
	return value
}

func isEmbeddedStruct(field *types.Var) bool {
	_, ok := field.Type().Underlying().(*types.Struct)
	return ok && field.Embedded() && !isContainerType(field.Type())
}

// unstoredValue is the value of an archetype field without a storage class.
// Nothing can be assigned to it, so that a copy of it is zero.
func (l *lowerer) unstoredValue(field *types.Var) lowerValue {
	t := l.resolveType(field.Type())
	size := l.runtimeTypeOf(types.NewArray(t, 1)).Slots
	value := lowerValue{type_: t, slots: make([]ir.Expr, size), places: make([]ir.Place, size), nilPointer: isPointerType(t)}
	for offset := range size {
		value.slots[offset] = ir.Const{}
		value.places[offset] = ir.MemoryPlace{Storage: "archetype field " + field.Name(), Index: ir.Const{}, Offset: offset}
	}
	return value
}

func isUnstored(place ir.Place) bool {
	memory, ok := place.(ir.MemoryPlace)
	return ok && !memory.Read && !memory.Write
}

// placeValue is what place holds.
func placeValue(place ir.Place) ir.Expr {
	if isUnstored(place) {
		return ir.Const{}
	}
	return ir.Load{Place: place}
}

// storedField returns value, selected from field, unless field is an archetype
// field without a storage class.
func (l *lowerer) storedField(n ast.Node, field *types.Var, value lowerValue) lowerValue {
	if isEmbeddedStruct(field) || !slices.ContainsFunc(value.places, isUnstored) {
		return value
	}
	l.errorAt(n, "archetype field %s has no storage class; tag the field itself, for example with `archetype:\"memory\"`", field.Name())
	return l.newDescriptorCell("unstored", value.type_, n)
}

// archetypeFields maps the fields of an archetype value, with those of its base
// and mixins, to their values.
func (l *lowerer) archetypeFields(n ast.Node, value lowerValue) map[*types.Var]lowerValue {
	result := map[*types.Var]lowerValue{}
	var visit func(lowerValue)
	visit = func(value lowerValue) {
		record := types.Unalias(l.resolveType(value.type_)).Underlying().(*types.Struct)
		for index := range record.NumFields() {
			field := record.Field(index)
			part, ok := l.describedField(n, field.Name(), value, []int{index}, field.Type())
			if !ok {
				part = l.flatField(n, field.Name(), part, []int{index}, field.Type())
			}
			result[field] = part
			if isEmbeddedStruct(field) {
				visit(part)
			}
		}
	}
	visit(value)
	return result
}

func archetypeStorageAccess(storage string, m mode.Mode, phase string) (string, bool, bool) {
	switch storage {
	case "imported", "data":
		return "data", true, phase == "preprocess"
	case "exported":
		return "exported", false, true
	case "shared":
		write := phase == "preprocess" || phase == "updateSequential"
		if m == mode.ModePlay {
			write = write || phase == "touch"
		}
		return "shared", true, write
	default:
		return storage, true, true
	}
}

func runtimeScalarTag(t types.Type) bool {
	basic, ok := t.Underlying().(*types.Basic)
	return ok && basic.Kind() != types.UntypedNil
}

// boxed stores a concrete operand in an interface cell of type target.
func (l *lowerer) boxed(e ast.Expr, v lowerValue, target types.Type) lowerValue {
	target = l.resolveType(target)
	if !isInterfaceType(target) || v.interface_ != nil || v.type_ == nil || isInterfaceType(v.type_) || l.pkg.TypesInfo.Types[e].IsNil() {
		return v
	}
	cell := l.newDescriptorCell("interface.operand", target, e)
	l.storeDescriptor(cell, v, e)
	return cell
}
