package optimize

import (
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/WindowsSov8forUs/sonolus-core-go/core/resource"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/ir"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/mode"
)

var (
	voidType   = ir.Type{Name: "void"}
	numberType = ir.Type{Name: "number", Slots: 1}
)

func function(blocks ...*ir.Block) *ir.Function {
	return &ir.Function{Name: "callback", Result: voidType, Blocks: blocks, Entry: 0}
}

func returnVoid(id int) *ir.Block {
	return &ir.Block{ID: id, Terminator: ir.Return{Value: ir.Value{Type: voidType}}}
}

func TestOptimizerRejectsInvalidInputAndLevels(t *testing.T) {
	context := Context{Mode: mode.ModePlay, Callback: "update"}
	if _, err := NewOptimizer(LevelMinimal).Optimize(context, nil); err == nil || !strings.Contains(err.Error(), "play/update") || !strings.Contains(err.Error(), "function is nil") {
		t.Fatalf("invalid input error = %v", err)
	}
	for _, level := range []Level{LevelMinimal, LevelFast, LevelStandard} {
		if _, err := NewOptimizer(level).Optimize(context, function(returnVoid(0))); err != nil {
			t.Fatalf("level %d error = %v", level, err)
		}
	}
	if _, err := NewOptimizer(Level(99)).Optimize(context, function(returnVoid(0))); err == nil || !strings.Contains(err.Error(), "unknown optimization level") {
		t.Fatalf("unknown level error = %v", err)
	}
}

func TestDefaultOptimizerIsStandard(t *testing.T) {
	optimizer := NewOptimizer(0)
	if optimizer.level != LevelStandard {
		t.Fatalf("default level = %d, want Standard", optimizer.level)
	}
	if len(optimizer.passes) == 0 || optimizer.passes[0].Name() != "VisibleConstants" {
		t.Fatalf("default pipeline = %#v", optimizer.passes)
	}
}

type invalidPass struct{}

func (invalidPass) Name() string { return "Invalid" }
func (invalidPass) Run(_ Context, function *ir.Function) error {
	function.Blocks[0].Terminator = nil
	return nil
}

func TestOptimizerReportsPassProducingInvalidIR(t *testing.T) {
	optimizer := &Optimizer{level: LevelMinimal, passes: []Pass{invalidPass{}}}
	_, err := optimizer.Optimize(Context{Mode: mode.ModeTutorial, Callback: "update"}, function(returnVoid(0)))
	if err == nil || !strings.Contains(err.Error(), "pass Invalid produced invalid IR") || !strings.Contains(err.Error(), "tutorial/update") {
		t.Fatalf("error = %v", err)
	}
}

func TestCloneFunctionIsDeep(t *testing.T) {
	index := ir.RuntimeCall{Function: resource.RuntimeFunctionAdd, Args: []ir.Expr{ir.Const{Value: 1}, ir.Const{Value: 2}}, Result: numberType, Pure: true}
	typ := ir.Type{Name: "record", Slots: 1, Fields: []ir.Field{{Name: "value", Type: numberType}}}
	call := ir.RuntimeCall{Function: resource.RuntimeFunctionAdd, Args: []ir.Expr{ir.Load{Place: ir.IndexedLocalPlace{ID: 0, Index: index, Length: 1, Stride: 1}}}, Result: numberType, Pure: true}
	input := &ir.Function{Name: "clone", Result: typ, Entry: 0, Locals: []ir.Type{typ}, Blocks: []*ir.Block{{ID: 0, Terminator: ir.Return{Value: ir.Value{Type: typ, Slots: []ir.Expr{call}}}}}}
	cloned := CloneFunction(input)
	cloned.Result.Fields[0].Name = "changed"
	cloned.Locals[0].Fields[0].Name = "changed"
	clonedCall := cloned.Blocks[0].Terminator.(ir.Return).Value.Slots[0].(ir.RuntimeCall)
	clonedCall.Args[0].(ir.Load).Place.(ir.IndexedLocalPlace).Index.(ir.RuntimeCall).Args[0] = ir.Const{Value: 9}
	if input.Result.Fields[0].Name != "value" || input.Locals[0].Fields[0].Name != "value" {
		t.Fatal("type layout was shared with clone")
	}
	original := input.Blocks[0].Terminator.(ir.Return).Value.Slots[0].(ir.RuntimeCall)
	if original.Args[0].(ir.Load).Place.(ir.IndexedLocalPlace).Index.(ir.RuntimeCall).Args[0].(ir.Const).Value != 1 {
		t.Fatal("nested expression slices were shared with clone")
	}
}

func TestMinimalFoldsControlAndRemovesUnreachable(t *testing.T) {
	input := function(
		&ir.Block{ID: 0, Terminator: ir.Branch{Condition: ir.Const{Value: 1}, True: 1, False: 2}},
		returnVoid(1),
		returnVoid(2),
	)
	result, err := NewOptimizer(LevelMinimal).Optimize(Context{Mode: mode.ModePlay, Callback: "update"}, input)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Blocks) != 1 || result.Entry != 0 {
		t.Fatalf("blocks = %#v", result.Blocks)
	}
	if _, ok := result.Blocks[0].Terminator.(ir.Return); !ok {
		t.Fatalf("terminator = %T", result.Blocks[0].Terminator)
	}
	if _, ok := input.Blocks[0].Terminator.(ir.Branch); !ok || len(input.Blocks) != 3 {
		t.Fatal("optimizer modified input")
	}
}

func TestFoldConstantSwitchUsesFirstMatchAndDefault(t *testing.T) {
	pass := FoldConstantControl{}
	for _, test := range []struct {
		value float64
		want  int
	}{{2, 1}, {3, 3}} {
		fn := function(&ir.Block{ID: 0, Terminator: ir.Switch{Value: ir.Const{Value: test.value}, Cases: []ir.SwitchCase{{Value: 2, Target: 1}, {Value: 2, Target: 2}}, Default: 3}}, returnVoid(1), returnVoid(2), returnVoid(3))
		if err := pass.Run(Context{}, fn); err != nil {
			t.Fatal(err)
		}
		if got := fn.Blocks[0].Terminator.(ir.Jump).Target; got != test.want {
			t.Fatalf("switch %v target = %d, want %d", test.value, got, test.want)
		}
	}
}

func TestFoldDegenerateControlPreservesEffects(t *testing.T) {
	for _, shape := range []string{"branch", "switch"} {
		for _, level := range []Level{LevelMinimal, LevelFast, LevelStandard} {
			t.Run(shape+"/"+level.String(), func(t *testing.T) {
				builder := ir.NewBuilder("control-effects", voidType)
				entry, exit := builder.NewBlock(), builder.NewBlock()
				_ = builder.SetEntry(entry)
				_ = builder.SetCurrent(entry)
				log := builder.RuntimeCall(resource.RuntimeFunctionDebugLog, []ir.Expr{ir.Const{Value: 7}}, numberType, false, ir.SourcePos{})
				condition := builder.RuntimeCall(resource.RuntimeFunctionAdd, []ir.Expr{log, ir.Const{Value: 1}}, numberType, true, ir.SourcePos{})
				if shape == "branch" {
					_ = builder.Branch(condition, exit, exit)
				} else {
					_ = builder.Switch(condition, nil, exit)
				}
				_ = builder.SetCurrent(exit)
				_ = builder.Return(ir.Value{Type: voidType})
				input, err := builder.Finish()
				if err != nil {
					t.Fatal(err)
				}
				result, err := NewOptimizer(level).Optimize(Context{Mode: mode.ModePlay, Callback: "preprocess"}, input)
				if err != nil {
					t.Fatal(err)
				}
				if got := executeCallValueCheckpoint(t, result); !reflect.DeepEqual(got, []float64{7}) {
					t.Fatalf("final node effects = %v, want [7]", got)
				}
			})
		}
	}
}

func TestRewriteToSwitchKeepsPhiArgumentsOrderedAfterRenumbering(t *testing.T) {
	equal := func(value float64) ir.Expr {
		return ir.RuntimeCall{
			Function: resource.RuntimeFunctionEqual,
			Args:     []ir.Expr{ir.Load{Place: ir.LocalPlace{ID: 0}}, ir.Const{Value: value}},
			Result:   numberType,
			Pure:     true,
		}
	}
	fn := function(
		&ir.Block{ID: 0, Terminator: ir.Branch{Condition: equal(1), True: 3, False: 1}},
		&ir.Block{ID: 1, Terminator: ir.Branch{Condition: equal(2), True: 4, False: 2}},
		&ir.Block{ID: 2, Terminator: ir.Jump{Target: 5}},
		&ir.Block{ID: 3, Terminator: ir.Jump{Target: 5}},
		&ir.Block{ID: 4, Terminator: ir.Jump{Target: 5}},
		&ir.Block{ID: 5, Phis: []ir.Phi{{Args: []ir.PhiArg{
			{Predecessor: 2, Value: ir.SSAPlace{ID: 0}},
			{Predecessor: 3, Value: ir.SSAPlace{ID: 1}},
			{Predecessor: 4, Value: ir.SSAPlace{ID: 2}},
		}}}, Terminator: ir.Return{Value: ir.Value{Type: voidType}}},
	)
	fn.Locals = []ir.Type{numberType}

	if err := (RewriteToSwitch{}).Run(Context{}, fn); err != nil {
		t.Fatal(err)
	}
	for _, block := range fn.Blocks {
		for _, phi := range block.Phis {
			for i := 1; i < len(phi.Args); i++ {
				if phi.Args[i-1].Predecessor > phi.Args[i].Predecessor {
					t.Fatalf("phi arguments are not ordered: %#v", phi.Args)
				}
			}
		}
	}
}

func TestCoalesceFlowMergesLinearButPreservesLoopAndJoin(t *testing.T) {
	linear := function(&ir.Block{ID: 0, Terminator: ir.Jump{Target: 1}}, &ir.Block{ID: 1, Terminator: ir.Jump{Target: 2}}, returnVoid(2))
	if err := (CoalesceFlow{}).Run(Context{}, linear); err != nil {
		t.Fatal(err)
	}
	if len(linear.Blocks) != 1 {
		t.Fatalf("linear blocks = %d", len(linear.Blocks))
	}
	loop := function(&ir.Block{ID: 0, Terminator: ir.Jump{Target: 1}}, &ir.Block{ID: 1, Terminator: ir.Jump{Target: 1}})
	if err := (CoalesceFlow{}).Run(Context{}, loop); err != nil {
		t.Fatal(err)
	}
	if len(loop.Blocks) != 2 {
		t.Fatalf("loop blocks = %d", len(loop.Blocks))
	}
	join := function(&ir.Block{ID: 0, Terminator: ir.Branch{Condition: ir.Const{Value: 1}, True: 1, False: 2}}, &ir.Block{ID: 1, Terminator: ir.Jump{Target: 3}}, &ir.Block{ID: 2, Terminator: ir.Jump{Target: 3}}, returnVoid(3))
	if err := (CoalesceFlow{}).Run(Context{}, join); err != nil {
		t.Fatal(err)
	}
	if len(join.Blocks) != 2 {
		t.Fatalf("join blocks = %d", len(join.Blocks))
	}
	branch := join.Blocks[0].Terminator.(ir.Branch)
	if branch.True != 1 || branch.False != 1 {
		t.Fatalf("join branch = %#v", branch)
	}
	t.Run("empty-cycle", func(t *testing.T) {
		fn := function(
			&ir.Block{ID: 0, Terminator: ir.Jump{Target: 1}},
			&ir.Block{ID: 1, Terminator: ir.Jump{Target: 2}},
			&ir.Block{ID: 2, Terminator: ir.Jump{Target: 3}},
			&ir.Block{ID: 3, Terminator: ir.Jump{Target: 2}},
		)
		if err := (CoalesceFlow{}).Run(Context{}, fn); err != nil {
			t.Fatal(err)
		}
		if err := ir.Validate(fn); err != nil {
			t.Fatal(err)
		}
		if len(fn.Blocks) != 2 || fn.Blocks[1].Terminator.(ir.Jump).Target != 1 {
			t.Fatalf("empty cycle was not preserved: %#v", fn.Blocks)
		}
	})
	t.Run("empty-backedge-chain", func(t *testing.T) {
		fn := function(
			&ir.Block{ID: 0, Terminator: ir.Jump{Target: 1}},
			&ir.Block{ID: 1, Instructions: []ir.Instruction{ir.Eval{Value: ir.RuntimeCall{Function: resource.RuntimeFunctionDebugLog, Args: []ir.Expr{ir.Const{Value: 7}}, Result: voidType}}}, Terminator: ir.Branch{Condition: ir.Const{Value: 1}, True: 2, False: 4}},
			&ir.Block{ID: 2, Terminator: ir.Jump{Target: 3}},
			&ir.Block{ID: 3, Terminator: ir.Jump{Target: 1}},
			returnVoid(4),
		)
		if err := (CoalesceFlow{}).Run(Context{}, fn); err != nil {
			t.Fatal(err)
		}
		if err := ir.Validate(fn); err != nil {
			t.Fatal(err)
		}
		if len(fn.Blocks) != 3 || len(fn.Blocks[1].Instructions) != 1 || fn.Blocks[1].Terminator.(ir.Branch).True != 1 {
			t.Fatalf("backedge chain was not removed: %#v", fn.Blocks)
		}
	})
	t.Run("phi-backedge", func(t *testing.T) {
		initial, current, next := ir.SSAPlace{ID: 1}, ir.SSAPlace{ID: 2}, ir.SSAPlace{ID: 3}
		fn := function(
			&ir.Block{ID: 0, Instructions: []ir.Instruction{ir.Store{Place: initial, Value: ir.Const{}}}, Terminator: ir.Jump{Target: 1}},
			&ir.Block{ID: 1, Phis: []ir.Phi{{Target: current, Local: ir.LocalPlace{ID: 0}, Args: []ir.PhiArg{{Predecessor: 0, Value: initial}, {Predecessor: 3, Value: next}}}}, Terminator: ir.Branch{Condition: ir.Load{Place: current}, True: 2, False: 4}},
			&ir.Block{ID: 2, Instructions: []ir.Instruction{ir.Store{Place: next, Value: ir.Const{Value: 1}}}, Terminator: ir.Jump{Target: 3}},
			&ir.Block{ID: 3, Terminator: ir.Jump{Target: 1}},
			returnVoid(4),
		)
		fn.Locals = []ir.Type{numberType}
		if err := (CoalesceFlow{}).Run(Context{}, fn); err != nil {
			t.Fatal(err)
		}
		if err := ir.Validate(fn); err != nil {
			t.Fatal(err)
		}
		if len(fn.Blocks) != 4 {
			t.Fatalf("phi backedge identity changed: %#v", fn.Blocks)
		}
		predecessor := fn.Blocks[1].Phis[0].Args[1].Predecessor
		if len(fn.Blocks[predecessor].Instructions) != 1 || fn.Blocks[predecessor].Instructions[0].(ir.Store).Place != next {
			t.Fatal("Phi input no longer points to its merged defining predecessor")
		}
	})
}

func TestCoalesceFlowThreadsOnlyStableConditions(t *testing.T) {
	for _, scenario := range []string{"pure", "effectful-condition", "intervening-write"} {
		t.Run(scenario, func(t *testing.T) {
			builder := ir.NewBuilder("thread-condition", voidType)
			entry, nested, hit, miss, exit := builder.NewBlock(), builder.NewBlock(), builder.NewBlock(), builder.NewBlock(), builder.NewBlock()
			_ = builder.SetEntry(entry)
			_ = builder.SetCurrent(entry)
			memory, err := builder.Memory("memory", ir.Const{}, 1, 0, true, true)
			if err != nil {
				t.Fatal(err)
			}
			var condition ir.Expr = builder.RuntimeCall(resource.RuntimeFunctionLessOr, []ir.Expr{ir.Load{Place: memory}, ir.Const{}}, numberType, true, ir.SourcePos{})
			if scenario == "effectful-condition" {
				log := builder.RuntimeCall(resource.RuntimeFunctionDebugLog, []ir.Expr{ir.Const{Value: 7}}, numberType, false, ir.SourcePos{})
				condition = builder.RuntimeCall(resource.RuntimeFunctionAdd, []ir.Expr{log, ir.Const{Value: 1}}, numberType, true, ir.SourcePos{})
			}
			_ = builder.Branch(condition, nested, exit)
			_ = builder.SetCurrent(nested)
			if scenario == "intervening-write" {
				_ = builder.Store([]ir.Place{memory}, ir.Value{Type: numberType, Slots: []ir.Expr{ir.Const{Value: 1}}}, ir.SourcePos{})
			}
			_ = builder.Branch(condition, hit, miss)
			for i, block := range []*ir.Block{hit, miss} {
				_ = builder.SetCurrent(block)
				_ = builder.Eval(builder.RuntimeCall(resource.RuntimeFunctionDebugLog, []ir.Expr{ir.Const{Value: float64(i + 1)}}, voidType, false, ir.SourcePos{}))
				_ = builder.Jump(exit)
			}
			_ = builder.SetCurrent(exit)
			_ = builder.Return(ir.Value{Type: voidType})
			input, err := builder.Finish()
			if err != nil {
				t.Fatal(err)
			}
			if err := (CoalesceFlow{}).Run(Context{}, input); err != nil {
				t.Fatal(err)
			}
			if err := ir.Validate(input); err != nil {
				t.Fatal(err)
			}
			want := []float64{1}
			if scenario == "effectful-condition" {
				want = []float64{7, 7, 1}
			} else if scenario == "intervening-write" {
				want = []float64{2}
			} else if len(input.Blocks) != 3 {
				t.Fatalf("redundant condition retained: %d blocks", len(input.Blocks))
			}
			if got := executeCallValueCheckpoint(t, input); !reflect.DeepEqual(got, want) {
				t.Fatalf("final node effects = %v, want %v", got, want)
			}
		})
	}
}

func TestCoalesceFlowPropagatesLogicalEdgeFacts(t *testing.T) {
	for _, scenario := range []string{"false", "true-nonboolean", "shared", "write", "effect"} {
		t.Run(scenario, func(t *testing.T) {
			builder := ir.NewBuilder("edge-fact", voidType)
			entry, body, exit := builder.NewBlock(), builder.NewBlock(), builder.NewBlock()
			_ = builder.SetEntry(entry)
			_ = builder.SetCurrent(entry)
			memory, err := builder.Memory("memory", ir.Const{}, 1, 0, true, true)
			if err != nil {
				t.Fatal(err)
			}
			value := 0.0
			if scenario == "true-nonboolean" {
				value = 7
			}
			_ = builder.Store([]ir.Place{memory}, ir.Value{Type: numberType, Slots: []ir.Expr{ir.Const{Value: value}}}, ir.SourcePos{})
			condition := ir.Load{Place: memory}
			if scenario == "shared" {
				_ = builder.Branch(condition, body, body)
			} else if value != 0 {
				_ = builder.Branch(condition, body, exit)
			} else {
				_ = builder.Branch(condition, exit, body)
			}
			_ = builder.SetCurrent(body)
			if scenario == "write" {
				_ = builder.Store([]ir.Place{memory}, ir.Value{Type: numberType, Slots: []ir.Expr{ir.Const{Value: 1}}}, ir.SourcePos{})
			}
			var negation ir.Expr = builder.RuntimeCall(resource.RuntimeFunctionNot, []ir.Expr{condition}, numberType, true, ir.SourcePos{})
			if scenario == "effect" {
				log := builder.RuntimeCall(resource.RuntimeFunctionDebugLog, []ir.Expr{ir.Const{Value: 7}}, numberType, false, ir.SourcePos{})
				negation = builder.RuntimeCall(resource.RuntimeFunctionAdd, []ir.Expr{log, negation}, numberType, true, ir.SourcePos{})
			}
			// Writing the result back to the condition's storage is safe only
			// because all reads in this first RHS precede the write.
			_ = builder.Store([]ir.Place{memory}, ir.Value{Type: numberType, Slots: []ir.Expr{negation}}, ir.SourcePos{})
			_ = builder.Eval(builder.RuntimeCall(resource.RuntimeFunctionDebugLog, []ir.Expr{ir.Load{Place: memory}}, voidType, false, ir.SourcePos{}))
			_ = builder.Jump(exit)
			_ = builder.SetCurrent(exit)
			_ = builder.Return(ir.Value{Type: voidType})
			input, err := builder.Finish()
			if err != nil {
				t.Fatal(err)
			}
			if err := (CoalesceFlow{}).Run(Context{}, input); err != nil {
				t.Fatal(err)
			}
			if err := ir.Validate(input); err != nil {
				t.Fatal(err)
			}
			want := []float64{1}
			if scenario == "true-nonboolean" || scenario == "write" {
				want = []float64{0}
			}
			if scenario == "effect" {
				want = []float64{7, 1}
			}
			if got := executeCallValueCheckpoint(t, input); !reflect.DeepEqual(got, want) {
				t.Fatalf("final node effects = %v, want %v", got, want)
			}
			if scenario == "false" || scenario == "true-nonboolean" {
				for _, block := range input.Blocks {
					for _, instruction := range block.Instructions {
						if store, ok := instruction.(ir.Store); ok {
							if _, call := store.Value.(ir.RuntimeCall); call {
								t.Fatal("logical edge fact was not propagated")
							}
						}
					}
				}
			}
		})
	}
}

func TestRemoveNoOpsPreservesEffects(t *testing.T) {
	local := ir.Type{Name: "local", Slots: 1}
	impure := ir.RuntimeCall{Function: resource.RuntimeFunctionDebugLog, Args: []ir.Expr{ir.Const{Value: 1}}, Result: numberType, Pure: false}
	pureVoid := ir.RuntimeCall{Function: resource.RuntimeFunctionExecute, Result: voidType, Pure: true}
	withEffect := ir.RuntimeCall{Function: resource.RuntimeFunctionExecute, Args: []ir.Expr{impure}, Result: voidType, Pure: true}
	fn := function(&ir.Block{ID: 0, Instructions: []ir.Instruction{
		ir.Store{Place: ir.LocalPlace{ID: 0}, Value: ir.Load{Place: ir.LocalPlace{ID: 0}}},
		ir.Eval{Value: pureVoid},
		ir.Eval{Value: withEffect},
		ir.Store{Place: ir.LocalPlace{ID: 0}, Value: ir.Const{Value: 2}},
	}, Terminator: ir.Return{Value: ir.Value{Type: voidType}}})
	fn.Locals = []ir.Type{local}
	if err := (RemoveNoOps{}).Run(Context{}, fn); err != nil {
		t.Fatal(err)
	}
	if len(fn.Blocks[0].Instructions) != 2 {
		t.Fatalf("instructions = %#v", fn.Blocks[0].Instructions)
	}
	if _, ok := fn.Blocks[0].Instructions[0].(ir.Eval); !ok {
		t.Fatal("effectful nested call was removed")
	}
}

func TestOptimizerIsConcurrentAndDeterministic(t *testing.T) {
	input := function(&ir.Block{ID: 0, Terminator: ir.Jump{Target: 1}}, returnVoid(1))
	optimizer := NewOptimizer(LevelMinimal)
	results := make([]*ir.Function, 16)
	errors := make([]error, len(results))
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errors[i] = optimizer.Optimize(Context{Mode: mode.ModeWatch, Callback: "update"}, input)
		}(i)
	}
	wg.Wait()
	for i := range results {
		if errors[i] != nil {
			t.Fatal(errors[i])
		}
		if !reflect.DeepEqual(results[0], results[i]) {
			t.Fatalf("result %d differs", i)
		}
	}
	if len(input.Blocks) != 2 {
		t.Fatal("concurrent optimization modified input")
	}
}
