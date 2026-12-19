package handler

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"clawbench/internal/livenotes"
	"clawbench/internal/service"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 从会议纪要的测试里搬回：它测的是「删除项目时连带清理会议纪要的重生成
// 状态」，需要完整的项目子表夹具（handler 的 setupTestEnv 才有）。

// The regeneration tables are keyed by token, not project_id. A project delete
// must still take them: they are not reachable from anywhere else once the
// live_notes row is gone.
func TestDeleteProjectData_ClearsRegenerationState(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()

	project := filepath.Join(env.WatchDir, "regen-proj")
	require.NoError(t, os.MkdirAll(project, 0o755))
	id := store.ProjectIDForTest(t, project)
	token := "0123456789abcdef0123456789abcdef"
	require.NoError(t, livenotes.StartLiveNote(token, id, "周会", 1_700_000_000_000))
	_, err := livenotes.ClaimArtifactJob(token, []livenotes.ArtifactKind{livenotes.ArtifactMinutes}, time.Now().UnixMilli())
	require.NoError(t, err)
	require.NoError(t, livenotes.RecordLiveNoteAudioChannels(token, []livenotes.LiveNoteAudioChannel{
		{Channel: "mic", File: "mic.webm", BaseAt: 1_700_000_000_000},
	}))

	require.NoError(t, service.DeleteProjectData(id))

	_, exists, err := livenotes.GetLiveNote(token)
	require.NoError(t, err)
	assert.False(t, exists)

	channels, err := livenotes.ListLiveNoteAudioChannels(token)
	require.NoError(t, err)
	assert.Empty(t, channels)

	states, err := livenotes.ArtifactStatesForToken(token)
	require.NoError(t, err)
	for _, kind := range livenotes.ArtifactKinds {
		assert.Equal(t, livenotes.ArtifactJobIdle, states[kind].JobStatus, kind)
	}
}
