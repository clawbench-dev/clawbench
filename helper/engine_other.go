//go:build !linux

package main

import "errors"

var errUnsupported = errors.New("voiceprint-helper is only built for linux")

func embedding(string, []float32, int, int) ([]float32, error) {
	return nil, errUnsupported
}

func diarize(string, string, []float32, int, int, float64, int) ([]segment, error) {
	return nil, errUnsupported
}
