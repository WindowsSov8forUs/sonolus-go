package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"

type Timed struct {
	Time float64 `archetype:"memory"`
}

type Base struct {
	play.Archetype `archetype:"abstract"`
	Start          float64 `archetype:"memory"`
	Hidden         float64 `archetype:"shared"`
	Length         float64 `archetype:"memory"`
}

// The base is not the first field, and the shared fields are not spawn data.
type Note struct {
	play.Archetype `archetype:"name=Note"`
	Lane           float64 `archetype:"memory"`
	Seen           float64 `archetype:"shared"`
	Timed
	Base `archetype:"base"`
	Size float64 `archetype:"memory"`
}

type Spawner struct {
	play.Archetype `archetype:"name=Spawner"`
}

func (*Spawner) Preprocess() {
	play.Spawn(Note{Lane: 3, Seen: 8, Timed: Timed{4}, Base: Base{Start: 1, Hidden: 9, Length: 2}, Size: 5})
}

func main() {}
