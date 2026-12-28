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
