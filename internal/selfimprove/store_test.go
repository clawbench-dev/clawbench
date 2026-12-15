package selfimprove

import (
	"testing"
	"time"

	"clawbench/internal/model"
)

func useTempDataDir(t *testing.T) string {
	t.Helper()
	orig := model.DataDir
	dir := t.TempDir()
	model.DataDir = dir
	t.Cleanup(func() { model.DataDir = orig })
	if err := EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	return dir
}

func TestRunStateRoundtripAndNever(t *testing.T) {
	useTempDataDir(t)
	st, err := LoadRunState()
	if err != nil {
		t.Fatalf("LoadRunState missing: %v", err)
	}
	if st.Status != "never" {
		t.Fatalf("missing state status = %q, want never", st.Status)
	}

	at := time.Date(2026, 12, 14, 3, 0, 0, 0, time.UTC)
	want := RunState{At: &at, Status: "ok", Suggestions: 5, Applied: 2, DurationMs: 1234}
	if err := SaveRunState(want); err != nil {
		t.Fatalf("SaveRunState: %v", err)
	}
	got, err := LoadRunState()
	if err != nil {
		t.Fatalf("LoadRunState: %v", err)
	}
	if got.Status != "ok" || got.Suggestions != 5 || got.Applied != 2 || got.DurationMs != 1234 || got.At == nil {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
}

