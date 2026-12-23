package main

import (
	"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus"
	"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"
)

type Note struct {
	play.Archetype `archetype:"name=Note"`
	Data           sonolus.VarArray[float64] `archetype:"data,cap=32"`
	Memory         sonolus.VarArray[float64] `archetype:"memory,cap=64"`
	Shared         [33]float64               `archetype:"shared"`
}

type BaseCapacity struct {
	play.Archetype `archetype:"abstract"`
	BaseData       [20]float64 `archetype:"data"`
	BaseMemory     [40]float64 `archetype:"memory"`
	BaseShared     [20]float64 `archetype:"shared"`
}

type DerivedDataOverflow struct {
	BaseCapacity   `archetype:"base"`
	play.Archetype `archetype:"name=DerivedDataOverflow"`
	MoreData       [13]float64 `archetype:"data"`
}

type DerivedMemoryOverflow struct {
	BaseCapacity   `archetype:"base"`
	play.Archetype `archetype:"name=DerivedMemoryOverflow"`
	MoreMemory     [25]float64 `archetype:"memory"`
}

type DerivedSharedOverflow struct {
	BaseCapacity   `archetype:"base"`
	play.Archetype `archetype:"name=DerivedSharedOverflow"`
	MoreShared     [13]float64 `archetype:"shared"`
}

func main() {}
