package main

import "github.com/WindowsSov8forUs/sonolus-go/v2/sonolus/play"

type Reader struct {
	play.Archetype
	Invalid interface{ Apply(float64) float64 } `archetype:"memory"`
}
