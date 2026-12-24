package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"

type part struct{ X float64 }

type Note struct {
	play.Archetype `archetype:"name=Note"`
	Value          float64 `archetype:"memory"`
}

// None of these loops is sure to end after the pointer was set.

func (note *Note) Preprocess() {
	first := part{}
	best, found := &first, false
	for i := range 3 {
		current := part{note.Value + float64(i)}
		if !found && current.X > best.X {
			best, found = &current, true
		}
	}
	note.Value = best.X
}

func (note *Note) Initialize() {
	first := part{}
	best, found := &first, false
	for i := 0; i < 3 && !found; i++ {
		current := part{note.Value + float64(i)}
		if current.X > best.X {
			best, found = &current, true
		}
		if current.X < 2 {
			found = false
		}
	}
	note.Value = best.X
}

func (note *Note) UpdateSequential() {
	first := part{}
	best, found := &first, false
	for i := 0; i < 3 && !found; i++ {
		current := part{note.Value + float64(i)}
		if current.X > best.X {
			best, found = &current, true
			found = current.X > 2
		}
	}
	note.Value = best.X
}

// The inner loop only ends early in the first pass of the outer one.
func (note *Note) Terminate() {
	stop := true
	for range 2 {
		first := part{}
		best := &first
		for i := range 3 {
			current := part{note.Value + float64(i)}
			if current.X > best.X {
				best = &current
			}
			if stop {
				break
			}
		}
		note.Value = best.X
		stop = false
	}
}

// The loop ends, but i goes on once more.
func (note *Note) UpdateParallel() {
	first := 9
	best, found := &first, false
	for i := 0; i < 3 && !found; i++ {
		if note.Value > float64(i) && *best > i {
			best, found = &i, true
		}
	}
	note.Value = float64(*best)
}

// The loop goes on when the first goto enters it.
func (note *Note) Touch() {
	first := part{}
	best, i, found := &first, 0, false
	if note.Value > 0 {
		goto again
	}
	found = true
again:
	note.Value += best.X
	{
		current := part{note.Value + float64(i)}
		best = &current
	}
	if i++; !found && i < 3 {
		goto again
	}
	note.Value += best.X
}

func main() {}
