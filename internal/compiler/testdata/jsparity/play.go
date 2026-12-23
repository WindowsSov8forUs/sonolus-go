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
