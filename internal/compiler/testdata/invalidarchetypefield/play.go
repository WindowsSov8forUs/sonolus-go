package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"

type point struct{ X, Y float64 }

type Placed struct {
	Lane float64 `archetype:"memory"`
	Row  float64
}

type Note struct {
	play.Archetype `archetype:"name=Note"`
	Size           float64
	Spot           point
	Placed         `archetype:"memory"`
}

func (n *Note) Preprocess() {
	n.Size = 1
	n.Spot.X++
	n.Lane = n.Row
	placed := &n.Placed
	placed.Row = 1
}

func main() {}
