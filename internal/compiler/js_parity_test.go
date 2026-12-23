package compiler

import (
	"fmt"
	"math"
	"reflect"
	"testing"

	"github.com/WindowsSov8forUs/sonolus-core-go/core/resource"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/mode"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/optimize"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/simexec"
)

// Expected values come from the EnginePlayData that the official
// @sonolus/sonolus.js@9.7.2 with sonolus.js-compiler@1.8.2 (37b0eee) builds for the same callback.
// Slots follow levelMemory in testdata/jsparity; its input slots start at zero.
var jsParityCases = []struct {
	archetype string
	want      map[int]float64
	levels    []optimize.Level
}{
	// AaNegZero must not turn the zero that CcDivZero divides by into -0.
	{"CcDivZero", map[int]float64{4: math.Inf(1)}, allLevels},
	{"FoldClampReversed", map[int]float64{4: 3, 5: 3, 6: 3}, allLevels},
	{"ZeroMinus", map[int]float64{4: math.Inf(1)}, allLevels},
	{"FoldLerpRemap", map[int]float64{4: 0.1, 5: 0.27999999999999997, 6: 0.1, 7: 0.3, 8: 0.3, 2: 20, 3: 10}, allLevels},
	// -O 0 and -O 1 leave Mod to the runtime, whose formula is unconfirmed.
	{"FoldMod", map[int]float64{4: 0.19999999999999962, 5: 0.1999999999999999, 6: 2, 7: 17.5}, []optimize.Level{optimize.LevelStandard}},
}

var allLevels = []optimize.Level{optimize.LevelMinimal, optimize.LevelFast, optimize.LevelStandard}

func TestJSParity(t *testing.T) {
	roots := map[optimize.Level]map[string]int{}
	artifacts := map[optimize.Level]*Artifacts{}
	for _, level := range allLevels {
		result, err := NewCompiler(Options{Optimization: level}, "./testdata/jsparity").Compile(mode.ModePlay)
		if err != nil {
			t.Fatal(err)
		}
		artifacts[level], roots[level] = result, map[string]int{}
		for _, archetype := range result.Play.Archetypes {
			roots[level][string(archetype.Name)] = archetype.UpdateSequential.Index
		}
	}
	for _, test := range jsParityCases {
		for _, level := range test.levels {
			t.Run(test.archetype+"/"+level.String(), func(t *testing.T) {
				result, err := simexec.Execute(artifacts[level].Play.Nodes, roots[level][test.archetype], simexec.Request{
					ROM: artifacts[level].ROM, Memory: map[int][]float64{2000: make([]float64, 16)},
				})
				if err != nil {
					t.Fatal(err)
				}
				for slot, want := range test.want {
					if got := result.Memory[2000][slot]; got != want {
						t.Errorf("slot %d = %v, want %v", slot, got, want)
					}
				}
			})
		}
	}
}

// Official sonolus.js allows >32 scalar exports (verified with 40 scalar fields);
// Go array exports expand to 40 slots here to check direct and inherited layouts concisely.
func TestExportedFieldsHaveNoCapacityLimit(t *testing.T) {
	directNames := make([]resource.EngineArchetypeDataName, 40)
	inheritedNames := make([]resource.EngineArchetypeDataName, 40)
	effects := make([]simexec.SideEffect, 40)
	for i := range 40 {
		directNames[i] = resource.EngineArchetypeDataName(fmt.Sprintf("e[%d]", i))
		if i < 20 {
			inheritedNames[i] = resource.EngineArchetypeDataName(fmt.Sprintf("e[%d]", i))
		} else {
			inheritedNames[i] = resource.EngineArchetypeDataName(fmt.Sprintf("m[%d]", i-20))
		}
		effects[i] = simexec.SideEffect{Function: resource.RuntimeFunctionExportValue, Arguments: []float64{float64(i), float64(i)}}
	}
	wantNames := map[string][]resource.EngineArchetypeDataName{
		"Direct40":    directNames,
		"Inherited40": inheritedNames,
	}
	for _, level := range allLevels {
		artifacts, err := NewCompiler(Options{Optimization: level}, "./testdata/exportedcapacity").Compile(mode.ModePlay)
		if err != nil {
			t.Fatal(err)
		}
		seen := 0
		for _, archetype := range artifacts.Play.Archetypes {
			if archetype.Terminate == nil {
				continue
			}
			seen++
			result, err := simexec.Execute(artifacts.Play.Nodes, archetype.Terminate.Index, simexec.Request{ROM: artifacts.ROM})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(archetype.Exports, wantNames[string(archetype.Name)]) || !reflect.DeepEqual(result.Effects, effects) {
				t.Errorf("%s %s: exports %v, effects %v", level, archetype.Name, archetype.Exports, result.Effects)
			}
		}
		if seen != 2 {
			t.Fatalf("%s: %d archetypes with Terminate, want 2", level, seen)
		}
	}
}
