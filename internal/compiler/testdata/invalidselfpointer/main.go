package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus"

type chained struct {
	X    float64
	Next *chained
}

type memory struct {
	sonolus.LevelMemoryResource
	First chained
}

var Memory = memory{}

func main() {}
