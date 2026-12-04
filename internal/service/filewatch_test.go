package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupFileWatcher creates a FileWatcher for testing without setting the global.
func setupFileWatcher(t *testing.T) *FileWatcher {
	t.Helper()
	w, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatalf("failed to create fsnotify watcher: %v", err)
	}
	fw := &FileWatcher{
		watcher:         w,
		clients:         make(map[string]*watchClient),
		done:            make(chan struct{}),
		watchedDirs:     make(map[string]int),
		debounceTimers:  make(map[string]*time.Timer),
		debouncePending: make(map[string]WatchEvent),
	}
	go fw.eventLoop()
	t.Cleanup(func() {
		close(fw.done)
		fw.watcher.Close()
	})
	return fw
}

// collectEvents reads events from a channel with timeout.
func collectEvents(ch <-chan WatchEvent, count int, timeout time.Duration) []WatchEvent {
	var events []WatchEvent
	deadline := time.After(timeout)
	for len(events) < count {
		select {
		case e, ok := <-ch:
			if !ok {
				return events
			}
			events = append(events, e)
		case <-deadline:
			return events
		}
	}
	return events
}

// ---------- Init / Stop lifecycle ----------

func TestInitFileWatcher(t *testing.T) {
	orig := GlobalFileWatcher
	defer func() { GlobalFileWatcher = orig }()

	err := InitFileWatcher()
	assert.NoError(t, err)
	assert.NotNil(t, GlobalFileWatcher)
	assert.NotNil(t, GlobalFileWatcher.watcher)
	assert.NotNil(t, GlobalFileWatcher.clients)

	// Cleanup
	StopFileWatcher()
}

func TestStopFileWatcher_Nil(t *testing.T) {
	orig := GlobalFileWatcher
	defer func() { GlobalFileWatcher = orig }()

	GlobalFileWatcher = nil
	StopFileWatcher()
	// Should not panic
}

func TestInitAndStopIdempotent(t *testing.T) {
	orig := GlobalFileWatcher
	defer func() { GlobalFileWatcher = orig }()

	err := InitFileWatcher()
	assert.NoError(t, err)
	StopFileWatcher()

	// Second stop should not panic
	StopFileWatcher()
}

// ---------- RegisterClient / UnregisterClient ----------

func TestRegisterClient(t *testing.T) {
	fw := setupFileWatcher(t)

	ch := fw.RegisterClient("client1")
	assert.NotNil(t, ch)

	fw.mu.Lock()
	_, ok := fw.clients["client1"]
	fw.mu.Unlock()
	assert.True(t, ok)
}

func TestRegisterClient_ChannelCapacity(t *testing.T) {
	fw := setupFileWatcher(t)

	fw.RegisterClient("client1")

	// Access the channel directly from the client struct
	fw.mu.Lock()
	ch := fw.clients["client1"].pushCh
	fw.mu.Unlock()

	// Channel should have capacity of watchPushChSize
	for range watchPushChSize {
		select {
		case ch <- WatchEvent{Type: "file_change", Path: "/test"}:
		default:
			t.Fatalf("channel should accept %d events", watchPushChSize)
		}
	}
	// Next write should block (channel full)
	select {
	case ch <- WatchEvent{Type: "file_change", Path: "/test"}:
		t.Fatal("channel should be full")
	default:
		// Expected
	}
}

func TestUnregisterClient(t *testing.T) {
	fw := setupFileWatcher(t)

	ch := fw.RegisterClient("client1")
	fw.UpdateWatch("client1", "/tmp", "/tmp/test.txt")

	fw.UnregisterClient("client1")

	fw.mu.Lock()
	_, ok := fw.clients["client1"]
	fw.mu.Unlock()
	assert.False(t, ok)

	// Channel should be closed
	_, open := <-ch
	assert.False(t, open)
}

func TestUnregisterClient_UnknownID(t *testing.T) {
	fw := setupFileWatcher(t)

	// Should not panic
	fw.UnregisterClient("nonexistent")
}

func TestUnregisterClient_RemovesOrphanWatches(t *testing.T) {
	fw := setupFileWatcher(t)

	dir := t.TempDir()
	fw.RegisterClient("c1")
	fw.UpdateWatch("c1", dir, "")

	// Watch should be active
	fw.mu.Lock()
	assert.Equal(t, dir, fw.clients["c1"].dirPath)
	fw.mu.Unlock()

	fw.UnregisterClient("c1")

	// After unregister, no clients left; watch should be removed from fsnotify
	// We can verify by re-adding the same path (should succeed, not fail)
	err := fw.watcher.Add(dir)
	assert.NoError(t, err)
}

func TestUnregisterClient_SharedPathNotRemoved(t *testing.T) {
	fw := setupFileWatcher(t)

	dir := t.TempDir()
	fw.RegisterClient("c1")
	fw.RegisterClient("c2")
	fw.UpdateWatch("c1", dir, "")
	fw.UpdateWatch("c2", dir, "")

	// Unregister c1 — dir should still be watched because c2 needs it
	fw.UnregisterClient("c1")

	// c2 should still be in clients
	fw.mu.Lock()
	_, ok := fw.clients["c2"]
	fw.mu.Unlock()
	assert.True(t, ok)
}

// ---------- UpdateWatch ----------

func TestUpdateWatch_SetsPaths(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	dir := t.TempDir()
	file := filepath.Join(dir, "test.txt")
	_ = os.WriteFile(file, []byte("hello"), 0o644)

	fw.UpdateWatch("c1", dir, file)

	fw.mu.Lock()
	c := fw.clients["c1"]
	assert.Equal(t, dir, c.dirPath)
	assert.Equal(t, file, c.filePath)
	fw.mu.Unlock()
}

func TestUpdateWatch_UnknownClient(t *testing.T) {
	fw := setupFileWatcher(t)

	// Should not panic, just log debug
	fw.UpdateWatch("nonexistent", "/tmp", "/tmp/test.txt")
}

func TestUpdateWatch_DiffDirectory(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	dir1 := t.TempDir()
	dir2 := t.TempDir()

	fw.UpdateWatch("c1", dir1, "")
	fw.UpdateWatch("c1", dir2, "")

	fw.mu.Lock()
	c := fw.clients["c1"]
	assert.Equal(t, dir2, c.dirPath)
	fw.mu.Unlock()
}

func TestUpdateWatch_DiffFile(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	dir := t.TempDir()
	file1 := filepath.Join(dir, "a.txt")
	file2 := filepath.Join(dir, "b.txt")
	_ = os.WriteFile(file1, []byte("a"), 0o644)
	_ = os.WriteFile(file2, []byte("b"), 0o644)

	fw.UpdateWatch("c1", dir, file1)
	fw.UpdateWatch("c1", dir, file2)

	fw.mu.Lock()
	c := fw.clients["c1"]
	assert.Equal(t, file2, c.filePath)
	fw.mu.Unlock()
}

func TestUpdateWatch_SamePathNoDoubleAdd(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	dir := t.TempDir()

	// UpdateWatch with same path twice should not cause issues
	fw.UpdateWatch("c1", dir, "")
	fw.UpdateWatch("c1", dir, "")

	fw.mu.Lock()
	c := fw.clients["c1"]
	assert.Equal(t, dir, c.dirPath)
	fw.mu.Unlock()
}

func TestUpdateWatch_EmptyPaths(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	// Empty paths should not be watched
	fw.UpdateWatch("c1", "", "")

	fw.mu.Lock()
	c := fw.clients["c1"]
	assert.Equal(t, "", c.dirPath)
	assert.Equal(t, "", c.filePath)
	fw.mu.Unlock()
}

func TestUpdateWatch_CancelsDebounceTimers(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")

	// Simulate a pending debounce event
	fw.mu.Lock()
	key := "c1|dir_change"
	fw.debounceTimers[key] = time.AfterFunc(5*time.Second, func() {})
	fw.debouncePending[key] = WatchEvent{Type: "dir_change", Path: dir}
	fw.mu.Unlock()

	// UpdateWatch should cancel the old timer
	fw.UpdateWatch("c1", t.TempDir(), "")

	fw.mu.Lock()
	_, hasTimer := fw.debounceTimers[key]
	_, hasPending := fw.debouncePending[key]
	fw.mu.Unlock()
	assert.False(t, hasTimer, "old debounce timer should be cancelled")
	assert.False(t, hasPending, "old debounce pending should be cleared")
}

// ---------- handleFsEvent ----------

func TestHandleFsEvent_DirCreate(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")

	// Simulate a Create event on the watched directory
	fw.handleFsEvent(fsnotify.Event{
		Name: dir,
		Op:   fsnotify.Create,
	})

	events := collectEvents(ch, 1, 500*time.Millisecond)
	assert.Len(t, events, 1)
	assert.Equal(t, "dir_change", events[0].Type)
	assert.Equal(t, dir, events[0].Path)
}

func TestHandleFsEvent_DirRemove(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")

	fw.handleFsEvent(fsnotify.Event{
		Name: dir,
		Op:   fsnotify.Remove,
	})

	events := collectEvents(ch, 1, 500*time.Millisecond)
	assert.Len(t, events, 1)
	assert.Equal(t, "dir_change", events[0].Type)
}

func TestHandleFsEvent_DirRename(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")

	fw.handleFsEvent(fsnotify.Event{
		Name: dir,
		Op:   fsnotify.Rename,
	})

	events := collectEvents(ch, 1, 500*time.Millisecond)
	assert.Len(t, events, 1)
	assert.Equal(t, "dir_change", events[0].Type)
}

func TestHandleFsEvent_DirWriteIgnored(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")

	// Write event on a directory should be ignored
	fw.handleFsEvent(fsnotify.Event{
		Name: dir,
		Op:   fsnotify.Write,
	})

	events := collectEvents(ch, 1, 300*time.Millisecond)
	assert.Len(t, events, 0, "dir Write should not trigger dir_change")
}

func TestHandleFsEvent_FileWrite(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	file := filepath.Join(dir, "test.txt")
	_ = os.WriteFile(file, []byte("hello"), 0o644)

	fw.UpdateWatch("c1", dir, file)

	fw.handleFsEvent(fsnotify.Event{
		Name: file,
		Op:   fsnotify.Write,
	})

	events := collectEvents(ch, 1, 500*time.Millisecond)
	assert.Len(t, events, 1)
	assert.Equal(t, "file_change", events[0].Type)
	assert.Equal(t, file, events[0].Path)
}

func TestHandleFsEvent_FileCreate(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	file := filepath.Join(dir, "new.txt")

	fw.UpdateWatch("c1", dir, file)

	fw.handleFsEvent(fsnotify.Event{
		Name: file,
		Op:   fsnotify.Create,
	})

	events := collectEvents(ch, 1, 500*time.Millisecond)
	assert.Len(t, events, 1)
	assert.Equal(t, "file_change", events[0].Type)
}

func TestHandleFsEvent_FileRename(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	file := filepath.Join(dir, "test.txt")
	_ = os.WriteFile(file, []byte("hello"), 0o644)

	fw.UpdateWatch("c1", dir, file)

	fw.handleFsEvent(fsnotify.Event{
		Name: file,
		Op:   fsnotify.Rename,
	})

	events := collectEvents(ch, 1, 500*time.Millisecond)
	assert.Len(t, events, 1)
	assert.Equal(t, "file_change", events[0].Type)
}

func TestHandleFsEvent_FileRemove(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	file := filepath.Join(dir, "test.txt")
	_ = os.WriteFile(file, []byte("hello"), 0o644)

	fw.UpdateWatch("c1", dir, file)

	// Remove event on a specifically-watched file should emit file_change
	fw.handleFsEvent(fsnotify.Event{
		Name: file,
		Op:   fsnotify.Remove,
	})

	events := collectEvents(ch, 1, 500*time.Millisecond)
	assert.Len(t, events, 1)
	assert.Equal(t, "file_change", events[0].Type)
	assert.Equal(t, file, events[0].Path)
}

func TestHandleFsEvent_UnrelatedPath(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")

	// Event for a path not watched by this client
	fw.handleFsEvent(fsnotify.Event{
		Name: "/completely/unrelated/path",
		Op:   fsnotify.Write,
	})

	events := collectEvents(ch, 1, 300*time.Millisecond)
	assert.Len(t, events, 0, "unrelated path should not trigger event")
}

func TestHandleFsEvent_DirAndFileSamePath(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	// When dir and filePath point to the same path, file_change takes priority
	// because the client explicitly opened this file for content watching
	fw.UpdateWatch("c1", dir, dir)

	fw.handleFsEvent(fsnotify.Event{
		Name: dir,
		Op:   fsnotify.Create,
	})

	events := collectEvents(ch, 1, 500*time.Millisecond)
	assert.Len(t, events, 1)
	assert.Equal(t, "file_change", events[0].Type, "file match takes priority when dir and file are the same path")
}

func TestHandleFsEvent_FileChangeOverridesDirChange(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	file := filepath.Join(dir, "watched.txt")
	_ = os.WriteFile(file, []byte("hello"), 0o644)

	fw.UpdateWatch("c1", dir, file)

	// Write to the watched file — should get file_change, not dir_change
	fw.handleFsEvent(fsnotify.Event{
		Name: file,
		Op:   fsnotify.Write,
	})

	events := collectEvents(ch, 1, 500*time.Millisecond)
	assert.Len(t, events, 1)
	assert.Equal(t, "file_change", events[0].Type)
}

func TestHandleFsEvent_SiblingFileGivesDirChange(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	watchedFile := filepath.Join(dir, "watched.txt")
	siblingFile := filepath.Join(dir, "sibling.txt")
	_ = os.WriteFile(watchedFile, []byte("hello"), 0o644)

	fw.UpdateWatch("c1", dir, watchedFile)

	// Create a sibling file — should get dir_change, not file_change
	fw.handleFsEvent(fsnotify.Event{
		Name: siblingFile,
		Op:   fsnotify.Create,
	})

	events := collectEvents(ch, 1, 500*time.Millisecond)
	assert.Len(t, events, 1)
	assert.Equal(t, "dir_change", events[0].Type)
}

func TestHandleFsEvent_MultipleClients(t *testing.T) {
	fw := setupFileWatcher(t)
	ch1 := fw.RegisterClient("c1")
	ch2 := fw.RegisterClient("c2")

	dir := t.TempDir()
	file := filepath.Join(dir, "shared.txt")
	_ = os.WriteFile(file, []byte("hello"), 0o644)

	fw.UpdateWatch("c1", dir, file)
	fw.UpdateWatch("c2", dir, file)

	fw.handleFsEvent(fsnotify.Event{
		Name: file,
		Op:   fsnotify.Write,
	})

	events1 := collectEvents(ch1, 1, 500*time.Millisecond)
	events2 := collectEvents(ch2, 1, 500*time.Millisecond)
	assert.Len(t, events1, 1)
	assert.Len(t, events2, 1)
	assert.Equal(t, "file_change", events1[0].Type)
	assert.Equal(t, "file_change", events2[0].Type)
}

func TestHandleFsEvent_ClientRemovedMidEvent(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")

	// Remove client before event
	fw.UnregisterClient("c1")

	// Now fire event — should not panic
	fw.handleFsEvent(fsnotify.Event{
		Name: dir,
		Op:   fsnotify.Create,
	})

	// Channel should be closed
	_, open := <-ch
	assert.False(t, open)
}

// ---------- Debounce ----------

func TestDebounce_Coalescing(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")

	// Fire 5 rapid events
	for range 5 {
		fw.handleFsEvent(fsnotify.Event{
			Name: dir,
			Op:   fsnotify.Create,
		})
	}

	// Wait for debounce to settle (200ms debounce + buffer)
	time.Sleep(500 * time.Millisecond)

	// Should only receive 1 coalesced event
	events := collectEvents(ch, 10, 300*time.Millisecond)
	assert.Len(t, events, 1, "rapid events should be coalesced into one")
	assert.Equal(t, "dir_change", events[0].Type)
}

func TestDebounce_DifferentEventTypesNotCoalesced(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	file := filepath.Join(dir, "test.txt")
	_ = os.WriteFile(file, []byte("hello"), 0o644)

	fw.UpdateWatch("c1", dir, file)

	// Fire dir_change and file_change — they are different debounce keys
	fw.handleFsEvent(fsnotify.Event{
		Name: dir,
		Op:   fsnotify.Create,
	})
	fw.handleFsEvent(fsnotify.Event{
		Name: file,
		Op:   fsnotify.Write,
	})

	events := collectEvents(ch, 2, 500*time.Millisecond)
	assert.Len(t, events, 2)

	types := map[string]bool{}
	for _, e := range events {
		types[e.Type] = true
	}
	assert.True(t, types["dir_change"])
	assert.True(t, types["file_change"])
}

// ---------- watchedDirs refcounting ----------

// The open file is watched through its PARENT DIRECTORY so an atomic save
// (write temp + rename, which replaces the inode) keeps working. This pins the
// directory that gets registered.
func TestUpdateWatch_FileWatchUsesParentDirectory(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	dir := t.TempDir()
	file := filepath.Join(dir, "open.txt")
	require.NoError(t, os.WriteFile(file, []byte("x"), 0o644))

	fw.UpdateWatch("c1", "", file)

	fw.mu.Lock()
	_, watchedParent := fw.clients["c1"].watchedDirs[dir]
	_, watchedFile := fw.clients["c1"].watchedDirs[file]
	fw.mu.Unlock()

	assert.True(t, watchedParent, "the open file's parent directory must be watched")
	assert.False(t, watchedFile, "the file itself must not be watched directly")
}

// Re-targeting from one open file to another inside the SAME directory must
// keep exactly one reference to that directory.
//
// Note on scope: this asserts the refcount does not accumulate. It does NOT
// prove the watch is never briefly dropped, because `UpdateWatch` deliberately
// re-issues `Add` on a still-held directory (see rearmDirLocked) and the
// resulting drop/re-add window is not observable from the final state.
func TestUpdateWatch_SharedDirKeepsSingleReference(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	dir := t.TempDir()
	file1 := filepath.Join(dir, "a.txt")
	file2 := filepath.Join(dir, "b.txt")
	require.NoError(t, os.WriteFile(file1, []byte("a"), 0o644))
	require.NoError(t, os.WriteFile(file2, []byte("b"), 0o644))

	fw.UpdateWatch("c1", dir, file1)
	fw.UpdateWatch("c1", dir, file2)

	fw.mu.Lock()
	refs := fw.watchedDirs[dir]
	fw.mu.Unlock()

	assert.Equal(t, 1, refs, "a directory shared by the browse target and the open file must hold exactly one reference")
}

func TestUpdateWatch_ReleasesDroppedDirectory(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	dir1 := t.TempDir()
	dir2 := t.TempDir()

	fw.UpdateWatch("c1", dir1, "")
	fw.UpdateWatch("c1", dir2, "")

	fw.mu.Lock()
	_, stillWatched := fw.watchedDirs[dir1]
	refs2 := fw.watchedDirs[dir2]
	fw.mu.Unlock()

	assert.False(t, stillWatched, "the abandoned directory must be released")
	assert.Equal(t, 1, refs2, "the new directory must be watched")
}

// Re-targeting onto a directory the client already holds must NOT leak a
// reference. The refcount has to stay at exactly 1 however many times the same
// target is re-asserted, or the watch would never be released.
func TestUpdateWatch_RetargetSameDirDoesNotLeakRefs(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	dir := t.TempDir()
	for range 5 {
		fw.UpdateWatch("c1", dir, "")
	}

	fw.mu.Lock()
	refs := fw.watchedDirs[dir]
	fw.mu.Unlock()
	assert.Equal(t, 1, refs, "re-asserting the same target must not accumulate references")

	// And a single unregister must fully release it.
	fw.UnregisterClient("c1")
	fw.mu.Lock()
	_, stillWatched := fw.watchedDirs[dir]
	fw.mu.Unlock()
	assert.False(t, stillWatched, "one unregister must release the single reference")
}

// A directory that is deleted and recreated while watched: inotify silently
// drops the watch (IN_DELETE_SELF), so re-targeting must re-arm it. Pinned by
// asserting a subsequent write is still delivered.
func TestUpdateWatch_RearmsWatchAfterDirRecreated(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := filepath.Join(t.TempDir(), "assets")
	require.NoError(t, os.Mkdir(dir, 0o755))
	img := filepath.Join(dir, "diagram.png")
	require.NoError(t, os.WriteFile(img, []byte("v1"), 0o644))

	fw.UpdateWatch("c1", "", "", img)
	time.Sleep(100 * time.Millisecond)

	// Delete and recreate the directory: the watch on it is now gone.
	require.NoError(t, os.RemoveAll(dir))
	require.NoError(t, os.Mkdir(dir, 0o755))
	time.Sleep(100 * time.Millisecond)

	// Re-targeting must re-establish the watch.
	fw.UpdateWatch("c1", "", "", img)
	time.Sleep(200 * time.Millisecond)

	require.NoError(t, os.WriteFile(img, []byte("v2"), 0o644))

	events := collectEvents(ch, 1, 2*time.Second)
	require.Len(t, events, 1, "the re-armed watch must deliver the change")
	assert.Equal(t, "file_change", events[0].Type)
}

func TestUnregisterClient_ReleasesWatchedDirs(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")

	fw.UnregisterClient("c1")

	fw.mu.Lock()
	_, stillWatched := fw.watchedDirs[dir]
	fw.mu.Unlock()
	assert.False(t, stillWatched, "unregistering must release the directory reference")
}

func TestUnregisterClient_SharedDirRefcount(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")
	fw.RegisterClient("c2")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")
	fw.UpdateWatch("c2", dir, "")

	fw.UnregisterClient("c1")

	fw.mu.Lock()
	refs := fw.watchedDirs[dir]
	fw.mu.Unlock()
	assert.Equal(t, 1, refs, "the shared directory must stay watched for the remaining client")

	fw.UnregisterClient("c2")

	fw.mu.Lock()
	_, stillWatched := fw.watchedDirs[dir]
	fw.mu.Unlock()
	assert.False(t, stillWatched, "the last release must drop the directory watch")
}

// ---------- media paths ----------

func TestUpdateWatch_MediaPathsWatchParentDirs(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	imgDir := t.TempDir()
	img := filepath.Join(imgDir, "diagram.png")
	require.NoError(t, os.WriteFile(img, []byte("x"), 0o644))

	fw.UpdateWatch("c1", "", "", img)

	fw.mu.Lock()
	_, watched := fw.watchedDirs[imgDir]
	_, tracked := fw.clients["c1"].mediaPaths[img]
	fw.mu.Unlock()

	assert.True(t, watched, "the media file's parent directory must be watched")
	assert.True(t, tracked, "the media file must be tracked for event matching")
}

// A change to a registered media file must produce file_change even when it is
// not the open file — that is the whole point of the feature.
func TestHandleFsEvent_MediaFileChange(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	imgDir := t.TempDir()
	img := filepath.Join(imgDir, "diagram.png")
	require.NoError(t, os.WriteFile(img, []byte("v1"), 0o644))

	fw.UpdateWatch("c1", "", "", img)

	fw.handleFsEvent(fsnotify.Event{Name: img, Op: fsnotify.Write})

	events := collectEvents(ch, 1, 500*time.Millisecond)
	require.Len(t, events, 1)
	assert.Equal(t, "file_change", events[0].Type)
	assert.Equal(t, img, events[0].Path)
}

// An atomic replace (write temp + rename onto the target) surfaces as Create on
// the destination path. It must still be reported.
func TestHandleFsEvent_MediaFileAtomicReplace(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	imgDir := t.TempDir()
	img := filepath.Join(imgDir, "diagram.png")
	require.NoError(t, os.WriteFile(img, []byte("v1"), 0o644))

	fw.UpdateWatch("c1", "", "", img)

	fw.handleFsEvent(fsnotify.Event{Name: img, Op: fsnotify.Create})

	events := collectEvents(ch, 1, 500*time.Millisecond)
	require.Len(t, events, 1)
	assert.Equal(t, "file_change", events[0].Type)
}

// Two different media files changing inside one debounce window must each get
// their own event — the debounce key is per path, not per event type.
func TestHandleFsEvent_TwoMediaFilesGetSeparateEvents(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	imgA := filepath.Join(dir, "a.png")
	imgB := filepath.Join(dir, "b.png")
	require.NoError(t, os.WriteFile(imgA, []byte("a"), 0o644))
	require.NoError(t, os.WriteFile(imgB, []byte("b"), 0o644))

	fw.UpdateWatch("c1", "", "", imgA, imgB)

	fw.handleFsEvent(fsnotify.Event{Name: imgA, Op: fsnotify.Write})
	fw.handleFsEvent(fsnotify.Event{Name: imgB, Op: fsnotify.Write})

	events := collectEvents(ch, 2, 1*time.Second)
	require.Len(t, events, 2, "each changed media file must produce its own event")

	paths := map[string]bool{}
	for _, e := range events {
		assert.Equal(t, "file_change", e.Type)
		paths[e.Path] = true
	}
	assert.True(t, paths[imgA])
	assert.True(t, paths[imgB])
}

// A sibling file inside a media file's directory that was never registered must
// NOT produce an event — only the registered paths matter.
func TestHandleFsEvent_UnregisteredSiblingInMediaDirIgnored(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	img := filepath.Join(dir, "watched.png")
	other := filepath.Join(dir, "other.png")
	require.NoError(t, os.WriteFile(img, []byte("a"), 0o644))
	require.NoError(t, os.WriteFile(other, []byte("b"), 0o644))

	fw.UpdateWatch("c1", "", "", img)

	fw.handleFsEvent(fsnotify.Event{Name: other, Op: fsnotify.Write})

	events := collectEvents(ch, 1, 300*time.Millisecond)
	assert.Empty(t, events, "an unregistered sibling must not trigger an event")
}

// A media directory must not drive dir_change — the parent watches exist only
// to observe the registered files, and refreshing the listing for them would be
// noise.
func TestHandleFsEvent_MediaDirDoesNotTriggerDirChange(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	img := filepath.Join(dir, "diagram.png")
	require.NoError(t, os.WriteFile(img, []byte("a"), 0o644))

	fw.UpdateWatch("c1", "", "", img)

	// Create an unrelated child in the media directory.
	fw.handleFsEvent(fsnotify.Event{Name: filepath.Join(dir, "new.txt"), Op: fsnotify.Create})

	events := collectEvents(ch, 1, 300*time.Millisecond)
	assert.Empty(t, events, "a media parent directory must not emit dir_change")
}

// ---------- cancelClientTimers ----------

func TestCancelClientTimers(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	fw.mu.Lock()
	key1 := "c1|dir_change"
	key2 := "c1|file_change"
	key3 := "c2|dir_change"
	fw.debounceTimers[key1] = time.AfterFunc(5*time.Second, func() {})
	fw.debounceTimers[key2] = time.AfterFunc(5*time.Second, func() {})
	fw.debounceTimers[key3] = time.AfterFunc(5*time.Second, func() {})
	fw.debouncePending[key1] = WatchEvent{Type: "dir_change"}
	fw.debouncePending[key2] = WatchEvent{Type: "file_change"}
	fw.debouncePending[key3] = WatchEvent{Type: "dir_change"}
	fw.mu.Unlock()

	fw.mu.Lock()
	fw.cancelClientTimers("c1")
	fw.mu.Unlock()

	fw.mu.Lock()
	_, has1 := fw.debounceTimers[key1]
	_, has2 := fw.debounceTimers[key2]
	_, has3 := fw.debounceTimers[key3]
	fw.mu.Unlock()

	assert.False(t, has1, "c1|dir_change timer should be cancelled")
	assert.False(t, has2, "c1|file_change timer should be cancelled")
	assert.True(t, has3, "c2|dir_change timer should remain")
}

// ---------- fireDebouncedEvent ----------

func TestFireDebouncedEvent(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")

	key := "c1|dir_change"
	we := WatchEvent{Type: "dir_change", Path: dir}

	fw.mu.Lock()
	fw.debouncePending[key] = we
	fw.mu.Unlock()

	fw.fireDebouncedEvent("c1", key)

	events := collectEvents(ch, 1, 300*time.Millisecond)
	assert.Len(t, events, 1)
	assert.Equal(t, "dir_change", events[0].Type)
	assert.Equal(t, dir, events[0].Path)

	// Pending should be cleared
	fw.mu.Lock()
	_, hasPending := fw.debouncePending[key]
	_, hasTimer := fw.debounceTimers[key]
	fw.mu.Unlock()
	assert.False(t, hasPending)
	assert.False(t, hasTimer)
}

func TestFireDebouncedEvent_NoPendingEvent(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	// Should not panic
	fw.fireDebouncedEvent("c1", "c1|dir_change")
}

func TestFireDebouncedEvent_ClientRemoved(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	key := "c1|dir_change"
	fw.mu.Lock()
	fw.debouncePending[key] = WatchEvent{Type: "dir_change", Path: "/test"}
	fw.mu.Unlock()

	fw.UnregisterClient("c1")

	// Should not panic
	fw.fireDebouncedEvent("c1", key)
}

func TestFireDebouncedEvent_ChannelFull(t *testing.T) {
	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")

	// Access the channel directly from the client struct
	fw.mu.Lock()
	ch := fw.clients["c1"].pushCh
	fw.mu.Unlock()

	// Fill the channel
	for range watchPushChSize {
		ch <- WatchEvent{Type: "dir_change", Path: dir}
	}

	key := "c1|dir_change"
	fw.mu.Lock()
	fw.debouncePending[key] = WatchEvent{Type: "dir_change", Path: dir}
	fw.mu.Unlock()

	// Should not block or panic — event is dropped
	fw.fireDebouncedEvent("c1", key)
}

// ---------- Integration: real fsnotify events ----------

func TestFileWatcher_RealDirChangeEvent(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")

	// Wait for watch to be established
	time.Sleep(100 * time.Millisecond)

	// Create a new file in the directory — this should trigger a Create event on the dir
	newFile := filepath.Join(dir, "newfile.txt")
	err := os.WriteFile(newFile, []byte("test"), 0o644)
	assert.NoError(t, err)

	events := collectEvents(ch, 1, 2*time.Second)
	if assert.Len(t, events, 1) {
		assert.Equal(t, "dir_change", events[0].Type)
	}
}

func TestFileWatcher_RealFileWriteEvent(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	file := filepath.Join(dir, "test.txt")
	err := os.WriteFile(file, []byte("initial"), 0o644)
	assert.NoError(t, err)

	fw.UpdateWatch("c1", dir, file)

	// Wait for watch to be established
	time.Sleep(100 * time.Millisecond)

	// Modify the file
	err = os.WriteFile(file, []byte("modified"), 0o644)
	assert.NoError(t, err)

	events := collectEvents(ch, 1, 2*time.Second)
	if assert.Len(t, events, 1) {
		assert.Equal(t, "file_change", events[0].Type)
	}
}

func TestFileWatcher_DebounceRealEvents(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	file := filepath.Join(dir, "test.txt")
	err := os.WriteFile(file, []byte("initial"), 0o644)
	assert.NoError(t, err)

	fw.UpdateWatch("c1", dir, file)

	time.Sleep(100 * time.Millisecond)

	// Rapid writes
	for i := range 5 {
		os.WriteFile(file, []byte("modify"+string(rune('0'+i))), 0o644)
	}

	// Wait for debounce to settle
	time.Sleep(500 * time.Millisecond)

	events := collectEvents(ch, 10, 300*time.Millisecond)
	// Should get at most a few events, not 5 separate ones
	assert.LessOrEqual(t, len(events), 3, "rapid writes should be debounced")
}

func TestFileWatcher_MultipleClientsRealEvents(t *testing.T) {
	fw := setupFileWatcher(t)
	ch1 := fw.RegisterClient("c1")
	ch2 := fw.RegisterClient("c2")

	dir := t.TempDir()
	file := filepath.Join(dir, "shared.txt")
	_ = os.WriteFile(file, []byte("hello"), 0o644)

	fw.UpdateWatch("c1", dir, file)
	fw.UpdateWatch("c2", dir, file)

	time.Sleep(100 * time.Millisecond)

	// Modify the file
	_ = os.WriteFile(file, []byte("world"), 0o644)

	events1 := collectEvents(ch1, 1, 2*time.Second)
	events2 := collectEvents(ch2, 1, 2*time.Second)

	assert.Len(t, events1, 1)
	assert.Len(t, events2, 1)
	assert.Equal(t, "file_change", events1[0].Type)
	assert.Equal(t, "file_change", events2[0].Type)
}

func TestFileWatcher_UpdateWatchSwitchesFile(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	file1 := filepath.Join(dir, "a.txt")
	file2 := filepath.Join(dir, "b.txt")
	_ = os.WriteFile(file1, []byte("a"), 0o644)
	_ = os.WriteFile(file2, []byte("b"), 0o644)

	fw.UpdateWatch("c1", dir, file1)
	time.Sleep(100 * time.Millisecond)

	// Switch to watching file2
	fw.UpdateWatch("c1", dir, file2)
	time.Sleep(100 * time.Millisecond)

	// Modify file2 — should trigger file_change
	_ = os.WriteFile(file2, []byte("b-modified"), 0o644)

	events := collectEvents(ch, 1, 2*time.Second)
	if assert.Len(t, events, 1) {
		assert.Equal(t, "file_change", events[0].Type)
		assert.Equal(t, file2, events[0].Path)
	}
}

// ---------- Concurrency safety ----------

func TestFileWatcher_ConcurrentRegisterUnregister(t *testing.T) {
	fw := setupFileWatcher(t)

	var done atomic.Int32
	for i := range 20 {
		id := string(rune('a' + i))
		go func() {
			ch := fw.RegisterClient(id)
			dir := t.TempDir()
			fw.UpdateWatch(id, dir, "")
			time.Sleep(50 * time.Millisecond)
			fw.UnregisterClient(id)
			// Channel should be closed
			<-ch
			done.Add(1)
		}()
	}

	// Wait for the counter instead of sleeping a fixed 500ms.
	//
	// A fixed sleep is not a test: each goroutine sleeps 50ms of its own, and
	// on Windows fsnotify's Remove queues a request and blocks on its reader
	// goroutine, so the 20 concurrent teardowns routinely take longer than
	// 500ms there — measured as a flake on the windows-latest runner
	// (expected 20, actual 0: not one goroutine had finished yet). Polling has
	// no upper bound on a slow runner and still fails fast on a real regression
	// (a goroutine that never closes its channel).
	assert.Eventually(t, func() bool {
		return done.Load() == 20
	}, 10*time.Second, 20*time.Millisecond, "all 20 concurrent registrations must unregister and close their channel")
}

// TestStopFileWatcher_DoesNotCloseWatcherBeforeTakingLock pins the ordering
// inside StopFileWatcher: the fsnotify watcher is closed only AFTER fw.mu has
// been acquired and the client map drained.
//
// The reverse order deadlocks on Windows. fsnotify's Windows backend implements
// Remove by queueing a request and blocking on a reply channel that its reader
// goroutine fills; once the watcher is closed that goroutine is gone, so Remove
// blocks forever. UnregisterClient calls Remove while holding fw.mu, so a
// StopFileWatcher that closed the watcher first and then waited for fw.mu hung
// behind it. Because StopFileWatcher only runs at process shutdown, the visible
// symptom was the whole server never exiting — the Windows CI run reported it as
// "test timed out after 10m0s" with one goroutine parked in
// StopFileWatcher -> sync.Mutex.Lock and a peer parked in
// UnregisterClient -> fsnotify Remove.
//
// The deadlock needs the Windows backend, but the ordering that causes it is
// observable everywhere: hold fw.mu (standing in for an UnregisterClient inside
// Remove), start StopFileWatcher, and check whether the watcher is already
// closed. With the correct order it is not — the teardown is still waiting for
// the mutex — whereas the old order closed it before ever taking the lock.
func TestStopFileWatcher_DoesNotCloseWatcherBeforeTakingLock(t *testing.T) {
	orig := GlobalFileWatcher
	defer func() { GlobalFileWatcher = orig }()

	require.NoError(t, InitFileWatcher())
	fw := GlobalFileWatcher
	require.NotNil(t, fw)

	dir := t.TempDir()
	fw.RegisterClient("holder")
	fw.UpdateWatch("holder", dir, "")

	// Stand in for an UnregisterClient that is inside watcher.Remove.
	fw.mu.Lock()

	finished := make(chan struct{})
	go func() {
		StopFileWatcher()
		close(finished)
	}()

	// Let the teardown goroutine run up to its lock acquisition.
	time.Sleep(100 * time.Millisecond)

	// While the lock is held the watcher must still be open. Add reports
	// ErrClosed once Close has run, so this distinguishes "Close happens after
	// the drain" (correct) from "Close happens first" (deadlocks on Windows).
	probe := t.TempDir()
	err := fw.watcher.Add(probe)
	assert.NotErrorIs(t, err, fsnotify.ErrClosed,
		"watcher was closed before fw.mu was acquired; on Windows that deadlocks "+
			"against UnregisterClient -> fsnotify Remove, which also runs under fw.mu")

	fw.mu.Unlock()

	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("StopFileWatcher did not finish after the lock was released")
	}
}

// ---------- WatchEvent struct ----------

func TestWatchEvent_JSONMarshal(t *testing.T) {
	we := WatchEvent{Type: "file_change", Path: "/test/file.txt"}
	data, err := json.Marshal(we)
	assert.NoError(t, err)

	var decoded WatchEvent
	err = json.Unmarshal(data, &decoded)
	assert.NoError(t, err)
	assert.Equal(t, "file_change", decoded.Type)
	assert.Equal(t, "/test/file.txt", decoded.Path)
}

func TestWatchEvent_Fields(t *testing.T) {
	we := WatchEvent{Type: "dir_change", Path: "/project"}
	assert.Equal(t, "dir_change", we.Type)
	assert.Equal(t, "/project", we.Path)
}

// ---------- Re-target must not silently drop an in-flight event ----------
//
// The frontend re-sends `watch` whenever the set of on-screen images changes
// (useFileWatch watches `mediaPaths`, which is derived from the live DOM). During
// an AI turn that happens often — streamed markdown and tool cards add/remove
// <img> nodes constantly. UpdateWatch used to cancel EVERY pending debounce timer
// for the client, so a file_change that landed inside the 200ms debounce window
// was deleted before it could fire and the preview silently stayed stale until
// the user hit refresh.
//
// A pending event whose target is STILL covered by the new watch set must be
// flushed (delivered) instead; only events whose target is no longer watched may
// be dropped.

func TestUpdateWatch_FlushesPendingEventForStillWatchedFile(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	fw.UpdateWatch("c1", dir, file)

	// Simulate an event that arrived and is sitting in the debounce window.
	key := "c1|file_change|" + file
	fw.mu.Lock()
	fw.debounceTimers[key] = time.AfterFunc(5*time.Second, func() {})
	fw.debouncePending[key] = WatchEvent{Type: "file_change", Path: file}
	fw.mu.Unlock()

	// Re-target: the SAME file stays watched (e.g. only the media list changed).
	fw.UpdateWatch("c1", dir, file, filepath.Join(dir, "img.png"))

	events := collectEvents(ch, 1, 500*time.Millisecond)
	if assert.Len(t, events, 1, "pending file_change for a still-watched file must be flushed, not dropped") {
		assert.Equal(t, "file_change", events[0].Type)
		assert.Equal(t, file, events[0].Path)
	}

	fw.mu.Lock()
	_, hasTimer := fw.debounceTimers[key]
	_, hasPending := fw.debouncePending[key]
	fw.mu.Unlock()
	assert.False(t, hasTimer, "flushed timer must be cleared")
	assert.False(t, hasPending, "flushed pending event must be cleared")
}

func TestUpdateWatch_DropsPendingEventForNoLongerWatchedFile(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	other := filepath.Join(dir, "other.txt")
	gone := filepath.Join(dir, "gone.txt")
	fw.UpdateWatch("c1", dir, other)

	// Pending event for a file this client is NOT watching.
	key := "c1|file_change|" + gone
	fw.mu.Lock()
	fw.debounceTimers[key] = time.AfterFunc(5*time.Second, func() {})
	fw.debouncePending[key] = WatchEvent{Type: "file_change", Path: gone}
	fw.mu.Unlock()

	fw.UpdateWatch("c1", dir, other)

	events := collectEvents(ch, 1, 300*time.Millisecond)
	assert.Empty(t, events, "an event for an unwatched path must not be delivered")
}

func TestUpdateWatch_DropsPendingDirChangeWhenDirUnchangedButNotRetargeted(t *testing.T) {
	// A dir_change pending for the browsed directory stays valid while that
	// directory is still the browsed one.
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	fw.UpdateWatch("c1", dir, "")

	key := "c1|dir_change"
	fw.mu.Lock()
	fw.debounceTimers[key] = time.AfterFunc(5*time.Second, func() {})
	fw.debouncePending[key] = WatchEvent{Type: "dir_change", Path: dir}
	fw.mu.Unlock()

	// Re-target with the same browsed dir (a media-list-only update).
	fw.UpdateWatch("c1", dir, "", filepath.Join(dir, "img.png"))

	events := collectEvents(ch, 1, 500*time.Millisecond)
	if assert.Len(t, events, 1, "pending dir_change for the still-browsed dir must be flushed") {
		assert.Equal(t, "dir_change", events[0].Type)
	}
}

func TestUpdateWatch_DropsPendingDirChangeWhenDirChanges(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	oldDir := t.TempDir()
	newDir := t.TempDir()
	fw.UpdateWatch("c1", oldDir, "")

	key := "c1|dir_change"
	fw.mu.Lock()
	fw.debounceTimers[key] = time.AfterFunc(5*time.Second, func() {})
	fw.debouncePending[key] = WatchEvent{Type: "dir_change", Path: oldDir}
	fw.mu.Unlock()

	// Navigate away — the pending listing change is for the OLD dir.
	fw.UpdateWatch("c1", newDir, "")

	events := collectEvents(ch, 1, 300*time.Millisecond)
	assert.Empty(t, events, "a pending dir_change for the previous directory must be dropped")
}

func TestUpdateWatch_FlushDoesNotLeakToOtherClients(t *testing.T) {
	fw := setupFileWatcher(t)
	ch1 := fw.RegisterClient("c1")
	ch2 := fw.RegisterClient("c2")

	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	fw.UpdateWatch("c1", dir, file)
	fw.UpdateWatch("c2", dir, file)

	key := "c1|file_change|" + file
	fw.mu.Lock()
	fw.debounceTimers[key] = time.AfterFunc(5*time.Second, func() {})
	fw.debouncePending[key] = WatchEvent{Type: "file_change", Path: file}
	fw.mu.Unlock()

	fw.UpdateWatch("c1", dir, file)

	events1 := collectEvents(ch1, 1, 500*time.Millisecond)
	assert.Len(t, events1, 1, "c1's flushed event must be delivered")
	events2 := collectEvents(ch2, 1, 200*time.Millisecond)
	assert.Empty(t, events2, "c2 must not receive c1's flushed event")
}

// TestFileWatcher_RealEventSurvivesInWindowRetarget is the end-to-end
// reproduction of the reported bug, using real fsnotify events:
//
//  1. the client watches a file (as the file preview does),
//  2. the file is written (as the AI's Edit/Write does),
//  3. the client re-targets within the 200ms debounce window (as useFileWatch
//     does whenever the set of on-screen images changes mid-turn),
//  4. the file_change must still be delivered.
//
// Before the fix step 3 deleted the pending event and the preview stayed stale
// until the user pressed refresh.
func TestFileWatcher_RealEventSurvivesInWindowRetarget(t *testing.T) {
	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")

	dir := t.TempDir()
	file := filepath.Join(dir, "a.txt")
	img := filepath.Join(dir, "img.png")
	require.NoError(t, os.WriteFile(file, []byte("initial"), 0o644))
	require.NoError(t, os.WriteFile(img, []byte("png"), 0o644))

	fw.UpdateWatch("c1", dir, file)
	time.Sleep(100 * time.Millisecond)

	// Step 2: the AI writes the file (atomic temp+rename, as file_ops.go does).
	tmp := filepath.Join(dir, ".clawbench-write-tmp")
	require.NoError(t, os.WriteFile(tmp, []byte("edited"), 0o644))
	require.NoError(t, os.Rename(tmp, file))

	// Step 3: re-target inside the debounce window (media list changed).
	time.Sleep(50 * time.Millisecond)
	fw.UpdateWatch("c1", dir, file, img)

	// Step 4: the change must still arrive.
	//
	// Drain for a fixed window instead of stopping at the first event: the
	// atomic write also creates the temp file, which produces a dir_change for
	// the browsed directory, and map iteration order decides which lands first.
	events := collectEvents(ch, 10, 2*time.Second)
	found := false
	for _, e := range events {
		if e.Type == "file_change" && e.Path == file {
			found = true
		}
	}
	assert.True(t, found, "file_change must survive an in-window re-target, got %+v", events)
}

// A directory watch whose target is a filesystem root must still match the
// entries below it.
//
// The child test used to be `dir + Separator`, which for a root target yields
// "//" (or `D:\\` on Windows) — no child path starts with that, so a project
// browsed at a drive root never received a dir_change and the file manager
// silently stopped refreshing.
func TestIsPathAtOrUnder_RootDir(t *testing.T) {
	sep := string(filepath.Separator)
	root := sep

	assert.True(t, isPathAtOrUnder(root, root), "a root dir matches itself")
	assert.True(t, isPathAtOrUnder(filepath.Join(root, "7-Zip", "a.txt"), root),
		"a root dir must match a child")
}

// The separator boundary must still hold for ordinary directories.
func TestIsPathAtOrUnder_SiblingPrefix(t *testing.T) {
	sep := string(filepath.Separator)
	dir := filepath.Join(sep, "a", "proj")

	assert.True(t, isPathAtOrUnder(dir, dir))
	assert.True(t, isPathAtOrUnder(filepath.Join(dir, "sub", "f.go"), dir))
	assert.False(t, isPathAtOrUnder(filepath.Join(dir+"-other", "f.go"), dir),
		"a sibling sharing a name prefix is not inside the directory")
}

// A watched directory that is deleted and recreated loses its kernel watch
// silently: fsnotify prunes its own bookkeeping without telling us, while the
// refcount keeps claiming the path is held. Without a repair tick, every file
// created inside the recreated directory afterwards goes unreported — which is
// exactly "the AI created a file and the preview never refreshed".
func TestEventLoop_RepairsDroppedDirectoryWatch(t *testing.T) {
	old := watchRepairInterval
	watchRepairInterval = 20 * time.Millisecond
	t.Cleanup(func() { watchRepairInterval = old })

	root := t.TempDir()
	dir := filepath.Join(root, "generated")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	file := filepath.Join(dir, "out.txt")

	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")
	fw.UpdateWatch("c1", "", file)

	watched := func() bool {
		for _, p := range fw.watcher.WatchList() {
			if filepath.Clean(p) == filepath.Clean(dir) {
				return true
			}
		}
		return false
	}
	require.True(t, watched(), "precondition: the parent directory is watched")

	require.NoError(t, os.RemoveAll(dir))
	require.Eventually(t, func() bool { return !watched() }, 2*time.Second, 5*time.Millisecond,
		"deleting the directory must drop the watch")

	// Recreate it: the repair tick re-arms the watch with no client action.
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.Eventually(t, watched, 2*time.Second, 5*time.Millisecond,
		"the repair tick must re-arm the dropped watch")

	// A file created after the repair is reported again.
	require.NoError(t, os.WriteFile(file, []byte("v1"), 0o644))
	events := collectEvents(ch, 1, 2*time.Second)
	require.Len(t, events, 1)
	assert.Equal(t, "file_change", events[0].Type)
	assert.Equal(t, file, events[0].Path)
}

// The repair tick must not disturb a watch that is still healthy: re-adding one
// would be pointless work, and on Windows it opens a second handle.
func TestRepairWatches_LeavesHealthyWatchAlone(t *testing.T) {
	dir := t.TempDir()

	fw := setupFileWatcher(t)
	ch := fw.RegisterClient("c1")
	fw.UpdateWatch("c1", dir, "")

	fw.repairWatches()

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x"), 0o644))
	events := collectEvents(ch, 1, 2*time.Second)
	require.Len(t, events, 1)
	assert.Equal(t, "dir_change", events[0].Type, "a healthy watch still reports exactly one event")
}

// TestRepairWatches_NoWatchedDirs: the repair tick runs on a timer from
// process start, long before any client registers a path. It must return
// immediately rather than iterate an empty map or touch the watcher.
func TestRepairWatches_NoWatchedDirs(t *testing.T) {
	fw := setupFileWatcher(t)

	assert.Empty(t, fw.watchedDirs)
	fw.repairWatches()
	assert.Empty(t, fw.watchedDirs, "an idle watcher gains no references")
	assert.Empty(t, fw.watcher.WatchList())
}

// TestRepairWatches_KeepsReferenceForMissingDir: a directory that no longer
// exists cannot be watched, but the client still wants it — the reference must
// be KEPT so the next tick retries and a recreated directory is picked up.
// Dropping it here would silently stop watching that path forever.
func TestRepairWatches_KeepsReferenceForMissingDir(t *testing.T) {
	root := t.TempDir()
	gone := filepath.Join(root, "will-vanish")
	require.NoError(t, os.MkdirAll(gone, 0o755))

	fw := setupFileWatcher(t)
	fw.RegisterClient("c1")
	fw.UpdateWatch("c1", gone, "")
	require.Equal(t, 1, fw.watchedDirs[gone], "precondition: the directory is held")

	require.NoError(t, os.RemoveAll(gone))
	// Wait for inotify to actually drop the watch, otherwise the repair tick
	// sees a healthy watch and never reaches the Add failure below.
	require.Eventually(t, func() bool {
		for _, p := range fw.watcher.WatchList() {
			if filepath.Clean(p) == filepath.Clean(gone) {
				return false
			}
		}
		return true
	}, 2*time.Second, 5*time.Millisecond, "deleting the directory must drop the watch")

	fw.repairWatches()

	assert.Equal(t, 1, fw.watchedDirs[gone], "a failed repair must not release the client's reference")

	// Recreating it makes the next tick succeed again.
	require.NoError(t, os.MkdirAll(gone, 0o755))
	fw.repairWatches()
	watched := false
	for _, p := range fw.watcher.WatchList() {
		if filepath.Clean(p) == filepath.Clean(gone) {
			watched = true
		}
	}
	assert.True(t, watched, "the reference kept by the failed repair is what makes this work")
}

// ---------- NotifyDirChange ----------

func TestNotifyDirChange_PublishesOnThePushChannel(t *testing.T) {
	fw := setupFileWatcher(t)
	dir := t.TempDir()
	ch := fw.RegisterClient("c1")
	fw.UpdateWatch("c1", dir, "")

	// The answer to a check-in travels the same channel as real filesystem
	// events, so it cannot arrive ahead of one that was already queued.
	fw.NotifyDirChange("c1")

	select {
	case ev := <-ch:
		assert.Equal(t, "dir_change", ev.Type)
		assert.Equal(t, dir, ev.Path)
	case <-time.After(time.Second):
		t.Fatal("no event was published")
	}
}

func TestNotifyDirChange_UnknownClientIsANoOp(t *testing.T) {
	fw := setupFileWatcher(t)
	assert.NotPanics(t, func() { fw.NotifyDirChange("nobody") })
}

func TestNotifyDirChange_FullChannelDropsInsteadOfBlocking(t *testing.T) {
	fw := setupFileWatcher(t)
	dir := t.TempDir()
	ch := fw.RegisterClient("c1")
	fw.UpdateWatch("c1", dir, "")

	// Fill the buffer, then notify: it must return rather than block the
	// watcher's caller, and must not disturb what is already queued.
	for range cap(ch) {
		fw.NotifyDirChange("c1")
	}
	done := make(chan struct{})
	go func() {
		fw.NotifyDirChange("c1")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("NotifyDirChange blocked on a full channel")
	}
	assert.Len(t, ch, cap(ch))
}

// ---------- DirSignature / WatchedDir / ReconcileDir ----------
//
// The listing is refreshed today only by a filesystem notification, which is
// delivered once and never replayed. A new directory created by a command
// (git clone, mkdir) therefore reaches the panel only if that one event
// survives; a lost event, or an OS that never reports on a network mount,
// strands the panel on a stale list. These units let the client check in.

func TestDirSignature_CoversNamesAndKindsOnly(t *testing.T) {
	dir := t.TempDir()
	empty, err := DirSignature(dir)
	require.NoError(t, err)

	// The signature is about the listing, not the path: two empty directories
	// must fingerprint identically or every different folder looks "changed".
	otherEmpty, err := DirSignature(t.TempDir())
	require.NoError(t, err)
	assert.Equal(t, empty, otherEmpty)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("1"), 0o644))
	withFile, err := DirSignature(dir)
	require.NoError(t, err)
	assert.NotEqual(t, empty, withFile)

	// Editing a file does not change the listing, so it must not change this.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("22"), 0o644))
	afterEdit, err := DirSignature(dir)
	require.NoError(t, err)
	assert.Equal(t, withFile, afterEdit)

	// A new directory is what `git clone` leaves behind.
	require.NoError(t, os.Mkdir(filepath.Join(dir, "cloned-project"), 0o755))
	withDir, err := DirSignature(dir)
	require.NoError(t, err)
	assert.NotEqual(t, withFile, withDir)

	// Same name, different kind is a different listing entry.
	require.NoError(t, os.Remove(filepath.Join(dir, "a.txt")))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "a.txt"), 0o755))
	kindChanged, err := DirSignature(dir)
	require.NoError(t, err)
	assert.NotEqual(t, withDir, kindChanged)
}

func TestDirSignature_TreatsSymlinkToDirAsADirectory(t *testing.T) {
	// The listing types a symlink-to-directory as "dir" (it is navigable), so
	// the fingerprint must agree. If it called the link a file while the client
	// called it a directory, every listing containing one would be answered as
	// "changed" forever.
	target := t.TempDir()

	withRealDir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(withRealDir, "x"), 0o755))

	withLink := t.TempDir()
	if err := os.Symlink(target, filepath.Join(withLink, "x")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	realSig, err := DirSignature(withRealDir)
	require.NoError(t, err)
	linkSig, err := DirSignature(withLink)
	require.NoError(t, err)
	assert.Equal(t, realSig, linkSig)
}

func TestDirSignature_TreatsBrokenSymlinkAsAFile(t *testing.T) {
	withFile := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(withFile, "x"), []byte("x"), 0o644))

	withBrokenLink := t.TempDir()
	if err := os.Symlink(filepath.Join(t.TempDir(), "missing"), filepath.Join(withBrokenLink, "x")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	fileSig, err := DirSignature(withFile)
	require.NoError(t, err)
	linkSig, err := DirSignature(withBrokenLink)
	require.NoError(t, err)
	assert.Equal(t, fileSig, linkSig)
}

func TestDirSignature_RemovalChangesIt(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "gone-soon"), 0o755))
	before, err := DirSignature(dir)
	require.NoError(t, err)

	require.NoError(t, os.RemoveAll(filepath.Join(dir, "gone-soon")))
	after, err := DirSignature(dir)
	require.NoError(t, err)
	assert.NotEqual(t, before, after)
}

func TestDirSignature_MissingDirIsAnError(t *testing.T) {
	_, err := DirSignature(filepath.Join(t.TempDir(), "does-not-exist"))
	assert.Error(t, err, "an unreadable directory must be distinguishable from an empty one")
}

func TestWatchedDir_ReportsTheClientsDirectory(t *testing.T) {
	fw := setupFileWatcher(t)
	dir := t.TempDir()

	fw.RegisterClient("c1")
	assert.Equal(t, "", fw.WatchedDir("c1"), "a client with no target watches nothing")

	fw.UpdateWatch("c1", dir, "")
	assert.Equal(t, dir, fw.WatchedDir("c1"))

	assert.Equal(t, "", fw.WatchedDir("nobody"))
}

func TestReconcileDir_InSyncNeitherRefreshesNorMovesTheWatch(t *testing.T) {
	fw := setupFileWatcher(t)
	dir := t.TempDir()
	fw.RegisterClient("c1")
	fw.UpdateWatch("c1", dir, "")

	sig, err := DirSignature(dir)
	require.NoError(t, err)

	assert.False(t, fw.ReconcileDir("c1", sig))
	assert.Equal(t, dir, fw.WatchedDir("c1"))
}

func TestReconcileDir_MissedCreationIsReported(t *testing.T) {
	fw := setupFileWatcher(t)
	dir := t.TempDir()
	fw.RegisterClient("c1")
	fw.UpdateWatch("c1", dir, "")

	seen, err := DirSignature(dir)
	require.NoError(t, err)

	// The clone lands. Nothing notifies the watcher — that is the bug case.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "new-project", ".git"), 0o755))

	assert.True(t, fw.ReconcileDir("c1", seen))
}

func TestReconcileDir_UnreadableDirIsNotReported(t *testing.T) {
	fw := setupFileWatcher(t)
	dir := t.TempDir()
	fw.RegisterClient("c1")
	fw.UpdateWatch("c1", dir, "")

	// The client's own read reports the error. Answering here would make the
	// client retry against a directory that is gone, forever.
	require.NoError(t, os.RemoveAll(dir))
	assert.False(t, fw.ReconcileDir("c1", "some-signature"))
}

func TestReconcileDir_UnknownClientAndEmptySignature(t *testing.T) {
	fw := setupFileWatcher(t)
	dir := t.TempDir()
	fw.RegisterClient("c1")
	fw.UpdateWatch("c1", dir, "")

	assert.False(t, fw.ReconcileDir("nobody", "x"), "no client, nothing to reconcile")

	// An empty signature means "nothing to compare", not "an empty folder":
	// the empty folder has a real signature of its own.
	assert.True(t, fw.ReconcileDir("c1", ""))

	sig, err := DirSignature(dir)
	require.NoError(t, err)
	assert.False(t, fw.ReconcileDir("c1", sig))
}
