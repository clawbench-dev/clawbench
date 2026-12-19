package live

import (
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/livenotes"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The split only rewrites database rows, and the 转写 tab reads transcript.vtt.
// Without this render the new names never reach the reader: the job finished,
// said "done", and the transcript looked untouched.
func TestRerenderTranscriptAfterSplit(t *testing.T) {
	setupLiveNotesDB(t)
	const token = "tok-render"
	dir := t.TempDir()

	for _, line := range []struct {
		at      int64
		speaker string
		text    string
	}{
		{1750000000500, "张三", "先说一句"},
		{1750000006000, "张三 2", "另一个人接话"},
	} {
		_, err := store.WriteExec(
			`INSERT INTO live_notes_segments (token, project_id, channel, speaker, started_at, duration_ms, text)
			 VALUES (?, 1, 'mic', ?, ?, 2000, ?)`, token, line.speaker, line.at, line.text,
		)
		require.NoError(t, err)
	}

	require.NoError(t, rerenderTranscriptAfterSplit(token, dir))

	body, err := os.ReadFile(filepath.Join(dir, "transcript.vtt"))
	require.NoError(t, err)
	// The cue id stays the channel (the stable identity) and the voice span is
	// the label the split wrote.
	assert.Contains(t, string(body), `<v 张三 2>`, "the split labels must reach the file: %s", body)
	assert.Contains(t, string(body), "另一个人接话")

	states, err := livenotes.ArtifactStatesForToken(token)
	require.NoError(t, err)
	first := states[livenotes.ArtifactTranscript].ContentAt
	assert.NotZero(t, first, "content_at is what tells an open tab to re-read the file")

	// A second pass over identical rows writes nothing and, crucially, does not
	// advance content_at — an unchanged file must not mark the proofread
	// transcript and the minutes stale.
	require.NoError(t, rerenderTranscriptAfterSplit(token, dir))
	states, err = livenotes.ArtifactStatesForToken(token)
	require.NoError(t, err)
	assert.Equal(t, first, states[livenotes.ArtifactTranscript].ContentAt)
}

// An empty transcript is a failure the caller reports, not a write of an empty
// VTT: the file would then read as "this meeting was silent".
func TestRerenderTranscriptAfterSplit_Empty(t *testing.T) {
	setupLiveNotesDB(t)
	dir := t.TempDir()
	err := rerenderTranscriptAfterSplit("tok-render-empty", dir)
	require.Error(t, err)
	assert.ErrorIs(t, err, livenotes.ErrLiveNotesEmpty)
	_, statErr := os.Stat(filepath.Join(dir, "transcript.vtt"))
	assert.True(t, os.IsNotExist(statErr), "no file may be written for an empty transcript")
}

// A running artifact job owns the file: the render waits for it instead of
// writing underneath it. This exercises the give-up path (a job that never
// settles) so the wait cannot hang a test or a real meeting.
func TestWaitForNoArtifactJob_GivesUp(t *testing.T) {
	setupLiveNotesDB(t)
	const token = "tok-render-busy"
	_, err := livenotes.ClaimArtifactJob(token, []livenotes.ArtifactKind{livenotes.ArtifactTranscript}, 0)
	require.NoError(t, err)

	assert.False(t, waitForNoArtifactJob(token, 0))
}
