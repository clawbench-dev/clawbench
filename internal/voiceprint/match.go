package voiceprint

import "math"

// Sensitivity thresholds. Cosine similarity is not a probability: a value of
// 0.55 means "closer to the enrolled voice than to a random one" on the CAM++
// model, not "55% chance". The values are starting points from real recordings;
// the setting exists because microphones differ a lot.
//
// They sit one notch lower than the first cut (0.72/0.65/0.55) because a real
// user's own sentences scored 0.58–0.64 in 2.6 s windows: the model was right,
// the bar was simply above the scores it produces on live audio. A stranger's
// sentence scores far lower (0.1–0.3), so the margin is still wide.
const (
	ThresholdStrict   = 0.65
	ThresholdStandard = 0.55
	ThresholdLoose    = 0.45
)

// Threshold maps the user-facing sensitivity to a cosine threshold.
func Threshold(sensitivity string) float64 {
	switch sensitivity {
	case "strict":
		return ThresholdStrict
	case "loose":
		return ThresholdLoose
	default:
		return ThresholdStandard
	}
}

// Cosine returns the cosine similarity of two vectors. Zero-length or
// zero-norm input scores 0 rather than NaN.
func Cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		x, y := float64(a[i]), float64(b[i])
		dot += x * y
		na += x * x
		nb += y * y
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

// Score compares an utterance vector with the enrolled samples. The three
// closest samples are averaged: one odd recording should not decide alone.
func Score(vector []float32, samples []Sample) float64 {
	if len(vector) == 0 || len(samples) == 0 {
		return 0
	}
	best := make([]float64, 0, len(samples))
	for _, s := range samples {
		best = append(best, Cosine(vector, s.Vector))
	}
	// Small n (<=3 in practice); insertion sort keeps the top three.
	for i := 1; i < len(best); i++ {
		for j := i; j > 0 && best[j] > best[j-1]; j-- {
			best[j], best[j-1] = best[j-1], best[j]
		}
	}
	n := len(best)
	if n > 3 {
		n = 3
	}
	var sum float64
	for i := range n {
		sum += best[i]
	}
	return sum / float64(n)
}
