package builtintask

import (
	"testing"

	"clawbench/internal/model"
)

// withAgentMap installs a fresh agent map for the duration of a test and
// restores the previous one. Copied from internal/service/live_notes_agent_test.go
// (the same helper exists there): the global map is nil in a bare test binary,
// so writing to it panics.

func withAgentMap(t *testing.T) {
	t.Helper()
	prevMap := model.Agents
	prevList := model.AgentList
	model.Agents = map[string]*model.Agent{}
	model.AgentList = nil
	t.Cleanup(func() {
		model.Agents = prevMap
		model.AgentList = prevList
	})
}
