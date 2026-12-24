package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"

type Note struct {
	play.Archetype `archetype:"name=Note"`
}

func add(x float64) float64 { return x + 1 }

func pair() (func(float64) float64, func(float64) float64) { return add, add }

func chain(steps ...func(float64) float64) float64 {
	value := 0.0
	for _, step := range steps {
		value = step(value)
	}
	return value
}

func (*Note) Preprocess() { chain(pair()) }

func main() {}
