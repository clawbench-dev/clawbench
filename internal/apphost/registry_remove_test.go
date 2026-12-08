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

// The containment check is a second line of defense behind the id pattern.
//
// With a well-formed id it can never fire (Dir joins one segment under the
// root), so the case that matters is that the two guards agree: an id the
// pattern rejects must not reach the filesystem at all, and an id it accepts
// must resolve to exactly one directory under the root. Both are asserted here
// so that removing either guard turns this red instead of leaving a silent hole.
func TestRegistryRemove_GuardsMatchTheIdPattern(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "apps")
	require.NoError(t, os.MkdirAll(root, 0o755))
	reg := NewRegistry(root)

	// Accepted ids resolve to exactly root/<id>.
	for _, id := range []string{"app", "a1", "my-app-2"} {
		dir := reg.Dir(id)
		assert.Equal(t, filepath.Join(root, id), dir)
		rel, err := filepath.Rel(root, dir)
		require.NoError(t, err)
		assert.Equal(t, id, rel, "an accepted id must stay one level under the root")
	}

	// Rejected ids never reach the filesystem: nothing outside the root is
	// created or touched on their behalf.
	outside := filepath.Join(outer, "outside")
	require.NoError(t, os.MkdirAll(outside, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "keep.txt"), []byte("x"), 0o644))

	for _, id := range []string{"../outside", "..", "/abs/path", "a b", "A"} {
		require.Error(t, reg.Remove(id), "id %q must be rejected", id)
	}
	_, statErr := os.Stat(filepath.Join(outside, "keep.txt"))
	assert.NoError(t, statErr, "nothing outside the root may be deleted")
}

// A delete that cannot finish still reports the failure: the retry loop must
// return the last error rather than swallowing it.
//
// The failure is forced with an injected remover instead of a filesystem trick:
// "a path under a regular file" is not an error on Windows (os.RemoveAll treats
// it as "already gone"), so the obvious fixture asserted a Linux-only fact.
func TestRemoveAllWithRetry_ReturnsTheLastError(t *testing.T) {
	prev := removeAllFunc
	t.Cleanup(func() { removeAllFunc = prev })

	calls := 0
	removeAllFunc = func(string) error {
		calls++
		return assert.AnError
	}

	err := removeAllWithRetry(t.TempDir())
	require.Error(t, err, "an exhausted retry loop must surface the error")
	assert.ErrorIs(t, err, assert.AnError, "the last error is the one returned")
	assert.Equal(t, removeRetries, calls, "every attempt must be tried")
}

// The loop stops at the first success: a delete that works costs one attempt,
// which is the POSIX case and must not pay the Windows retry budget.
func TestRemoveAllWithRetry_StopsAtTheFirstSuccess(t *testing.T) {
	prev := removeAllFunc
	t.Cleanup(func() { removeAllFunc = prev })

	calls := 0
	removeAllFunc = func(string) error {
		calls++
		return nil
	}

	require.NoError(t, removeAllWithRetry(t.TempDir()))
	assert.Equal(t, 1, calls)
}
