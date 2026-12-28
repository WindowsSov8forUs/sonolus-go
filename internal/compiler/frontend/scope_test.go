package frontend_test

import (
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"

	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/frontend"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/mode"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/source"
)

type scopeRuleCase struct {
	name    string
	src     string
	wantErr string
}

func runScopeRuleTable(t *testing.T, cases []scopeRuleCase) {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	overlay := make(map[string][]byte, len(cases))
	patterns := make([]string, len(cases))
	for i, tc := range cases {
		virtualFile := filepath.Join(repoRoot, "internal", "compiler", "frontend", "_scopetest", tc.name, "play.go")
		overlay[virtualFile] = []byte(tc.src)
		patterns[i] = "./internal/compiler/frontend/_scopetest/" + tc.name
	}
	cfg := &packages.Config{
		Dir:        repoRoot,
		BuildFlags: []string{"-tags=play"},
		Overlay:    overlay,
		Mode:       packages.LoadAllSyntax | packages.NeedModule,
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		t.Fatalf("packages.Load failed: %v", err)
	}
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		if p.Module != nil {
			source.RemoveParentheses(p)
		}
	})
	byName := make(map[string]*packages.Package, len(pkgs))
	for _, p := range pkgs {
		if len(p.Errors) > 0 {
			t.Fatalf("package %s type errors: %v", p.PkgPath, p.Errors)
		}
		byName[filepath.Base(p.PkgPath)] = p
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pkg, ok := byName[tc.name]
			if !ok {
				t.Fatalf("missing loaded package %s", tc.name)
			}
			parser := frontend.NewParser(frontend.Options{})
			parseErr := parser.Parse(mode.ModePlay, pkg)
			if tc.wantErr == "" {
				if parseErr != nil {
					t.Fatalf("expected success, got error:\n%v", parseErr)
				}
				return
			}
			if parseErr == nil || !strings.Contains(parseErr.Error(), tc.wantErr) {
				t.Fatalf("want error containing %q, got:\n%v", tc.wantErr, parseErr)
			}
		})
	}
}

func scopePlayProgram(imports, top, body string) string {
	var b strings.Builder
	b.WriteString("package main\n\nimport (\n")
	if imports != "" {
		b.WriteString(imports)
		b.WriteByte('\n')
	}
	b.WriteString("\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n)\n\n")
	b.WriteString("type Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\tVal float64 `archetype:\"shared\"`\n\tMem float64 `archetype:\"memory\"`\n}\n\n")
	if top != "" {
		b.WriteString(top)
		b.WriteString("\n\n")
	}
	if body != "" {
		b.WriteString("func (n *Note) UpdateSequential() {\n")
		b.WriteString(body)
		b.WriteString("\n}\n\n")
	}
	b.WriteString("func main() {}\n")
	return b.String()
}

func TestScopeRules(t *testing.T) {
	const sonolusImp = "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\""
	cases := []scopeRuleCase{
		// Rule 1
		{
			name:    "r01_bad",
			src:     scopePlayProgram("", "", "x := 1.0\np := &x\nq := &p\n_ = q"),
			wantErr: "a pointer cannot point to",
		},
		{
			name: "r01_ok",
			src:  scopePlayProgram("", "type Box struct{ P *float64 }", "x := 1.0\nb := Box{P: &x}\np := &b\n*p.P = 2\nn.Mem = x"),
		},
		// Rule 2
		{
			name:    "r02_bad",
			src:     scopePlayProgram("", "type MyPtr *float64", "x := 1.0\nvar p MyPtr = &x\nn.Mem = *p"),
			wantErr: "named pointer type MyPtr is not supported",
		},
		{
			name: "r02_ok",
			src:  scopePlayProgram("", "type MyPtr = *float64", "x := 1.0\nvar p MyPtr = &x\nn.Mem = *p"),
		},
		// Rule 3
		{
			name:    "r03_bad",
			src:     scopePlayProgram("", "type Box struct{ P *float64 }\nfunc pair(p *float64) (Box, float64) { return Box{P: p}, 1 }", "x := 1.0\nb, k := pair(&x)\nn.Mem = *b.P + k"),
			wantErr: "a function with several results cannot return",
		},
		{
			name: "r03_ok",
			src:  scopePlayProgram("", "func pair(p *float64) (*float64, float64) { return p, 1 }", "x := 1.0\np, k := pair(&x)\nn.Mem = *p + k"),
		},
		// Rule 4
		{
			name:    "r04_bad",
			src:     scopePlayProgram(sonolusImp, "func mk() (v sonolus.VarArray[float64]) { return sonolus.NewVarArray[float64](2) }", "v := mk()\nn.Mem = float64(v.Len())"),
			wantErr: "a container or entity view result cannot be named",
		},
		{
			name: "r04_ok",
			src:  scopePlayProgram(sonolusImp, "func mk() sonolus.VarArray[float64] { return sonolus.NewVarArray[float64](2) }", "v := mk()\nn.Mem = float64(v.Len())"),
		},
		// Rule 5
		{
			name:    "r05_bad",
			src:     scopePlayProgram(sonolusImp, "", "v := sonolus.NewVarArray[float64](2)\nw := sonolus.NewVarArray[float64](2)\nfunc() { v = w }()\nn.Mem = float64(v.Len())"),
			wantErr: "container variable v cannot be assigned in a closure",
		},
		{
			name: "r05_ok",
			src:  scopePlayProgram(sonolusImp, "", "v := sonolus.NewVarArray[float64](2)\nw := sonolus.NewVarArray[float64](2)\nv = func() sonolus.VarArray[float64] { return w }()\nn.Mem = float64(v.Len())"),
		},
		// Rule 6
		{
			name:    "r06_bad",
			src:     scopePlayProgram("", "func f1(p *float64) *float64 { return p }\nfunc f2(p *float64) *float64 { return p }", "x := 1.0\nf := f1\nif n.Val > 0 { f = f2 }\nn.Mem = *f(&x)"),
			wantErr: "a function that returns *float64 can only be called directly, passed as an argument, or kept in a variable that never changes",
		},
		{
			name: "r06_ok",
			src:  scopePlayProgram("", "func f1(p *float64) *float64 { return p }", "x := 1.0\nf := f1\nn.Mem = *f(&x)"),
		},
		// Rule 7
		{
			name:    "r07_bad",
			src:     scopePlayProgram("", "type Reader interface{ Read() float64 }\ntype Val float64\nfunc (v Val) Read() float64 { return float64(v) }", "var r Reader = Val(3)\nf := r.Read\nn.Mem = f()"),
			wantErr: "method Read must be called directly",
		},
		{
			name: "r07_ok",
			src:  scopePlayProgram("", "type Reader interface{ Read() float64 }\ntype Val float64\nfunc (v Val) Read() float64 { return float64(v) }", "var r Reader = Val(3)\nf := Reader.Read\nn.Mem = f(r)"),
		},
		// Rule 8
		{
			name:    "r08_bad",
			src:     scopePlayProgram(sonolusImp, "type Mag interface{ Magnitude() float64 }\ntype Wrap struct{ sonolus.Vec2 }", "var m Mag = Wrap{sonolus.Vec2{X: 3, Y: 4}}\nn.Mem = m.Magnitude()"),
			wantErr: "cannot be stored in interface",
		},
		{
			name: "r08_ok",
			src:  scopePlayProgram(sonolusImp, "type Mag interface{ Magnitude() float64 }\ntype Wrap struct{ sonolus.Vec2 }\nfunc (w Wrap) Magnitude() float64 { return w.X + w.Y }", "var m Mag = Wrap{sonolus.Vec2{X: 3, Y: 4}}\nn.Mem = m.Magnitude()"),
		},
		// Rule 9
		{
			name:    "r09_bad",
			src:     scopePlayProgram("", "func a() float64 { return 1 }\nfunc b() float64 { return 2 }\nfunc run(fs ...func() float64) float64 {\n\ts := 0.0\n\tfor _, f := range fs { f = b; s += f() }\n\treturn s\n}", "n.Mem = run(a, b)"),
			wantErr: "a function cannot be assigned to the variable of a variadic range",
		},
		{
			name: "r09_ok",
			src:  scopePlayProgram("", "func a() float64 { return 1 }\nfunc b() float64 { return 2 }\nfunc run(fs ...func() float64) float64 {\n\ts := 0.0\n\tfor _, f := range fs { g := f; g = b; s += g() }\n\treturn s\n}", "n.Mem = run(a, b)"),
		},
		// Rule 10
		{
			name:    "r10_bad",
			src:     scopePlayProgram(sonolusImp, "", "v := sonolus.NewVarArray[struct{}](2)\nn.Mem = float64(v.Len())"),
			wantErr: "type struct{} takes no space and cannot be a container element",
		},
		{
			name: "r10_ok",
			src:  scopePlayProgram(sonolusImp, "", "v := sonolus.NewArraySet[int](2)\nv.Add(1)\nn.Mem = float64(v.Len())"),
		},
		// Rule 11
		{
			name:    "r11_bad",
			src:     scopePlayProgram(sonolusImp, "type Store struct {\n\tsonolus.LevelMemoryResource\n\tE *Note\n}\nvar MemStore = Store{}", "n.Mem = 1"),
			wantErr: "an entity view cannot be stored in",
		},
		{
			name: "r11_ok",
			src:  scopePlayProgram(sonolusImp, "type Store struct {\n\tsonolus.LevelMemoryResource\n\tR sonolus.EntityRef[Note]\n}\nvar MemStore = Store{}", "n.Mem = MemStore.R.Get().Val"),
		},
		// Rule 12
		{
			name:    "r12_bad",
			src:     scopePlayProgram("", "", "a := [1]*Note{n}\n_ = a"),
			wantErr: "the current entity can only be used directly, passed as a plain argument, or assigned to a new variable",
		},
		{
			name: "r12_ok",
			src:  scopePlayProgram("", "func step(q *Note) { q.Mem = q.Val + 1 }", "m := n\nstep(m)"),
		},
		// Rule 13
		{
			name:    "r13_bad",
			src:     scopePlayProgram("", "func (n Note) Preprocess() {}", "n.Mem = 1"),
			wantErr: "callback Preprocess must have a pointer receiver",
		},
		{
			name: "r13_ok",
			src:  scopePlayProgram("", "type HelperVal float64\nfunc (v HelperVal) Preprocess() float64 { return float64(v) + 1 }", "n.Mem = HelperVal(n.Val).Preprocess()"),
		},
		// Rule 14
		{
			name:    "r14_bad",
			src:     scopePlayProgram("", "", "a, b := 1.0, 2.0\np := &a\ngoto next\nnext:\np = &b\nn.Mem = *p"),
			wantErr: "a function with goto cannot assign",
		},
		{
			name: "r14_ok",
			src:  scopePlayProgram(sonolusImp, "", "q := sonolus.EntityRef[Note]{Index: 0}.Get()\ngoto next\nnext:\nq = sonolus.EntityRef[Note]{Index: 1}.Get()\nn.Mem = q.Val"),
		},
		// Rule 15
		{
			name:    "r15_bad",
			src:     scopePlayProgram("", "func walk(k int) float64 {\n\tif k == 0 || k == 1 { return 1 }\n\treturn walk(k - 1)\n}", "n.Mem = walk(3)"),
			wantErr: "recursion needs a single comparison as the stop condition",
		},
		{
			name: "r15_ok",
			src:  scopePlayProgram("", "func walk(k int) float64 {\n\tif k <= 1 { return 1 }\n\treturn walk(k-1) + 1\n}", "n.Mem = walk(3)"),
		},
		// Rule 16
		{
			name:    "r16_bad",
			src:     scopePlayProgram(sonolusImp, "type Store struct {\n\tsonolus.LevelMemoryResource\n\tPart struct{ X float64 }\n}\nvar MemStore = Store{}", "cp := MemStore\nn.Mem = cp.Part.X"),
			wantErr: "level storage object MemStore cannot be copied or assigned as a whole",
		},
		{
			name: "r16_ok",
			src:  scopePlayProgram(sonolusImp, "type Store struct {\n\tsonolus.LevelMemoryResource\n\tPart struct{ X float64 }\n}\nvar MemStore = Store{}", "cp := MemStore.Part\nn.Mem = cp.X"),
		},
		// Rule 17
		{
			name:    "r17_bad",
			src:     scopePlayProgram("", "", "f := play.Debug.Log\nf(1)"),
			wantErr: "play.Debug.Log must be called directly",
		},
		{
			name: "r17_ok",
			src:  scopePlayProgram("", "", "(play.Debug.Log)(1)\nf := func(x float64) { play.Debug.Log(x) }\nf(1)"),
		},
		// Rule 18
		{
			name:    "r18_bad",
			src:     scopePlayProgram(sonolusImp, "", "v := sonolus.NewVarArray[float64](2)\nv.Append(3)\nv.Values()(func(x float64) bool { n.Mem += x; return true })"),
			wantErr: "this iterator can only be used with range",
		},
		{
			name: "r18_ok",
			src:  scopePlayProgram(sonolusImp, "", "v := sonolus.NewVarArray[float64](2)\nv.Append(3)\ns := v.Values()\nfor x := range s { n.Mem += x }"),
		},
		// Rule 19
		{
			name:    "r19_bad",
			src:     scopePlayProgram("", "func initVal() float64 { return 3 }\nvar gVal = initVal()", "n.Mem = gVal"),
			wantErr: "package variable gVal must have a constant initial value",
		},
		{
			name: "r19_ok",
			src:  scopePlayProgram("", "type Box struct{ X float64 }\nvar gBox = &Box{X: 3}\nfunc (n *Note) Preprocess() {}", "n.Mem = gBox.X"),
		},
		// Limit 2 (incl. crash case)
		{
			name:    "lim2_bad",
			src:     scopePlayProgram(sonolusImp, "type R interface{ Read() float64 }\ntype V float64\nfunc (v V) Read() float64 { return float64(v) }\nfunc take(i int, a [1]R) float64 { return a[i].Read() }", "m := sonolus.NewVarArray[[1]R](2)\nif n.Val > 0 { m = sonolus.NewVarArray[[1]R](3) }\nn.Mem = take(int(n.Val)%1, m.Get(0))"),
			wantErr: "container element type [1]R has a pointer, interface, container, or function",
		},
		{
			name: "lim2_ok",
			src:  scopePlayProgram(sonolusImp, "", "m := sonolus.NewVarArray[sonolus.EntityRef[Note]](2)\nm.Append(sonolus.EntityRef[Note]{Index: 0})\nn.Mem = m.Get(0).Get().Val"),
		},
		// Limit 3
		{
			name:    "lim3_bad",
			src:     scopePlayProgram("", "type BadEnt struct {\n\tplay.Archetype `archetype:\"name=BadEnt\"`\n\tP *float64 `archetype:\"memory\"`\n}", "n.Mem = 1"),
			wantErr: "*float64 cannot be stored in level or entity storage",
		},
		{
			name: "lim3_ok",
			src:  scopePlayProgram("", "type Box struct{ X float64 }\nvar gBox = &Box{X: 3}\nfunc (n *Note) Preprocess() {}", "n.Mem = gBox.X"),
		},
		// Limit 4
		{
			name:    "lim4_bad",
			src:     scopePlayProgram("", "func add1() float64 { return 1 }", "s := struct{ F func() float64 }{F: add1}\nn.Mem = s.F()"),
			wantErr: "a function cannot be stored in",
		},
		{
			name: "lim4_ok",
			src:  scopePlayProgram("", "", "s := struct{ X float64; F func() }{X: 5}\nn.Mem = s.X"),
		},
		// Limit 5
		{
			name:    "lim5_bad",
			src:     scopePlayProgram(sonolusImp, "", "v := sonolus.NewVarArray[float64](2)\nv = sonolus.Zero[sonolus.VarArray[float64]]()\nn.Mem = float64(v.Len())"),
			wantErr: "a container cannot be cleared by assignment",
		},
		{
			name: "lim5_ok",
			src:  scopePlayProgram(sonolusImp, "", "v := sonolus.NewVarArray[float64](2)\nv.Append(1)\nv.Clear()\nn.Mem = float64(v.Len())"),
		},
		// Limit 6
		{
			name:    "lim6_bad",
			src:     scopePlayProgram("", "", "s := []float64{1, 2}\nn.Mem = s[0]"),
			wantErr: "type []float64 is not supported in callbacks",
		},
		{
			name: "lim6_ok",
			src:  scopePlayProgram("", "", "s := [2]float64{1, 2}\nn.Mem = s[0]"),
		},
		// Limit 8
		{
			name:    "lim8_bad",
			src:     scopePlayProgram("", "type R interface{ Read() float64 }", "var r R\nn.Mem = r.Read()"),
			wantErr: "method called on an interface that is always nil",
		},
		{
			name: "lim8_ok",
			src:  scopePlayProgram("", "type R interface{ Read() float64 }\ntype V float64\nfunc (v V) Read() float64 { return float64(v) }", "var r R = V(3)\nn.Mem = r.Read()"),
		},
		// D14
		{
			name:    "d14_bad",
			src:     scopePlayProgram("", "func f1(x float64) float64 { return x + 1 }", "f, x := f1, 2.0\nn.Mem = f(x)"),
			wantErr: "a statement that declares or assigns a function must have only one variable",
		},
		{
			name: "d14_ok",
			src:  scopePlayProgram("", "func f1(x float64) float64 { return x + 1 }", "f := f1\nx := 2.0\nn.Mem = f(x)"),
		},
		// Loop re-lowering scope state rollback
		{
			name:    "loop_relower_bad",
			src:     scopePlayProgram(sonolusImp, "func bad(k float64) float64 {\n\tvar u sonolus.VarArray[float64]\n\t_ = u\n\treturn k\n}", "x, y, z := 1.0, 2.0, 3.0\np, q, r := &x, &x, &x\nfor i := 0; i < 3; i++ {\n\tn.Mem += *p + bad(n.Val)\n\tp = q\n\tq = r\n\tr = &y\n\tif n.Val > 2 { r = &z }\n}"),
			wantErr: "container variable u must have a value where it is declared",
		},
		{
			name: "loop_relower_ok",
			src:  scopePlayProgram("", "func f0(x float64) float64 { return x + 1 }\nfunc f1(x float64) float64 { return f0(x) + f0(x+1) }\nfunc f2(x float64) float64 { return f1(x) + f1(x+1) }\nfunc f3(x float64) float64 { return f2(x) + f2(x+1) }\nfunc f4(x float64) float64 { return f3(x) + f3(x+1) }\nfunc f5(x float64) float64 { return f4(x) + f4(x+1) }\nfunc f6(x float64) float64 { return f5(x) + f5(x+1) }\nfunc f7(x float64) float64 { return f6(x) + f6(x+1) }\nfunc f8(x float64) float64 { return f7(x) + f7(x+1) }\nfunc f9(x float64) float64 { return f8(x) + f8(x+1) }\nfunc f10(x float64) float64 { return f9(x) + f9(x+1) }\nfunc f11(x float64) float64 { return f10(x) + f10(x+1) }\nfunc f12(x float64) float64 { return f11(x) + f11(x+1) }\nfunc f13(x float64) float64 { return f12(x) + f12(x+1) }\n", "x, y, z := 1.0, 2.0, 3.0\np, q, r := &x, &x, &x\nfor i := 0; i < 3; i++ {\n\tn.Mem += *p + f13(n.Val) + f12(n.Val)\n\tp = q\n\tq = r\n\tr = &y\n\tif n.Val > 2 { r = &z }\n}"),
		},
		// Generic receiver scope cache (both orders), nested generic instance, constant-evaluated stop if, pointer self-interface field
		{
			name:    "generic_recv_cache_ok_then_bad",
			src:     scopePlayProgram(sonolusImp, "type Box[T any] struct{ V T }\nfunc (b Box[T]) Get() (r T) { r = b.V; return }", "b1 := Box[float64]{V: 1}\nn.Mem = b1.Get()\nb2 := Box[sonolus.VarArray[float64]]{V: sonolus.NewVarArray[float64](2)}\nv := b2.Get()\nn.Mem += float64(v.Len())"),
			wantErr: "a container or entity view result cannot be named; remove the name",
		},
		{
			name:    "generic_recv_cache_bad_then_ok",
			src:     scopePlayProgram(sonolusImp, "type Box[T any] struct{ V T }\nfunc (b Box[T]) Get() (r T) { r = b.V; return }", "b1 := Box[sonolus.VarArray[float64]]{V: sonolus.NewVarArray[float64](2)}\nv := b1.Get()\nb2 := Box[float64]{V: 1}\nn.Mem = float64(v.Len()) + b2.Get()"),
			wantErr: "a container or entity view result cannot be named; remove the name",
		},
		{
			name: "nested_generic_inst_ok",
			src:  scopePlayProgram("", "type Shape interface{ Area() float64 }\ntype Val float64\nfunc (v Val) Area() float64 { return float64(v) }\ntype Add[A, B Shape] struct{ X A; Y B }\nfunc (s Add[A, B]) Area() float64 { return s.X.Area() + s.Y.Area() }", "s := Add[Add[Val, Val], Val]{X: Add[Val, Val]{X: Val(n.Val), Y: Val(2)}, Y: Val(3)}\nn.Mem = s.Area()"),
		},
		{
			name: "rec_stop_bool_ok",
			src:  scopePlayProgram("", "func step(first bool) float64 { if first { return 2 + step(false) }; return 1 }", "n.Mem = step(true)"),
		},
		{
			name: "self_iface_ptr_ok",
			src:  scopePlayProgram("", "type R interface{ Read() float64 }\ntype Node struct{ I R; K float64 }\nfunc (s *Node) Read() float64 { return s.K }", "a := &Node{K: 5}\na.I = a\nn.Mem = a.I.Read()"),
		},
	}
	runScopeRuleTable(t, cases)
}

func TestScopeLocalTypes(t *testing.T) {
	const sonolusImp = "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\""
	runScopeRuleTable(t, []scopeRuleCase{
		{
			name:    "local_type_cache_ok_then_bad",
			src:     scopePlayProgram(sonolusImp, "type Box[T any] struct{ V T }\nfunc (b Box[T]) Hold() float64 {\nv := sonolus.NewVarArray[T](2)\nv.Append(b.V)\nreturn float64(v.Len())\n}", "{\ntype S struct{ X float64 }\nn.Mem += Box[S]{V: S{X: 1}}.Hold()\n}\n{\ntype S struct{ P *float64 }\nx := 1.0\nn.Mem += Box[S]{V: S{P: &x}}.Hold()\n}"),
			wantErr: "container element type S has a pointer, interface, container, or function",
		},
		{
			name: "local_type_nested_closure_not_recursive",
			src:  scopePlayProgram("", "func apply[T any](x T, f func(T) float64) float64 { return f(x) }", "type S struct{ X float64 }\nn.Mem = apply(S{X: 2}, func(a S) float64 {\ntype S struct{ X, Y float64 }\nreturn apply(S{X: a.X, Y: 3}, func(b S) float64 { return b.X * b.Y })\n})"),
		},
		{
			name:    "local_type_same_recursive_rejected",
			src:     scopePlayProgram("", "type Val interface{ V() float64 }\nfunc walk[T any](x T, r Val, k float64) float64 {\nif k <= 0 { return 0 }\nreturn walk(x, r, k-1)\n}", "type S struct{ X float64 }\nn.Mem = walk(S{X: 1}, nil, n.Val)"),
			wantErr: "recursion needs compile-time constant arguments without pointers; use a loop",
		},
	})
}

func TestScopeSameTypeConversion(t *testing.T) {
	const sonolusImp = "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\""
	runScopeRuleTable(t, []scopeRuleCase{
		{
			name:    "same_container_alias_conversion_clear_error",
			src:     scopePlayProgram(sonolusImp, "type Arr = sonolus.VarArray[float64]", "v := sonolus.NewVarArray[float64](2)\nw := Arr(v)\nn.Mem = float64(w.Len())"),
			wantErr: "VarArray[float64] cannot be converted explicitly; use the value as it is",
		},
		{
			name:    "distinct_view_struct_conversion_keeps_original_message",
			src:     scopePlayProgram(sonolusImp, "type A struct{ E *Note }\ntype B struct{ E *Note }", "a := A{E: sonolus.EntityRef[Note]{Index: 0}.Get()}\nb := B(a)\n_ = b"),
			wantErr: "A cannot be converted to B; keep its original type",
		},
	})
}
