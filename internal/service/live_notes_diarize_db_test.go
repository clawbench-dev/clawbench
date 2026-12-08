package service_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/service"
	"clawbench/internal/store"
	"clawbench/internal/voiceprint"
)

// setupDiarizeDB gives the fixture the meeting and diarization tables.
func setupDiarizeDB(t *testing.T) string {
	t.Helper()
	db := setupDB(t)
	_, err := db.Exec(service.LiveNotesDDL)
	require.NoError(t, err)
	_, err = db.Exec(service.LiveNoteDiarizationDDL)
	require.NoError(t, err)
	project := t.TempDir()
	return project
}

func TestMeetingDiarizeSwitch(t *testing.T) {
	project := setupDiarizeDB(t)
	pid, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	token := "0123456789abcdef0123456789abcdef"
	require.NoError(t, service.StartLiveNote(token, pid, "周会", 1_700_000_000_000))

	// Off by default, and the row exists (so a later "off" is authoritative).
	on, exists, err := service.MeetingDiarizeOn(token)
	require.NoError(t, err)
	assert.False(t, on)
	assert.True(t, exists)

	// Flip it on, then off again.
	require.NoError(t, service.SetMeetingDiarizeEnabled(pid, token, true))
	on, err = service.MeetingDiarizeEnabled(token)
	require.NoError(t, err)
	assert.True(t, on)
	require.NoError(t, service.SetMeetingDiarizeEnabled(pid, token, false))
	on, err = service.MeetingDiarizeEnabled(token)
	require.NoError(t, err)
	assert.False(t, on)

	// A meeting that does not exist, or belongs to another project.
	assert.ErrorIs(t, service.SetMeetingDiarizeEnabled(pid, "nope", true), service.ErrMeetingNotFound)
	assert.ErrorIs(t, service.SetMeetingDiarizeEnabled(pid+1, token, true), service.ErrMeetingNotFound)

	// An unknown token has no row: the create form's choice still wins.
	on, exists, err = service.MeetingDiarizeOn("ffffffffffffffffffffffffffffffff")
	require.NoError(t, err)
	assert.False(t, on)
	assert.False(t, exists)
}

func TestMeetingDiarizeOnWithoutADatabase(t *testing.T) {
	cleanup := store.SetDBForTest(nil, nil)
	defer cleanup()
	on, exists, err := service.MeetingDiarizeOn("tok")
	require.NoError(t, err)
	assert.False(t, on)
	assert.False(t, exists)
}

func TestChannelSpeakerAndSplitState(t *testing.T) {
	project := setupDiarizeDB(t)
	pid, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	token := "fedcba9876543210fedcba9876543210"
	require.NoError(t, service.StartLiveNote(token, pid, "周会", 1_700_000_000_000))

	_, err = service.AppendLiveNoteSegment(context.Background(), token, pid, service.LiveNoteSegment{
		Channel: "mic", Speaker: "张三", StartedAt: 1_700_000_000_000, DurationMS: 3000, Text: "第一句",
	})
	require.NoError(t, err)

	// The pre-split label is the first line's speaker.
	speaker, err := service.LiveNoteChannelSpeaker(token, "mic")
	require.NoError(t, err)
	assert.Equal(t, "张三", speaker)

	// A channel with no transcript has no label (not an error).
	speaker, err = service.LiveNoteChannelSpeaker(token, "viewer:9")
	require.NoError(t, err)
	assert.Equal(t, "", speaker)

	// Nothing has been split yet.
	assert.False(t, service.HasLiveNoteDiarization(token))

	// Storing a split result flips that, and the base label is remembered.
	require.NoError(t, service.SaveLiveNoteDiarization(token, "mic", "张三", voiceprint.DiarizeResult{
		Segments: []voiceprint.Segment{{Start: 0, End: 3, Speaker: 0}},
		Speakers: 1,
	}))
	assert.True(t, service.HasLiveNoteDiarization(token))
	_, base, ok, err := service.LoadLiveNoteDiarization(token, "mic")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "张三", base)

	// The channel labels come from the diarization rows, not the rewritten ones.
	labels, err := service.LiveNoteChannelLabels(token)
	require.NoError(t, err)
	assert.Equal(t, "张三", labels["mic"])
}
