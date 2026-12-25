package main

import (
	"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus"
	"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"
)

type part struct{ X float64 }

type value interface{ get() float64 }

func (p *part) get() float64 { return p.X }

type Note struct {
	play.Archetype `archetype:"name=Note"`
	Value          float64 `archetype:"memory"`
}

// A later pass has written each of these variables again when it is used.

func (note *Note) Preprocess() {
	first := part{}
	best := &first
	for i := range 3 {
		current := part{note.Value + float64(i)}
		if i == 1 {
			best = &current
		}
	}
	note.Value = best.X
}

func (note *Note) Initialize() {
	first := 9
	index := &first
	for i := 0; i < 3; i++ {
		if note.Value > float64(i) {
			index = &i
		}
	}
	note.Value = float64(*index)
}

func (note *Note) UpdateSequential() {
	read := func() float64 { return note.Value }
	for i := range 3 {
		current := note.Value + float64(i)
		current += 1
		if i == 1 {
			read = func() float64 { return current }
		}
	}
	note.Value = read()
}

func (note *Note) UpdateParallel() {
	var found value = &part{}
	for i := range 3 {
		current := part{note.Value + float64(i)}
		if i == 1 {
			found = &current
		}
	}
	note.Value = found.get()
}

func (note *Note) Touch() {
	first := part{}
	best := &first
	for i := range 3 {
		current := part{note.Value + float64(i)}
		for range 2 {
			if i == 1 {
				best = &current
			}
			note.Value += best.X
		}
	}
}

// The inner loop does not have to find anything in the later passes.
func (note *Note) Terminate() {
	first := part{}
	best := &first
	for range 3 {
		for i := range 3 {
			current := part{note.Value + float64(i)}
			if current.X > 5 {
				best = &current
				break
			}
		}
		note.Value += best.X
	}
}

type lane struct{ Values [3]float64 }

type linked struct {
	Values [3]float64
	Head   *part
}

type lanes struct {
	sonolus.LevelMemoryResource
	Left      lane
	Near, Far linked
}

var Lanes = lanes{}

type Slide struct {
	play.Archetype `archetype:"name=Slide"`
	Value          float64 `archetype:"memory"`
}

// An array in level memory is read in a loop, also through a pointer.
func (slide *Slide) UpdateSequential() {
	left := &Lanes.Left
	kept := &slide.Value
	for i, value := range left.Values {
		if i == 1 {
			kept = &value
		}
	}
	slide.Value = *kept
}

// So is one in a struct with a pointer field, when the target is chosen at runtime.
func (slide *Slide) UpdateParallel() {
	side := &Lanes.Near
	if slide.Value > 1 {
		side = &Lanes.Far
	}
	kept := &slide.Value
	for i, value := range side.Values {
		if i == 1 {
			kept = &value
		}
	}
	slide.Value = *kept
}

func main() {}
