package db

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"clawbench/internal/store"
)

// customACPVendor mirrors model.CustomACPBackend. Duplicated because package db
// does not import model.
const customACPVendor = "custom-acp"

// MigrateHarnessSplit converts the pre-split agents table to the harness model
// (docs/plans/2026-12-21-harness-split-design.md).
//
// Before the split a single agents row carried BOTH the persona and every fact
// about the AI it runs on (vendor, ACP command, model list, capability probe
// bits). After it, those facts live in a harnesses row and the agent points at
// it through agents.harness_id.
//
// The conversion, in one transaction:
//
//  1. Group the agents rows by their old `backend` column.
//  2. Ordinary vendors become ONE harness with id = vendor id (name/specialty
//     come from the group's representative row; the vendor spec is not
//     consulted here — package db cannot see the registry, and the scanner
//     refreshes the row on the next start anyway).
//  3. `custom-acp` becomes ONE harness PER agent: each custom agent carries its
//     own spawn command, so merging them would hand every agent the last
//     command written.
//  4. The capability columns (model list, ACP probe bits) are taken from ONE
//     representative row of each group: the first row that has been probed or
//     has a model list, else the first row.
//  5. agents.harness_id is filled from the mapping.
//
// harnesses.detected is set to 1 for every row created here: these harnesses
// were in use by agents, so they plainly existed. The next scan rewrites the
// flag from reality.
//
// Ledger-gated by data_migrations.go. The whole conversion is one transaction,
// so a crash before COMMIT leaves the pre-split shape intact and the retry sees
// the same input.
func MigrateHarnessSplit() bool {
	if !store.DBReady() {
		return false
	}
	d := store.WriteDBRaw()
	if !tableHasColumn("agents", "backend") {
		return true // already split (or a fresh database)
	}

	ctx := context.Background()
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		slog.Error("harness split migration: begin failed", slog.String("err", err.Error()))
		return false
	}
	defer func() { _ = tx.Rollback() }()

	if err := copyAgentsIntoHarnesses(ctx, tx); err != nil {
		slog.Error("harness split migration: copy failed", slog.String("err", err.Error()))
		return false
	}

	if err := tx.Commit(); err != nil {
		slog.Error("harness split migration: commit failed", slog.String("err", err.Error()))
		return false
	}
	return true
}

// harnessRow is one agents row plus the capability facts read from it.
type harnessRow struct {
	agentID string
	vendor  string
	name    string
	// capability columns; a column missing on an old database reads as its
	// DDL default (see harnessColumnDefaults)
	acpCommand         string
	models             string
	modelsAutoDetected int
	thinkingLevels     string
	acpAvailableModes  string
	acpEffortsByModel  string
	acpCommands        string
	acpModels          string
	acpInitialized     int
	acpConfigOptions   string
	acpExtraOptions    string
	acpMCPHTTP         int
	acpMCPSession      int
	acpLoadSession     int
	acpListSessions    int
	acpDeleteProbed    int
	acpDeleteConfirmed int
	acpForkProbed      int
	acpForkConfirmed   int
	sortOrder          int
	specialty          string

	probed    bool
	hasModels bool
}

// copyAgentsIntoHarnesses does the whole conversion inside tx.
func copyAgentsIntoHarnesses(ctx context.Context, tx *sql.Tx) error {
	rows, err := collectAgentRows(ctx, tx)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}

	groups := map[string][]*harnessRow{}
	var order []string
	for _, r := range rows {
		if _, ok := groups[r.vendor]; !ok {
			order = append(order, r.vendor)
		}
		groups[r.vendor] = append(groups[r.vendor], r)
	}

	for _, vendor := range order {
		members := groups[vendor]
		if vendor == customACPVendor {
			for _, r := range members {
				if err := insertHarnessFor(ctx, tx, r, r.agentID); err != nil {
					return err
				}
				if err := pointAgentAt(ctx, tx, r.agentID, r.agentID); err != nil {
					return err
				}
			}
			continue
		}
		rep := pickRepresentative(members)
		if err := insertHarnessFor(ctx, tx, rep, vendor); err != nil {
			return err
		}
		for _, r := range members {
			if err := pointAgentAt(ctx, tx, r.agentID, vendor); err != nil {
				return err
			}
		}
	}
	return nil
}

// pickRepresentative chooses the agents row whose capability snapshot becomes
// the harness's snapshot: the first probed-or-has-models row, else the first
// row.
func pickRepresentative(members []*harnessRow) *harnessRow {
	for _, r := range members {
		if r.probed || r.hasModels {
			return r
		}
	}
	return members[0]
}

// harnessColumnDefaults are the literal defaults for capability columns that a
// particular database may never have received (the ALTERs added them
// piecemeal). A missing column contributes its DDL default so one query shape
// covers every database.
var harnessColumnDefaults = map[string]string{
	"acp_command":                   "''",
	"models":                        "'[]'",
	"models_auto_detected":          "0",
	"thinking_effort_levels":        "'[]'",
	"acp_available_modes":           "'[]'",
	"acp_thinking_efforts_by_model": "'{}'",
	"acp_available_commands":        "'[]'",
	"acp_available_models":          "'[]'",
	"acp_initialized":               "0",
	"acp_config_options":            "''",
	"acp_extra_config_options":      "'{}'",
	"acp_mcp_http":                  "0",
	"acp_mcp_sse":                   "0",
	"acp_load_session":              "0",
	"acp_list_sessions":             "0",
	"acp_delete_session_probed":     "0",
	"acp_delete_session_confirmed":  "0",
	"acp_fork_session_probed":       "0",
	"acp_fork_session_confirmed":    "0",
}

// collectAgentRows reads every agents row and its pre-split capability columns.
func collectAgentRows(ctx context.Context, tx *sql.Tx) ([]*harnessRow, error) {
	have := map[string]bool{}
	for col := range harnessColumnDefaults {
		var n int
		if err := tx.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM pragma_table_info('agents') WHERE name=?", col).Scan(&n); err != nil {
			return nil, fmt.Errorf("probe agents.%s: %w", col, err)
		}
		have[col] = n > 0
	}
	col := func(name string) string {
		if have[name] {
			return name
		}
		return harnessColumnDefaults[name]
	}

	query := fmt.Sprintf(`SELECT id, name, specialty, backend, sort_order,
		%s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s, %s
		FROM agents ORDER BY sort_order ASC, id ASC`,
		col("acp_command"), col("models"), col("models_auto_detected"), col("thinking_effort_levels"),
		col("acp_available_modes"), col("acp_thinking_efforts_by_model"), col("acp_available_commands"),
		col("acp_available_models"), col("acp_initialized"), col("acp_config_options"),
		col("acp_extra_config_options"), col("acp_mcp_http"), col("acp_mcp_sse"),
		col("acp_load_session"), col("acp_list_sessions"), col("acp_delete_session_probed"),
		col("acp_delete_session_confirmed"), col("acp_fork_session_probed"), col("acp_fork_session_confirmed"),
	)

	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query agents for harness split: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []*harnessRow
	for rows.Next() {
		r := &harnessRow{}
		if err := rows.Scan(
			&r.agentID, &r.name, &r.specialty, &r.vendor, &r.sortOrder,
			&r.acpCommand, &r.models, &r.modelsAutoDetected, &r.thinkingLevels,
			&r.acpAvailableModes, &r.acpEffortsByModel, &r.acpCommands, &r.acpModels,
			&r.acpInitialized, &r.acpConfigOptions, &r.acpExtraOptions,
			&r.acpMCPHTTP, &r.acpMCPSession, &r.acpLoadSession, &r.acpListSessions,
			&r.acpDeleteProbed, &r.acpDeleteConfirmed, &r.acpForkProbed, &r.acpForkConfirmed,
		); err != nil {
			return nil, fmt.Errorf("scan agent for harness split: %w", err)
		}
		r.probed = r.acpInitialized == 1
		r.hasModels = r.models != "" && r.models != "[]" && r.models != "null"
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// insertHarnessFor writes one harnesses row from a representative agents row.
func insertHarnessFor(ctx context.Context, tx *sql.Tx, rep *harnessRow, harnessID string) error {
	_, err := tx.ExecContext(ctx, `
		INSERT OR IGNORE INTO harnesses (
			id, vendor, name, specialty, acp_command, detected, sort_order,
			models, models_auto_detected, thinking_effort_levels,
			acp_available_modes, acp_thinking_efforts_by_model,
			acp_available_commands, acp_available_models, acp_initialized,
			acp_config_options, acp_extra_config_options,
			acp_mcp_http, acp_mcp_sse, acp_load_session, acp_list_sessions,
			acp_delete_session_probed, acp_delete_session_confirmed,
			acp_fork_session_probed, acp_fork_session_confirmed
		) VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		harnessID, rep.vendor, rep.name, rep.specialty, rep.acpCommand, rep.sortOrder,
		rep.models, rep.modelsAutoDetected, rep.thinkingLevels,
		rep.acpAvailableModes, rep.acpEffortsByModel,
		rep.acpCommands, rep.acpModels, rep.acpInitialized,
		rep.acpConfigOptions, rep.acpExtraOptions,
		rep.acpMCPHTTP, rep.acpMCPSession, rep.acpLoadSession, rep.acpListSessions,
		rep.acpDeleteProbed, rep.acpDeleteConfirmed,
		rep.acpForkProbed, rep.acpForkConfirmed,
	)
	if err != nil {
		return fmt.Errorf("insert harness %s: %w", harnessID, err)
	}
	return nil
}

// pointAgentAt sets one agent's harness_id.
func pointAgentAt(ctx context.Context, tx *sql.Tx, agentID, harnessID string) error {
	if _, err := tx.ExecContext(ctx,
		"UPDATE agents SET harness_id = ? WHERE id = ?", harnessID, agentID); err != nil {
		return fmt.Errorf("point agent %s at harness %s: %w", agentID, harnessID, err)
	}
	return nil
}
