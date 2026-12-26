package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"

type holder struct{ F func(float64) float64 }

type Note struct {
	play.Archetype `archetype:"name=Note"`
	Value          float64 `archetype:"memory"`
}

func (note *Note) Preprocess() {
	h := holder{F: func(x float64) float64 { return x + 1 }}
	note.Value = h.F(1)
}

func (note *Note) Initialize() {
	var kept any = func(x float64) float64 { return x + 1 }
	note.Value = kept.(func(float64) float64)(1)
}

func main() {}
