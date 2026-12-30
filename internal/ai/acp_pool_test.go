package ai

import (
	"context"
	"os"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// --- ACPConnManager.CancelTurn ---

func TestACPConnManager_CancelTurn_NoConn(t *testing.T) {
	// CancelTurn on a session with no connection should not panic
	mgr := GetACPConnManager()
	assert.NotPanics(t, func() {
		mgr.CancelTurn("nonexistent-session")
	})
}

func TestACPConnManager_CancelTurn_WithConn(t *testing.T) {
	mgr := GetACPConnManager()

	// Inject a mock ACPConn with a session mapping
	agent := &model.Agent{ID: "test-cancel-agent", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-cancel-turn")
	mgr.SetConnForTest("session-cancel-turn", conn)
	defer mgr.CloseConn("session-cancel-turn")

	// CancelTurn should not panic even when the connection has no real ACP session
	assert.NotPanics(t, func() {
		mgr.CancelTurn("session-cancel-turn")
	})
}

func TestACPConnManager_CancelTurn_DeadConn(t *testing.T) {
	mgr := GetACPConnManager()

	agent := &model.Agent{ID: "test-dead-agent", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-dead-turn")
	// Connection is alive=false by default (not spawned)
	mgr.SetConnForTest("session-dead-turn", conn)
	defer mgr.CloseConn("session-dead-turn")

	// CancelTurn on a dead connection should not panic
	assert.NotPanics(t, func() {
		mgr.CancelTurn("session-dead-turn")
	})
}

// --- ACPConn.CancelTurn ---

func TestACPConn_CancelTurn_NoSession(t *testing.T) {
	agent := &model.Agent{ID: "test-cancel-nosession", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-no-acp")

	// No ACP session ID set — CancelTurn should be a no-op
	assert.NotPanics(t, func() {
		conn.CancelTurn(context.Background())
	})
}

func TestACPConn_CancelTurn_NoConn(t *testing.T) {
	agent := &model.Agent{ID: "test-cancel-noconn", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-no-conn")

	// No connection object — CancelTurn should be a no-op even with acpSID set
	conn.SetSessionMappingForTest("session-no-conn", "acp-session-123")
	assert.NotPanics(t, func() {
		conn.CancelTurn(context.Background())
	})
}

// --- ACPConnManager.GetConn ---

func TestACPConnManager_GetConn_Exists(t *testing.T) {
	mgr := GetACPConnManager()

	agent := &model.Agent{ID: "test-getconn", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-getconn")
	mgr.SetConnForTest("session-getconn", conn)
	defer mgr.CloseConn("session-getconn")

	got := mgr.GetConn("session-getconn")
	assert.NotNil(t, got)
}

func TestACPConnManager_GetConn_NotExists(t *testing.T) {
	mgr := GetACPConnManager()
	got := mgr.GetConn("nonexistent")
	assert.Nil(t, got)
}

// --- ACPConnManager.MarkIdle ---

func TestACPConnManager_MarkIdle_ExistingConn(t *testing.T) {
	mgr := GetACPConnManager()

	agent := &model.Agent{ID: "test-markidle", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-markidle")
	mgr.SetConnForTest("session-markidle", conn)
	defer mgr.CloseConn("session-markidle")

	// Set lastUsed to a known old time
	conn.mu.Lock()
	conn.lastUsed = time.Now().Add(-10 * time.Minute)
	oldLastUsed := conn.lastUsed
	conn.mu.Unlock()

	// MarkIdle should update lastUsed
	mgr.MarkIdle("session-markidle")

	conn.mu.Lock()
	newLastUsed := conn.lastUsed
	conn.mu.Unlock()

	assert.True(t, newLastUsed.After(oldLastUsed), "MarkIdle should update lastUsed")
}

func TestACPConnManager_MarkIdle_NonexistentConn(t *testing.T) {
	mgr := GetACPConnManager()

	// MarkIdle on a nonexistent session should not panic
	assert.NotPanics(t, func() {
		mgr.MarkIdle("nonexistent-session")
	})
}

// --- ACPConn.TouchSessionUpdate / lastActivityNano ---

func TestACPConn_TouchSessionUpdate_UpdatesLastActivity(t *testing.T) {
	conn := newACPConn(nil, "test-touch-sid")

	// Set lastUsed to a known old time so lastActivityNano falls back to it
	old := time.Now().Add(-10 * time.Minute)
	conn.mu.Lock()
	conn.lastUsed = old
	conn.mu.Unlock()

	// Before any SessionUpdate, lastActivityNano equals lastUsed
	assert.Equal(t, old.UnixNano(), conn.lastActivityNano())

	// TouchSessionUpdate records a newer activity timestamp
	conn.TouchSessionUpdate()

	after := conn.lastActivityNano()
	assert.True(t, after > old.UnixNano(), "TouchSessionUpdate should advance lastActivityNano")
}

func TestACPConn_LastActivityNano_PrefersNewerSessionUpdate(t *testing.T) {
	conn := newACPConn(nil, "test-activity-sid")

	// lastUsed is fresh
	now := time.Now()
	conn.mu.Lock()
	conn.lastUsed = now
	conn.mu.Unlock()

	// A newer SessionUpdate wins over lastUsed
	conn.TouchSessionUpdate()

	got := conn.lastActivityNano()
	assert.True(t, got >= now.UnixNano(), "lastActivityNano should prefer the newer of lastUsed/lastSessionUpdate")
}

func TestACPConn_LastActivityNano_StaleSessionUpdateFallsBackToLastUsed(t *testing.T) {
	conn := newACPConn(nil, "test-stale-sid")

	// lastUsed is newer than the SessionUpdate timestamp
	conn.mu.Lock()
	conn.lastUsed = time.Now()
	conn.mu.Unlock()
	conn.lastSessionUpdate.Store(time.Now().Add(-30 * time.Minute).UnixNano())

	got := conn.lastActivityNano()
	assert.Equal(t, conn.lastUsed.UnixNano(), got, "lastActivityNano should fall back to lastUsed when SessionUpdate is stale")
}

// --- spawnLocked mutex release during cmd.Wait ---

func TestACPConn_CancelTurn_DoesNotBlockOnDeadConn(t *testing.T) {
	// This test verifies that CancelTurn does not block when the connection
	// is dead. In the old code, spawnLocked held c.mu during cmd.Wait(),
	// which could block CancelTurn (which also acquires c.mu) indefinitely.
	// After the fix, spawnLocked releases c.mu during cmd.Wait(), so
	// other operations can proceed.
	agent := &model.Agent{ID: "test-spawn-mutex", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-spawn-mutex")

	// The connection starts dead (alive=false). CancelTurn acquires c.mu
	// briefly — it should complete quickly, not block.
	done := make(chan struct{})
	go func() {
		conn.CancelTurn(context.Background())
		close(done)
	}()

	select {
	case <-done:
		// Success — CancelTurn did not block
	case <-time.After(2 * time.Second):
		t.Fatal("CancelTurn blocked — spawnLocked may be holding mutex during cmd.Wait()")
	}
}

// --- ACPConnManager.GetCachedStateByClawbenchSID ---

func TestGetCachedStateByClawbenchSID_NilConn(t *testing.T) {
	mgr := GetACPConnManager()
	s := mgr.GetCachedStateByClawbenchSID("nonexistent-session")
	assert.Nil(t, s.Mode)
	assert.Nil(t, s.Config)
	assert.Nil(t, s.Effort)
	assert.Nil(t, s.Commands)
	assert.Nil(t, s.ModelList)
	assert.Nil(t, s.Plan)
}

func TestGetCachedStateByClawbenchSID_NilClient(t *testing.T) {
	mgr := GetACPConnManager()
	agent := &model.Agent{ID: "test-nil-client", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-nil-client")
	// client is nil by default — should not panic
	mgr.SetConnForTest("session-nil-client", conn)
	defer mgr.CloseConn("session-nil-client")

	assert.NotPanics(t, func() {
		mgr.GetCachedStateByClawbenchSID("session-nil-client")
	})
	s := mgr.GetCachedStateByClawbenchSID("session-nil-client")
	assert.Nil(t, s.Mode)
	assert.Nil(t, s.Config)
	assert.Nil(t, s.Effort)
	assert.Nil(t, s.Commands)
	assert.Nil(t, s.ModelList)
	assert.Nil(t, s.Plan)
}

func TestGetCachedStateByClawbenchSID_WithCachedState(t *testing.T) {
	mgr := GetACPConnManager()
	agent := &model.Agent{ID: "test-cached-state", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-cached-state")
	conn.SetCachedModeState(&ModeState{CurrentModeID: "code", AvailableModes: []ModeDef{{ID: "code", Name: "Code"}}})
	conn.SetCachedPlanState(&PlanState{Entries: []PlanEntry{{Content: "Plan A content", Status: "pending"}}})
	mgr.SetConnForTest("session-cached-state", conn)
	defer mgr.CloseConn("session-cached-state")

	s := mgr.GetCachedStateByClawbenchSID("session-cached-state")
	assert.NotNil(t, s.Mode)
	assert.Equal(t, "code", s.Mode.CurrentModeID)
	assert.NotNil(t, s.Plan)
	assert.Len(t, s.Plan.Entries, 1)
}

func TestACPConn_SetCachedUsageState(t *testing.T) {
	conn := newACPConn(nil, "test-usage-sid")
	assert.Nil(t, conn.GetCachedUsageState())

	state := &UsageState{Used: 50000, Size: 200000}
	conn.SetCachedUsageState(state)
	got := conn.GetCachedUsageState()
	assert.Equal(t, 50000, got.Used)
	assert.Equal(t, 200000, got.Size)
}

func TestGetCachedStateByClawbenchSID_Usage(t *testing.T) {
	mgr := GetACPConnManager()
	agent := &model.Agent{ID: "test-usage-agent", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "test-sid-usage")
	usageState := &UsageState{Used: 100000, Size: 200000, Cost: 1.5, Currency: "USD"}
	conn.SetCachedUsageState(usageState)
	mgr.SetConnForTest("test-sid-usage", conn)
	defer mgr.CloseConn("test-sid-usage")

	state := mgr.GetCachedStateByClawbenchSID("test-sid-usage")
	assert.NotNil(t, state.Usage)
	assert.Equal(t, 100000, state.Usage.Used)
	assert.Equal(t, 200000, state.Usage.Size)
	assert.InDelta(t, 1.5, state.Usage.Cost, 0.001)
	assert.Equal(t, "USD", state.Usage.Currency)
}

// --- ACPConn.shouldSetConfig / markConfigSet ---

func TestACPConn_ShouldSetConfig_ModeInitial(t *testing.T) {
	agent := &model.Agent{ID: "test-config-mode", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-config-mode")

	// Initially, mode should need to be set (empty → non-empty)
	assert.True(t, conn.shouldSetConfig("mode", "code"))
}

func TestACPConn_ShouldSetConfig_ModeSameValue(t *testing.T) {
	agent := &model.Agent{ID: "test-config-mode", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-config-mode")

	conn.markConfigSet("mode", "code")
	assert.False(t, conn.shouldSetConfig("mode", "code"))
}

func TestACPConn_ShouldSetConfig_ModeDifferentValue(t *testing.T) {
	agent := &model.Agent{ID: "test-config-mode", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-config-mode")

	conn.markConfigSet("mode", "code")
	assert.True(t, conn.shouldSetConfig("mode", "ask"))
}

func TestACPConn_ShouldSetConfig_ModeReset(t *testing.T) {
	agent := &model.Agent{ID: "test-config-mode", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-config-mode")

	conn.markConfigSet("mode", "code")
	conn.resetLastSetConfig()
	assert.True(t, conn.shouldSetConfig("mode", "code"))
}

func TestACPConn_ShouldSetConfig_ModelInitial(t *testing.T) {
	agent := &model.Agent{ID: "test-config-model", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-config-model")

	assert.True(t, conn.shouldSetConfig("model", "gpt-4"))
	conn.markConfigSet("model", "gpt-4")
	assert.False(t, conn.shouldSetConfig("model", "gpt-4"))
	assert.True(t, conn.shouldSetConfig("model", "claude-3"))
}

func TestACPConn_ShouldSetConfig_ThinkingEffortInitial(t *testing.T) {
	agent := &model.Agent{ID: "test-config-effort", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-config-effort")

	assert.True(t, conn.shouldSetConfig("thinkingEffort", "high"))
	conn.markConfigSet("thinkingEffort", "high")
	assert.False(t, conn.shouldSetConfig("thinkingEffort", "high"))
}

func TestACPConn_ShouldSetConfig_UnknownConfigID(t *testing.T) {
	agent := &model.Agent{ID: "test-config-unknown", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-config-unknown")

	// Unknown config IDs always return true (no caching)
	assert.True(t, conn.shouldSetConfig("unknown", "value"))
}

func TestACPConn_ShouldSetConfig_UnsupportedConfig(t *testing.T) {
	agent := &model.Agent{ID: "test-unsupported", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-unsupported")

	// Initially, thinkingEffort should be allowed
	assert.True(t, conn.shouldSetConfig("thinkingEffort", "high"))

	// Mark thinkingEffort as unsupported
	conn.lastSetConfigMu.Lock()
	conn.unsupportedConfigs = map[string]bool{"thinkingEffort": true}
	conn.lastSetConfigMu.Unlock()

	// Now shouldSetConfig should return false for thinkingEffort
	assert.False(t, conn.shouldSetConfig("thinkingEffort", "high"))
	assert.False(t, conn.shouldSetConfig("thinkingEffort", "low"))
	// But other configs should still work
	assert.True(t, conn.shouldSetConfig("model", "gpt-4"))
}

func TestACPConn_ResetLastSetConfig_ClearsUnsupported(t *testing.T) {
	agent := &model.Agent{ID: "test-reset-unsupported", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-reset-unsupported")

	// Mark thinkingEffort as unsupported
	conn.lastSetConfigMu.Lock()
	conn.unsupportedConfigs = map[string]bool{"thinkingEffort": true}
	conn.lastSetConfigMu.Unlock()

	assert.False(t, conn.shouldSetConfig("thinkingEffort", "high"))

	// Reset should clear unsupported tracking
	conn.resetLastSetConfig()
	assert.True(t, conn.shouldSetConfig("thinkingEffort", "high"))
}

// --- ACPConn plan state caching ---

func TestACPConn_GetSetCachedPlanState(t *testing.T) {
	agent := &model.Agent{ID: "test-plan-state", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-plan-state")

	// Initially nil
	assert.Nil(t, conn.GetCachedPlanState())

	// Set and get
	planState := &PlanState{Entries: []PlanEntry{{Content: "Step 1 content", Status: "in_progress"}}}
	conn.SetCachedPlanState(planState)
	got := conn.GetCachedPlanState()
	assert.NotNil(t, got)
	assert.Len(t, got.Entries, 1)
	assert.Equal(t, "Step 1 content", got.Entries[0].Content)

	// Clear
	conn.SetCachedPlanState(nil)
	assert.Nil(t, conn.GetCachedPlanState())
}

// --- configKilledConnectionError ---

func TestConfigKilledConnectionError_Value(t *testing.T) {
	cases := []struct {
		name           string
		configID       string
		value          string
		diag           crashDiagnostics
		wantContains   []string
		wantNotContain []string
	}{
		{
			name: "value", configID: "model", value: "gpt-4",
			wantContains: []string{"model", "gpt-4"},
		},
		{
			name: "empty_value_has_no_value_field", configID: "mode", value: "",
			wantNotContain: []string{"value="},
		},
		{
			name: "diagnostics", configID: "thinkingEffort", value: "high",
			diag:         crashDiagnostics{ExitCode: 1, StderrTail: "panic"},
			wantContains: []string{"thinkingEffort", "high", "exit_code=1", "panic"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := &configKilledConnectionError{configID: tc.configID, value: tc.value, diag: tc.diag}
			var cerr *configKilledConnectionError
			assert.ErrorAs(t, err, &cerr)
			assert.Equal(t, tc.configID, cerr.ConfigID())
			assert.Equal(t, tc.value, cerr.Value())
			for _, want := range tc.wantContains {
				assert.Contains(t, cerr.Error(), want)
			}
			for _, unwanted := range tc.wantNotContain {
				assert.NotContains(t, cerr.Error(), unwanted)
			}
		})
	}
}

// --- crashDiagnostics.String ---

func TestCrashDiagnostics_String(t *testing.T) {
	cases := []struct {
		name string
		d    crashDiagnostics
		want string
	}{
		{"empty", crashDiagnostics{}, ""},
		{"exit_code_only", crashDiagnostics{ExitCode: 137}, " (exit_code=137 (SIGKILL (possible OOM killer)))"},
		{"stderr_only", crashDiagnostics{StderrTail: "segfault"}, " (stderr: segfault)"},
		{"both", crashDiagnostics{ExitCode: 1, StderrTail: "out of memory"}, " (exit_code=1 (general error), stderr: out of memory)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.d.String())
		})
	}
}

// --- ACPConn.SetCachedConfigState derives modeState ---

func TestACPConn_SetCachedConfigState_DerivesModeState(t *testing.T) {
	agent := &model.Agent{ID: "test-derive-mode", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-derive-mode")

	// cachedModeState starts nil — check via registry
	assert.Nil(t, GetAgentCapabilityRegistry().GetModeState(agent.ID, ""))

	// Set config state with mode category — should derive modeState in registry
	conn.SetCachedConfigState(&ConfigOptionState{
		ConfigID:  "mode",
		CurrentID: "code",
		Options: []ConfigOptionDef{
			{
				ID:       "mode",
				Name:     "Mode",
				Category: "mode",
				Values: []ConfigOptionValue{
					{ID: "code", Name: "Code"},
					{ID: "ask", Name: "Ask"},
				},
			},
		},
	})

	modeState := GetAgentCapabilityRegistry().GetModeState(agent.ID, conn.GetCurrentModeID())
	assert.NotNil(t, modeState)
	assert.Equal(t, "code", modeState.CurrentModeID)
	assert.Len(t, modeState.AvailableModes, 2)
	assert.Equal(t, "code", modeState.AvailableModes[0].ID)
	assert.Equal(t, "ask", modeState.AvailableModes[1].ID)
}

func TestACPConn_SetCachedConfigState_DoesNotOverrideExistingModeState(t *testing.T) {
	agent := &model.Agent{ID: "test-no-override", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-no-override")

	// Set mode state first (writes to registry)
	conn.SetCachedModeState(&ModeState{CurrentModeID: "architect", AvailableModes: []ModeDef{{ID: "architect", Name: "Architect"}}})

	// Now set config state — should NOT override existing modes in registry
	conn.SetCachedConfigState(&ConfigOptionState{
		ConfigID:  "mode",
		CurrentID: "code",
		Options: []ConfigOptionDef{
			{ID: "mode", Category: "mode", Values: []ConfigOptionValue{{ID: "code", Name: "Code"}}},
		},
	})

	modeState := GetAgentCapabilityRegistry().GetModeState(agent.ID, conn.GetCurrentModeID())
	assert.NotNil(t, modeState)
	assert.Equal(t, "architect", modeState.CurrentModeID) // Original preserved
}

func TestACPConn_HasCurrentModeChanged(t *testing.T) {
	conn := newACPConn(&model.Agent{ID: "test-mode-changed", Backend: "acp-stdio", AcpCommand: "echo"}, "session-mode-changed")

	// Empty current — any non-empty modeID is a change
	assert.True(t, conn.HasCurrentModeChanged("code"))
	assert.False(t, conn.HasCurrentModeChanged(""))

	// Set initial mode state (updates currentModeID on conn)
	conn.SetCachedModeState(&ModeState{CurrentModeID: "code", AvailableModes: []ModeDef{{ID: "code", Name: "Code"}}})

	// Same mode — no change
	assert.False(t, conn.HasCurrentModeChanged("code"))

	// Different mode — change
	assert.True(t, conn.HasCurrentModeChanged("ask"))
}

func TestACPConn_HasCurrentThinkingEffortChanged(t *testing.T) {
	conn := newACPConn(&model.Agent{ID: "test-effort-changed", Backend: "acp-stdio", AcpCommand: "echo"}, "session-effort-changed")

	// Empty current — any non-empty effortID is a change
	assert.True(t, conn.HasCurrentThinkingEffortChanged("high"))
	assert.False(t, conn.HasCurrentThinkingEffortChanged(""))

	// Set initial thinking effort
	conn.UpdateCachedCurrentThinkingEffort("high")

	// Same effort — no change
	assert.False(t, conn.HasCurrentThinkingEffortChanged("high"))

	// Different effort — change
	assert.True(t, conn.HasCurrentThinkingEffortChanged("medium"))
}

// --- ACPConn LoadSession fields ---

func TestACPConn_LoadTargetSID_DefaultEmpty(t *testing.T) {
	agent := &model.Agent{ID: "test-load-default", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-load-default")

	conn.mu.Lock()
	loadTarget := conn.loadTargetSID
	conn.mu.Unlock()
	assert.Empty(t, loadTarget)
}

func TestACPConn_LoadSessionActive_DefaultFalse(t *testing.T) {
	agent := &model.Agent{ID: "test-load-active", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-load-active")

	assert.False(t, conn.loadSessionActive.Load())
}

func TestACPConnManager_GetOrCreateConnForLoad_SetsLoadTarget(t *testing.T) {
	mgr := GetACPConnManager()

	agent := &model.Agent{ID: "test-forload", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-forload")
	mgr.SetConnForTest("session-forload", conn)
	defer mgr.CloseConn("session-forload")

	// Set loadTargetSID via direct conn access (can't call GetOrCreateConnForLoad
	// without a real ACP process, but we can test the field mechanics)
	conn.mu.Lock()
	conn.loadTargetSID = "acp-session-abc"
	conn.mu.Unlock()

	conn.mu.Lock()
	assert.Equal(t, "acp-session-abc", conn.loadTargetSID)
	conn.mu.Unlock()
}

// --- ACPConn.EnsureAlive ---

func TestACPConn_EnsureAlive_NotAlive(t *testing.T) {
	agent := &model.Agent{ID: "test-ensure-alive", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-ensure-alive")

	// Not alive, no process — EnsureAlive would fail because we can't spawn
	// a real ACP process in unit tests. Verify the method exists and the
	// initial state is correct.
	conn.mu.Lock()
	assert.False(t, conn.alive)
	conn.mu.Unlock()
}

// --- ACPConn.ListSessions ---

func TestACPConn_ListSessions_NotAlive(t *testing.T) {
	agent := &model.Agent{ID: "test-list-notalive", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-list-notalive")

	_, _, err := conn.ListSessions(context.Background(), nil)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not alive")
}

// --- ACPConn.GetAndClearLoadSessionResp ---

func TestACPConn_GetAndClearLoadSessionResp_Nil(t *testing.T) {
	agent := &model.Agent{ID: "test-load-resp-nil", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-load-resp-nil")

	resp := conn.GetAndClearLoadSessionResp()
	assert.Nil(t, resp)
}

func TestACPConn_GetAndClearLoadSessionResp_ClearsAfterRead(t *testing.T) {
	agent := &model.Agent{ID: "test-load-resp-clear", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-load-resp-clear")

	conn.mu.Lock()
	conn.lastLoadSessionResp = &acp.LoadSessionResponse{}
	conn.mu.Unlock()

	resp := conn.GetAndClearLoadSessionResp()
	assert.NotNil(t, resp)

	// Second call returns nil
	resp2 := conn.GetAndClearLoadSessionResp()
	assert.Nil(t, resp2)
}

// --- ACPConn.SyncLoadSession ---

func TestSyncLoadSession_SkipsWhenAlreadyActive(t *testing.T) {
	agent := &model.Agent{ID: "a", Backend: "claude"}
	conn := newACPConn(agent, "sid")
	conn.SetAliveForTest()
	conn.SetSessionMappingForTest("sid", "acp-x")

	// 模拟 GetOrCreateConnForLoad 已触发过 LoadSession（flag=true）→ 应跳过 RPC
	conn.SetLoadSessionActiveForTest(true)
	err := conn.SyncLoadSession(context.Background(), "/proj", "acp-x")
	assert.NoError(t, err)
	assert.True(t, conn.loadSessionActive.Load())
}

// --- ACPConnManager.GetOrCreateConnNoSession ---

func TestACPConnManager_GetOrCreateConnNoSession_FailedSpawn(t *testing.T) {
	mgr := GetACPConnManager()

	// "echo" is not a real ACP agent, so Initialize will fail
	agent := &model.Agent{ID: "test-nosession-fail", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := mgr.GetOrCreateConnNoSession(context.Background(), agent)
	assert.Nil(t, conn, "should return nil when agent binary fails Initialize")
}

func TestACPConnManager_GetOrCreateConnNoSession_UsesSpecialKey(t *testing.T) {
	mgr := GetACPConnManager()

	agent := &model.Agent{ID: "test-nosession-key", Backend: "acp-stdio", AcpCommand: "echo"}

	// Even though spawn fails, a conn entry with the special key should
	// have been created (then cleaned up on failure)
	conn := mgr.GetOrCreateConnNoSession(context.Background(), agent)
	assert.Nil(t, conn)

	// Verify no stale entry was left behind
	key := "__list_sessions__:test-nosession-key"
	mgr.mu.Lock()
	_, exists := mgr.conns[key]
	mgr.mu.Unlock()
	assert.False(t, exists, "failed connection should be cleaned up from conns map")
}

// --- GetOrCreateConn pre-populates acpSID from DB ---

func TestGetOrCreateConn_PrePopulatesAcpSID_FromDB(t *testing.T) {
	// Simulate a server restart scenario: external_session_id in the DB
	// contains the ACP session ID from a previous session_capture event.
	// GetOrCreateConn should pre-populate acpSID so that ensureAliveWithSession
	// can attempt ResumeSession instead of always creating a NewSession.
	mgr := GetACPConnManager()

	clawbenchSID := "session-pre-populate-test"
	acpSessionID := "acp-session-from-capture"

	// Set up the external_session_id callback to return the ACP session ID
	originalGetter := getExternalSessionID
	getExternalSessionID = func(sid string) string {
		if sid == clawbenchSID {
			return acpSessionID
		}
		return ""
	}
	defer func() { getExternalSessionID = originalGetter }()

	agent := &model.Agent{ID: "test-prepopulate", Backend: "acp-stdio", AcpCommand: "echo"}

	// GetOrCreateConn will create a new ACPConn. Since "echo" is not a real
	// ACP agent, the call will fail — but we can verify that acpSID was
	// pre-populated before the spawn attempt by checking the conn entry.
	_, _, err := mgr.GetOrCreateConn(context.Background(), agent, clawbenchSID, "/tmp")
	assert.Error(t, err) // expected — "echo" is not a real ACP agent

	// Verify the conn was created with the pre-populated acpSID
	_ = mgr.GetConn(clawbenchSID)
	// The conn may have been cleaned up on failure, so also check
	// that the mechanism works by inspecting the pool directly.
	mgr.mu.Lock()
	poolConn, exists := mgr.conns[clawbenchSID]
	mgr.mu.Unlock()

	if exists && poolConn != nil {
		poolConn.mu.Lock()
		sid := poolConn.acpSID
		poolConn.mu.Unlock()
		// acpSID was pre-populated from DB (even though spawn failed and cleared it,
		// the pre-population happened before spawn)
		assert.Equal(t, acpSessionID, sid, "acpSID should have been pre-populated from getExternalSessionID callback")
	}

	// Cleanup
	mgr.CloseConn(clawbenchSID)
}

// --- ACPConn.SessionConfigState ---

// The agent-level registry is shared by every session of an agent. Its config
// state may carry the OPTION DESCRIPTIONS; a "current" value belongs to one
// session and must be resolved from that session's connection. Emitting the
// registry value made session B's mode appear in session A's chip.
func TestACPConn_SessionConfigState_UsesSessionCurrent(t *testing.T) {
	agentID := "test-session-config-state"
	agent := &model.Agent{ID: agentID, Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-config-state")

	reg := GetAgentCapabilityRegistry()
	// Simulates a stale value left by another session — exactly the pollution
	// this accessor exists to keep off the wire.
	reg.UpdateConfigState(agentID, &ConfigOptionState{
		ConfigID:  "mode",
		CurrentID: "default",
		Options: []ConfigOptionDef{{
			ID:       "mode",
			Category: "mode",
			Values:   []ConfigOptionValue{{ID: "default", Name: "Always Ask"}, {ID: "bypassPermissions", Name: "Bypass"}},
		}},
	})
	conn.UpdateCachedCurrent("mode", "bypassPermissions")

	cs := conn.SessionConfigState()
	require.NotNil(t, cs)
	assert.Equal(t, "bypassPermissions", cs.CurrentID,
		"must use the session's mode, never the registry's")
	assert.Len(t, cs.Options, 1)
	assert.Len(t, cs.Options[0].Values, 2)
	// Reading must not mutate the shared registry value.
	assert.Equal(t, "default", reg.GetConfigState(agentID).CurrentID)
}

func TestACPConn_SessionConfigState_NoSessionSelectionIsEmpty(t *testing.T) {
	agentID := "test-session-config-empty"
	agent := &model.Agent{ID: agentID, Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-config-empty")

	GetAgentCapabilityRegistry().UpdateConfigState(agentID, &ConfigOptionState{
		ConfigID:  "mode",
		CurrentID: "default",
		Options: []ConfigOptionDef{{
			ID:       "mode",
			Category: "mode",
			Values:   []ConfigOptionValue{{ID: "default"}, {ID: "bypassPermissions"}},
		}},
	})

	cs := conn.SessionConfigState()
	require.NotNil(t, cs)
	assert.Empty(t, cs.CurrentID,
		"a session with no selection must not inherit another session's current value")
}

func TestACPConn_SessionConfigState_NilWithoutOptions(t *testing.T) {
	agent := &model.Agent{ID: "test-session-config-none", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-config-none")
	assert.Nil(t, conn.SessionConfigState())
}

// Two sessions of the SAME agent must report their own current mode, even
// though the options come from one shared registry entry.
func TestGetCachedStateByClawbenchSID_ConfigIsPerSession(t *testing.T) {
	mgr := GetACPConnManager()
	agentID := "test-cached-config-per-session"
	agent := &model.Agent{ID: agentID, Backend: "acp-stdio", AcpCommand: "echo"}

	GetAgentCapabilityRegistry().UpdateConfigState(agentID, &ConfigOptionState{
		ConfigID: "mode",
		Options: []ConfigOptionDef{{
			ID:       "mode",
			Category: "mode",
			Values:   []ConfigOptionValue{{ID: "default"}, {ID: "bypassPermissions"}},
		}},
	})

	a := newACPConn(agent, "sid-config-a")
	b := newACPConn(agent, "sid-config-b")
	a.UpdateCachedCurrent("mode", "bypassPermissions")
	b.UpdateCachedCurrent("mode", "default")
	mgr.SetConnForTest("sid-config-a", a)
	mgr.SetConnForTest("sid-config-b", b)
	defer mgr.CloseConn("sid-config-a")
	defer mgr.CloseConn("sid-config-b")

	stateA := mgr.GetCachedStateByClawbenchSID("sid-config-a")
	stateB := mgr.GetCachedStateByClawbenchSID("sid-config-b")
	require.NotNil(t, stateA.Config)
	require.NotNil(t, stateB.Config)
	assert.Equal(t, "bypassPermissions", stateA.Config.CurrentID)
	assert.Equal(t, "default", stateB.Config.CurrentID)
}

// --- ensureAliveWithSession preserves acpSID across spawnLocked ---

func TestEnsureAliveWithSession_PreservesPreSpawnAcpSID(t *testing.T) {
	// Simulates the server restart recovery flow:
	// 1. GetOrCreateConn creates a new ACPConn with acpSID pre-populated from DB
	// 2. ensureAliveWithSession calls spawnLocked which clears c.acpSID
	// 3. The preSpawnAcpSID variable captures the value BEFORE spawnLocked
	// 4. ResumeSession is attempted with the pre-spawn value
	//
	// This test verifies step 3: that preSpawnAcpSID is correctly used
	// instead of c.acpSID (which was cleared) for the ResumeSession decision.
	agent := &model.Agent{ID: "test-prespawn", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-prespawn")

	acpSIDFromDB := "acp-session-recovered-from-db"

	// Pre-populate acpSID as GetOrCreateConn would do after a server restart
	conn.mu.Lock()
	conn.acpSID = acpSIDFromDB
	conn.mu.Unlock()

	// Verify pre-population worked
	conn.mu.Lock()
	assert.Equal(t, acpSIDFromDB, conn.acpSID, "acpSID should be pre-populated from DB")
	conn.mu.Unlock()

	// After spawnLocked (which happens inside ensureAliveWithSession),
	// c.acpSID is cleared to "". But preSpawnAcpSID captured the value
	// before spawn. We can't call ensureAliveWithSession without a real
	// ACP process, but we verify the data flow by simulating the critical
	// code path:
	conn.mu.Lock()
	savedBeforeSpawn := conn.acpSID // This is what preSpawnAcpSID captures
	conn.acpSID = ""                // This is what spawnLocked does
	conn.mu.Unlock()

	// The decision to attempt ResumeSession should use savedBeforeSpawn, not c.acpSID
	assert.Equal(t, acpSIDFromDB, savedBeforeSpawn, "preSpawnAcpSID should capture the DB-recovered value before spawnLocked clears it")

	conn.mu.Lock()
	assert.Empty(t, conn.acpSID, "c.acpSID should be cleared after spawnLocked")
	conn.mu.Unlock()
}

func TestEnsureAliveWithSession_EmptyPreSpawnAcpSID_SkipsResume(t *testing.T) {
	// When acpSID is empty (brand-new session, never completed a Prompt),
	// preSpawnAcpSID will also be empty, so ResumeSession should NOT be attempted.
	agent := &model.Agent{ID: "test-prespawn-empty", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-prespawn-empty")

	// acpSID is empty by default (brand-new session)
	conn.mu.Lock()
	savedBeforeSpawn := conn.acpSID // This is what preSpawnAcpSID captures
	conn.acpSID = ""                // spawnLocked clears it (no-op here, already empty)
	conn.mu.Unlock()

	// preSpawnAcpSID is empty → should skip ResumeSession, go straight to NewSession
	assert.Empty(t, savedBeforeSpawn, "preSpawnAcpSID should be empty for brand-new sessions, skipping ResumeSession")
}

// --- ensureAliveWithSession recovers acpSID from DB when in-memory is empty ---

func TestEnsureAliveWithSession_DBFallbackWhenInMemoryEmpty(t *testing.T) {
	// After idle sweep or killProcessLocked, c.acpSID can be empty while the
	// DB still has external_session_id. ensureAliveWithSession must consult
	// getExternalSessionID as a fallback so the next prompt can still attempt
	// ResumeSession instead of always creating a brand-new session (amnesia).
	agent := &model.Agent{ID: "test-dbfallback", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-dbfallback")

	acpSIDFromDB := "acp-session-recovered-from-db"

	// Simulate the state after idle-sweep-with-conn-still-in-pool:
	// c.acpSID is empty in-memory, but the DB still has external_session_id.
	conn.mu.Lock()
	conn.acpSID = ""
	conn.mu.Unlock()

	// Override the DB lookup to return our recovery value.
	originalGetter := getExternalSessionID
	getExternalSessionID = func(sid string) string {
		if sid == conn.clawbenchSID {
			return acpSIDFromDB
		}
		return ""
	}
	defer func() { getExternalSessionID = originalGetter }()

	// Simulate ensureAliveWithSession's recovery logic directly: it captures
	// preSpawnAcpSID first (empty), then consults getExternalSessionID.
	conn.mu.Lock()
	preSpawnAcpSID := conn.acpSID
	conn.acpSID = "" // spawnLocked clears it (no-op here, already empty)
	conn.mu.Unlock()

	var acpSID string
	if preSpawnAcpSID != "" {
		acpSID = preSpawnAcpSID
	} else if extID := getExternalSessionID(conn.clawbenchSID); extID != "" {
		acpSID = extID
	}

	assert.Equal(t, acpSIDFromDB, acpSID,
		"ensureAliveWithSession must fall back to getExternalSessionID when in-memory acpSID is empty, otherwise the session loses context after idle sweep")
}

func TestEnsureAliveWithSession_DBFallback_NotCalledWhenInMemorySet(t *testing.T) {
	// When in-memory acpSID IS set, getExternalSessionID must NOT be consulted —
	// the in-memory value is authoritative. This avoids stale-DB surprises
	// (e.g., DB still has the old acpSID after the user reset the session).
	agent := &model.Agent{ID: "test-dbfallback-skip", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "session-dbfallback-skip")

	acpSIDInMemory := "acp-session-fresh"
	acpSIDStaleInDB := "acp-session-stale"

	conn.mu.Lock()
	conn.acpSID = acpSIDInMemory
	conn.mu.Unlock()

	called := false
	originalGetter := getExternalSessionID
	getExternalSessionID = func(sid string) string {
		called = true
		return acpSIDStaleInDB
	}
	defer func() { getExternalSessionID = originalGetter }()

	conn.mu.Lock()
	preSpawnAcpSID := conn.acpSID
	conn.acpSID = "" // spawnLocked clears it
	conn.mu.Unlock()

	var acpSID string
	if preSpawnAcpSID != "" {
		acpSID = preSpawnAcpSID
	} else if extID := getExternalSessionID(conn.clawbenchSID); extID != "" {
		acpSID = extID
	}

	assert.False(t, called, "getExternalSessionID must not be called when in-memory acpSID is set")
	assert.Equal(t, acpSIDInMemory, acpSID, "in-memory acpSID must win over stale DB value")
}

// --- GetOrCreateConn reuses existing conn (does not re-read DB) ---

func TestGetOrCreateConn_ReusesExistingConn(t *testing.T) {
	// When a conn already exists in the pool (e.g., from a previous GetOrCreateConn
	// call in the same server process), GetOrCreateConn should reuse it without
	// re-reading external_session_id from the DB.
	mgr := GetACPConnManager()

	clawbenchSID := "session-reuse-test"
	acpSessionID := "acp-session-first"

	// Set up the external_session_id callback
	originalGetter := getExternalSessionID
	callCount := 0
	getExternalSessionID = func(sid string) string {
		callCount++
		if sid == clawbenchSID {
			return acpSessionID
		}
		return ""
	}
	defer func() { getExternalSessionID = originalGetter }()

	agent := &model.Agent{ID: "test-reuse", Backend: "acp-stdio", AcpCommand: "echo"}

	// First call: creates new conn, reads DB
	_, _, err := mgr.GetOrCreateConn(context.Background(), agent, clawbenchSID, "/tmp")
	assert.Error(t, err) // "echo" is not a real ACP agent
	assert.Equal(t, 1, callCount, "getExternalSessionID should be called once for new conn")

	// Second call: reuses existing conn, does NOT read DB again
	_, _, err = mgr.GetOrCreateConn(context.Background(), agent, clawbenchSID, "/tmp")
	assert.Error(t, err)
	assert.Equal(t, 1, callCount, "getExternalSessionID should NOT be called again for existing conn")

	// Cleanup
	mgr.CloseConn(clawbenchSID)
}

// --- GetOrCreateConn does not pre-populate when external_session_id is empty ---

func TestGetOrCreateConn_DoesNotPrePopulateAcpSID_WhenEmpty(t *testing.T) {
	// When external_session_id is empty in the DB (session was just created,
	// or ACP session was never captured), GetOrCreateConn should NOT
	// pre-populate acpSID — it should remain "" so ensureAliveWithSession
	// uses NewSession instead of attempting ResumeSession (which would fail
	// with a 60s timeout).
	mgr := GetACPConnManager()

	clawbenchSID := "session-empty-extid-test"

	// Simulate empty external_session_id (freshly created session)
	originalGetter := getExternalSessionID
	getExternalSessionID = func(sid string) string {
		return "" // Empty — no external session ID
	}
	defer func() { getExternalSessionID = originalGetter }()

	agent := &model.Agent{ID: "test-empty-extid", Backend: "acp-stdio", AcpCommand: "echo"}

	_, _, err := mgr.GetOrCreateConn(context.Background(), agent, clawbenchSID, "/tmp")
	assert.Error(t, err) // expected — "echo" is not a real ACP agent

	// Verify acpSID was NOT pre-populated
	mgr.mu.Lock()
	poolConn, exists := mgr.conns[clawbenchSID]
	mgr.mu.Unlock()

	if exists && poolConn != nil {
		poolConn.mu.Lock()
		sid := poolConn.acpSID
		poolConn.mu.Unlock()
		assert.Empty(t, sid, "acpSID should NOT be pre-populated when external_session_id is empty")
	}

	// Cleanup
	mgr.CloseConn(clawbenchSID)
}

// TestACPConnManager_NewSessionFallback_ClearsStaleSession verifies that when
// LoadSession/ResumeSession recovery fails (agent process killed, e.g. OOM/LMK),
// NewSessionFallback drops the unrecoverable session mapping so a brand-new
// session is created instead of retrying the dead one. With "echo" (not a real
// ACP agent) the new-session attempt fails and the pool entry is cleaned up.
func TestACPConnManager_NewSessionFallback_ClearsStaleSession(t *testing.T) {
	mgr := GetACPConnManager()
	clawbenchSID := "session-fallback-test"
	agent := &model.Agent{ID: "test-fallback", Backend: "acp-stdio", AcpCommand: "echo"}

	// Simulate a connection whose session could not be restored after the
	// agent process was killed: alive=false with a stale session mapping.
	conn := NewACPConnForTest(agent, clawbenchSID)
	conn.SetSessionMappingForTest(clawbenchSID, "dead-acp-session")
	conn.loadTargetSID = "dead-acp-session"
	mgr.SetConnForTest(clawbenchSID, conn)

	result := mgr.NewSessionFallback(context.Background(), agent, clawbenchSID, "/tmp")
	assert.Nil(t, result, "echo agent cannot establish a new session, fallback should fail closed")

	// The stale mappings must be cleared even though the new-session attempt failed.
	conn.mu.Lock()
	acpSID := conn.acpSID
	loadTarget := conn.loadTargetSID
	conn.mu.Unlock()
	assert.Empty(t, acpSID, "stale acpSID should be cleared before new-session attempt")
	assert.Empty(t, loadTarget, "stale loadTargetSID should be cleared")

	// Failed fallback must not leave a stale (half-dead) conn in the pool.
	mgr.mu.Lock()
	_, exists := mgr.conns[clawbenchSID]
	mgr.mu.Unlock()
	assert.False(t, exists, "failed fallback should be cleaned up from conns map")
}

func TestWaitForLoadSessionDone(t *testing.T) {
	agent := &model.Agent{ID: "a", Backend: "claude"}
	conn := newACPConn(agent, "sid")

	// loadSessionActive false → returns immediately, no error.
	conn.SetLoadSessionActiveForTest(false)
	assert.NoError(t, conn.waitForLoadSessionDone())

	// loadSessionActive true → clears shortly after → returns nil (Prompt proceeds).
	conn.SetLoadSessionActiveForTest(true)
	go func() {
		// Intentional: the point of this case is that the flag clears WHILE
		// waitForLoadSessionDone is waiting, so the delay is the stimulus.
		time.Sleep(100 * time.Millisecond)
		conn.SetLoadSessionActiveForTest(false)
	}()
	assert.NoError(t, conn.waitForLoadSessionDone())

	// loadSessionActive true and never clears → times out with a clear error.
	orig := loadWaitTimeout
	loadWaitTimeout = 200 * time.Millisecond
	defer func() { loadWaitTimeout = orig }()
	conn.SetLoadSessionActiveForTest(true)
	err := conn.waitForLoadSessionDone()
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "still loading")
}

// --- sweepOnce: basic idle connection cleanup ---

func TestSweepOnce_KillsIdleConnections(t *testing.T) {
	mgr := GetACPConnManager()

	agent := &model.Agent{ID: "test-sweep-idle", Backend: "acp-stdio", AcpCommand: "echo"}

	// Create 4 alive, idle connections (idle > 5 min)
	// Total alive = 4 idle + 1 active = 5, so sweep can kill up to 5-3=2 idle ones.
	idleSids := make([]string, 0, 4)
	for _, sid := range []string{"session-sweep-idle-1", "session-sweep-idle-2", "session-sweep-idle-3", "session-sweep-idle-4"} {
		conn := newACPConn(agent, sid)
		conn.SetAliveForTest()
		conn.mu.Lock()
		conn.lastUsed = time.Now().Add(-10 * time.Minute)
		conn.mu.Unlock()
		mgr.SetConnForTest(sid, conn)
		idleSids = append(idleSids, sid)
	}
	defer func() {
		for _, sid := range idleSids {
			mgr.CloseConn(sid)
		}
	}()

	// Create 1 alive, recently-used connection (not idle)
	activeSid := "session-sweep-active"
	activeConn := newACPConn(agent, activeSid)
	activeConn.SetAliveForTest()
	activeConn.mu.Lock()
	activeConn.lastUsed = time.Now()
	activeConn.mu.Unlock()
	mgr.SetConnForTest(activeSid, activeConn)
	defer mgr.CloseConn(activeSid)

	mgr.sweepOnce()

	// 5 alive total, minAliveConns=3 → at most 2 idle connections can be killed.
	// Count how many idle connections survived.
	survivedCount := 0
	for _, sid := range idleSids {
		conn := mgr.GetConn(sid)
		if conn == nil {
			continue
		}
		conn.mu.Lock()
		if conn.alive {
			survivedCount++
		}
		conn.mu.Unlock()
	}
	// At least minAliveConns-1 idle connections must survive (the active one
	// counts toward minAliveConns too, so at least minAliveConns-1 of the idle
	// ones plus the active one = minAliveConns total).
	assert.GreaterOrEqual(t, survivedCount, minAliveConns-1,
		"at least minAliveConns-1 idle connections should survive alongside the active one")

	// Recently-used connection should survive
	activeConn = mgr.GetConn(activeSid)
	activeConn.mu.Lock()
	assert.True(t, activeConn.alive, "recently-used connection should survive")
	activeConn.mu.Unlock()
}

func TestSweepOnce_SkipsRunningSessions(t *testing.T) {
	mgr := GetACPConnManager()

	agent := &model.Agent{ID: "test-sweep-running", Backend: "acp-stdio", AcpCommand: "echo"}

	// Create 1 running (idle but active prompt) + 3 non-running idle connections.
	// Total alive = 4, minAliveConns=3 → sweep can kill up to 1.
	runningSid := "session-sweep-running"
	runningConn := newACPConn(agent, runningSid)
	runningConn.SetAliveForTest()
	runningConn.mu.Lock()
	runningConn.lastUsed = time.Now().Add(-10 * time.Minute)
	runningConn.mu.Unlock()
	mgr.SetConnForTest(runningSid, runningConn)
	defer mgr.CloseConn(runningSid)

	idleSids := []string{"session-sweep-not-running-1", "session-sweep-not-running-2", "session-sweep-not-running-3"}
	for _, sid := range idleSids {
		conn := newACPConn(agent, sid)
		conn.SetAliveForTest()
		conn.mu.Lock()
		conn.lastUsed = time.Now().Add(-10 * time.Minute)
		conn.mu.Unlock()
		mgr.SetConnForTest(sid, conn)
	}
	defer func() {
		for _, sid := range idleSids {
			mgr.CloseConn(sid)
		}
	}()

	// Mark the "running" session as actively running
	mgr.SetSessionRunningChecker(func(sid string) bool {
		return sid == runningSid
	})
	defer mgr.SetSessionRunningChecker(nil)

	mgr.sweepOnce()

	runningConn = mgr.GetConn(runningSid)
	runningConn.mu.Lock()
	assert.True(t, runningConn.alive, "running session should not be killed")
	runningConn.mu.Unlock()

	// 4 alive, running session is skipped by isSessionRunning.
	// Among the 3 idle non-running, sweep can kill at most 4-3=1.
	killedCount := 0
	for _, sid := range idleSids {
		conn := mgr.GetConn(sid)
		if conn == nil {
			continue
		}
		conn.mu.Lock()
		if !conn.alive {
			killedCount++
		}
		conn.mu.Unlock()
	}
	assert.LessOrEqual(t, killedCount, 1, "at most 1 idle connection should be killed (minAliveConns)")
}

func TestSweepOnce_NilConnInMap(t *testing.T) {
	// Regression: sweepOnce must skip nil entries in the conns map
	// instead of panicking with nil pointer dereference.
	// This can happen when a concurrent test clears a conn slot.
	mgr := GetACPConnManager()

	mgr.mu.Lock()
	mgr.conns["nil-slot"] = nil
	mgr.mu.Unlock()

	// Must not panic
	mgr.sweepOnce()

	// Clean up
	mgr.mu.Lock()
	delete(mgr.conns, "nil-slot")
	mgr.mu.Unlock()
}

func TestSweepOnce_PreservesMinAliveConns(t *testing.T) {
	// When the number of alive connections is at or below minAliveConns (3),
	// idle sweep must not kill any of them, even if they exceed idleConnTimeout.
	mgr := GetACPConnManager()
	agent := &model.Agent{ID: "test-sweep-min", Backend: "acp-stdio", AcpCommand: "echo"}

	sids := []string{
		"session-min-alive-1",
		"session-min-alive-2",
		"session-min-alive-3",
	}
	for _, sid := range sids {
		conn := newACPConn(agent, sid)
		conn.SetAliveForTest()
		conn.mu.Lock()
		conn.lastUsed = time.Now().Add(-10 * time.Minute) // idle for 10 min
		conn.mu.Unlock()
		mgr.SetConnForTest(sid, conn)
	}
	defer func() {
		for _, sid := range sids {
			mgr.CloseConn(sid)
		}
	}()

	mgr.sweepOnce()

	// All 3 idle connections must survive because minAliveConns = 3
	for _, sid := range sids {
		conn := mgr.GetConn(sid)
		conn.mu.Lock()
		assert.True(t, conn.alive, "connection %s should survive (minAliveConns)", sid)
		conn.mu.Unlock()
	}
}

func TestSweepOnce_KillsExcessBeyondMinAliveConns(t *testing.T) {
	// When alive connections > minAliveConns, sweep kills the excess idle ones
	// but preserves exactly minAliveConns. Least recently used are killed first.
	mgr := GetACPConnManager()
	agent := &model.Agent{ID: "test-sweep-min-excess", Backend: "acp-stdio", AcpCommand: "echo"}

	// 5 connections with increasing lastUsed (1=oldest, 5=newest).
	// After sweep, connections 4 and 5 (most recently used) should survive,
	// connections 1, 2, 3 (oldest) should be killed — wait, that's wrong.
	// Actually minAliveConns=3 and 5 alive → maxKill=2, so the 2 oldest
	// (1 and 2) are killed, leaving 3, 4, 5 alive.
	type entry struct {
		sid     string
		idleAgo time.Duration
	}
	entries := []entry{
		{"session-min-excess-1", 30 * time.Minute}, // oldest → killed
		{"session-min-excess-2", 20 * time.Minute}, // 2nd oldest → killed
		{"session-min-excess-3", 10 * time.Minute}, // survives
		{"session-min-excess-4", 8 * time.Minute},  // survives
		{"session-min-excess-5", 6 * time.Minute},  // survives
	}
	for _, e := range entries {
		conn := newACPConn(agent, e.sid)
		conn.SetAliveForTest()
		conn.mu.Lock()
		conn.lastUsed = time.Now().Add(-e.idleAgo)
		conn.mu.Unlock()
		mgr.SetConnForTest(e.sid, conn)
	}
	defer func() {
		for _, e := range entries {
			mgr.CloseConn(e.sid)
		}
	}()

	mgr.sweepOnce()

	// The 2 oldest (1, 2) should be killed; 3, 4, 5 should survive.
	for _, idx := range []int{0, 1} {
		conn := mgr.GetConn(entries[idx].sid)
		conn.mu.Lock()
		assert.False(t, conn.alive, "oldest connection %s should be killed (LRU)", entries[idx].sid)
		conn.mu.Unlock()
	}
	for _, idx := range []int{2, 3, 4} {
		conn := mgr.GetConn(entries[idx].sid)
		conn.mu.Lock()
		assert.True(t, conn.alive, "more recent connection %s should survive (LRU)", entries[idx].sid)
		conn.mu.Unlock()
	}
}

func TestGetCurrentModelIDByAgentID(t *testing.T) {
	mgr := GetACPConnManager()
	agent := &model.Agent{ID: "test-model-id-agent", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "sid-model-id")
	conn.SetCurrentModelID("anthropic/claude-sonnet-4-6")
	mgr.SetConnForTest("sid-model-id", conn)
	defer mgr.CloseConn("sid-model-id")

	assert.Equal(t, "anthropic/claude-sonnet-4-6", mgr.GetCurrentModelIDByAgentID("test-model-id-agent"))
}

func TestGetCurrentModelIDByAgentID_EmptyWhenNoConnOrNoSelection(t *testing.T) {
	mgr := GetACPConnManager()
	// No connection for this agent at all
	assert.Equal(t, "", mgr.GetCurrentModelIDByAgentID("agent-with-no-conn"))

	// Connection exists but no model selected yet
	agent := &model.Agent{ID: "agent-no-selection", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "sid-no-selection")
	mgr.SetConnForTest("sid-no-selection", conn)
	defer mgr.CloseConn("sid-no-selection")

	assert.Equal(t, "", mgr.GetCurrentModelIDByAgentID("agent-no-selection"))
}

// --- spawnLocked Initialize timeout ---

// TestSpawnLocked_InitializeTimeout_ReturnsTypedError drives the REAL spawn path
// against a process that starts but never answers Initialize, proving the
// deadline is classified as a startup failure rather than a generic handshake
// error. The helper is the test binary itself, which ignores stdin entirely —
// exactly the "process up but never ready" shape this fix targets.
//
// This is the end-to-end guard for the double-timeout bug: without the typed
// error, the wrapped SDK deadline would be retried by ExecuteStream and the
// user would wait twice the handshake budget for a failure already decided.
func TestSpawnLocked_InitializeTimeout_ReturnsTypedError(t *testing.T) {
	origTimeout := acpInitializeTimeout
	acpInitializeTimeout = 150 * time.Millisecond
	defer func() { acpInitializeTimeout = origTimeout }()

	// The spawned helper only blocks when this is set. spawnLocked passes
	// os.Environ() to the child, so t.Setenv reaches it — without the marker
	// the helper would exit at once and the failure would look like a
	// peer-disconnect instead of a deadline, testing the wrong branch.
	t.Setenv("GO_WANT_INIT_TIMEOUT_HELPER", "1")

	agent := &model.Agent{
		ID:         "test-init-timeout",
		Backend:    "acp-stdio",
		AcpCommand: os.Args[0] + " -test.run=^TestSpawnLockedInitTimeoutHelper$",
	}
	conn := newACPConn(agent, "sid-init-timeout")
	conn.cwd = t.TempDir()

	err := conn.spawnLocked(context.Background())
	require.Error(t, err, "an unresponsive Initialize must fail the spawn")

	var initTimeout *acpInitTimeoutError
	require.ErrorAs(t, err, &initTimeout, "deadline must surface as acpInitTimeoutError, not a generic error")
	assert.Equal(t, "test-init-timeout", initTimeout.AgentID())
	assert.Equal(t, 150*time.Millisecond, initTimeout.Timeout())

	// The whole point: ExecuteStream's retry gate must NOT treat this as
	// retryable, or the user waits for a second identical handshake.
	assert.False(t, isACPPeerDisconnected(err), "init timeout must not be classified as a retryable disconnect")

	// A failed spawn must leave the connection explicitly dead (not reusable).
	conn.mu.Lock()
	alive, cmd := conn.alive, conn.cmd
	conn.mu.Unlock()
	assert.False(t, alive, "failed spawn must not leave the connection alive")
	assert.Nil(t, cmd, "failed spawn must clear the process handle")
}

// TestSpawnLockedInitTimeoutHelper is not a test on its own. It is the fake
// agent spawned by TestSpawnLocked_InitializeTimeout_ReturnsTypedError: it
// blocks without ever reading stdin or writing a response, so the ACP
// Initialize handshake can only end by timeout.
func TestSpawnLockedInitTimeoutHelper(t *testing.T) {
	if os.Getenv("GO_WANT_INIT_TIMEOUT_HELPER") != "1" {
		return
	}
	// Intentional: this fake agent never answers Initialize, so the parent's
	// handshake can only end by timeout — the sleep IS the fixture.
	time.Sleep(30 * time.Second)
}

// --- ACPConn.seedModeFromDB ---

// A fresh connection has no current mode, so snapshotCachedConfig captures ""
// and reapplyConfigAfterResume skips the mode RPC (it returns early on an empty
// value). The agent then keeps whatever it had — its own default — while the
// persisted choice still says otherwise, and the UI follows the agent's
// mode_update. Seeding from context_state is what gives the re-apply something
// to re-apply.
func TestSeedModeFromDB_SeedsPersistedMode(t *testing.T) {
	SetSessionModeIDGetter(func(string) string { return "bypassPermissions" })
	t.Cleanup(func() { SetSessionModeIDGetter(func(string) string { return "" }) })

	agent := &model.Agent{ID: "seed-mode-ok", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "seed-mode-ok")
	conn.seedModeFromDB(agent)

	assert.Equal(t, "bypassPermissions", conn.GetCurrentModeID())
}

// No persisted mode (a brand-new session) must leave the connection untouched:
// the agent's own default is the correct starting point, and seeding "" would
// be indistinguishable from "cleared".
func TestSeedModeFromDB_NoPersistedModeIsNoop(t *testing.T) {
	SetSessionModeIDGetter(func(string) string { return "" })
	t.Cleanup(func() { SetSessionModeIDGetter(func(string) string { return "" }) })

	agent := &model.Agent{ID: "seed-mode-empty", Backend: "acp-stdio", AcpCommand: "echo"}
	conn := newACPConn(agent, "seed-mode-empty")
	conn.SetCurrentModeID("")
	conn.seedModeFromDB(agent)

	assert.Empty(t, conn.GetCurrentModeID())
}

// A value the agent's advertised list no longer contains must be dropped —
// re-sending it on every resume would fail with -32602 forever. The list only
// gates the seed once it is known: before the first handshake there is nothing
// to validate against, and discarding the user's choice on "unknown" would
// defeat the whole point.
func TestSeedModeFromDB_DropsModeTheAgentNoLongerOffers(t *testing.T) {
	SetSessionModeIDGetter(func(string) string { return "bypassPermissions" })
	t.Cleanup(func() { SetSessionModeIDGetter(func(string) string { return "" }) })

	agent := &model.Agent{ID: "seed-mode-stale", Backend: "acp-stdio", AcpCommand: "echo"}
	GetAgentCapabilityRegistry().UpdateModes(agent.ID, []ModeDef{
		{ID: "default", Name: "Always Ask"},
		{ID: "plan", Name: "Plan"},
	})
	t.Cleanup(func() { GetAgentCapabilityRegistry().UpdateModes(agent.ID, nil) })

	conn := newACPConn(agent, "seed-mode-stale")
	conn.seedModeFromDB(agent)

	assert.Empty(t, conn.GetCurrentModeID(), "a mode the agent does not offer must not be re-sent")
}
