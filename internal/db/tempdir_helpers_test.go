package db

import (
	"testing"

	"clawbench/internal/model"
)

// withTempDataDir points the process-wide data directory at a fresh temp dir
// for the duration of the test. InitDB derives the database path from it.
func withTempDataDir(t *testing.T) string {
	t.Helper()
	orig := model.DataDir
	dir := t.TempDir()
	model.DataDir = dir
	t.Cleanup(func() { model.DataDir = orig })
	return dir
}
