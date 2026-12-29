package compiler

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/mode"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/optimize"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/simexec"
)

type semanticsCase struct {
	name    string
	imports string
	top     string
	body    string
	rawSrc  string
	checks  RuntimeChecks
	in      float64
	want    float64
	wantErr string
}

func playSemanticsSource(imports, top, body string) string {
	var b strings.Builder
	b.WriteString("//go:build play\n\npackage main\n\nimport (\n")
	if imports != "" {
		b.WriteString(imports)
		b.WriteByte('\n')
	}
	b.WriteString("\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n)\n\n")
	b.WriteString("type Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\tOut float64 `archetype:\"memory\"`\n\tIn  float64 `archetype:\"memory\"`\n}\n\n")
	if top != "" {
		b.WriteString(top)
		b.WriteString("\n\n")
	}
	b.WriteString("func (n *Note) UpdateSequential() {\n")
	b.WriteString(body)
	b.WriteString("\n}\n")
	return b.String()
}

func runSemanticsTable(t *testing.T, cases []semanticsCase) {
	t.Helper()
	moduleRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	goMod := fmt.Sprintf("module example.com/semantics\n\ngo 1.26.12\n\nrequire github.com/WindowsSov8forUs/sonolus-go/v2 v2.0.0\nreplace github.com/WindowsSov8forUs/sonolus-go/v2 => %s\n", filepath.ToSlash(moduleRoot))
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pkgDir := filepath.Join(root, tc.name)
			if err := os.MkdirAll(pkgDir, 0o755); err != nil {
				t.Fatal(err)
			}
			src := tc.rawSrc
			if src == "" {
				src = playSemanticsSource(tc.imports, tc.top, tc.body)
			}
			if err := os.WriteFile(filepath.Join(pkgDir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(pkgDir, "play.go"), []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.wantErr != "" {
				_, err := NewCompiler(Options{Optimization: optimize.LevelMinimal, RuntimeChecks: tc.checks}, "./"+tc.name).Compile(mode.ModePlay)
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error containing %q, got: %v", tc.wantErr, err)
				}
				return
			}
			for _, level := range []optimize.Level{optimize.LevelMinimal, optimize.LevelStandard} {
				artifacts, err := NewCompiler(Options{Optimization: level, RuntimeChecks: tc.checks}, "./"+tc.name).Compile(mode.ModePlay)
				if err != nil {
					t.Fatalf("level %v compile failed: %v", level, err)
				}
				var targetIdx *int
				var prepIdx *int
				noteCount := 0
				for _, arch := range artifacts.Play.Archetypes {
					if arch.Name == "Note" {
						noteCount++
					}
					if arch.Name == "Note" && arch.UpdateSequential != nil {
						idx := arch.UpdateSequential.Index
						targetIdx = &idx
						if arch.Preprocess != nil {
							p := arch.Preprocess.Index
							prepIdx = &p
						}
						break
					}
				}
				if targetIdx == nil || noteCount != 1 {
					t.Fatalf("level %v: Note count = %d, UpdateSequential = %v", level, noteCount, targetIdx)
				}
				mem := map[int][]float64{
					2000: make([]float64, 32),
					4000: {999, tc.in, 0, 0, 0, 0, 0, 0},
					4002: make([]float64, 16),
					4102: make([]float64, 16),
					4103: {0, 0, 0},
				}
				if prepIdx != nil {
					res, err := simexec.Execute(artifacts.Play.Nodes, *prepIdx, simexec.Request{ROM: artifacts.ROM, Memory: mem})
					if err != nil {
						t.Fatalf("level %v preprocess: %v", level, err)
					}
					mem = res.Memory
				}
				res, err := simexec.Execute(artifacts.Play.Nodes, *targetIdx, simexec.Request{ROM: artifacts.ROM, Memory: mem})
				if err != nil {
					t.Fatalf("level %v exec: %v", level, err)
				}
				if got := res.Memory[4000][0]; got != tc.want {
					t.Fatalf("level %v: Out = %v, want %v", level, got, tc.want)
				}
			}
		})
	}
}

func TestPackageTableAddresses(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "large_table_pointer_receiver",
			top: `type Row struct { A, B, C, D, E, F, G, H float64 }
func (r *Row) Get(x float64) float64 { return r.A*x + r.B }
var rows = [600]Row{317: {A: 1.25, B: 3}}`,
			body: "i := int(n.In)\nn.Out = rows[i].Get(2)",
			in:   317,
			want: 5.5,
		},
		{
			name: "address_survives_inlined_call",
			top: `type Row struct { X, Y float64 }
var rows = [3]Row{{1, 2}, {5, 3}, {9, 4}}
func read(k int) float64 { return rows[k].X }`,
			body: `var p *Row
i := int(n.In)
pick := func(k int) { p = &rows[k+1] }
pick(i)
n.Out = read(i+1)
if p == &rows[i+1] && p != &rows[i] { n.Out += p.Y }`,
			in:   1,
			want: 13,
		},
	})
}

func TestParentheses(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "paren_comma_ok_assert",
			body: "var g any = n.In + 3\nvar v float64\nvar ok bool\n(v), (ok) = ((g).(float64))\nif ok {\n\t((n.Out)) = (v)\n}",
			in:   5,
			want: 8,
		},
		{
			name: "paren_method_expr_and_generic",
			top:  "type Box struct{ X float64 }\nfunc (b *Box) Add(v float64) float64 { return b.X + v }\nfunc id[T any](x T) T { return x }",
			body: "b := (id[Box])(Box{X: 4})\nn.Out = ((*Box).Add)(&b, n.In)",
			in:   6,
			want: 10,
		},
		{
			name: "paren_facade_screen_rect",
			body: "a, b := (play.Screen.Rect)(), play.Screen.Rect()\nif a == b { n.Out = n.In + 5 }",
			in:   2,
			want: 7,
		},
	})
}

func TestTypeAliases(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "alias_archetype_mixin_and_pkg_obj",
			rawSrc: `//go:build play

package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"

type Mix struct {
	K float64 ` + "`archetype:\"memory\"`" + `
}
type MixAlias = Mix

type Box struct{ X float64 }
type BoxAlias = Box

var gBox = &BoxAlias{X: 9}

type RealNote struct {
	play.Archetype ` + "`archetype:\"name=Note\"`" + `
	Out float64    ` + "`archetype:\"memory\"`" + `
	In  float64    ` + "`archetype:\"memory\"`" + `
	MixAlias
}

type NoteAlias = RealNote
type NotePtr = *RealNote

func (n NotePtr) Preprocess() {
	n.K = gBox.X
}

func (n NotePtr) UpdateSequential() {
	n.Out = n.K + n.In
}
`,
			in:   4,
			want: 13,
		},
		{
			name:    "pointer_mixin_with_storage_tag_rejected",
			rawSrc:  "//go:build play\n\npackage main\n\nimport \"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n\ntype TaggedMix struct {\n\tV float64 `archetype:\"imported,name=v\"`\n}\n\ntype Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\t*TaggedMix\n}\n\nfunc (n *Note) UpdateSequential() {}\n",
			wantErr: "a struct with archetype storage tags must be embedded by value; use TaggedMix",
		},
		{
			name:   "pointer_mixin_without_storage_tag_ok",
			rawSrc: "//go:build play\n\npackage main\n\nimport \"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n\ntype PlainHelper struct {\n\tV float64\n}\n\ntype Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\tOut float64 `archetype:\"memory\"`\n\tIn  float64 `archetype:\"memory\"`\n\t*PlainHelper\n}\n\nfunc (n *Note) UpdateSequential() {\n\tn.Out = n.In + 2\n}\n",
			in:     3,
			want:   5,
		},
	})
}

func TestShadowedNilAndFallthrough(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "shadowed_nil_ident_and_composite",
			body: "nil := n.In + 3\npair := [2]float64{nil, nil * 2}\nn.Out = pair[0] + pair[1]",
			in:   4,
			want: 21,
		},
		{
			name: "labeled_and_empty_stmt_fallthrough",
			body: "switch 1 {\ncase 1:\n\tn.Out = n.In\n\tif false {\n\t\tgoto L\n\t}\nL:\n\tfallthrough\n\t;\ncase 2:\n\tn.Out += 10\ndefault:\n\tn.Out = -1\n}",
			in:   5,
			want: 15,
		},
	})
}

func TestEmbeddedPointerFields(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "two_level_embedded_pointer_rw_and_addr",
			top:  "type Leaf struct{ X float64 }\ntype Mid struct {\n\tQ float64\n\t*Leaf\n}\ntype Top struct {\n\tR float64\n\t*Mid\n}",
			body: "leaf := Leaf{X: n.In}\ntop := Top{R: 1, Mid: &Mid{Q: 2, Leaf: &leaf}}\np := &top.X\n*p += 4\ntop.X += 3\nn.Out = leaf.X",
			in:   5,
			want: 12,
		},
		{
			name:   "pkg_obj_embedded_pointer_rw",
			rawSrc: "//go:build play\n\npackage main\n\nimport \"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n\ntype Leaf struct{ X float64 }\ntype Mid struct {\n\tQ float64\n\t*Leaf\n}\ntype Outer struct {\n\tR float64\n\t*Mid\n}\n\nvar gLeaf = &Leaf{X: 5}\nvar gMid = &Mid{Q: 3, Leaf: gLeaf}\nvar gOuter = &Outer{R: 1, Mid: gMid}\n\ntype Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\tOut float64 `archetype:\"memory\"`\n\tIn  float64 `archetype:\"memory\"`\n}\n\nfunc (n *Note) Preprocess() {}\n\nfunc (n *Note) UpdateSequential() {\n\tgOuter.X += n.In\n\tn.Out = gLeaf.X + gOuter.Q\n}\n",
			in:     4,
			want:   12,
		},
		{
			name:   "embedded_entity_view_field_rw",
			rawSrc: "//go:build play\n\npackage main\n\nimport (\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\"\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n)\n\ntype Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\tOut    float64 `archetype:\"memory\"`\n\tIn     float64 `archetype:\"memory\"`\n\tShared float64 `archetype:\"shared\"`\n}\n\ntype Wrap struct {\n\tTag float64\n\t*Note\n}\n\nfunc (n *Note) UpdateSequential() {\n\tw := Wrap{Tag: 1, Note: sonolus.EntityRef[Note]{Index: 0}.Get()}\n\tw.Shared = n.In + 6\n\tn.Out = w.Shared\n}\n",
			in:     7,
			want:   13,
		},
		{
			name:    "embedded_entity_view_field_addr_rejected",
			rawSrc:  "//go:build play\n\npackage main\n\nimport (\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\"\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n)\n\ntype Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\tOut    float64 `archetype:\"memory\"`\n\tIn     float64 `archetype:\"memory\"`\n\tShared float64 `archetype:\"shared\"`\n}\n\ntype Wrap struct {\n\t*Note\n}\n\nfunc (n *Note) UpdateSequential() {\n\tw := Wrap{Note: sonolus.EntityRef[Note]{Index: 0}.Get()}\n\tp := &w.Shared\n\t_ = p\n}\n",
			wantErr: "EntityRef.Get fields cannot be addressed",
		},
	})
}

func TestInterfaceComparison(t *testing.T) {
	const sonolusImp = "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\""
	runSemanticsTable(t, []semanticsCase{
		{
			name: "immediate_iface_assert_and_compare",
			top:  "type Reader interface{ Read() float64 }\ntype Box struct{ X float64 }\nfunc (b *Box) Read() float64 { return b.X }",
			body: "b := Box{X: n.In}\ng := any(&b)\nv := any(&b).(Reader).Read()\nif g == &b && any(n.In) == n.In && any((*Box)(nil)) != nil {\n\tn.Out = v + 10\n}",
			in:   6,
			want: 16,
		},
		{
			name: "switch_mixed_iface_and_ptr_freeze",
			body: "x, y := n.In, n.In+1\np := &x\nflip := func() *float64 { p = &y; return &y }\nswitch p {\ncase flip():\n\tn.Out = -1\ncase &x:\n\tn.Out = 20\n}\nvar k any = n.In\nswitch n.In {\ncase k:\n\tn.Out += 5\n}",
			in:   3,
			want: 25,
		},
		{
			name:    "mutable_typeswitch_default_and_zero",
			imports: sonolusImp,
			top:     "type Holder struct {\n\tA any\n\tP *float64\n}",
			body:    "var g any = int(3)\nswitch v := g.(type) {\ncase float64:\n\tn.Out = v\ndefault:\n\tv = n.In + 4\n\tif f, ok := v.(float64); ok {\n\t\tn.Out = f\n\t}\n}\nh := Holder{A: 1.0, P: &n.Out}\nh = sonolus.Zero[Holder]()\nif h.A == nil && h.P == nil && sonolus.Zero[any]() == nil {\n\tn.Out += 10\n}",
			in:      2,
			want:    16,
		},
		{
			name: "immutable_typeswitch_default_rebox",
			body: "var g any = n.In\nswitch v := g.(type) {\ncase int:\n\tn.Out = float64(v)\ndefault:\n\tif any(v) == n.In {\n\t\tn.Out = n.In + 9\n\t}\n}",
			in:   4,
			want: 13,
		},
		{
			name: "type_param_ptr_conversion_method",
			top:  "type Scalar float64\nfunc (s *Scalar) Add(d float64) { *s += Scalar(d) }\nfunc applyPtr[T any, P interface {\n\t*T\n\tAdd(float64)\n}](v T) T {\n\tP(&v).Add(7)\n\treturn v\n}",
			body: "n.Out = float64(applyPtr(Scalar(n.In)))",
			in:   5,
			want: 12,
		},
		{
			name:    "switch_invalid_tag_reports_without_panic",
			body:    "switch int(n.In) & 3 {\ncase 0:\n\tn.Out = 1\n}",
			wantErr: "runtime bitwise operators are not supported",
		},
		{
			name:    "switch_current_entity_with_view_reports_ref_hint",
			imports: sonolusImp,
			body:    "v := sonolus.EntityRef[Note]{Index: 0}.Get()\nswitch v {\ncase n:\n\tn.Out = 1\n}",
			wantErr: "CurrentEntityRef",
		},
		{
			name:   "plain_pointer_conversion_tags",
			rawSrc: "//go:build play\n\npackage main\n\nimport \"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n\ntype BoxA struct{ X, Y float64 }\ntype BoxB struct {\n\tX float64 `json:\"x\"`\n\tY float64 `json:\"y\"`\n}\n\nvar gBox = &BoxA{X: 3, Y: 4}\n\ntype Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\tOut float64 `archetype:\"memory\"`\n\tIn  float64 `archetype:\"memory\"`\n}\n\nfunc (n *Note) Preprocess() {}\n\nfunc (n *Note) UpdateSequential() {\n\tq := (*BoxB)(gBox)\n\tq.X += n.In\n\tn.Out = gBox.X + q.Y\n}\n",
			in:     5,
			want:   12,
		},
	})
}

func TestTypeSwitchCopies(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "typeswitch_multi_case_label_and_defer",
			body: "n.Out = 0\nvar g any = int(4)\nif n.In > 10 {\n\tg = n.In\n}\nfunc() {\n\tswitch v := g.(type) {\n\tcase float64, int:\n\t\t_ = v\n\t\tz := n.In + 1\n\t\tdefer func(a float64) { n.Out = n.Out*10 + a }(z)\n\tL:\n\t\tfor i := 0; i < 3; i++ {\n\t\t\tif i == 1 {\n\t\t\t\tbreak L\n\t\t\t}\n\t\t\tn.Out += 1\n\t\t}\n\t\tdefer func(b float64) { n.Out = n.Out*10 + b }(z + 2)\n\t}\n}()",
			in:   2,
			want: 153,
		},
	})
}

func TestValueMethodThroughPointer(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "iface_ptr_calls_value_method_copy",
			top:  "type Bump interface{ Inc() float64 }\ntype Box struct{ X float64 }\nfunc (b Box) Inc() float64 {\n\tb.X += 10\n\treturn b.X\n}",
			body: "box := Box{X: n.In}\nvar r Bump = &box\ngot := r.Inc()\nn.Out = got*100 + box.X",
			in:   3,
			want: 1303,
		},
		{
			name: "generic_constraint_ptr_calls_value_method_copy",
			top:  "type Bump interface{ Inc() float64 }\ntype Box struct{ X float64 }\nfunc (b Box) Inc() float64 {\n\tb.X += 10\n\treturn b.X\n}\nfunc callBump[T Bump](v T) float64 { return v.Inc() }",
			body: "box := Box{X: n.In}\ngot := callBump(&box)\nn.Out = got*100 + box.X",
			in:   4,
			want: 1404,
		},
		{
			name:   "iface_nil_ptr_value_method_terminates",
			top:    "type Bump interface{ Inc() float64 }\ntype Box struct{ X float64 }\nfunc (b Box) Inc() float64 { return b.X + 1 }",
			body:   "var p *Box\nvar r Bump = p\nn.Out = 42\n_ = r.Inc()\nn.Out = 99",
			checks: RuntimeChecksNone,
			want:   42,
		},
	})
}

func TestGenericSubstitutions(t *testing.T) {
	const sonolusImp = "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\""
	runSemanticsTable(t, []semanticsCase{
		{
			name: "variadic_pointer_to_empty_struct",
			top:  "type Empty struct{}\nfunc (Empty) Get() float64 { return 4 }\nfunc get[T interface{ Get() float64 }](i int, xs ...T) float64 { return xs[i].Get() }",
			body: "a,b:=Empty{},Empty{}; n.Out=get(int(n.In),&a,&b)",
			in:   1, want: 4,
		},
		{
			name: "generic_tuple_return_spread",
			top:  "type Pair struct{ X, Y float64 }\nfunc swap[A, B any](a A, b B) (B, A) { return b, a }\nfunc combine(p Pair, k float64) float64 { return p.X*10 + p.Y + k }",
			body: "n.Out = combine(swap(4.0, Pair{X: n.In, Y: 3}))",
			in:   2,
			want: 27,
		},
		{
			name:    "generic_func_param_and_catalog_method_expr",
			imports: sonolusImp,
			top:     "func apply[A, B any](a A, f func(A) B) B {\n\tg := f\n\treturn g(a)\n}",
			body:    "r := sonolus.Rect{T: n.In + 2, R: 6, B: 1, L: 2}\nq := apply(r, sonolus.Rect.ToQuad)\nn.Out = q.TR.X*10 + q.TR.Y",
			in:      3,
			want:    65,
		},
		{
			name: "generic_type_param_interface_rebind",
			top:  "type Val interface{ Get() float64 }\ntype Num float64\nfunc (v Num) Get() float64 { return float64(v) }\nfunc pickSecond[T any](a, b T) T {\n\tx := a\n\tx = b\n\treturn x\n}",
			body: "r := pickSecond[Val](Num(1), Num(n.In+8))\nn.Out = r.Get()",
			in:   5,
			want: 13,
		},
	})
}

func TestValueReceiverCopies(t *testing.T) {
	const sonolusImp = "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\""
	runSemanticsTable(t, []semanticsCase{
		{
			name:    "method_value_and_method_expr_isolate_copy",
			imports: sonolusImp,
			top:     "type Box struct{ X float64 }\nfunc (b Box) Bump() float64 { b.X += 10; return b.X }",
			body:    "b := Box{X: n.In}\nf := b.Bump\nb.X = 50\na := f()\nc := f()\nd := Box.Bump(b)\ne := (*Box).Bump(&b)\nv := sonolus.Vec2{X: 2, Y: 3}\nw := (*sonolus.Vec2).Add(&v, sonolus.Vec2{X: 4, Y: 5})\nn.Out = a + c + d + e + b.X + w.X",
			in:      3,
			want:    202,
		},
		{
			name: "generic_constraint_value_arg_isolates_copy",
			top:  "type Bumper interface{ Bump() float64 }\ntype Box struct{ X float64 }\nfunc (b Box) Bump() float64 { b.X += 10; return b.X }\nfunc runBump[T Bumper](v T) float64 { return v.Bump() + v.Bump() }",
			body: "b := Box{X: n.In}\ngot := runBump(b)\nn.Out = got*100 + b.X",
			in:   4,
			want: 2804,
		},
		{
			name: "const_arg_value_param_mutated_via_ptr_method",
			top:  "type Box struct{ X float64 }\nfunc (b *Box) Add(d float64) { b.X += d }\nfunc calc(b Box) float64 { b.Add(7); return b.X }",
			body: "n.Out = calc(Box{X: 5}) + n.In",
			in:   2,
			want: 14,
		},
		{
			name:   "nil_ptr_direct_value_recv_terminates",
			top:    "type Box struct{ X float64 }\nfunc (b Box) Bump() float64 { b.X += 1; return b.X }",
			body:   "n.Out = 31\n_ = (*Box)(nil).Bump()\nn.Out = 99",
			checks: RuntimeChecksNone,
			want:   31,
		},
		{
			name:   "nil_ptr_method_expr_mutating_value_recv_terminates",
			top:    "type Box struct{ X float64 }\nfunc (b Box) Bump() float64 { b.X += 1; return b.X }",
			body:   "n.Out = 37\n_ = (*Box).Bump(nil)\nn.Out = 99",
			checks: RuntimeChecksNone,
			want:   37,
		},
	})
}

func TestNamedResults(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "closure_named_ptr_and_blank_named_result",
			top:  "type Box struct{ X float64 }\nfunc blankFirst(v float64) (_ float64, ok bool) { return v + 5, true }",
			body: "a, b := Box{X: n.In}, Box{X: 30}\np := func(pick bool) (r *Box) {\n\tr = &a\n\tdefer func() { if pick { r = &b } }()\n\treturn\n}(true)\np.X += 4\nx, ok := blankFirst(n.In)\nif ok {\n\tn.Out = b.X + x\n}",
			in:   3,
			want: 42,
		},
		{
			name: "named_swap_return_and_callback_named_result",
			rawSrc: `//go:build play

package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"

type Note struct {
	play.Archetype ` + "`archetype:\"name=Note\"`" + `
	Out float64    ` + "`archetype:\"memory\"`" + `
	In  float64    ` + "`archetype:\"memory\"`" + `
}

func swapNamed(x, y float64) (a, b float64) {
	a, b = x, y
	return b, a
}

func (n *Note) SpawnOrder() (ord float64) {
	ord = 10
	defer func() { ord += 5 }()
	return
}

func (n *Note) UpdateSequential() {
	u, v := swapNamed(n.In, 9)
	n.Out = u*10 + v + n.SpawnOrder()
}
`,
			in:   4,
			want: 109,
		},
		{
			name:   "resource_handle_named_result_still_allowed",
			rawSrc: "//go:build play\n\npackage main\n\nimport (\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\"\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n)\n\ntype SkinData struct {\n\tsonolus.SkinResource\n\tTap sonolus.Sprite\n}\n\nvar Skin = &SkinData{Tap: sonolus.SkinSprite(\"#NOTE_HEAD_CYAN\")}\n\ntype Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\tOut float64 `archetype:\"memory\"`\n\tIn  float64 `archetype:\"memory\"`\n}\n\nfunc pickSprite() (s sonolus.Sprite) {\n\ts = Skin.Tap\n\treturn\n}\n\nfunc (n *Note) UpdateSequential() {\n\t_ = pickSprite()\n\tn.Out = n.In + 6\n}\n",
			in:     5,
			want:   11,
		},
	})
}

func TestViewZeroAndTypedNil(t *testing.T) {
	const sonolusImp = "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\""
	runSemanticsTable(t, []semanticsCase{
		{
			name:    "struct_array_zero_and_failed_assert_view_nil",
			imports: sonolusImp,
			top:     "type Holder struct {\n\tE *Note\n\tK float64\n}\nfunc checkNil(e *Note) float64 {\n\tif e == nil { return 1 }\n\treturn 0\n}",
			body:    "var h Holder\nh0 := Holder{K: 2}\nz := sonolus.Zero[[2]Holder]()\na := [2]*Note{nil, sonolus.EntityRef[Note]{Index: 0}.Get()}\na[1] = nil\nh2, ok := any(3.0).(Holder)\nvar vNil *Note\nvar i any = vNil\nif h.E == nil && h0.E == nil && z[1].E == nil && a[0] == nil && a[1] == nil && !ok && h2.E == nil && i != nil {\n\tn.Out = n.In + checkNil(nil)*10\n}",
			in:      4,
			want:    14,
		},
		{
			name:   "map_getok_and_pop_entity_view",
			rawSrc: "//go:build play\n\npackage main\n\nimport (\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\"\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n)\n\ntype Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\tOut    float64 `archetype:\"memory\"`\n\tIn     float64 `archetype:\"memory\"`\n\tShared float64 `archetype:\"shared\"`\n}\n\nfunc (n *Note) UpdateSequential() {\n\te0 := sonolus.EntityRef[Note]{Index: 0}.Get()\n\te0.Shared = n.In + 20\n\tm := sonolus.NewArrayMap[float64, *Note](2)\n\tm.Set(1, e0)\n\tv1, ok1 := m.GetOK(1)\n\tv2, ok2 := m.GetOK(9)\n\tvp, okp := m.Pop(1)\n\tvp2, okp2 := m.Pop(9)\n\tif ok1 && !ok2 && v2 == nil && okp && vp == v1 && !okp2 && vp2 == nil {\n\t\tn.Out = v1.Shared\n\t}\n}\n",
			in:     7,
			want:   27,
		},
		{
			name:   "nil_array_pointer_index_terminates_but_index_only_range_runs",
			body:   "n.Out = 0\nfor i := range (*[3]float64)(nil) {\n\tn.Out += float64(i + 1)\n}\n_ = (*[2]float64)(nil)[0]\nn.Out = 99",
			checks: RuntimeChecksNone,
			want:   6,
		},
		{
			name:   "nil_view_array_field_index_only_range_runs",
			rawSrc: "//go:build play\n\npackage main\n\nimport \"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n\ntype Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\tOut float64    `archetype:\"memory\"`\n\tIn  float64    `archetype:\"memory\"`\n\tArr [3]float64 `archetype:\"shared\"`\n}\n\nfunc (n *Note) UpdateSequential() {\n\tvar v *Note\n\tn.Out = 0\n\tfor range v.Arr {\n\t\tn.Out += 10\n\t}\n\tfor i := range v.Arr {\n\t\tn.Out += float64(i + 1)\n\t}\n\tfor i, _ := range v.Arr {\n\t\tn.Out += float64(i + 100)\n\t}\n\tn.Out = 999\n}\n",
			checks: RuntimeChecksNone,
			want:   36,
		},
	})
}

func TestNilEntityViewGuards(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name:   "nil_view_field_read_terminates_under_checks_none",
			rawSrc: "//go:build play\n\npackage main\n\nimport \"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n\ntype Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\tOut    float64 `archetype:\"memory\"`\n\tIn     float64 `archetype:\"memory\"`\n\tShared float64 `archetype:\"shared\"`\n}\n\nfunc (n *Note) UpdateSequential() {\n\tvar v *Note\n\tn.Out = n.In + 10\n\tn.Out = v.Shared + 99\n}\n",
			checks: RuntimeChecksNone,
			in:     5,
			want:   15,
		},
		{
			name:   "loop_late_nil_rebind_keeps_guard_and_terminates",
			rawSrc: "//go:build play\n\npackage main\n\nimport (\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\"\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n)\n\ntype Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\tOut    float64 `archetype:\"memory\"`\n\tIn     float64 `archetype:\"memory\"`\n\tShared float64 `archetype:\"shared\"`\n}\n\nfunc (n *Note) UpdateSequential() {\n\tn.Out = 0\n\tv := sonolus.EntityRef[Note]{Index: 0}.Get()\n\tv.Shared = 7\n\tfor i := 0; i < 3; i++ {\n\t\tn.Out += v.Shared\n\t\tif i == 1 {\n\t\t\tv = nil\n\t\t}\n\t}\n\tn.Out = 999\n}\n",
			checks: RuntimeChecksNone,
			want:   14,
		},
	})
}

func TestInvalidEntityRef(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name:   "negative_and_out_of_bounds_matches_and_key",
			rawSrc: "//go:build play\n\npackage main\n\nimport (\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\"\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n)\n\ntype Note struct {\n\tplay.Archetype `archetype:\"name=Note,key=7\"`\n\tOut float64 `archetype:\"memory\"`\n\tIn  float64 `archetype:\"memory\"`\n}\n\nfunc (n *Note) UpdateSequential() {\n\tneg := sonolus.EntityRef[Note]{Index: n.In}\n\toob := sonolus.EntityRef[Note]{Index: 5}\n\tok := sonolus.EntityRef[Note]{Index: 0}\n\tif !sonolus.EntityRefMatches[Note](neg, false) && !sonolus.EntityRefMatches[sonolus.AnyArchetype](neg, true) &&\n\t\t!sonolus.EntityRefMatches[Note](oob, false) && !sonolus.EntityRefMatches[sonolus.AnyArchetype](oob, false) &&\n\t\tsonolus.EntityRefMatches[Note](ok, true) && sonolus.EntityRefMatches[sonolus.AnyArchetype](ok, true) {\n\t\tn.Out = neg.Key()*100 + oob.Key()*10 + ok.Key()\n\t}\n}\n",
			in:     -1,
			want:   -103,
		},
		{
			name:   "out_of_bounds_checked_get_terminates_for_archetype_zero",
			rawSrc: "//go:build play\n\npackage main\n\nimport (\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\"\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play\"\n)\n\ntype Note struct {\n\tplay.Archetype `archetype:\"name=Note\"`\n\tOut    float64 `archetype:\"memory\"`\n\tIn     float64 `archetype:\"memory\"`\n\tShared float64 `archetype:\"shared\"`\n}\n\nfunc (n *Note) UpdateSequential() {\n\tn.Out = 23\n\tv := sonolus.EntityRef[Note]{Index: n.In}.Get()\n\tn.Out = v.Shared + 99\n}\n",
			checks: RuntimeChecksTerminate,
			in:     5,
			want:   23,
		},
	})
}

func TestUnreachableStatements(t *testing.T) {
	const sonolusImp = "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\""
	runSemanticsTable(t, []semanticsCase{
		{
			name:    "skip_unreachable_label_and_keep_backward_goto_label",
			imports: sonolusImp,
			top:     "func skipDeadLabel(x float64) float64 {\n\tgoto end\ndead:\n\tsonolus.Unreachable(\"dead\")\n\tgoto dead\nend:\n\treturn x + 3\n}\nfunc backGoto(x float64) float64 {\n\tk := 0.0\n\tgoto check\nbody:\n\tx += 2\n\tk++\ncheck:\n\tif k < 2 {\n\t\tgoto body\n\t}\n\treturn x\n}",
			body:    "n.Out = skipDeadLabel(n.In) + backGoto(n.In)",
			in:      5,
			want:    17,
		},
	})
}

func TestCompileTimeKnownPanicsTerminate(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "untaken_known_failures_compile",
			top:  "type R interface{ Read() float64 }\nfunc emptyVar(xs ...float64) float64 {\n\tif false { return xs[0] }\n\treturn 4\n}",
			body: "var r R\nvar p *float64\nif n.In < 0 {\n\tn.Out = r.Read() + *p + any(1.0).(Note).Out\n}\nn.Out = n.In + emptyVar()",
			in:   5,
			want: 9,
		},
		{
			name: "nil_interface_call_terminates_preserving_prior_write",
			top:  "type R interface{ Read() float64 }",
			body: "var r R\nn.Out = 21\nn.Out = r.Read() + 99",
			in:   3,
			want: 21,
		},
		{
			name:   "failed_type_assertion_terminates_when_checked",
			body:   "n.Out = 34\nn.Out = float64(any(n.In).(int)) + 99",
			checks: RuntimeChecksTerminate,
			in:     3,
			want:   34,
		},
		{
			name: "nil_pointer_field_store_terminates_preserving_prior_write",
			top:  "type O struct{ X float64 }",
			body: "n.Out = 19\n(*O)(nil).X = 5\nn.Out = 99",
			in:   0,
			want: 19,
		},
	})
}

func TestBlankFieldEquality(t *testing.T) {
	const sonolusImp = "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\""
	runSemanticsTable(t, []semanticsCase{
		{
			name:    "struct_interface_container_and_pkg_static_ignore_blank",
			imports: sonolusImp,
			top:     "type Pair struct {\n\tA float64\n\t_ float64\n\tB float64\n}\nvar pkgSame = Pair{1, 2, 3} == Pair{1, 9, 3}",
			body:    "x := Pair{n.In, 10, 7}\ny := Pair{n.In, 99, 7}\nv := sonolus.NewVarArray[Pair](2)\nv.Append(x)\ns := sonolus.NewArraySet[Pair](2)\ns.Add(x)\nif x == y && any(x) == any(y) && v.Index(y) == 0 && s.Contains(y) && pkgSame {\n\tn.Out = 42\n}",
			in:      5,
			want:    42,
		},
	})
}

func TestStandardAndNativeCallValues(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name:    "math_round_rand_values_and_native_const_slice_spread",
			imports: "\t\"math\"\n\t\"math/rand\"\n\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/native\"",
			top:     "func forward(xs ...float64) float64 {\n\tadd := native.Add\n\treturn add(xs...) + native.Add(xs[1:3]...)\n}",
			body:    "roundFn := math.Round\nrnd := rand.Intn\na := [4]float64{1, 2, 3, 4}\nv := rnd(3)\nif v >= 0 && v < 3 {\n\tn.Out = roundFn(-2.5)*10 + native.Add(a[1:3]...) + forward(1, 2, 3, 4)\n}",
			in:      0,
			want:    -10,
		},
		{
			name:    "nil_array_pointer_slice_spread_terminates_preserving_prior_write",
			imports: "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/native\"",
			body:    "n.Out = 29\nn.Out = native.Add((*[3]float64)(nil)[1:2]...) + 99",
			in:      0,
			want:    29,
		},
		{
			name:    "slice_spread_capacity_out_of_range_terminates",
			imports: "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/native\"",
			top:     "func first(xs ...float64) float64 { return native.Add(xs[0:1:3]...) }",
			body:    "n.Out = 21\nn.Out = first(n.In, 2) + 99",
			in:      3,
			want:    21,
		},
		{
			name:    "rand_intn_value_nonpositive_literal_rejected",
			imports: "\t\"math/rand\"",
			body:    "f := rand.Intn\nn.Out = float64(f(0))",
			wantErr: "rand.Intn constant bound must be positive",
		},
		{
			name:    "non_variadic_ellipsis_rejected",
			top:     "func sum(xs ...float64) float64 { return float64(len(xs)) }",
			body:    "a := [2]float64{1, 2}\nn.Out = sum(a[:]...)",
			wantErr: "only a whole variadic parameter can be passed on with ...",
		},
	})
}

func TestSortFuncNamedAndMethodComparators(t *testing.T) {
	const sonolusImp = "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\""
	runSemanticsTable(t, []semanticsCase{
		{
			name:    "named_func_method_value_and_method_expr",
			imports: sonolusImp,
			top:     "type Order struct{ Asc bool }\nfunc lessDesc(a, b float64) bool { return a > b }\nfunc (o Order) Less(a, b float64) bool {\n\tif o.Asc { return a < b }\n\treturn a > b\n}",
			body:    "v := sonolus.NewVarArray[float64](4)\nv.Append(3)\nv.Append(1)\nv.Append(2)\ncmp := func(a, b float64) bool { return a < b }\nif n.In > 0 {\n\tcmp = lessDesc\n}\nsonolus.VarArray[float64].SortFunc(v, cmp)\nd0 := v.Get(0)\nv.SortFunc(Order{Asc: true}.Less)\nn.Out = d0*10 + v.Get(0)",
			in:      1,
			want:    31,
		},
	})
}

func TestNewExpressionInitialValue(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "local_and_package_new_expr",
			top:  "type Box struct{ X, Y float64 }\nvar pkgBox = new(Box{X: 10, Y: 20})",
			body: "steps := 0.0\nnext := func(d float64) float64 { steps++; return n.In + d }\np := new(Box{X: next(1), Y: next(2)})\nn.Out = pkgBox.X + pkgBox.Y + p.X + p.Y + steps*100",
			in:   3,
			want: 239,
		},
		{
			name:    "package_new_unnamed_expr_still_rejected",
			top:     "var badPkg = new([2]float64{1, 2})",
			body:    "n.Out = badPkg[0]",
			wantErr: "must point to a named type of your own",
		},
	})
}

func TestMinMaxVariadicArities(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "single_and_multi_arg_min_max",
			body: "calls := 0.0\nonce := func(v float64) float64 { calls++; return v }\nn.Out = min(once(n.In)) + max(once(4)) + min(9, n.In, 7, 2) + max(1, n.In, 8, 3) + calls*100",
			in:   5,
			want: 219,
		},
	})
}

func TestRangeOverInt64(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "int64_and_named_int64_loop_var_type",
			top:  "type Span int64\nfunc takeSpan(s Span) float64 { return float64(s) }",
			body: "var sum int64\nfor i := range int64(4) {\n\tsum += i\n}\nacc := 0.0\nfor k := range Span(3) {\n\tacc += takeSpan(k)\n}\nfor range Span(-2) {\n\tacc += 100\n}\nn.Out = float64(sum)*10 + acc",
			in:   0,
			want: 63,
		},
	})
}

func TestNilArrayPointerRangeElementRead(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "blank_value_or_zero_len_nil_array_pointer_completes",
			body: "sum := 0.0\nfor i, _ := range (*[3]float64)(nil) {\n\tsum += float64(i) + 1\n}\nfor _, v := range (*[0]float64)(nil) {\n\tsum += v + 100\n}\nn.Out = sum + 10",
			in:   0,
			want: 16,
		},
		{
			name: "reading_nonempty_nil_array_pointer_terminates",
			body: "n.Out = 27\nfor _, v := range (*[2]float64)(nil) {\n\tn.Out += v + 10\n}\nn.Out = 99",
			in:   0,
			want: 27,
		},
	})
}

func TestTypedNilEntityPointerToInterface(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "assign_typed_nil_entity_pointer_to_interface",
			body: "var i any = (*Note)(nil)\nv, ok := i.(*Note)\nif i != nil && ok && v == nil {\n\tn.Out = n.In + 40\n}",
			in:   5,
			want: 45,
		},
		{
			name:    "explicit_interface_conversion_of_entity_view_still_rejected",
			body:    "_ = any((*Note)(nil)) == nil",
			wantErr: "an entity view cannot be converted explicitly",
		},
	})
}

func TestRangeOverFuncYieldInterfaceConversion(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name: "yield_converts_concrete_and_nil_to_interface_param",
			top:  "type Valuer interface{ Val() float64 }\ntype Num float64\nfunc (x Num) Val() float64 { return float64(x) }\ntype Pair struct{ A, B float64 }\nfunc (p Pair) Val() float64 { return p.A + p.B }\nfunc items(yield func(Valuer) bool) {\n\tif !yield(Num(4)) { return }\n\tif !yield(nil) { return }\n\t_ = yield(Pair{2, 7})\n}",
			body: "sum := 0.0\nnils := 0.0\nfor v := range items {\n\tif v == nil {\n\t\tnils++\n\t} else {\n\t\tsum += v.Val()\n\t}\n}\nn.Out = sum*10 + nils",
			in:   0,
			want: 131,
		},
	})
}

func TestFloatConstantCombinePreservesSemantics(t *testing.T) {
	runSemanticsTable(t, []semanticsCase{
		{
			name:    "shared_intermediate_inexact_table_zero_arg_native_and_overflow_chain",
			imports: "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/native\"",
			top:     "var tbl = [2]float64{1e16, 1}",
			body:    "t := n.In + 1e16\ndiff := (t - 1e16) + (t - 1e16)\nidx := int(n.In)\nzero := n.In - 1\nov := (zero * 2e190) * 3e190\nn.Out = diff*100 + tbl[idx]*10 + native.Add() + native.Multiply() + ov",
			in:      1,
			want:    10,
		},
	})
}

func TestUnsupportedConstructClearDiagnostics(t *testing.T) {
	const sonolusImp = "\t\"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus\""
	runSemanticsTable(t, []semanticsCase{
		{
			name:    "stored_ease_direction",
			imports: sonolusImp,
			body:    "d := sonolus.EaseIn\n_ = d",
			wantErr: "an Ease direction or curve cannot be stored or passed on",
		},
		{
			name:    "spread_assert_call",
			imports: sonolusImp,
			top:     "func pair() (bool, string) { return true, \"m\" }",
			body:    "sonolus.Assert(pair())",
			wantErr: "Assert needs a condition and a constant message, written one by one; store the condition in a variable first",
		},
		{
			name:    "pointer_array_elided_amp",
			top:     "type Box struct{ X float64 }",
			body:    "ps := [2]*Box{{1}, {2}}\nn.Out = ps[0].X",
			wantErr: "an element of type *Box must be written as &Box{...}",
		},
		{
			name:    "imported_nan_default",
			top:     "type BadDefault struct {\n\tplay.Archetype `archetype:\"name=BadDefault\"`\n\tV float64 `archetype:\"imported,default=NaN\"`\n}",
			body:    "n.Out = 1",
			wantErr: "invalid default \"NaN\"",
		},
		{
			name:    "view_untagged_field_write",
			imports: sonolusImp,
			top:     "type Other struct {\n\tplay.Archetype `archetype:\"name=Other\"`\n\tUntagged float64\n}",
			body:    "sonolus.EntityRef[Other]{Index: 1}.Get().Untagged = 7",
			wantErr: "field Untagged of archetype Other has no archetype tag, so it cannot be used through EntityRef.Get",
		},
		{
			name:    "generic_mixin_callback",
			top:     "type Mix[T any] struct { V float64 `archetype:\"memory\"` }\nfunc (m *Mix[T]) UpdateParallel() { m.V = 1 }\ntype Holder struct {\n\tplay.Archetype `archetype:\"name=Holder\"`\n\tMix[float64]\n}",
			body:    "n.Out = 1",
			wantErr: "Holder.UpdateParallel: the generic type Mix cannot have callbacks",
		},
		{
			name:    "read_write_only_exported_field",
			top:     "type OutArch struct {\n\tplay.Archetype `archetype:\"name=OutArch\"`\n\tExp float64 `archetype:\"exported\"`\n\tMem float64 `archetype:\"memory\"`\n}\nfunc (o *OutArch) UpdateSequential() { o.Mem = o.Exp }",
			body:    "n.Out = 1",
			wantErr: "an exported field can only be written",
		},
	})
}
