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

type pointerMemory struct {
	sonolus.LevelMemoryResource
	First   plainPart    // slot 11
	Second  plainPart    // slot 12
	Current *plainPart   // slot 13
	Other   *plainPart   // slot 14
	Head    linkedField  // slots 15, 16
	Tail    linkedField  // slots 17, 18
	Link    *linkedField // slot 19
	Counter counter      // slots 20, 21

	Parts  [2]*plainPart // slots 22, 23
	Owner  ownership     // slots 24, 25
	Owners [2]ownership  // slots 26..29
	Rings  [2]ring       // slots 30..33
}

var Pointers = pointerMemory{}

func main() {}
