package frontend

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/printer"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/packages"

	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/catalog"
)

const sonolusRootPkg = "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus"

func isSonolusPkg(pkg *types.Package) bool {
	return pkg != nil && (pkg.Path() == sonolusRootPkg || strings.HasPrefix(pkg.Path(), sonolusRootPkg+"/"))
}

func isSonolusType(t types.Type) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj() != nil && isSonolusPkg(n.Obj().Pkg())
}

func isFacadeAPIType(t types.Type) bool {
	n, ok := types.Unalias(t).(*types.Named)
	if !ok || n.Obj() == nil || !isSonolusPkg(n.Obj().Pkg()) || n.Obj().Exported() {
		return false
	}
	_, isStruct := n.Underlying().(*types.Struct)
	return isStruct && strings.HasSuffix(n.Obj().Name(), "API")
}

func isArchetypeStruct(t types.Type) bool {
	return isArchetypeStructWithin(t, map[types.Type]bool{})
}

func isArchetypeStructWithin(t types.Type, seen map[types.Type]bool) bool {
	if t == nil {
		return false
	}
	t = types.Unalias(t)
	if seen[t] {
		return false
	}
	seen[t] = true
	s, ok := t.Underlying().(*types.Struct)
	if !ok {
		return false
	}
	for i := 0; i < s.NumFields(); i++ {
		f := s.Field(i)
		if !f.Embedded() {
			continue
		}
		if n, ok := types.Unalias(f.Type()).(*types.Named); ok && n.Obj() != nil && isSonolusPkg(n.Obj().Pkg()) && n.Obj().Name() == "Archetype" {
			return true
		}
		if isArchetypeStructWithin(f.Type(), seen) {
			return true
		}
	}
	return false
}

func isNamedPointerType(t types.Type) bool {
	if t == nil {
		return false
	}
	un := types.Unalias(t)
	n, ok := un.(*types.Named)
	if !ok || (n.Obj() != nil && isSonolusPkg(n.Obj().Pkg())) {
		return false
	}
	_, isPtr := un.Underlying().(*types.Pointer)
	return isPtr
}

func isEntityViewType(t types.Type) bool {
	if t == nil || isNamedPointerType(t) {
		return false
	}
	p, ok := types.Unalias(t).(*types.Pointer)
	return ok && isArchetypeStruct(p.Elem())
}

func isNonViewPointer(t types.Type) bool {
	if t == nil {
		return false
	}
	_, ok := types.Unalias(t).Underlying().(*types.Pointer)
	return ok && !isEntityViewType(t)
}

func isTypeParamType(t types.Type) bool {
	if t == nil {
		return false
	}
	_, ok := types.Unalias(t).(*types.TypeParam)
	return ok
}

func isScopeZeroSizeType(t types.Type) bool {
	return isScopeZeroSizeWithin(t, map[types.Type]bool{})
}

func isScopeZeroSizeWithin(t types.Type, seen map[types.Type]bool) bool {
	if t == nil || isSonolusType(t) {
		return false
	}
	t = types.Unalias(t)
	if seen[t] {
		return false
	}
	seen[t] = true
	switch u := t.Underlying().(type) {
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if !isScopeZeroSizeWithin(u.Field(i).Type(), seen) {
				return false
			}
		}
		return true
	case *types.Array:
		return u.Len() == 0 || isScopeZeroSizeWithin(u.Elem(), seen)
	}
	return false
}

func isLevelStorageStruct(t types.Type) bool {
	if t == nil || isSonolusType(t) {
		return false
	}
	s, ok := types.Unalias(t).Underlying().(*types.Struct)
	if !ok {
		return false
	}
	for i := 0; i < s.NumFields(); i++ {
		f := s.Field(i)
		if !f.Embedded() {
			continue
		}
		if n, ok := types.Unalias(f.Type()).(*types.Named); ok && n.Obj() != nil && isSonolusPkg(n.Obj().Pkg()) {
			if n.Obj().Name() == "LevelMemoryResource" || n.Obj().Name() == "LevelDataResource" {
				return true
			}
		}
	}
	return false
}

func levelStorageHasPointerFields(t types.Type) bool {
	s, ok := types.Unalias(t).Underlying().(*types.Struct)
	if !ok {
		return false
	}
	for i := 0; i < s.NumFields(); i++ {
		f := s.Field(i)
		if f.Embedded() {
			continue
		}
		if containsUserFieldMatch(f.Type(), isNonViewPointer, map[types.Type]bool{}) {
			return true
		}
	}
	return false
}

func containsUserFieldMatch(t types.Type, match func(types.Type) bool, seen map[types.Type]bool) bool {
	if t == nil {
		return false
	}
	t = types.Unalias(t)
	if match(t) {
		return true
	}
	if isSonolusType(t) || seen[t] {
		return false
	}
	seen[t] = true
	switch u := t.Underlying().(type) {
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if containsUserFieldMatch(u.Field(i).Type(), match, seen) {
				return true
			}
		}
	case *types.Array:
		return containsUserFieldMatch(u.Elem(), match, seen)
	}
	return false
}

func isBareScopeRef(t types.Type) bool {
	return isNonViewPointer(t) || isInterfaceType(t) || isContainerType(t) || isFunctionType(t) || isEntityViewType(t)
}

func isOrContainsScopeRef(t types.Type) bool {
	return containsUserFieldMatch(t, isBareScopeRef, map[types.Type]bool{})
}

func containsScopeEntityView(t types.Type) bool {
	return containsUserFieldMatch(t, isEntityViewType, map[types.Type]bool{})
}

func hasContainerElementDescriptor(t types.Type) bool {
	if t == nil {
		return false
	}
	return containsUserFieldMatch(t, func(x types.Type) bool {
		return isNonViewPointer(x) || isInterfaceType(x) || isContainerType(x) || isFunctionType(x)
	}, map[types.Type]bool{})
}

func scopeRefReturningFuncError(typeStr string) string {
	return fmt.Sprintf("a function that returns %s can only be called directly, passed as an argument, or kept in a variable that never changes; call each function in an if or switch, or use an interface method", typeStr)
}

func scopeGotoAssignError(target string) string {
	return fmt.Sprintf("a function with goto cannot assign %s; use labeled break or continue, or move this part to another function", target)
}

func scopeGotoTypeBranchError() string {
	return "a function with goto cannot use type assertions or type switches; use labeled break or continue, or move this part to another function"
}

func scopeLevelStorageCopyError(name string) string {
	return fmt.Sprintf("level storage object %s cannot be copied or assigned as a whole; keep the data in a struct field and copy that field", name)
}

func scopeLevelStoragePtrFieldsError(name string) string {
	return fmt.Sprintf("level storage object %s has pointer fields, so its address cannot be taken and its methods cannot be called; use its fields directly", name)
}

func scopeTypeString(pkg *types.Package, t types.Type) string {
	if t == nil {
		return "<nil>"
	}
	if pkg != nil {
		return types.TypeString(t, types.RelativeTo(pkg))
	}
	return t.String()
}

func scopeNodeText(fset *token.FileSet, n ast.Node) string {
	var buf bytes.Buffer
	_ = printer.Fprint(&buf, fset, n)
	return strings.Join(strings.Fields(buf.String()), " ")
}

func invalidPointerTargetMessage(pkg *types.Package, elem types.Type) (string, bool) {
	if elem == nil {
		return "", false
	}
	if isEntityViewType(elem) || (!isArchetypeStruct(elem) && containsScopeEntityView(elem)) {
		return fmt.Sprintf("a pointer cannot point to %s; store an EntityRef instead", scopeTypeString(pkg, elem)), true
	}
	_, isFuncArr := callableArrayType(elem)
	if isNonViewPointer(elem) || isInterfaceType(elem) || isFunctionType(elem) || isFuncArr || isContainerType(elem) {
		return fmt.Sprintf("a pointer cannot point to %s; return the new value, or put it in a struct and point to the struct", scopeTypeString(pkg, elem)), true
	}
	return "", false
}

func isDirectOnlyCatalogFunc(sym *catalog.Symbol) bool {
	if sym == nil || sym.Kind != catalog.KindFunction {
		return false
	}
	recipe := catalog.LookupRecipe(sym)
	if recipe.Kind == catalog.RecipeCompileTime {
		return true
	}
	switch sym.Name {
	case "ArchetypeID", "ArchetypeKey", "CurrentEntityRef", "EntityRefMatches", "SortLinkedEntities", "SortDoublyLinkedEntities":
		return true
	}
	return false
}

func (l *lowerer) signatureReturnsScopeRef(sig *types.Signature) (types.Type, bool) {
	if sig == nil {
		return nil, false
	}
	for i := 0; i < sig.Results().Len(); i++ {
		rt := l.resolveType(sig.Results().At(i).Type())
		if isOrContainsScopeRef(rt) {
			return rt, true
		}
	}
	return nil, false
}

func (l *lowerer) scopeCacheKey(fn *types.Func, sourceSig *types.Signature) string {
	var b strings.Builder
	origin := fn.Origin()
	fmt.Fprintf(&b, "%p", origin)
	origSig := origin.Type().(*types.Signature)
	if recv := origSig.Recv(); recv != nil {
		rt := recv.Type()
		if ptr, ok := types.Unalias(rt).(*types.Pointer); ok {
			rt = ptr.Elem()
		}
		if named, ok := types.Unalias(rt).(*types.Named); ok && named.Origin().TypeParams() != nil {
			tps := named.Origin().TypeParams()
			for i := 0; i < tps.Len(); i++ {
				b.WriteByte('|')
				b.WriteString(types.TypeString(l.resolveType(tps.At(i)), nil))
			}
		}
	}
	if tps := sourceSig.TypeParams(); tps != nil {
		for i := 0; i < tps.Len(); i++ {
			b.WriteByte('|')
			b.WriteString(types.TypeString(l.resolveType(tps.At(i)), nil))
		}
	}
	return b.String()
}

func markPoisoned(v *lowerValue) {
	if v == nil {
		return
	}
	v.poisoned = true
	if v.interface_ != nil {
		v.interface_.poisoned = true
	}
	if v.containerVariant != nil {
		v.containerVariant.poisoned = true
	}
	if v.callable != nil {
		v.callable.poisoned = true
	}
	if v.pointer != nil {
		v.pointer.poisoned = true
	}
	if v.aggregatePointer != nil {
		v.aggregatePointer.poisoned = true
	}
	if v.aggregate != nil {
		for i := range v.aggregate.fields {
			markPoisoned(&v.aggregate.fields[i])
		}
	}
	for i := range v.multi {
		markPoisoned(&v.multi[i])
	}
}

func (l *lowerer) placeholderValue(t types.Type, node ast.Node) lowerValue {
	l.usedPlaceholder = true
	if t == nil {
		return lowerValue{poisoned: true}
	}
	t = l.resolveType(t)
	var out lowerValue
	switch {
	case func() bool { _, ok := types.Unalias(t).(*types.Tuple); return ok }():
		tuple := types.Unalias(t).(*types.Tuple)
		parts := make([]lowerValue, tuple.Len())
		for i := 0; i < tuple.Len(); i++ {
			parts[i] = l.placeholderValue(tuple.At(i).Type(), node)
		}
		out = lowerValue{type_: t, multi: parts}
	case isFunctionType(t):
		out = l.zeroRuntimeValue(t)
		out.callable = l.newCallableCell("scope.callable", nil, node)
	case func() bool { _, ok := callableArrayType(t); return ok }():
		out = l.newCallableArray("scope.callable.array", t, node)
	case func() bool { _, ok := l.entityBinding(t); return ok }():
		binding, _ := l.entityBinding(t)
		out = l.newEntityViewLocal("scope.entity", t, binding, node)
	case isContainerType(t):
		out = l.newContainerCell("scope.container", t, node)
	case isInterfaceType(t) || l.isAggregatePointerType(t) || isPointerType(t) || l.containsAggregateDescriptor(t):
		out = l.newDescriptorCell("scope.value", t, node)
	default:
		out = l.zeroRuntimeValue(t)
	}
	markPoisoned(&out)
	return out
}

func (l *lowerer) checkFuncScope(pkg *packages.Package, fn *types.Func, nameNode ast.Node, ftype *ast.FuncType, body *ast.BlockStmt, sig *types.Signature) bool {
	if pkg == nil || body == nil || sig == nil {
		return true
	}
	if l.checkedScopes == nil {
		l.checkedScopes = map[string]bool{}
	}
	var key string
	if fn != nil {
		key = l.scopeCacheKey(fn, sig)
		if passed, ok := l.checkedScopes[key]; ok {
			return passed
		}
	}
	oldPkg := l.pkg
	l.pkg = pkg
	defer func() { l.pkg = oldPkg }()

	before := len(l.errs)
	sc := &scopeChecker{
		l:                    l,
		pkg:                  pkg,
		info:                 pkg.TypesInfo,
		deferCalls:           map[*ast.CallExpr]bool{},
		directCallFun:        map[ast.Expr]bool{},
		reassigned:           map[types.Object]int{},
		noInit:               map[types.Object]bool{},
		variadicParams:       map[types.Object]types.Type{},
		variadicFuncLoopVars: map[types.Object]bool{},
		reportedTypes:        map[string]bool{},
	}
	sc.run(nameNode, ftype, body, sig, fn != nil && len(l.inlineCalls) == 0)
	passed := len(l.errs) == before
	if key != "" {
		l.rememberScope(key, passed)
	}
	return passed
}

type scopeChecker struct {
	l                    *lowerer
	pkg                  *packages.Package
	info                 *types.Info
	hasGoto              bool
	deferCalls           map[*ast.CallExpr]bool
	directCallFun        map[ast.Expr]bool
	reassigned           map[types.Object]int
	noInit               map[types.Object]bool
	variadicParams       map[types.Object]types.Type
	variadicFuncLoopVars map[types.Object]bool
	reportedTypes        map[string]bool
}

func (sc *scopeChecker) typeOf(e ast.Expr) types.Type {
	if e == nil {
		return nil
	}
	e = ast.Unparen(e)
	if tv, ok := sc.info.Types[e]; ok && tv.Type != nil {
		return sc.l.resolveType(tv.Type)
	}
	if id, ok := e.(*ast.Ident); ok {
		if obj := sc.info.ObjectOf(id); obj != nil {
			return sc.l.resolveType(obj.Type())
		}
	}
	return nil
}

func (sc *scopeChecker) typeStr(t types.Type) string {
	return scopeTypeString(sc.pkg.Types, t)
}

func (sc *scopeChecker) nodeStr(n ast.Node) string {
	return scopeNodeText(sc.pkg.Fset, n)
}

func (sc *scopeChecker) registerVariadicParams(ftype *ast.FuncType, sig *types.Signature) {
	if sig != nil && sig.Variadic() && sig.Params().Len() > 0 {
		last := sig.Params().At(sig.Params().Len() - 1)
		if sl, ok := types.Unalias(sc.l.resolveType(last.Type())).Underlying().(*types.Slice); ok {
			sc.variadicParams[last] = sc.l.resolveType(sl.Elem())
		}
	}
	if ftype != nil && ftype.Params != nil && len(ftype.Params.List) > 0 {
		lastField := ftype.Params.List[len(ftype.Params.List)-1]
		if ell, ok := lastField.Type.(*ast.Ellipsis); ok {
			elemT := sc.typeOf(ell.Elt)
			for _, nm := range lastField.Names {
				if obj := sc.info.Defs[nm]; obj != nil && elemT != nil {
					sc.variadicParams[obj] = elemT
				}
			}
		}
	}
}

func (sc *scopeChecker) prescan(ftype *ast.FuncType, body *ast.BlockStmt, sig *types.Signature) {
	sc.registerVariadicParams(ftype, sig)
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncLit:
			if litSig, ok := sc.typeOf(x).Underlying().(*types.Signature); ok {
				sc.registerVariadicParams(x.Type, litSig)
			}
		case *ast.BranchStmt:
			if x.Tok == token.GOTO {
				sc.hasGoto = true
			}
		case *ast.DeferStmt:
			if x.Call != nil {
				sc.deferCalls[x.Call] = true
			}
		case *ast.GenDecl:
			if x.Tok == token.VAR {
				for _, sp := range x.Specs {
					vs, ok := sp.(*ast.ValueSpec)
					if !ok || len(vs.Values) != 0 {
						continue
					}
					for _, id := range vs.Names {
						if obj := sc.info.ObjectOf(id); obj != nil {
							sc.noInit[obj] = true
						}
					}
				}
			}
		case *ast.AssignStmt:
			for _, lhs := range x.Lhs {
				id, ok := ast.Unparen(lhs).(*ast.Ident)
				if !ok || id.Name == "_" {
					continue
				}
				if x.Tok == token.ASSIGN || (x.Tok == token.DEFINE && sc.info.Defs[id] == nil) {
					if obj := sc.info.ObjectOf(id); obj != nil {
						sc.reassigned[obj]++
					}
				}
			}
		}
		return true
	})
	// Second lightweight pass so deferCalls and variadicParams are populated.
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			if sc.deferCalls[x] || sc.info.Types[ast.Unparen(x.Fun)].IsType() {
				return true
			}
			fu := ast.Unparen(x.Fun)
			sc.directCallFun[fu] = true
			switch ix := fu.(type) {
			case *ast.IndexExpr:
				if sc.info.Types[ast.Unparen(ix.Index)].IsType() {
					sc.directCallFun[ast.Unparen(ix.X)] = true
				}
			case *ast.IndexListExpr:
				if len(ix.Indices) > 0 && sc.info.Types[ast.Unparen(ix.Indices[0])].IsType() {
					sc.directCallFun[ast.Unparen(ix.X)] = true
				}
			}
		case *ast.RangeStmt:
			if x.Tok == token.ASSIGN {
				for _, lhs := range []ast.Expr{x.Key, x.Value} {
					if lhs == nil {
						continue
					}
					if id, ok := ast.Unparen(lhs).(*ast.Ident); ok && id.Name != "_" {
						if obj := sc.info.ObjectOf(id); obj != nil {
							sc.reassigned[obj]++
						}
					}
				}
			}
			if xObj := exprVarObject(sc.info, x.X); xObj != nil {
				if elemT, ok := sc.variadicParams[xObj]; ok && isFunctionType(elemT) && x.Value != nil {
					if id, ok := ast.Unparen(x.Value).(*ast.Ident); ok && id.Name != "_" {
						if obj := sc.info.ObjectOf(id); obj != nil {
							sc.variadicFuncLoopVars[obj] = true
						}
					}
				}
			}
		}
		return true
	})
}

func (sc *scopeChecker) checkTypeOnce(node ast.Node, t types.Type) {
	sc.checkTypeWithin(node, t, map[types.Type]bool{})
}

func (sc *scopeChecker) reportTypeRule(node ast.Node, ruleKey, format string, args ...any) {
	if sc.reportedTypes[ruleKey] {
		return
	}
	sc.reportedTypes[ruleKey] = true
	sc.l.errorAt(node, format, args...)
}

func (sc *scopeChecker) checkTypeWithin(node ast.Node, t types.Type, seen map[types.Type]bool) {
	if t == nil {
		return
	}
	t = sc.l.resolveType(t)
	un := types.Unalias(t)
	if seen[un] {
		return
	}
	seen[un] = true

	if isNamedPointerType(un) {
		sc.reportTypeRule(node, "r2:"+types.TypeString(un, nil), "named pointer type %s is not supported; use an alias, e.g. type Q = *T", sc.typeStr(un))
		return
	}
	if _, key, elem, ok := containerTypes(un); ok {
		if key != nil && isScopeZeroSizeType(key) {
			sc.reportTypeRule(node, "r10:"+types.TypeString(key, nil), "type %s takes no space and cannot be a container element", sc.typeStr(key))
			return
		}
		if isScopeZeroSizeType(elem) {
			sc.reportTypeRule(node, "r10:"+types.TypeString(elem, nil), "type %s takes no space and cannot be a container element", sc.typeStr(elem))
			return
		}
		if key != nil {
			sc.checkTypeWithin(node, key, seen)
		}
		sc.checkTypeWithin(node, elem, seen)
		return
	}
	if isNonViewPointer(un) {
		elem := un.Underlying().(*types.Pointer).Elem()
		if msg, bad := invalidPointerTargetMessage(sc.pkg.Types, elem); bad {
			sc.reportTypeRule(node, "r1:"+types.TypeString(elem, nil), "%s", msg)
			return
		}
		sc.checkTypeWithin(node, elem, seen)
		return
	}
	if arr, ok := callableArrayType(un); ok {
		elemSig := arr.Elem().Underlying().(*types.Signature)
		if badRet, bad := sc.l.signatureReturnsScopeRef(elemSig); bad {
			sc.reportTypeRule(node, "r6arr:"+types.TypeString(badRet, nil), "%s", scopeRefReturningFuncError(sc.typeStr(badRet)))
			return
		}
	}
	if fsig, ok := un.Underlying().(*types.Signature); ok {
		for i := 0; i < fsig.Results().Len(); i++ {
			rt := sc.l.resolveType(fsig.Results().At(i).Type())
			if innerSig, ok := types.Unalias(rt).Underlying().(*types.Signature); ok {
				if badRet, bad := sc.l.signatureReturnsScopeRef(innerSig); bad {
					sc.reportTypeRule(node, "r6ret:"+types.TypeString(badRet, nil), "%s", scopeRefReturningFuncError(sc.typeStr(badRet)))
					return
				}
			}
		}
		for i := 0; i < fsig.Params().Len(); i++ {
			pt := sc.l.resolveType(fsig.Params().At(i).Type())
			if fsig.Variadic() && i == fsig.Params().Len()-1 {
				if sl, ok := types.Unalias(pt).Underlying().(*types.Slice); ok {
					pt = sl.Elem()
				}
			}
			sc.checkTypeWithin(node, pt, seen)
		}
		for i := 0; i < fsig.Results().Len(); i++ {
			sc.checkTypeWithin(node, fsig.Results().At(i).Type(), seen)
		}
		return
	}
	if isSonolusType(un) || isEntityViewType(un) {
		return
	}
	switch u := un.Underlying().(type) {
	case *types.Array:
		sc.checkTypeWithin(node, u.Elem(), seen)
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			sc.checkTypeWithin(node, u.Field(i).Type(), seen)
		}
	}
}

func (sc *scopeChecker) checkSignature(posNode ast.Node, ftype *ast.FuncType, sig *types.Signature, isCallback bool) {
	if sig == nil {
		return
	}
	if !isCallback && sig.Recv() != nil {
		sc.checkTypeOnce(posNode, sig.Recv().Type())
	}
	for i := 0; i < sig.Params().Len(); i++ {
		p := sig.Params().At(i)
		pt := sc.l.resolveType(p.Type())
		if sig.Variadic() && i == sig.Params().Len()-1 {
			if sl, ok := types.Unalias(pt).Underlying().(*types.Slice); ok {
				pt = sl.Elem()
			}
		}
		pNode := posNode
		if ftype != nil && ftype.Params != nil {
			if found := paramIdent(ftype.Params, i); found != nil {
				pNode = found
			}
		}
		sc.checkTypeOnce(pNode, pt)
		if fsig, ok := types.Unalias(pt).Underlying().(*types.Signature); ok && sc.reassigned[p] > 0 {
			if badRet, bad := sc.l.signatureReturnsScopeRef(fsig); bad {
				sc.l.errorAt(pNode, "%s", scopeRefReturningFuncError(sc.typeStr(badRet)))
			}
		}
	}
	for i := 0; i < sig.Results().Len(); i++ {
		rt := sc.l.resolveType(sig.Results().At(i).Type())
		sc.checkTypeOnce(posNode, rt)
		if innerSig, ok := types.Unalias(rt).Underlying().(*types.Signature); ok {
			if badRet, bad := sc.l.signatureReturnsScopeRef(innerSig); bad {
				sc.reportTypeRule(posNode, "r6ret:"+types.TypeString(badRet, nil), "%s", scopeRefReturningFuncError(sc.typeStr(badRet)))
			}
		}
	}
	if sig.Results().Len() > 1 {
		for i := 0; i < sig.Results().Len(); i++ {
			rt := sc.l.resolveType(sig.Results().At(i).Type())
			if isForbiddenMultiResultType(rt) {
				sc.l.errorAt(posNode, "a function with several results cannot return %s; put the results in one struct", sc.typeStr(rt))
				break
			}
		}
	}
	if ftype != nil && ftype.Results != nil {
		idx := 0
		for _, field := range ftype.Results.List {
			if len(field.Names) == 0 {
				idx++
				continue
			}
			for _, nm := range field.Names {
				if idx < sig.Results().Len() {
					rt := sc.l.resolveType(sig.Results().At(idx).Type())
					if nm.Name != "" && (isContainerType(rt) || isEntityViewType(rt)) {
						sc.l.errorAt(nm, "a container or entity view result cannot be named; remove the name")
					}
				}
				idx++
			}
		}
	}
}

func isForbiddenMultiResultType(rt types.Type) bool {
	if isInterfaceType(rt) || isContainerType(rt) || isFunctionType(rt) {
		return true
	}
	if isSonolusType(rt) || isNonViewPointer(rt) || isEntityViewType(rt) {
		return false
	}
	return isOrContainsScopeRef(rt)
}

func paramIdent(fl *ast.FieldList, paramIdx int) ast.Node {
	cur := 0
	for _, field := range fl.List {
		if len(field.Names) == 0 {
			if cur == paramIdx {
				return field
			}
			cur++
			continue
		}
		for _, nm := range field.Names {
			if cur == paramIdx {
				return nm
			}
			cur++
		}
	}
	return nil
}

func (sc *scopeChecker) checkInterfaceStore(node ast.Node, ifaceType, valueType types.Type, isNil bool) {
	if isNil || ifaceType == nil || valueType == nil || !isInterfaceType(ifaceType) || isInterfaceType(valueType) || isTypeParamType(valueType) {
		return
	}
	if isContainerType(valueType) {
		sc.l.errorAt(node, "%s cannot be stored in interface %s; wrap it in your own struct", sc.typeStr(valueType), sc.typeStr(ifaceType))
		return
	}
	if !isEntityViewType(valueType) && containsScopeEntityView(valueType) {
		sc.l.errorAt(node, "%s cannot be stored in interface %s; store an EntityRef instead", sc.typeStr(valueType), sc.typeStr(ifaceType))
		return
	}
	if isEntityViewType(valueType) {
		return
	}
	iface, ok := types.Unalias(ifaceType).Underlying().(*types.Interface)
	if !ok || iface.NumMethods() == 0 {
		return
	}
	for i := 0; i < iface.NumMethods(); i++ {
		m := iface.Method(i)
		obj, _, _ := types.LookupFieldOrMethod(valueType, false, m.Pkg(), m.Name())
		if obj != nil && isSonolusPkg(obj.Pkg()) {
			sc.l.errorAt(node, "%s cannot be stored in interface %s; wrap it in your own struct", sc.typeStr(valueType), sc.typeStr(ifaceType))
			return
		}
	}
}

func (sc *scopeChecker) isNilExpr(e ast.Expr) bool {
	return e != nil && sc.info.Types[ast.Unparen(e)].IsNil()
}

func (sc *scopeChecker) checkExprsToTypes(exprs []ast.Expr, targets []types.Type) {
	if len(targets) == 0 || len(exprs) == 0 {
		return
	}
	if len(exprs) == 1 && len(targets) > 1 {
		if tuple, ok := types.Unalias(sc.typeOf(exprs[0])).(*types.Tuple); ok && tuple.Len() == len(targets) {
			for i := 0; i < tuple.Len(); i++ {
				sc.checkInterfaceStore(exprs[0], targets[i], sc.l.resolveType(tuple.At(i).Type()), false)
			}
			return
		}
	}
	for i := 0; i < len(exprs) && i < len(targets); i++ {
		sc.checkInterfaceStore(exprs[i], targets[i], sc.typeOf(exprs[i]), sc.isNilExpr(exprs[i]))
	}
}

func (sc *scopeChecker) checkGenericInstance(id *ast.Ident) {
	inst, ok := sc.info.Instances[id]
	if !ok || inst.TypeArgs == nil {
		return
	}
	var tparams *types.TypeParamList
	switch obj := sc.info.ObjectOf(id).(type) {
	case *types.Func:
		tparams = obj.Origin().Type().(*types.Signature).TypeParams()
	case *types.TypeName:
		if named, ok := types.Unalias(obj.Type()).(*types.Named); ok {
			tparams = named.Origin().TypeParams()
		}
	}
	if tparams == nil {
		return
	}
	for i := 0; i < tparams.Len() && i < inst.TypeArgs.Len(); i++ {
		tp := tparams.At(i)
		actual := sc.l.resolveType(inst.TypeArgs.At(i))
		sc.checkTypeOnce(id, actual)
		if isInterfaceType(actual) || isTypeParamType(actual) {
			continue
		}
		constraint, ok := tp.Constraint().Underlying().(*types.Interface)
		if !ok || constraint.NumMethods() == 0 {
			continue
		}
		for m := 0; m < constraint.NumMethods(); m++ {
			method := constraint.Method(m)
			obj, index, _ := types.LookupFieldOrMethod(actual, false, method.Pkg(), method.Name())
			if obj == nil || !isSonolusPkg(obj.Pkg()) {
				continue
			}
			msig, _ := method.Type().(*types.Signature)
			if len(index) > 1 || (isSonolusType(actual) && signatureMentionsTypeParam(msig, tp)) {
				sc.l.errorAt(id, "type %s cannot satisfy the constraint %s; wrap it in your own struct", sc.typeStr(actual), sc.typeStr(tp.Constraint()))
				break
			}
		}
	}
}

func signatureMentionsTypeParam(sig *types.Signature, tp *types.TypeParam) bool {
	if sig == nil {
		return false
	}
	for i := 0; i < sig.Params().Len(); i++ {
		if typeMentionsTypeParam(sig.Params().At(i).Type(), tp, map[types.Type]bool{}) {
			return true
		}
	}
	for i := 0; i < sig.Results().Len(); i++ {
		if typeMentionsTypeParam(sig.Results().At(i).Type(), tp, map[types.Type]bool{}) {
			return true
		}
	}
	return false
}

func typeMentionsTypeParam(t types.Type, tp *types.TypeParam, seen map[types.Type]bool) bool {
	if t == nil {
		return false
	}
	t = types.Unalias(t)
	if t == tp {
		return true
	}
	if seen[t] {
		return false
	}
	seen[t] = true
	if n, ok := t.(*types.Named); ok && n.TypeArgs() != nil {
		for i := 0; i < n.TypeArgs().Len(); i++ {
			if typeMentionsTypeParam(n.TypeArgs().At(i), tp, seen) {
				return true
			}
		}
	}
	switch u := t.Underlying().(type) {
	case *types.Pointer:
		return typeMentionsTypeParam(u.Elem(), tp, seen)
	case *types.Slice:
		return typeMentionsTypeParam(u.Elem(), tp, seen)
	case *types.Array:
		return typeMentionsTypeParam(u.Elem(), tp, seen)
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if typeMentionsTypeParam(u.Field(i).Type(), tp, seen) {
				return true
			}
		}
	case *types.Signature:
		return signatureMentionsTypeParam(u, tp)
	}
	return false
}

func exprCatalogObject(info *types.Info, expr ast.Expr) types.Object {
	var obj types.Object
	switch x := ast.Unparen(expr).(type) {
	case *ast.Ident:
		obj = info.ObjectOf(x)
	case *ast.SelectorExpr:
		if q := info.Selections[x]; q == nil {
			obj = info.ObjectOf(x.Sel)
		} else if q.Kind() != types.FieldVal {
			obj = q.Obj()
		}
	}
	if v, ok := obj.(*types.Var); ok && v.IsField() {
		return nil
	}
	return obj
}

func exprVarObject(info *types.Info, expr ast.Expr) *types.Var {
	if id, ok := ast.Unparen(expr).(*ast.Ident); ok {
		v, _ := info.ObjectOf(id).(*types.Var)
		return v
	}
	return nil
}

func isTypedNilConversion(info *types.Info, expr ast.Expr) bool {
	call, ok := ast.Unparen(expr).(*ast.CallExpr)
	if !ok || len(call.Args) != 1 || !info.Types[ast.Unparen(call.Fun)].IsType() {
		return false
	}
	arg := ast.Unparen(call.Args[0])
	if id, ok := arg.(*ast.Ident); ok && id.Name == "nil" && info.Types[arg].IsNil() {
		return true
	}
	return isTypedNilConversion(info, arg)
}

func (sc *scopeChecker) isPersistentInterfaceLHS(expr ast.Expr) bool {
	sel, ok := ast.Unparen(expr).(*ast.SelectorExpr)
	if !ok || !isInterfaceType(sc.typeOf(sel)) {
		return false
	}
	q := sc.info.Selections[sel]
	if q != nil {
		if field, ok := q.Obj().(*types.Var); ok {
			if sc.l.levelGlobalFields[field] != nil {
				return true
			}
			recvT := sc.typeOf(sel.X)
			if isEntityViewType(recvT) || isArchetypeStruct(recvT) {
				return true
			}
		}
	}
	return sc.isLevelOrPersistentRoot(sel.X)
}

func (sc *scopeChecker) isLevelOrPersistentRoot(expr ast.Expr) bool {
	switch x := ast.Unparen(expr).(type) {
	case *ast.Ident:
		obj, ok := sc.info.ObjectOf(x).(*types.Var)
		if !ok {
			return false
		}
		if sc.l.packagePointers[obj] != nil {
			return true
		}
		return isLevelStorageStruct(sc.l.resolveType(obj.Type()))
	case *ast.SelectorExpr:
		if sc.info.Selections[x] == nil {
			if obj, ok := sc.info.ObjectOf(x.Sel).(*types.Var); ok {
				return sc.l.packagePointers[obj] != nil || isLevelStorageStruct(sc.l.resolveType(obj.Type()))
			}
		}
		return sc.isLevelOrPersistentRoot(x.X)
	case *ast.IndexExpr:
		return sc.isLevelOrPersistentRoot(x.X)
	case *ast.StarExpr:
		return sc.isLevelOrPersistentRoot(x.X)
	}
	return false
}

func (sc *scopeChecker) isLevelStorageRoot(expr ast.Expr) bool {
	switch x := ast.Unparen(expr).(type) {
	case *ast.Ident:
		obj, ok := sc.info.ObjectOf(x).(*types.Var)
		return ok && isLevelStorageStruct(sc.l.resolveType(obj.Type()))
	case *ast.SelectorExpr:
		if sc.info.Selections[x] == nil {
			obj, ok := sc.info.ObjectOf(x.Sel).(*types.Var)
			return ok && isLevelStorageStruct(sc.l.resolveType(obj.Type()))
		}
		return sc.isLevelStorageRoot(x.X)
	case *ast.IndexExpr:
		return sc.isLevelStorageRoot(x.X)
	case *ast.StarExpr:
		pt := sc.typeOf(x.X)
		if ptr, ok := types.Unalias(pt).Underlying().(*types.Pointer); ok && isLevelStorageStruct(ptr.Elem()) {
			return true
		}
		return sc.isLevelStorageRoot(x.X)
	}
	return false
}

func unwrapSelfAssignRHS(info *types.Info, expr ast.Expr) ast.Expr {
	for {
		expr = ast.Unparen(expr)
		if call, ok := expr.(*ast.CallExpr); ok && len(call.Args) == 1 && info.Types[call.Fun].IsType() {
			if isInterfaceType(info.TypeOf(call)) {
				expr = call.Args[0]
				continue
			}
		}
		if u, ok := expr.(*ast.UnaryExpr); ok && u.Op == token.AND {
			expr = u.X
			continue
		}
		if s, ok := expr.(*ast.StarExpr); ok {
			expr = s.X
			continue
		}
		return expr
	}
}

func sameObjectPath(info *types.Info, left, right ast.Expr) bool {
	left = ast.Unparen(left)
	right = ast.Unparen(right)
	if u, ok := left.(*ast.StarExpr); ok {
		left = ast.Unparen(u.X)
	}
	if u, ok := right.(*ast.StarExpr); ok {
		right = ast.Unparen(u.X)
	}
	switch l := left.(type) {
	case *ast.Ident:
		r, ok := right.(*ast.Ident)
		return ok && info.ObjectOf(l) != nil && info.ObjectOf(l) == info.ObjectOf(r)
	case *ast.SelectorExpr:
		r, ok := right.(*ast.SelectorExpr)
		if !ok || info.ObjectOf(l.Sel) == nil || info.ObjectOf(l.Sel) != info.ObjectOf(r.Sel) {
			return false
		}
		if info.Selections[l] == nil && info.Selections[r] == nil {
			return true
		}
		return sameObjectPath(info, l.X, r.X)
	}
	return false
}

func nonParenParent(stack []ast.Node) (parent ast.Node, child ast.Node) {
	if len(stack) == 0 {
		return nil, nil
	}
	child = stack[len(stack)-1]
	for i := len(stack) - 2; i >= 0; i-- {
		if _, ok := stack[i].(*ast.ParenExpr); ok {
			child = stack[i]
			continue
		}
		return stack[i], child
	}
	return nil, child
}

func tupleResultsString(pkg *types.Package, l *lowerer, tuple *types.Tuple) string {
	if tuple == nil || tuple.Len() == 0 {
		return "void"
	}
	if tuple.Len() == 1 {
		return scopeTypeString(pkg, l.resolveType(tuple.At(0).Type()))
	}
	parts := make([]string, tuple.Len())
	for i := 0; i < tuple.Len(); i++ {
		parts[i] = scopeTypeString(pkg, l.resolveType(tuple.At(i).Type()))
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

func (sc *scopeChecker) isInterfaceMethodSelection(q *types.Selection) bool {
	if q == nil {
		return false
	}
	recvType := sc.l.resolveType(q.Recv())
	if isInterfaceType(recvType) {
		return true
	}
	methodObj, ok := q.Obj().(*types.Func)
	if !ok {
		return false
	}
	methodPkg := methodObj.Pkg()
	if methodPkg == nil {
		methodPkg = sc.pkg.Types
	}
	if looked, _, _ := types.LookupFieldOrMethod(recvType, true, methodPkg, methodObj.Name()); looked != nil {
		if fn, ok := looked.(*types.Func); ok {
			methodObj = fn
		}
	}
	if ms, ok := methodObj.Type().(*types.Signature); ok && ms.Recv() != nil {
		return isInterfaceType(sc.l.resolveType(ms.Recv().Type()))
	}
	return false
}

func (sc *scopeChecker) isEntityBaseSelector(expr ast.Expr) bool {
	sel, ok := ast.Unparen(expr).(*ast.SelectorExpr)
	if !ok {
		return false
	}
	q := sc.info.Selections[sel]
	if q == nil || q.Kind() != types.FieldVal {
		return false
	}
	field, ok := q.Obj().(*types.Var)
	if !ok || !field.Embedded() {
		return false
	}
	return isArchetypeStruct(field.Type()) && (isEntityViewType(sc.typeOf(sel.X)) || isArchetypeStruct(sc.typeOf(sel.X)))
}

func (sc *scopeChecker) checkLevelStorageExpr(e ast.Expr, stack []ast.Node) {
	if !sc.info.Types[e].IsValue() {
		return
	}
	t := sc.typeOf(e)
	if !isLevelStorageStruct(t) {
		return
	}
	if _, isParen := e.(*ast.ParenExpr); isParen {
		return
	}
	if sel, isSel := e.(*ast.SelectorExpr); isSel && sc.info.Selections[sel] == nil {
		// Qualified package singleton pkg.Mem: treat as single expression, skip inner Ident check.
	} else if id, isId := e.(*ast.Ident); isId && len(stack) >= 2 {
		if sel, ok := stack[len(stack)-2].(*ast.SelectorExpr); ok && sel.Sel == id && sc.info.Selections[sel] == nil {
			return
		}
	}
	parent, child := nonParenParent(stack)
	switch p := parent.(type) {
	case *ast.SelectorExpr:
		if p.X == child {
			if q := sc.info.Selections[p]; q != nil {
				if q.Kind() == types.FieldVal {
					return
				}
				if q.Kind() == types.MethodVal {
					fn, _ := q.Obj().(*types.Func)
					if fn != nil {
						recvT := fn.Type().(*types.Signature).Recv().Type()
						if !isNonViewPointer(recvT) {
							sc.l.errorAt(p, "%s", scopeLevelStorageCopyError(sc.nodeStr(e)))
							return
						}
					}
					if levelStorageHasPointerFields(t) {
						sc.l.errorAt(p, "%s", scopeLevelStoragePtrFieldsError(sc.nodeStr(e)))
					}
					return
				}
			}
		}
	case *ast.UnaryExpr:
		if p.Op == token.AND && p.X == child {
			if levelStorageHasPointerFields(t) {
				sc.l.errorAt(p, "%s", scopeLevelStoragePtrFieldsError(sc.nodeStr(e)))
			}
			return
		}
	}
	sc.l.errorAt(e, "%s", scopeLevelStorageCopyError(sc.nodeStr(e)))
}

func (sc *scopeChecker) run(nameNode ast.Node, ftype *ast.FuncType, body *ast.BlockStmt, sig *types.Signature, isCallback bool) {
	sc.prescan(ftype, body, sig)
	sc.checkSignature(nameNode, ftype, sig, isCallback)

	var stack []ast.Node
	var litStack []*ast.FuncLit
	sigStack := []*types.Signature{sig}

	ast.Inspect(body, func(n ast.Node) bool {
		if n == nil {
			last := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if len(litStack) > 0 && litStack[len(litStack)-1] == last {
				litStack = litStack[:len(litStack)-1]
				sigStack = sigStack[:len(sigStack)-1]
			}
			return true
		}
		stack = append(stack, n)

		if e, ok := n.(ast.Expr); ok {
			if tv, ok := sc.info.Types[e]; ok && tv.Type != nil && (tv.IsType() || tv.IsValue()) {
				sc.checkTypeOnce(e, tv.Type)
			}
			sc.checkLevelStorageExpr(e, stack)
		}

		switch x := n.(type) {
		case *ast.FuncLit:
			litSig, _ := sc.typeOf(x).Underlying().(*types.Signature)
			litStack = append(litStack, x)
			sigStack = append(sigStack, litSig)
			sc.checkSignature(x, x.Type, litSig, false)

		case *ast.TypeSpec:
			if obj := sc.info.Defs[x.Name]; obj != nil {
				sc.checkTypeOnce(x, obj.Type())
			}

		case *ast.Ident:
			sc.checkGenericInstance(x)
			if v, ok := sc.info.Defs[x].(*types.Var); ok && !v.IsField() {
				vt := sc.l.resolveType(v.Type())
				sc.checkTypeOnce(x, vt)
				if fsig, ok := types.Unalias(vt).Underlying().(*types.Signature); ok && (sc.noInit[v] || sc.reassigned[v] > 0) {
					if badRet, bad := sc.l.signatureReturnsScopeRef(fsig); bad {
						sc.l.errorAt(x, "%s", scopeRefReturningFuncError(sc.typeStr(badRet)))
					}
				}
			}
			if len(stack) >= 2 {
				if sel, ok := stack[len(stack)-2].(*ast.SelectorExpr); ok && sel.Sel == x {
					break
				}
			}
			sc.checkDirectOnlySymbol(x, stack)

		case *ast.SelectorExpr:
			sc.checkDirectOnlySymbol(x, stack)
			q := sc.info.Selections[x]
			if q == nil {
				break
			}
			if isFacadeAPIType(q.Recv()) {
				break
			}
			isIfaceMethod := sc.isInterfaceMethodSelection(q)
			if q.Kind() == types.MethodVal && !sc.directCallFun[x] && (isTypeParamType(q.Recv()) || isIfaceMethod) {
				sc.l.errorAt(x, "method %s must be called directly; wrap the call in a function literal", x.Sel.Name)
			}
			if (q.Kind() == types.MethodVal || q.Kind() == types.MethodExpr) && isIfaceMethod {
				if msig, ok := sc.typeOf(x).Underlying().(*types.Signature); ok {
					bad := false
					for i := 0; i < msig.Results().Len(); i++ {
						rt := sc.l.resolveType(msig.Results().At(i).Type())
						if containsType(rt, isFunctionType) || (msig.Results().Len() > 1 && isOrContainsScopeRef(rt)) {
							bad = true
							break
						}
					}
					if bad {
						sc.l.errorAt(x, "an interface method cannot return %s; return one value that is not a function", tupleResultsString(sc.pkg.Types, sc.l, msig.Results()))
					}
				}
			}

		case *ast.ValueSpec:
			if len(x.Values) == 0 {
				for _, id := range x.Names {
					if isContainerType(sc.typeOf(id)) {
						sc.l.errorAt(id, "container variable %s must have a value where it is declared", id.Name)
					}
				}
			} else if x.Type != nil {
				vt := sc.typeOf(x.Type)
				targets := make([]types.Type, len(x.Names))
				for i := range targets {
					targets[i] = vt
				}
				sc.checkExprsToTypes(x.Values, targets)
			}

		case *ast.UnaryExpr:
			if x.Op == token.AND {
				if sc.isEntityBaseSelector(x.X) || isFacadeAPIType(sc.typeOf(x.X)) || isLevelStorageStruct(sc.typeOf(x.X)) {
					break
				}
				if msg, bad := invalidPointerTargetMessage(sc.pkg.Types, sc.typeOf(x.X)); bad {
					sc.reportTypeRule(x, "r1:"+types.TypeString(sc.typeOf(x.X), nil), "%s", msg)
				}
			}

		case *ast.IndexExpr:
			xt := sc.typeOf(x.X)
			if s, ok := types.Unalias(xt).Underlying().(*types.Slice); ok && !isContainerType(xt) && sc.info.Types[x.Index].Value == nil {
				elemT := sc.l.resolveType(s.Elem())
				if isScopeZeroSizeType(elemT) {
					sc.l.errorAt(x, "type %s takes no space and cannot be a variadic element", sc.typeStr(elemT))
				} else if _, isFuncArr := callableArrayType(elemT); containsUserFieldMatch(elemT, isContainerType, map[types.Type]bool{}) || isFuncArr || containsScopeEntityView(elemT) {
					sc.l.errorAt(x, "variadic elements of type %s cannot be indexed with a variable", sc.typeStr(elemT))
				} else if fsig, ok := types.Unalias(elemT).Underlying().(*types.Signature); ok {
					if badRet, bad := sc.l.signatureReturnsScopeRef(fsig); bad {
						sc.l.errorAt(x, "%s", scopeRefReturningFuncError(sc.typeStr(badRet)))
					}
				}
			}

		case *ast.RangeStmt:
			if x.Tok == token.ASSIGN {
				for _, lhs := range []ast.Expr{x.Key, x.Value} {
					if blankExpr(lhs) {
						continue
					}
					lt := sc.typeOf(lhs)
					if isContainerType(lt) {
						sc.l.errorAt(lhs, "range cannot assign to container variable %s; assign it in the loop body", sc.nodeStr(lhs))
					}
					if sc.hasGoto && hasContainerElementDescriptor(lt) {
						sc.l.errorAt(lhs, "%s", scopeGotoAssignError(sc.nodeStr(lhs)))
					}
				}
			}
			xt := sc.typeOf(x.X)
			if s, ok := types.Unalias(xt).Underlying().(*types.Slice); ok && !isContainerType(xt) {
				elemT := sc.l.resolveType(s.Elem())
				if _, isFuncArr := callableArrayType(elemT); containsUserFieldMatch(elemT, isContainerType, map[types.Type]bool{}) || isFuncArr {
					sc.l.errorAt(x.X, "variadic elements of type %s cannot be ranged over", sc.typeStr(elemT))
				}
			}

		case *ast.AssignStmt:
			targets := make([]types.Type, len(x.Lhs))
			for i, lhs := range x.Lhs {
				if blankExpr(lhs) {
					continue
				}
				lt := sc.typeOf(lhs)
				targets[i] = lt
				id, isId := ast.Unparen(lhs).(*ast.Ident)
				isReassign := x.Tok == token.ASSIGN || (x.Tok == token.DEFINE && isId && sc.info.Defs[id] == nil)
				if isReassign {
					if isId && sc.variadicFuncLoopVars[sc.info.ObjectOf(id)] {
						sc.l.errorAt(x, "a function cannot be assigned to the variable of a variadic range; copy it first, e.g. g := f")
					}
					if isId && isContainerType(lt) && len(litStack) > 0 {
						lit := litStack[len(litStack)-1]
						if obj := sc.info.ObjectOf(id); obj != nil && (obj.Pos() < lit.Pos() || obj.Pos() > lit.End()) {
							sc.l.errorAt(x, "container variable %s cannot be assigned in a closure; return the container, or keep it in a struct field", id.Name)
						}
					}
					if sc.hasGoto && hasContainerElementDescriptor(lt) {
						sc.l.errorAt(x, "%s", scopeGotoAssignError(sc.nodeStr(lhs)))
					}
				}
				if x.Tok == token.ASSIGN && len(x.Rhs) == len(x.Lhs) {
					rhs := x.Rhs[i]
					if sel, ok := ast.Unparen(lhs).(*ast.SelectorExpr); ok && isInterfaceType(lt) {
						rhsInner := unwrapSelfAssignRHS(sc.info, rhs)
						if sameObjectPath(sc.info, sel.X, rhsInner) {
							sc.l.errorAt(x, "a struct cannot be assigned to its own interface field %s; wrap it in a different type", sel.Sel.Name)
						}
					}
					if !isContainerType(lt) && containsUserFieldMatch(lt, isContainerType, map[types.Type]bool{}) && (sc.isLevelStorageRoot(lhs) || sc.isLevelStorageRoot(rhs)) {
						sc.l.errorAt(x, "%s", scopeLevelStorageCopyError(sc.nodeStr(lhs)))
					}
					if sc.isPersistentInterfaceLHS(lhs) && isTypedNilConversion(sc.info, rhs) {
						sc.l.errorAt(rhs, "write nil instead of %s", sc.nodeStr(rhs))
					}
				}
			}
			if x.Tok == token.ASSIGN || x.Tok == token.DEFINE {
				sc.checkExprsToTypes(x.Rhs, targets)
			}

		case *ast.ReturnStmt:
			if curSig := sigStack[len(sigStack)-1]; curSig != nil && len(x.Results) > 0 {
				targets := make([]types.Type, curSig.Results().Len())
				for i := range targets {
					targets[i] = sc.l.resolveType(curSig.Results().At(i).Type())
				}
				sc.checkExprsToTypes(x.Results, targets)
			}

		case *ast.CompositeLit:
			ct := sc.typeOf(x)
			if ct == nil {
				break
			}
			switch u := types.Unalias(ct).Underlying().(type) {
			case *types.Struct:
				for i, elt := range x.Elts {
					if kv, ok := elt.(*ast.KeyValueExpr); ok {
						if id, ok := ast.Unparen(kv.Key).(*ast.Ident); ok {
							for f := 0; f < u.NumFields(); f++ {
								if u.Field(f).Name() == id.Name {
									sc.checkInterfaceStore(kv.Value, sc.l.resolveType(u.Field(f).Type()), sc.typeOf(kv.Value), sc.isNilExpr(kv.Value))
									break
								}
							}
						}
					} else if i < u.NumFields() {
						sc.checkInterfaceStore(elt, sc.l.resolveType(u.Field(i).Type()), sc.typeOf(elt), sc.isNilExpr(elt))
					}
				}
			case *types.Array:
				elemT := sc.l.resolveType(u.Elem())
				for _, elt := range x.Elts {
					val := elt
					if kv, ok := elt.(*ast.KeyValueExpr); ok {
						val = kv.Value
					}
					sc.checkInterfaceStore(val, elemT, sc.typeOf(val), sc.isNilExpr(val))
				}
			}

		case *ast.CallExpr:
			if sc.info.Types[ast.Unparen(x.Fun)].IsType() {
				if len(x.Args) != 1 {
					break
				}
				arg := x.Args[0]
				if sc.isNilExpr(arg) {
					break
				}
				rawDst := sc.info.TypeOf(x)
				dst := sc.l.resolveType(rawDst)
				src := sc.typeOf(arg)
				if isTypeParamType(rawDst) && types.Identical(src, dst) {
					break
				}
				if _, ok := types.Unalias(src).Underlying().(*types.Slice); ok && !isContainerType(src) {
					ut := types.Unalias(dst).Underlying()
					if _, isArr := ut.(*types.Array); isArr {
						sc.l.errorAt(x, "a variadic parameter cannot be converted to an array")
						break
					}
					if ptr, isPtr := ut.(*types.Pointer); isPtr {
						if _, isArr := types.Unalias(ptr.Elem()).Underlying().(*types.Array); isArr {
							sc.l.errorAt(x, "a variadic parameter cannot be converted to an array")
							break
						}
					}
				}
				if isEntityViewType(src) {
					sc.l.errorAt(x, "an entity view cannot be converted explicitly; assign it instead, e.g. var x I = view")
					break
				}
				if isInterfaceType(dst) {
					sc.checkInterfaceStore(x, dst, src, false)
					break
				}
				_, srcFuncArr := callableArrayType(src)
				_, dstFuncArr := callableArrayType(dst)
				if isContainerType(src) || isContainerType(dst) || srcFuncArr || dstFuncArr || (!isEntityViewType(src) && containsScopeEntityView(src)) || (!isEntityViewType(dst) && containsScopeEntityView(dst)) {
					sc.l.errorAt(x, "%s cannot be converted to %s; keep its original type", sc.typeStr(src), sc.typeStr(dst))
				}
				break
			}
			if callSig, ok := sc.typeOf(x.Fun).Underlying().(*types.Signature); ok && len(x.Args) > 0 && callSig.Params().Len() > 0 {
				if len(x.Args) == 1 {
					if tuple, ok := types.Unalias(sc.typeOf(x.Args[0])).(*types.Tuple); ok && tuple.Len() > 1 {
						for i := 0; i < tuple.Len(); i++ {
							j := min(i, callSig.Params().Len()-1)
							pt := sc.l.resolveType(callSig.Params().At(j).Type())
							if callSig.Variadic() && j == callSig.Params().Len()-1 {
								if sl, ok := types.Unalias(pt).Underlying().(*types.Slice); ok {
									pt = sl.Elem()
								}
							}
							sc.checkInterfaceStore(x.Args[0], pt, sc.l.resolveType(tuple.At(i).Type()), false)
						}
						break
					}
				}
				for i, arg := range x.Args {
					j := min(i, callSig.Params().Len()-1)
					pt := sc.l.resolveType(callSig.Params().At(j).Type())
					if callSig.Variadic() && j == callSig.Params().Len()-1 && !x.Ellipsis.IsValid() {
						if sl, ok := types.Unalias(pt).Underlying().(*types.Slice); ok {
							pt = sl.Elem()
						}
					}
					sc.checkInterfaceStore(arg, pt, sc.typeOf(arg), sc.isNilExpr(arg))
				}
			}

		case *ast.TypeAssertExpr:
			if sc.hasGoto && x.Type != nil {
				sc.l.errorAt(x, "%s", scopeGotoTypeBranchError())
			}

		case *ast.TypeSwitchStmt:
			if sc.hasGoto {
				sc.l.errorAt(x, "%s", scopeGotoTypeBranchError())
			}
		}
		return true
	})
}

func (sc *scopeChecker) checkDirectOnlySymbol(expr ast.Expr, stack []ast.Node) {
	obj := exprCatalogObject(sc.info, expr)
	if obj == nil {
		return
	}
	if sym, ok := catalog.LookupObject(obj); ok {
		switch {
		case sym.Kind == catalog.KindVariable:
			parent, child := nonParenParent(stack)
			if sel, ok := parent.(*ast.SelectorExpr); ok && sel.X == child {
				return
			}
			sc.l.errorAt(expr, "%s must be called directly; wrap the call in a function literal", sc.nodeStr(expr))
			return
		case sym.Kind == catalog.KindMethod && strings.HasSuffix(sym.Receiver, "API"):
			sel, ok := expr.(*ast.SelectorExpr)
			if !ok {
				return
			}
			rxObj := exprCatalogObject(sc.info, sel.X)
			rxSym, rxOK := catalog.LookupObject(rxObj)
			if !rxOK || rxSym.Kind != catalog.KindVariable || !sc.directCallFun[sel] {
				sc.l.errorAt(sel, "%s must be called directly; wrap the call in a function literal", sc.nodeStr(sel))
			}
			return
		case isDirectOnlyCatalogFunc(sym):
			if !sc.directCallFun[expr] {
				sc.l.errorAt(expr, "%s must be called directly; wrap the call in a function literal", sc.nodeStr(expr))
			}
			return
		}
	}
	if v, ok := obj.(*types.Var); ok && isFacadeAPIType(sc.l.resolveType(v.Type())) {
		parent, child := nonParenParent(stack)
		if sel, ok := parent.(*ast.SelectorExpr); ok && sel.X == child {
			return
		}
		sc.l.errorAt(expr, "%s must be called directly; wrap the call in a function literal", sc.nodeStr(expr))
	}
}

// scopeState is what a loop that is lowered again must forget together with its errors.
type scopeState struct {
	failed      int
	placeholder bool
}

func (l *lowerer) scopeState() scopeState {
	return scopeState{len(l.failedScopes), l.usedPlaceholder}
}

func (l *lowerer) restoreScopeState(s scopeState) {
	for _, key := range l.failedScopes[s.failed:] {
		delete(l.checkedScopes, key)
	}
	l.failedScopes = l.failedScopes[:s.failed]
	l.usedPlaceholder = s.placeholder
}

func (l *lowerer) rememberScope(key string, passed bool) {
	l.checkedScopes[key] = passed
	if !passed {
		l.failedScopes = append(l.failedScopes, key)
	}
}
