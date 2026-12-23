//nolint:goconst // JSON response field names are domain strings, not config constants
package db

import (
	"encoding/json"
	"log/slog"
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// legacyFilesTables are the tables that carry a `files` column. Every one of
// them stores a JSON array of model.FileEntry objects today; before the entry
// shape existed it was a JSON array of bare path strings.
var legacyFilesTables = []string{"chat_history", "queued_messages", "scheduled_messages"}

// MigrateLegacyFilesColumn rewrites every `files` value that is still a bare
// string array (["…/a.png"]) into the entry array ([{"path":"…","isDir":false}])
// the readers expect today.
//
// The readers no longer accept the bare array: it fails to unmarshal into
// []FileEntry and the attachments of an old message would silently disappear —
// and for upload cleanup the row would stop counting as a reference, so the
// file would be deleted on the next sweep. Converting once at startup is what
// keeps both correct.
//
// Ledger-gated and idempotent: a converted value has an object as its first
// element, so it is no longer a candidate.
func MigrateLegacyFilesColumn() bool {
	for _, table := range legacyFilesTables {
		if !migrateLegacyFilesInTable(table) {
			return false
		}
	}
	return true
}

// migrateLegacyFilesInTable rewrites the bare-array rows of one table. Table
// names come from legacyFilesTables, never from user input.
func migrateLegacyFilesInTable(table string) bool {
	rows, err := store.ReadDB().Query(
		`SELECT id, files FROM ` + table + `
		  WHERE files IS NOT NULL AND files <> ''
		    AND json_valid(files)
		    AND json_type(files) = 'array'
		    AND json_type(files, '$[0]') = 'text'`)
	if err != nil {
		slog.Error("legacy files column migration: query failed", slog.String("table", table), slog.String("err", err.Error()))
		return false
	}
	defer func() { _ = rows.Close() }()
	type legacyRow struct {
		id   int64
		raw  string
		next string
	}
	var batch []legacyRow
	for rows.Next() {
		var id int64
		var raw string
		if scanErr := rows.Scan(&id, &raw); scanErr != nil {
			slog.Error("legacy files column migration: scan failed", slog.String("table", table), slog.String("err", scanErr.Error()))
			continue
		}
		paths, convErr := legacyFilePaths(raw)
		if convErr != nil {
			// The LIKE-level guard said this was a string array; if it still
			// fails to decode, leave the row alone rather than guessing.
			continue
		}
		entries := make([]model.FileEntry, 0, len(paths))
		for _, p := range paths {
			entries = append(entries, model.FileEntry{Path: p})
		}
		encoded, encErr := json.Marshal(entries)
		if encErr != nil {
			slog.Error("legacy files column migration: marshal failed", slog.String("table", table), slog.Int64("id", id), slog.String("err", encErr.Error()))
			return false
		}
		batch = append(batch, legacyRow{id: id, raw: raw, next: string(encoded)})
	}
	if err := rows.Err(); err != nil {
		slog.Error("legacy files column migration: iterate failed", slog.String("table", table), slog.String("err", err.Error()))
		return false
	}

	for _, r := range batch {
		if _, err := store.WriteExec(
			`UPDATE `+table+` SET files = ? WHERE id = ? AND files = ?`, r.next, r.id, r.raw,
		); err != nil {
			slog.Error("legacy files column migration: update failed",
				slog.String("table", table), slog.Int64("id", r.id), slog.String("err", err.Error()))
			return false
		}
	}
	if len(batch) > 0 {
		slog.Info("legacy files column migration complete", slog.String("table", table), slog.Int("rows", len(batch)))
	}
	return true
}

// legacyFilePaths decodes a bare string array of attachment paths.
func legacyFilePaths(raw string) ([]string, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	var paths []string
	if err := dec.Decode(&paths); err != nil {
		return nil, err
	}
	return paths, nil
}
