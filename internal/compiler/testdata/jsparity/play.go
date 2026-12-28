//go:build play

package main

import (
	"math"

	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/testdata/jsparity/iterators"
	"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus"
	"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/native"
	"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"
)

func k(x float64) float64 { return x }

type AaNegZero struct {
	play.Archetype `archetype:"name=AaNegZero"`
}

func (*AaNegZero) UpdateSequential() {
	for i := 0; i < 1; i++ {
		Mem.O0 = -float64(i)
	}
}

type A0FoldNegZero struct {
	play.Archetype `archetype:"name=A0FoldNegZero"`
}

func (*A0FoldNegZero) UpdateSequential() {
	v := k(0)
	Mem.O0 = -v
}

type CcDivZero struct {
	play.Archetype `archetype:"name=CcDivZero"`
}

func (*CcDivZero) UpdateSequential() {
	Mem.O0 = math.Max(Mem.A0, 1) / native.Set(2000, 14, 0)
}

type FoldClampReversed struct {
	play.Archetype `archetype:"name=FoldClampReversed"`
}

func (*FoldClampReversed) UpdateSequential() {
	Mem.O0 = native.Clamp(5, 3, 1)
	Mem.O1 = native.Clamp(2, 3, 1)
	Mem.O2 = native.Clamp(0, 3, 1)
}

type ZeroMinus struct {
	play.Archetype `archetype:"name=ZeroMinus"`
}

func (*ZeroMinus) UpdateSequential() {
	Mem.O0 = 1 / (0 - Mem.N0)
}

type FoldLerpRemap struct {
	play.Archetype `archetype:"name=FoldLerpRemap"`
}

func (*FoldLerpRemap) UpdateSequential() {
	Mem.O0 = native.Lerp(1000, 0.1, 1)
	Mem.O1 = native.Lerp(0.1, 0.7, 0.3)
	Mem.O2 = native.LerpClamped(1000, 0.1, 2)
	Mem.O3 = native.Remap(1, 7, 100, 0.3, 7)
	Mem.O4 = native.RemapClamped(1, 7, 100, 0.3, 9)
	Mem.S0 = native.RemapClamped(2, 2, 10, 20, 5)
	Mem.S1 = native.RemapClamped(2, 2, 10, 20, 1)
}

type FoldMod struct {
	play.Archetype `archetype:"name=FoldMod"`
}

func (*FoldMod) UpdateSequential() {
	Mem.O0 = native.Mod(7, 0.2)
	Mem.O1 = native.Mod(7, 5, 0.2)
	Mem.O2 = native.Mod(17, 5, 3)
	Mem.O3 = native.Mod(17.5)
}

type FoldSignUnlerp struct {
	play.Archetype `archetype:"name=FoldSignUnlerp"`
}

func (*FoldSignUnlerp) UpdateSequential() {
	x := Mem.A1 / Mem.N0
	Mem.O0 = (native.Sign(-3) + 1) * x
	Mem.O1 = native.Sign(0) * x
	Mem.O2 = (native.Unlerp(0, 2, 2) - 1) * x
	Mem.O3 = (native.UnlerpClamped(0, 2, 9) - 1) * x
	Mem.O4 = native.UnlerpClamped(0, 2, -9) * x
}

type F8LiteralZero struct {
	play.Archetype `archetype:"name=F8LiteralZero"`
}

func (*F8LiteralZero) UpdateSequential() {
	v := 0.0
	Mem.O0 = v * (Mem.N0 / Mem.N1)
}

type F8ExprZero struct {
	play.Archetype `archetype:"name=F8ExprZero"`
}

func (*F8ExprZero) UpdateSequential() {
	v := 0 * Mem.A0
	v *= Mem.N0 / Mem.N1
	Mem.O0 = v
}

type IfElseBothZero struct {
	play.Archetype `archetype:"name=IfElseBothZero"`
}

func (*IfElseBothZero) UpdateSequential() {
	z := k(5)
	if Mem.A0 > 0 {
		z = 0
	} else {
		z = 0
	}
	Mem.O0 = z * (Mem.A1 / Mem.N0)
}

type HelperOneReturn struct {
	play.Archetype `archetype:"name=HelperOneReturn"`
}

func (*HelperOneReturn) UpdateSequential() {
	zero := func() float64 { return 0 }
	Mem.O0 = zero() * (Mem.A1 / Mem.N0)
}

type HelperMultiReturn struct {
	play.Archetype `archetype:"name=HelperMultiReturn"`
}

func (*HelperMultiReturn) UpdateSequential() {
	pick := func(a float64) float64 {
		if a > 0 {
			return 0
		}
		return 0
	}
	z := pick(Mem.A0)
	Mem.O0 = z * (Mem.A1 / Mem.N0)
}

type HelperSwitchReturn struct {
	play.Archetype `archetype:"name=HelperSwitchReturn"`
}

func (*HelperSwitchReturn) UpdateSequential() {
	pick := func(a float64) float64 {
		switch a {
		case 1:
			return 0
		case 2:
			return 0
		default:
			return 0
		}
	}
	z := pick(Mem.N0)
	Mem.O0 = z * (Mem.A1 / Mem.N1)
}

type NestedEffectReturn struct {
	play.Archetype `archetype:"name=NestedEffectReturn"`
}

func (*NestedEffectReturn) UpdateSequential() {
	inner := func(a float64) float64 { return 0 }
	outer := func(a float64) float64 {
		Mem.S0 += a
		return inner(a)
	}
	Mem.O0 = outer(Mem.A0) * (Mem.A1 / Mem.N0)
}

type ConstCondChain struct {
	play.Archetype `archetype:"name=ConstCondChain"`
}

func (*ConstCondChain) UpdateSequential() {
	f := func(a float64) float64 {
		if a > 1 {
			return 5
		}
		return 0
	}
	g := func(a float64) float64 {
		if f(a) > 1 {
			return 7
		}
		return f(a)
	}
	h := func(a float64) float64 {
		if g(a) > 1 {
			return 7
		}
		return g(a)
	}
	Mem.O0 = h(0) * (Mem.A1 / Mem.N0)
}

type IfHidesPrefix struct {
	play.Archetype `archetype:"name=IfHidesPrefix"`
}

func (*IfHidesPrefix) UpdateSequential() {
	g := func(a float64) float64 {
		r := k(0)
		if a > 0 {
			r = 0
		}
		return r
	}
	f := func(a float64) float64 {
		if g(a) > 1 {
			return 5
		}
		return 0
	}
	Mem.O0 = f(Mem.A0) * (Mem.A1 / Mem.N0)
}

type LoopOnlyReturn struct {
	play.Archetype `archetype:"name=LoopOnlyReturn"`
}

func (*LoopOnlyReturn) UpdateSequential() {
	f := func(a float64) float64 {
		for {
			Mem.S0 += a
			return 0
		}
	}
	Mem.O0 = f(Mem.A0) * (Mem.A1 / Mem.N0)
}

type RangeFuncReturn struct {
	play.Archetype `archetype:"name=RangeFuncReturn"`
}

func (*RangeFuncReturn) UpdateSequential() {
	each := func(yield func() bool) { _ = yield() }
	f := func() float64 {
		for range each {
			return 0
		}
		return 5
	}
	Mem.O0 = f() * (Mem.A1 / Mem.N0)
}

type ShortCircuitOr struct {
	play.Archetype `archetype:"name=ShortCircuitOr"`
}

func (*ShortCircuitOr) UpdateSequential() {
	z := k(1)
	if Mem.A0 > 0 || k(1) > 0 {
		z = 0
	}
	Mem.O0 = z * (Mem.A1 / Mem.N0)
}

type ShortCircuitAndCarry struct {
	play.Archetype `archetype:"name=ShortCircuitAndCarry"`
}

func (*ShortCircuitAndCarry) UpdateSequential() {
	g := func(a float64) float64 {
		Mem.S0 += a
		return 0
	}
	c := k(1)
	z := k(0)
	if c > 0 && g(Mem.A0) > 1 {
		z = 5
	}
	Mem.O0 = z * (Mem.A1 / Mem.N0)
}

type NamedReturnAssign struct {
	play.Archetype `archetype:"name=NamedReturnAssign"`
}

func (*NamedReturnAssign) UpdateSequential() {
	g := func(a float64) float64 {
		Mem.S0 += a
		return 0
	}
	f := func(a float64) (r float64) {
		r = g(a)
		if r > 1 {
			return 5
		}
		return 0
	}
	Mem.O0 = f(Mem.A0) * (Mem.A1 / Mem.N0)
}

type NamedReturnBare struct {
	play.Archetype `archetype:"name=NamedReturnBare"`
}

func (*NamedReturnBare) UpdateSequential() {
	f := func(a float64) (r float64) {
		if a > 0 {
			return
		}
		return
	}
	Mem.O0 = f(Mem.A0) * (Mem.A1 / Mem.N0)
}

type WhileConstCond struct {
	play.Archetype `archetype:"name=WhileConstCond"`
}

func (*WhileConstCond) UpdateSequential() {
	z, c := k(0), k(0)
	for c > 1 {
		z = 5
	}
	Mem.O0 = z * (Mem.A1 / Mem.N0)
}

type AddMinusZero struct {
	play.Archetype `archetype:"name=AddMinusZero"`
}

func (*AddMinusZero) UpdateSequential() {
	f := func(a float64) float64 {
		if a > 0 {
			return 0
		}
		return 0
	}
	Mem.O0 = 1 / (f(Mem.A0) + -Mem.N0)
	Mem.O1 = 1 / (f(1) + -Mem.N0)
	v := k(0)
	Mem.O2 = 1 / (v + Mem.A1)
}

type LateZeroSpill struct {
	play.Archetype `archetype:"name=LateZeroSpill"`
}

func (*LateZeroSpill) UpdateSequential() {
	c := k(3)
	f := func(a float64) float64 {
		if a > 0 {
			return 3
		}
		return 3
	}
	c = f(Mem.A0)
	Mem.O0 = (c - 3) * (Mem.A1 / Mem.N0)
}

type CheckedDivide struct {
	play.Archetype `archetype:"name=CheckedDivide"`
}

func (*CheckedDivide) UpdateSequential() {
	h := func(i int) float64 {
		_ = 7 / (i*i + 1)
		return 0
	}
	Mem.O0 = h(int(Mem.N0)) * (Mem.A1 / Mem.N1)
}

type CheckedHelper struct {
	play.Archetype `archetype:"name=CheckedHelper"`
}

func (*CheckedHelper) UpdateSequential() {
	arr := [4]float64{Mem.A0, Mem.A1, 1, 2}
	h := func(i int) float64 {
		v := arr[i]
		_ = v
		return 0
	}
	z := h(int(Mem.N0))
	Mem.O0 = h(int(Mem.N0)) * (Mem.A1 / Mem.N1)
	Mem.O1 = z * (Mem.A1 / Mem.N1)
}

type TupleConst struct {
	play.Archetype `archetype:"name=TupleConst"`
}

func (*TupleConst) UpdateSequential() {
	z := k(0)
	h := func(a float64) (float64, float64) { Mem.S0 += a; return 0, 1 }
	m, q := h(Mem.A0)
	if m > q {
		z = 5
	}
	Mem.O0 = z * (Mem.A1 / Mem.N0)
}

type PtrFieldSet struct {
	play.Archetype `archetype:"name=PtrFieldSet"`
}

func (*PtrFieldSet) UpdateSequential() {
	type pair struct{ x, y float64 }
	g := func(a float64) float64 { Mem.S0 += a; return 0 }
	z := k(0)
	q := &pair{2, 1}
	q.x = g(Mem.A0)
	if q.x > q.y {
		z = 5
	}
	Mem.O0 = z * (Mem.A1 / Mem.N0)
}

type LiteralDirect struct {
	play.Archetype `archetype:"name=LiteralDirect"`
}

func (*LiteralDirect) UpdateSequential() {
	type pair struct{ x, y float64 }
	g := func(a float64) float64 { Mem.S0 += a; return 0 }
	z := k(0)
	if (pair{g(Mem.A0), 1}).x > 1 {
		z = 5
	}
	Mem.O0 = z * (Mem.A1 / Mem.N0)
}

type NewVar struct {
	play.Archetype `archetype:"name=NewVar"`
}

func (*NewVar) UpdateSequential() {
	g := func(a float64) float64 { Mem.S0 += a; return 0 }
	z := k(0)
	q := new(float64)
	*q = g(Mem.A0)
	if *q > 1 {
		z = 5
	}
	Mem.O0 = z * (Mem.A1 / Mem.N0)
}

type BoolTwoExit struct {
	play.Archetype `archetype:"name=BoolTwoExit"`
}

func (*BoolTwoExit) UpdateSequential() {
	z := k(0)
	h := func(a float64) bool {
		if a > 0 {
			return true
		}
		return true
	}
	if h(Mem.A0) {
		z = 0
	} else {
		z = 3
	}
	Mem.O0 = z * (Mem.A1 / Mem.N0)
}

type LoopKeptAfterStep struct {
	play.Archetype `archetype:"name=LoopKeptAfterStep"`
}

func (*LoopKeptAfterStep) UpdateSequential() {
	z := k(5)
	q := k(0)
	c := k(1)
	for c > 0 {
		z = 0
		break
	}
	if q > 0 {
		Mem.O1 = 1
	}
	Mem.O0 = z * (Mem.A1 / Mem.N0)
}

type PtrOuterSet struct {
	play.Archetype `archetype:"name=PtrOuterSet"`
}

func (*PtrOuterSet) UpdateSequential() {
	o := k(5)
	h := func(p *float64) float64 { *p = Mem.A0; return 0 }
	Mem.O0 = h(&o) * (Mem.A1 / Mem.N0)
	Mem.O1 = o
}

type TupleCalls struct {
	play.Archetype `archetype:"name=TupleCalls"`
}

func (*TupleCalls) UpdateSequential() {
	g := func(a float64) float64 { Mem.S0 += a; return 0 }
	z := k(0)
	h := func(a float64) (float64, float64) { return g(a), 1 }
	m, q := h(Mem.A0)
	if m > q {
		z = 5
	}
	Mem.O0 = z * (Mem.A1 / Mem.N0)
}

type NegDiv struct {
	play.Archetype `archetype:"name=NegDiv"`
}

func (*NegDiv) UpdateSequential() {
	h := func(a float64) float64 { Mem.S0 += a; return 0 }
	Mem.O0 = Mem.A1 / -h(Mem.A0)
}

type ReturnFieldDirect struct {
	play.Archetype `archetype:"name=ReturnFieldDirect"`
}

func (*ReturnFieldDirect) UpdateSequential() {
	h := func(a float64) sonolus.Vec2 { Mem.S0 += a; return sonolus.NewVec2(0, 1) }
	z := k(0)
	if h(Mem.A0).X > 0 {
		z = 5
	}
	Mem.O0 = z * (Mem.A1 / Mem.N0)
	Mem.O1 = h(Mem.A0).X * (Mem.A1 / Mem.N0)
}

type DotEffect struct {
	play.Archetype `archetype:"name=DotEffect"`
}

func (*DotEffect) UpdateSequential() {
	h := func(a float64) sonolus.Vec2 { Mem.S0 += a; return sonolus.NewVec2(0, 0) }
	Mem.O0 = h(Mem.A0).Dot(sonolus.NewVec2(1, 1)) * (Mem.A1 / Mem.N0)
	q := k(0)
	if h(Mem.A0).Dot(sonolus.NewVec2(1, 1)) > 0 {
		q = 1
	}
	Mem.O1 = q * (Mem.A1 / Mem.N0)
}

type OuterCount struct {
	play.Archetype `archetype:"name=OuterCount"`
}

func (*OuterCount) UpdateSequential() {
	n := k(0)
	next := func() float64 { n++; return 0 }
	Mem.O0 = next() * (Mem.A1 / Mem.N0)
	Mem.O1 = next() * (Mem.A1 / Mem.N0)
	Mem.O2 = n
}

type ChainDead struct {
	play.Archetype `archetype:"name=ChainDead"`
}

func (*ChainDead) UpdateSequential() {
	n := Mem.A0
	next := func() float64 { n += 1; return 0 }
	Mem.O0 = next() * (Mem.A1 / Mem.N0)
	Mem.O1 = next() * (Mem.A1 / Mem.N0)
}

type LoopSelf struct {
	play.Archetype `archetype:"name=LoopSelf"`
}

func (*LoopSelf) UpdateSequential() {
	z := k(5)
	h := func() float64 { z += 1; return 0 }
	for i := 0; i < 2; i++ {
		Mem.O0 = h() * (Mem.A1 / Mem.N0)
	}
}

type IdxVar struct {
	play.Archetype `archetype:"name=IdxVar"`
}

func (*IdxVar) UpdateSequential() {
	arr := [2]float64{5, 0}
	i := 1
	Mem.O0 = arr[i] * (Mem.A1 / Mem.N0)
}

type IdxEffectIf struct {
	play.Archetype `archetype:"name=IdxEffectIf"`
}

func (*IdxEffectIf) UpdateSequential() {
	arr := [2]float64{5, 0}
	g := func(a float64) int { Mem.S0 += a; return 1 }
	q := k(0)
	if arr[g(Mem.A0)] > 1 {
		q = 1
	}
	Mem.O0 = q * (Mem.A1 / Mem.N0)
}

type MovedRead struct {
	play.Archetype `archetype:"name=MovedRead"`
}

func (*MovedRead) UpdateSequential() {
	s := Mem.A0
	next := func() float64 { s = s*3 + 1; return 0 }
	Mem.O0 = next()*(Mem.A1/Mem.N0) + s
}

type MovedReadTwice struct {
	play.Archetype `archetype:"name=MovedReadTwice"`
}

func (*MovedReadTwice) UpdateSequential() {
	q := Mem.A0
	z := k(5)
	h := func(a float64) float64 { z = a * 2; return 0 }
	Mem.O0 = h(q)*(Mem.A1/Mem.N0) + z*z
}

type MovedPastWrite struct {
	play.Archetype `archetype:"name=MovedPastWrite"`
}

func (*MovedPastWrite) UpdateSequential() {
	q := Mem.A0
	z := k(5)
	h := func() float64 { z = q; return 0 }
	Mem.O0 = h() * (Mem.A1 / Mem.N0)
	Mem.O1 = z + q
}

type MovedTwoSources struct {
	play.Archetype `archetype:"name=MovedTwoSources"`
}

func (*MovedTwoSources) UpdateSequential() {
	q := Mem.A0
	z := Mem.S1
	h := func() float64 { z = q * 2; return 0 }
	w := k(0)
	if Mem.S0 > 0 {
		w = h() * (Mem.A1 / Mem.N0)
	}
	Mem.O0 = w + z
}

type MovedLoopSelf struct {
	play.Archetype `archetype:"name=MovedLoopSelf"`
}

func (*MovedLoopSelf) UpdateSequential() {
	z := k(0)
	h := func() float64 { z = z*3 + 1; return 0 }
	t := k(0)
	for i := 0; i < 2; i++ {
		z = float64(i)
		t += h()*(Mem.A1/Mem.N0) + z
	}
	Mem.O0 = t
}

type MovedAfterFold struct {
	play.Archetype `archetype:"name=MovedAfterFold"`
}

func (*MovedAfterFold) UpdateSequential() {
	z := k(0)
	h := func() float64 { z = z*2 + 1; return 0 }
	w := h() * (Mem.A1 / Mem.N0)
	if Mem.S0 > 1 {
		z = z*2 + 1
	}
	Mem.O0 = w + z + w
}

type MovedDeadRead struct {
	play.Archetype `archetype:"name=MovedDeadRead"`
}

func (*MovedDeadRead) UpdateSequential() {
	q := Mem.A0
	z := k(5)
	h := func() float64 { z = q * 2; return 0 }
	d := k(0)
	_ = d
	w := h() * (Mem.A1 / Mem.N0)
	d = z + 1
	Mem.O0 = w + z
}

type MovedOtherStore struct {
	play.Archetype `archetype:"name=MovedOtherStore"`
}

func (*MovedOtherStore) UpdateSequential() {
	q := Mem.A0
	z := Mem.S1
	h := func() float64 { z = q * 2; return 0 }
	for i := 0; i < 2; i++ {
		z = z + h()*(Mem.A1/Mem.N0) + z
	}
	Mem.O0 = z
}

type MovedOtherGone struct {
	play.Archetype `archetype:"name=MovedOtherGone"`
}

func (*MovedOtherGone) UpdateSequential() {
	q := Mem.A0
	r := Mem.S1
	z := r + 1
	h := func() float64 { z = q * 2; return 0 }
	Mem.O1 = z
	w := h() * (Mem.A1 / Mem.N0)
	if Mem.S0 > 1 {
		r = q
	}
	Mem.O0 = w + z + w
	Mem.O2 = r
}

type MovedOtherDead struct {
	play.Archetype `archetype:"name=MovedOtherDead"`
}

func (*MovedOtherDead) UpdateSequential() {
	q := Mem.A0
	z := k(5)
	t := k(0)
	h := func() float64 { z = q * 2; return 0 }
	for i := 0; i < 2; i++ {
		t = t + h()*(Mem.A1/Mem.N0) + z
		z = z * 3
	}
	Mem.O0 = t
}

type MovedParam struct {
	play.Archetype `archetype:"name=MovedParam"`
}

func (*MovedParam) UpdateSequential() {
	q := Mem.A0
	z := k(5)
	h := func(a float64) float64 { z = a * 2; return 0 }
	x := h(q)
	y := x * (Mem.A1 / Mem.N0)
	Mem.O0 = y + z
}

type MovedInputAfter struct {
	play.Archetype `archetype:"name=MovedInputAfter"`
}

func (*MovedInputAfter) UpdateSequential() {
	q := k(0)
	q = Mem.A0
	s := k(5)
	h := func() float64 { s = q * 2; return 0 }
	w := h() * (Mem.A1 / Mem.N0)
	q = Mem.S0
	Mem.O0 = w + s
	Mem.O1 = q * q
}

type MovedInputChanged struct {
	play.Archetype `archetype:"name=MovedInputChanged"`
}

func (*MovedInputChanged) UpdateSequential() {
	q := k(0)
	q = Mem.A0
	s := k(5)
	h := func() float64 { s = q * 2; return 0 }
	w := h() * (Mem.A1 / Mem.N0)
	if Mem.S0 > 0 {
		q = Mem.S1
	}
	Mem.O0 = w + s
	Mem.O1 = q * q
}

type MovedInputDead struct {
	play.Archetype `archetype:"name=MovedInputDead"`
}

func (*MovedInputDead) UpdateSequential() {
	q := k(0)
	q = Mem.A0
	s := k(5)
	h := func() float64 { s = q * 2; return 0 }
	Mem.O1 = q
	w := h() * (Mem.A1 / Mem.N0)
	if Mem.S0 > 0 {
		q = Mem.S1
	}
	Mem.O0 = w + s
}

type MovedPastRandom struct {
	play.Archetype `archetype:"name=MovedPastRandom"`
}

func (*MovedPastRandom) UpdateSequential() {
	q := Mem.A0
	z := k(5)
	h := func() float64 { z = q * 2; return 0 }
	w := h() * (Mem.A1 / Mem.N0)
	r := native.Random(0, 1)
	if r > 5 {
		w = 3
	}
	Mem.O0 = w + z
	Mem.O1 = q
}

type IdxWriteConst struct {
	play.Archetype `archetype:"name=IdxWriteConst"`
}

func (*IdxWriteConst) UpdateSequential() {
	t := [2]float64{5, Mem.A0}
	i := 0
	t[i] = 0
	Mem.O0 = t[i] * (Mem.A1 / Mem.N0)
}

type MovedPastLog struct {
	play.Archetype `archetype:"name=MovedPastLog"`
}

func (*MovedPastLog) UpdateSequential() {
	z := k(5)
	h := func() float64 { z = Mem.A0 * 2; return 0 }
	w := h() * (Mem.A1 / Mem.N0)
	native.DebugLog(1)
	Mem.O0 = w + z
}

type MovedPastCall struct {
	play.Archetype `archetype:"name=MovedPastCall"`
}

func (*MovedPastCall) UpdateSequential() {
	q := Mem.A0
	z := k(5)
	h := func() float64 { z = q * 2; return 0 }
	Mem.O0 = h()*(Mem.A1/Mem.N0) + native.Set(2000, 14, 1) + z
}

type plainPart struct{ X float64 }

type noData struct{}

func (*noData) add(x float64) float64 { return x + 1 }

type mixedWhole struct {
	K    float64
	Part plainPart
	List [2]plainPart
	Next *float64
	None noData
	Nils [2]noData
}

type RangeConstants struct {
	play.Archetype `archetype:"name=RangeConstants"`
}

func (*RangeConstants) UpdateSequential() {
	values, sum, last := [3]float64{0, 0, 2}, k(0), k(1)
	for i, value := range values {
		if value == 2 {
			last = float64(i) - 2
			break
		}
		sum += value*(Mem.A1/Mem.N0) + float64(i)
	}
	Mem.O0, Mem.O1 = sum, last*(Mem.A1/Mem.N0)
}

type PointerFieldAddr struct {
	play.Archetype `archetype:"name=PointerFieldAddr"`
}

func (*PointerFieldAddr) UpdateSequential() {
	whole, other := mixedWhole{Part: plainPart{Mem.A0}}, mixedWhole{}
	pt := func() *mixedWhole { return &whole }
	x := &pt().Part.X
	*x += 2
	Mem.O0 = whole.Part.X
	current := pt()
	add := func(x *float64, by float64) { current = &other; *x += by }
	add(&current.Part.X, 4)
	Mem.O1 = whole.Part.X
	key := &pt().K
	*key = 7
	Mem.O2 = whole.K
	i := int(Mem.A1) + 1
	element := &pt().List[i]
	element.X = 6
	Mem.O3 = whole.List[1].X
}

type recvOuter struct{ V plainPart }

func (v *plainPart) inc() float64 { v.X += 1; return v.X }

func (v *plainPart) twice() float64 { return v.X * 2 }

type RecvPointerField struct {
	play.Archetype `archetype:"name=RecvPointerField"`
}

func (*RecvPointerField) UpdateSequential() {
	o := recvOuter{V: plainPart{Mem.A0}}
	pt := func() *recvOuter { return &o }
	Mem.O0 = pt().V.inc()
	f := pt().V.inc
	Mem.O1 = f()
	Mem.O2 = o.V.X
}

type RecvMixedField struct {
	play.Archetype `archetype:"name=RecvMixedField"`
}

func (*RecvMixedField) UpdateSequential() {
	whole := mixedWhole{Part: plainPart{Mem.A0}}
	pt := func() *mixedWhole { return &whole }
	Mem.O0 = pt().Part.twice()
	Mem.O1 = pt().Part.inc()
	f := pt().Part.inc
	f()
	Mem.O2 = whole.Part.X
	i := int(Mem.A1) + 1
	whole.List[1].X = 7
	Mem.O3 = pt().List[i].inc()
	Mem.O4 = pt().None.add(1) + pt().Nils[i].add(2)
}

type CompoundCall struct {
	play.Archetype `archetype:"name=CompoundCall"`
}

func (*CompoundCall) UpdateSequential() {
	u := Mem.A0
	setU := func(a float64) float64 { u = a; return 1 }
	u += setU(Mem.A1)
	Mem.O0 = u
	v := sonolus.NewVec2(Mem.A0, 1)
	setX := func(a float64) float64 { v.X = a; return 1 }
	v.X -= setX(Mem.A1)
	Mem.O1 = v.X
	Mem.S0 = Mem.A0
	setS := func(a float64) float64 { Mem.S0 = a; return 1 }
	Mem.S0 += setS(Mem.A1)
}

type BlankClosure struct {
	play.Archetype `archetype:"name=BlankClosure"`
}

func (*BlankClosure) UpdateSequential() {
	f := func(x float64) float64 { return x + 1 }
	_ = f
	_ = k
	Mem.O0 = Mem.A0
}

type SpreadCall struct {
	play.Archetype `archetype:"name=SpreadCall"`
}

func (*SpreadCall) UpdateSequential() {
	pair := func(x float64) (float64, float64) { return x, 2 }
	join := func(x, y float64) float64 { return x*10 + y }
	sum := func(values ...float64) float64 {
		total := 0.0
		for _, value := range values {
			total += value
		}
		return total
	}
	Mem.O0 = join(pair(Mem.A0))
	Mem.O1 = math.Max(pair(Mem.A0))
	Mem.O2 = sum(pair(Mem.A0))
	Mem.O3 = min(pair(Mem.A0))
}

type linkedField struct {
	X    float64
	Next *float64
}

type linkedOuter struct{ V linkedField }

func (v *linkedField) inc() float64 { v.X += 1; return v.X }

type PointerCompound struct {
	play.Archetype `archetype:"name=PointerCompound"`
}

func (*PointerCompound) UpdateSequential() {
	o := linkedField{Mem.A0, nil}
	pt := func() *linkedField { return &o }
	pt().X += 1
	Mem.O0 = o.X
	pt().X++
	Mem.O1 = o.X
	nested := linkedOuter{V: linkedField{Mem.A0, nil}}
	outer := func() *linkedOuter { return &nested }
	Mem.O2 = outer().V.inc()
	Mem.O3 = nested.V.X
}

type MixedCompound struct {
	play.Archetype `archetype:"name=MixedCompound"`
}

func (*MixedCompound) UpdateSequential() {
	whole := mixedWhole{Part: plainPart{Mem.A0}}
	pt := func() *mixedWhole { return &whole }
	pt().Part.X++
	Mem.O0 = whole.Part.X
	i := int(Mem.A1) + 1
	pt().List[i].X = 5
	pt().List[i].X += whole.Part.X
	Mem.O1 = whole.List[1].X
	pt().List[0] = plainPart{11}
	Mem.O2 = whole.List[0].X
	pt().K += 7
	Mem.O3 = whole.K
}

type PointerIndex struct {
	play.Archetype `archetype:"name=PointerIndex"`
}

func (*PointerIndex) UpdateSequential() {
	values := [2]linkedField{{Mem.A0, nil}, {Mem.A1, nil}}
	pt := func() *[2]linkedField { return &values }
	i := int(Mem.A1)
	pt()[i].X -= 2
	pt()[0].X += pt()[i].X
	Mem.O0 = values[0].X
	x := &pt()[i].X
	*x += 10
	Mem.O1 = pt()[1].X
	Mem.O2 = pt()[i].inc()
}

func (v *linkedField) follow(other *linkedField) float64 { v = other; v.X += 1; return v.X }

type PointerRebind struct {
	play.Archetype `archetype:"name=PointerRebind"`
}

func (*PointerRebind) UpdateSequential() {
	a, b := linkedField{Mem.A0, nil}, linkedField{Mem.A1, nil}
	q := &a
	q = &b
	q.X += 1
	Mem.O0 = a.X
	Mem.O1 = b.X
	Mem.O2 = a.follow(&b)
	Mem.O3 = a.X
}

type LoopPointers struct {
	play.Archetype `archetype:"name=LoopPointers"`
}

func (*LoopPointers) UpdateSequential() {
	a, b := plainPart{Mem.A0}, plainPart{Mem.A1}
	p := &a
	for i := 0; i < 3; i++ {
		p.X += 1
		p = &b
	}
	Mem.O0, Mem.O1 = a.X, b.X
	c, d := linkedField{Mem.A0, nil}, linkedField{Mem.A1, nil}
	q := &c
	for range 3 {
		q.X += 1
		q = &d
	}
	Mem.O2, Mem.O3 = c.X, d.X
	// A pointer to an element keeps its index when the index changes.
	list := [3]plainPart{{1}, {2}, {3}}
	last := &list[0]
	for i := range 3 {
		last.X += 10
		last = &list[i]
	}
	Mem.O4 = list[0].X + list[1].X
}

type counter interface{ inc() float64 }

type LoopValues struct {
	play.Archetype `archetype:"name=LoopValues"`
}

func (*LoopValues) UpdateSequential() {
	a, b := linkedField{Mem.A0, nil}, linkedField{Mem.A1, nil}
	var value counter = &a
	call := a.inc
	for range 2 {
		value.inc()
		call()
		value = &b
		call = b.inc
	}
	Mem.O0, Mem.O1 = a.X, b.X
	first, second := sonolus.NewVarArray[float64](2), sonolus.NewVarArray[float64](2)
	first.Append(Mem.A0)
	second.Append(Mem.A1)
	list, sum := first, 0.0
	for range 3 {
		sum += list.Get(0)
		list = second
	}
	Mem.O2 = sum
	c, d := linkedField{Mem.A0, nil}, linkedField{Mem.A1, nil}
	for p, i := &c, 0; i < 3; i++ {
		p.X += 1
		p = &d
	}
	Mem.O3, Mem.O4 = c.X, d.X
}

type LoopReturns struct {
	play.Archetype `archetype:"name=LoopReturns"`
}

func (*LoopReturns) UpdateSequential() {
	a, b := linkedField{Mem.A0, nil}, linkedField{Mem.A1, nil}
	last := func() func() float64 {
		p := &a
		for i := range 3 {
			if i == 2 {
				return p.inc
			}
			p.X += 10
			p = &b
		}
		return a.inc
	}()
	last()
	Mem.O0, Mem.O1 = a.X, b.X
}

type LoopSort struct {
	play.Archetype `archetype:"name=LoopSort"`
}

func (*LoopSort) UpdateSequential() {
	list := sonolus.NewVarArray[float64](3)
	list.Append(3)
	list.Append(2)
	list.Append(1)
	a, b := plainPart{Mem.A0}, plainPart{Mem.A1}
	p := &a
	list.SortFunc(func(x, y float64) bool {
		p.X += 1
		p = &b
		return x < y
	})
	// Only the first comparison sees a; how many follow is up to the sort.
	Mem.O0, Mem.O1, Mem.O2 = a.X, min(b.X-Mem.A1, 1), list.Get(0)
}

type PointerSwap struct {
	play.Archetype `archetype:"name=PointerSwap"`
}

func (*PointerSwap) UpdateSequential() {
	a, b := plainPart{Mem.A0}, plainPart{Mem.A1}
	p, q := &a, &b
	p, q = q, p
	p.X += 2
	q.X += 1
	Mem.O0, Mem.O1 = a.X, b.X
	first, second := sonolus.NewVarArray[float64](1), sonolus.NewVarArray[float64](1)
	first.Append(Mem.A0)
	second.Append(Mem.A1)
	left, right := first, second
	left, right = right, left
	Mem.O2, Mem.O3 = left.Get(0), right.Get(0)
}

type PointerCompare struct {
	play.Archetype `archetype:"name=PointerCompare"`
}

func (*PointerCompare) UpdateSequential() {
	list := [3]plainPart{{1}, {2}, {3}}
	i := int(Mem.A0)
	p := &list[i]
	number := func(equal bool) float64 {
		if equal {
			return 1
		}
		return 0
	}
	Mem.O0 = number(p == &list[1])
	Mem.O1 = number(p == &list[2])
	Mem.O2 = number(p == &list[i])
	i++
	Mem.O3 = number(p == &list[i])
}

type LevelPointers struct {
	play.Archetype `archetype:"name=LevelPointers"`
}

func (*LevelPointers) UpdateSequential() {
	Pointers.First, Pointers.Second = plainPart{Mem.A0}, plainPart{Mem.A1}
	Pointers.Current, Pointers.Other = &Pointers.First, &Pointers.Second
	p := Pointers.Current
	for range 3 {
		p.X += 1
		p = Pointers.Other
	}
	Mem.O0, Mem.O1 = Pointers.First.X, Pointers.Second.X
	Pointers.First, Pointers.Second = plainPart{Mem.A0}, plainPart{Mem.A1 - 1}
	local := plainPart{Mem.A1}
	q := Pointers.Current
	if Mem.A0 > 0 {
		q = &local
	}
	Mem.O2, Mem.O3 = q.X, Pointers.First.X
}

type paired struct{ X, Y float64 }

type PointerGrid struct {
	play.Archetype `archetype:"name=PointerGrid"`
}

func (*PointerGrid) UpdateSequential() {
	grid := [2][2]plainPart{{{Mem.A0}, {Mem.A0}}, {{Mem.A0}, {Mem.A0}}}
	i := int(Mem.A1)
	p := &grid
	p[1][i].X += 1
	p[i][0].X += 2
	Mem.O0, Mem.O1 = grid[1][1].X, grid[1][0].X
	x := &p[i][i].X
	*x *= 2
	Mem.O2 = grid[1][1].X
	nodes := [2]paired{{1, 1}, {1, 1}}
	q := &nodes
	q[i].Y += 1
	Mem.O3 = nodes[1].Y
}

type ElementFields struct {
	play.Archetype `archetype:"name=ElementFields"`
}

func (*ElementFields) UpdateSequential() {
	list := [2]linkedField{{Mem.A0, nil}, {Mem.A0, nil}}
	i := int(Mem.A1)
	list[i].X += 1
	Mem.O0 = list[1].X
	list[i].X++
	Mem.O1 = list[1].X
	parts := [2]mixedWhole{}
	parts[i].List[i].X += 7
	Mem.O2 = parts[1].List[1].X
	outers := [2]linkedOuter{}
	outers[i].V.X += 9
	Mem.O3 = outers[1].V.X
	p := &parts
	p[i].Part.X += 2
	Mem.O4 = parts[1].Part.X
}

type PointerResults struct {
	play.Archetype `archetype:"name=PointerResults"`
}

func (*PointerResults) UpdateSequential() {
	a, b := plainPart{Mem.A0}, plainPart{Mem.A1}
	pick := func(first bool) (*plainPart, float64) {
		if first {
			return &a, 2
		}
		return &b, 5
	}
	p, x := pick(Mem.A0 > 0)
	p.X += x
	Mem.O0, Mem.O1 = a.X, b.X
	add := func(part *plainPart, x float64) { part.X += x }
	add(pick(Mem.A0 > 0))
	Mem.O2 = a.X
	add(pick(Mem.A0 < 0))
	Mem.O3 = b.X
}

type EmptyAddress struct {
	play.Archetype `archetype:"name=EmptyAddress"`
}

func (*EmptyAddress) UpdateSequential() {
	var none noData
	p := &none
	Mem.O0 = p.add(Mem.A0)
	whole := mixedWhole{}
	q := &whole.None
	Mem.O1 = q.add(Mem.A0)
	pt := func() *mixedWhole { return &whole }
	nils := &pt().Nils
	Mem.O2 = nils[int(Mem.A1)].add(Mem.A0)
	var adder interface{ add(float64) float64 } = &none
	Mem.O3 = adder.add(Mem.A0)
}

type LevelPointerFields struct {
	play.Archetype `archetype:"name=LevelPointerFields"`
}

// Only the target a pointer refers to has to be set.
func (*LevelPointerFields) UpdateSequential() {
	Pointers.Head.X, Pointers.Tail.X = Mem.A0, Mem.A1
	link := &Pointers.Head
	if Mem.A0 > Mem.A1 {
		link = Pointers.Link
	}
	value := &link.X
	*value += 1
	Mem.O0 = Pointers.Head.X
	Pointers.Link = &Pointers.Tail
	for i := range 3 {
		value := &link.X
		*value += 1
		if i == 1 {
			link = Pointers.Link
		}
	}
	Mem.O1, Mem.O2 = Pointers.Head.X, Pointers.Tail.X
}

type LoopEnds struct {
	play.Archetype `archetype:"name=LoopEnds"`
}

// Every loop ends in the pass whose variable is kept.
func (*LoopEnds) UpdateSequential() {
	zero := plainPart{}
	best, found := &zero, false
	for i := 0; i < 4 && !found; i++ {
		part := plainPart{Mem.A0 + float64(i)}
		if part.X > best.X+3 {
			best, found = &part, true
		}
	}
	Mem.O0 = best.X
	var first *plainPart
	for i := 0; first == nil && i < 4; i++ {
		part := plainPart{Mem.A1 + float64(i)}
		if part.X > 6 {
			first = &part
		}
	}
	if first != nil {
		Mem.O1 = first.X
	}
	last, state := &zero, 0
	for i := 0; state < 2 && i < 4; i++ {
		parts := [2]plainPart{{Mem.A0}, {Mem.A1}}
		if parts[i%2].X > last.X+3 {
			state = 2
			last = &parts[i%2]
		}
	}
	Mem.O2 = last.X
	next := &zero
	for i := 0; i < 4; i++ {
		part := plainPart{Mem.A0 + float64(i)}
		large := part.X > next.X+5
		if large {
			next = &part
		}
		if large {
			break
		}
	}
	Mem.O3 = next.X
}

type steppedField struct{ Step, X float64 }

func (v *steppedField) inc() float64 { v.X += v.Step; return v.X }

type AssertionFails struct {
	play.Archetype `archetype:"name=AssertionFails"`
}

func (*AssertionFails) UpdateSequential() {
	a, b := linkedField{Mem.A0, nil}, steppedField{1, Mem.A1}
	var value counter = &a
	if stepped, ok := value.(*steppedField); ok {
		stepped.X += 10
	}
	Mem.O0 = value.inc()
	stepped, ok := value.(*steppedField)
	if stepped == nil && !ok {
		Mem.O1 = 1
	}
	value = &b
	if stepped, ok := value.(*steppedField); ok {
		stepped.inc()
	}
	Mem.O2 = b.X
	Mem.O3 = 0
	for i := range 3 {
		if i == 1 {
			value = &a
		}
		if _, ok := value.(*linkedField); !ok {
			continue
		}
		Mem.O3 += 1
	}
}

func (part *plainPart) leave() *plainPart {
	Pointers.Current = &Pointers.Second
	part.X += 1
	return part
}

func currentPart() (*plainPart, float64) { return Pointers.Current, 1 }

type LevelPointerCopies struct {
	play.Archetype `archetype:"name=LevelPointerCopies"`
}

// Level memory points elsewhere before each value read from it is used.
func (*LevelPointerCopies) UpdateSequential() {
	Pointers.First, Pointers.Second = plainPart{Mem.A0}, plainPart{Mem.A1}
	Pointers.Current = &Pointers.First
	Pointers.Current.leave().X += 1
	Pointers.Current = &Pointers.First
	part, step := currentPart()
	Pointers.Current = &Pointers.Second
	part.X += step
	Pointers.Current = &Pointers.First
	leave := func(parts ...*plainPart) {
		Pointers.Current = &Pointers.Second
		parts[0].X += 1
	}
	leave(Pointers.Current)
	Pointers.Current = &Pointers.First
	func() {
		defer func(part *plainPart) { part.X += 1 }(Pointers.Current)
		Pointers.Current = &Pointers.Second
	}()
	Mem.O0 = Pointers.First.X
	Pointers.Current, Pointers.Other = &Pointers.First, &Pointers.Second
	Pointers.Current, Pointers.Other = Pointers.Other, Pointers.Current
	Pointers.Current.X += 1
	Pointers.Other.X += 3
	Mem.O1, Mem.O2 = Pointers.First.X, Pointers.Second.X

	Pointers.Head.X, Pointers.Tail.X = Mem.A0, Mem.A1
	Pointers.Link = &Pointers.Head
	link := Pointers.Link
	var later *linkedField
	if Mem.A0 < Mem.A1 {
		later = Pointers.Link
	}
	Pointers.Link = &Pointers.Tail
	link.X += 1
	later.X += 1
	Pointers.Counter = &Pointers.Head
	switch counter := Pointers.Counter.(type) {
	case *linkedField:
		Pointers.Counter = &Pointers.Tail
		counter.X += 1
	}
	Mem.O3, Mem.O4 = Pointers.Head.X, Pointers.Tail.X
}

type chained struct {
	X    float64
	Next *chained
}

type SelfPointer struct {
	play.Archetype `archetype:"name=SelfPointer"`
}

func (*SelfPointer) UpdateSequential() {
	last := chained{Mem.A1, nil}
	first := chained{Mem.A0, &last}
	sum := 0.0
	for item := &first; item != nil; item = item.Next {
		sum += item.X
		item.X += 1
	}
	Mem.O0, Mem.O1, Mem.O2 = sum, first.X, last.X
}

type gauge interface{ read() float64 }

type reading struct{ X, Y float64 }

func (v reading) read() float64 { return v.X + v.Y }

func raised(v reading) float64 { v.X += 1; return v.X }

type LoopStorage struct {
	play.Archetype `archetype:"name=LoopStorage"`
}

func (*LoopStorage) UpdateSequential() {
	var value gauge
	sum := 0.0
	for i := range 4 {
		sum += raised(reading{float64(i), 0})
		if i == 1 {
			value = reading{Mem.A0, Mem.A1}
		}
	}
	Mem.O0, Mem.O1 = value.read(), sum
}

type ownership struct {
	Part  *plainPart
	Count float64
}

type LevelWholeValues struct {
	play.Archetype `archetype:"name=LevelWholeValues"`
}

func (*LevelWholeValues) UpdateSequential() {
	Pointers.First.X, Pointers.Second.X = Mem.A0, Mem.A1
	owner := ownership{&Pointers.First, 1}
	Pointers.Owner = owner
	Pointers.Owner.Part.X += 1
	Pointers.Owners[0] = ownership{&Pointers.Second, 2}
	Pointers.Owners[1] = Pointers.Owner
	copied := Pointers.Owners[0]
	copied.Part.X += 2
	copied.Count = 9
	Pointers.Owners[0].Count = 3
	Pointers.Parts = [2]*plainPart{&Pointers.First, &Pointers.Second}
	for index, part := range Pointers.Parts {
		part.X += float64(index + 1)
		Pointers.Parts[1] = nil
	}
	Mem.O0, Mem.O1 = Pointers.First.X, Pointers.Second.X
	Mem.O2 = Pointers.Owners[0].Count*10 + Pointers.Owners[1].Count
	Mem.O3 = copied.Count
}

type shownPart struct {
	Value gauge
	Count float64
}

func truths(values ...bool) float64 {
	total := 0.0
	for _, value := range values {
		total *= 2
		if value {
			total += 1
		}
	}
	return total
}

type PointerComparisons struct {
	play.Archetype `archetype:"name=PointerComparisons"`
}

func (*PointerComparisons) UpdateSequential() {
	Pointers.Owner = ownership{&Pointers.First, 1}
	copied := Pointers.Owner
	Mem.O0 = truths(copied == Pointers.Owner, copied == ownership{&Pointers.First, 1}, copied == ownership{&Pointers.Second, 1})
	Pointers.Owner.Part = &Pointers.Second
	Mem.O0 = Mem.O0*8 + truths(copied == Pointers.Owner, copied != Pointers.Owner, ownership{nil, 1} == Pointers.Owner)
	first, second := plainPart{Mem.A0}, plainPart{Mem.A0}
	left, right := ownership{&second, 1}, ownership{&first, 1}
	parts := [2]*plainPart{&second, nil}
	Mem.O1 = truths(left == right, parts == [2]*plainPart{&first, nil}, left == copied)
	left.Part, parts[0] = &first, &first
	Mem.O1 = Mem.O1*8 + truths(left == right, parts == [2]*plainPart{&first, nil}, left != right)
	var value, other gauge = reading{Mem.A0, 1}, reading{Mem.A1, 1}
	Mem.O2 = truths(value == other, shownPart{value, 1} == shownPart{other, 1})
	other = reading{Mem.A0, 1}
	Mem.O2 = Mem.O2*4 + truths(value == other, shownPart{value, 1} == shownPart{other, 1})
	Pointers.Counter = &Pointers.Head
	link := Pointers.Counter
	Mem.O3 = truths(link == Pointers.Counter)
	Pointers.Counter = &Pointers.Tail
	Mem.O3 = Mem.O3*2 + truths(link == Pointers.Counter)
	single := [1]*plainPart{&second}
	single[0] = &first
	Mem.O4 = truths(single == [1]*plainPart{&first}) * 10
	switch single {
	case [1]*plainPart{&second}:
		Mem.O4 += 1
	case [1]*plainPart{&first}:
		Mem.O4 += 2
	}
}

type AssignmentOrder struct {
	play.Archetype `archetype:"name=AssignmentOrder"`
}

func (*AssignmentOrder) UpdateSequential() {
	first, second := plainPart{Mem.A0}, plainPart{Mem.A1}
	part := &first
	part, part.X = &second, 7
	Mem.O0, Mem.O1 = first.X, second.X
	owner := ownership{&first, 1}
	owner, owner.Part.X = ownership{part, 2}, 8
	owner, part = ownership{&first, 3}, owner.Part
	part.X += 1
	left, right := ownership{&first, 1}, ownership{&second, 2}
	left, right = right, left
	left.Part.X += 10
	Mem.O2, Mem.O3 = first.X, second.X
	owners := &Pointers.Owners
	owners[0], owners[1] = ownership{&Pointers.First, 1}, ownership{&Pointers.Second, 2}
	owners[0], owners[1] = owners[1], owners[0]
	Mem.O4 = owners[0].Count*100 + left.Count*10 + right.Count
}

type TypeSwitchNil struct {
	play.Archetype `archetype:"name=TypeSwitchNil"`
}

func (*TypeSwitchNil) UpdateSequential() {
	first := linkedField{Mem.A0, nil}
	Mem.O0 = 0
	var value counter
	for i := range 3 {
		if i == 1 {
			value = &first
		}
		switch link := value.(type) {
		case *linkedField:
			Mem.O1 = link.inc()
			value = nil
		case nil:
			Mem.O0 += 1
		}
	}
	Pointers.Counter = nil
	switch Pointers.Counter.(type) {
	case nil:
		Mem.O2 = 1
	default:
		Mem.O2 = 2
	}
	switch value.(type) {
	case *linkedField:
		Mem.O3 = 1
	default:
		Mem.O3 = 2
	}
	switch value.(type) {
	case *linkedField:
		Mem.O4 = 0
	}
	Mem.O4 = 1
}

type TypeSwitchCopies struct {
	play.Archetype `archetype:"name=TypeSwitchCopies"`
}

func (*TypeSwitchCopies) UpdateSequential() {
	first, second := linkedField{Mem.A0, nil}, linkedField{Mem.A1, nil}
	var value counter = &first
	switch link := value.(type) {
	case *linkedField:
		value = &second
		link.X += 1
		link = &second
		link.X += 1
	}
	Mem.O0, Mem.O1 = first.X, second.X
	var shown gauge = reading{Mem.A0, 0}
	switch current := shown.(type) {
	case reading:
		shown = reading{Mem.A1, 0}
		Mem.O2 = current.X
		current.X = 9
	}
	Mem.O3 = shown.read()
	plain := reading{Mem.A0, 0}
	switch current := any(plain).(type) {
	case reading:
		plain.X = 9
		Mem.O4 = current.X
	}
}

type RangePointers struct {
	play.Archetype `archetype:"name=RangePointers"`
}

func (*RangePointers) UpdateSequential() {
	first, second := linkedField{Mem.A0, nil}, linkedField{Mem.A1, nil}
	links := [2]*linkedField{&first, &second}
	for index, link := range links {
		links[1] = &first
		link.X += float64(index + 1)
	}
	var last *linkedField
	for _, last = range links {
		last.X += 1
	}
	last.X += 2
	Mem.O0, Mem.O1 = first.X, second.X
	sum := 0.0
	for _, value := range [2]counter{&second, &first} {
		sum += value.inc()
	}
	Mem.O2 = sum
}

type ring struct {
	Link  *linkedField
	Count float64
}

type PointerReads struct {
	play.Archetype `archetype:"name=PointerReads"`
}

func (*PointerReads) UpdateSequential() {
	Pointers.Head.X, Pointers.Tail.X = Mem.A0, Mem.A1
	Pointers.Rings[0].Link, Pointers.Rings[1].Link = &Pointers.Head, &Pointers.Tail
	current := &Pointers.Rings[1]
	if Mem.A0 < Mem.A1 {
		current = &Pointers.Rings[0]
	}
	link, whole := current.Link, *current
	current.Link = &Pointers.Tail
	link.X += 1
	whole.Link.X += 2
	Mem.O0, Mem.O1 = Pointers.Head.X, Pointers.Tail.X
}

func shiftLinks(index int, links ...*linkedField) float64 {
	for i, link := range links {
		link.X += float64(i + 1)
	}
	links[index].X += 2
	links[index] = links[0]
	links[index].X += 10
	return replaced(index, links...) + links[1].X - links[0].X
}

func replaced(index int, links ...*linkedField) float64 {
	links[index], links[0] = links[0], links[index]
	links[0] = links[1]
	return links[0].inc()
}

func advance(parts ...*plainPart) {
	for _, part := range parts {
		part.X += 1
	}
}

type VariadicPointers struct {
	play.Archetype `archetype:"name=VariadicPointers"`
}

func (*VariadicPointers) UpdateSequential() {
	first, second := linkedField{Mem.A0, nil}, linkedField{Mem.A1, nil}
	part := plainPart{1}
	Mem.O2 = shiftLinks(int(Mem.A1), &first, &second)
	advance(&part, &part)
	Mem.O0, Mem.O1 = first.X, second.X
	Mem.O3 = replaced(int(Mem.A1), &first, &second) + part.X - 3
}

type LoopVariables struct {
	play.Archetype `archetype:"name=LoopVariables"`
}

func (*LoopVariables) UpdateSequential() {
	first := plainPart{Mem.A0}
	last := &first
	for i := range 3 {
		current := plainPart{Mem.A1 + float64(i)}
		last = &current
	}
	Mem.O0 = last.X
	best, found := &first, false
	for i := 0; i < 3 && !found; i++ {
		current := plainPart{Mem.A1 + float64(i)}
		if current.X > best.X {
			best, found = &current, true
			current.X += 1
		}
	}
	Mem.O2 = best.X
	best = &first
	for i := 0; i < 3; i++ {
		current := plainPart{Mem.A1 + float64(i)}
		if i == 0 {
			best = &current
			break
		}
	}
	Mem.O1 = best.X
	sum := 0.0
	for i := range 3 {
		best = &first
		for step := range 2 {
			current := plainPart{Mem.A1 + float64(i)}
			if step == i {
				best = &current
				break
			}
		}
		sum += best.X
	}
	Mem.O3 = sum + 3
	counted := 9
	index := &counted
	for i := 0; ; i++ {
		index = &i
		if i == 4 {
			break
		}
	}
	Mem.O4 = float64(*index)
}

type ContainerSearch struct {
	play.Archetype `archetype:"name=ContainerSearch"`
}

func (*ContainerSearch) UpdateSequential() {
	list := sonolus.NewVarArray[float64](4)
	list.Append(3)
	list.Append(5)
	list.Append(5)
	if list.Contains(Mem.A1) && !list.Contains(4) {
		Mem.O0 = 1
	}
	Mem.O1, Mem.O2, Mem.O3 = float64(list.Index(Mem.A1)), float64(list.Index(4)), float64(list.LastIndex(Mem.A1))
}

type ContainerPop struct {
	play.Archetype `archetype:"name=ContainerPop"`
}

func (*ContainerPop) UpdateSequential() {
	list := sonolus.NewVarArray[float64](3)
	list.Append(1)
	list.Append(Mem.A0)
	list.Append(Mem.A1)
	Mem.O0 = list.Pop()
	last := list.Pop()
	list.Append(9)
	Mem.O1, Mem.O2 = last, list.Get(0)
	Mem.O3 = list.Pop() + 2*list.Pop()
	Mem.O4 = float64(list.Len()) + 1
}

type SharedPart struct {
	play.Archetype `archetype:"name=SharedPart"`
	X              float64                   `archetype:"shared"`
	Next           sharedLink                `archetype:"shared"`
	Items          sonolus.VarArray[float64] `archetype:"shared,cap=4"`
}

type sharedLink interface{ value() float64 }

func (part *SharedPart) value() float64 { return part.X }

func (part *SharedPart) UpdateSequential() { part.X = 0 }

func sharedPart(index int) *SharedPart {
	return (sonolus.EntityRef[SharedPart]{Index: float64(index)}).Get()
}

func sharedParts() sonolus.VarArray[*SharedPart] {
	parts := sonolus.NewVarArray[*SharedPart](3)
	parts.Append(sharedPart(1))
	parts.Append(sharedPart(2))
	return parts
}

type ContainerViews struct {
	play.Archetype `archetype:"name=ContainerViews"`
}

func (*ContainerViews) UpdateSequential() {
	sharedPart(1).X, sharedPart(2).X, sharedPart(3).X = Mem.A0, Mem.A1, 7
	parts := sharedParts()
	Mem.O0 = parts.Get(1).X
	first := parts.RemoveAt(0)
	Mem.O1 = first.X
	parts.Append(sharedPart(3))
	parts.SortFunc(func(a, b *SharedPart) bool { return a.X > b.X })
	parts.Get(0).X += 1
	Mem.O2 = sharedPart(3).X
	sharedPart(3).X = 7
	Mem.O3 = parts.Get(0).X
	Mem.O4 = parts.Pop().X
}

type EntityViewSwap struct {
	play.Archetype `archetype:"name=EntityViewSwap"`
}

func (*EntityViewSwap) UpdateSequential() {
	sharedPart(1).X, sharedPart(2).X = Mem.A0, Mem.A1
	first, second := sharedPart(1), sharedPart(2)
	first, second = second, first
	Mem.O0, Mem.O1 = first.X, second.X
	first.X = 9
	Mem.O2 = sharedPart(2).X
}

func (part *SharedPart) add(x float64) { part.X += x }

type EntityViewMethod struct {
	play.Archetype `archetype:"name=EntityViewMethod"`
}

func (*EntityViewMethod) UpdateSequential() {
	sharedPart(1).X, sharedPart(2).X = Mem.A0, Mem.A1
	part := sharedPart(1)
	add := part.add
	part = sharedPart(2)
	add(4)
	Mem.O0, Mem.O1 = sharedPart(1).X, sharedPart(2).X
	func() {
		defer part.add(3)
		part = sharedPart(1)
	}()
	Mem.O2, Mem.O3 = sharedPart(1).X, sharedPart(2).X
}

type looseLink struct{ X float64 }

func (link *looseLink) value() float64 { return link.X }

type EntityViewAssign struct {
	play.Archetype `archetype:"name=EntityViewAssign"`
}

func (*EntityViewAssign) UpdateSequential() {
	sharedPart(1).X, sharedPart(2).X = Mem.A0, Mem.A1
	sharedPart(1).Next, sharedPart(2).Next = nil, nil
	part := sharedPart(1)
	part, part.X, part.Next = sharedPart(2), 9, sharedPart(2)
	Mem.O0, Mem.O1 = sharedPart(1).X+10*part.X, sharedPart(1).Next.value()

	pair, at := [2]*SharedPart{sharedPart(1), sharedPart(2)}, int(Mem.A0)-3
	pair[at], pair[at].X = pair[1], 4
	Mem.O2, Mem.O3 = sharedPart(1).X, pair[0].X
}

type EntityViewElement struct {
	play.Archetype `archetype:"name=EntityViewElement"`
}

func (*EntityViewElement) UpdateSequential() {
	sharedPart(1).X, sharedPart(2).X = Mem.A0, Mem.A1
	views, calls := [3]*SharedPart{sharedPart(1), sharedPart(1), sharedPart(1)}, 0
	next := func() int { calls++; return calls - 1 }
	views[next()] = sharedPart(2)
	at := int(Mem.A0) - 2
	at, views[at] = 2, sharedPart(2)
	Mem.O0, Mem.O1 = float64(calls), views[0].X
	Mem.O2, Mem.O3 = views[1].X, views[at].X
}

type EntityViewItems struct {
	play.Archetype `archetype:"name=EntityViewItems"`
}

func (*EntityViewItems) UpdateSequential() {
	sharedPart(1).Items.Clear()
	sharedPart(2).Items.Clear()
	part := sharedPart(1)
	items := part.Items
	push := part.Items.Append
	part = sharedPart(2)
	items.Append(Mem.A0)
	push(Mem.A1)
	part.Items.Append(7)
	Mem.O0, Mem.O1 = float64(sharedPart(1).Items.Len()), float64(sharedPart(2).Items.Len())
	Mem.O2, Mem.O3 = sharedPart(1).Items.Get(0), items.Get(1)
}

type EntityViewRange struct {
	play.Archetype `archetype:"name=EntityViewRange"`
}

func (*EntityViewRange) UpdateSequential() {
	sharedPart(1).X, sharedPart(2).X, sharedPart(3).X = Mem.A0, Mem.A1, 9
	views := [2]*SharedPart{sharedPart(1), sharedPart(2)}
	for i, view := range views {
		views[1] = sharedPart(3)
		view.X += float64(i) + 1
	}
	Mem.O0, Mem.O1, Mem.O2 = sharedPart(1).X, sharedPart(2).X, sharedPart(3).X
	last := sharedPart(1)
	for _, last = range views {
	}
	Mem.O3 = last.X
}

type RangeVariables struct {
	play.Archetype `archetype:"name=RangeVariables"`
}

func (*RangeVariables) UpdateSequential() {
	var kept [3]*float64
	for i, value := range [3]float64{Mem.A0, Mem.A1, 7} {
		value += float64(i)
		kept[i] = &value
	}
	Mem.O0, Mem.O1, Mem.O2 = *kept[0], *kept[1], *kept[2]
	Mem.O3 = rangeVariablesGotoSum()
	Pointers.First, Pointers.Second = plainPart{Mem.A0}, plainPart{Mem.A1}
	for i, part := range [2]*plainPart{&Pointers.First, &Pointers.Second} {
		value := part.X + float64(i)
		kept[i] = &value
	}
	Mem.O4 = *kept[0]*10 + *kept[1]
}

func rangeVariablesGotoSum() float64 {
	sum := 0.0
outer:
	for i, row := range [2][2]float64{{1, 2}, {4, 3}} {
		repeats := 0
	again:
		for _, value := range row {
			if value == Mem.A0 && repeats > 0 {
				continue outer
			}
			sum = sum*10 + value
		}
		if repeats <= i {
			repeats++
			goto again
		}
	}
	return sum
}

type RangeTargets struct {
	play.Archetype `archetype:"name=RangeTargets"`
}

func (*RangeTargets) UpdateSequential() {
	numbers, others := [3]float64{Mem.A0, Mem.A1, 7}, [3]float64{}
	var kept [4]float64
	i := 3
	for i, kept[i] = range numbers {
	}
	Mem.O0 = kept[0]*100 + kept[1]*10 + kept[3]
	current, sum := &numbers, 0.0
	for _, value := range current {
		current, numbers[2] = &others, 1
		sum = sum*10 + value
	}
	Mem.O1 = sum
	Pointers.First, Pointers.Second = plainPart{Mem.A0}, plainPart{Mem.A1}
	Pointers.Parts = [2]*plainPart{&Pointers.First, &Pointers.Second}
	for i, part := range &Pointers.Parts {
		Pointers.Parts[1] = &Pointers.First
		part.X += float64(i) + 1
	}
	Mem.O2, Mem.O3 = Pointers.First.X, Pointers.Second.X
	Pointers.Owners = [2]ownership{{&Pointers.First, Mem.A0}, {&Pointers.Second, Mem.A1}}
	owners, at := [3]ownership{}, 2
	for at, owners[at] = range Pointers.Owners {
	}
	Mem.O4 = owners[2].Count
}

type RangeFuncValues struct {
	play.Archetype `archetype:"name=RangeFuncValues"`
}

func (*RangeFuncValues) UpdateSequential() {
	pairs := func(yield func(int, float64) bool) { _ = yield(0, Mem.A0) && yield(1, Mem.A1) && yield(2, 7) }
	count, sum := 0.0, 0.0
	for range pairs {
		count++
	}
	for _ = range pairs {
		count += 10
	}
	for i := range pairs {
		sum += float64(i)
	}
	Mem.O0, Mem.O1 = count, sum
	var kept [4]float64
	i := 3
	for i, kept[i] = range pairs {
	}
	Mem.O2, Mem.O3 = kept[0]*100+kept[1]*10+kept[2], kept[3]
	sum = 0
	for _, value := range pairs {
		if value == Mem.A1 {
			goto next
		}
		sum += value
	next:
		sum *= 10
	}
	Mem.O4 = sum
}

type RangeFuncNested struct {
	play.Archetype `archetype:"name=RangeFuncNested"`
}

func (*RangeFuncNested) UpdateSequential() {
	find := func(limit float64) float64 {
		for a := range iterators.Upto(Mem.A0) {
			for b := range iterators.Upto(a) {
				if a*b > limit {
					return a*10 + b
				}
			}
		}
		return -1
	}
	Mem.O0, Mem.O1 = find(Mem.A1), find(100)
	rows := func(yield func(float64) bool) {
	next:
		for row := 0.0; row < 3; row++ {
			for range 2 {
				if !yield(row) {
					return
				}
				if row == 1 {
					continue next
				}
			}
		}
	}
	sum := 0.0
next:
	for i := 1.0; i < 4; i++ {
		for row := range rows {
			sum = sum*2 + row + i
			if row == i {
				continue next
			}
		}
	}
	Mem.O2 = sum
}

type RangeFuncExits struct {
	play.Archetype `archetype:"name=RangeFuncExits"`
}

func (*RangeFuncExits) UpdateSequential() {
	Mem.O4 = 0
	count := func(yield func(float64) bool) {
		defer func() { Mem.O4 = Mem.O4*4 + 1 }()
		for i := 1.0; i <= Mem.A0; i++ {
			if !yield(i) {
				Mem.O4 = Mem.O4*4 + 2
				return
			}
		}
	}
	double := func(yield func(float64) bool) {
		for value := range count {
			if !yield(value * 2) {
				Mem.O4 = Mem.O4*4 + 3
				break
			}
		}
	}
	find := func(limit float64) (found float64) {
		for value := range double {
			for other := range iterators.Upto(value) {
				if value+other > limit {
					return value*10 + other
				}
			}
		}
		return -1
	}
	Mem.O0 = find(Mem.A1)
	Mem.O1 = find(100)
	named := func() (result float64) {
		for value := range func(yield func(float64) bool) { yield(Mem.A1); result *= 10 } {
			return value + 1
		}
		return -1
	}
	Mem.O2 = named()
	sum := 0.0
outer:
	for i := 1.0; i < 5; i++ {
		for value := range count {
			sum = sum*2 + value
			if i == 3 {
				break outer
			}
			if value == i {
				continue outer
			}
		}
	}
	for value := range count {
		if value == 2 {
			goto done
		}
		sum += 1000
	}
	sum = -1
done:
	Mem.O3 = sum
}

func half[T int | float64](x T) float64 { return float64(x / 2) }

type ratio[T int | float64] struct{ Top, Bottom T }

func (r ratio[T]) whole() T { return r.Top / r.Bottom }

type GenericDivision struct {
	play.Archetype `archetype:"name=GenericDivision"`
}

// An integer division truncates in generic code too, also when both operands are
// constants.
func (g *GenericDivision) UpdateSequential() {
	Mem.O0 = half(7)
	Mem.O1 = half(7.0)
	Mem.O2 = float64(ratio[int]{-7, 2}.whole())
	table := [4]float64{Mem.A0, Mem.A1, 2, 1}
	Mem.O3 = table[ratio[int]{3, 2}.whole()]
	Mem.O4 = ratio[float64]{3, 2}.whole()
}

type backlog struct {
	Size  float64
	Items sonolus.VarArray[float64]
}

func grow(b backlog) backlog {
	b.Size++
	return b
}

type UnsetTargets struct {
	play.Archetype `archetype:"name=UnsetTargets"`
}

// A container field or a function variable without a value can be copied.
func (u *UnsetTargets) UpdateSequential() {
	first := backlog{Size: Mem.A0}
	second := grow(first)
	Mem.O0 = second.Size
	second.Items = sonolus.NewVarArray[float64](2)
	second.Items.Append(Mem.A1)
	first = second
	Mem.O1 = first.Items.Get(0)
	var picked backlog
	chosen := &picked
	if Mem.A0 > 2 {
		chosen = &first
	}
	Mem.O2 = grow(*chosen).Size
	var scale func(float64) float64
	if Mem.A0 > 10 {
		scale = func(x float64) float64 { return x * 2 }
	}
	kept := scale
	Mem.O3 = 7
	if Mem.A0 > 10 {
		Mem.O3 = kept(Mem.A1)
	}
	Mem.O4 = 8
}

type figure interface{ area() float64 }

type square struct{ Side float64 }

func (s *square) area() float64 { return s.Side * s.Side }

type strip struct{ Long, Wide float64 }

func (s *strip) area() float64 { return s.Long * s.Wide }

func figureOf(size float64) (result figure) {
	result = &square{size}
	if size > 4 {
		return
	}
	defer func() { result = &strip{size, 10} }()
	return result
}

func scaleOf(size float64) (scale func(float64) float64) {
	scale = func(x float64) float64 { return x + size }
	defer func() {
		if size > 4 {
			scale = func(x float64) float64 { return x * 10 }
		}
	}()
	return scale
}

type NamedResults struct {
	play.Archetype `archetype:"name=NamedResults"`
}

// The name of an interface or function result is the result itself.
func (n *NamedResults) UpdateSequential() {
	Mem.O0 = figureOf(Mem.A0).area()
	Mem.O1 = figureOf(Mem.A1).area()
	Mem.O2 = scaleOf(Mem.A0)(1)
	Mem.O3 = scaleOf(Mem.A1)(1)
	last := func() (result figure) {
		defer func() { result = &strip{Mem.A1, 2} }()
		return &square{Mem.A0}
	}
	Mem.O4 = last().area()
}

type frame struct {
	Corner *square
	Shape  figure
	Depth  float64
}

func scribble(size float64) float64 {
	first, second := square{size}, strip{size, size}
	for i := 0; i < 2; i++ {
		first.Side += second.Long
		second.Wide += first.Side
	}
	return first.area() + second.area()
}

type OuterTargets struct {
	play.Archetype `archetype:"name=OuterTargets"`
}

// What a closure stores in a variable outside it keeps its values after the
// call, with everything it points to.
func (o *OuterTargets) UpdateSequential() {
	box := &frame{Corner: &square{1}, Depth: 2}
	set := func() { box = &frame{Corner: &square{Mem.A0}, Shape: &strip{Mem.A1, 2}, Depth: Mem.A1} }
	set()
	unused := scribble(Mem.A0)
	Mem.O0 = box.Corner.Side*10 + box.Depth
	func() {
		next := &frame{Depth: Mem.A0}
		box = next
		next.Corner = &square{Mem.A1}
	}()
	unused += scribble(Mem.A1)
	Mem.O1 = box.Corner.Side + box.Depth
	total := 0.0
	for i := 0; i < 2; i++ {
		func() {
			defer func() { box = &frame{Shape: &strip{float64(i) + Mem.A0, 10}, Depth: 1} }()
			unused += scribble(Mem.A0)
		}()
		unused += scribble(Mem.A1)
		total += box.Shape.area() + box.Depth
	}
	Mem.O2 = total - 29
	scale := func(x float64) float64 { return x }
	func() {
		corner := &square{Mem.A1}
		scale = func(x float64) float64 { return x * corner.Side }
	}()
	unused += scribble(Mem.A0)
	Mem.O3 = scale(Mem.A0)
	Mem.O4 = 9
	if unused == 0 {
		Mem.O4 = 0
	}
}

func pairOf(first, second float64) sonolus.VarArray[float64] {
	pair := sonolus.NewVarArray[float64](3)
	pair.Append(first)
	pair.Append(second)
	return pair
}

func weigh(weights ...float64) func(float64) float64 {
	return func(x float64) float64 { return x*weights[0] + weights[1] }
}

type OuterFunctions struct {
	play.Archetype `archetype:"name=OuterFunctions"`
}

// So does what a stored function uses without naming it: the container of a
// method value or an iterator, and the elements of a variadic parameter.
func (o *OuterFunctions) UpdateSequential() {
	count := func() int { return 0 }
	func() {
		single := sonolus.NewVarArray[float64](3)
		single.Append(Mem.A0)
		count = single.Len
	}()
	unused := pairOf(Mem.A0, 7).Get(1) + scribble(Mem.A0)
	Mem.O0 = float64(count())
	total := func() float64 { return 0 }
	func() {
		values := pairOf(Mem.A0, Mem.A1).Values()
		total = func() float64 {
			sum := 0.0
			for value := range values {
				sum = sum*2 + value
			}
			return sum
		}
	}()
	unused += pairOf(7, Mem.A1).Get(0) + scribble(Mem.A1)
	Mem.O1 = total() + Mem.A1
	line := weigh(1, 0)
	func() {
		slope := Mem.A0 * 2
		line = weigh(slope, Mem.A1)
	}()
	unused += scribble(Mem.A0)
	Mem.O2 = line(Mem.A1)
	near, far := pairOf(Mem.A0, 1), pairOf(Mem.A1, 2)
	read := near.Get
	first := 0.0
	for i := 0; i < 3; i++ {
		first += read(0)
		read = far.Get
	}
	Mem.O3 = first
	var pick func(int) float64
	for i := 0; i < 2; i++ {
		if pick != nil {
			Mem.O4 = pick(0) * 10
		}
		pick = far.Get
	}
	Mem.O4 += read(1)*4 + unused*0
}

func scaled(scale func(float64) float64, x float64) float64 {
	if scale == nil {
		return -1
	}
	return scale(x)
}

func doubled(size float64) func(float64) float64 {
	if size > 4 {
		return func(x float64) float64 { return x * 2 }
	}
	return nil
}

type NilFunctions struct {
	play.Archetype `archetype:"name=NilFunctions"`
}

// A function variable can be nil and can be compared with nil.
func (n *NilFunctions) UpdateSequential() {
	Mem.O0 = scaled(doubled(Mem.A1), 5)
	Mem.O1 = scaled(doubled(Mem.A0), 5)
	var step func(float64) float64
	if Mem.A0 > 2 {
		step = func(x float64) float64 { return x + Mem.A0 }
	}
	if step != nil && step(1) > 3 {
		Mem.O2 = step(10)
	}
	var unset func(float64) float64
	if unset != nil {
		Mem.O2 = unset(1)
	}
	step = nil
	if step == nil || step(1) > 3 {
		Mem.O3 = 9
	}
	Mem.O4 = scaled(nil, 1)
	for i := 0; i < 3; i++ {
		if nil == step {
			step = doubled(Mem.A1)
			continue
		}
		Mem.O4 += step(float64(i))
	}
}

// swing leaves locals behind that belonged to its own variables.
func swing(size float64) float64 {
	points := [3]paired{{size, 1}, {2, size}, {3, 4}}
	near, far := &points[0], &points[1]
	for i := 0; i < 2; i++ {
		near, far = &points[i], &points[i+1]
	}
	return near.X + far.Y
}

type backed struct{ Part *paired }

type LoopFunctions struct {
	play.Archetype `archetype:"name=LoopFunctions"`
}

// What a pass stores is right whatever the locals of the pass were used for
// before the loop.
func (l *LoopFunctions) UpdateSequential() {
	pair := pairOf(Mem.A0, Mem.A1)
	total := func() float64 { return 0 }
	one, two := paired{1, 2}, paired{3, 4}
	mark := &one
	unused, totals, marks := swing(Mem.A0), 0.0, 0.0
	for i := 0; i < 2; i++ {
		marks += mark.X
		func() {
			values := pair.Values()
			total = func() float64 {
				sum := 0.0
				for value := range values {
					sum = sum*2 + value
				}
				return sum
			}
		}()
		unused += swing(Mem.A1)
		totals = totals*10 + total()
		mark = &two
	}
	Mem.O0 = totals
	Mem.O1 = marks + unused*0
	// The inner loop stores what the variable starts with in every outer pass.
	reads, doubles := 0.0, 0.0
	for i := 0; i < 2; i++ {
		made := pairOf(Mem.A0+float64(i), Mem.A1)
		part := plainPart{Mem.A1 + float64(i)}
		read := made.Get
		twice := part.twice
		for j := 0; j < 2; j++ {
			reads += read(j)
			doubles += twice()
			read = made.Get
			twice = part.twice
		}
	}
	// The flag ends the loop in the pass that finds something.
	first := paired{Mem.A0, 1}
	found, done := &first, false
	for i := 0; i < 4 && !done; i++ {
		next := paired{Mem.A1 + float64(i), 2}
		hit := next.X > found.X
		if hit {
			found = &next
		}
		done = done || hit
	}
	Mem.O2 = (found.X*10+found.Y)*10000 + reads*100 + doubles
	// Every pass stores the pointer again, although not what it leads to first.
	kept := &backed{Part: &paired{}}
	for i := 0; i < 2; i++ {
		current := &backed{Part: &paired{Mem.A0, 1}}
		kept = current
		current.Part = &paired{Mem.A0 + float64(i), Mem.A1}
	}
	Mem.O3 = kept.Part.X*10 + kept.Part.Y
	// What an earlier pass stored can no longer be reached once the pointer is new.
	sums := 0.0
	for i := range 3 {
		before, after := paired{Mem.A0 + float64(i), 1}, paired{Mem.A1 + float64(i), 2}
		latest := &backed{Part: &before}
		if i != 1 {
			for range 2 {
				latest = &backed{Part: &after}
			}
		}
		sums = sums*10 + latest.Part.X
		if i == 1 {
			for range 2 {
				latest = &backed{Part: &after}
			}
		}
		sums = sums*10 + latest.Part.Y
	}
	Mem.O4 = sums
}

type CopiedFunctions struct {
	play.Archetype `archetype:"name=CopiedFunctions"`
}

// Each copy of a function variable keeps the receiver it was given.
func (c *CopiedFunctions) UpdateSequential() {
	near, far := plainPart{Mem.A0}, plainPart{Mem.A1}
	pair, other := pairOf(Mem.A0, 1), pairOf(Mem.A1, 2)
	twice := func() float64 { return 0 }
	read := func(int) float64 { return 0 }
	for range 2 {
		twice = near.twice
		read = pair.Get
	}
	kept := twice
	first := read
	for range 2 {
		twice = far.twice
		first = other.Get
	}
	Mem.O0, Mem.O1 = kept(), twice()
	Mem.O2, Mem.O3 = read(0), first(0)
}

type DistinctFunctions struct {
	play.Archetype `archetype:"name=DistinctFunctions"`
}

// Functions that differ only in the function or the container they keep are
// different functions.
func (d *DistinctFunctions) UpdateSequential() {
	twice := func(step func(float64) float64) func(float64) float64 {
		return func(x float64) float64 { return step(step(x)) }
	}
	add := func(x float64) float64 { return x + Mem.A0 }
	near, far := pairOf(Mem.A0, 1), pairOf(Mem.A1, 2)
	change := twice(add)
	values := near.Values()
	order := near.Values()
	if Mem.A1 > Mem.A0 {
		change = twice(func(x float64) float64 { return x * Mem.A1 })
		values = far.Values()
		order = near.ValuesReversed()
	}
	Mem.O0 = change(2)
	digits := 0.0
	for value := range values {
		digits = digits*10 + value
	}
	for value := range order {
		digits = digits*10 + value
	}
	Mem.O1 = digits
	// Every pass stores the same function.
	totals := 0.0
	for range 2 {
		totals = totals*10 + change(1)
		change = twice(add)
	}
	Mem.O2 = totals
}

type DeferredArguments struct {
	play.Archetype `archetype:"name=DeferredArguments"`
	Kept           float64 `archetype:"memory"`
}

// The arguments of a deferred call are evaluated at the defer statement.
func (d *DeferredArguments) UpdateSequential() {
	near, far := plainPart{Mem.A0}, plainPart{Mem.A1}
	part := &near
	read := near.twice
	pair := pairOf(Mem.A0, 1)
	kept := backed{Part: &paired{Mem.A0, 1}}
	defer func(part *plainPart, read func() float64, pair sonolus.VarArray[float64], kept backed) {
		Mem.O0, Mem.O1 = part.X, read()
		Mem.O2, Mem.O3 = pair.Get(0), kept.Part.X
	}(part, read, pair, kept)
	d.Kept = Mem.A1
	defer func(d *DeferredArguments) { Mem.O4 = d.Kept }(d)
	d.Kept = Mem.A0
	part = &far
	read = far.twice
	pair = pairOf(Mem.A1, 2)
	kept.Part = &paired{Mem.A1, 2}
}

type VariadicFunctions struct {
	play.Archetype `archetype:"name=VariadicFunctions"`
}

// The functions of a variadic parameter can be called and stored by index.
func (v *VariadicFunctions) UpdateSequential() {
	Mem.O0 = func(index int, steps ...func(float64) float64) float64 {
		step := steps[index]
		return steps[0](1)*100 + step(2)
	}(int(Mem.A0)-2, func(x float64) float64 { return x + Mem.A0 }, func(x float64) float64 { return x * Mem.A1 })
	func(stores ...func(float64)) {
		if stores[1] != nil {
			stores[1](7)
		}
	}(func(x float64) { Mem.O1 = x }, func(x float64) { Mem.O2 = x })
	// The parameter keeps the arguments when their variables change later.
	step := func(x float64) float64 { return x + Mem.A0 }
	table := [1]func(float64) float64{step}
	list, other := sonolus.NewVarArray[float64](1), sonolus.NewVarArray[float64](1)
	list.Append(Mem.A0)
	other.Append(Mem.A1)
	if Mem.A0 > Mem.A1 {
		list = other
	}
	func(steps ...func(float64) float64) {
		step = math.Abs
		Mem.O3 = steps[0](1)
	}(step)
	func(tables ...[1]func(float64) float64) {
		table[0] = step
		Mem.O3 = Mem.O3*10 + tables[0][0](1)
	}(table)
	read := func(lists ...sonolus.VarArray[float64]) func() float64 {
		return func() float64 { return lists[0].Get(0) }
	}(list)
	list = other
	Mem.O4 = read()
}

type ForwardedArguments struct {
	play.Archetype `archetype:"name=ForwardedArguments"`
}

// "f(values...)" shares the elements with the caller, whatever their type.
func (*ForwardedArguments) UpdateSequential() {
	Mem.O0 = forwarded(3, 1, 2)
	func(parts ...*SharedPart) {
		func(parts ...*SharedPart) { parts[0] = parts[1] }(parts...)
		if parts[0] == parts[1] {
			Mem.O1 = 1
		}
	}(sharedPart(1), sharedPart(2))
	func(tables ...[2]func(float64) float64) {
		func(tables ...[2]func(float64) float64) { tables[0][0] = tables[0][1] }(tables...)
		Mem.O2 = tables[0][0](Mem.A0)
	}([2]func(float64) float64{math.Abs, func(x float64) float64 { return x * 2 }})
}

func forwarded(count int, values ...float64) float64 {
	if count == 0 {
		return values[0]*10 + values[1]
	}
	return forwarded(count-1, values...) + 1
}

type AssignedContainers struct {
	play.Archetype `archetype:"name=AssignedContainers"`
}

func (*AssignedContainers) UpdateSequential() {
	list, other := sonolus.NewVarArray[float64](1), sonolus.NewVarArray[float64](1)
	list.Append(Mem.A0)
	other.Append(Mem.A1)
	func(lists ...sonolus.VarArray[float64]) {
		lists[0] = other
		Mem.O0 = lists[0].Get(0)
		lists[0], lists[1] = lists[1], lists[0]
		Mem.O0 = Mem.O0*10 + lists[1].Get(0)
	}(list, list)
	func(lists ...sonolus.VarArray[float64]) {
		for _, item := range [1]sonolus.VarArray[float64]{other} {
			lists[0] = item
		}
		Mem.O1 = lists[0].Get(0)
	}(list)
	Mem.O2 = assignedList(list, other)
	Mem.O3 = list.Get(0)
}

func assignedList(lists ...sonolus.VarArray[float64]) float64 {
	assignedListAssign(lists...)
	return lists[0].Get(0)
}

func assignedListAssign(lists ...sonolus.VarArray[float64]) {
	lists[0] = lists[1]
}

type GenericElements struct {
	play.Archetype `archetype:"name=GenericElements"`
}

// The elements of a generic array can be functions.
func (*GenericElements) UpdateSequential() {
	Mem.O0 = movedElement([2]func(float64) float64{math.Abs, func(x float64) float64 { return x * Mem.A1 }})(Mem.A0)
	near, far := pairOf(Mem.A0, 1), pairOf(Mem.A1, 2)
	digits := 0.0
	for value := range movedElement([2]func(func(float64) bool){near.Values(), far.Values()}) {
		digits = digits*10 + value
	}
	Mem.O1 = digits
}

func movedElement[T any](values [2]T) T {
	values[0] = values[1]
	return values[0]
}

type ReusedParameters struct {
	play.Archetype `archetype:"name=ReusedParameters"`
}

// ":=" can assign a parameter. The variable of the caller stays as it was.
func (*ReusedParameters) UpdateSequential() {
	near, far := plainPart{Mem.A0}, plainPart{Mem.A1}
	part := &near
	Mem.O0 = func(part *plainPart) float64 {
		part, scale := &far, 10.0
		return part.X * scale
	}(part)
	Mem.O1 = part.X
}

type PointerArguments struct {
	play.Archetype `archetype:"name=PointerArguments"`
}

// A parameter keeps the pointer it was given when the variable changes later.
func (*PointerArguments) UpdateSequential() {
	near, far := plainPart{Mem.A0}, plainPart{Mem.A1}
	part := &near
	read := func(part *plainPart) func() float64 { return func() float64 { return part.X } }(part)
	change := func() { part = &far }
	Mem.O0 = part.after(change)
	Mem.O1 = read()
	Mem.O3 = part.X
	first, second := backed{Part: &paired{Mem.A0, 1}}, backed{Part: &paired{Mem.A1, 2}}
	link := &first
	Mem.O2 = func(link *backed, change func()) float64 {
		change()
		return link.Part.X
	}(link, func() { link = &second })
}

func (p *plainPart) after(change func()) float64 {
	change()
	return p.X
}

type spot struct{ X, Y float64 }

func (s *spot) get() float64  { return s.X }
func (s *spot) set(x float64) { s.X = x }
func (s spot) sum() float64 {
	s.X *= 10
	return s.X + s.Y
}

type sized struct {
	Size float64
	spot
}

type framed struct {
	Margin float64
	sized
}

type linked struct {
	*spot
	Size float64
}

type getter interface{ get() float64 }

func getFrom[T getter](value T) float64 { return value.get() }

type EmbeddedMethods struct {
	play.Archetype `archetype:"name=EmbeddedMethods"`
}

// A method of an embedded struct or pointer takes the embedded field, not the
// struct around it.
func (*EmbeddedMethods) UpdateSequential() {
	frame := framed{7, sized{8, spot{Mem.A0, 1}}}
	frame.set(frame.get() + 1)
	Mem.O0 = frame.sum()*100 + frame.Margin*10 + frame.Size
	near, far := spot{Mem.A0, 1}, spot{Mem.A1, 2}
	links := [2]linked{{&near, 7}, {&far, 8}}
	index := 0
	if Mem.A1 > 4 {
		index = 1
	}
	set := links[index].set
	links[index].spot = &near
	set(links[index].get() + 6)
	Mem.O1 = far.X
	defer func() { Mem.O2 = near.X }()
	defer links[index].set(4)
}

type EmbeddedReceivers struct {
	play.Archetype `archetype:"name=EmbeddedReceivers"`
}

// Interfaces, type parameters and method expressions find such a method too.
func (*EmbeddedReceivers) UpdateSequential() {
	frame := framed{7, sized{8, spot{Mem.A0, 1}}}
	link := linked{&spot{Mem.A1, 2}, 9}
	var value getter = &frame
	Mem.O0 = value.get()
	if Mem.A1 > 4 {
		value = link
	}
	Mem.O1 = value.get()
	Mem.O2 = getFrom(&frame)*10 + getFrom(link)
	Mem.O3 = (*framed).get(&frame)*100 + linked.sum(link)
}

type Timed struct {
	Time float64 `archetype:"memory"`
}

func (t *Timed) advance(x float64) float64 {
	t.Time += x
	return t.Time
}

type Placed struct {
	Lane float64 `archetype:"memory"`
	Seen float64 `archetype:"shared"`
	Timed
}

func (p *Placed) move(x float64) { p.Lane = p.advance(x) * 10 }
func (p *Placed) see(x float64)  { p.Seen = x + 1 }

type StartedBase struct {
	play.Archetype `archetype:"abstract"`
	Start          float64 `archetype:"memory"`
}

func (s *StartedBase) begin(x float64) { s.Start = x }

type EmbeddedMixins struct {
	StartedBase    `archetype:"base"`
	play.Archetype `archetype:"name=EmbeddedMixins"`
	Placed
}

// A method of a base or a mixin takes that part of the archetype.
func (e *EmbeddedMixins) UpdateSequential() {
	e.begin(Mem.A0)
	e.move(Mem.A1)
	Mem.O0 = e.advance(1)
	Mem.O1 = e.Lane
	Mem.O2 = e.Start
}

type anchor struct{ Spot *spot }

func (a anchor) sum() float64 { return a.Spot.X*10 + a.Spot.Y }

type anchored struct {
	Size float64
	anchor
}

type storedMemory struct {
	sonolus.LevelMemoryResource
	Near, Far spot
	Link      linked
	Held      anchored
}

var stored = storedMemory{}

func (s *spot) leave() float64 {
	stored.Link.spot = &stored.Far
	return s.X
}

type EmbeddedMemory struct {
	play.Archetype `archetype:"name=EmbeddedMemory"`
}

// The struct can also be in level memory, and the archetype can be another
// entity.
func (*EmbeddedMemory) UpdateSequential() {
	stored.Near, stored.Far = spot{Mem.A0, 1}, spot{Mem.A1, 2}
	stored.Link, stored.Held = linked{&stored.Near, 7}, anchored{8, anchor{&stored.Far}}
	Mem.O0 = stored.Link.leave()
	Mem.O1 = stored.Link.get()
	Mem.O2 = stored.Held.sum()
	other := sonolus.EntityRef[EmbeddedMixins]{Index: 1}.Get()
	other.see(Mem.A0)
	Mem.O3 = other.Seen
}

type marked struct {
	Link *spot
	spot
}

type EmbeddedPromoted struct {
	play.Archetype `archetype:"name=EmbeddedPromoted"`
}

// A struct with a pointer promotes the fields of a plain struct embedded in it.
func (*EmbeddedPromoted) UpdateSequential() {
	far := spot{Mem.A0, 1}
	near := marked{&far, spot{Mem.A1, 2}}
	near.X += near.Link.X * 10
	Mem.O0 = near.X
	Mem.O1 = near.Y
	Mem.O2 = far.X
}

type Swung struct {
	Swing float64 `archetype:"memory"`
	Timed
}

func (s Swung) total() float64 { return s.Swing*10 + s.Time }

type MixinValues struct {
	play.Archetype `archetype:"name=MixinValues"`
	Rate           float64 `archetype:"memory"`
	Swung
}

// A mixin is also a value of its own type.
func (m *MixinValues) UpdateSequential() {
	m.Rate = 100
	m.Swung = Swung{Mem.A0, Timed{Mem.A1}}
	other := Swung{7, Timed{8}}
	other.advance(1)
	Mem.O0 = other.total()
	kept := &m.Timed
	kept.advance(1)
	Mem.O1 = m.total()
	m.Swung, other = other, m.Swung
	Mem.O2 = m.total()
	Mem.O3 = other.total()
	Mem.O4 = m.Rate
}

type EntityViewResults struct {
	play.Archetype `archetype:"name=EntityViewResults"`
	Items          sonolus.VarArray[float64] `archetype:"memory,cap=2"`
	X              float64                   `archetype:"shared"`
}

func stocked(index float64) *EntityViewResults {
	return sonolus.EntityRef[EntityViewResults]{Index: index}.Get()
}

func larger(a, b *EntityViewResults) (*EntityViewResults, float64) {
	if a.X > b.X {
		return a, b.X
	}
	return b, a.X
}

func (*EntityViewResults) UpdateSequential() {
	stocked(1).X, stocked(2).X = Mem.A0, Mem.A1
	view, rest := larger(stocked(1), stocked(2))
	view.X += 10
	Mem.O0, Mem.O1, Mem.O2 = stocked(1).X, stocked(2).X, rest
}

type DefineOrder struct {
	play.Archetype `archetype:"name=DefineOrder"`
}

// := with a variable that already exists assigns to it, in the order of =.
func (*DefineOrder) UpdateSequential() {
	first, second := plainPart{Mem.A0}, plainPart{Mem.A1}
	left, right := &first, &second
	left, right, step := right, left, 10.0
	left.X += step
	right.X += step * 2
	Mem.O0, Mem.O1 = first.X, second.X
	owner := ownership{&first, 1}
	owner, before := ownership{&second, 2}, owner
	before.Part.X += 100
	Mem.O2, Mem.O3 = first.X, before.Count*10+owner.Count
}
