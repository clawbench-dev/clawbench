package service

import (
	"testing"

	"clawbench/internal/model"
)

// withTempDataDir points the process-wide data directory at a fresh temp dir
// while the test runs.
func withTempDataDir(t *testing.T) string {
	t.Helper()
	orig := model.DataDir
	dir := t.TempDir()
	model.DataDir = dir
	t.Cleanup(func() { model.DataDir = orig })
	return dir
}
