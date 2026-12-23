//go:build play

package main

import (
	"math"

	"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/native"
	"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"
)

type AaNegZero struct {
	play.Archetype `archetype:"name=AaNegZero"`
}

func (*AaNegZero) UpdateSequential() {
	for i := 0; i < 1; i++ {
		Mem.O0 = -float64(i)
	}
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
