package main

import (
	"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus"
	"github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"
)

type part struct{ X, Y float64 }

type value interface{ get() float64 }

func (p *part) get() float64 { return p.X }

type link struct {
	Target *part
	Weight float64
}

type action struct {
	Run    func() float64
	Weight float64
}

type Note struct {
	play.Archetype `archetype:"name=Note"`
	Value          float64 `archetype:"memory"`
}

func newList[T any]() sonolus.VarArray[T] { return sonolus.NewVarArray[T](2) }

func (note *Note) Preprocess() {
	first := part{note.Value, 1}

	pointers := sonolus.NewVarArray[*part](2)
	pointers.Append(&first)
	note.Value = pointers.Get(0).X

	links := sonolus.NewArrayMap[float64, link](2)
	links.Set(1, link{&first, 2})
	note.Value += links.Get(1).Target.X

	pairs := sonolus.NewArraySet[[2]*part](2)
	pairs.Add([2]*part{&first, &first})

	keys := sonolus.NewArrayMap[link, float64](2)
	keys.Set(link{&first, 2}, 3)

	generic := newList[link]()
	generic.Append(link{&first, 2})
}

func (note *Note) Initialize() {
	values := sonolus.NewVarArray[value](2)
	lists := sonolus.NewVarArray[sonolus.VarArray[float64]](2)
	note.Value = float64(values.Len() + lists.Len())

	handlers := sonolus.NewVarArray[func() float64](2)
	handlers.Append(func() float64 { return 7 })
	note.Value += handlers.Get(0)()

	actions := sonolus.NewArrayMap[float64, action](2)
	note.Value += actions.Get(1).Weight

	made := newList[func() float64]()
	made.Append(func() float64 { return 8 })
	note.Value += made.Get(0)()
}

func main() {}
