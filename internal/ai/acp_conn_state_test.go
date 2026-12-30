package ai

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/ai/acptest"
	"clawbench/internal/model"
)

// ---------------------------------------------------------------------------
// extractSessionState — uncovered else branches
// ---------------------------------------------------------------------------

func TestExtractSessionState_NewResp_NoModeState(t *testing.T) {
	// Covers the else branch when extractACPModeState returns nil
	// (line 90-92: "acp: no mode from v1 Modes field, will rely on configOptions fallback")
	agent := &model.Agent{ID: "test-extract-no-mode", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-extract-no-mode")

	newResp := &acp.NewSessionResponse{
		// No Modes field → extractACPModeState returns nil
		ConfigOptions: []acp.SessionConfigOption{},
	}
	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return newResp, nil
	})
	assert.Empty(t, ext.modes)
	assert.Empty(t, ext.modeCurrentID)
}

func TestExtractSessionState_NewResp_NoConfigState(t *testing.T) {
	// Covers the else branch when extractACPConfigOptions returns nil
	// (line 96-98: "acp: no mode config from configOptions")
	agent := &model.Agent{ID: "test-extract-no-config", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-extract-no-config")

	thoughtCat := acp.SessionConfigOptionCategoryThoughtLevel
	newResp := &acp.NewSessionResponse{
		// No mode category in ConfigOptions → extractACPConfigOptions returns nil
		ConfigOptions: []acp.SessionConfigOption{
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &thoughtCat,
					Id:           "thinkingEffort",
					Name:         "Thinking",
					CurrentValue: "high",
				},
			},
		},
	}
	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return newResp, nil
	})
	assert.Nil(t, ext.configState)
}

func TestExtractSessionState_ResumeResp_NoModeState(t *testing.T) {
	// Covers the else branch when extractACPModeStateFromResume returns nil
	// (line 118-120: "acp: no mode from resumed v1 Modes field")
	agent := &model.Agent{ID: "test-extract-resume-no-mode", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-extract-resume-no-mode")

	resumeResp := &acp.ResumeSessionResponse{
		// No Modes field → extractACPModeStateFromResume returns nil
		ConfigOptions: []acp.SessionConfigOption{},
	}
	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return nil, resumeResp
	})
	assert.Empty(t, ext.modes)
	assert.Empty(t, ext.modeCurrentID)
}

// ---------------------------------------------------------------------------
// applyExtractedState — cachedUsage restore branch
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// EmitCommandsUpdate — early return when no commands available
// ---------------------------------------------------------------------------

func TestEmitCommandsUpdate_NoCommandsNoClient(t *testing.T) {
	// Covers line 214-216: when len(cmds) == 0 and no client fallback → return early
	agent := &model.Agent{ID: "test-emit-nocmds-noclient", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-emit-nocmds-noclient")

	ch := make(chan StreamEvent, 64)
	conn.EmitCommandsUpdate(ch)

	events := drainStreamEvents(ch)
	assert.Empty(t, events, "no events expected when no commands and no client")
}

func TestEmitCommandsUpdate_ClientFallbackSource(t *testing.T) {
	// Covers line 221: the "client_fallback" return inside the slog closure.
	// This path is hit when registry has no commands for the agent but the client does,
	// and the registry's UpdateCommands hasn't been called yet (or the agent ID differs).
	agent := &model.Agent{ID: "test-emit-client-source", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-emit-client-source")

	// Set up client with commands — registry has no commands for this agent
	client := NewClawBenchACPClient()
	client.commands = []acp.AvailableCommand{
		{Name: "/fix", Description: "Fix issues"},
	}
	conn.SetClientForTest(client)

	ch := make(chan StreamEvent, 64)
	conn.EmitCommandsUpdate(ch)

	events := drainStreamEvents(ch)
	require.Len(t, events, 1)
	assert.Equal(t, "commands_update", events[0].Type)
	require.Len(t, events[0].Commands, 1)
	assert.Equal(t, "/fix", events[0].Commands[0].Name)
}

// ---------------------------------------------------------------------------
// CacheNewSessionState — no mode state in response (nil Modes + no mode configOptions)
// ---------------------------------------------------------------------------

func TestCacheNewSessionState_NoModeStateInResponse(t *testing.T) {
	// Covers extractSessionState newResp branch with nil mode state and nil configState
	agent := &model.Agent{ID: "test-cache-no-mode-state", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-cache-no-mode-state")

	sessResp := &acp.NewSessionResponse{
		SessionId: acp.SessionId("acp-no-mode"),
		// No Modes, no ConfigOptions with mode category
		ConfigOptions: []acp.SessionConfigOption{},
	}
	conn.mu.Lock()
	conn.lastNewSessionResp = sessResp
	conn.mu.Unlock()

	conn.CacheNewSessionState()

	// Mode should remain empty since no mode state was extracted
	assert.Equal(t, "", conn.GetCurrentModeID())
}

// ---------------------------------------------------------------------------
// MergeResumedSessionState — no mode state in resume response
// ---------------------------------------------------------------------------

func TestMergeResumedSessionState_NoModeStateInResponse(t *testing.T) {
	// Covers extractSessionState resumeResp branch with nil mode state
	agent := &model.Agent{ID: "test-merge-no-mode-state", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-merge-no-mode-state")

	resumeResp := &acp.ResumeSessionResponse{
		// No Modes, no ConfigOptions
		ConfigOptions: []acp.SessionConfigOption{},
	}
	conn.mu.Lock()
	conn.lastResumeSessionResp = resumeResp
	conn.mu.Unlock()

	conn.MergeResumedSessionState()

	// Mode should remain empty since no mode state was extracted
	assert.Equal(t, "", conn.GetCurrentModeID())
}

// ---------------------------------------------------------------------------
// MergeResumedSessionState — fallback to LoadSessionResponse (LoadSession path)
// ---------------------------------------------------------------------------

func TestMergeResumedSessionState_FallsBackToLoadResponse(t *testing.T) {
	// Sessions restored via recoverViaLoadSession / SyncLoadSession stash a
	// LoadSessionResponse instead of a ResumeSessionResponse. The merge must
	// fall back to it so mode/model state reaches the registry — otherwise the
	// UI keeps showing the static CLI-discovered model defaults forever.
	agent := &model.Agent{ID: "test-merge-load-fallback", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-merge-load-fallback")

	modeCat := acp.SessionConfigOptionCategoryMode
	modelCat := acp.SessionConfigOptionCategoryModel
	loadResp := &acp.LoadSessionResponse{
		Modes: &acp.SessionModeState{
			CurrentModeId: "auto",
			AvailableModes: []acp.SessionMode{
				{Id: "auto", Name: "Auto"},
			},
		},
		ConfigOptions: []acp.SessionConfigOption{
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &modeCat,
					Id:           "mode",
					Name:         "Mode",
					CurrentValue: "auto",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "auto", Name: "Auto"},
						},
					},
				},
			},
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &modelCat,
					Id:           "model",
					Name:         "Model",
					CurrentValue: "sonnet",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "default", Name: "Default (recommended)"},
							{Value: "opus", Name: "glm-5.3[1m]"},
							{Value: "sonnet", Name: "glm-5.3[1m]"},
							{Value: "haiku", Name: "glm-5.3[1m]"},
						},
					},
				},
			},
		},
	}
	conn.mu.Lock()
	conn.lastLoadSessionResp = loadResp
	conn.mu.Unlock()

	conn.MergeResumedSessionState()

	assert.Equal(t, "sonnet", conn.GetCurrentModelID())
	assert.Equal(t, "auto", conn.GetCurrentModeID())

	// The registry must carry the extracted list so /api/agents acpStates
	// serves it to the frontend.
	ml := GetAgentCapabilityRegistry().GetModelListState(agent.ID, "")
	require.NotNil(t, ml)
	require.Len(t, ml.Models, 4)
	assert.Equal(t, "glm-5.3[1m]", ml.Models[1].Name)
	assert.Equal(t, "glm-5.3[1m]", ml.Models[2].Name)
}

func TestMergeResumedSessionState_LoadResponseConsumedOnlyOnce(t *testing.T) {
	// GetAndClear semantics: once the fallback consumed the load response, a
	// second merge (the next prompt on the same conn) must be a no-op rather
	// than re-applying stale state or panicking.
	agent := &model.Agent{ID: "test-merge-load-consumed", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-merge-load-consumed")

	modelCat := acp.SessionConfigOptionCategoryModel
	loadResp := &acp.LoadSessionResponse{
		ConfigOptions: []acp.SessionConfigOption{
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &modelCat,
					Id:           "model",
					Name:         "Model",
					CurrentValue: "opus",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "opus", Name: "glm-5.3[1m]"},
						},
					},
				},
			},
		},
	}
	conn.mu.Lock()
	conn.lastLoadSessionResp = loadResp
	conn.mu.Unlock()

	conn.MergeResumedSessionState()
	assert.Equal(t, "opus", conn.GetCurrentModelID())

	// Second call: both stashes empty — no-op, values preserved.
	conn.MergeResumedSessionState()
	assert.Equal(t, "opus", conn.GetCurrentModelID())
}

func TestExtractACPModelListFromLoad_NilAndPopulated(t *testing.T) {
	assert.Nil(t, extractACPModelListFromLoad(nil))

	modelCat := acp.SessionConfigOptionCategoryModel
	loadResp := &acp.LoadSessionResponse{
		ConfigOptions: []acp.SessionConfigOption{
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &modelCat,
					Id:           "model",
					Name:         "Model",
					CurrentValue: "default",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "default", Name: "Default (recommended)"},
							{Value: "haiku", Name: "glm-5.3[1m]"},
						},
					},
				},
			},
		},
	}
	ml := extractACPModelListFromLoad(loadResp)
	require.NotNil(t, ml)
	assert.Equal(t, "default", ml.CurrentModelID)
	require.Len(t, ml.Models, 2)
	assert.Equal(t, "glm-5.3[1m]", ml.Models[1].Name)
}

func TestExtractACPStateFromLoad_NilResponses(t *testing.T) {
	// The FromLoad extractors must be nil-safe: a nil LoadSessionResponse or a
	// response with no relevant ConfigOptions yields nil (never a panic).
	assert.Nil(t, extractACPModeStateFromLoad(nil))
	assert.Nil(t, extractACPConfigOptionsFromLoad(nil))
	assert.Nil(t, extractACPThinkingEffortFromLoad(nil))

	// Empty ConfigOptions also yields nil for each extractor.
	empty := &acp.LoadSessionResponse{}
	assert.Nil(t, extractACPModeStateFromLoad(empty))
	assert.Nil(t, extractACPConfigOptionsFromLoad(empty))
	assert.Nil(t, extractACPThinkingEffortFromLoad(empty))
	assert.Nil(t, extractACPModelListFromLoad(empty))
}

func TestMergeResumedSessionState_LoadResponseAllStateExtracted(t *testing.T) {
	// A LoadSessionResponse carrying mode + thought_level + model config
	// options must flow through the merge fallback into the registry — the
	// mirror of the resume path when every sub-extractor returns non-nil.
	agent := &model.Agent{ID: "test-merge-load-all", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-merge-load-all")

	modeCat := acp.SessionConfigOptionCategoryMode
	thoughtCat := acp.SessionConfigOptionCategoryThoughtLevel
	modelCat := acp.SessionConfigOptionCategoryModel
	loadResp := &acp.LoadSessionResponse{
		Modes: &acp.SessionModeState{
			CurrentModeId: "plan",
			AvailableModes: []acp.SessionMode{
				{Id: "plan", Name: "Plan"},
			},
		},
		ConfigOptions: []acp.SessionConfigOption{
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &thoughtCat,
					Id:           "thinkingEffort",
					Name:         "Thinking Effort",
					CurrentValue: "high",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "low", Name: "Low"},
							{Value: "high", Name: "High"},
						},
					},
				},
			},
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &modeCat,
					Id:           "mode",
					Name:         "Mode",
					CurrentValue: "plan",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "plan", Name: "Plan"},
						},
					},
				},
			},
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &modelCat,
					Id:           "model",
					Name:         "Model",
					CurrentValue: "sonnet",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "default", Name: "Default (recommended)"},
							{Value: "opus", Name: "glm-5.3[1m]"},
							{Value: "sonnet", Name: "glm-5.3[1m]"},
						},
					},
				},
			},
		},
	}
	conn.mu.Lock()
	conn.lastLoadSessionResp = loadResp
	conn.mu.Unlock()

	conn.MergeResumedSessionState()

	assert.Equal(t, "plan", conn.GetCurrentModeID())
	assert.Equal(t, "high", conn.GetCurrentThinkingEffortID())
	assert.Equal(t, "sonnet", conn.GetCurrentModelID())

	// Registry carries effort levels so the UI tier chips populate.
	es := GetAgentCapabilityRegistry().GetThinkingEffortState(agent.ID, "high")
	require.NotNil(t, es)
	require.Len(t, es.AvailableLevels, 2)
	assert.Equal(t, "low", es.AvailableLevels[0].ID)
}

func TestMergeResumedSessionState_LoadResponseStdoutFilterFallback(t *testing.T) {
	// When the load response carries no model ConfigOptions but the
	// stdoutFilter has cached models (agent reports models via the
	// SessionModelState extension), the fallback must surface them — mirroring
	// the resume branch.
	agent := &model.Agent{ID: "test-merge-load-filter", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-merge-load-filter")

	filter := newACPStdoutFilter(strings.NewReader(""))
	defer filter.Close()
	filter.modelsMu.Lock()
	filter.cachedModels = &ModelListState{
		CurrentModelID: "kimi-code/k3",
		Models: []model.AgentModel{
			{ID: "kimi-code/k3", Name: "Kimi K3"},
		},
	}
	filter.modelsMu.Unlock()
	conn.stdoutFilter = filter

	modeCat := acp.SessionConfigOptionCategoryMode
	loadResp := &acp.LoadSessionResponse{
		Modes: &acp.SessionModeState{
			CurrentModeId: "default",
			AvailableModes: []acp.SessionMode{
				{Id: "default", Name: "Default"},
			},
		},
		// No model ConfigOptions — model list must come from stdoutFilter.
		ConfigOptions: []acp.SessionConfigOption{
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &modeCat,
					Id:           "mode",
					Name:         "Mode",
					CurrentValue: "default",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "default", Name: "Default"},
						},
					},
				},
			},
		},
	}
	conn.mu.Lock()
	conn.lastLoadSessionResp = loadResp
	conn.mu.Unlock()

	conn.MergeResumedSessionState()

	assert.Equal(t, "kimi-code/k3", conn.GetCurrentModelID())
	ml := GetAgentCapabilityRegistry().GetModelListState(agent.ID, "kimi-code/k3")
	require.NotNil(t, ml)
	require.Len(t, ml.Models, 1)
	assert.Equal(t, "kimi-code/k3", ml.Models[0].ID)

	// Cache must be cleared after the fallback consumed it.
	filter.modelsMu.Lock()
	cached := filter.cachedModels
	filter.modelsMu.Unlock()
	assert.Nil(t, cached)
}

// ---------------------------------------------------------------------------
// extractSessionState — newResp with all sub-extractors returning non-nil
// ---------------------------------------------------------------------------

func TestExtractSessionState_NewResp_AllSubExtractorsPopulated(t *testing.T) {
	// Exercises all the "extracted" slog.Info branches (lines 89, 95, 102, 109)
	agent := &model.Agent{ID: "test-extract-all", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-extract-all")

	modeCat := acp.SessionConfigOptionCategoryMode
	thoughtCat := acp.SessionConfigOptionCategoryThoughtLevel
	modelCat := acp.SessionConfigOptionCategoryModel

	newResp := &acp.NewSessionResponse{
		Modes: &acp.SessionModeState{
			CurrentModeId: "code",
			AvailableModes: []acp.SessionMode{
				{Id: "code", Name: "Code"},
			},
		},
		ConfigOptions: []acp.SessionConfigOption{
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &modeCat,
					Id:           "mode",
					Name:         "Mode",
					CurrentValue: "code",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "code", Name: "Code"},
						},
					},
				},
			},
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &thoughtCat,
					Id:           "thinkingEffort",
					Name:         "Thinking",
					CurrentValue: "high",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "high", Name: "High"},
						},
					},
				},
			},
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &modelCat,
					Id:           "model",
					Name:         "Model",
					CurrentValue: "gpt-4",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "gpt-4", Name: "GPT-4"},
						},
					},
				},
			},
		},
	}

	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return newResp, nil
	})

	assert.Equal(t, "code", ext.modeCurrentID)
	require.Len(t, ext.modes, 1)
	assert.NotNil(t, ext.configState)
	assert.Equal(t, "high", ext.effortCurrentID)
	require.Len(t, ext.efforts, 1)
	assert.Equal(t, "gpt-4", ext.modelCurrentID)
	require.Len(t, ext.models, 1)
}

// ---------------------------------------------------------------------------
// extractSessionState — mode reported only via configOptions (ACP v2)
// ---------------------------------------------------------------------------

func TestExtractSessionState_NewResp_ModeOnlyInConfigOptions(t *testing.T) {
	// OpenCode 2.x dropped the legacy `modes` field and reports the mode picker
	// only as a config option with category "mode". Without the fallback both
	// the current mode and the available list stay empty, so the frontend mode
	// chip shows nothing.
	agent := &model.Agent{ID: "test-extract-mode-config", Backend: "opencode", AcpCommand: "opencode acp"}
	conn := newACPConn(agent, "test-extract-mode-config")

	modeCat := acp.SessionConfigOptionCategoryMode
	newResp := &acp.NewSessionResponse{
		ConfigOptions: []acp.SessionConfigOption{
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &modeCat,
					Id:           "mode",
					Name:         "Session Mode",
					CurrentValue: "build",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "build", Name: "Build"},
							{Value: "plan", Name: "Plan"},
						},
					},
				},
			},
		},
	}

	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return newResp, nil
	})
	assert.Equal(t, "build", ext.modeCurrentID)
	require.Len(t, ext.modes, 2)

	// The legacy `modes` field still wins when the agent sends both.
	newResp.Modes = &acp.SessionModeState{
		CurrentModeId:  "legacy",
		AvailableModes: []acp.SessionMode{{Id: "legacy", Name: "Legacy"}},
	}
	ext = conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return newResp, nil
	})
	assert.Equal(t, "legacy", ext.modeCurrentID)
	require.Len(t, ext.modes, 1)
}

func TestApplyExtractedState_ModeFromConfigOptions(t *testing.T) {
	// End-to-end: extraction + apply must leave a usable current mode on the
	// connection (what the frontend mode chip reads).
	agent := &model.Agent{ID: "test-apply-mode-config", Backend: "opencode", AcpCommand: "opencode acp"}
	conn := newACPConn(agent, "test-apply-mode-config")

	modeCat := acp.SessionConfigOptionCategoryMode
	newResp := &acp.NewSessionResponse{
		ConfigOptions: []acp.SessionConfigOption{
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &modeCat,
					Id:           "mode",
					Name:         "Session Mode",
					CurrentValue: "build",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "build", Name: "Build"},
							{Value: "plan", Name: "Plan"},
						},
					},
				},
			},
		},
	}
	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return newResp, nil
	})
	conn.applyExtractedState(ext)
	assert.Equal(t, "build", conn.GetCurrentModeID())
}

// ---------------------------------------------------------------------------
// extractSessionState — resumeResp with thinking effort and model list
// ---------------------------------------------------------------------------

func TestExtractSessionState_ResumeResp_WithThinkingAndModel(t *testing.T) {
	// Exercises lines 122-129 in the resumeResp branch
	agent := &model.Agent{ID: "test-extract-resume-full", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-extract-resume-full")

	thoughtCat := acp.SessionConfigOptionCategoryThoughtLevel
	modelCat := acp.SessionConfigOptionCategoryModel

	resumeResp := &acp.ResumeSessionResponse{
		Modes: &acp.SessionModeState{
			CurrentModeId: "code",
			AvailableModes: []acp.SessionMode{
				{Id: "code", Name: "Code"},
			},
		},
		ConfigOptions: []acp.SessionConfigOption{
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &thoughtCat,
					Id:           "thinkingEffort",
					Name:         "Thinking",
					CurrentValue: "low",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "low", Name: "Low"},
						},
					},
				},
			},
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &modelCat,
					Id:           "model",
					Name:         "Model",
					CurrentValue: "gpt-4",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "gpt-4", Name: "GPT-4"},
						},
					},
				},
			},
		},
	}

	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return nil, resumeResp
	})

	assert.Equal(t, "code", ext.modeCurrentID)
	assert.Equal(t, "low", ext.effortCurrentID)
	require.Len(t, ext.efforts, 1)
	assert.Equal(t, "gpt-4", ext.modelCurrentID)
	require.Len(t, ext.models, 1)
}

// ---------------------------------------------------------------------------
// applyExtractedState — no cachedUsage (nil) branch
// ---------------------------------------------------------------------------

func TestApplyExtractedState_NoCachedUsage(t *testing.T) {
	// Covers the path where cachedUsage is nil (line 175-177 not taken)
	agent := &model.Agent{ID: "test-apply-no-usage", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-apply-no-usage")

	// No usage state in registry → cachedUsage is nil
	ext := sessionStateExtracted{
		modes:         []ModeDef{{ID: "code", Name: "Code"}},
		modeCurrentID: "code",
	}
	conn.applyExtractedState(ext)

	assert.Equal(t, "code", conn.GetCurrentModeID())
}

// ---------------------------------------------------------------------------
// extractSessionState — stdoutFilter fallback for SessionModelState extension
// ---------------------------------------------------------------------------

func TestExtractSessionState_NewResp_StdoutFilterFallback(t *testing.T) {
	// When extractACPModelList returns nil (no model ConfigOptions in the SDK response),
	// the stdoutFilter's cached models should be used as a fallback.
	agent := &model.Agent{ID: "test-stdout-filter-fallback", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-stdout-filter-fallback")

	// Pre-populate the stdoutFilter's cached models (simulates kimi ACP returning
	// models via SessionModelState extension that the SDK doesn't parse).
	filter := newACPStdoutFilter(strings.NewReader(""))
	defer filter.Close()
	filter.modelsMu.Lock()
	filter.cachedModels = &ModelListState{
		CurrentModelID: "kimi-code/k3",
		Models: []model.AgentModel{
			{ID: "kimi-code/k3", Name: "Kimi K3"},
			{ID: "kimi-code/kimi-for-coding", Name: "Kimi K2.7 Code"},
		},
	}
	filter.modelsMu.Unlock()
	conn.stdoutFilter = filter

	// NewSessionResponse with no model ConfigOptions
	newResp := &acp.NewSessionResponse{
		SessionId: acp.SessionId("acp-filter-test"),
		Modes: &acp.SessionModeState{
			CurrentModeId: "default",
			AvailableModes: []acp.SessionMode{
				{Id: "default", Name: "Default"},
			},
		},
	}

	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return newResp, nil
	})

	assert.Equal(t, "default", ext.modeCurrentID)
	assert.Equal(t, "kimi-code/k3", ext.modelCurrentID)
	require.Len(t, ext.models, 2)
	assert.Equal(t, "kimi-code/k3", ext.models[0].ID)
	assert.Equal(t, "Kimi K2.7 Code", ext.models[1].Name)

	// Verify the cache was cleared after reading
	filter.modelsMu.Lock()
	cached := filter.cachedModels
	filter.modelsMu.Unlock()
	assert.Nil(t, cached, "cached models should be cleared after reading")
}

func TestExtractSessionState_ResumeResp_StdoutFilterFallback(t *testing.T) {
	// Same as above but for the resume path.
	agent := &model.Agent{ID: "test-stdout-filter-resume", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-stdout-filter-resume")

	filter := newACPStdoutFilter(strings.NewReader(""))
	defer filter.Close()
	filter.modelsMu.Lock()
	filter.cachedModels = &ModelListState{
		CurrentModelID: "kimi-code/k3",
		Models: []model.AgentModel{
			{ID: "kimi-code/k3", Name: "Kimi K3"},
		},
	}
	filter.modelsMu.Unlock()
	conn.stdoutFilter = filter

	resumeResp := &acp.ResumeSessionResponse{
		Modes: &acp.SessionModeState{
			CurrentModeId: "default",
			AvailableModes: []acp.SessionMode{
				{Id: "default", Name: "Default"},
			},
		},
	}

	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return nil, resumeResp
	})

	assert.Equal(t, "kimi-code/k3", ext.modelCurrentID)
	require.Len(t, ext.models, 1)
}

func TestExtractSessionState_NewResp_ConfigOptionsTakePrecedence(t *testing.T) {
	// When both ConfigOptions and stdoutFilter have models,
	// ConfigOptions should take precedence (the SDK path is tried first).
	agent := &model.Agent{ID: "test-stdout-filter-precedence", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-stdout-filter-precedence")

	modelCat := acp.SessionConfigOptionCategoryModel

	// Populate stdoutFilter with different models
	filter := newACPStdoutFilter(strings.NewReader(""))
	defer filter.Close()
	filter.modelsMu.Lock()
	filter.cachedModels = &ModelListState{
		CurrentModelID: "filter-model",
		Models: []model.AgentModel{
			{ID: "filter-model", Name: "Filter Model"},
		},
	}
	filter.modelsMu.Unlock()
	conn.stdoutFilter = filter

	// ConfigOptions also has model
	newResp := &acp.NewSessionResponse{
		ConfigOptions: []acp.SessionConfigOption{
			{
				Select: &acp.SessionConfigOptionSelect{
					Category:     &modelCat,
					Id:           "model",
					Name:         "Model",
					CurrentValue: "sdk-model",
					Options: acp.SessionConfigSelectOptions{
						Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
							{Value: "sdk-model", Name: "SDK Model"},
						},
					},
				},
			},
		},
	}

	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return newResp, nil
	})

	// SDK ConfigOptions should take precedence
	assert.Equal(t, "sdk-model", ext.modelCurrentID)
	require.Len(t, ext.models, 1)
	assert.Equal(t, "sdk-model", ext.models[0].ID)
}

// ---------------------------------------------------------------------------
// buildPromptBlocks tests
// ---------------------------------------------------------------------------

func TestBuildPromptBlocks_PlainPrompt(t *testing.T) {
	agent := &model.Agent{ID: "test-build-prompt", Backend: "acp-stdio", AcpCommand: "echo"}
	backend, err := NewACPBackend(agent)
	require.NoError(t, err)

	req := ChatRequest{Prompt: "hello world"}
	blocks := backend.buildPromptBlocks(req)
	require.Len(t, blocks, 1)
	require.NotNil(t, blocks[0].Text)
	assert.Contains(t, blocks[0].Text.Text, "hello world")
	assert.NotContains(t, blocks[0].Text.Text, "System Instructions")
}

func TestBuildPromptBlocks_WithSystemPrompt(t *testing.T) {
	agent := &model.Agent{ID: "test-build-prompt-sys", Backend: "acp-stdio", AcpCommand: "echo"}
	backend, err := NewACPBackend(agent)
	require.NoError(t, err)

	req := ChatRequest{Prompt: "do something", SystemPrompt: "Always be helpful"}
	blocks := backend.buildPromptBlocks(req)
	require.Len(t, blocks, 1)
	require.NotNil(t, blocks[0].Text)
	assert.Contains(t, blocks[0].Text.Text, "[System Instructions: Always be helpful]")
	assert.Contains(t, blocks[0].Text.Text, "do something")
}

func TestBuildPromptBlocks_WithForkContext(t *testing.T) {
	agent := &model.Agent{ID: "test-build-prompt-fork", Backend: "acp-stdio", AcpCommand: "echo"}
	backend, err := NewACPBackend(agent)
	require.NoError(t, err)

	req := ChatRequest{
		Prompt:      "continue",
		ForkContext: "User: previous question\nAssistant: previous answer\n",
	}
	blocks := backend.buildPromptBlocks(req)
	require.Len(t, blocks, 1)
	require.NotNil(t, blocks[0].Text)
	assert.Contains(t, blocks[0].Text.Text, "previous question")
	assert.Contains(t, blocks[0].Text.Text, "continue")
}

func TestBuildPromptBlocks_WithSystemPromptAndForkContext(t *testing.T) {
	agent := &model.Agent{ID: "test-build-prompt-both", Backend: "acp-stdio", AcpCommand: "echo"}
	backend, err := NewACPBackend(agent)
	require.NoError(t, err)

	req := ChatRequest{
		Prompt:       "next step",
		ForkContext:  "history here",
		SystemPrompt: "Be concise",
	}
	blocks := backend.buildPromptBlocks(req)
	require.Len(t, blocks, 1)
	require.NotNil(t, blocks[0].Text)
	text := blocks[0].Text.Text
	// Order: fork context prepended, then system prompt prepended
	assert.Contains(t, text, "[System Instructions: Be concise]")
	assert.Contains(t, text, "history here")
	assert.Contains(t, text, "next step")
}

func TestBuildPromptBlocks_ResumeWithSystemPromptSkipped(t *testing.T) {
	// ShouldInjectSystemPrompt returns false for resume requests with
	// AssistantMessageCount > 0, so system prompt should NOT be injected
	agent := &model.Agent{ID: "test-build-prompt-resume", Backend: "acp-stdio", AcpCommand: "echo"}
	backend, err := NewACPBackend(agent)
	require.NoError(t, err)

	req := ChatRequest{
		Prompt:                "continue",
		SystemPrompt:          "Be helpful",
		Resume:                true,
		AssistantMessageCount: 1,
	}
	blocks := backend.buildPromptBlocks(req)
	require.Len(t, blocks, 1)
	require.NotNil(t, blocks[0].Text)
	assert.NotContains(t, blocks[0].Text.Text, "System Instructions")
	assert.Contains(t, blocks[0].Text.Text, "continue")
}

// ---------------------------------------------------------------------------
// EmitSessionStateEvents tests
// ---------------------------------------------------------------------------

func TestEmitSessionStateEvents_WithModeAndThinking(t *testing.T) {
	agent := &model.Agent{ID: "test-emit-state", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-emit-state-sid")

	// Set up registry with modes and thinking efforts
	reg := GetAgentCapabilityRegistry()
	reg.UpdateModes(agent.ID, []ModeDef{
		{ID: "code", Name: "Code"},
		{ID: "ask", Name: "Ask"},
	})
	// Levels are per MODEL (issue #637): record them for the model this
	// session runs.
	conn.SetCurrentModelID("emit-model")
	reg.UpdateThinkingEffortsForModel(agent.ID, "emit-model", []ThinkingEffortDef{
		{ID: "high", Name: "High"},
		{ID: "low", Name: "Low"},
	})
	conn.SetCurrentModeID("code")
	conn.SetCurrentThinkingEffortID("high")

	ch := make(chan StreamEvent, 64)
	conn.EmitSessionStateEvents(ch)

	events := drainStreamEvents(ch)
	// Should emit mode_update and thinking_effort_update
	eventTypes := make(map[string]bool)
	for _, e := range events {
		eventTypes[e.Type] = true
	}
	assert.True(t, eventTypes["mode_update"], "expected mode_update event")
	assert.True(t, eventTypes["thinking_effort_update"], "expected thinking_effort_update event")
}

// The stream-start mode_update must carry the shared level. GetSelectState
// derives its list from GetModeState (which fills the level) and then flattens
// it into {id, name} — without re-applying the level here the drawer shows the
// agent's own mode names for every mode the fallback name table misses.
func TestEmitSessionStateEvents_ModeCarriesLevel(t *testing.T) {
	agent := &model.Agent{ID: "test-emit-state-level", Backend: "codebuddy", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-emit-state-level-sid")

	reg := GetAgentCapabilityRegistry()
	reg.UpdateModes(agent.ID, []ModeDef{
		{ID: "default", Name: "Always Ask"},
		{ID: "plan", Name: "Plan"},
	})
	conn.SetCurrentModeID("default")

	ch := make(chan StreamEvent, 64)
	conn.EmitSessionStateEvents(ch)

	for _, e := range drainStreamEvents(ch) {
		if e.Type != "mode_update" || e.Mode == nil {
			continue
		}
		require.Len(t, e.Mode.AvailableModes, 2)
		assert.Equal(t, model.ModeLevelAskFirst, e.Mode.AvailableModes[0].Level)
		assert.Equal(t, model.ModeLevelReadOnly, e.Mode.AvailableModes[1].Level)
		return
	}
	t.Fatal("no mode_update event emitted")
}

func TestEmitSessionStateEvents_WithModelList(t *testing.T) {
	agent := &model.Agent{ID: "test-emit-model", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-emit-model-sid")

	reg := GetAgentCapabilityRegistry()
	reg.UpdateModels(agent.ID, []model.AgentModel{
		{ID: "claude-3.5", Name: "Claude 3.5"},
		{ID: "gpt-4o", Name: "GPT-4o"},
	})
	conn.SetCurrentModelID("claude-3.5")

	ch := make(chan StreamEvent, 64)
	conn.EmitSessionStateEvents(ch)

	events := drainStreamEvents(ch)
	eventTypes := make(map[string]bool)
	for _, e := range events {
		eventTypes[e.Type] = true
	}
	assert.True(t, eventTypes["model_list_update"], "expected model_list_update event")
}

func TestEmitSessionStateEvents_NoCapabilities(t *testing.T) {
	// When no modes/thinking/models are registered, no events should be emitted
	agent := &model.Agent{ID: "test-emit-empty", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-emit-empty-sid")

	ch := make(chan StreamEvent, 64)
	conn.EmitSessionStateEvents(ch)

	events := drainStreamEvents(ch)
	assert.Empty(t, events, "no events expected when no capabilities registered")
}

// ---------------------------------------------------------------------------
// CacheNewSessionState / MergeResumedSessionState — nil response
// ---------------------------------------------------------------------------

func TestCacheNewSessionState_NilResponse(t *testing.T) {
	// Covers line 35-38: early return when GetAndClearNewSessionResp returns nil
	agent := &model.Agent{ID: "test-cache-nil", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-cache-nil")

	// Don't set lastNewSessionResp — it's nil
	conn.CacheNewSessionState()

	// Mode should remain empty
	assert.Equal(t, "", conn.GetCurrentModeID())
}

func TestMergeResumedSessionState_NilResponse(t *testing.T) {
	// Covers line 59-62: early return when GetAndClearResumeSessionResp returns nil
	agent := &model.Agent{ID: "test-merge-nil", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-merge-nil")

	// Don't set lastResumeSessionResp — it's nil
	conn.MergeResumedSessionState()

	assert.Equal(t, "", conn.GetCurrentModeID())
}

// ---------------------------------------------------------------------------
// extractSessionState — newResp with no thinking effort, no model list, no stdoutFilter
// ---------------------------------------------------------------------------

func TestExtractSessionState_NewResp_NoThinkingEffort(t *testing.T) {
	// Covers line 103-105: "acp: no thinking effort from configOptions"
	agent := &model.Agent{ID: "test-no-effort", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-no-effort")

	modeCat := acp.SessionConfigOptionCategoryMode
	newResp := &acp.NewSessionResponse{
		Modes: &acp.SessionModeState{
			CurrentModeId:  "code",
			AvailableModes: []acp.SessionMode{{Id: "code", Name: "Code"}},
		},
		ConfigOptions: []acp.SessionConfigOption{
			{
				Select: &acp.SessionConfigOptionSelect{
					Category: &modeCat,
					Id:       "mode",
					Name:     "Mode",
				},
			},
		},
	}
	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return newResp, nil
	})
	assert.Empty(t, ext.effortCurrentID)
	assert.Empty(t, ext.efforts)
}

func TestExtractSessionState_NewResp_NoModelList_NoStdoutFilter(t *testing.T) {
	// Covers line 118-120: "acp: no model list from configOptions" (no stdoutFilter)
	agent := &model.Agent{ID: "test-no-model-no-filter", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-no-model-no-filter")
	// No stdoutFilter set

	newResp := &acp.NewSessionResponse{
		ConfigOptions: []acp.SessionConfigOption{},
	}
	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return newResp, nil
	})
	assert.Empty(t, ext.modelCurrentID)
	assert.Empty(t, ext.models)
}

func TestExtractSessionState_NewResp_StdoutFilterNoCache(t *testing.T) {
	// Covers line 115-117: stdoutFilter exists but GetAndClearCachedModels returns nil
	agent := &model.Agent{ID: "test-filter-no-cache", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-filter-no-cache")

	filter := newACPStdoutFilter(strings.NewReader(""))
	defer filter.Close()
	// Don't set cachedModels — it's nil
	conn.stdoutFilter = filter

	newResp := &acp.NewSessionResponse{
		ConfigOptions: []acp.SessionConfigOption{},
	}
	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return newResp, nil
	})
	assert.Empty(t, ext.modelCurrentID)
	assert.Empty(t, ext.models)
}

// ---------------------------------------------------------------------------
// applyExtractedState — preserves user's existing selections
// ---------------------------------------------------------------------------

func TestApplyExtractedState_PreservesExistingSelection(t *testing.T) {
	// When the user has already set a mode/effort/model, applyExtractedState
	// should preserve those selections over the agent's defaults.
	agent := &model.Agent{ID: "test-preserve-sel", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-preserve-sel")

	// Simulate user's existing selections (set by PreApply before CacheNewSessionState)
	conn.SetCurrentModeID("ask")
	conn.SetCurrentThinkingEffortID("low")
	conn.SetCurrentModelID("gpt-4o")

	ext := sessionStateExtracted{
		modeCurrentID:   "code",
		effortCurrentID: "high",
		modelCurrentID:  "claude-3.5",
		modes:           []ModeDef{{ID: "code", Name: "Code"}, {ID: "ask", Name: "Ask"}},
		efforts:         []ThinkingEffortDef{{ID: "high", Name: "High"}, {ID: "low", Name: "Low"}},
		models:          []model.AgentModel{{ID: "claude-3.5", Name: "Claude 3.5"}, {ID: "gpt-4o", Name: "GPT-4o"}},
		configState:     &ConfigOptionState{ConfigID: "mode", CurrentID: "code"},
	}
	conn.applyExtractedState(ext)

	// User's selections should be preserved
	assert.Equal(t, "ask", conn.GetCurrentModeID())
	assert.Equal(t, "low", conn.GetCurrentThinkingEffortID())
	assert.Equal(t, "gpt-4o", conn.GetCurrentModelID())
}

func TestApplyExtractedState_ConfigStateCurrentIDUpdated(t *testing.T) {
	// When user's existing mode selection differs from the agent's default,
	// configState.CurrentID should be updated to match the preserved mode.
	agent := &model.Agent{ID: "test-config-sync", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-config-sync")
	conn.SetCurrentModeID("ask")

	ext := sessionStateExtracted{
		modeCurrentID: "code",
		modes:         []ModeDef{{ID: "code", Name: "Code"}, {ID: "ask", Name: "Ask"}},
		configState:   &ConfigOptionState{ConfigID: "mode", CurrentID: "code"},
	}
	conn.applyExtractedState(ext)

	assert.Equal(t, "ask", conn.GetCurrentModeID())
}

// ---------------------------------------------------------------------------
// isPeerDisconnectMsg tests
// ---------------------------------------------------------------------------

func TestIsPeerDisconnectMsg_PeerDisconnected(t *testing.T) {
	assert.True(t, isPeerDisconnectMsg("peer disconnected before response"))
}

func TestIsPeerDisconnectMsg_BrokenPipe(t *testing.T) {
	assert.True(t, isPeerDisconnectMsg("write |1: broken pipe"))
}

func TestIsPeerDisconnectMsg_OtherMessage(t *testing.T) {
	assert.False(t, isPeerDisconnectMsg("timeout exceeded"))
}

func TestIsPeerDisconnectMsg_BothPatterns(t *testing.T) {
	assert.True(t, isPeerDisconnectMsg("peer disconnected and broken pipe"))
}

// ---------------------------------------------------------------------------
// isACPDeadlineMsg tests
// ---------------------------------------------------------------------------

func TestIsACPDeadlineMsg_ContextDeadlineExceeded(t *testing.T) {
	assert.True(t, isACPDeadlineMsg("context deadline exceeded"))
}

func TestIsACPDeadlineMsg_ContextDeadlineExceededInLongerMessage(t *testing.T) {
	assert.True(t, isACPDeadlineMsg("Internal error: context deadline exceeded"))
}

func TestIsACPDeadlineMsg_OtherMessage(t *testing.T) {
	assert.False(t, isACPDeadlineMsg("timeout exceeded"))
	assert.False(t, isACPDeadlineMsg("peer disconnected"))
}

// ---------------------------------------------------------------------------
// isACPPeerDisconnected tests — deadline exceeded detection
// ---------------------------------------------------------------------------

func TestIsACPPeerDisconnected_DirectDeadlineExceeded(t *testing.T) {
	assert.True(t, isACPPeerDisconnected(context.DeadlineExceeded))
}

func TestIsACPPeerDisconnected_WrappedDeadlineExceeded(t *testing.T) {
	err := fmt.Errorf("acp: session/load: %w", context.DeadlineExceeded)
	assert.True(t, isACPPeerDisconnected(err))
}

func TestIsACPPeerDisconnected_RequestErrorWithDeadlineData(t *testing.T) {
	reqErr := acp.NewInternalError(map[string]any{"error": "context deadline exceeded"})
	assert.True(t, isACPPeerDisconnected(reqErr))
}

func TestIsACPPeerDisconnected_RequestErrorWithPeerDisconnectData(t *testing.T) {
	reqErr := acp.NewInternalError(map[string]any{"error": "peer disconnected before response"})
	assert.True(t, isACPPeerDisconnected(reqErr))
}

func TestIsACPPeerDisconnected_RequestErrorWithOtherData(t *testing.T) {
	reqErr := acp.NewInternalError(map[string]any{"error": "something else"})
	assert.False(t, isACPPeerDisconnected(reqErr))
}

func TestIsACPPeerDisconnected_CancelledContext(t *testing.T) {
	// context.Canceled should NOT be treated as peer disconnect
	assert.False(t, isACPPeerDisconnected(context.Canceled))
}

// ---------------------------------------------------------------------------
// acpInitTimeoutError tests
// ---------------------------------------------------------------------------

func TestIsACPInitTimeout_TypedError(t *testing.T) {
	err := &acpInitTimeoutError{agentID: "codebuddy", timeout: 60 * time.Second, cause: context.DeadlineExceeded}
	assert.True(t, isACPInitTimeout(err))
}

func TestIsACPInitTimeout_OtherErrors(t *testing.T) {
	assert.False(t, isACPInitTimeout(nil))
	assert.False(t, isACPInitTimeout(context.DeadlineExceeded))
	assert.False(t, isACPInitTimeout(fmt.Errorf("acp: initialize: boom")))
}

func TestACPInitTimeoutError_ReportsAgentAndBudget(t *testing.T) {
	err := &acpInitTimeoutError{agentID: "codebuddy", timeout: 60 * time.Second, cause: context.DeadlineExceeded}
	assert.Equal(t, "codebuddy", err.AgentID())
	assert.Equal(t, 60*time.Second, err.Timeout())
	assert.Contains(t, err.Error(), "codebuddy")
	assert.Contains(t, err.Error(), "1m0s")
}

// TestIsACPPeerDisconnected_InitTimeoutIsNotRetryable is the regression guard
// for the double-timeout bug: the SDK reports an Initialize deadline as
// InternalError(-32603) whose data says "context deadline exceeded", which the
// generic deadline heuristic classifies as a retryable disconnect. That made
// ExecuteStream re-run the identical handshake and burn a second 60s before
// reporting failure. An init timeout must therefore be excluded up front.
func TestIsACPPeerDisconnected_InitTimeoutIsNotRetryable(t *testing.T) {
	sdkCause := acp.NewInternalError(map[string]any{"error": "context deadline exceeded"})
	// Sanity: the raw SDK error alone IS classified as retryable — that is
	// exactly why the typed wrapper has to short-circuit.
	require.True(t, isACPPeerDisconnected(sdkCause))

	err := &acpInitTimeoutError{agentID: "codebuddy", timeout: 60 * time.Second, cause: sdkCause}
	assert.False(t, isACPPeerDisconnected(err))
}

// TestIsACPPeerDisconnected_NonInitDeadlineStillRetryable ensures the
// exclusion is scoped to Initialize: a deadline from LoadSession/ResumeSession
// (also surfaced as the same SDK error shape) must stay retryable.
func TestIsACPPeerDisconnected_NonInitDeadlineStillRetryable(t *testing.T) {
	err := fmt.Errorf("acp: session/load: %w",
		acp.NewInternalError(map[string]any{"error": "context deadline exceeded"}))
	assert.True(t, isACPPeerDisconnected(err))
}

// ---------------------------------------------------------------------------
// IsACPSlashCommand tests
// ---------------------------------------------------------------------------

func TestIsACPSlashCommand_ValidCommands(t *testing.T) {
	assert.True(t, IsACPSlashCommand("/reload-plugins"))
	assert.True(t, IsACPSlashCommand("/compact"))
	assert.True(t, IsACPSlashCommand("/help"))
	assert.True(t, IsACPSlashCommand("/memory"))
	assert.True(t, IsACPSlashCommand("/model"))
	assert.True(t, IsACPSlashCommand("/Reload-Plugins"))      // case-insensitive letter
	assert.True(t, IsACPSlashCommand("/reload-plugins arg1")) // with args
	assert.True(t, IsACPSlashCommand("  /compact  "))         // trimmed
}

func TestIsACPSlashCommand_InvalidCommands(t *testing.T) {
	assert.False(t, IsACPSlashCommand("hello"))        // no slash
	assert.False(t, IsACPSlashCommand("/"))            // slash only
	assert.False(t, IsACPSlashCommand("/1abc"))        // digit after slash
	assert.False(t, IsACPSlashCommand("//comment"))    // double slash
	assert.False(t, IsACPSlashCommand(""))             // empty
	assert.False(t, IsACPSlashCommand(" / not a cmd")) // slash with space
}

func TestBuildPromptBlocks_SlashCommandSkipsSystemPrompt(t *testing.T) {
	// Slash commands should NOT have system prompt prepended — ACP agents
	// detect slash commands by the leading "/" and routing depends on it.
	agent := &model.Agent{ID: "test-slash-sys", Backend: "acp-stdio", AcpCommand: "echo"}
	backend, err := NewACPBackend(agent)
	require.NoError(t, err)

	req := ChatRequest{Prompt: "/reload-plugins", SystemPrompt: "Be helpful"}
	blocks := backend.buildPromptBlocks(req)
	require.Len(t, blocks, 1)
	require.NotNil(t, blocks[0].Text)
	assert.Equal(t, "/reload-plugins", blocks[0].Text.Text)
	assert.NotContains(t, blocks[0].Text.Text, "System Instructions")
}

func TestBuildPromptBlocks_SlashCommandWithForkContext(t *testing.T) {
	// Fork context is prepended to slash commands, but the slash command
	// still needs to be at the start of the text. This is a known
	// limitation — fork context + slash command is an unlikely combination.
	agent := &model.Agent{ID: "test-slash-fork", Backend: "acp-stdio", AcpCommand: "echo"}
	backend, err := NewACPBackend(agent)
	require.NoError(t, err)

	req := ChatRequest{
		Prompt:      "/compact",
		ForkContext: "history here",
	}
	blocks := backend.buildPromptBlocks(req)
	require.Len(t, blocks, 1)
	require.NotNil(t, blocks[0].Text)
	// Fork context is prepended, so the slash command is no longer at the start
	assert.Contains(t, blocks[0].Text.Text, "history here")
	assert.Contains(t, blocks[0].Text.Text, "/compact")
}

// TestBuildPromptBlocks_ImagePathsStayInText pins the deliberate removal of the
// inline-image pipeline: attached image paths must remain in the text prompt so
// the agent reads them itself with its Read tool. They must NOT be stripped
// into a ContentBlock::Image (which is what CodeBuddy and other ACP agents used
// to receive, unlike the CLI transport).
//
// The fixture deliberately satisfies EVERY precondition the deleted pipeline
// used to require — a real image file, small enough to inline, located inside
// WorkDir — so that the only reason no image block appears is that the pipeline
// is gone, not that a precondition happened to be unmet. (The old gate also
// required the agent's PromptCapabilities.Image; that capability and its
// registry accessors were removed with the pipeline, so it can no longer be
// forced here — the file/workdir preconditions are the ones this test can pin.)
func TestBuildPromptBlocks_ImagePathsStayInText(t *testing.T) {
	agent := &model.Agent{ID: "test-build-prompt-imgpath", Backend: "acp-stdio", AcpCommand: "echo"}
	backend, err := NewACPBackend(agent)
	require.NoError(t, err)

	dir := t.TempDir()
	pngPath := filepath.Join(dir, "pic.png")
	require.NoError(t, os.WriteFile(pngPath, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00}, 0o644))

	prompt := "[Current file: " + pngPath + "]\n这是什么"
	req := ChatRequest{Prompt: prompt, WorkDir: dir}
	blocks := backend.buildPromptBlocks(req)

	// Exactly one block: a single text block, no appended image content block.
	require.Len(t, blocks, 1)
	require.NotNil(t, blocks[0].Text)
	assert.Nil(t, blocks[0].Image)
	// The image path survives verbatim in the text — the agent reads it itself.
	assert.Equal(t, prompt, blocks[0].Text.Text)
	assert.Contains(t, blocks[0].Text.Text, pngPath)
}

// TestEmitPromptResponseUsage_NilCachedState verifies that emitting a
// PromptResponse.Usage before any UsageUpdate notification (so cachedUsageState
// is still nil) does not panic — the regression for issue #363. With no window
// info and no usageByCategory, used stays 0 and InputTokens is NOT promoted to
// used (it is the session-cumulative input, not the current context occupancy).
func TestEmitPromptResponseUsage_NilCachedState(t *testing.T) {
	agent := &model.Agent{ID: "test-usage-nil", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-usage-nil")
	require.Nil(t, conn.GetCachedUsageState())

	streamCh := make(chan StreamEvent, 8)
	cachedRead := int64(5)
	cachedWrite := int64(6)
	thought := int64(7)
	usage := &acp.Usage{
		InputTokens:       10,
		OutputTokens:      20,
		TotalTokens:       30,
		CachedReadTokens:  &cachedRead,
		CachedWriteTokens: &cachedWrite,
		ThoughtTokens:     &thought,
	}

	conn.emitPromptResponseUsage(usage, nil, "", streamCh)
	close(streamCh)

	var meta, usageUpdate *StreamEvent
	for ev := range streamCh {
		if ev.Type == "metadata" {
			meta = &ev
		}
		if ev.Type == "usage_update" {
			usageUpdate = &ev
		}
	}
	require.NotNil(t, meta, "metadata event should be emitted")
	require.Equal(t, 10, meta.Meta.InputTokens)
	require.Equal(t, 20, meta.Meta.OutputTokens)
	assert.Equal(t, 30, meta.Meta.TotalTokens)
	assert.Equal(t, 5, meta.Meta.CachedReadTokens)
	assert.Equal(t, 6, meta.Meta.CachedWriteTokens)
	assert.Equal(t, 7, meta.Meta.ThoughtTokens)
	// Total (30) equals Input+Output, so the cache counters claim to be inside
	// a 10-token prompt that cannot hold 11 cached tokens: the split is left
	// empty rather than reporting a 5-hit / 0-miss 100% hit rate.
	assert.Equal(t, 0, meta.Meta.CacheHitTokens)
	assert.Equal(t, 0, meta.Meta.CacheMissTokens)

	require.NotNil(t, usageUpdate, "usage_update event should be emitted")
	u := usageUpdate.Usage
	require.NotNil(t, u)
	// cachedUsageState was nil → no panic. No window info and no
	// usageByCategory, so used stays 0; InputTokens is not promoted to used.
	assert.Equal(t, 0, u.Used)
	assert.Equal(t, 0, u.Size, "no window size known yet — size stays 0 until a notification reports it")
	assert.Equal(t, 0.0, u.Cost)
	assert.Equal(t, "", u.Currency)
	assert.Equal(t, 10, u.InputTokens)
	assert.Equal(t, 20, u.OutputTokens)
	assert.Equal(t, 30, u.TotalTokens)
	assert.Equal(t, 5, u.CachedReadTokens)
	assert.Equal(t, 6, u.CachedWriteTokens)
	assert.Equal(t, 7, u.ThoughtTokens)

	// The state should now be cached for subsequent calls.
	assert.Equal(t, 10, conn.GetCachedUsageState().InputTokens)
}

// TestEmitPromptResponseUsage_WithCachedState verifies that when a
// cachedUsageState is already present (from a prior UsageUpdate), the
// Used/Size/Cost/Currency are preserved from it. It also asserts the cost
// reaches the metadata event's CostUSD (claude reports cost on the final
// usage_update; without this the chat_metadata.cost_usd column stays 0).
func TestEmitPromptResponseUsage_WithCachedState(t *testing.T) {
	agent := &model.Agent{ID: "test-usage-cached", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-usage-cached")
	conn.SetCachedUsageState(&UsageState{Used: 100, Size: 1000, Cost: 1.5, Currency: "USD"})

	streamCh := make(chan StreamEvent, 8)
	usage := &acp.Usage{InputTokens: 10, OutputTokens: 20, TotalTokens: 30}
	conn.emitPromptResponseUsage(usage, nil, "", streamCh)
	close(streamCh)

	var metadataEvt, usageUpdate *StreamEvent
	for ev := range streamCh {
		if ev.Type == "metadata" {
			metadataEvt = &ev
		}
		if ev.Type == "usage_update" {
			usageUpdate = &ev
		}
	}
	require.NotNil(t, metadataEvt)
	assert.Equal(t, 1.5, metadataEvt.Meta.CostUSD, "usage_update cost must persist into message metadata CostUSD")
	assert.Equal(t, 10, metadataEvt.Meta.InputTokens)

	require.NotNil(t, usageUpdate)
	u := usageUpdate.Usage
	require.NotNil(t, u)
	assert.Equal(t, 100, u.Used)
	assert.Equal(t, 1000, u.Size)
	assert.Equal(t, 1.5, u.Cost)
	assert.Equal(t, "USD", u.Currency)
}

// TestEmitPromptResponseUsage_CachedCostZero verifies that when the cached
// usage state carries no cost (CodeBuddy has no USD cost; opencode reports 0),
// CostUSD stays at its existing value and no spurious cost is invented.
func TestEmitPromptResponseUsage_CachedCostZero(t *testing.T) {
	agent := &model.Agent{ID: "test-usage-costzero", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-usage-costzero")
	conn.SetCachedUsageState(&UsageState{Used: 50, Size: 200000, Cost: 0, Currency: "USD"})

	streamCh := make(chan StreamEvent, 8)
	usage := &acp.Usage{InputTokens: 10, OutputTokens: 20, TotalTokens: 30}
	conn.emitPromptResponseUsage(usage, nil, "", streamCh)
	close(streamCh)

	var metadataEvt *StreamEvent
	for ev := range streamCh {
		if ev.Type == "metadata" {
			metadataEvt = &ev
		}
	}
	require.NotNil(t, metadataEvt)
	assert.Equal(t, 0.0, metadataEvt.Meta.CostUSD, "zero cached cost must not set CostUSD")
}

// TestEmitPromptResponseUsage_CodeBuddyCostDiscarded verifies the turn-final
// half of the CodeBuddy credit-as-cost guard: even when the cached usage state
// carries a cost, CodeBuddy must not persist it as message CostUSD, because
// that value is a credit number, not money. The genuine credit from
// _meta.usage.credit still reaches the metadata record.
func TestEmitPromptResponseUsage_CodeBuddyCostDiscarded(t *testing.T) {
	agent := &model.Agent{ID: "test-usage-cbcost", Backend: "codebuddy", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-usage-cbcost")
	// A cost of 1.48 here is CodeBuddy's credit (the notification path now
	// discards it, so this simulates a stale/legacy cache entry).
	conn.SetCachedUsageState(&UsageState{Used: 29495, Size: 200000, Cost: 1.48})

	streamCh := make(chan StreamEvent, 8)
	usage := &acp.Usage{InputTokens: 29495, OutputTokens: 3, TotalTokens: 29498}
	respMeta := map[string]any{
		"usage": map[string]any{"credit": 1.48},
	}
	conn.emitPromptResponseUsage(usage, respMeta, "", streamCh)
	close(streamCh)

	var metadataEvt, usageEvt *StreamEvent
	for ev := range streamCh {
		if ev.Type == "metadata" {
			metadataEvt = &ev
		}
		if ev.Type == "usage_update" {
			usageEvt = &ev
		}
	}
	require.NotNil(t, metadataEvt)
	assert.Equal(t, 0.0, metadataEvt.Meta.CostUSD, "CodeBuddy credit must not be persisted as USD cost")
	assert.Equal(t, 1.48, metadataEvt.Meta.Credit, "the real credit is persisted on its own field")

	// The forwarded usage_update payload is persisted into
	// chat_sessions.context_state.usage.cost, so it must be guarded too — not
	// only the metadata event.
	require.NotNil(t, usageEvt)
	require.NotNil(t, usageEvt.Usage)
	assert.Equal(t, 0.0, usageEvt.Usage.Cost, "the forwarded usage payload must not leak credit as cost")
	assert.Equal(t, "", usageEvt.Usage.Currency, "no fabricated currency for the discarded cost")
	assert.Equal(t, 1.48, usageEvt.Usage.Credit, "real credit still flows to the frontend")
}

// TestEmitPromptResponseUsage_NilUsage verifies that a nil PromptResponse.Usage
// with non-empty _meta (CodeBuddy pattern: no PromptResponse.Usage, but quota /
// trace present) does not panic and still persists the meta detail. Regression
// for the nil-dereference observed when the PromptResponse carried only _meta.
func TestEmitPromptResponseUsage_NilUsage(t *testing.T) {
	agent := &model.Agent{ID: "test-usage-nilusage", Backend: "codebuddy", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-usage-nilusage")

	streamCh := make(chan StreamEvent, 8)
	// CodeBuddy PromptResponse._meta carries codebuddy.ai/* trace but no usage.
	respMeta := map[string]any{
		"codebuddy.ai/requestId": "req-xyz",
		"codebuddy.ai/outcome":   "SUCCESS",
	}
	conn.emitPromptResponseUsage(nil, respMeta, "", streamCh)
	close(streamCh)

	var metaEvt, usageEvt *StreamEvent
	for ev := range streamCh {
		if ev.Type == "metadata" {
			metaEvt = &ev
		}
		if ev.Type == "usage_update" {
			usageEvt = &ev
		}
	}
	require.NotNil(t, metaEvt, "metadata event should be emitted even with nil usage")
	assert.Equal(t, "req-xyz", metaEvt.Meta.RequestID)
	assert.Equal(t, "SUCCESS", metaEvt.Meta.Outcome)

	require.NotNil(t, usageEvt, "usage_update event should be emitted even with nil usage")
	assert.Equal(t, 0, usageEvt.Usage.InputTokens)
}

// TestEmitPromptResponseUsage_PersistsStopReason verifies the ACP-standard
// PromptResponse.stopReason (Claude/Codex report it at the top level, not in
// _meta) is persisted onto the metadata record so chat_metadata.stop_reason
// reflects why the turn ended.
func TestEmitPromptResponseUsage_PersistsStopReason(t *testing.T) {
	agent := &model.Agent{ID: "test-usage-stopreason", Backend: "claude", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-usage-stopreason")

	streamCh := make(chan StreamEvent, 8)
	usage := &acp.Usage{InputTokens: 142, OutputTokens: 18, TotalTokens: 41252}
	conn.emitPromptResponseUsage(usage, nil, "end_turn", streamCh)
	close(streamCh)

	var metaEvt *StreamEvent
	for ev := range streamCh {
		if ev.Type == "metadata" {
			metaEvt = &ev
		}
	}
	require.NotNil(t, metaEvt, "metadata event should be emitted")
	assert.Equal(t, "end_turn", metaEvt.Meta.StopReason)
	assert.Equal(t, 142, metaEvt.Meta.InputTokens)
	assert.Equal(t, 18, metaEvt.Meta.OutputTokens)
	assert.Equal(t, 41252, metaEvt.Meta.TotalTokens)
}

// TestEmitPromptResponseUsage_StandardACPCacheAndThought verifies that standard
// ACP PromptResponse.Usage (without private _meta extensions, e.g. agy acp)
// preserves TotalTokens, CachedReadTokens, CachedWriteTokens, and ThoughtTokens
// on the metadata event and normalizes InputTokens / CacheHitTokens /
// CacheMissTokens without double-counting.
func TestEmitPromptResponseUsage_StandardACPCacheAndThought(t *testing.T) {
	t.Run("cache excluded from inputTokens (agy acp shape)", func(t *testing.T) {
		agent := &model.Agent{ID: "test-agy-usage", Backend: "antigravity", AcpCommand: "echo"}
		conn := newACPConn(agent, "test-agy-usage")

		streamCh := make(chan StreamEvent, 8)
		var cachedRead int64 = 402992
		var thought int64 = 42
		usage := &acp.Usage{
			InputTokens:      2200,
			OutputTokens:     79,
			TotalTokens:      405271, // 2200 + 79 + 402992
			CachedReadTokens: &cachedRead,
			ThoughtTokens:    &thought,
		}
		conn.emitPromptResponseUsage(usage, nil, "end_turn", streamCh)
		close(streamCh)

		var metaEvt *StreamEvent
		for ev := range streamCh {
			if ev.Type == "metadata" {
				metaEvt = &ev
			}
		}
		require.NotNil(t, metaEvt)
		assert.Equal(t, 405192, metaEvt.Meta.InputTokens, "inputTokens normalized to full prompt (uncached + cachedRead)")
		assert.Equal(t, 79, metaEvt.Meta.OutputTokens)
		assert.Equal(t, 405271, metaEvt.Meta.TotalTokens)
		assert.Equal(t, 402992, metaEvt.Meta.CachedReadTokens)
		assert.Equal(t, 0, metaEvt.Meta.CachedWriteTokens)
		assert.Equal(t, 42, metaEvt.Meta.ThoughtTokens)
		assert.Equal(t, 402992, metaEvt.Meta.CacheHitTokens)
		assert.Equal(t, 2200, metaEvt.Meta.CacheMissTokens)
	})

	t.Run("cache and thought excluded from input/output", func(t *testing.T) {
		agent := &model.Agent{ID: "test-acp-thought-excl", Backend: "acp-stdio", AcpCommand: "echo"}
		conn := newACPConn(agent, "test-acp-thought-excl")

		streamCh := make(chan StreamEvent, 8)
		var cachedRead int64 = 8000
		var cachedWrite int64 = 500
		var thought int64 = 300
		usage := &acp.Usage{
			InputTokens:       1000,
			OutputTokens:      200,
			TotalTokens:       10000, // 1000 + 200 + 8000 + 500 + 300
			CachedReadTokens:  &cachedRead,
			CachedWriteTokens: &cachedWrite,
			ThoughtTokens:     &thought,
		}
		conn.emitPromptResponseUsage(usage, nil, "", streamCh)
		close(streamCh)

		var metaEvt *StreamEvent
		for ev := range streamCh {
			if ev.Type == "metadata" {
				metaEvt = &ev
			}
		}
		require.NotNil(t, metaEvt)
		assert.Equal(t, 9500, metaEvt.Meta.InputTokens)
		assert.Equal(t, 200, metaEvt.Meta.OutputTokens)
		assert.Equal(t, 10000, metaEvt.Meta.TotalTokens)
		assert.Equal(t, 8000, metaEvt.Meta.CachedReadTokens)
		assert.Equal(t, 500, metaEvt.Meta.CachedWriteTokens)
		assert.Equal(t, 300, metaEvt.Meta.ThoughtTokens)
		assert.Equal(t, 8000, metaEvt.Meta.CacheHitTokens)
		assert.Equal(t, 1000, metaEvt.Meta.CacheMissTokens)
	})

	t.Run("cache already included in inputTokens (no double count)", func(t *testing.T) {
		agent := &model.Agent{ID: "test-acp-cache-incl", Backend: "acp-stdio", AcpCommand: "echo"}
		conn := newACPConn(agent, "test-acp-cache-incl")

		streamCh := make(chan StreamEvent, 8)
		var cachedRead int64 = 8000
		var thought int64 = 50
		usage := &acp.Usage{
			InputTokens:      10000,
			OutputTokens:     200,
			TotalTokens:      10200, // 10000 + 200
			CachedReadTokens: &cachedRead,
			ThoughtTokens:    &thought,
		}
		conn.emitPromptResponseUsage(usage, nil, "", streamCh)
		close(streamCh)

		var metaEvt *StreamEvent
		for ev := range streamCh {
			if ev.Type == "metadata" {
				metaEvt = &ev
			}
		}
		require.NotNil(t, metaEvt)
		assert.Equal(t, 10000, metaEvt.Meta.InputTokens, "inputTokens must not be double-counted")
		assert.Equal(t, 200, metaEvt.Meta.OutputTokens)
		assert.Equal(t, 10200, metaEvt.Meta.TotalTokens)
		assert.Equal(t, 8000, metaEvt.Meta.CachedReadTokens)
		assert.Equal(t, 50, metaEvt.Meta.ThoughtTokens)
		assert.Equal(t, 8000, metaEvt.Meta.CacheHitTokens)
		assert.Equal(t, 2000, metaEvt.Meta.CacheMissTokens)
	})

	t.Run("cache outside input and thought outside output", func(t *testing.T) {
		agent := &model.Agent{ID: "test-acp-thought-and-cache", Backend: "acp-stdio", AcpCommand: "echo"}
		conn := newACPConn(agent, "test-acp-thought-and-cache")

		streamCh := make(chan StreamEvent, 8)
		var cachedRead int64 = 5000
		var thought int64 = 400
		usage := &acp.Usage{
			InputTokens:      1000,
			OutputTokens:     200,
			TotalTokens:      6600, // 1000 + 200 + 5000 + 400
			CachedReadTokens: &cachedRead,
			ThoughtTokens:    &thought,
		}
		conn.emitPromptResponseUsage(usage, nil, "", streamCh)
		close(streamCh)

		var metaEvt *StreamEvent
		for ev := range streamCh {
			if ev.Type == "metadata" {
				metaEvt = &ev
			}
		}
		require.NotNil(t, metaEvt)
		assert.Equal(t, 6000, metaEvt.Meta.InputTokens)
		assert.Equal(t, 200, metaEvt.Meta.OutputTokens)
		assert.Equal(t, 400, metaEvt.Meta.ThoughtTokens)
		assert.Equal(t, 6600, metaEvt.Meta.TotalTokens)
		assert.Equal(t, 5000, metaEvt.Meta.CacheHitTokens)
		assert.Equal(t, 1000, metaEvt.Meta.CacheMissTokens)
		// Thought has its own ledger column, so the row still adds up to Total.
		assert.Equal(t, metaEvt.Meta.TotalTokens,
			metaEvt.Meta.InputTokens+metaEvt.Meta.OutputTokens+metaEvt.Meta.ThoughtTokens)
	})

	t.Run("cache inside input with thought outside output", func(t *testing.T) {
		agent := &model.Agent{ID: "test-acp-thought-incl", Backend: "acp-stdio", AcpCommand: "echo"}
		conn := newACPConn(agent, "test-acp-thought-incl")

		streamCh := make(chan StreamEvent, 8)
		var cachedRead int64 = 3000
		var thought int64 = 100
		usage := &acp.Usage{
			InputTokens:      9000,
			OutputTokens:     500,
			TotalTokens:      9600, // 9000 + 500 + 100
			CachedReadTokens: &cachedRead,
			ThoughtTokens:    &thought,
		}
		conn.emitPromptResponseUsage(usage, nil, "", streamCh)
		close(streamCh)

		var metaEvt *StreamEvent
		for ev := range streamCh {
			if ev.Type == "metadata" {
				metaEvt = &ev
			}
		}
		require.NotNil(t, metaEvt)
		assert.Equal(t, 9000, metaEvt.Meta.InputTokens)
		assert.Equal(t, 3000, metaEvt.Meta.CacheHitTokens)
		assert.Equal(t, 6000, metaEvt.Meta.CacheMissTokens)
		assert.Equal(t, 100, metaEvt.Meta.ThoughtTokens)
	})

	t.Run("inconsistent total leaves the split empty", func(t *testing.T) {
		agent := &model.Agent{ID: "test-acp-odd-usage", Backend: "acp-stdio", AcpCommand: "echo"}
		conn := newACPConn(agent, "test-acp-odd-usage")

		streamCh := make(chan StreamEvent, 8)
		var cachedRead int64 = 8000
		usage := &acp.Usage{
			InputTokens:      1000,
			OutputTokens:     200,
			TotalTokens:      9999, // matches neither convention
			CachedReadTokens: &cachedRead,
		}
		conn.emitPromptResponseUsage(usage, nil, "", streamCh)
		close(streamCh)

		var metaEvt *StreamEvent
		for ev := range streamCh {
			if ev.Type == "metadata" {
				metaEvt = &ev
			}
		}
		require.NotNil(t, metaEvt)
		// Raw counters survive, but no hit/miss split is invented: a hit with a
		// zero miss would render as a 100% cache hit rate.
		assert.Equal(t, 8000, metaEvt.Meta.CachedReadTokens)
		assert.Equal(t, 1000, metaEvt.Meta.InputTokens)
		assert.Equal(t, 0, metaEvt.Meta.CacheHitTokens)
		assert.Equal(t, 0, metaEvt.Meta.CacheMissTokens)
	})

	t.Run("no total reported leaves the split empty", func(t *testing.T) {
		agent := &model.Agent{ID: "test-acp-no-total", Backend: "acp-stdio", AcpCommand: "echo"}
		conn := newACPConn(agent, "test-acp-no-total")

		streamCh := make(chan StreamEvent, 8)
		var cachedRead int64 = 3000
		usage := &acp.Usage{
			InputTokens:      4000,
			OutputTokens:     100,
			CachedReadTokens: &cachedRead,
		}
		conn.emitPromptResponseUsage(usage, nil, "", streamCh)
		close(streamCh)

		var metaEvt *StreamEvent
		for ev := range streamCh {
			if ev.Type == "metadata" {
				metaEvt = &ev
			}
		}
		require.NotNil(t, metaEvt)
		assert.Equal(t, 4000, metaEvt.Meta.InputTokens)
		assert.Equal(t, 3000, metaEvt.Meta.CachedReadTokens)
		assert.Equal(t, 0, metaEvt.Meta.CacheHitTokens)
		assert.Equal(t, 0, metaEvt.Meta.CacheMissTokens)
	})

	t.Run("nil guard does not panic", func(t *testing.T) {
		applyPromptResponseUsageToMetadata(nil, &acp.Usage{InputTokens: 1})
		m := &Metadata{}
		applyPromptResponseUsageToMetadata(m, nil)
		assert.Equal(t, 0, m.InputTokens)
	})
}

// ---------------------------------------------------------------------------
// ScheduleCommandsReEmit tests (issue #383 plugin race fix)
// ---------------------------------------------------------------------------

func TestScheduleCommandsReEmit_FiresAndEmits(t *testing.T) {
	agent := &model.Agent{ID: "test-schedule-emit", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-schedule-emit")

	// Pre-populate registry with commands
	GetAgentCapabilityRegistry().UpdateCommands(agent.ID, []AvailableCommandInfo{
		{Name: "compact", Description: "Compact history"},
		{Name: "brainstorm", Description: "Brainstorm ideas"},
	})

	ch := make(chan StreamEvent, 64)
	stop := conn.ScheduleCommandsReEmit(ch, 50*time.Millisecond)
	defer stop()

	// Wait for the timer to fire by polling the channel instead of guessing.
	var events []StreamEvent
	if !waitFor(t, 2*time.Second, func() bool {
		events = drainStreamEvents(ch)
		return len(events) > 0
	}) {
		t.Fatal("commands_update was never emitted")
	}
	require.Len(t, events, 1)
	assert.Equal(t, "commands_update", events[0].Type)
	require.Len(t, events[0].Commands, 2)
	assert.Equal(t, "compact", events[0].Commands[0].Name)
	assert.Equal(t, "brainstorm", events[0].Commands[1].Name)
}

func TestScheduleCommandsReEmit_StopCancelsTimer(t *testing.T) {
	agent := &model.Agent{ID: "test-schedule-stop", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-schedule-stop")

	GetAgentCapabilityRegistry().UpdateCommands(agent.ID, []AvailableCommandInfo{
		{Name: "compact", Description: "Compact history"},
	})

	ch := make(chan StreamEvent, 64)
	stop := conn.ScheduleCommandsReEmit(ch, 50*time.Millisecond)
	stop() // Cancel immediately

	// Intentional negative-observation window: wait past the timer deadline to
	// prove the cancelled timer never fires. There is no positive signal.
	time.Sleep(100 * time.Millisecond)

	events := drainStreamEvents(ch)
	assert.Empty(t, events, "no events expected when timer is cancelled")
}

func TestScheduleCommandsReEmit_NoCommands_NoEmit(t *testing.T) {
	agent := &model.Agent{ID: "test-schedule-nocmds", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-schedule-nocmds")
	// No commands in registry

	ch := make(chan StreamEvent, 64)
	stop := conn.ScheduleCommandsReEmit(ch, 50*time.Millisecond)
	defer stop()

	// Intentional negative-observation window: wait past the timer deadline to
	// prove no event is emitted when the registry has no commands.
	time.Sleep(100 * time.Millisecond)

	events := drainStreamEvents(ch)
	assert.Empty(t, events, "no events expected when registry has no commands")
}

// ---------------------------------------------------------------------------
// Wire config-option id resolution (category → agent-advertised id)
// ---------------------------------------------------------------------------

func TestBuildSelectStatesCaptureConfigID(t *testing.T) {
	// The builders must retain the config-option id the agent advertised so
	// senders can address the option by the agent's own id (e.g. "effort")
	// instead of the historical hardcoded "thinkingEffort".
	effortCat := acp.SessionConfigOptionCategoryThoughtLevel
	modelCat := acp.SessionConfigOptionCategoryModel

	es := buildThinkingEffortStateFromSelect(&acp.SessionConfigOptionSelect{
		Category:     &effortCat,
		Id:           "effort",
		CurrentValue: "max",
		Options: acp.SessionConfigSelectOptions{
			Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
				{Value: "max", Name: "Max"},
			},
		},
	})
	assert.Equal(t, "effort", es.ConfigID)

	ml := buildModelListStateFromSelect(&acp.SessionConfigOptionSelect{
		Category:     &modelCat,
		Id:           "model",
		CurrentValue: "sonnet",
		Options: acp.SessionConfigSelectOptions{
			Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
				{Value: "sonnet", Name: "Sonnet"},
			},
		},
	})
	assert.Equal(t, "model", ml.ConfigID)
}

func TestResolveWireConfigID_FallbackWhenUnadvertised(t *testing.T) {
	agent := &model.Agent{ID: "test-wire-id-fallback", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-wire-id-fallback")

	// No extraction ran → historical hardcoded ids must be used unchanged.
	assert.Equal(t, "thinkingEffort", conn.resolveWireConfigID("thought_level", "thinkingEffort"))
	assert.Equal(t, "model", conn.resolveWireConfigID("model", "model"))
	assert.Equal(t, "mode", conn.resolveWireConfigID("mode", "mode"))
}

func TestResolveWireConfigID_UsesAdvertisedIDs(t *testing.T) {
	// claude-agent-acp advertises "effort" while the legacy hardcoded id was
	// "thinkingEffort" — after caching session state, sends must resolve to
	// the agent's own ids. A distinct mode id ("sessionMode") proves arbitrary
	// agents are honored too.
	agent := &model.Agent{ID: "test-wire-id-advertised", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-wire-id-advertised")

	modeCat := acp.SessionConfigOptionCategoryMode
	effortCat := acp.SessionConfigOptionCategoryThoughtLevel
	modelCat := acp.SessionConfigOptionCategoryModel
	sessResp := &acp.NewSessionResponse{
		SessionId: acp.SessionId("acp-wire-id"),
		ConfigOptions: []acp.SessionConfigOption{
			{Select: &acp.SessionConfigOptionSelect{
				Category: &modeCat, Id: "sessionMode", CurrentValue: "auto",
				Options: acp.SessionConfigSelectOptions{Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{{Value: "auto", Name: "Auto"}}},
			}},
			{Select: &acp.SessionConfigOptionSelect{
				Category: &effortCat, Id: "effort", CurrentValue: "max",
				Options: acp.SessionConfigSelectOptions{Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{{Value: "max", Name: "Max"}}},
			}},
			{Select: &acp.SessionConfigOptionSelect{
				Category: &modelCat, Id: "model", CurrentValue: "sonnet",
				Options: acp.SessionConfigSelectOptions{Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{{Value: "sonnet", Name: "Sonnet"}}},
			}},
		},
	}
	conn.mu.Lock()
	conn.lastNewSessionResp = sessResp
	conn.mu.Unlock()

	conn.CacheNewSessionState()

	assert.Equal(t, "effort", conn.resolveWireConfigID("thought_level", "thinkingEffort"))
	assert.Equal(t, "sessionMode", conn.resolveWireConfigID("mode", "mode"))
	assert.Equal(t, "model", conn.resolveWireConfigID("model", "model"))
}

func TestResolveWireConfigID_KeepsPriorIDsOnPartialExtraction(t *testing.T) {
	// A later extraction without configOptions (e.g. a bare resume response)
	// must not erase previously advertised ids.
	agent := &model.Agent{ID: "test-wire-id-partial", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-wire-id-partial")

	effortCat := acp.SessionConfigOptionCategoryThoughtLevel
	sessResp := &acp.NewSessionResponse{
		SessionId: acp.SessionId("acp-wire-partial"),
		ConfigOptions: []acp.SessionConfigOption{
			{Select: &acp.SessionConfigOptionSelect{
				Category: &effortCat, Id: "effort", CurrentValue: "high",
				Options: acp.SessionConfigSelectOptions{Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{{Value: "high", Name: "High"}}},
			}},
		},
	}
	conn.mu.Lock()
	conn.lastNewSessionResp = sessResp
	conn.mu.Unlock()
	conn.CacheNewSessionState()
	assert.Equal(t, "effort", conn.resolveWireConfigID("thought_level", "thinkingEffort"))

	// Resume with no configOptions at all.
	conn.mu.Lock()
	conn.lastResumeSessionResp = &acp.ResumeSessionResponse{}
	conn.mu.Unlock()
	conn.MergeResumedSessionState()
	assert.Equal(t, "effort", conn.resolveWireConfigID("thought_level", "thinkingEffort"), "advertised id must survive a configOptions-free resume")
}

func TestMergeLoadedSessionStatePopulatesWireConfigIDs(t *testing.T) {
	// The LoadSession path (#427) must populate the wire-id map too, so
	// reopened sessions also send config ids the agent recognizes.
	agent := &model.Agent{ID: "test-wire-id-load", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-wire-id-load")

	effortCat := acp.SessionConfigOptionCategoryThoughtLevel
	loadResp := &acp.LoadSessionResponse{
		ConfigOptions: []acp.SessionConfigOption{
			{Select: &acp.SessionConfigOptionSelect{
				Category: &effortCat, Id: "effort", CurrentValue: "max",
				Options: acp.SessionConfigSelectOptions{Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{{Value: "max", Name: "Max"}}},
			}},
		},
	}
	conn.mu.Lock()
	conn.lastLoadSessionResp = loadResp
	conn.mu.Unlock()

	conn.MergeResumedSessionState() // falls back to the load response

	assert.Equal(t, "effort", conn.resolveWireConfigID("thought_level", "thinkingEffort"))
}

// CodeBuddy reports its model list twice: as a `category: "model"` config
// option and as the legacy `models` extension. Only the extension carries
// `_meta.credits`, and the config option wins extraction — without the merge
// the picker loses the multiplier entirely (issue #657).
func TestExtractSessionState_NewResp_MergesCreditsFromModelExtension(t *testing.T) {
	agent := &model.Agent{ID: "test-merge-credits", Backend: "codebuddy", AcpCommand: "codebuddy --acp"}
	conn := newACPConn(agent, "test-merge-credits")

	modelCat := acp.SessionConfigOptionCategoryModel
	newResp := &acp.NewSessionResponse{
		ConfigOptions: []acp.SessionConfigOption{{
			Select: &acp.SessionConfigOptionSelect{
				Category:     &modelCat,
				Id:           "model",
				Name:         "Model",
				CurrentValue: "deepseek-v4-flash",
				Options: acp.SessionConfigSelectOptions{
					Ungrouped: &acp.SessionConfigSelectOptionsUngrouped{
						{Value: "deepseek-v4-flash", Name: "Deepseek-V4-Flash"},
						// An agent that puts the multiplier on the option itself
						// must not be overwritten by the extension.
						{Value: "glm-5.3", Name: "GLM 5.3", Meta: acptest.Meta(map[string]any{"credits": "x0.4 credits"})},
					},
				},
			},
		}},
	}

	filter := newACPStdoutFilter(strings.NewReader(""))
	defer filter.Close()
	filter.modelsMu.Lock()
	filter.cachedModels = &ModelListState{
		CurrentModelID: "deepseek-v4-flash",
		Models: []model.AgentModel{
			{ID: "deepseek-v4-flash", Name: "Deepseek-V4-Flash", Credits: "x0.06 credits"},
			{ID: "glm-5.3", Name: "GLM 5.3", Credits: "x0.5 credits"},
		},
	}
	filter.modelsMu.Unlock()
	conn.stdoutFilter = filter

	ext := conn.extractSessionState(func() (*acp.NewSessionResponse, *acp.ResumeSessionResponse) {
		return newResp, nil
	})

	require.Len(t, ext.models, 2)
	assert.Equal(t, "x0.06 credits", ext.models[0].Credits, "credits from the models extension must reach the config-option list")
	assert.Equal(t, "x0.4 credits", ext.models[1].Credits, "a value on the config option itself wins")

	// The extension must be consumed, not left behind for the next response.
	filter.modelsMu.Lock()
	cached := filter.cachedModels
	filter.modelsMu.Unlock()
	assert.Nil(t, cached, "cached models should be cleared after the merge")
}
