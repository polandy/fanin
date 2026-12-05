//go:build !race

package sched

// raceDetector says the tests run under -race, which slows the random-order driver tenfold.
const raceDetector = false
