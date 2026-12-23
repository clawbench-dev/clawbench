package permguard

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// posixOnly skips on Windows, which does not model POSIX permission bits (a
// 0600 read back is 0666), so mode assertions are meaningless there.
func posixOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	require.NoError(t, err)
	return info.Mode().Perm()
}

func TestHardenTightensLooseDataDirectory(t *testing.T) {
	posixOnly(t)
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "config"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ClawBench.db"), []byte("db"), 0o644))
	// WriteFile's mode is filtered by the process umask (022 on most CI hosts),
	// so chmod explicitly to guarantee the loose 0664 mode the test needs.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config", "config.yaml"), []byte("k: v"), 0o664))
	require.NoError(t, os.Chmod(filepath.Join(dir, "config", "config.yaml"), 0o664))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config", "config.yaml.bak"), []byte("k: v"), 0o664))
	require.NoError(t, os.Chmod(filepath.Join(dir, "config", "config.yaml.bak"), 0o664))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cookie-token"), []byte("t"), 0o600)) // already tight

	changes := Harden(dir)

	// The directory, its config subdir and the loose files are tightened.
	assert.Equal(t, dirMode, modeOf(t, dir))
	assert.Equal(t, dirMode, modeOf(t, filepath.Join(dir, "config")))
	assert.Equal(t, fileMode, modeOf(t, filepath.Join(dir, "ClawBench.db")))
	assert.Equal(t, fileMode, modeOf(t, filepath.Join(dir, "config", "config.yaml")))
	assert.Equal(t, fileMode, modeOf(t, filepath.Join(dir, "config", "config.yaml.bak")))

	// The reported changes are exactly the paths that were looser than target,
	// with the mode each had before and the mode it ended at.
	type target struct{ from, to os.FileMode }
	reported := map[string]target{}
	for _, c := range changes {
		reported[c.Path] = target{from: c.From, to: c.To}
	}
	assert.Equal(t, map[string]target{
		dir:                                {0o755, dirMode},
		filepath.Join(dir, "config"):       {0o755, dirMode},
		filepath.Join(dir, "ClawBench.db"): {0o644, fileMode},
		filepath.Join(dir, "config", "config.yaml"):     {0o664, fileMode},
		filepath.Join(dir, "config", "config.yaml.bak"): {0o664, fileMode},
	}, reported)
}

func TestHardenLeavesTightDirectoryAlone(t *testing.T) {
	posixOnly(t)
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "ClawBench.db"), []byte("db"), 0o600))

	assert.Empty(t, Harden(dir), "nothing to change on an already tight directory")
}

func TestHardenSkipsMissingAndUnrelatedFiles(t *testing.T) {
	posixOnly(t)
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o700))
	// Not in the sensitive list: a user file must be left as it is.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("n"), 0o644))

	assert.Empty(t, Harden(dir))
	assert.Equal(t, os.FileMode(0o644), modeOf(t, filepath.Join(dir, "notes.txt")))
}

func TestHardenIgnoresEmptyDataDir(t *testing.T) {
	assert.Nil(t, Harden(""))
}

func TestHardenIgnoresPathOfTheWrongKind(t *testing.T) {
	posixOnly(t)
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o700))
	// "config" is expected to be a directory; a regular file with that name
	// must not be chmod-ed as one (tighten() checks the kind first).
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config"), []byte("x"), 0o644))

	assert.Empty(t, Harden(dir))
	assert.Equal(t, os.FileMode(0o644), modeOf(t, filepath.Join(dir, "config")))
}
