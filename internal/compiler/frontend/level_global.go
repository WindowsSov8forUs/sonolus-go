package frontend

import (
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"math"
	"slices"
	"sort"

	"golang.org/x/tools/go/packages"

	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/catalog"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/mode"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/source"
)

func levelGlobalStorage(kind string, currentMode mode.Mode) (string, bool) {
	switch kind {
	case "memory":
		switch currentMode {
		case mode.ModePlay, mode.ModeWatch:
			return "LevelMemory", true
		case mode.ModeTutorial:
			return "TutorialMemory", true
		}
	case "data":
		switch currentMode {
		case mode.ModePlay, mode.ModeWatch:
			return "LevelData", true
		case mode.ModePreview:
			return "PreviewData", true
		case mode.ModeTutorial:
			return "TutorialData", true
		}
	}
	return "", false
}

func packageGlobalStorage(currentMode mode.Mode) (string, bool) {
	if currentMode == mode.ModePreview {
		return levelGlobalStorage("data", currentMode)
	}
	return levelGlobalStorage("memory", currentMode)
}

func levelGlobalStorageAccess(declaration *LevelGlobalFieldDeclaration, currentMode mode.Mode, phase string) (string, bool, bool) {
	storage, kind := declaration.Storage, declaration.Kind
	write := false
	switch kind {
	case "data":
		write = phase == "preprocess"
	case "memory":
		write = levelMemoryWritable(currentMode, phase)
	case "package":
		if currentMode == mode.ModePreview {
			write = phase == "preprocess"
		} else {
			write = levelMemoryWritable(currentMode, phase)
		}
	}
	return storage, true, write
}

func levelMemoryWritable(currentMode mode.Mode, phase string) bool {
	switch currentMode {
	case mode.ModePlay:
		return phase == "preprocess" || phase == "updateSequential" || phase == "touch"
	case mode.ModeWatch:
		return phase == "preprocess" || phase == "updateSequential"
	case mode.ModeTutorial:
		return phase == "preprocess" || phase == "navigate" || phase == "update"
	default:
		return false
	}
}

func staticZero(value source.StaticValue) bool {
	value = dereferenceStatic(value)
	switch value.Kind {
	case source.StaticNil:
		return true
	case source.StaticConstant:
		if value.Exact == nil {
			return false
		}
		switch value.Exact.Kind() {
		case constant.Bool:
			return !constant.BoolVal(value.Exact)
		case constant.String:
			return constant.StringVal(value.Exact) == ""
		default:
			return constant.Sign(value.Exact) == 0
		}
	case source.StaticArray:
		for _, element := range value.Elements {
			if !staticZero(element) {
				return false
			}
		}
		return true
	case source.StaticStruct:
		for _, field := range value.Fields {
			if !staticZero(field.Value) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func orderedPackageGlobals(globals map[*source.StaticObject]*LevelGlobalFieldDeclaration) []*LevelGlobalFieldDeclaration {
	result := make([]*LevelGlobalFieldDeclaration, 0, len(globals))
	for _, declaration := range globals {
		result = append(result, declaration)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Storage != result[j].Storage {
			return result[i].Storage < result[j].Storage
		}
		if result[i].Offset != result[j].Offset {
			return result[i].Offset < result[j].Offset
		}
		return result[i].GoName < result[j].GoName
	})
	return result
}

func markPackageInitialization(declaration *LevelGlobalFieldDeclaration) bool {
	if declaration == nil {
		return false
	}
	required := declaration.PersistentKind == "pointer" && declaration.InitialTarget != nil ||
		declaration.PersistentKind == "interface" && declaration.InitialInterfaceTarget != nil ||
		declaration.HasInitialValue && !staticZero(declaration.InitialValue)
	for _, child := range declaration.Fields {
		required = markPackageInitialization(child) || required
	}
	for _, child := range declaration.Elements {
		required = markPackageInitialization(child) || required
	}
	declaration.RequiresInitialization = required
	return required
}

func staticZeroObjectGraph(value source.StaticValue, seen map[*source.StaticObject]bool) bool {
	if value.Kind == source.StaticPointer && value.Pointer != nil && value.Pointer.Object != nil {
		if seen[value.Pointer.Object] {
			return true
		}
		seen[value.Pointer.Object] = true
		return staticZeroObjectGraph(value.Pointer.Object.Value, seen)
	}
	if value.Kind == source.StaticInterface && value.Dynamic != nil {
		return staticZeroObjectGraph(*value.Dynamic, seen)
	}
	if value.Kind == source.StaticStruct {
		for _, field := range value.Fields {
			if !staticZeroObjectGraph(field.Value, seen) {
				return false
			}
		}
		return true
	}
	if value.Kind == source.StaticArray {
		for _, element := range value.Elements {
			if !staticZeroObjectGraph(element, seen) {
				return false
			}
		}
		return true
	}
	if value.Kind == source.StaticConstant {
		return value.Exact != nil
	}
	return staticZero(value)
}

func levelGlobalContainerCapacity(value source.StaticValue, expected types.Type, name, kind string) (int, error) {
	value = dereferenceStatic(value)
	if value.Kind != source.StaticFunctionCall || value.Call == nil || value.Call.Object == nil || value.Call.Receiver != nil || len(value.Call.Args) != 1 {
		return 0, fmt.Errorf("%s: initialize the container with sonolus.New%s(capacity)", name, kind)
	}
	call := value.Call
	symbol, ok := catalog.LookupObject(call.Object)
	want := map[string]string{"VarArray": "NewVarArray", "ArrayMap": "NewArrayMap", "ArraySet": "NewArraySet"}[kind]
	if !ok || symbol.Package != "sonolus" || symbol.Name != want || symbol.Kind != catalog.KindFunction {
		return 0, fmt.Errorf("%s: initialize the container with sonolus.%s(capacity)", name, want)
	}
	if call.Signature == nil || call.Signature.Results().Len() != 1 || !types.Identical(call.Signature.Results().At(0).Type(), expected) {
		return 0, fmt.Errorf("%s: container constructor has an invalid result type", name)
	}
	capacity, ok := staticInt(call.Args[0])
	if !ok || capacity <= 0 {
		return 0, fmt.Errorf("%s: container capacity must be a positive static integer", name)
	}
	return capacity, nil
}

func containsLevelGlobalSpecial(t types.Type) bool {
	if _, _, _, ok := containerTypes(t); ok {
		return true
	}
	if isPointerType(t) || isInterfaceType(t) {
		return true
	}
	if array, ok := types.Unalias(t).Underlying().(*types.Array); ok {
		return containsLevelGlobalSpecial(array.Elem())
	}
	if record, ok := types.Unalias(t).Underlying().(*types.Struct); ok {
		for index := 0; index < record.NumFields(); index++ {
			if containsLevelGlobalSpecial(record.Field(index).Type()) {
				return true
			}
		}
	}
	return false
}

func persistentLevelGlobalTypeNode(t types.Type, name, kind, storage string) (*LevelGlobalFieldDeclaration, error) {
	return persistentLevelGlobalTypeWithin(t, name, kind, storage, nil)
}

// persistentLevelGlobalTypeWithin lays out t; enclosing lists the types that
// lead to it. A pointer back to one of them would never end.
func persistentLevelGlobalTypeWithin(t types.Type, name, kind, storage string, enclosing []types.Type) (*LevelGlobalFieldDeclaration, error) {
	declaration := &LevelGlobalFieldDeclaration{GoName: name, Kind: kind, Storage: storage, Type: t}
	if kind != "package" && isScopeZeroSizeType(t) {
		return declaration, fmt.Errorf("%s", scopeZeroSizePointerTargetError(nil, t))
	}
	if _, _, _, container := containerTypes(t); container {
		return declaration, fmt.Errorf("persistent pointer target %s cannot contain catalog containers", t)
	}
	if pointer, ok := types.Unalias(t).(*types.Pointer); ok {
		if containsScopeEntityView(pointer.Elem()) {
			return declaration, fmt.Errorf("%s", scopeEntityViewStorageError(name))
		}
		if kind != "package" && isScopeZeroSizeType(pointer.Elem()) {
			return declaration, fmt.Errorf("%s", scopeZeroSizePointerTargetError(nil, pointer.Elem()))
		}
		target, err := persistentLevelGlobalTypeWithin(pointer.Elem(), name+".*", kind, storage, enclosing)
		if err != nil {
			return declaration, err
		}
		declaration.PersistentKind = "pointer"
		declaration.Target = target
		declaration.Size = 1
		return declaration, nil
	}
	if isInterfaceType(t) {
		declaration.PersistentKind = "interface"
		declaration.Size = 2
		return declaration, nil
	}
	if array, ok := types.Unalias(t).Underlying().(*types.Array); ok {
		for index := range int(array.Len()) {
			child, err := persistentLevelGlobalTypeWithin(array.Elem(), fmt.Sprintf("%s[%d]", name, index), kind, storage, enclosing)
			if err != nil {
				return declaration, err
			}
			child.RelativeOffset = declaration.Size
			declaration.Elements = append(declaration.Elements, child)
			declaration.Size += child.Size
		}
		if len(declaration.Elements) != 0 {
			declaration.ElementStride = declaration.Elements[0].Size
		}
		return declaration, nil
	}
	if record, ok := types.Unalias(t).Underlying().(*types.Struct); ok {
		if slices.ContainsFunc(enclosing, func(outer types.Type) bool { return types.Identical(outer, t) }) {
			return declaration, fmt.Errorf("persistent pointer target %s contains a pointer to itself", t)
		}
		enclosing = append(slices.Clip(enclosing), t)
		for index := 0; index < record.NumFields(); index++ {
			field := record.Field(index)
			child, err := persistentLevelGlobalTypeWithin(field.Type(), name+"."+field.Name(), kind, storage, enclosing)
			if err != nil {
				return declaration, err
			}
			child.Object = field
			child.RelativeOffset = declaration.Size
			declaration.Fields = append(declaration.Fields, child)
			declaration.Size += child.Size
		}
		return declaration, nil
	}
	size, err := layoutSize(t)
	if err != nil {
		return declaration, err
	}
	declaration.Size = size
	return declaration, nil
}

func sameLevelGlobalLayout(left, right *LevelGlobalFieldDeclaration) bool {
	if left == nil || right == nil || left.Size != right.Size || left.ContainerKind != right.ContainerKind || left.Capacity != right.Capacity || left.KeySize != right.KeySize || left.ElementSize != right.ElementSize || left.ElementStride != right.ElementStride || left.PersistentKind != right.PersistentKind || len(left.Fields) != len(right.Fields) || len(left.Elements) != len(right.Elements) {
		return false
	}
	if (left.Target == nil) != (right.Target == nil) || left.Target != nil && !sameLevelGlobalLayout(left.Target, right.Target) {
		return false
	}
	for index := range left.Fields {
		if !sameLevelGlobalLayout(left.Fields[index], right.Fields[index]) {
			return false
		}
	}
	for index := range left.Elements {
		if !sameLevelGlobalLayout(left.Elements[index], right.Elements[index]) {
			return false
		}
	}
	return true
}

var errLevelInitialValue = errors.New("runtime level global fields must have zero initial values; initialize them in Preprocess")

func parseLevelGlobalNode(value source.StaticValue, t types.Type, object *types.Var, name, kind, storage string, absoluteOffset int) (*LevelGlobalFieldDeclaration, []error) {
	declaration := &LevelGlobalFieldDeclaration{GoName: name, Kind: kind, Storage: storage, Offset: absoluteOffset, Type: t, Object: object}
	if containsScopeEntityView(t) {
		return declaration, []error{fmt.Errorf("%s: %s", name, scopeEntityViewStorageError(name))}
	}
	containerKind, keyType, elementType, container := containerTypes(t)
	if container {
		capacity, err := levelGlobalContainerCapacity(value, t, name, containerKind)
		if err != nil {
			return declaration, []error{fmt.Errorf("%s: %w", name, err)}
		}
		keySize := 0
		if keyType != nil {
			keySize, err = layoutSize(keyType)
			if err != nil {
				if hasContainerElementDescriptor(keyType) {
					return declaration, []error{fmt.Errorf("%s key: %s", name, scopeContainerElementDescriptorError(nil, keyType))}
				}
				return declaration, []error{fmt.Errorf("%s key: %s", name, scopeStorageUnsupportedError(nil, keyType))}
			}
		}
		elementSize, err := layoutSize(elementType)
		if err != nil {
			if hasContainerElementDescriptor(elementType) {
				return declaration, []error{fmt.Errorf("%s element: %s", name, scopeContainerElementDescriptorError(nil, elementType))}
			}
			return declaration, []error{fmt.Errorf("%s element: %s", name, scopeStorageUnsupportedError(nil, elementType))}
		}
		stride := keySize + elementSize
		if stride < 0 || capacity > (math.MaxInt-1)/max(1, stride) {
			return declaration, []error{fmt.Errorf("%s: container layout is too large", name)}
		}
		declaration.ContainerKind = containerKind
		declaration.Capacity = capacity
		declaration.KeySize = keySize
		declaration.ElementSize = elementSize
		declaration.Size = 1 + capacity*stride
		return declaration, nil
	}
	packageAggregate := kind == "package" && (value.Kind == source.StaticStruct || value.Kind == source.StaticArray)
	if containsLevelGlobalSpecial(t) || packageAggregate {
		rawValue := value
		value = dereferenceStatic(value)
		if pointer, ok := types.Unalias(t).(*types.Pointer); ok {
			if rawValue.Kind != source.StaticNil && kind != "package" {
				return declaration, []error{fmt.Errorf("%s: persistent pointer fields must have nil initial values", name)}
			}
			if rawValue.Kind == source.StaticPointer && rawValue.Pointer != nil && len(rawValue.Pointer.Path) == 0 {
				declaration.InitialTarget = rawValue.Pointer.Object
			}
			target, err := persistentLevelGlobalTypeNode(pointer.Elem(), name+".*", kind, storage)
			if err != nil {
				return declaration, []error{fmt.Errorf("%s: %w", name, err)}
			}
			declaration.PersistentKind = "pointer"
			declaration.Target = target
			declaration.Size = 1
			return declaration, nil
		}
		if isInterfaceType(t) {
			if rawValue.Kind != source.StaticNil && kind != "package" {
				return declaration, []error{fmt.Errorf("%s: persistent interface fields must have nil initial values", name)}
			}
			if kind == "package" && rawValue.Kind == source.StaticInterface && rawValue.Dynamic != nil && rawValue.Dynamic.Kind == source.StaticPointer && rawValue.Dynamic.Pointer != nil && len(rawValue.Dynamic.Pointer.Path) == 0 {
				declaration.InitialInterfaceType = t
				declaration.InitialInterfaceTarget = rawValue.Dynamic.Pointer.Object
			}
			declaration.PersistentKind = "interface"
			declaration.Size = 2
			return declaration, nil
		}
		if record, ok := types.Unalias(t).Underlying().(*types.Struct); ok {
			if value.Kind != source.StaticStruct {
				return declaration, []error{fmt.Errorf("%s: nested level global record must be statically evaluable", name)}
			}
			offset := 0
			var errs []error
			for index := 0; index < record.NumFields(); index++ {
				field := record.Field(index)
				fieldValue, found := staticField(value, field)
				if !found {
					errs = append(errs, fmt.Errorf("%s.%s: field value is not static", name, field.Name()))
					continue
				}
				child, childErrs := parseLevelGlobalNode(fieldValue, field.Type(), field, name+"."+field.Name(), kind, storage, absoluteOffset+offset)
				child.RelativeOffset = offset
				declaration.Fields = append(declaration.Fields, child)
				errs = append(errs, childErrs...)
				offset += child.Size
			}
			declaration.Size = offset
			return declaration, errs
		}
		if array, ok := types.Unalias(t).Underlying().(*types.Array); ok {
			if value.Kind != source.StaticArray || len(value.Elements) != int(array.Len()) {
				return declaration, []error{fmt.Errorf("%s: nested level global array must be statically evaluable", name)}
			}
			var errs []error
			for index, elementValue := range value.Elements {
				child, childErrs := parseLevelGlobalNode(elementValue, array.Elem(), nil, fmt.Sprintf("%s[%d]", name, index), kind, storage, absoluteOffset+declaration.Size)
				child.RelativeOffset = declaration.Size
				if index > 0 && !sameLevelGlobalLayout(declaration.Elements[0], child) {
					errs = append(errs, fmt.Errorf("%s: array elements must use identical container layouts", name))
				}
				declaration.Elements = append(declaration.Elements, child)
				errs = append(errs, childErrs...)
				declaration.Size += child.Size
			}
			if len(declaration.Elements) != 0 {
				declaration.ElementStride = declaration.Elements[0].Size
			}
			return declaration, errs
		}
	}
	if kind == "package" && value.Kind == source.StaticConstant && value.Exact != nil {
		declaration.InitialValue = value
		declaration.HasInitialValue = true
	} else if !staticZero(value) {
		return declaration, []error{fmt.Errorf("%s: %w", name, errLevelInitialValue)}
	}
	size, err := layoutSize(t)
	if err != nil {
		return declaration, []error{fmt.Errorf("%s: %s", name, scopeStorageUnsupportedError(nil, t))}
	}
	declaration.Size = size
	return declaration, nil
}

func parseLevelGlobal(pkg *packages.Package, named *types.Named, singleton *types.Var, tracer *source.ASTTracer, kind, storage string, base int) (*LevelGlobalDeclaration, []error) {
	result := &LevelGlobalDeclaration{PackagePath: pkg.PkgPath, TypeName: named.Obj().Name(), Variable: singleton.Name(), Kind: kind, Storage: storage, Offset: base}
	st, ok := named.Underlying().(*types.Struct)
	if !ok {
		return result, []error{fmt.Errorf("%s: level global marker requires a named struct", named.Obj().Name())}
	}
	binding, err := tracer.EvalObject(singleton)
	if err != nil {
		return result, []error{declarationError(pkg, singleton.Pos(), "%s: level global singleton must be statically evaluable; use a constant or zero initializer", singleton.Name())}
	}
	value := binding.Value
	var errs []error
	offset := base
	for index := 0; index < st.NumFields(); index++ {
		field := st.Field(index)
		id := typeID(field.Type())
		if field.Embedded() && ((kind == "memory" && id == rootID("LevelMemoryResource")) || (kind == "data" && id == rootID("LevelDataResource"))) {
			if _, direct := types.Unalias(field.Type()).(*types.Named); !direct {
				errs = append(errs, fmt.Errorf("%s.%s: level global marker must be embedded as a value", named.Obj().Name(), field.Name()))
			}
			continue
		}
		if field.Embedded() {
			errs = append(errs, fmt.Errorf("%s.%s: level global declarations do not allow additional embedded fields", named.Obj().Name(), field.Name()))
			continue
		}
		if _, exists := archetypeTag(st.Tag(index)); exists {
			errs = append(errs, fmt.Errorf("%s.%s: archetype tags are not valid on level global fields", named.Obj().Name(), field.Name()))
		}
		if handleStorage(field.Type(), true) {
			errs = append(errs, declarationError(pkg, field.Pos(), unsupportedHandle))
			continue
		}
		fieldValue, found := staticField(value, field)
		if !found {
			errs = append(errs, fmt.Errorf("%s.%s: singleton field value is not static", named.Obj().Name(), field.Name()))
			continue
		}
		declaration, fieldErrs := parseLevelGlobalNode(fieldValue, field.Type(), field, named.Obj().Name()+"."+field.Name(), kind, storage, offset)
		for _, err := range fieldErrs {
			pos := field.Pos()
			if errors.Is(err, errLevelInitialValue) {
				pos = levelFieldPosition(pkg, singleton, index, field)
			}
			errs = append(errs, declarationError(pkg, pos, "%v", err))
		}
		result.Fields = append(result.Fields, declaration)
		offset += declaration.Size
	}
	result.Size = offset - base
	return result, errs
}

func levelFieldPosition(pkg *packages.Package, obj *types.Var, index int, field *types.Var) token.Pos {
	init, ok := variableInitializer(pkg, obj)
	if !ok {
		return field.Pos()
	}
	expr := ast.Unparen(init)
	if ptr, ok := expr.(*ast.UnaryExpr); ok && ptr.Op == token.AND {
		expr = ast.Unparen(ptr.X)
	}
	if lit, ok := expr.(*ast.CompositeLit); ok {
		for i, elt := range lit.Elts {
			if pair, keyed := elt.(*ast.KeyValueExpr); keyed {
				if id, ok := pair.Key.(*ast.Ident); ok && id.Name == field.Name() {
					return id.Pos()
				}
			} else if index == i {
				return elt.Pos()
			}
		}
	}
	return init.Pos()
}
