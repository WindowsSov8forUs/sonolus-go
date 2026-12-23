package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus"

type levelMemory struct {
	sonolus.LevelMemoryResource
	A0 float64 // slot 0
	N0 float64 // slot 1
	S0 float64 // slot 2
	S1 float64 // slot 3
	O0 float64 // slot 4 (non-zero so AaNegZero's Set(2000, 4, -0) visits -0 before +0)
	O1 float64 // slot 5
	O2 float64 // slot 6
	O3 float64 // slot 7
	O4 float64 // slot 8
}

var Mem = levelMemory{}

func main() {}
