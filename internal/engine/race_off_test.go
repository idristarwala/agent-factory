//go:build !race

package engine_test

func raceDetectorEnabled() bool { return false }
