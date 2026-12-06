package voiceprint

import "log/slog"

// Decision is the gate's answer for one utterance.
type Decision struct {
	Allow  bool
	Score  float64
	Reason string
}

// Enabled reports whether the user turned the filter on and it can actually run.
// A missing model or helper means "off" rather than "reject everything": the
// feature must never make voice input unusable.
func Enabled() bool {
	if !LoadSettings().Enabled {
		return false
	}
	st := CurrentStatus()
	return st.Ready()
}

// Sensitivity returns the configured strictness.
func Sensitivity() string { return LoadSettings().Sensitivity }

// Ready reports whether the gate can actually run: helper and models present,
// and at least one enrolled sample. Features that own a switch (meetings) ask
// this instead of a global toggle.
func Ready() bool {
	if !CurrentStatus().Ready() {
		return false
	}
	ss, err := SelfSamples()
	return err == nil && len(ss) > 0
}

// Enrolled returns the user's own samples.
func Enrolled() ([]Sample, error) { return SelfSamples() }

// CheckPCM decides whether an utterance belongs to the enrolled user.
//
// The check fails open: if the helper is missing, crashes, or the audio is too
// short to judge, the utterance is allowed. The alternative — dropping speech
// because a local model hiccuped — is far worse than letting a stranger's
// sentence through.
//
// Callers must hand it a whole utterance. Comparing a fragment (300 ms between
// two forced cuts) would score noise; the speech path widens the window to the
// utterance's first voiced frame instead (see transcribeBufferedChunkIfDue).
func CheckPCM(pcm []byte, rate int) Decision {
	if rate <= 0 {
		rate = 16000
	}
	// 1.5 s is the shortest clip CAM++ scores reliably; below that the answer is
	// noise, so pass it through instead of guessing.
	if len(pcm) < rate*2*3/2 {
		return Decision{Allow: true, Reason: "too_short"}
	}
	samples, err := SelfSamples()
	if err != nil {
		slog.Warn("voiceprint: load samples failed", slog.String("error", err.Error()))
		return Decision{Allow: true, Reason: "error"}
	}
	if len(samples) == 0 {
		return Decision{Allow: true, Reason: "not_enrolled"}
	}
	vector, err := EmbedPCM(pcm, rate)
	if err != nil {
		slog.Warn("voiceprint: embedding failed", slog.String("error", err.Error()))
		return Decision{Allow: true, Reason: "error"}
	}
	score := Score(vector, samples)
	limit := Threshold(Sensitivity())
	if score >= limit {
		return Decision{Allow: true, Score: score, Reason: "match"}
	}
	return Decision{Allow: false, Score: score, Reason: "not_me"}
}
