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
