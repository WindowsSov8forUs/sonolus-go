package sim

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"reflect"
	"sync"
	"testing"

	"github.com/WindowsSov8forUs/sonolus-core-go/core/resource"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/catalog"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/simexec"
)

type testEngineKey struct {
	optimization OptimizationLevel
	checks       RuntimeChecks
	pattern      string
}

var testEngines struct {
	sync.Mutex
	values map[testEngineKey]*Engine
}

func compileTestEngine(t testing.TB, options Options, pattern string) *Engine {
	t.Helper()
	key := testEngineKey{optimization: options.Optimization, checks: options.RuntimeChecks, pattern: pattern}
	testEngines.Lock()
	defer testEngines.Unlock()
	if engine := testEngines.values[key]; engine != nil {
		return engine
	}
	engine, err := Compile(options, pattern)
	if err != nil {
		t.Fatal(err)
	}
	if testEngines.values == nil {
		testEngines.values = map[testEngineKey]*Engine{}
	}
	testEngines.values[key] = engine
	return engine
}

func TestRuntimeCatalogIsClassified(t *testing.T) {
	seen := map[resource.RuntimeFunction]bool{}
	for _, function := range catalog.RuntimeFunctions {
		if seen[function] {
			t.Errorf("%s appears more than once in the generated RuntimeFunction inventory", function)
		}
		seen[function] = true
		if class := simexec.Classify(function); class == "" {
			t.Errorf("%s is unclassified", function)
		}
	}
}

func TestRuntimeSimulationArityContracts(t *testing.T) {
	machine := simexec.NewMachine()
	for _, function := range catalog.RuntimeFunctions {
		metadata, ok := catalog.LookupRuntimeSimulation(function)
		if !ok {
			continue
		}
		if metadata.SpecialShape {
			valid, invalid := specialShapeArities(metadata.Shape)
			for _, count := range valid {
				if _, _, err := machine.Builtin(function, make([]float64, count)...); err != nil {
					var executionErr *ExecutionError
					if errors.As(err, &executionErr) && executionErr.Kind == ExecutionErrorInvalidArity {
						t.Errorf("%s rejected shape-valid arity %d: %v", function, count, err)
					}
				}
			}
			for _, count := range invalid {
				_, _, err := machine.Builtin(function, make([]float64, count)...)
				var executionErr *ExecutionError
				if !errors.As(err, &executionErr) || executionErr.Kind != ExecutionErrorInvalidArity {
					t.Errorf("%s accepted shape-invalid arity %d: %v", function, count, err)
				}
			}
			continue
		}
		checkValid := func(count int) {
			if count < 0 {
				return
			}
			_, _, err := machine.Builtin(function, make([]float64, count)...)
			var executionErr *ExecutionError
			if errors.As(err, &executionErr) && executionErr.Kind == ExecutionErrorInvalidArity {
				t.Errorf("%s rejected catalog-valid arity %d: %v", function, count, err)
			}
		}
		checkInvalid := func(count int) {
			if count < 0 {
				return
			}
			_, _, err := machine.Builtin(function, make([]float64, count)...)
			var executionErr *ExecutionError
			if !errors.As(err, &executionErr) || executionErr.Kind != ExecutionErrorInvalidArity {
				t.Errorf("%s accepted catalog-invalid arity %d: %v", function, count, err)
			}
		}
		checkValid(metadata.Signature.MinArgs)
		if metadata.Signature.MaxArgs >= 0 {
			checkValid(metadata.Signature.MaxArgs)
		}
		if metadata.Signature.MinArgs > 0 {
			checkInvalid(metadata.Signature.MinArgs - 1)
		}
		if metadata.Signature.MaxArgs >= 0 {
			checkInvalid(metadata.Signature.MaxArgs + 1)
		}
	}
}

func specialShapeArities(shape string) (valid, invalid []int) {
	switch shape {
	case "variadic":
		return []int{0, 1, 4}, nil
	case "if":
		return []int{3}, []int{2, 4}
	case "switch":
		return []int{1, 3, 5}, []int{0, 2, 4}
	case "switch-default":
		return []int{2, 4, 6}, []int{0, 1, 3, 5}
	case "switch-integer", "jump-loop":
		return []int{1, 3}, []int{0}
	case "switch-integer-default":
		return []int{2, 4}, []int{0, 1}
	case "block":
		return []int{1}, []int{0, 2}
	case "binary-control":
		return []int{2}, []int{0, 1, 3}
	default:
		return nil, []int{0}
	}
}

func TestEveryBuiltinSimulationStrategyHasAnImplementation(t *testing.T) {
	for _, function := range catalog.RuntimeFunctions {
		metadata, ok := catalog.LookupRuntimeSimulation(function)
		if !ok || metadata.Strategy != "builtin" || metadata.Class == catalog.SimulationControl {
			continue
		}
		arguments := make([]float64, metadata.Signature.MinArgs)
		_, handled, _ := simexec.NewMachine().Builtin(function, arguments...)
		if !handled {
			t.Errorf("%s is registered as builtin but has no implementation", function)
		}
	}
}

func TestRuntimeSimulationArgumentContracts(t *testing.T) {
	validArguments := map[string]func(int) []float64{
		"": func(count int) []float64 { return make([]float64, count) },
		"memory": func(count int) []float64 {
			return make([]float64, count)
		},
		"pointed-memory": func(count int) []float64 {
			return make([]float64, count)
		},
		"shifted-memory": func(count int) []float64 {
			return make([]float64, count)
		},
		"copy": func(count int) []float64 {
			return make([]float64, count)
		},
		"stream": func(count int) []float64 {
			return make([]float64, count)
		},
		"integer-range": func(count int) []float64 {
			arguments := make([]float64, count)
			arguments[1] = 1
			return arguments
		},
	}
	invalidArguments := map[string]func(int) []float64{
		"memory": func(count int) []float64 {
			arguments := make([]float64, count)
			arguments[1] = -1
			return arguments
		},
		"pointed-memory": func(count int) []float64 {
			arguments := make([]float64, count)
			arguments[1] = -1
			return arguments
		},
		"shifted-memory": func(count int) []float64 {
			arguments := make([]float64, count)
			arguments[3] = 0.5
			return arguments
		},
		"copy": func(count int) []float64 {
			arguments := make([]float64, count)
			arguments[4] = -1
			return arguments
		},
		"stream": func(count int) []float64 {
			arguments := make([]float64, count)
			arguments[1] = math.Inf(1)
			return arguments
		},
		"integer-range": func(count int) []float64 {
			arguments := make([]float64, count)
			arguments[0] = 0.5
			return arguments
		},
	}
	for _, function := range catalog.RuntimeFunctions {
		metadata := catalog.RuntimeSimulations[function]
		makeValid, known := validArguments[metadata.Arguments]
		if !known {
			t.Errorf("%s has unknown argument contract %q", function, metadata.Arguments)
			continue
		}
		if metadata.SpecialShape {
			continue
		}
		arguments := makeValid(metadata.Signature.MinArgs)
		if _, _, err := simexec.NewMachine().Builtin(function, arguments...); err != nil && metadata.Arguments != "" {
			var executionErr *ExecutionError
			if errors.As(err, &executionErr) && executionErr.Kind == ExecutionErrorInvalidArgument {
				t.Errorf("%s rejected generated valid arguments %v: %v", function, arguments, err)
			}
		}
		makeInvalid, constrained := invalidArguments[metadata.Arguments]
		if !constrained {
			continue
		}
		arguments = makeInvalid(metadata.Signature.MinArgs)
		_, _, err := simexec.NewMachine().Builtin(function, arguments...)
		var executionErr *ExecutionError
		if !errors.As(err, &executionErr) || executionErr.Kind != ExecutionErrorInvalidArgument {
			t.Errorf("%s accepted invalid %s arguments %v: %v", function, metadata.Arguments, arguments, err)
		}
	}
}

func TestPinnedJavaScriptNativeResults(t *testing.T) {
	data, err := os.ReadFile("../testdata/backend/runtime_native_golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		SchemaVersion      int    `json:"schemaVersion"`
		JavaScriptCommit   string `json:"javascriptCommit"`
		NativeSourceSHA256 string `json:"nativeSourceSha256"`
		Cases              []struct {
			Function  resource.RuntimeFunction `json:"function"`
			Arguments []json.RawMessage        `json:"arguments"`
			Result    json.RawMessage          `json:"result"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &golden); err != nil {
		t.Fatal(err)
	}
	if golden.SchemaVersion != 2 || golden.JavaScriptCommit != "9840015f023fc677db9e6afc0c71e3173b9eb218" || len(golden.NativeSourceSHA256) != 64 {
		t.Fatalf("unexpected JS native golden provenance: schema=%d commit=%q source=%q", golden.SchemaVersion, golden.JavaScriptCommit, golden.NativeSourceSHA256)
	}
	for _, item := range golden.Cases {
		arguments := make([]float64, len(item.Arguments))
		for index, raw := range item.Arguments {
			arguments[index] = decodeJavaScriptNumber(t, raw)
		}
		expected := decodeJavaScriptNumber(t, item.Result)
		value, handled, err := simexec.NewMachine().Builtin(item.Function, arguments...)
		if err != nil || !handled {
			t.Errorf("%s%v: value=%v handled=%v err=%v", item.Function, arguments, value, handled, err)
			continue
		}
		if !equalJavaScriptNumber(value, expected) {
			t.Errorf("%s%v = %.17g, JS wants %.17g", item.Function, arguments, value, expected)
		}
	}
}

func decodeJavaScriptNumber(t *testing.T, raw json.RawMessage) float64 {
	t.Helper()
	var number float64
	if len(raw) != 0 && raw[0] != '"' {
		if err := json.Unmarshal(raw, &number); err != nil {
			t.Fatal(err)
		}
		return number
	}
	var special string
	if err := json.Unmarshal(raw, &special); err != nil {
		t.Fatal(err)
	}
	switch special {
	case "NaN":
		return math.NaN()
	case "+Inf":
		return math.Inf(1)
	case "-Inf":
		return math.Inf(-1)
	case "-0":
		return math.Copysign(0, -1)
	default:
		t.Fatalf("unknown JavaScript number %q", special)
		return 0
	}
}

func equalJavaScriptNumber(left, right float64) bool {
	if math.IsNaN(left) || math.IsNaN(right) {
		return math.IsNaN(left) && math.IsNaN(right)
	}
	if left == 0 || right == 0 || math.IsInf(left, 0) || math.IsInf(right, 0) {
		return left == right && math.Signbit(left) == math.Signbit(right)
	}
	tolerance := 1e-12 * max(1, math.Abs(right))
	return math.Abs(left-right) <= tolerance
}

func TestHandlerAndEffectSimulationContracts(t *testing.T) {
	for _, function := range catalog.RuntimeFunctions {
		metadata := catalog.RuntimeSimulations[function]
		if metadata.Class != catalog.SimulationHandler && metadata.Class != catalog.SimulationEffect {
			continue
		}
		nodes := make([]resource.EngineDataNode, metadata.Signature.MinArgs+1)
		arguments := make([]int, metadata.Signature.MinArgs)
		for index := range arguments {
			arguments[index] = index + 1
			nodes[index+1] = resource.EngineDataValueNode{Value: float64(index + 1)}
		}
		nodes[0] = resource.EngineDataFunctionNode{Func: function, Args: arguments}
		calls := 0
		result, err := simexec.Execute(nodes, 0, simexec.Request{Handler: func(got resource.RuntimeFunction, values []float64) (float64, error) {
			calls++
			if got != function || len(values) != metadata.Signature.MinArgs {
				t.Fatalf("%s handler call = %s%v", function, got, values)
			}
			return 37, nil
		}})
		if err != nil {
			t.Errorf("%s: %v", function, err)
			continue
		}
		if calls != 1 || result.Value != 37 {
			t.Errorf("%s handler result = value %v calls %d", function, result.Value, calls)
		}
		if metadata.Class == catalog.SimulationHandler && len(result.Effects) != 0 {
			t.Errorf("pure handler %s emitted effects: %+v", function, result.Effects)
		}
		if metadata.Class == catalog.SimulationEffect && (len(result.Effects) != 1 || result.Effects[0].Function != function) {
			t.Errorf("effect %s log = %+v", function, result.Effects)
		}
	}
}

func TestRandomSimulationIsDeterministicAndBounded(t *testing.T) {
	nodes := []resource.EngineDataNode{
		resource.EngineDataFunctionNode{Func: resource.RuntimeFunctionAdd, Args: []int{1, 2, 3, 4}},
		resource.EngineDataFunctionNode{Func: resource.RuntimeFunctionRandom, Args: []int{5, 6}},
		resource.EngineDataFunctionNode{Func: resource.RuntimeFunctionRandomInteger, Args: []int{5, 6}},
		resource.EngineDataFunctionNode{Func: resource.RuntimeFunctionRandom, Args: []int{5, 6}},
		resource.EngineDataFunctionNode{Func: resource.RuntimeFunctionRandomInteger, Args: []int{5, 6}},
		resource.EngineDataValueNode{Value: -2},
		resource.EngineDataValueNode{Value: 3},
	}
	run := func(seed int64) float64 {
		t.Helper()
		result, err := simexec.Execute(nodes, 0, simexec.Request{RandomSeed: seed})
		if err != nil {
			t.Fatal(err)
		}
		return result.Value
	}
	first, second, different := run(7), run(7), run(8)
	if first != second {
		t.Fatalf("same seed differs: %v vs %v", first, second)
	}
	if first == different {
		t.Fatalf("different seeds produced the same sequence: %v", first)
	}
	for functionIndex, function := range []resource.RuntimeFunction{resource.RuntimeFunctionRandom, resource.RuntimeFunctionRandomInteger} {
		result, err := simexec.Execute(nodes, functionIndex+1, simexec.Request{RandomSeed: 11})
		if err != nil {
			t.Fatal(err)
		}
		if result.Value < -2 || result.Value >= 3 || function == resource.RuntimeFunctionRandomInteger && result.Value != math.Trunc(result.Value) {
			t.Fatalf("%s returned out-of-range value %v", function, result.Value)
		}
	}
}

func TestEasingSimulationRelationships(t *testing.T) {
	machine := simexec.NewMachine()
	call := func(name string, value float64) float64 {
		t.Helper()
		result, handled, err := machine.Builtin(resource.RuntimeFunction(name), value)
		if err != nil || !handled {
			t.Fatalf("%s(%v): value=%v handled=%v err=%v", name, value, result, handled, err)
		}
		return result
	}
	for _, family := range []string{"Sine", "Quad", "Cubic", "Quart", "Quint", "Expo", "Circ", "Back", "Elastic"} {
		for _, direction := range []string{"In", "Out", "InOut", "OutIn"} {
			name := "Ease" + direction + family
			if start, end := call(name, 0), call(name, 1); math.Abs(start) > 1e-12 || math.Abs(end-1) > 1e-12 {
				t.Errorf("%s endpoints = (%v,%v), want (0,1)", name, start, end)
			}
		}
		for _, value := range []float64{0.125, 0.375, 0.625, 0.875} {
			in := call("EaseIn"+family, value)
			outMirror := 1 - call("EaseOut"+family, 1-value)
			if math.Abs(in-outMirror) > 1e-12 {
				t.Errorf("%s in/out duality at %v: %v vs %v", family, value, in, outMirror)
			}
		}
	}
}

func TestFinalEngineDataExecution(t *testing.T) {
	var reference Result
	for index, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/simulator")
		result, err := engine.Run(Request{
			Mode:       ModePlay,
			Archetype:  "Note",
			Callback:   "preprocess",
			RandomSeed: 7,
			Handler: func(resource.RuntimeFunction, []float64) (float64, error) {
				return 0, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Steps == 0 || result.Memory == nil {
			t.Fatalf("unexpected simulation result: %+v", result)
		}
		if index == 0 {
			reference = result
			continue
		}
		if !equalNumber(result.Value, reference.Value) || !equalMemory(result.Memory, reference.Memory) || !reflect.DeepEqual(result.Streams, reference.Streams) || !reflect.DeepEqual(result.Effects, reference.Effects) {
			t.Fatalf("optimization %d changed semantics:\nwant %+v\ngot  %+v", optimization, reference, result)
		}
	}
}

func TestFiniteVariantsAndContainersMatchAcrossOptimizations(t *testing.T) {
	for selector := 0; selector < 2; selector++ {
		temporary := make([]float64, 256)
		for index := range temporary {
			temporary[index] = float64(index + 17)
		}
		var reference Result
		for index, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
			engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/simulator")
			result, err := engine.Run(Request{
				Mode:      ModePlay,
				Archetype: "VariantNote",
				Callback:  "preprocess",
				Memory: map[int][]float64{
					4001:  {float64(selector)},
					10000: append([]float64(nil), temporary...),
				},
			})
			if err != nil {
				t.Fatalf("selector %d optimization %d: %v", selector, optimization, err)
			}
			if len(result.Memory[4000]) == 0 || result.Memory[4000][0] == 0 {
				t.Fatalf("optimization %d did not execute the variant callback: %+v", optimization, result)
			}
			if len(result.Memory[4000]) <= 2 {
				t.Fatalf("optimization %d omitted container result memory: %+v", optimization, result)
			}
			if got := result.Memory[4000][2]; got != 62 {
				t.Fatalf("optimization %d container helpers = %v, want 62", optimization, got)
			}
			wantContainerVariant := []float64{314, 482}[selector]
			if got := result.Memory[4000][3]; got != wantContainerVariant {
				t.Fatalf("optimization %d container variants = %v, want %v", optimization, got, wantContainerVariant)
			}
			wantNewPointer := []float64{1, 18}[selector]
			if got := result.Memory[4000][4]; got != wantNewPointer {
				t.Fatalf("optimization %d new/nil pointer = %v, want %v", optimization, got, wantNewPointer)
			}
			wantPointer := float64(16 + selector*4)
			if got := result.Memory[4000][1]; got != wantPointer {
				t.Fatalf("optimization %d pointer variants = %v, want %v", optimization, got, wantPointer)
			}
			wantPointerAggregate := []float64{1516, 1417}[selector]
			if got := result.Memory[4000][5]; got != wantPointerAggregate {
				t.Fatalf("optimization %d pointer aggregate = %v, want %v", optimization, got, wantPointerAggregate)
			}
			if len(result.Memory[4000]) <= 14 {
				t.Fatalf("optimization %d omitted aggregate flow result memory: %+v", optimization, result)
			}
			if got := result.Memory[4000][6]; got != 721 {
				t.Fatalf("optimization %d pointer aggregate flows = %v, want 721", optimization, got)
			}
			if got := result.Memory[4000][7]; got != 709 {
				t.Fatalf("optimization %d container aggregate = %v, want 709", optimization, got)
			}
			wantPointerAggregateArray := []float64{713, 1208}[selector]
			if got := result.Memory[4000][8]; got != wantPointerAggregateArray {
				t.Fatalf("optimization %d pointer aggregate array = %v, want %v", optimization, got, wantPointerAggregateArray)
			}
			if got := result.Memory[4000][9]; got != 77 {
				t.Fatalf("optimization %d new pointer aggregate = %v, want 77", optimization, got)
			}
			wantDynamicAggregateArray := []float64{433, 924}[selector]
			if got := result.Memory[4000][10]; got != wantDynamicAggregateArray {
				t.Fatalf("optimization %d dynamic aggregate array = %v, want %v", optimization, got, wantDynamicAggregateArray)
			}
			wantReboundAggregatePointer := []float64{703, 208}[selector]
			if got := result.Memory[4000][11]; got != wantReboundAggregatePointer {
				t.Fatalf("optimization %d rebound aggregate pointer = %v, want %v", optimization, got, wantReboundAggregatePointer)
			}
			wantAggregateInterface := []float64{903, 408}[selector]
			if got := result.Memory[4000][12]; got != wantAggregateInterface {
				t.Fatalf("optimization %d aggregate interface = %v, want %v", optimization, got, wantAggregateInterface)
			}
			wantNestedAggregatePointer := []float64{106, 502}[selector]
			if got := result.Memory[4000][13]; got != wantNestedAggregatePointer {
				t.Fatalf("optimization %d nested aggregate pointer = %v, want %v", optimization, got, wantNestedAggregatePointer)
			}
			wantMultiAggregatePointer := []float64{710, 908}[selector]
			if got := result.Memory[4000][14]; got != wantMultiAggregatePointer {
				t.Fatalf("optimization %d multi aggregate pointer = %v, want %v", optimization, got, wantMultiAggregatePointer)
			}
			if index == 0 {
				reference = result
				continue
			}
			if !equalNumber(result.Value, reference.Value) || !equalMemory(result.Memory, reference.Memory) || !reflect.DeepEqual(result.Streams, reference.Streams) || !reflect.DeepEqual(result.Effects, reference.Effects) {
				t.Fatalf("selector %d optimization %d changed semantics:\nwant %+v\ngot  %+v", selector, optimization, reference, result)
			}
		}
	}
}

func TestStaticLanguageExtensionsMatchAcrossOptimizations(t *testing.T) {
	for selector, expected := range []float64{16287, 16321} {
		var reference Result
		for index, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
			engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/simulator")
			result, err := engine.Run(Request{
				Mode: ModePlay, Archetype: "StaticLanguageNote", Callback: "preprocess",
				Memory: map[int][]float64{4001: {float64(selector)}},
			})
			if err != nil {
				t.Fatalf("selector %d optimization %d: %v", selector, optimization, err)
			}
			if got := result.Memory[4000][0]; got != expected {
				t.Fatalf("selector %d optimization %d method expressions = %v, want %v", selector, optimization, got, expected)
			}
			if index == 0 {
				reference = result
				continue
			}
			if !equalNumber(result.Value, reference.Value) || !equalMemory(result.Memory, reference.Memory) || !reflect.DeepEqual(result.Streams, reference.Streams) || !reflect.DeepEqual(result.Effects, reference.Effects) {
				t.Fatalf("selector %d optimization %d changed semantics:\nwant %+v\ngot  %+v", selector, optimization, reference, result)
			}
		}
	}
}

func TestPackageCallableArraysMatchAcrossOptimizations(t *testing.T) {
	for selector, expected := range []float64{11, 9} {
		for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
			engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/simulator")
			result, err := engine.Run(Request{
				Mode: ModePlay, Archetype: "PackageCallableArrayNote", Callback: "preprocess",
				Memory: map[int][]float64{4001: {float64(selector)}},
			})
			if err != nil {
				t.Fatalf("selector %d optimization %d: %v", selector, optimization, err)
			}
			if got := result.Memory[4000][0]; got != expected {
				t.Fatalf("selector %d optimization %d value = %v, want %v", selector, optimization, got, expected)
			}
		}
	}
}

func TestPackageStaticArraysMatchAcrossOptimizations(t *testing.T) {
	for selector, expected := range []float64{27, 33, 32} {
		for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
			engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/simulator")
			result, err := engine.Run(Request{
				Mode: ModePlay, Archetype: "PackageStaticArrayNote", Callback: "preprocess",
				Memory: map[int][]float64{4001: {float64(selector)}},
			})
			if err != nil {
				t.Fatalf("selector %d optimization %d: %v", selector, optimization, err)
			}
			if got := result.Memory[4000][0]; got != expected {
				t.Fatalf("selector %d optimization %d value = %v, want %v", selector, optimization, got, expected)
			}
		}
	}
}

func TestRangeOperationsMatchAcrossOptimizations(t *testing.T) {
	for _, input := range []float64{2, 9} {
		for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
			engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/simulator")
			result, err := engine.Run(Request{
				Mode: ModePlay, Archetype: "RangeNote", Callback: "preprocess",
				Memory: map[int][]float64{4001: {input}},
			})
			if err != nil {
				t.Fatalf("input %v optimization %d: %v", input, optimization, err)
			}
			wantContains := 0.0
			wantClamp := 6.0
			if input == 2 {
				wantContains = 1
				wantClamp = 2
			}
			want := []float64{8, 0, wantContains, 1, 2, 0, 0.5, wantClamp, 42, 0.375, 0, 0.15625, 0.103515625, 1, 0, 0.5, 2.5, 1, 0}
			if got := result.Memory[4000]; !reflect.DeepEqual(got, want) {
				t.Fatalf("input %v optimization %d range values = %v, want %v", input, optimization, got, want)
			}
		}
	}
}

func TestProjectiveGeometryMatchesAcrossOptimizations(t *testing.T) {
	want := []float64{
		2.0 / 3.0, 5.0 / 6.0,
		2, 4,
		7, 4, -3, -2,
		2, 4, 2, 0, 0, 0, 0, 4,
		1.0 / 3.0,
	}
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/simulator")
		result, err := engine.Run(Request{Mode: ModePlay, Archetype: "GeometryNote", Callback: "preprocess"})
		if err != nil {
			t.Fatalf("optimization %d: %v", optimization, err)
		}
		got := result.Memory[4000]
		if len(got) != len(want) {
			t.Fatalf("optimization %d geometry slots = %v, want %v", optimization, got, want)
		}
		for index := range want {
			if math.Abs(got[index]-want[index]) > 1e-9 {
				t.Fatalf("optimization %d geometry slot %d = %v, want %v", optimization, index, got[index], want[index])
			}
		}
	}
}

func TestTypedLevelGlobalsMatchAcrossOptimizations(t *testing.T) {
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/levelglobals")
		preprocessed, err := engine.Run(Request{Mode: ModePlay, Archetype: "GlobalNote", Callback: "preprocess"})
		if err != nil {
			t.Fatalf("optimization %d preprocess: %v", optimization, err)
		}
		if got := preprocessed.Memory[2001]; len(got) < 5 || got[0] != 2 || got[3] != 3 || got[4] != 4 {
			t.Fatalf("optimization %d LevelData = %v", optimization, got)
		}
		for dynamicIndex := 0; dynamicIndex < 2; dynamicIndex++ {
			memoryInput := map[int][]float64{}
			for block, values := range preprocessed.Memory {
				memoryInput[block] = append([]float64(nil), values...)
			}
			memoryInput[1001] = []float64{float64(dynamicIndex)}
			sequential, runErr := engine.Run(Request{
				Mode: ModePlay, Archetype: "GlobalNote", Callback: "updateSequential",
				Memory: memoryInput,
			})
			if runErr != nil {
				t.Fatalf("optimization %d index %d updateSequential: %v", optimization, dynamicIndex, runErr)
			}
			memory := sequential.Memory[2000]
			setOffset := 9 + dynamicIndex*3
			groupOffset := 15 + dynamicIndex*3
			if len(memory) < 25 || memory[0] != 1 || memory[1] != 1 || memory[5] != 1 || memory[6] != 1 || memory[setOffset] != 1 || memory[setOffset+1] != 1 || memory[groupOffset] != 1 || memory[groupOffset+1] != 1 || memory[21] != 1 || memory[22] != 1 || memory[23] != 3 || memory[24] != 4 {
				t.Fatalf("optimization %d index %d LevelMemory = %v", optimization, dynamicIndex, memory)
			}
		}
	}
}

func TestPersistentLevelGlobalPointersAndInterfacesMatchAcrossOptimizations(t *testing.T) {
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/persistentglobals")
		preprocessed, err := engine.Run(Request{Mode: ModePlay, Archetype: "PersistentNote", Callback: "preprocess"})
		if err != nil {
			t.Fatalf("optimization %d preprocess: %v", optimization, err)
		}
		sequential, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "PersistentNote", Callback: "updateSequential",
			Memory: preprocessed.Memory,
		})
		if err != nil {
			t.Fatalf("optimization %d updateSequential: %v", optimization, err)
		}
		memory := sequential.Memory[2000]
		want := []float64{4, 1, 0, 2, 1, 4, 4, 2, 2, 8, 12}
		if len(memory) < len(want) {
			t.Fatalf("optimization %d LevelMemory = %v", optimization, memory)
		}
		for index, value := range want {
			if memory[index] != value {
				t.Fatalf("optimization %d LevelMemory[%d] = %v, want %v; memory = %v", optimization, index, memory[index], value, memory)
			}
		}
		interfacePreprocessed, err := engine.Run(Request{Mode: ModePlay, Archetype: "PersistentInterfaceCarrier", Callback: "preprocess"})
		if err != nil {
			t.Fatalf("optimization %d interface preprocess: %v", optimization, err)
		}
		if memory := interfacePreprocessed.Memory[2000]; len(memory) <= 10 || memory[10] != 11 {
			t.Fatalf("optimization %d interface preprocess result = %v", optimization, memory)
		}
		interfaceMemory := map[int][]float64{}
		for block, values := range interfacePreprocessed.Memory {
			interfaceMemory[block] = append([]float64(nil), values...)
		}
		interfaceMemory[4102] = append([]float64(nil), interfacePreprocessed.Memory[4002]...)
		interfaceSequential, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "PersistentInterfaceCarrier", Callback: "updateSequential",
			Memory: interfaceMemory,
		})
		if err != nil {
			t.Fatalf("optimization %d interface updateSequential: %v", optimization, err)
		}
		if memory := interfaceSequential.Memory[2000]; len(memory) <= 10 || memory[10] != 27 {
			var result float64
			if len(memory) > 10 {
				result = memory[10]
			}
			t.Fatalf("optimization %d interface updateSequential result = %v; current=%v referenced=%v", optimization, result, interfacePreprocessed.Memory[4002], interfaceSequential.Memory[4102])
		}
		if shared := interfaceSequential.Memory[4102]; len(shared) < 2 || shared[0] != 0 || shared[1] != 0 {
			t.Fatalf("optimization %d entity shared interface was not cleared: %v", optimization, shared)
		}
		entityPreprocessed, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "PersistentEntityInterfaceCarrier", Callback: "preprocess",
			Memory: map[int][]float64{4002: {1, -1, 2, 0, 0}, 4102: {1, -1, 2, 0, 0}},
		})
		if err != nil {
			t.Fatalf("optimization %d entity interface preprocess: %v", optimization, err)
		}
		if memory := entityPreprocessed.Memory[2000]; len(memory) <= 10 || memory[10] != 31 {
			t.Fatalf("optimization %d nullable interface result = %v", optimization, memory)
		}
		entityNonNullResult, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "PersistentEntityInterfaceCarrier", Callback: "preprocess",
			Memory: map[int][]float64{4002: {1, 1, 2, 0, 0}, 4102: {1, 1, 2, 0, 0}},
		})
		if err != nil {
			t.Fatalf("optimization %d non-null interface result preprocess: %v", optimization, err)
		}
		if memory := entityNonNullResult.Memory[2000]; len(memory) <= 10 || memory[10] != 63 {
			t.Fatalf("optimization %d non-null interface result = %v", optimization, memory)
		}
		if shared := entityNonNullResult.Memory[4002]; len(shared) < 5 || shared[3] != 0 || shared[4] != 0 {
			t.Fatalf("optimization %d non-null interface preprocess did not run to completion: %v", optimization, shared)
		}
		entitySequential, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "PersistentEntityInterfaceCarrier", Callback: "updateSequential",
			Memory: entityPreprocessed.Memory,
		})
		if err != nil {
			t.Fatalf("optimization %d entity interface updateSequential: %v", optimization, err)
		}
		if memory := entitySequential.Memory[2000]; len(memory) <= 10 || memory[10] != 67 {
			t.Fatalf("optimization %d entity interface result = %v", optimization, memory)
		}
		if target := entitySequential.Memory[4102]; len(target) <= 32 || target[32] != 35 {
			t.Fatalf("optimization %d entity interface target = %v", optimization, target)
		}
		if shared := entitySequential.Memory[4002]; len(shared) < 5 || shared[3] != 0 || shared[4] != 0 {
			t.Fatalf("optimization %d entity interfaces were not cleared: %v", optimization, shared)
		}
		if target := entitySequential.Memory[4102]; len(target) <= 65 || target[64] != 0 || target[65] != 0 {
			t.Fatalf("optimization %d target entity interface was not cleared: %v", optimization, target)
		}
		int64Result, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "RuntimeInt64Carrier", Callback: "preprocess",
			Memory: map[int][]float64{4002: {1<<31 - 1}},
		})
		if err != nil {
			t.Fatalf("optimization %d runtime int64 conversion: %v", optimization, err)
		}
		if memory := int64Result.Memory[2000]; len(memory) <= 10 || memory[10] != -1<<31+1999 {
			t.Fatalf("optimization %d runtime int32 wrap result = %v", optimization, memory)
		}
		for _, test := range []struct {
			enabled float64
			want    float64
		}{{enabled: 0, want: -1}, {enabled: 1, want: 42}} {
			shared := []float64{test.enabled, 41}
			nullableResult, runErr := engine.Run(Request{
				Mode: ModePlay, Archetype: "NullableEntityCarrier", Callback: "preprocess",
				Memory: map[int][]float64{4002: append([]float64(nil), shared...), 4102: append([]float64(nil), shared...)},
			})
			if runErr != nil {
				t.Fatalf("optimization %d nullable entity view enabled %v: %v", optimization, test.enabled, runErr)
			}
			if memory := nullableResult.Memory[2000]; len(memory) <= 10 || memory[10] != test.want {
				t.Fatalf("optimization %d nullable entity view enabled %v result = %v, want %v", optimization, test.enabled, memory, test.want)
			}
			if test.enabled != 0 {
				if referenced := nullableResult.Memory[4102]; len(referenced) < 2 || referenced[1] != 42 {
					t.Fatalf("optimization %d nullable entity view write = %v", optimization, referenced)
				}
			}
		}
	}
}

func TestPackageGlobalInitializationLifecycleMatchesAcrossOptimizations(t *testing.T) {
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/persistentglobals")
		written, err := engine.Run(Request{Mode: ModePlay, Archetype: "PersistentLifecycleWriter", Callback: "preprocess"})
		if err != nil {
			t.Fatalf("optimization %d writer preprocess: %v", optimization, err)
		}
		observed, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "PersistentLifecycleReader", Callback: "preprocess",
			Memory: written.Memory,
		})
		if err != nil {
			t.Fatalf("optimization %d reader preprocess: %v", optimization, err)
		}
		if memory := observed.Memory[2000]; len(memory) <= 10 || memory[10] != 24 {
			t.Fatalf("optimization %d repeated preprocess reset package target: %v", optimization, memory)
		}

		initialized, err := engine.Run(Request{Mode: ModePlay, Archetype: "PersistentUpdateOnly", Callback: "preprocess"})
		if err != nil {
			t.Fatalf("optimization %d synthetic preprocess: %v", optimization, err)
		}
		updated, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "PersistentUpdateOnly", Callback: "updateSequential",
			Memory: initialized.Memory,
		})
		if err != nil {
			t.Fatalf("optimization %d update-only callback: %v", optimization, err)
		}
		if memory := updated.Memory[2000]; len(memory) <= 10 || memory[10] != 13 {
			t.Fatalf("optimization %d synthetic preprocess did not initialize package target: %v", optimization, memory)
		}
	}
}

func TestPackageGlobalInitializationLifecycleAcrossModes(t *testing.T) {
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/packageglobals")
		for _, currentMode := range []Mode{ModePlay, ModeWatch, ModePreview} {
			written, err := engine.Run(Request{Mode: currentMode, Archetype: "Writer", Callback: "preprocess"})
			if err != nil {
				t.Fatalf("optimization %d %s writer: %v", optimization, currentMode, err)
			}
			observed, err := engine.Run(Request{
				Mode: currentMode, Archetype: "Reader", Callback: "preprocess",
				Memory: written.Memory,
			})
			if err != nil {
				t.Fatalf("optimization %d %s reader: %v", optimization, currentMode, err)
			}
			if memory := observed.Memory[2000]; len(memory) == 0 || memory[0] != 24 {
				t.Fatalf("optimization %d %s package lifecycle = %v", optimization, currentMode, memory)
			}
		}
		for _, currentMode := range []Mode{ModePlay, ModeWatch} {
			initialized, err := engine.Run(Request{Mode: currentMode, Archetype: "UpdateOnly", Callback: "preprocess"})
			if err != nil {
				t.Fatalf("optimization %d %s synthetic preprocess: %v", optimization, currentMode, err)
			}
			updated, err := engine.Run(Request{
				Mode: currentMode, Archetype: "UpdateOnly", Callback: "updateSequential",
				Memory: initialized.Memory,
			})
			if err != nil {
				t.Fatalf("optimization %d %s update-only: %v", optimization, currentMode, err)
			}
			if memory := updated.Memory[2000]; len(memory) == 0 || memory[0] != 13 {
				t.Fatalf("optimization %d %s update-only package value = %v", optimization, currentMode, memory)
			}
		}
		tutorialPreprocess, err := engine.Run(Request{Mode: ModeTutorial, Callback: "preprocess"})
		if err != nil {
			t.Fatalf("optimization %d tutorial synthetic preprocess: %v", optimization, err)
		}
		tutorialNavigate, err := engine.Run(Request{
			Mode: ModeTutorial, Callback: "navigate", Memory: tutorialPreprocess.Memory,
		})
		if err != nil {
			t.Fatalf("optimization %d tutorial navigate: %v", optimization, err)
		}
		if memory := tutorialNavigate.Memory[2000]; len(memory) == 0 || memory[0] != 7 {
			t.Fatalf("optimization %d tutorial package value = %v", optimization, memory)
		}
	}
}

func TestZeroPackageGlobalUsesRuntimeZeroState(t *testing.T) {
	engine := compileTestEngine(t, Options{Optimization: OptimizationStandard}, "../testdata/zeropackageglobals")
	first, err := engine.Run(Request{Mode: ModePlay, Archetype: "ZeroNote", Callback: "updateSequential"})
	if err != nil {
		t.Fatal(err)
	}
	if memory := first.Memory[2000]; len(memory) == 0 || memory[0] != 1 {
		t.Fatalf("first zero package update = %v", memory)
	}
	second, err := engine.Run(Request{
		Mode: ModePlay, Archetype: "ZeroNote", Callback: "updateSequential",
		Memory: first.Memory,
	})
	if err != nil {
		t.Fatal(err)
	}
	if memory := second.Memory[2000]; len(memory) == 0 || memory[0] != 2 {
		t.Fatalf("second zero package update = %v", memory)
	}
	watch, err := engine.Run(Request{Mode: ModeWatch, Callback: "updateSpawn"})
	if err != nil {
		t.Fatal(err)
	}
	if watch.Value != 0 {
		t.Fatalf("zero package UpdateSpawn return = %v", watch.Value)
	}
}

func TestTouchIteratorMatchesAcrossOptimizations(t *testing.T) {
	touches := make([]float64, 30)
	touches[0], touches[13] = 2, 5
	touches[15], touches[28] = 3, 7
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/simulator")
		result, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "TouchIteratorNote", Callback: "touch",
			Memory: map[int][]float64{1001: {0, 0, 0, 2}, 1002: touches},
		})
		if err != nil {
			t.Fatalf("optimization %d: %v", optimization, err)
		}
		if got := result.Memory[4000][0]; got != 18 {
			t.Fatalf("optimization %d touch iterator sum = %v, want 18", optimization, got)
		}
	}
}

func TestEntityRefRuntimeKeyMatchesAcrossOptimizations(t *testing.T) {
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/simulator")
		ids := map[string]int{}
		for id, archetype := range engine.artifacts.Play.Archetypes {
			ids[string(archetype.Name)] = id
		}
		for _, test := range []struct {
			target string
			want   float64
		}{{"EntityKeyTarget", 34}, {"EntityKeyDefault", 10}} {
			entityInfo := make([]float64, 9)
			entityInfo[7] = float64(ids[test.target])
			result, runErr := engine.Run(Request{
				Mode: ModePlay, Archetype: "EntityKeyNote", Callback: "preprocess",
				Memory: map[int][]float64{4001: {2}, 4103: entityInfo},
			})
			if runErr != nil {
				t.Fatalf("optimization %d target %s: %v", optimization, test.target, runErr)
			}
			if got := result.Memory[4000][0]; got != test.want {
				t.Fatalf("optimization %d target %s key sum = %v, want %v", optimization, test.target, got, test.want)
			}
		}
	}
}

func TestNilPointerDereferenceTerminatesAtEveryCheckLevel(t *testing.T) {
	for _, checks := range []RuntimeChecks{RuntimeChecksNone, RuntimeChecksTerminate, RuntimeChecksNotify} {
		engine := compileTestEngine(t, Options{Optimization: OptimizationStandard, RuntimeChecks: checks}, "../testdata/simulator")
		valid, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "NilPointerNote", Callback: "preprocess",
			Memory: map[int][]float64{4001: {0}},
		})
		if err != nil {
			t.Fatalf("checks %d valid pointer comparison: %v", checks, err)
		}
		if got := valid.Memory[4000][0]; got != 1 {
			t.Fatalf("checks %d nil comparison = %v, want 1", checks, got)
		}
		terminated, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "NilPointerNote", Callback: "preprocess",
			Memory: map[int][]float64{4001: {1}},
		})
		if err != nil {
			t.Fatalf("checks %d nil dereference: %v", checks, err)
		}
		if len(terminated.Memory[4000]) != 0 && terminated.Memory[4000][0] != 0 {
			t.Fatalf("checks %d continued after nil dereference: %+v", checks, terminated)
		}
		if checks == RuntimeChecksNotify {
			if len(terminated.Effects) != 2 || terminated.Effects[0].Function != resource.RuntimeFunctionDebugLog || terminated.Effects[1].Function != resource.RuntimeFunctionDebugPause {
				t.Fatalf("notify nil dereference effects = %+v", terminated.Effects)
			}
		} else if len(terminated.Effects) != 0 {
			t.Fatalf("checks %d nil dereference effects = %+v", checks, terminated.Effects)
		}
	}
}

func TestNilCallableTerminatesAtEveryCheckLevel(t *testing.T) {
	for _, checks := range []RuntimeChecks{RuntimeChecksNone, RuntimeChecksTerminate, RuntimeChecksNotify} {
		engine := compileTestEngine(t, Options{Optimization: OptimizationStandard, RuntimeChecks: checks}, "../testdata/simulator")
		valid, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "NilCallableNote", Callback: "preprocess",
			Memory: map[int][]float64{4001: {0}},
		})
		if err != nil {
			t.Fatalf("checks %d valid callable: %v", checks, err)
		}
		if got := valid.Memory[4000][0]; got != 8 {
			t.Fatalf("checks %d valid callable = %v, want 8", checks, got)
		}
		terminated, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "NilCallableNote", Callback: "preprocess",
			Memory: map[int][]float64{4001: {1}},
		})
		if err != nil {
			t.Fatalf("checks %d nil callable: %v", checks, err)
		}
		got := 0.0
		if values := terminated.Memory[4000]; len(values) != 0 {
			got = values[0]
		}
		if got != 0 {
			t.Fatalf("checks %d nil callable wrote %v", checks, got)
		}
		if checks == RuntimeChecksNotify && len(terminated.Effects) == 0 {
			t.Fatalf("checks %d nil callable emitted no diagnostic", checks)
		}
	}
}

func TestUnsetContainerTerminatesAtEveryCheckLevel(t *testing.T) {
	for _, checks := range []RuntimeChecks{RuntimeChecksNone, RuntimeChecksTerminate, RuntimeChecksNotify} {
		engine := compileTestEngine(t, Options{Optimization: OptimizationStandard, RuntimeChecks: checks}, "../testdata/simulator")
		valid, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "UnsetContainerNote", Callback: "preprocess",
			Memory: map[int][]float64{4001: {0}},
		})
		if err != nil {
			t.Fatalf("checks %d valid container: %v", checks, err)
		}
		if got := valid.Memory[4000][0]; got != 8 {
			t.Fatalf("checks %d valid container = %v, want 8", checks, got)
		}
		terminated, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "UnsetContainerNote", Callback: "preprocess",
			Memory: map[int][]float64{4001: {1}},
		})
		if err != nil {
			t.Fatalf("checks %d unset container: %v", checks, err)
		}
		got := 0.0
		if values := terminated.Memory[4000]; len(values) != 0 {
			got = values[0]
		}
		if got != 0 {
			t.Fatalf("checks %d unset container wrote %v", checks, got)
		}
		if checks == RuntimeChecksNotify && len(terminated.Effects) == 0 {
			t.Fatalf("checks %d unset container emitted no diagnostic", checks)
		}
	}
}

func TestDiagnosticControlHelpersMatchRuntimeCheckLevels(t *testing.T) {
	for _, checks := range []RuntimeChecks{RuntimeChecksNone, RuntimeChecksTerminate, RuntimeChecksNotify} {
		engine := compileTestEngine(t, Options{Optimization: OptimizationStandard, RuntimeChecks: checks}, "../testdata/simulator")
		for selector := 0; selector < 3; selector++ {
			result, runErr := engine.Run(Request{
				Mode: ModePlay, Archetype: "DiagnosticControlNote", Callback: "preprocess",
				Memory: map[int][]float64{4001: {float64(selector)}},
			})
			if runErr != nil {
				t.Fatalf("checks %d selector %d: %v", checks, selector, runErr)
			}
			if selector == 0 {
				if got := result.Memory[4000][0]; got != 1 {
					t.Fatalf("checks %d notify continuation = %v, want 1", checks, got)
				}
			} else if len(result.Memory[4000]) != 0 && result.Memory[4000][0] != 0 {
				t.Fatalf("checks %d selector %d continued after termination: %+v", checks, selector, result)
			}
			wantEffects := 0
			if checks == RuntimeChecksNotify {
				wantEffects = 2
				if selector != 0 {
					wantEffects = 4
				}
			}
			if len(result.Effects) != wantEffects {
				t.Fatalf("checks %d selector %d effects=%+v, want %d", checks, selector, result.Effects, wantEffects)
			}
		}
	}
}

func TestIntegerZeroDivisionTerminatesAtEveryCheckLevel(t *testing.T) {
	for _, checks := range []RuntimeChecks{RuntimeChecksNone, RuntimeChecksTerminate, RuntimeChecksNotify} {
		engine := compileTestEngine(t, Options{Optimization: OptimizationStandard, RuntimeChecks: checks}, "../testdata/simulator")
		for operation := 0; operation < 4; operation++ {
			result, err := engine.Run(Request{
				Mode:      ModePlay,
				Archetype: "ArithmeticNote",
				Callback:  "preprocess",
				Memory:    map[int][]float64{4001: {0, float64(operation)}},
			})
			if err != nil {
				t.Fatalf("checks %d operation %d: %v", checks, operation, err)
			}
			if values := result.Memory[4000]; len(values) != 0 && values[0] != 0 {
				t.Fatalf("checks %d operation %d continued after integer zero division: memory=%v", checks, operation, values)
			}
			var logs, pauses int
			for _, effect := range result.Effects {
				switch effect.Function {
				case resource.RuntimeFunctionDebugLog:
					logs++
				case resource.RuntimeFunctionDebugPause:
					pauses++
				}
			}
			if checks == RuntimeChecksNotify {
				if logs != 2 || pauses != 1 {
					t.Fatalf("notify operation %d effects = %+v, want divisor log + diagnostic log + pause", operation, result.Effects)
				}
			} else if logs != 1 || pauses != 0 {
				t.Fatalf("checks %d operation %d effects = %+v, want only divisor evaluation log", checks, operation, result.Effects)
			}
		}
	}
}

func TestDynamicRandIntnBoundTerminatesAtEveryCheckLevel(t *testing.T) {
	for _, checks := range []RuntimeChecks{RuntimeChecksNone, RuntimeChecksTerminate, RuntimeChecksNotify} {
		engine := compileTestEngine(t, Options{Optimization: OptimizationStandard, RuntimeChecks: checks}, "../testdata/simulator")
		result, err := engine.Run(Request{
			Mode:      ModePlay,
			Archetype: "RandomBoundNote",
			Callback:  "preprocess",
			Memory:    map[int][]float64{4000: {0, 0}},
		})
		if err != nil {
			t.Fatalf("checks %d: %v", checks, err)
		}
		if values := result.Memory[4000]; len(values) != 0 && values[0] != 0 {
			t.Fatalf("checks %d continued after invalid rand.Intn bound: memory=%v", checks, values)
		}
		wantEffects := 0
		if checks == RuntimeChecksNotify {
			wantEffects = 2
		}
		if len(result.Effects) != wantEffects {
			t.Fatalf("checks %d effects=%+v, want %d", checks, result.Effects, wantEffects)
		}
		result, err = engine.Run(Request{
			Mode:       ModePlay,
			Archetype:  "RandomBoundNote",
			Callback:   "preprocess",
			Memory:     map[int][]float64{4000: {0, 3}},
			RandomSeed: 7,
		})
		if err != nil {
			t.Fatalf("checks %d positive bound: %v", checks, err)
		}
		if got := result.Memory[4000][0]; got < 0 || got >= 3 || got != math.Trunc(got) {
			t.Fatalf("checks %d rand.Intn(3) = %v", checks, got)
		}
		if len(result.Effects) != 1 || result.Effects[0].Function != resource.RuntimeFunctionDebugLog {
			t.Fatalf("checks %d positive bound effects=%+v", checks, result.Effects)
		}
	}
}

func TestGoMathAndSonolusNumberSemanticsStayDistinct(t *testing.T) {
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/simulator")
		for _, test := range []struct {
			operation float64
			input     float64
			want      float64
		}{{4, 1, -2}, {5, 1, 1}, {6, 1, -2}, {7, 1, -1}, {8, 6.25, 2.5}, {8, 2, math.Sqrt2}} {
			result, err := engine.Run(Request{
				Mode:      ModePlay,
				Archetype: "ArithmeticNote",
				Callback:  "preprocess",
				Memory:    map[int][]float64{4001: {test.input, test.operation}},
			})
			if err != nil {
				t.Fatalf("optimization %d operation %v: %v", optimization, test.operation, err)
			}
			if got := result.Memory[4000][0]; got != test.want {
				t.Fatalf("optimization %d operation %v = %v, want %v", optimization, test.operation, got, test.want)
			}
		}
	}
}

func TestEntityLifeAndScoreFacadesUseEntityBlocks(t *testing.T) {
	// Entity Score / Entity Life and their arrays are 4006/4007/4106/4107 in
	// play and 4005/4006/4105/4106 in watch.
	for _, test := range []struct {
		mode                               Mode
		score, life, scoreArray, lifeArray int
	}{{ModePlay, 4006, 4007, 4106, 4107}, {ModeWatch, 4005, 4006, 4105, 4106}} {
		for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
			engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/entitylife")
			result, err := engine.Run(Request{
				Mode: test.mode, Archetype: "LifeNote", Callback: "preprocess",
				Memory: map[int][]float64{
					4000: {0}, test.score: {0}, test.life: {0, 0, 0, 0},
					test.scoreArray: make([]float64, 3), test.lifeArray: make([]float64, 12),
				},
			})
			if err != nil {
				t.Fatalf("%s optimization %d: %v", test.mode, optimization, err)
			}
			life, lifeArray := result.Memory[test.life], result.Memory[test.lifeArray]
			if life[0] != 1 || life[1] != 2 || life[2] != 3 || life[3] != -20 || result.Memory[test.score][0] != 1.5 {
				t.Fatalf("%s optimization %d: entity life %v score %v", test.mode, optimization, life, result.Memory[test.score])
			}
			if lifeArray[8] != 0 || lifeArray[11] != -7 || result.Memory[test.scoreArray][1] != 0.5 {
				t.Fatalf("%s optimization %d: life array %v score array %v", test.mode, optimization, lifeArray, result.Memory[test.scoreArray])
			}
			if got := result.Memory[4000][0]; got != -25 {
				t.Fatalf("%s optimization %d: read-back %v, want -25", test.mode, optimization, got)
			}
		}
	}
}

func TestConsecutiveScoreAndLifeUseJudgmentSlots(t *testing.T) {
	// Level Score (2004) and Level Life (2005) lay out the consecutive groups
	// as Perfect, Great, Good; JudgmentPerfect is 1.
	wantScore := []float64{0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	wantLife := []float64{10, 11, 12, 13, 14, 15, 1000, 1000}
	for _, mode := range []Mode{ModePlay, ModeWatch} {
		for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
			engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/levelscore")
			for judgment, want := range map[float64]float64{1: 3 + 11, 2: 6 + 13, 3: 9 + 15} {
				result, err := engine.Run(Request{
					Mode: mode, Archetype: "Initialization", Callback: "preprocess",
					Memory: map[int][]float64{
						4000: {judgment, 0}, 2004: make([]float64, 12),
						2005: {0, 0, 0, 0, 0, 0, 1000, 1000},
					},
				})
				if err != nil {
					t.Fatalf("%s optimization %d: %v", mode, optimization, err)
				}
				if got := result.Memory[2004]; !reflect.DeepEqual(got, wantScore) {
					t.Fatalf("%s optimization %d: level score %v, want %v", mode, optimization, got, wantScore)
				}
				if got := result.Memory[2005]; !reflect.DeepEqual(got, wantLife) {
					t.Fatalf("%s optimization %d: level life %v, want %v", mode, optimization, got, wantLife)
				}
				if got := result.Memory[4000][1]; got != want {
					t.Fatalf("%s optimization %d judgment %v: read-back %v, want %v", mode, optimization, judgment, got, want)
				}
			}
		}
	}
}

func TestConstantTablesUseEngineROM(t *testing.T) {
	// Binary32-exact tables are read from EngineRom after the NaN/+Inf/-Inf
	// prefix and the user ROM {9, 8}, each table once across modes, ordered by
	// contents; the 0.1 table is not exact in binary32 and stays out of ROM.
	exact, pairs, inexact := []float64{0.5, -3, 2.25, 7}, [][2]float64{{1, 2}, {5, -1}, {0.25, 8}}, []float64{0.1, 0.7, 0.3}
	watchOnly := []float64{6, 1, 4}
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/romtables")
		rom := make([]float64, len(engine.artifacts.ROM)/4)
		for i := range rom {
			rom[i] = float64(math.Float32frombits(binary.LittleEndian.Uint32(engine.artifacts.ROM[4*i:])))
		}
		if len(rom) != 3+2+4+6+3 || rom[3] != 9 || rom[4] != 8 {
			t.Fatalf("optimization %d: ROM %v", optimization, rom)
		}
		for _, value := range rom {
			if value == 0.1 || value == float64(float32(0.1)) {
				t.Fatalf("optimization %d: inexact table placed in ROM %v", optimization, rom)
			}
		}
		for i := range 3 {
			result, err := engine.Run(Request{Mode: ModePlay, Archetype: "Table", Callback: "preprocess", Memory: map[int][]float64{4000: {float64(i), 0, 0, 0, 0}}})
			if err != nil {
				t.Fatalf("optimization %d play %d: %v", optimization, i, err)
			}
			if got, want := result.Memory[4000], []float64{float64(i), exact[i], pairs[i][0], pairs[i][1], inexact[i]}; !reflect.DeepEqual(got, want) {
				t.Fatalf("optimization %d play %d: memory %v, want %v", optimization, i, got, want)
			}
			result, err = engine.Run(Request{Mode: ModeWatch, Archetype: "Table", Callback: "preprocess", Memory: map[int][]float64{4000: {float64(i), 0, 0, 0, 0}}})
			if err != nil {
				t.Fatalf("optimization %d watch %d: %v", optimization, i, err)
			}
			if got, want := result.Memory[4000][1:3], []float64{exact[i] + watchOnly[i], pairs[i][0]}; !reflect.DeepEqual(got, want) {
				t.Fatalf("optimization %d watch %d: memory %v, want %v", optimization, i, got, want)
			}
		}
		checked := compileTestEngine(t, Options{Optimization: optimization, RuntimeChecks: RuntimeChecksTerminate}, "../testdata/romtables")
		terminated, err := checked.Run(Request{Mode: ModePlay, Archetype: "Table", Callback: "preprocess", Memory: map[int][]float64{4000: {4, 0, 0, 0, 0}}})
		if err != nil {
			t.Fatalf("optimization %d out of range: %v", optimization, err)
		}
		if got := terminated.Memory[4000]; !reflect.DeepEqual(got, []float64{4, 0, 0, 0, 0}) {
			t.Fatalf("optimization %d: continued after out-of-range index: %v", optimization, got)
		}
	}
	first, err := Compile(Options{}, "../testdata/romtables")
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		again, err := Compile(Options{}, "../testdata/romtables")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(first.artifacts.ROM, again.artifacts.ROM) {
			t.Fatal("ROM layout is not deterministic")
		}
	}
}

func TestEntityViewEmbeddedBase(t *testing.T) {
	// &view.Base passes another entity to a *Base helper: writes reach that
	// entity's shared memory, whether or not the current archetype also
	// embeds Base. Entity 1 (Head) references entity 2; entity 3 (Probe)
	// also references entity 2. Base.Value is shared slot 0.
	for _, mode := range []Mode{ModePlay, ModeWatch} {
		for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
			engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/entitybase")
			shared := make([]float64, 32*4)
			result, err := engine.Run(Request{
				Mode: mode, Archetype: "Head", Callback: "preprocess",
				Memory: map[int][]float64{4000: {0, 0}, 4001: {2}, 4002: shared[32:64], 4102: shared},
			})
			if err != nil {
				t.Fatalf("%s optimization %d head: %v", mode, optimization, err)
			}
			got := result.Memory[4102]
			if got[2*32] != 7 {
				t.Fatalf("%s optimization %d: other entity's Value %v, want 7", mode, optimization, got[2*32])
			}
			if out := result.Memory[4000][1]; out != 77 {
				t.Fatalf("%s optimization %d: read-back %v, want 77", mode, optimization, out)
			}
			result, err = engine.Run(Request{
				Mode: mode, Archetype: "Probe", Callback: "preprocess",
				Memory: map[int][]float64{4001: {2}, 4102: make([]float64, 32*4)},
			})
			if err != nil {
				t.Fatalf("%s optimization %d probe: %v", mode, optimization, err)
			}
			if got := result.Memory[4102][2*32]; got != 5 {
				t.Fatalf("%s optimization %d: probe write %v, want 5", mode, optimization, got)
			}
			result, err = engine.Run(Request{
				Mode: mode, Archetype: "Leaf", Callback: "preprocess",
				Memory: map[int][]float64{4001: {2}, 4002: make([]float64, 32), 4102: make([]float64, 32*4)},
			})
			if err != nil {
				t.Fatalf("%s optimization %d leaf: %v", mode, optimization, err)
			}
			if got := result.Memory[4102][2*32]; got != 9 {
				t.Fatalf("%s optimization %d: shared-only base write %v, want 9", mode, optimization, got)
			}
		}
	}
}

func TestMultiKeyZDrawArguments(t *testing.T) {
	// Draw: z1 after the quad, alpha, then z2..z4; curved draws put z2..z4
	// after the curve parameters. Unset ZIndex keys are 0.
	want := []struct {
		function resource.RuntimeFunction
		z        [4]float64
		alpha    float64
	}{
		{resource.RuntimeFunctionDraw, [4]float64{5, 5, 5, 5}, 1},
		{resource.RuntimeFunctionDraw, [4]float64{1, 6, 3, 4}, 0.5},
		{resource.RuntimeFunctionDrawCurvedT, [4]float64{7, 0, 0, 0}, 1},
		{resource.RuntimeFunctionDrawCurvedLR, [4]float64{1, 2, 3, 6}, 1},
	}
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/multiz")
		result, err := engine.Run(Request{
			Mode: ModePlay, Archetype: "LayeredNote", Callback: "updateParallel",
			Memory: map[int][]float64{4001: {6}},
		})
		if err != nil {
			t.Fatalf("optimization %d: %v", optimization, err)
		}
		if len(result.Effects) != len(want) {
			t.Fatalf("optimization %d effects = %+v", optimization, result.Effects)
		}
		for index, effect := range result.Effects {
			expected, args := want[index], effect.Arguments
			n := len(args)
			got := [4]float64{args[9], args[n-3], args[n-2], args[n-1]}
			if effect.Function != expected.function || got != expected.z || args[10] != expected.alpha {
				t.Fatalf("optimization %d draw %d = %s %v, want %s z %v alpha %v", optimization, index, effect.Function, args, expected.function, expected.z, expected.alpha)
			}
		}
	}
}

func TestDynamicIndexOfConstantArrays(t *testing.T) {
	// Lanes are sprite IDs 1..4 (after Note = 0); [3]{10,20,30} is an
	// arithmetic table, [3]{1,4,2} is not.
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/multiz")
		for lane := 0.0; lane < 2; lane++ {
			result, err := engine.Run(Request{Mode: ModePlay, Archetype: "IndexedNote", Callback: "updateParallel", Memory: map[int][]float64{4001: {lane}}})
			if err != nil {
				t.Fatalf("optimization %d lane %v: %v", optimization, lane, err)
			}
			if len(result.Effects) != 2 || result.Effects[0].Arguments[0] != 1+lane || result.Effects[1].Arguments[0] != 2+lane {
				t.Fatalf("optimization %d lane %v draws = %+v", optimization, lane, result.Effects)
			}
		}
		for lane, want := range []float64{1001, 2004, 3002} {
			result, err := engine.Run(Request{Mode: ModePlay, Archetype: "IndexedNote", Callback: "preprocess", Memory: map[int][]float64{4000: {0}, 4001: {float64(lane)}}})
			if err != nil {
				t.Fatalf("optimization %d lane %d: %v", optimization, lane, err)
			}
			if got := result.Memory[4000][0]; got != want {
				t.Fatalf("optimization %d lane %d value = %v, want %v", optimization, lane, got, want)
			}
		}
	}
}

func TestRuntimeChecksEnabledIsCompileTimeAndUnreachableIsPruned(t *testing.T) {
	for _, test := range []struct {
		checks RuntimeChecks
		want   float64
	}{
		{RuntimeChecksNone, 32},
		{RuntimeChecksTerminate, 31},
		{RuntimeChecksNotify, 31},
	} {
		engine := compileTestEngine(t, Options{Optimization: OptimizationStandard, RuntimeChecks: test.checks}, "../testdata/simulator")
		result, err := engine.Run(Request{Mode: ModePlay, Archetype: "MetaNote", Callback: "preprocess"})
		if err != nil {
			t.Fatal(err)
		}
		if got := result.Memory[4000][0]; got != test.want {
			t.Errorf("checks %v produced %v, want %v", test.checks, got, test.want)
		}
	}
}

func TestLabeledControlFlowFallthroughAndGotoAcrossOptimizations(t *testing.T) {
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/simulator")
		for selector, want := range []float64{10, 9, 7} {
			result, err := engine.Run(Request{
				Mode:      ModePlay,
				Archetype: "ControlNote",
				Callback:  "preprocess",
				Memory:    map[int][]float64{4001: {float64(selector)}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := result.Memory[4000][0]; got != want {
				t.Errorf("optimization %d selector %d produced %v, want %v", optimization, selector, got, want)
			}
		}
	}
}

func TestNestedDynamicMemoryRangeAcrossOptimizations(t *testing.T) {
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/simulator")
		entityData := make([]float64, 64)
		entityData[0], entityData[1] = 1, 2
		entityData[32], entityData[33] = 4, 7
		for _, test := range []struct {
			selector float64
			want     float64
		}{{0, 22}, {1, 6}} {
			result, err := engine.Run(Request{
				Mode:      ModePlay,
				Archetype: "ViewRangeNote",
				Callback:  "preprocess",
				Memory: map[int][]float64{
					4001: {1, 0, test.selector},
					4101: entityData,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got := result.Memory[4000][0]; got != test.want {
				t.Errorf("optimization %d selector %v produced %v, want %v", optimization, test.selector, got, test.want)
			}
		}
	}
}

func TestLinkedEntitySortIsStableAcrossOptimizations(t *testing.T) {
	entityData := make([]float64, 96)
	entityData[0], entityData[32], entityData[64] = 2, 1, 2
	shared := make([]float64, 96)
	shared[0], shared[1] = 1, -1
	shared[32], shared[33] = 2, 0
	shared[64], shared[65] = -1, 1
	for _, optimization := range []OptimizationLevel{OptimizationMinimal, OptimizationFast, OptimizationStandard} {
		engine := compileTestEngine(t, Options{Optimization: optimization}, "../testdata/simulator")
		result, err := engine.Run(Request{
			Mode:      ModePlay,
			Archetype: "LinkedNote",
			Callback:  "preprocess",
			Memory: map[int][]float64{
				4000: {0},
				4101: append([]float64(nil), entityData...),
				4102: append([]float64(nil), shared...),
			},
		})
		if err != nil {
			t.Fatalf("optimization %d: %v", optimization, err)
		}
		if got := result.Memory[4000][0]; got != 1 {
			t.Fatalf("optimization %d head = %v, want 1; shared=%v effects=%v", optimization, got, result.Memory[4102], result.Effects)
		}
		links := result.Memory[4102]
		if links[32] != 0 || links[0] != 2 || links[64] != -1 {
			t.Fatalf("optimization %d next links = [%v %v %v], want [2 0 -1] by entity 0..2", optimization, links[0], links[32], links[64])
		}
		if links[33] != -1 || links[1] != 1 || links[65] != 0 {
			t.Fatalf("optimization %d previous links = [%v %v %v], want [1 -1 0] by entity 0..2", optimization, links[1], links[33], links[65])
		}
	}
}

func TestMemoryStackAndStreamBuiltins(t *testing.T) {
	machine := simexec.NewMachine()
	mustBuiltin := func(name string, args ...float64) float64 {
		t.Helper()
		value, handled, err := machine.Builtin(resource.RuntimeFunction(name), args...)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !handled {
			t.Fatalf("%s was not handled", name)
		}
		return value
	}

	mustBuiltin("Set", 1, 4, 10)
	mustBuiltin("Set", 2, 0, 1)
	mustBuiltin("Set", 2, 1, 4)
	if value := mustBuiltin("GetPointed", 2, 0, 0); value != 10 {
		t.Fatalf("GetPointed = %v, want 10", value)
	}
	if value := mustBuiltin("IncrementPostPointed", 2, 0, 0); value != 11 {
		t.Fatalf("IncrementPostPointed = %v, want 11", value)
	}
	mustBuiltin("Copy", 1, 4, 1, 5, 1)
	if value := mustBuiltin("Get", 1, 5); value != 11 {
		t.Fatalf("copied value = %v, want 11", value)
	}
	// Sonolus Pre/Post refers to the returned state, not C/Go operator spelling.
	for _, operation := range []struct {
		name          string
		value, stored float64
	}{
		{"IncrementPre", 10, 11}, {"IncrementPost", 11, 11},
		{"DecrementPre", 10, 9}, {"DecrementPost", 9, 9},
	} {
		for _, address := range []struct {
			suffix string
			args   []float64
		}{
			{"", []float64{1, 4}}, {"Pointed", []float64{2, 0, 0}}, {"Shifted", []float64{1, 2, 1, 2}},
		} {
			mustBuiltin("Set", 1, 4, 10)
			name := operation.name + address.suffix
			value := mustBuiltin(name, address.args...)
			stored := mustBuiltin("Get", 1, 4)
			if value != operation.value || stored != operation.stored {
				t.Fatalf("%s value=%g stored=%g, want %g/%g", name, value, stored, operation.value, operation.stored)
			}
		}
	}

	mustBuiltin("StackInit")
	mustBuiltin("StackPush", 3)
	mustBuiltin("StackEnter", 2)
	mustBuiltin("StackSetFrame", 0, 7)
	if value := mustBuiltin("StackGetFrame", 0); value != 7 {
		t.Fatalf("StackGetFrame = %v, want 7", value)
	}
	mustBuiltin("StackLeave")
	if value := mustBuiltin("StackPop"); value != 3 {
		t.Fatalf("StackPop = %v, want 3", value)
	}

	mustBuiltin("StreamSet", 1, 0, 2)
	mustBuiltin("StreamSet", 1, 2, 6)
	if value := mustBuiltin("StreamGetValue", 1, 1); value != 4 {
		t.Fatalf("interpolated stream value = %v, want 4", value)
	}
	if value := mustBuiltin("StreamGetPreviousKey", 1, 1); value != 0 {
		t.Fatalf("previous stream key = %v, want 0", value)
	}
	if value := mustBuiltin("StreamGetNextKey", 1, 1); value != 2 {
		t.Fatalf("next stream key = %v, want 2", value)
	}
}

func TestSimulatorValidationAndJSNumbers(t *testing.T) {
	for _, tc := range []struct {
		values []float64
		want   float64
	}{{nil, 0}, {[]float64{7}, 7}, {[]float64{10, 3}, 7}, {[]float64{10, 3, 2}, 5}} {
		nodes := []resource.EngineDataNode{}
		args := make([]int, len(tc.values))
		for i, value := range tc.values {
			args[i] = i
			nodes = append(nodes, resource.EngineDataValueNode{Value: value})
		}
		nodes = append(nodes, resource.EngineDataFunctionNode{Func: resource.RuntimeFunctionSubtract, Args: args})
		result, err := simexec.Execute(nodes, len(nodes)-1, simexec.Request{})
		if err != nil || result.Value != tc.want {
			t.Fatalf("Subtract(%v)=%g, err=%v, want %g", tc.values, result.Value, err, tc.want)
		}
	}
	for _, function := range []resource.RuntimeFunction{resource.RuntimeFunctionSwitchInteger, resource.RuntimeFunctionSwitchIntegerWithDefault} {
		for _, discriminant := range []float64{0, 1, 2, -1, 0.25, -0.25, math.NaN(), math.Inf(1), math.Inf(-1), 1e30} {
			args := []int{0, 1, 2}
			want := float64(0)
			if function == resource.RuntimeFunctionSwitchIntegerWithDefault {
				args = append(args, 3)
				want = 30
			}
			if discriminant == 0 {
				want = 10
			} else if discriminant == 1 {
				want = 20
			}
			nodes := []resource.EngineDataNode{
				resource.EngineDataValueNode{Value: discriminant}, resource.EngineDataValueNode{Value: 10},
				resource.EngineDataValueNode{Value: 20}, resource.EngineDataValueNode{Value: 30},
				resource.EngineDataFunctionNode{Func: function, Args: args},
			}
			result, err := simexec.Execute(nodes, 4, simexec.Request{})
			if err != nil || result.Value != want {
				t.Fatalf("%s(%g)=%g, err=%v, want %g", function, discriminant, result.Value, err, want)
			}
		}
	}
	if err := simexec.ValidateStreams(map[int][]simexec.StreamEntry{1: {{Key: 1}, {Key: 1}}}); err == nil {
		t.Fatal("duplicate stream key was accepted")
	}
	if err := simexec.ValidateStreams(map[int][]simexec.StreamEntry{1: {{Key: math.NaN()}}}); err == nil {
		t.Fatal("non-finite stream key was accepted")
	}
	machine := simexec.NewMachine()
	if _, _, err := machine.Builtin(resource.RuntimeFunction("Get"), 1, -1); err == nil {
		t.Fatal("negative memory index was accepted")
	}
	if value, handled, err := machine.Builtin(resource.RuntimeFunction("Round"), -0.5); err != nil || !handled || !math.Signbit(value) || value != 0 {
		t.Fatalf("Round(-0.5) = %v, handled=%v, err=%v", value, handled, err)
	}
	if value, handled, err := machine.Builtin(resource.RuntimeFunction("Divide"), 1, 0); err != nil || !handled || !math.IsInf(value, 1) {
		t.Fatalf("Divide(1, 0) = %v, handled=%v, err=%v", value, handled, err)
	}
}

func TestExecutionErrorsAreStructured(t *testing.T) {
	assertKind := func(err error, kind ExecutionErrorKind) *ExecutionError {
		t.Helper()
		var executionErr *ExecutionError
		if !errors.As(err, &executionErr) {
			t.Fatalf("error %v is not an ExecutionError", err)
		}
		if executionErr.Kind != kind {
			t.Fatalf("error kind = %q, want %q: %v", executionErr.Kind, kind, err)
		}
		return executionErr
	}
	var engine *Engine
	_, err := engine.Run(Request{})
	assertKind(err, ExecutionErrorInvalidRequest)

	_, err = simexec.Execute(nil, 0, simexec.Request{})
	if executionErr := assertKind(err, ExecutionErrorInvalidNode); executionErr.NodeIndex != 0 {
		t.Fatalf("invalid node index = %d, want 0", executionErr.NodeIndex)
	}

	nodes := []resource.EngineDataNode{
		resource.EngineDataFunctionNode{Func: resource.RuntimeFunctionIf, Args: []int{1}},
		resource.EngineDataValueNode{Value: 1},
	}
	_, err = simexec.Execute(nodes, 0, simexec.Request{})
	if executionErr := assertKind(err, ExecutionErrorInvalidArity); executionErr.Function != resource.RuntimeFunctionIf {
		t.Fatalf("arity function = %q, want If", executionErr.Function)
	}

	nodes = []resource.EngineDataNode{
		resource.EngineDataFunctionNode{Func: resource.RuntimeFunctionGet, Args: []int{1, 2}},
		resource.EngineDataValueNode{Value: 1},
		resource.EngineDataValueNode{Value: -1},
	}
	_, err = simexec.Execute(nodes, 0, simexec.Request{})
	if executionErr := assertKind(err, ExecutionErrorInvalidArgument); executionErr.ArgumentIndex != 1 {
		t.Fatalf("invalid argument index = %d, want 1", executionErr.ArgumentIndex)
	}

	nodes = []resource.EngineDataNode{
		resource.EngineDataFunctionNode{Func: resource.RuntimeFunctionWhile, Args: []int{1, 2}},
		resource.EngineDataValueNode{Value: 1},
		resource.EngineDataValueNode{},
	}
	_, err = simexec.Execute(nodes, 0, simexec.Request{StepLimit: 3})
	assertKind(err, ExecutionErrorStepLimit)

	var nilFunctionNode *resource.EngineDataFunctionNode
	_, err = simexec.Execute([]resource.EngineDataNode{nilFunctionNode}, 0, simexec.Request{})
	assertKind(err, ExecutionErrorInvalidNode)
}

func equalMemory(left, right map[int][]float64) bool {
	for block, leftValues := range left {
		if block == 10000 {
			continue
		}
		rightValues, ok := right[block]
		if !ok || len(leftValues) != len(rightValues) {
			return false
		}
		for index, leftValue := range leftValues {
			if !equalNumber(leftValue, rightValues[index]) {
				return false
			}
		}
	}
	for block := range right {
		if block == 10000 {
			continue
		}
		if _, ok := left[block]; !ok {
			return false
		}
	}
	return true
}

func equalNumber(left, right float64) bool {
	return left == right || math.IsNaN(left) && math.IsNaN(right)
}

func FuzzMalformedEngineDataNeverPanics(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4})
	f.Add([]byte{255, 0, 7, 1})
	functions := []resource.RuntimeFunction{
		resource.RuntimeFunctionIf,
		resource.RuntimeFunctionSet,
		resource.RuntimeFunctionStreamSet,
		resource.RuntimeFunctionJumpLoop,
		resource.RuntimeFunction("UnknownRuntimeFunction"),
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 {
			return
		}
		nodes := make([]resource.EngineDataNode, min(len(data), 32))
		for index := range nodes {
			value := data[index]
			if value&1 == 0 {
				nodes[index] = resource.EngineDataValueNode{Value: float64(int8(value))}
				continue
			}
			arguments := make([]int, int(value>>5))
			for argument := range arguments {
				arguments[argument] = int(data[(index+argument+1)%len(data)]) - 64
			}
			nodes[index] = resource.EngineDataFunctionNode{Func: functions[int(value)%len(functions)], Args: arguments}
		}
		_, _ = simexec.Execute(nodes, int(data[0])%len(nodes), simexec.Request{StepLimit: 64})
	})
}
