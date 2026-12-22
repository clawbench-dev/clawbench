package selfimprove

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"clawbench/internal/model"
)

func useTempDataDir(t *testing.T) {
	t.Helper()
	orig := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = orig })
	// Project-scoped skills live under the project directory; tests have no
	// project table, so map every project id to a directory under the temp
	// data dir.
	SetProjectPathResolver(func(id int64) (string, bool) {
		if id <= 0 {
			return "", false
		}
		return filepath.Join(model.DataDir, "projects", fmt.Sprintf("p%d", id)), true
	})
	t.Cleanup(func() { SetProjectPathResolver(nil) })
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
