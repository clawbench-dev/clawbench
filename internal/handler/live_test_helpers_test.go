package handler

import (
	"context"
	"database/sql"
	"io"
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// 这些辅助随会议纪要搬进了 internal/plugin/live，但 handler 里仍有不依赖
// 会议纪要接口、只需要"弄坏写库 / 造 PCM 帧 / 假 STT"的用例。

// breakWrites replaces the write handle with a closed DB, leaving reads working.
//
// The returned func puts the healthy handle back and MUST be deferred by the
// caller, not registered with t.Cleanup. Cleanups run AFTER the test body's
// defers, so a t.Cleanup here fires after the fixture's deferred teardown has
// already restored the global handles — which would re-install the broken
// handle for the NEXT test instead of removing it, and leave the whole package
// starting every test with a closed write DB. Deferring at the call site keeps
// the order right: breakWrites restores first, teardown second.
func breakWrites(t *testing.T, project string) func() {
	t.Helper()
	broken, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	require.NoError(t, broken.Close())

	_, ok, err := store.ProjectIDByPath(project)
	require.NoError(t, err)
	require.True(t, ok, "the project row must exist before writes are broken")

	return store.SetDBForTest(broken, store.UnsafeReadDBForTest())
}

// loudPCM builds n frames (100ms each) of a square wave at 0.25 full scale.
func loudPCM(frames int) []byte {
	out := make([]byte, 0, frames*3200)
	for range frames {
		frame := make([]byte, 3200)
		for j := 0; j < len(frame); j += 2 {
			v := int16(8192)
			frame[j] = byte(uint16(v))
			frame[j+1] = byte(uint16(v) >> 8)
		}
		out = append(out, frame...)
	}
	return out
}

// stubSTT is a canned STT provider for tests.
type stubSTT struct {
	text  string
	err   error
	calls int
}

func (s *stubSTT) Transcribe(context.Context, io.Reader, string) (string, error) {
	s.calls++
	return s.text, s.err
}

// swapClosedReadDB keeps the write handle healthy but points reads at a closed
// DB, so read-path failures can be exercised.
func swapClosedReadDB(t *testing.T, healthyWrite *sql.DB) func() {
	t.Helper()
	closedDB, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	require.NoError(t, closedDB.Close())
	return store.SetDBForTest(healthyWrite, closedDB)
}

// swapClosedWriteDB keeps reads healthy but points writes at a closed DB.
func swapClosedWriteDB(t *testing.T, healthyRead *sql.DB) func() {
	t.Helper()
	origWrite := store.UnsafeDBForTest()
	closedDB, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	require.NoError(t, closedDB.Close())
	cleanup := store.SetDBForTest(closedDB, healthyRead)
	return func() {
		cleanup()
		assert.Same(t, origWrite, store.UnsafeDBForTest(), "write handle must be restored")
	}
}
