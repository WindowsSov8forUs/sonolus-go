package frontend

import (
	"fmt"
	"go/types"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/tools/go/packages"

	"github.com/WindowsSov8forUs/sonolus-core-go/core/resource"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/mode"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/source"
)

func layoutSize(t types.Type) (int, error) {
	if named, ok := namedType(t); ok && (typeID(named) == rootID("Stream") || typeID(named) == rootID("StreamData")) {
		if named.TypeArgs().Len() != 1 {
			return 0, fmt.Errorf("stream type requires one type argument")
		}
		return layoutSize(named.TypeArgs().At(0))
	}
	if basic, ok := types.Unalias(t).Underlying().(*types.Basic); ok {
		if basic.Info()&(types.IsBoolean|types.IsInteger|types.IsFloat) != 0 {
			return 1, nil
		}
	}
	switch typeID(t) {
	case rootID("Vec2"), rootID("Range"):
		return 2, nil
	case rootID("Rect"):
		return 4, nil
	case rootID("JudgmentWindow"), rootID("JudgmentWindows"):
		return 6, nil
	case rootID("Transform2D"):
		return 9, nil
	case rootID("InvertibleTransform2D"):
		return 18, nil
	case rootID("Quad"):
		return 8, nil
	}
	if strings.HasPrefix(typeID(t), rootID("EntityRef")) {
		return 1, nil
	}
	if array, ok := types.Unalias(t).Underlying().(*types.Array); ok {
		element, err := layoutSize(array.Elem())
		if err != nil {
			return 0, err
		}
		return int(array.Len()) * element, nil
	}
	if record, ok := types.Unalias(t).Underlying().(*types.Struct); ok {
		size := 0
		for i := 0; i < record.NumFields(); i++ {
			field, err := layoutSize(record.Field(i).Type())
			if err != nil {
				return 0, err
			}
			size += field
		}
		return size, nil
	}
	return 0, fmt.Errorf("unsupported runtime field type %s", t.String())
}

func flattenedFieldNames(t types.Type, prefix string) ([]string, error) {
	if named, ok := namedType(t); ok && (typeID(named) == rootID("Stream") || typeID(named) == rootID("StreamData")) {
		if named.TypeArgs().Len() != 1 {
			return nil, fmt.Errorf("stream type requires one type argument")
		}
		return flattenedFieldNames(named.TypeArgs().At(0), prefix)
	}
	if basic, ok := types.Unalias(t).Underlying().(*types.Basic); ok && basic.Info()&(types.IsBoolean|types.IsInteger|types.IsFloat) != 0 {
		return []string{prefix}, nil
	}
	if strings.HasPrefix(typeID(t), rootID("EntityRef")) {
		return []string{prefix}, nil
	}
	if array, ok := types.Unalias(t).Underlying().(*types.Array); ok {
		var result []string
		for index := range int(array.Len()) {
			names, err := flattenedFieldNames(array.Elem(), fmt.Sprintf("%s[%d]", prefix, index))
			if err != nil {
				return nil, err
			}
			result = append(result, names...)
		}
		return result, nil
	}
	if record, ok := types.Unalias(t).Underlying().(*types.Struct); ok {
		var result []string
		for index := 0; index < record.NumFields(); index++ {
			field := record.Field(index)
			names, err := flattenedFieldNames(field.Type(), prefix+"."+lowerSlotFieldName(field.Name()))
			if err != nil {
				return nil, err
			}
			result = append(result, names...)
		}
		if len(result) == 1 {
			return []string{prefix}, nil
		}
		return result, nil
	}
	return nil, fmt.Errorf("unsupported runtime field type %s", t.String())
}

func lowerSlotFieldName(name string) string {
	runes := []rune(name)
	uppercase := 0
	for uppercase < len(runes) && unicode.IsUpper(runes[uppercase]) {
		uppercase++
	}
	if uppercase == 0 {
		return name
	}
	if uppercase > 1 && uppercase < len(runes) && unicode.IsLower(runes[uppercase]) {
		uppercase--
	}
	for index := 0; index < uppercase; index++ {
		runes[index] = unicode.ToLower(runes[index])
	}
	return string(runes)
}

func validDefault(t types.Type, x float64) bool {
	if math.IsInf(x, 0) || math.IsNaN(x) {
		return false
	}
	if typeID(t) == rootID("EntityRef") {
		return x >= -1 && x == math.Trunc(x)
	}
	switch t := t.Underlying().(type) {
	case *types.Basic:
		if t.Info()&types.IsBoolean != 0 {
			return x == 0 || x == 1
		}
		if t.Info()&types.IsInteger != 0 {
			bits := types.SizesFor("gc", "amd64").Sizeof(t) * 8
			if x != math.Trunc(x) {
				return false
			}
			if t.Info()&types.IsUnsigned != 0 {
				return x >= 0 && x < math.Ldexp(1, int(bits))
			}
			limit := math.Ldexp(1, int(bits)-1)
			return x >= -limit && x < limit
		}
		return t.Kind() != types.Float32 || math.Abs(x) <= math.MaxFloat32
	case *types.Array:
		return validDefault(t.Elem(), x)
	case *types.Struct:
		for i := 0; i < t.NumFields(); i++ {
			ft := t.Field(i).Type()
			if size, _ := layoutSize(ft); size == 1 {
				return validDefault(ft, x)
			}
		}
	}
	return false
}

func parseBool(value string) (bool, error) { return strconv.ParseBool(value) }

func isArchetypeBase(t types.Type, m mode.Mode) bool {
	n, ok := namedType(types.Unalias(t))
	if !ok {
		return false
	}
	for _, marker := range structMarkers(n) {
		if marker.id == markerID(m, "Archetype") {
			return true
		}
	}
	return false
}

// Walk only embedded fields of structural mixins. A declared archetype
// already has a layout of its own, and a tagged base is resolved separately.
func indirectArchetype(t types.Type, m mode.Mode, seen map[*types.TypeName]bool) bool {
	n, ok := namedType(types.Unalias(t))
	if !ok || seen[n.Obj()] {
		return false
	}
	st, ok := n.Underlying().(*types.Struct)
	if !ok {
		return false
	}
	seen[n.Obj()] = true
	for f := range st.Fields() {
		if !f.Embedded() {
			continue
		}
		child := f.Type()
		if isArchetypeBase(child, m) || indirectArchetype(child, m, seen) {
			return true
		}
	}
	return false
}

func indirectBaseError(pkg *packages.Package, field *types.Var, m mode.Mode) error {
	return declarationError(pkg, field.Pos(), "%s embeds an archetype indirectly; embed %s.Archetype and the base directly, and tag the base with archetype:\"base\"", field.Name(), m)
}

func missingArchetypeMarker(pkg *packages.Package, n *types.Named, m mode.Mode) error {
	st, ok := n.Underlying().(*types.Struct)
	if !ok || callbacks[m] == nil {
		return nil
	}
	var base, indirect *types.Var
	hasBaseTag, intent := false, false
	for i := 0; i < st.NumFields(); i++ {
		f := st.Field(i)
		if f.Embedded() && isArchetypeBase(f.Type(), m) {
			base = f
			tag, _ := archetypeTag(st.Tag(i))
			hasBaseTag = tag.Flags["base"]
		} else if f.Embedded() && indirectArchetype(f.Type(), m, map[*types.TypeName]bool{}) {
			indirect = f
		}
		if _, tagged := archetypeTag(st.Tag(i)); tagged {
			intent = true
		}
	}
	if base == nil && indirect == nil {
		return nil
	}
	for i := 0; i < n.NumMethods(); i++ {
		fn := n.Method(i)
		if result := callbacks[m][fn.Name()]; result != "" && validCallbackSignature(fn, result, true) == nil {
			intent = true
		}
	}
	if hasBaseTag {
		return declarationError(pkg, base.Pos(), "archetype base %s requires an archetype declaration; embed %s.Archetype directly", base.Name(), m)
	}
	if intent {
		if indirect != nil {
			return indirectBaseError(pkg, indirect, m)
		}
		return declarationError(pkg, base.Pos(), "%s must be tagged as an archetype base; embed %s.Archetype and add archetype:\"base\" to the base field", base.Name(), m)
	}
	return nil
}

func parseArchetype(packagesByTypes map[*types.Package]*packages.Package, pkg *packages.Package, named *types.Named, m mode.Mode, marker tagValue) (*ArchetypeDeclaration, []error) {
	var errs []error
	errs = append(errs, validateTag(named.Obj().Name(), marker, []string{"abstract"}, []string{"name", "hasInput", "key"})...)
	abstract := marker.Flags["abstract"]
	name := marker.Items["name"]
	if name == "" {
		name = named.Obj().Name()
	}
	if primary, ok, _ := primaryDeclarationMarker(named); ok {
		checkNames(pkg, primary.field, &errs, name)
	}
	if abstract {
		if _, exists := marker.Items["name"]; exists {
			errs = append(errs, fmt.Errorf("%s: abstract archetype cannot declare a runtime name", named.Obj().Name()))
		}
		if _, exists := marker.Items["hasInput"]; exists {
			errs = append(errs, fmt.Errorf("%s: abstract archetype cannot declare hasInput", named.Obj().Name()))
		}
		if _, exists := marker.Items["key"]; exists {
			errs = append(errs, fmt.Errorf("%s: abstract archetype cannot declare a key", named.Obj().Name()))
		}
	}
	key := -1.0
	keyText, hasKey := marker.Items["key"]
	if hasKey {
		parsed, err := strconv.ParseFloat(keyText, 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
			errs = append(errs, fmt.Errorf("%s: archetype key must be a finite number", named.Obj().Name()))
		} else {
			key = parsed
		}
	}
	hasInput := false
	if raw, ok := marker.Items["hasInput"]; ok {
		value, err := parseBool(raw)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: invalid hasInput %q", named.Obj().Name(), raw))
		} else {
			hasInput = value
		}
	}
	result := &ArchetypeDeclaration{PackagePath: pkg.PkgPath, TypeName: named.Obj().Name(), Name: name, Abstract: abstract, Key: key, HasKey: hasKey, HasInput: hasInput, Named: named, CallbackOrders: map[string]int{}}
	collector := archetypeFieldCollector{
		packagesByTypes: packagesByTypes,
		mode:            m,
		result:          result,
		offsets:         map[string]int{"data": 0, "memory": 0, "shared": 0, "exported": 0},
		external:        map[string]bool{},
		mixins:          map[*types.Named]string{},
	}
	collector.collect(pkg, named, named.Obj().Name(), true)
	errs = append(errs, collector.errs...)

	return result, errs
}

type archetypeFieldCollector struct {
	packagesByTypes map[*types.Package]*packages.Package
	mode            mode.Mode
	result          *ArchetypeDeclaration
	offsets         map[string]int
	external        map[string]bool
	mixins          map[*types.Named]string
	errs            []error
}

func (c *archetypeFieldCollector) collect(pkg *packages.Package, named *types.Named, path string, declaration bool) {
	st := named.Underlying().(*types.Struct)
	for i := 0; i < st.NumFields(); i++ {
		field := st.Field(i)
		id := typeID(field.Type())
		fieldPath := path + "." + field.Name()
		if problem := archetypeTagProblem(st.Tag(i)); problem != "" {
			if id == markerID(c.mode, "CallbackOrders") {
				problem = "invalid callback order: " + problem
			}
			c.errs = append(c.errs, declarationError(pkg, field.Pos(), "%s; use one archetype tag with distinct keys", problem))
			continue
		}
		if _, ok := sonolusTag(st.Tag(i)); ok {
			replacement := `archetype:"memory"`
			switch id {
			case markerID(c.mode, "Archetype"):
				replacement = `archetype:"name=Note,hasInput=true"`
			case markerID(c.mode, "CallbackOrders"):
				replacement = `archetype:"preprocess=-10"`
			}
			c.errs = append(c.errs, fmt.Errorf("%s: %s: sonolus struct tags are no longer supported for archetypes; use %s", pkg.Fset.Position(field.Pos()), fieldPath, replacement))
		}
		if field.Embedded() {
			if declaration && !isArchetypeBase(field.Type(), c.mode) && indirectArchetype(field.Type(), c.mode, map[*types.TypeName]bool{}) {
				c.errs = append(c.errs, indirectBaseError(pkg, field, c.mode))
				continue
			}
			if tag, ok := archetypeTag(st.Tag(i)); ok && tag.Flags["base"] {
				c.errs = append(c.errs, validateTag(fieldPath, tag, []string{"base"}, nil)...)
				if !declaration {
					c.errs = append(c.errs, fmt.Errorf("%s: archetype base is only allowed directly on an archetype declaration", fieldPath))
					continue
				}
				base, ok := types.Unalias(field.Type()).(*types.Named)
				if !ok {
					c.errs = append(c.errs, fmt.Errorf("%s: archetype base must be a directly embedded named struct type", fieldPath))
				} else if c.result.BaseNamed != nil {
					c.errs = append(c.errs, fmt.Errorf("%s: multiple archetype bases are not allowed", named.Obj().Name()))
				} else {
					c.result.BaseNamed = base
				}
				continue
			}
			if declaration && isArchetypeBase(field.Type(), c.mode) {
				c.errs = append(c.errs, declarationError(pkg, field.Pos(), "%s must be tagged as an archetype base; add archetype:\"base\" to the embedded field", field.Name()))
				continue
			}
			if id == markerID(c.mode, "CallbackOrders") {
				if !declaration {
					c.errs = append(c.errs, declarationError(pkg, field.Pos(), "CallbackOrders must be embedded directly; move it to the archetype declaration"))
					continue
				}
				tag, _ := archetypeTag(st.Tag(i))
				bad := len(tag.Flags) > 0
				for key, raw := range tag.Items {
					order, err := strconv.Atoi(raw)
					known := false
					for name := range callbacks[c.mode] {
						if callbackKey(name) == key {
							known = true
							break
						}
					}
					if err != nil || !known {
						bad = true
						continue
					}
					c.result.CallbackOrders[key] = order
				}
				if bad {
					c.errs = append(c.errs, declarationError(pkg, field.Pos(), "invalid callback order; use callbackName=integer for a callback in this mode"))
				}
				continue
			}
			mixin, ok := types.Unalias(field.Type()).(*types.Named)
			if !ok {
				c.rejectPointerMixin(field, fieldPath)
				continue
			}
			if _, ok := mixin.Underlying().(*types.Struct); !ok {
				continue
			}
			if _, marker, _ := primaryDeclarationMarker(mixin); marker {
				continue
			}
			if first, exists := c.mixins[mixin]; exists {
				c.errs = append(c.errs, fmt.Errorf("%s: structural mixin %s is embedded more than once; first via %s", fieldPath, mixin.Obj().Name(), first))
				continue
			}
			mixinPkg := c.packagesByTypes[mixin.Obj().Pkg()]
			if mixinPkg == nil {
				continue
			}
			c.mixins[mixin] = fieldPath
			c.collect(mixinPkg, mixin, fieldPath, false)
			continue
		}
		c.collectField(named, field, st.Tag(i), fieldPath)
	}
}

// rejectPointerMixin reports storage tags that an embedded pointer would hide.
func (c *archetypeFieldCollector) rejectPointerMixin(field *types.Var, path string) {
	named, ok := namedType(field.Type())
	if !ok || !hasStorageTag(named, map[*types.Named]bool{}) {
		return
	}
	c.errs = append(c.errs, fmt.Errorf("%s: a struct with archetype storage tags must be embedded by value; use %s", path, named.Obj().Name()))
}

func hasStorageTag(named *types.Named, seen map[*types.Named]bool) bool {
	record, ok := named.Underlying().(*types.Struct)
	if !ok || seen[named] {
		return false
	}
	seen[named] = true
	for index := range record.NumFields() {
		if _, ok := archetypeTag(record.Tag(index)); ok {
			return true
		}
		if field := record.Field(index); field.Embedded() {
			if embedded, ok := namedType(field.Type()); ok && hasStorageTag(embedded, seen) {
				return true
			}
		}
	}
	return false
}

func (c *archetypeFieldCollector) collectField(owner *types.Named, field *types.Var, rawTag, path string) {
	tag, ok := archetypeTag(rawTag)
	if !ok {
		return
	}
	pkg := c.packagesByTypes[owner.Obj().Pkg()]
	fieldPath := declarationLocation(pkg, field.Pos()) + ": " + path
	c.errs = append(c.errs, validateTag(fieldPath, tag,
		[]string{"imported", "data", "memory", "shared", "exported"}, []string{"name", "default", "cap"})...)
	storage := ""
	for _, candidate := range []string{"imported", "data", "memory", "shared", "exported"} {
		if tag.Flags[candidate] {
			if storage != "" {
				c.errs = append(c.errs, fmt.Errorf("%s: multiple storage classes", fieldPath))
			}
			storage = candidate
		}
	}
	if storage == "" {
		c.errs = append(c.errs, fmt.Errorf("%s: missing storage class", fieldPath))
		return
	}
	if _, exists := tag.Items["name"]; exists && storage != "imported" && storage != "exported" {
		c.errs = append(c.errs, declarationError(pkg, field.Pos(), "name is only valid for imported or exported fields; remove name from this tag"))
		return
	}
	if handleStorage(field.Type(), true) {
		c.errs = append(c.errs, declarationError(pkg, field.Pos(), unsupportedHandle))
		return
	}
	offsetStorage := storage
	if storage == "imported" || storage == "data" {
		offsetStorage = "data"
	}
	if storage == "exported" && c.mode != mode.ModePlay {
		c.errs = append(c.errs, fmt.Errorf("%s: exports are only available in play mode", fieldPath))
		return
	}
	if containsScopeEntityView(field.Type()) {
		c.errs = append(c.errs, fmt.Errorf("%s: %s", fieldPath, scopeEntityViewStorageError(path)))
		return
	}
	size := 0
	var err error
	persistentKind := ""
	if isInterfaceType(field.Type()) {
		if storage != "shared" {
			c.errs = append(c.errs, fmt.Errorf("%s: archetype interface fields require shared storage", fieldPath))
			return
		}
		size = 2
		persistentKind = "interface"
	} else {
		size, err = layoutSize(field.Type())
	}
	containerKind, keyType, elementType, isContainer := containerTypes(field.Type())
	capacity, keySize, elementSize := 0, 0, 0
	if isContainer {
		raw, exists := tag.Items["cap"]
		if !exists {
			c.errs = append(c.errs, fmt.Errorf("%s: container field requires cap", fieldPath))
			return
		}
		capacity, err = strconv.Atoi(raw)
		if err != nil || capacity <= 0 {
			c.errs = append(c.errs, fmt.Errorf("%s: container cap must be a positive integer", fieldPath))
			return
		}
		if keyType != nil {
			keySize, err = layoutSize(keyType)
			if err != nil {
				if hasContainerElementDescriptor(keyType) {
					c.errs = append(c.errs, fmt.Errorf("%s key: %s", fieldPath, scopeContainerElementDescriptorError(owner.Obj().Pkg(), keyType)))
				} else {
					c.errs = append(c.errs, fmt.Errorf("%s key: %s", fieldPath, scopeStorageUnsupportedError(owner.Obj().Pkg(), keyType)))
				}
				return
			}
		}
		elementSize, err = layoutSize(elementType)
		if err != nil {
			if hasContainerElementDescriptor(elementType) {
				c.errs = append(c.errs, fmt.Errorf("%s element: %s", fieldPath, scopeContainerElementDescriptorError(owner.Obj().Pkg(), elementType)))
			} else {
				c.errs = append(c.errs, fmt.Errorf("%s element: %s", fieldPath, scopeStorageUnsupportedError(owner.Obj().Pkg(), elementType)))
			}
			return
		}
		size = 1 + capacity*(keySize+elementSize)
	} else if _, exists := tag.Items["cap"]; exists {
		c.errs = append(c.errs, fmt.Errorf("%s: cap is only valid for container fields", fieldPath))
	}
	if err != nil {
		c.errs = append(c.errs, fmt.Errorf("%s: %s", fieldPath, scopeStorageUnsupportedError(owner.Obj().Pkg(), field.Type())))
		return
	}
	externalName := tag.Items["name"]
	if externalName == "" {
		externalName = field.Name()
	}
	externalNames := []string(nil)
	if storage == "imported" || storage == "exported" {
		checkNames(pkg, field, &c.errs, externalName)
		externalNames, err = flattenedFieldNames(field.Type(), externalName)
		if err != nil {
			c.errs = append(c.errs, fmt.Errorf("%s: %w", fieldPath, err))
			return
		}
		for _, name := range externalNames {
			if c.external[name] {
				c.errs = append(c.errs, declarationError(pkg, field.Pos(), "%s: duplicate external field name %q; rename the conflicting field", owner.Obj().Name(), name))
				return
			}
			c.external[name] = true
		}
	}
	def := 0.0
	if raw, ok := tag.Items["default"]; ok {
		if storage != "imported" {
			c.errs = append(c.errs, fmt.Errorf("%s: default is only valid for imported fields", fieldPath))
		} else if size != 1 {
			c.errs = append(c.errs, fmt.Errorf("%s: default is only valid for single-slot imported fields", fieldPath))
		} else if value, err := strconv.ParseFloat(raw, 64); err != nil || !validDefault(field.Type(), value) {
			c.errs = append(c.errs, declarationError(pkg, field.Pos(), "invalid default %q for %s; use a finite value representable by the field type", raw, field.Type()))
		} else {
			def = value
		}
	}
	declaration := &FieldDeclaration{GoName: field.Name(), SourcePath: path, ExternalName: externalName, ExternalNames: externalNames, Storage: storage, Offset: c.offsets[offsetStorage], Size: size, Default: def, Type: field.Type(), Object: field, ContainerKind: containerKind, Capacity: capacity, KeySize: keySize, ElementSize: elementSize, PersistentKind: persistentKind}
	c.result.Fields = append(c.result.Fields, declaration)
	if storage == "imported" {
		for index, name := range externalNames {
			c.result.Imports = append(c.result.Imports, resource.EngineDataArchetypeImport{Name: resource.EngineArchetypeDataName(name), Index: c.offsets[offsetStorage] + index, Def: def})
		}
	}
	if storage == "exported" {
		for _, name := range externalNames {
			c.result.Exports = append(c.result.Exports, resource.EngineArchetypeDataName(name))
		}
	}
	c.offsets[offsetStorage] += size
	if capacityLimit, limited := map[string]int{"data": 32, "memory": 64, "shared": 32}[offsetStorage]; limited && c.offsets[offsetStorage] > capacityLimit {
		c.errs = append(c.errs, fmt.Errorf("%s: %s storage exceeds capacity %d", fieldPath, offsetStorage, capacityLimit))
	}
}

func resolveArchetypeInheritance(declarations []*ArchetypeDeclaration) []error {
	byType := make(map[*types.Named]*ArchetypeDeclaration, len(declarations))
	for _, declaration := range declarations {
		byType[declaration.Named] = declaration
	}
	states := make(map[*ArchetypeDeclaration]int, len(declarations))
	var errs []error
	var resolve func(*ArchetypeDeclaration) bool
	resolve = func(declaration *ArchetypeDeclaration) bool {
		switch states[declaration] {
		case 1:
			errs = append(errs, fmt.Errorf("%s: archetype inheritance cycle", declaration.TypeName))
			return false
		case 2:
			return true
		}
		states[declaration] = 1
		if declaration.BaseNamed != nil {
			base := byType[declaration.BaseNamed]
			if base == nil {
				errs = append(errs, fmt.Errorf("%s: archetype base %s is not declared in the current mode", declaration.TypeName, declaration.BaseNamed.Obj().Name()))
				states[declaration] = 2
				return false
			}
			if !resolve(base) {
				states[declaration] = 2
				return false
			}
			declaration.Base = base
			if !declaration.HasKey && base.HasKey {
				declaration.Key, declaration.HasKey = base.Key, true
			}
			if !inheritArchetypeLayout(declaration, base, &errs) {
				states[declaration] = 2
				return false
			}
			declaration.MRO = append([]*ArchetypeDeclaration{declaration}, base.MRO...)
		} else {
			declaration.MRO = []*ArchetypeDeclaration{declaration}
		}
		states[declaration] = 2
		return true
	}
	for _, declaration := range declarations {
		resolve(declaration)
	}
	return errs
}

func inheritArchetypeLayout(derived, base *ArchetypeDeclaration, errs *[]error) bool {
	offsets := map[string]int{"data": 0, "memory": 0, "shared": 0, "exported": 0}
	external := map[string]bool{}
	fields := make([]*FieldDeclaration, 0, len(base.Fields)+len(derived.Fields))
	appendField := func(source *FieldDeclaration, inherited bool) {
		field := *source
		storage := field.Storage
		if storage == "imported" || storage == "data" {
			storage = "data"
		}
		field.Offset = offsets[storage]
		fields = append(fields, &field)
		offsets[storage] += field.Size
		if field.Storage == "imported" || field.Storage == "exported" {
			for _, name := range field.ExternalNames {
				if external[name] && !inherited {
					*errs = append(*errs, fmt.Errorf("%s: duplicate inherited external field name %q", derived.TypeName, name))
				}
				external[name] = true
			}
		}
	}
	for _, field := range base.Fields {
		appendField(field, true)
	}
	for _, field := range derived.Fields {
		for _, inherited := range base.Fields {
			if field.Object == inherited.Object {
				*errs = append(*errs, fmt.Errorf("%s: structural mixin field %s is embedded more than once; first via %s", derived.TypeName, field.SourcePath, inherited.SourcePath))
				return false
			}
			if field.GoName == inherited.GoName {
				*errs = append(*errs, fmt.Errorf("%s: field %q duplicates inherited archetype field", derived.TypeName, field.GoName))
				return false
			}
		}
		appendField(field, false)
	}
	for storage, size := range offsets {
		if limit, limited := map[string]int{"data": 32, "memory": 64, "shared": 32}[storage]; limited && size > limit {
			*errs = append(*errs, fmt.Errorf("%s: inherited %s storage exceeds capacity %d", derived.TypeName, storage, limit))
			return false
		}
	}
	derived.Fields = fields
	derived.Imports = nil
	derived.Exports = nil
	for _, field := range fields {
		if field.Storage == "imported" {
			for index, name := range field.ExternalNames {
				derived.Imports = append(derived.Imports, resource.EngineDataArchetypeImport{Name: resource.EngineArchetypeDataName(name), Index: field.Offset + index, Def: field.Default})
			}
		}
		if field.Storage == "exported" {
			for _, name := range field.ExternalNames {
				derived.Exports = append(derived.Exports, resource.EngineArchetypeDataName(name))
			}
		}
	}
	orders := make(map[string]int, len(base.CallbackOrders)+len(derived.CallbackOrders))
	for key, order := range base.CallbackOrders {
		orders[key] = order
	}
	for key, order := range derived.CallbackOrders {
		orders[key] = order
	}
	derived.CallbackOrders = orders
	return true
}

func archetypeCallbackJobs(packagesByTypes map[*types.Package]*packages.Package, pkg *packages.Package, result *ArchetypeDeclaration, m mode.Mode) ([]callbackJob, []error) {
	var errs []error
	methodSet := types.NewMethodSet(types.NewPointer(result.Named))
	foundOrders := map[string]bool{}
	var jobs []callbackJob
	for i := 0; i < methodSet.Len(); i++ {
		fn, ok := methodSet.At(i).Obj().(*types.Func)
		if !ok {
			continue
		}
		want, isCallback := callbacks[m][fn.Name()]
		if !isCallback {
			continue
		}
		key := callbackKey(fn.Name())
		if err := validCallbackSignature(fn, want, true); err != nil {
			if _, explicit := result.CallbackOrders[key]; explicit {
				foundOrders[key] = true
				errs = append(errs, fmt.Errorf("%s.%s: %w", result.Named.Obj().Name(), fn.Name(), err))
			}
			continue
		}
		foundOrders[key] = true
		if receiver, ok := namedType(fn.Signature().Recv().Type()); ok && receiver.TypeArgs().Len() != 0 {
			errs = append(errs, fmt.Errorf("%s.%s: the generic type %s cannot have callbacks; declare %[2]s on %[1]s and call a method of %[3]s from it", result.Named.Obj().Name(), fn.Name(), receiver.Origin().Obj().Name()))
			continue
		}
		callbackPkg := packagesByTypes[fn.Pkg()]
		if callbackPkg == nil {
			callbackPkg = pkg
		}
		recvType := fn.Type().(*types.Signature).Recv().Type()
		if _, isPtr := types.Unalias(recvType).Underlying().(*types.Pointer); !isPtr {
			errs = append(errs, fmt.Errorf("%s: %s", callbackPkg.Fset.Position(fn.Pos()), scopeCallbackReceiverError(fn.Name(), scopeTypeString(fn.Pkg(), recvType))))
			continue
		}
		decl := findFuncDecl(callbackPkg, fn)
		jobs = append(jobs, callbackJob{key: key, fn: fn, pkg: callbackPkg, decl: decl})
	}
	for key := range result.CallbackOrders {
		if !foundOrders[key] {
			errs = append(errs, fmt.Errorf("%s: callback order for missing or invalid callback %q", result.Named.Obj().Name(), key))
		}
	}
	return jobs, errs
}

func lowerArchetypeCallbacks(packagesByTypes map[*types.Package]*packages.Package, pkg *packages.Package, result *ArchetypeDeclaration, jobs []callbackJob, resources *ModeResources, configuration *ConfigurationDeclaration, levelGlobalFields map[*types.Var]*LevelGlobalFieldDeclaration, packageGlobals map[*source.StaticObject]*LevelGlobalFieldDeclaration, packagePointers map[*types.Var]*LevelGlobalFieldDeclaration, packageInitialization *PackageInitializationDeclaration, archetypes map[*types.Named]archetypeBinding, m mode.Mode, checks RuntimeChecks) []error {
	var errs []error
	callbacks := make([]*CallbackDeclaration, len(jobs))
	jobErrs := make([][]error, len(jobs))
	var wg sync.WaitGroup
	for i, job := range jobs {
		wg.Add(1)
		go func(i int, job callbackJob) {
			defer wg.Done()
			bodyIR, usesPackageInitialization, lowerErrs := lowerCallback(packagesByTypes, job.pkg, job.decl, job.fn, result.Fields, resources, configuration, levelGlobalFields, packageGlobals, packagePointers, packageInitialization, result, archetypes, m, job.key, checks)
			callbacks[i] = &CallbackDeclaration{Name: job.key, Order: result.CallbackOrders[job.key], Function: job.fn, Decl: job.decl, IR: bodyIR, UsesPackageInitialization: usesPackageInitialization}
			jobErrs[i] = lowerErrs
		}(i, job)
	}
	wg.Wait()
	hasPreprocess := false
	for i := range jobs {
		result.Callbacks = append(result.Callbacks, callbacks[i])
		errs = append(errs, jobErrs[i]...)
		hasPreprocess = hasPreprocess || jobs[i].key == "preprocess"
	}
	if packageInitialization != nil && len(jobs) != 0 && !hasPreprocess {
		if _, explicit := result.CallbackOrders["preprocess"]; !explicit {
			name := "(*" + result.PackagePath + "." + result.TypeName + ").packagePreprocess"
			bodyIR, lowerErrs := lowerSyntheticPackagePreprocess(packagesByTypes, pkg, packageGlobals, packageInitialization, m, name, result.Named.Obj().Pos())
			result.Callbacks = append(result.Callbacks, &CallbackDeclaration{Name: "preprocess", IR: bodyIR})
			errs = append(errs, lowerErrs...)
		}
	}
	sort.Slice(result.Callbacks, func(i, j int) bool { return result.Callbacks[i].Name < result.Callbacks[j].Name })
	return errs
}

func staticName(tag tagValue, fallback string) string {
	if value := tag.Items["name"]; value != "" {
		return value
	}
	return fallback
}
