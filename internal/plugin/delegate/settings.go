package delegate

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"

	"clawbench/internal/ai"
	"clawbench/internal/httpx"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

func capabilitiesRoute(w http.ResponseWriter, r *http.Request) {
	if !requireUser(w, r) || !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	pid, ok := projectID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	id, modelID := q.Get("agentId"), q.Get("model")
	if !agentAvailable(id, pid) {
		writeError(w, r, sql.ErrNoRows)
		return
	}
	if modelID == "" {
		modelID = model.GetAgent(id).DefaultModelID()
	}
	reg := ai.GetAgentCapabilityRegistry()
	httpx.WriteJSON(w, 200, map[string]any{
		"modelId": modelID, "modeState": reg.GetModeState(id, ""),
		"thinkingEffortState": reg.GetThinkingEffortStateForModel(id, modelID, ""),
		"configOptions":       reg.GetExtraConfigOptions(id, modelID),
	})
}

func memberRoute(w http.ResponseWriter, r *http.Request, lead string) {
	if !requireUser(w, r) {
		return
	}
	if r.Method != http.MethodPost && r.Method != http.MethodPut {
		httpx.WriteLocalizedErrorf(w, r, 405, "MethodNotAllowed")
		return
	}
	pid, ok := projectID(w, r)
	if !ok {
		return
	}
	if !ownsSession(r, lead) {
		httpx.WriteLocalizedErrorf(w, r, 403, "DelegateNotFound")
		return
	}
	var edit member
	if !httpx.DecodeJSON(w, r, &edit) {
		return
	}
	if r.Method == http.MethodPost {
		sid, err := openMemberSession(lead, pid, edit.ID)
		if err != nil {
			writeError(w, r, err)
			return
		}
		httpx.WriteJSON(w, 200, map[string]string{"sessionId": sid})
		return
	}
	if err := editMember(lead, pid, edit); err != nil {
		writeError(w, r, err)
		return
	}
	runtime.Changed(lead)
	httpx.WriteJSON(w, 200, map[string]bool{"ok": true})
}

func editMember(lead string, pid int64, edit member) error {
	tx, err := store.WriteBegin()
	if err != nil {
		return err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()
	g, err := snapshotFrom(tx, lead)
	if err != nil {
		return err
	}
	for i := range g.Members {
		m := &g.Members[i]
		if m.ID != edit.ID || m.Archived {
			continue
		}
		// Changing provider requires a new native session. Keep this endpoint
		// scoped to the current agent, role and member identity.
		if edit.AgentID != m.AgentID || !agentAvailable(m.AgentID, pid) {
			return validation("DelegateAgentMissing", "Agent", edit.AgentID)
		}
		m.agentConfig, m.Brief = edit.agentConfig, edit.Brief
		if m.Zone == zoneReadonly {
			m.ModeID = ""
		}
		raw, err := json.Marshal(g.groupConfig)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(context.Background(), `UPDATE delegate_sessions SET snapshot_json=?
			WHERE session_id=? AND EXISTS(SELECT 1 FROM chat_sessions WHERE id=? AND project_id=?)`, string(raw), lead, lead, pid)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return sql.ErrNoRows
		}
		return tx.Commit()
	}
	return sql.ErrNoRows
}

// Reapply the snapshot only at claim time so a running turn cannot overwrite
// an edit with late mode/effort events. Keep unrelated usage and context data.
func applyMemberSettings(tx *sql.Tx, lead string, m member) error {
	a := model.GetAgent(m.AgentID)
	if a == nil {
		return sql.ErrNoRows
	}
	modelID := m.Model
	if modelID == "" {
		modelID = a.DefaultModelID()
	}
	state, err := runtime.InitialState(modelID, m.ThinkingEffort, m.ModeID, m.ConfigOptions)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(context.Background(), `UPDATE chat_sessions SET model=?,
		context_state=json_patch(json_remove(COALESCE(NULLIF(context_state,''),'{}'),
		'$.mode','$.thinkingEffort','$.configOptions'),?)
		WHERE id=(SELECT session_id FROM delegate_members WHERE lead_session_id=? AND member_id=?)`, modelID, state, lead, m.ID)
	return err
}
