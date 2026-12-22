package service

import (
	"os"
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
	core "clawbench/internal/selfimprove"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupMemory is a sibling of setupSkillInjection: a temp data dir, the
// self-improve block enabled, and the injected limit under test.
func setupMemory(t *testing.T, cfg model.SelfImproveConfig) {
	t.Helper()
	origCfg := model.ConfigInstance
	origDataDir := model.DataDir
	t.Cleanup(func() {
		model.ConfigInstance = origCfg
		model.DataDir = origDataDir
	})
	model.DataDir = t.TempDir()
	cfg.Enabled = true
	model.ConfigInstance = model.Config{SelfImprove: cfg}
}

func saveMemory(t *testing.T, scope core.Scope, projectID int64, kind core.MemoryKind, subject, content string) {
	t.Helper()
	_, _, err := core.UpsertMemory(core.MemoryEntry{
		Scope:     scope,
		ProjectID: projectID,
		Kind:      kind,
		Subject:   subject,
		Content:   content,
		Sources:   []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: time.Now()}},
	}, time.Now())
	require.NoError(t, err)
}

func TestAppendMemorySection(t *testing.T) {
	t.Run("injects globals and leaves project scope out when no project", func(t *testing.T) {
		setupMemory(t, model.SelfImproveConfig{MemoryInjectEnabled: true})
		saveMemory(t, core.ScopeGlobal, 0, core.MemoryPreference, "沟通偏好", "先给结论，别堆术语。")
		saveMemory(t, core.ScopeProject, 7, core.MemoryFact, "产物目录", "产物必须叫 .clawbench-web/。")

		got := AppendMemorySection("BASE PROMPT", "")
		assert.True(t, strings.HasPrefix(got, "BASE PROMPT\n\n"))
		assert.Contains(t, got, "## 已确认的记忆（直接遵守）")
		assert.Contains(t, got, "[偏好] 先给结论，别堆术语。")
		assert.NotContains(t, got, ".clawbench-web")
	})

	t.Run("nothing to inject returns the prompt unchanged", func(t *testing.T) {
		setupMemory(t, model.SelfImproveConfig{MemoryInjectEnabled: true})
		assert.Equal(t, "BASE PROMPT", AppendMemorySection("BASE PROMPT", ""))
	})

	t.Run("switches off inject nothing", func(t *testing.T) {
		setupMemory(t, model.SelfImproveConfig{MemoryInjectEnabled: false})
		saveMemory(t, core.ScopeGlobal, 0, core.MemoryPreference, "沟通偏好", "先给结论。")
		assert.Equal(t, "BASE PROMPT", AppendMemorySection("BASE PROMPT", ""))

		setupMemory(t, model.SelfImproveConfig{MemoryInjectEnabled: true})
		saveMemory(t, core.ScopeGlobal, 0, core.MemoryPreference, "沟通偏好", "先给结论。")
		model.ConfigInstance.SelfImprove.Enabled = false
		assert.Equal(t, "BASE PROMPT", AppendMemorySection("BASE PROMPT", ""))
	})

	t.Run("every live entry is injected — there is no length cap", func(t *testing.T) {
		setupMemory(t, model.SelfImproveConfig{MemoryInjectEnabled: true})
		old := time.Now().Add(-48 * time.Hour)
		newer := time.Now()
		for _, e := range []struct {
			subject, content string
			at               time.Time
		}{
			{"旧事实", "产物目录必须叫旧产物目录名字。", old},
			{"新事实", "产物目录必须叫新产物目录名字。", newer},
		} {
			_, _, err := core.UpsertMemory(core.MemoryEntry{
				Scope: core.ScopeGlobal, Kind: core.MemoryFact, Subject: e.subject, Content: e.content,
				Sources:   []core.MemorySource{{SessionID: "s", MessageID: 1, Quote: "q", At: e.at}},
				CreatedAt: e.at,
			}, e.at)
			require.NoError(t, err)
		}
		got := AppendMemorySection("B", "")
		assert.Contains(t, got, "新产物目录名字")
		assert.Contains(t, got, "旧产物目录名字", "no cap: the older entry is injected too")
	})

	t.Run("unknown project path is tolerated", func(t *testing.T) {
		setupMemory(t, model.SelfImproveConfig{MemoryInjectEnabled: true})
		saveMemory(t, core.ScopeGlobal, 0, core.MemoryPreference, "沟通偏好", "先给结论。")
		// No database is open in this test: the lookup errors and must not
		// take the prompt down with it.
		assert.Equal(t, "BASE PROMPT", AppendMemorySection("BASE PROMPT", "/nonexistent/project"))
	})
}

// TestMemorySectionWiredIntoBothPromptProducers is a source guard: the skill
// table is appended in exactly two places (direct sends and scheduled tasks)
// and memories must ride along in both, or a task "forgets" what a chat knows.
func TestMemorySectionWiredIntoBothPromptProducers(t *testing.T) {
	for _, file := range []string{"chat_request.go", "scheduler.go"} {
		b, err := os.ReadFile(file)
		require.NoError(t, err)
		src := string(b)
		skills := strings.Index(src, "AppendSkillsSection(")
		require.GreaterOrEqual(t, skills, 0, "%s must append the skill table", file)
		mem := strings.Index(src, "AppendMemorySection(")
		require.Greater(t, mem, skills, "%s must append memories after the skill table", file)
	}
}
