package selfimprove

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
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

// A session id that could escape transcripts/ is refused before any path is
// built, and RemoveTranscript ignores it too (nothing outside is touched).
func TestExportTranscript_RejectsBadSessionID(t *testing.T) {
	useTempDataDir(t)
	msgs := []SourceMessage{{ID: 1, Role: "user", Content: "hi"}}

	for _, bad := range []string{"", "../escape", "a/b", "a\\b", "x y", strings.Repeat("a", 129)} {
		path, _, err := ExportTranscript(bad, msgs)
		if err == nil {
			t.Fatalf("session id %q must be rejected, got path %q", bad, path)
		}
		if path != "" {
			t.Fatalf("session id %q must not produce a path, got %q", bad, path)
		}
		assert.Equal(t, "", TranscriptPath(bad))
	}
	// No file escaped the transcripts directory.
	entries, _ := os.ReadDir(filepath.Dir(filepath.Join(Root(), "transcripts", "x.txt")))
	if f, err := os.Stat(filepath.Join(Root(), "escape.txt")); err == nil && !f.IsDir() {
		t.Fatal("a malformed session id wrote outside transcripts/")
	}
	_ = entries

	// A normal id still works.
	path, n, err := ExportTranscript("sess_1-a", msgs)
	if err != nil || n != 1 || path == "" {
		t.Fatalf("valid id must export: path=%q n=%d err=%v", path, n, err)
	}
	RemoveTranscript("sess_1-a")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("RemoveTranscript must delete the file, stat err=%v", err)
	}
}
