package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus"

type levelMemory struct {
	sonolus.LevelMemoryResource
	A0 float64 // slot 0
	A1 float64 // slot 1
	N0 float64 // slot 2
	N1 float64 // slot 3
	S0 float64 // slot 4
	S1 float64 // slot 5
	O0 float64 // slot 6
	O1 float64 // slot 7
	O2 float64 // slot 8
	O3 float64 // slot 9
	O4 float64 // slot 10
}

var Mem = levelMemory{}

func main() {}
