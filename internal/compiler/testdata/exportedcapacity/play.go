//go:build play

package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"

type Direct40 struct {
	play.Archetype `archetype:"name=Direct40"`
	E              [40]float64 `archetype:"exported,name=e"`
}

func (p *Direct40) Terminate() {
	p.E = [40]float64{
		0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19,
		20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39,
	}
}

type Base20 struct {
	play.Archetype `archetype:"abstract"`
	E              [20]float64 `archetype:"exported,name=e"`
}

type Inherited40 struct {
	Base20         `archetype:"base"`
	play.Archetype `archetype:"name=Inherited40"`
	M              [20]float64 `archetype:"exported,name=m"`
}

func (p *Inherited40) Terminate() {
	p.E = [20]float64{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19}
	p.M = [20]float64{20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39}
}
