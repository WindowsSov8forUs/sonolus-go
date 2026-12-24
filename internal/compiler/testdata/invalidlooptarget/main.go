package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"

type part struct{ X float64 }

type Note struct {
	play.Archetype `archetype:"name=Note"`
	Value          float64 `archetype:"memory"`
}

func (note *Note) Preprocess() {
	first := part{1}
	last := &first
	for range 3 {
		current := part{note.Value}
		note.Value += last.X
		last = &current
	}
}

func main() {}
