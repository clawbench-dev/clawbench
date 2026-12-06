package voiceprint

import (
	"math"
	"testing"
)

func TestCosine(t *testing.T) {
	a := []float32{1, 0, 0}
	b := []float32{1, 0, 0}
	if got := Cosine(a, b); math.Abs(got-1) > 1e-9 {
		t.Fatalf("identical vectors = %v, want 1", got)
	}
	c := []float32{0, 1, 0}
	if got := Cosine(a, c); math.Abs(got) > 1e-9 {
		t.Fatalf("orthogonal vectors = %v, want 0", got)
	}
	if got := Cosine(a, []float32{1}); got != 0 {
		t.Fatalf("mismatched length = %v, want 0", got)
	}
	if got := Cosine(nil, nil); got != 0 {
		t.Fatalf("empty = %v, want 0", got)
	}
}

func TestScoreUsesThreeClosest(t *testing.T) {
	// Four samples: three identical to the query, one opposite. Averaging all
	// four would drag the score down; the top three must win.
	q := []float32{1, 0}
	samples := []Sample{
		{Vector: []float32{1, 0}},
		{Vector: []float32{1, 0}},
		{Vector: []float32{1, 0}},
		{Vector: []float32{-1, 0}},
	}
	if got := Score(q, samples); math.Abs(got-1) > 1e-9 {
		t.Fatalf("score = %v, want 1", got)
	}
}

func TestScoreWithoutSamples(t *testing.T) {
	if got := Score([]float32{1}, nil); got != 0 {
		t.Fatalf("score without samples = %v, want 0", got)
	}
}

func TestThresholdMapping(t *testing.T) {
	cases := map[string]float64{
		"strict":   ThresholdStrict,
		"loose":    ThresholdLoose,
		"standard": ThresholdStandard,
		"":         ThresholdStandard,
		"bogus":    ThresholdStandard,
	}
	for in, want := range cases {
		if got := Threshold(in); got != want {
			t.Fatalf("Threshold(%q) = %v, want %v", in, got, want)
		}
	}
}

// Too short to score is a pass, not a drop: guessing would mute the user.
func TestCheckPCMTooShortPasses(t *testing.T) {
	d := CheckPCM(make([]byte, 1600), 16000)
	if !d.Allow || d.Reason != "too_short" {
		t.Fatalf("short clip: allow=%v reason=%s", d.Allow, d.Reason)
	}
}
