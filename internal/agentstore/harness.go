package agentstore

import (
	"fmt"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// Harness row persistence for the settings handlers.
//
// The handler package must not import internal/store directly (internal/archguard
// rule 3), so the harness writes live here: agentstore already owns the store
// handle and the model types. The in-memory set is still published by the
// caller (model.AddHarness / model.UpdateHarness / model.DeleteHarness) — these
// functions only touch the row.

// SaveHarnessRow writes one harness row (insert or replace by id).
func SaveHarnessRow(h *model.Harness) error {
	if h == nil || h.ID == "" {
		return fmt.Errorf("save harness: empty id")
	}
	if err := model.SaveHarness(store.WriteDB(), h); err != nil {
		return fmt.Errorf("save harness %s: %w", h.ID, err)
	}
	return nil
}

// DeleteHarnessRow removes one harness row. The caller has already refused a
// harness that still has agents pointing at it.
func DeleteHarnessRow(id string) error {
	if id == "" {
		return nil
	}
	if err := model.DeleteHarnessRow(store.WriteDB(), id); err != nil {
		return fmt.Errorf("delete harness %s: %w", id, err)
	}
	return nil
}

// RefreshHarnesses re-runs the scan pipeline (probe every vendor CLI, insert a
// default harness for each newly present vendor, refresh the detected flags,
// re-discover model lists, reload memory).
//
// It never creates AGENTS: scanning records what AI is on this machine, and
// creating an agent is an explicit user action.
func RefreshHarnesses() (*model.RefreshResult, error) {
	return model.RefreshAgents(store.WriteDB(), model.RefreshOptions{})
}

// CreateDefaultAgentForHarness creates the default agent for a harness that was
// just created by the "add harness" endpoint, using the package's store handle.
//
// The handler package must not import internal/store directly (archguard rule
// 3), so the wrapper lives here. Same implementation as the scan path
// (model.CreateDefaultAgentForHarness).
func CreateDefaultAgentForHarness(h *model.Harness) (*model.Agent, error) {
	return model.CreateDefaultAgentForHarness(store.WriteDB(), h)
}
