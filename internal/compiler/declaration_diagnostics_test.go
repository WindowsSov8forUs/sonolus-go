package compiler

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/mode"
)

func TestDeclarationDiagnostics(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	const module = "github.com/WindowsSov8forUs/sonolus-go/v2"
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GOWORK", "off")
	mod := fmt.Sprintf("module example.com/scene\n\ngo 1.26.12\nrequire %s v2.0.0\nreplace %s => %s\n", module, module, filepath.ToSlash(root))
	if err := os.WriteFile("go.mod", []byte(mod), 0644); err != nil {
		t.Fatal(err)
	}
	type issue struct{ src, want string }
	const playNote = "type Note struct{play.Archetype}\n"
	const callback = playNote + "func(n *Note) Preprocess()"
	const base = "type Parent struct{play.Archetype}\n"
	const globals = "type G struct{tutorial.GlobalCallbacks}; var App=G{}\n"
	const buckets = `type Art struct{sonolus.SkinResource; Icons [1]sonolus.Sprite}
var Skin=Art{Icons:[1]sonolus.Sprite{sonolus.SkinSprite("icon")}}
type Windows struct{sonolus.BucketsResource; Timing sonolus.Bucket}
var i int
var W=Windows{Timing:sonolus.JudgmentBucket("ms",sonolus.JudgmentBucketSprite(Skin.Icons[i],0,0,1,1,0))}`

	// Declaration errors prevent callback lowering. The two tutorial cases
	// need separate packages because only one has a GlobalCallbacks marker.
	for _, group := range []struct {
		name  string
		mode  mode.Mode
		cases []issue
	}{
		{"declarations", mode.ModePlay, []issue{
			{"type DataLevelInitializer struct{sonolus.LevelDataResource;V float64}; var DLevelInitializer=DataLevelInitializer{V:3}", "runtime level global fields must have zero initial values"},
			{"var zero float64; type DataLevelExpression struct{sonolus.LevelDataResource;V float64}; var DLevelExpression=DataLevelExpression{V:1/zero}", "level global singleton must be statically evaluable"},
			{"type StateLevelField struct{sonolus.LevelMemoryResource;F [2]func()}; var SLevelField=StateLevelField{}", "cannot be stored in level or entity storage"},
			{"func init(){_ = 1}", "init must have an empty body"},
			{"func makeGain()int{return 7}; var _=makeGain()", "a blank package initializer cannot call a function"},
			{base + "type ChildMissingBaseTag struct{play.Archetype; Parent}", "must be tagged as an archetype base"},
			{"type ChildMissingDerivedMarker struct{Parent `archetype:\"base\"`}", "requires an archetype declaration"},
			{"type Wrap struct{Parent};type ChildIndirectBase struct{play.Archetype;Wrap}", "embeds an archetype indirectly"},
			{"type StateBlockCapacity struct{sonolus.LevelMemoryResource;V [4097]float64}; var SBlockCapacity=StateBlockCapacity{}", "LevelMemory requires 4097 slots"},
			{"type NoteExpandedNames struct{play.Archetype; V struct{BPM,Bpm float64} `archetype:\"imported\"`}", "duplicate external field name"},
			{"type NoteCallbackOrder struct{play.Archetype;play.CallbackOrders `archetype:\"preprocess\"`}", "invalid callback order"},
			{"type MixNestedOrder struct{play.CallbackOrders}; type NoteNestedOrder struct{play.Archetype; MixNestedOrder}", "CallbackOrders must be embedded directly"},
			{"type NotePrivateName struct{play.Archetype;N int `archetype:\"memory,name=no\"`}", "name is only valid for imported or exported fields"},
			{"type NoteDefaultValue struct{play.Archetype;B bool `archetype:\"imported,default=2\"`}", "invalid default"},
			{"type NoteTagSyntax struct{play.Archetype;N int `archetype: \"memory\"`}", "malformed archetype tag"},
			{"type NoteTagRepeated struct{play.Archetype;N int `archetype:\"data\" archetype:\"memory\"`}", "duplicate archetype tag"},
			{"type NoteParameterRepeated struct{play.Archetype;N int `archetype:\"memory,memory\"`}", "duplicate archetype parameter"},
			{"var R sonolus.ROMFile", "ROMFile requires exactly one embedded file"},
			{"type NoteUtf8 struct{play.Archetype `archetype:\"name=A\\xff\"`}", "invalid UTF-8 in name"},
			{buckets, "bucket sprite array index must be a constant"},
		}},
		{"callbacks", mode.ModePlay, []issue{
			{strings.ReplaceAll("var gain=2.0\n"+callback+"{gain++}", "Note", "PackageWrite"), "package static values are immutable in callbacks"},
			{strings.ReplaceAll(callback+"{var b sonolus.Bucket; _=b.Window()}", "Note", "EmptyBucket"), "cannot use an unassigned Bucket"},
			{strings.ReplaceAll(callback+"{i:=int(play.Time.Now());i&=1}", "Note", "Bitwise"), "runtime bitwise operators are not supported"},
			{strings.ReplaceAll("var GlobalText=\"x\"\n"+callback+"{_=len(GlobalText)}", "Note", "UnsupportedGlobal"), "type string is not supported in callbacks"},
			{strings.ReplaceAll(callback+"{var s sonolus.Stream[float64];s.Set(1,3)}", "Note", "UnusedStream"), "unassigned resource handle"},
			{strings.ReplaceAll("var Icons [2]sonolus.Sprite\n"+callback+"{_=Icons[0].Exists()}", "Note", "HandleStorage"), "unsupported resource handle storage"},
			{strings.ReplaceAll("type StreamSet struct{sonolus.StreamResource;X sonolus.Stream[struct{}]}; var F=StreamSet{}\n"+callback+"{F.X.Set(2,struct{}{})}", "Note", "EmptyStream"), "use a stream element with at least one slot"},
		}},
		{"tutorial", mode.ModeTutorial, []issue{
			{globals + "func UpdateSpawn()float64{return 0}", "is not a tutorial global callback"},
			{"var Update=func(){}", "must be a package function"},
		}},
		{"missing", mode.ModeTutorial, []issue{
			{"type Marker=tutorial.GlobalCallbacks;func Update(){}", "requires a GlobalCallbacks declaration"},
		}},
	} {
		t.Run(group.name, func(t *testing.T) {
			if err := os.Mkdir(group.name, 0755); err != nil {
				t.Fatal(err)
			}
			for i, tc := range group.cases {
				body := "package main\n"
				for _, suffix := range []string{"", "/play", "/tutorial"} {
					if strings.Contains(tc.src, filepath.Base("sonolus"+suffix)+".") {
						body += "import \"" + module + "/sonolus" + suffix + "\"\n"
					}
				}
				file := filepath.Join(group.name, fmt.Sprintf("case%d.go", i))
				if err := os.WriteFile(file, []byte(body+tc.src+"\n"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			_, err := parseMode(group.mode, "./"+group.name)
			if err == nil {
				t.Fatal("expected declaration errors")
			}
			messages := strings.Split(err.Error(), "\n")
			for i, tc := range group.cases {
				file := fmt.Sprintf("case%d.go:", i)
				found := false
				for _, text := range messages {
					if strings.Contains(text, file) && strings.Contains(text, tc.want) {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("%s want %q in %v", file, tc.want, err)
				}
			}
		})
	}
	t.Run("stream_field_sources", func(t *testing.T) {
		const src = `package main
import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus"
import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"

type Streams struct{ sonolus.StreamResource; A sonolus.Stream[float64] }
var Ev = Streams{}
type Imports[T any] struct{
    FromLevel sonolus.Stream[T] "archetype:\"imported\""
}
type Mix[T any] struct{
    FromMix sonolus.Stream[T] "archetype:\"memory\""
}
type Trail struct{
    play.Archetype
    Imports[float64]
    Mix[float64]
    FromSpawn sonolus.Stream[float64] "archetype:\"memory\""
}
func(t *Trail) Initialize(){
    t.Mix = Mix[float64]{FromMix: Ev.A}
    t.FromMix.Set(1, 2)
    t.FromSpawn.Set(3, 4)
    t.FromLevel.Set(5, 6)
}
type Source struct{play.Archetype}
func (*Source) Preprocess(){play.Spawn(Trail{FromSpawn:Ev.A})}
`
		if err := os.WriteFile("streams.go", []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := parseMode(mode.ModePlay, "."); err != nil {
			t.Fatal(err)
		}
	})
}
