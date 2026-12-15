package selfimprove

import (
	"context"
	"testing"
)

// fakeLearner is the deterministic SessionLearner the pass tests drive.
//
// The nightly pass no longer calls a model directly: it exports the transcript
// and hands it to a SessionLearner. Tests that are about the PASS (selection,
// the cap, one failure not costing the night) need a learner that answers
// instantly and can be told to fail — otherwise every one of them would need a
// real built-in agent.
type fakeLearner struct {
	// calls records the specs it was handed, one per session.
	calls []LearnSpec
	// failFor makes the named session fail.
	failFor map[string]error
	// outcome is returned for sessions that do not fail.
	outcome LearnOutcome
}

func (f *fakeLearner) Learn(ctx context.Context, spec LearnSpec) (LearnOutcome, error) {
	f.calls = append(f.calls, spec)
	if err, ok := f.failFor[spec.SessionID]; ok {
		return LearnOutcome{}, err
	}
	return f.outcome, nil
}

// useFakeLearner installs a fake learner for one test and restores the previous
// one afterwards.
func useFakeLearner(t *testing.T, f *fakeLearner) {
	t.Helper()
	orig := DefaultLearner()
	SetSessionLearner(f)
	t.Cleanup(func() { SetSessionLearner(orig) })
}
