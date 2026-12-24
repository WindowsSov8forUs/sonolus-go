package optimize

import (
	"slices"

	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/ir"
)

// ForwardSingleReads moves a value that is used once to the place that uses it,
// if both are in the same block. It runs on SSA form after InlineVars, which
// leaves out every value that reads memory that can change. Such a value can
// move past stores to other SSA places, but not past any other store or effect.
type ForwardSingleReads struct{}

func (ForwardSingleReads) Name() string { return "ForwardSingleReads" }

func (ForwardSingleReads) Run(_ Context, f *ir.Function) error {
	uses := map[ir.SSAPlace]int{}
	rewriteFunctionExpressionsChanged(f, func(e ir.Expr) (ir.Expr, bool) {
		if load, ok := e.(ir.Load); ok {
			if place, ok := load.Place.(ir.SSAPlace); ok {
				uses[place]++
			}
		}
		return e, false
	})
	for _, b := range f.Blocks {
		for _, phi := range b.Phis {
			for _, arg := range phi.Args {
				uses[arg.Value]++
			}
		}
	}
	for _, b := range f.Blocks {
		waiting := map[ir.SSAPlace]int{} // the stores whose value can still move
		move := func(e ir.Expr) (ir.Expr, bool) {
			if load, ok := e.(ir.Load); ok {
				if place, ok := load.Place.(ir.SSAPlace); ok {
					if at, ok := waiting[place]; ok {
						value := b.Instructions[at].(ir.Store).Value
						b.Instructions[at] = nil
						return value, true
					}
				}
			}
			return e, false
		}
		for at, instruction := range b.Instructions {
			switch v := instruction.(type) {
			case ir.Store:
				ordered := readsBeforeEffects(v.Value)
				addPlaceExpressions(v.Place, func(e ir.Expr) {
					ordered = !expressionHasEffects(e) && !expressionHasEffects(v.Value)
				})
				if ordered {
					v.Place, _ = rewritePlaceChanged(v.Place, move)
					v.Value, _ = rewriteExprChanged(v.Value, move)
					b.Instructions[at] = v
				}
				place, ssa := v.Place.(ir.SSAPlace)
				if !ssa || expressionHasEffects(v.Value) {
					clear(waiting)
				} else if _, fits := inlineCopySize(v.Value, inlineCopyBudget, inlineExpansionDepth); fits && uses[place] == 1 {
					waiting[place] = at
				}
			case ir.Eval:
				if readsBeforeEffects(v.Value) {
					v.Value, _ = rewriteExprChanged(v.Value, move)
					b.Instructions[at] = v
				}
				clear(waiting)
			}
		}
		pure := true
		visitTerminator(b.Terminator, func(e ir.Expr) { pure = pure && !expressionHasEffects(e) })
		if pure {
			rewriteTerminatorChanged(b, move)
		}
		b.Instructions = slices.DeleteFunc(b.Instructions, func(in ir.Instruction) bool { return in == nil })
	}
	return nil
}

// readsBeforeEffects reports whether e reads everything before it has an
// effect: it has none, or it is one call whose arguments have none.
func readsBeforeEffects(e ir.Expr) bool {
	call, ok := e.(ir.RuntimeCall)
	return ok && !argumentsHaveEffects(call.Args) || !expressionHasEffects(e)
}
