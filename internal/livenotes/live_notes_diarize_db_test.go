package livenotes

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/dbschema"
	"clawbench/internal/store"
	"clawbench/internal/voiceprint"
)

// setupDiarizeDB gives the fixture the meeting and diarization tables.
//
// This file used to live in package service_test and borrowed that package's
// setupDB; it is an in-package test now so it can drive the unexported helpers
// and does not need the whole chat schema.
func setupDiarizeDB(t *testing.T) string {
	t.Helper()
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	for _, ddl := range []string{store.ProjectsDDL, dbschema.LiveNotesDDL, dbschema.LiveNoteDiarizationDDL} {
		_, err = d.Exec(ddl)
		require.NoError(t, err)
	}
	cleanup := store.SetDBForTest(d, d)
	t.Cleanup(func() {
		cleanup()
		_ = d.Close()
	})
	return t.TempDir()
}

func TestMeetingDiarizeSwitch(t *testing.T) {
	project := setupDiarizeDB(t)
	pid, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	token := "0123456789abcdef0123456789abcdef"
	require.NoError(t, StartLiveNote(token, pid, "周会", 1_700_000_000_000))

	// Off by default, and the row exists (so a later "off" is authoritative).
	on, exists, err := MeetingDiarizeOn(token)
	require.NoError(t, err)
	assert.False(t, on)
	assert.True(t, exists)

	// Flip it on, then off again.
	require.NoError(t, SetMeetingDiarizeEnabled(pid, token, true))
	on, err = MeetingDiarizeEnabled(token)
	require.NoError(t, err)
	assert.True(t, on)
	require.NoError(t, SetMeetingDiarizeEnabled(pid, token, false))
	on, err = MeetingDiarizeEnabled(token)
	require.NoError(t, err)
	assert.False(t, on)

	// A meeting that does not exist, or belongs to another project.
	assert.ErrorIs(t, SetMeetingDiarizeEnabled(pid, "nope", true), ErrMeetingNotFound)
	assert.ErrorIs(t, SetMeetingDiarizeEnabled(pid+1, token, true), ErrMeetingNotFound)

	// An unknown token has no row: the create form's choice still wins.
	on, exists, err = MeetingDiarizeOn("ffffffffffffffffffffffffffffffff")
	require.NoError(t, err)
	assert.False(t, on)
	assert.False(t, exists)
}

func TestMeetingDiarizeOnWithoutADatabase(t *testing.T) {
	cleanup := store.SetDBForTest(nil, nil)
	defer cleanup()
	on, exists, err := MeetingDiarizeOn("tok")
	require.NoError(t, err)
	assert.False(t, on)
	assert.False(t, exists)
}

func TestChannelSpeakerAndSplitState(t *testing.T) {
	project := setupDiarizeDB(t)
	pid, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	token := "fedcba9876543210fedcba9876543210"
	require.NoError(t, StartLiveNote(token, pid, "周会", 1_700_000_000_000))

	_, err = AppendLiveNoteSegment(context.Background(), token, pid, LiveNoteSegment{
		Channel: "mic", Speaker: "张三", StartedAt: 1_700_000_000_000, DurationMS: 3000, Text: "第一句",
	})
	require.NoError(t, err)

	// The pre-split label is the first line's speaker.
	speaker, err := LiveNoteChannelSpeaker(token, "mic")
	require.NoError(t, err)
	assert.Equal(t, "张三", speaker)

	// A channel with no transcript has no label (not an error).
	speaker, err = LiveNoteChannelSpeaker(token, "viewer:9")
	require.NoError(t, err)
	assert.Equal(t, "", speaker)

	// Nothing has been split yet.
	assert.False(t, HasLiveNoteDiarization(token))

	// Storing a split result flips that, and the base label is remembered.
	require.NoError(t, SaveLiveNoteDiarization(token, "mic", "张三", voiceprint.DiarizeResult{
		Segments: []voiceprint.Segment{{Start: 0, End: 3, Speaker: 0}},
		Speakers: 1,
	}))
	assert.True(t, HasLiveNoteDiarization(token))
	_, base, ok, err := LoadLiveNoteDiarization(token, "mic")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "张三", base)

	// The channel labels come from the diarization rows, not the rewritten ones.
	labels, err := LiveNoteChannelLabels(token)
	require.NoError(t, err)
	assert.Equal(t, "张三", labels["mic"])
}
