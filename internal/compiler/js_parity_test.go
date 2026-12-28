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
// @sonolus/sonolus.js@9.7.5 with sonolus.js-compiler@1.8.5 (9840015) builds for
// the same callback, except RangeFuncReturn which checks Go-only range-over-func
// loop returns, and the cases from PointerRebind on, which check Go pointers and
// have no sonolus.js counterpart. Those from ContainerSearch on check containers
// against their documented behavior. Slots follow levelMemory in testdata/jsparity; output slots 6..10
// are pre-filled with 999.
var jsParityCases = []struct {
	archetype string
	in        map[int]float64
	want      map[int]float64
}{
	{"AaNegZero", nil, map[int]float64{6: math.Copysign(0, -1)}},
	// A0FoldNegZero folds a -0 constant in VisibleConstants; backend must emit +0 so CcDivZero stays +Inf.
	{"A0FoldNegZero", nil, map[int]float64{6: 0}},
	{"CcDivZero", nil, map[int]float64{6: math.Inf(1)}},
	{"FoldClampReversed", nil, map[int]float64{6: 3, 7: 3, 8: 3}},
	{"ZeroMinus", nil, map[int]float64{6: math.Inf(1)}},
	{"FoldLerpRemap", nil, map[int]float64{6: 0.1, 7: 0.27999999999999997, 8: 0.1, 9: 0.3, 10: 0.3, 4: 20, 5: 10}},
	{"FoldMod", nil, map[int]float64{6: 0.19999999999999962, 7: 0.1999999999999999, 8: 2, 9: 17.5}},
	{"FoldSignUnlerp", nil, map[int]float64{6: 0, 7: 0, 8: 0, 9: 0, 10: 0}},
	{"F8LiteralZero", nil, map[int]float64{6: 0}},
	{"F8ExprZero", nil, map[int]float64{6: math.NaN()}},
	{"IfElseBothZero", nil, map[int]float64{6: 0}},
	{"HelperOneReturn", nil, map[int]float64{6: 0}},
	{"HelperMultiReturn", nil, map[int]float64{6: math.NaN()}},
	{"HelperSwitchReturn", nil, map[int]float64{6: math.NaN()}},
	{"NestedEffectReturn", map[int]float64{0: 2.5}, map[int]float64{4: 2.5, 6: math.NaN()}},
	{"ConstCondChain", nil, map[int]float64{6: 0}},
	{"IfHidesPrefix", nil, map[int]float64{6: math.NaN()}},
	{"LoopOnlyReturn", map[int]float64{0: 3}, map[int]float64{4: 3, 6: math.NaN()}},
	{"RangeFuncReturn", nil, map[int]float64{6: math.NaN()}},
	{"ShortCircuitOr", nil, map[int]float64{6: math.NaN()}},
	{"ShortCircuitAndCarry", map[int]float64{0: 2}, map[int]float64{4: 2, 6: 0}},
	{"NamedReturnAssign", map[int]float64{0: 2}, map[int]float64{4: 2, 6: math.NaN()}},
	{"NamedReturnBare", nil, map[int]float64{6: math.NaN()}},
	{"WhileConstCond", nil, map[int]float64{6: math.NaN()}},
	{"AddMinusZero", map[int]float64{1: math.Copysign(0, -1)}, map[int]float64{6: math.Inf(1), 7: math.Inf(-1), 8: math.Inf(-1)}},
	{"LateZeroSpill", nil, map[int]float64{6: math.NaN()}},
	{"CheckedDivide", nil, map[int]float64{6: 0}},
	{"CheckedHelper", nil, map[int]float64{6: 0, 7: 0}},
	{"TupleConst", map[int]float64{0: 2}, map[int]float64{4: 2, 6: 0}},
	{"PtrFieldSet", map[int]float64{0: 2}, map[int]float64{4: 2, 6: math.NaN()}},
	{"LiteralDirect", map[int]float64{0: 2}, map[int]float64{4: 2, 6: math.NaN()}},
	{"NewVar", map[int]float64{0: 2}, map[int]float64{4: 2, 6: math.NaN()}},
	{"BoolTwoExit", nil, map[int]float64{6: math.NaN()}},
	{"LoopKeptAfterStep", nil, map[int]float64{6: math.NaN(), 7: 999}},
	{"PtrOuterSet", map[int]float64{0: 3}, map[int]float64{6: math.NaN(), 7: 3}},
	{"TupleCalls", map[int]float64{0: 2}, map[int]float64{4: 2, 6: math.NaN()}},
	{"NegDiv", map[int]float64{0: 2, 1: 1}, map[int]float64{4: 2, 6: math.Inf(1)}},
	{"ReturnFieldDirect", map[int]float64{0: 2}, map[int]float64{4: 4, 6: 0, 7: math.NaN()}},
	{"DotEffect", map[int]float64{0: 2}, map[int]float64{4: 4, 6: math.NaN(), 7: 0}},
	{"OuterCount", nil, map[int]float64{6: 0, 7: 0, 8: 2}},
	{"ChainDead", map[int]float64{0: 3}, map[int]float64{6: 0, 7: 0}},
	{"LoopSelf", nil, map[int]float64{6: math.NaN()}},
	{"IdxVar", nil, map[int]float64{6: 0}},
	{"IdxEffectIf", map[int]float64{0: 2}, map[int]float64{4: 2, 6: 0}},
	{"MovedRead", map[int]float64{0: 2}, map[int]float64{6: 7}},
	{"MovedReadTwice", map[int]float64{0: 2}, map[int]float64{6: math.NaN()}},
	{"MovedPastWrite", map[int]float64{0: 2}, map[int]float64{6: math.NaN(), 7: 4}},
	{"MovedTwoSources", map[int]float64{0: 2, 4: 1, 5: 3}, map[int]float64{6: math.NaN()}},
	{"MovedLoopSelf", nil, map[int]float64{6: math.NaN()}},
	{"MovedAfterFold", map[int]float64{0: 2, 4: 2}, map[int]float64{6: math.NaN()}},
	{"MovedDeadRead", map[int]float64{0: 2}, map[int]float64{6: 4}},
	{"MovedOtherStore", map[int]float64{0: 2, 5: 3}, map[int]float64{6: math.NaN()}},
	{"MovedOtherGone", map[int]float64{0: 2, 4: 2, 5: 3}, map[int]float64{6: 4, 7: 4, 8: 2}},
	{"MovedOtherDead", map[int]float64{0: 2}, map[int]float64{6: 8}},
	{"MovedParam", map[int]float64{0: 2}, map[int]float64{6: 4}},
	{"MovedInputAfter", map[int]float64{0: 2, 4: 3}, map[int]float64{6: 4, 7: 9}},
	{"MovedInputChanged", map[int]float64{0: 2, 4: 1, 5: 3}, map[int]float64{6: math.NaN(), 7: 9}},
	{"MovedInputDead", map[int]float64{0: 2, 4: 1, 5: 3}, map[int]float64{6: 4, 7: 2}},
	{"MovedPastRandom", map[int]float64{0: 2}, map[int]float64{6: 4, 7: 2}},
	{"IdxWriteConst", map[int]float64{0: 2}, map[int]float64{6: 0}},
	{"MovedPastLog", map[int]float64{0: 2}, map[int]float64{6: math.NaN()}},
	{"MovedPastCall", map[int]float64{0: 2}, map[int]float64{6: math.NaN()}},
	{"PointerFieldAddr", map[int]float64{0: 3}, map[int]float64{6: 5, 7: 9, 8: 7, 9: 6}},
	{"RecvPointerField", map[int]float64{0: 3}, map[int]float64{6: 4, 7: 5, 8: 5}},
	{"RecvMixedField", map[int]float64{0: 3}, map[int]float64{6: 6, 7: 4, 8: 5, 9: 8, 10: 5}},
	{"CompoundCall", map[int]float64{0: 3, 1: 5}, map[int]float64{4: 6, 6: 4, 7: 2}},
	{"BlankClosure", map[int]float64{0: 3}, map[int]float64{6: 3}},
	{"SpreadCall", map[int]float64{0: 3}, map[int]float64{6: 32, 7: 3, 8: 5, 9: 2}},
	{"PointerCompound", map[int]float64{0: 3}, map[int]float64{6: 4, 7: 5, 8: 4, 9: 4}},
	{"MixedCompound", map[int]float64{0: 3}, map[int]float64{6: 4, 7: 9, 8: 11, 9: 7}},
	{"PointerIndex", map[int]float64{0: 3, 1: 1}, map[int]float64{6: 2, 7: 9, 8: 10}},
	{"RangeConstants", map[int]float64{1: 5}, map[int]float64{6: 1, 7: 0}},
	{"PointerRebind", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 3, 7: 6, 8: 7, 9: 3}},
	{"LoopPointers", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 4, 7: 7, 8: 4, 9: 7, 10: 33}},
	{"LoopValues", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 5, 7: 7, 8: 13, 9: 4, 10: 7}},
	{"LoopReturns", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 13, 7: 16}},
	{"LoopSort", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 4, 7: 1, 8: 1}},
	{"PointerSwap", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 4, 7: 7, 8: 5, 9: 3}},
	{"PointerCompare", map[int]float64{0: 1}, map[int]float64{6: 1, 7: 0, 8: 1, 9: 0}},
	{"LevelPointers", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 4, 7: 7, 8: 5, 9: 3}},
	{"PointerGrid", map[int]float64{0: 3, 1: 1}, map[int]float64{6: 4, 7: 5, 8: 8, 9: 2}},
	{"ElementFields", map[int]float64{0: 3, 1: 1}, map[int]float64{6: 4, 7: 5, 8: 7, 9: 9, 10: 2}},
	{"PointerResults", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 5, 7: 5, 8: 7, 9: 10}},
	{"EmptyAddress", map[int]float64{0: 3, 1: 1}, map[int]float64{6: 4, 7: 4, 8: 4, 9: 4}},
	{"LevelPointerFields", map[int]float64{0: 3, 1: 7}, map[int]float64{6: 4, 7: 6, 8: 8}},
	{"LoopEnds", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 4, 7: 7, 8: 5, 9: 6}},
	{"AssertionFails", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 4, 7: 1, 8: 6, 9: 2}},
	{"LevelPointerCopies", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 8, 7: 11, 8: 6, 9: 6, 10: 5}},
	{"SelfPointer", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 8, 7: 4, 8: 6}},
	{"LoopStorage", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 8, 7: 10}},
	{"LevelWholeValues", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 5, 7: 9, 8: 31, 9: 9}},
	{"PointerComparisons", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 50, 7: 6, 8: 3, 9: 2, 10: 12}},
	{"AssignmentOrder", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 7, 7: 5, 8: 8, 9: 16, 10: 221}},
	{"TypeSwitchNil", map[int]float64{0: 3}, map[int]float64{6: 2, 7: 4, 8: 1, 9: 2, 10: 1}},
	{"TypeSwitchCopies", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 4, 7: 6, 8: 3, 9: 5, 10: 3}},
	{"RangePointers", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 8, 7: 7, 8: 17}},
	{"PointerReads", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 6, 7: 5}},
	{"VariadicPointers", map[int]float64{0: 3, 1: 1}, map[int]float64{6: 15, 7: 5, 8: 15, 9: 16}},
	{"LoopVariables", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 7, 7: 5, 8: 6, 9: 17, 10: 4}},
	{"ContainerSearch", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 1, 7: 1, 8: -1, 9: 2}},
	{"ContainerPop", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 5, 7: 3, 8: 1, 9: 11, 10: 1}},
	{"ContainerViews", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 5, 7: 3, 8: 8, 9: 7, 10: 5}},
	{"EntityViewSwap", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 5, 7: 3, 8: 9}},
	{"EntityViewMethod", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 7, 7: 5, 8: 7, 9: 8}},
	{"EntityViewAssign", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 59, 7: 5, 8: 4, 9: 5}},
	{"EntityViewElement", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 1, 7: 5, 8: 5, 9: 3}},
	{"EntityViewItems", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 2, 7: 1, 8: 3, 9: 5}},
	{"EntityViewRange", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 4, 7: 7, 8: 9, 9: 9}},
	{"RangeVariables", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 3, 7: 6, 8: 9, 9: 1212434, 10: 36}},
	{"RangeTargets", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 573, 7: 351, 8: 6, 9: 5, 10: 3}},
	{"RangeFuncValues", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 33, 7: 3, 8: 357, 9: 0, 10: 3070}},
	{"RangeFuncNested", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 32, 7: -1, 8: 5287}},
	{"RangeFuncExits", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 42, 7: -1, 8: 60, 9: 1017, 10: 15047065}},
	{"GenericDivision", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 3, 7: 3.5, 8: -3, 9: 5, 10: 1.5}},
	{"UnsetTargets", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 4, 7: 5, 8: 5, 9: 7, 10: 8}},
	{"NamedResults", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 30, 7: 25, 8: 4, 9: 10, 10: 10}},
	{"OuterTargets", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 35, 7: 8, 8: 43, 9: 15, 10: 9}},
	{"OuterFunctions", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 1, 7: 16, 8: 35, 9: 13, 10: 58}},
	{"NilFunctions", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 10, 7: -1, 8: 13, 9: 9, 10: 5}},
	{"LoopFunctions", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 121, 7: 4, 8: 521744, 9: 45, 10: 524272}},
	{"CopiedFunctions", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 6, 7: 10, 8: 3, 9: 5}},
	{"DistinctFunctions", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 50, 7: 5213, 8: 257}},
	{"DeferredArguments", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 3, 7: 6, 8: 3, 9: 3, 10: 3}},
	{"VariadicFunctions", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 410, 8: 7, 9: 44, 10: 3}},
	{"ForwardedArguments", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 15, 7: 1, 8: 6}},
	{"AssignedContainers", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 55, 7: 5, 8: 5, 9: 3}},
	{"GenericElements", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 15, 7: 52}},
	{"ReusedParameters", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 50, 7: 3}},
	{"PointerArguments", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 3, 7: 3, 8: 3, 9: 5}},
	{"EmbeddedMethods", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 4178, 7: 9, 8: 4}},
	{"EmbeddedReceivers", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 3, 7: 5, 8: 35, 9: 352}},
	{"EmbeddedMixins", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 6, 7: 50, 8: 3}},
	{"EmbeddedMemory", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 3, 7: 5, 8: 52, 9: 4}},
	{"EmbeddedPromoted", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 35, 7: 2, 8: 3}},
	{"MixinValues", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 79, 7: 36, 8: 79, 9: 36, 10: 100}},
	{"EntityViewResults", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 3, 7: 15, 8: 3}},
	{"DefineOrder", map[int]float64{0: 3, 1: 5}, map[int]float64{6: 23, 7: 15, 8: 123, 9: 12}},
}

var allLevels = []optimize.Level{optimize.LevelMinimal, optimize.LevelFast, optimize.LevelStandard}

func sameJSFloat(got, want float64) bool {
	if math.IsNaN(got) && math.IsNaN(want) {
		return true
	}
	return math.Float64bits(got) == math.Float64bits(want)
}

func compileJSParity(t *testing.T, checks RuntimeChecks) (map[optimize.Level]*Artifacts, map[optimize.Level]map[string]int) {
	t.Helper()
	roots := map[optimize.Level]map[string]int{}
	artifacts := map[optimize.Level]*Artifacts{}
	for _, level := range allLevels {
		result, err := NewCompiler(Options{Optimization: level, RuntimeChecks: checks}, "./testdata/jsparity").Compile(mode.ModePlay)
		if err != nil {
			t.Fatal(err)
		}
		artifacts[level], roots[level] = result, map[string]int{}
		for _, archetype := range result.Play.Archetypes {
			roots[level][string(archetype.Name)] = archetype.UpdateSequential.Index
		}
	}
	return artifacts, roots
}

func TestJSParity(t *testing.T) {
	artifacts, roots := compileJSParity(t, RuntimeChecksNone)
	for _, test := range jsParityCases {
		for _, level := range allLevels {
			t.Run(test.archetype+"/"+level.String(), func(t *testing.T) {
				mem := make([]float64, 34)
				for slot := 6; slot <= 10; slot++ {
					mem[slot] = 999
				}
				for slot, value := range test.in {
					mem[slot] = value
				}
				result, err := simexec.Execute(artifacts[level].Play.Nodes, roots[level][test.archetype], simexec.Request{
					ROM: artifacts[level].ROM, Memory: map[int][]float64{2000: mem},
				})
				if err != nil {
					t.Fatal(err)
				}
				for slot, want := range test.want {
					if got := result.Memory[2000][slot]; !sameJSFloat(got, want) {
						t.Errorf("slot %d = %v (bits %#x), want %v (bits %#x)", slot, got, math.Float64bits(got), want, math.Float64bits(want))
					}
				}
			})
		}
	}
}

func TestJSParityNotifyChecks(t *testing.T) {
	artifacts, roots := compileJSParity(t, RuntimeChecksNotify)
	for _, level := range allLevels {
		t.Run("CheckedDivide/"+level.String(), func(t *testing.T) {
			mem := make([]float64, 16)
			mem[6] = 999
			result, err := simexec.Execute(artifacts[level].Play.Nodes, roots[level]["CheckedDivide"], simexec.Request{
				ROM: artifacts[level].ROM, Memory: map[int][]float64{2000: mem},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := result.Memory[2000][6]; !sameJSFloat(got, 0) || len(result.Effects) != 0 {
				t.Errorf("slot 6 = %v (bits %#x), effects = %v; want +0 with no effects", got, math.Float64bits(got), result.Effects)
			}
		})
		t.Run("CheckedHelper/in-bounds/"+level.String(), func(t *testing.T) {
			mem := make([]float64, 16)
			mem[6], mem[7] = 999, 999
			result, err := simexec.Execute(artifacts[level].Play.Nodes, roots[level]["CheckedHelper"], simexec.Request{
				ROM: artifacts[level].ROM, Memory: map[int][]float64{2000: mem},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !sameJSFloat(result.Memory[2000][6], 0) || !sameJSFloat(result.Memory[2000][7], 0) || len(result.Effects) != 0 {
				t.Errorf("slots 6,7 = %v,%v, effects = %v; want +0,+0 with no effects", result.Memory[2000][6], result.Memory[2000][7], result.Effects)
			}
		})
		t.Run("CheckedHelper/out-of-bounds/"+level.String(), func(t *testing.T) {
			mem := make([]float64, 16)
			mem[2] = 9
			mem[6], mem[7] = 999, 999
			result, err := simexec.Execute(artifacts[level].Play.Nodes, roots[level]["CheckedHelper"], simexec.Request{
				ROM: artifacts[level].ROM, Memory: map[int][]float64{2000: mem},
			})
			if err != nil {
				t.Fatal(err)
			}
			var hasLog, hasPause bool
			for _, effect := range result.Effects {
				hasLog = hasLog || effect.Function == resource.RuntimeFunctionDebugLog
				hasPause = hasPause || effect.Function == resource.RuntimeFunctionDebugPause
			}
			if !hasLog || !hasPause {
				t.Errorf("effects = %v; want DebugLog and DebugPause", result.Effects)
			}
		})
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

func TestSpawnData(t *testing.T) {
	for _, level := range allLevels {
		artifacts, err := NewCompiler(Options{Optimization: level}, "./testdata/spawndata").Compile(mode.ModePlay)
		if err != nil {
			t.Fatal(err)
		}
		for _, archetype := range artifacts.Play.Archetypes {
			if archetype.Name != "Spawner" {
				continue
			}
			result, err := simexec.Execute(artifacts.Play.Nodes, archetype.Preprocess.Index, simexec.Request{ROM: artifacts.ROM})
			if err != nil {
				t.Fatal(err)
			}
			// The memory fields of the base come first, as in the archetype's own layout.
			if want := []float64{1, 2, 3, 4, 5}; len(result.Effects) != 1 || !reflect.DeepEqual(result.Effects[0].Arguments[1:], want) {
				t.Errorf("%s: effects = %+v, want one Spawn with data %v", level, result.Effects, want)
			}
		}
	}
}
