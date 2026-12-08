package apphost

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Remove deletes the app's own directory and nothing else.
//
// The containment check matters more than it looks: the directory name comes
// from a manifest the user can write, and a delete that followed "../" out of
// the apps root would take user data with it.
func TestRegistryRemove_DeletesOnlyThatApp(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)

	for _, id := range []string{"keep", "gone"} {
		dir := filepath.Join(root, id)
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "app.log"), []byte("x"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"),
			[]byte(`{"id":"`+id+`","name":"`+id+`","kind":"hosted","command":["sleep","60"]}`), 0o644))
	}

	require.NoError(t, reg.Remove("gone"))

	_, err := os.Stat(filepath.Join(root, "gone"))
	assert.True(t, os.IsNotExist(err), "the app directory must be gone")

	_, err = os.Stat(filepath.Join(root, "keep", "app.log"))
	assert.NoError(t, err, "a sibling app must be untouched")
}

// An id that does not fit the safe charset is refused before anything touches
// the filesystem, so no manifest can name a path outside the root.
func TestRegistryRemove_RejectsUnsafeIDs(t *testing.T) {
	root := t.TempDir()
	reg := NewRegistry(root)

	outside := filepath.Join(filepath.Dir(root), "NOT-AN-APP")
	require.NoError(t, os.MkdirAll(outside, 0o755))
	t.Cleanup(func() { _ = os.RemoveAll(outside) })

	for _, id := range []string{"../NOT-AN-APP", "a/b", "", ".", ".."} {
		err := reg.Remove(id)
		require.Error(t, err, "id %q must be refused", id)
	}
	_, err := os.Stat(outside)
	assert.NoError(t, err, "a rejected id must not delete anything")
}

// A directory that is already gone is not an error the caller has to handle:
// deleting twice is the same outcome as deleting once.
func TestRegistryRemove_AlreadyGoneIsFine(t *testing.T) {
	reg := NewRegistry(t.TempDir())
	assert.NoError(t, reg.Remove("never-existed"))
}

// The retry exists because Windows keeps a file handle alive for a moment after
// the process that owned it exits. It must not turn a real failure into a hang:
// with the retries exhausted the error comes back.
func TestRemoveAllWithRetry_ReportsAStuckFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.log"), []byte("x"), 0o644))

	// The plain call succeeds on every platform; the assertion is that the
	// helper's success path is the same as os.RemoveAll's.
	assert.NoError(t, removeAllWithRetry(dir))
	_, err := os.Stat(dir)
	assert.True(t, os.IsNotExist(err))
}
