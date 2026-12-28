package frontend_test

import (
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"

	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/frontend"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/mode"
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
		// Loop re-lowering scope state rollback
		{
			name:    "loop_relower_bad",
			src:     scopePlayProgram(sonolusImp, "func bad(k float64) float64 {\n\tvar u sonolus.VarArray[float64]\n\t_ = u\n\treturn k\n}", "x, y, z := 1.0, 2.0, 3.0\np, q, r := &x, &x, &x\nfor i := 0; i < 3; i++ {\n\tn.Mem += *p + bad(n.Val)\n\tp = q\n\tq = r\n\tr = &y\n\tif n.Val > 2 { r = &z }\n}"),
			wantErr: "container variable u must have a value where it is declared",
		},
	}
	runScopeRuleTable(t, cases)
}
