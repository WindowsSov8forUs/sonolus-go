package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"

type Note struct {
	play.Archetype `archetype:"name=Note"`
	Value          float64 `archetype:"memory"`
}

func next(x float64) float64   { return x + 1 }
func double(x float64) float64 { return x * 2 }

func set[T any](value T, values ...T) { values[0] = value }

func (note *Note) Preprocess() {
	steps := [2]func(float64) float64{next, double}
	others := [2]func(float64) float64{double, next}
	steps[0], steps[1] = steps[1], steps[0]
	steps, others = others, steps
	for _, steps[0] = range others {
	}
	note.Value = steps[0](1)
}

func (note *Note) Initialize() {
	func(steps ...func(float64) float64) {
		steps[0], steps[1] = steps[1], steps[0]
		set(double, steps...)
		for _, steps[0] = range steps {
		}
		note.Value = steps[0](1)
	}(next, double)
}

func (note *Note) UpdateSequential() {
	steps, others := [2]func(float64) float64{next, double}, [2]func(float64) float64{double, next}
	copied := steps
	pointer := &copied
	note.Value = pointer[0](1) + others[0](1)
}

func main() {}
