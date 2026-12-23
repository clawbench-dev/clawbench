package db

import (
	"fmt"
	"log/slog"

	"clawbench/internal/store"
)

// MigrateLiveNotesArtifactStates backfills live_notes_artifacts from the
// per-status columns live_notes used to carry
// (status / error / file_path / revise_status / revise_error).
//
// The artifact table is now the ONLY place job state lives; those columns are
// dropped afterwards by dropRetiredColumns. So this must run before that, and
// it is ledger-gated rather than re-run on every start: once a row exists the
// new writers are authoritative, and re-running would resurrect a status the
// new code has since advanced.
//
// `generating` becomes failed/interrupted: the process that owned that job is
// gone by the time the upgrade runs.
//
// Idempotent. A fresh database (no such columns) is an immediate no-op, which
// is what lets it sit in the ledger-gated list for every install.
func MigrateLiveNotesArtifactStates() bool {
	hasColumns, err := liveNotesHasLegacyStatusColumns()
	if err != nil {
		slog.Error("live notes artifact backfill: probe failed", slog.String("err", err.Error()))
		return false
	}
	if !hasColumns {
		return true
	}
	if _, err := store.WriteExec(`
		INSERT OR IGNORE INTO live_notes_artifacts
		  (token, kind, job_status, error_code, error, content_at, job_at, started_at)
		SELECT token, 'minutes',
		       CASE status WHEN 'generating' THEN 'failed' WHEN 'failed' THEN 'failed' ELSE 'idle' END,
		       CASE status WHEN 'generating' THEN 'interrupted' WHEN 'failed' THEN 'unknown' ELSE '' END,
		       CASE status WHEN 'generating' THEN 'interrupted: no progress for 10 minutes' ELSE error END,
		       CASE WHEN minutes <> '' OR file_path <> ''
		            THEN CAST(strftime('%s', updated_at) AS INTEGER) * 1000 ELSE 0 END,
		       CAST(strftime('%s', updated_at) AS INTEGER) * 1000,
		       0
		  FROM live_notes
		 WHERE status <> 'idle' OR minutes <> ''`); err != nil {
		slog.Error("live notes artifact backfill: minutes failed", slog.String("err", err.Error()))
		return false
	}
	if _, err := store.WriteExec(`
		INSERT OR IGNORE INTO live_notes_artifacts
		  (token, kind, job_status, error_code, error, content_at, job_at, started_at)
		SELECT token, 'revised',
		       CASE revise_status WHEN 'generating' THEN 'failed' WHEN 'failed' THEN 'failed' ELSE 'idle' END,
		       CASE revise_status WHEN 'generating' THEN 'interrupted' WHEN 'failed' THEN 'unknown' ELSE '' END,
		       CASE revise_status WHEN 'generating' THEN 'interrupted: no progress for 10 minutes' ELSE revise_error END,
		       CASE WHEN revised <> ''
		            THEN CAST(strftime('%s', updated_at) AS INTEGER) * 1000 ELSE 0 END,
		       CAST(strftime('%s', updated_at) AS INTEGER) * 1000,
		       0
		  FROM live_notes
		 WHERE revise_status <> 'idle' OR revised <> ''`); err != nil {
		slog.Error("live notes artifact backfill: revised failed", slog.String("err", err.Error()))
		return false
	}
	return true
}

// liveNotesHasLegacyStatusColumns reports whether the live_notes table still
// carries the pre-artifact status columns. All of them are probed: a fresh
// database has none, and an upgraded one keeps them until the retired-column
// pass drops them.
func liveNotesHasLegacyStatusColumns() (bool, error) {
	for _, column := range []string{"status", "revise_status"} {
		var n int
		if err := store.ReadDB().QueryRow(
			"SELECT COUNT(*) FROM pragma_table_info('live_notes') WHERE name = ?", column,
		).Scan(&n); err != nil {
			return false, fmt.Errorf("probe live_notes.%s: %w", column, err)
		}
		if n == 0 {
			return false, nil
		}
	}
	return true, nil
}
