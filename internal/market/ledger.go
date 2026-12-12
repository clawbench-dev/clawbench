package market

import (
	"log/slog"
	"time"

	"clawbench/internal/store"
)

// LedgerRow records where one installed entry came from. It lives in the
// market_installs table (created by internal/db).
type LedgerRow struct {
	Kind     string `json:"kind"`
	LocalKey string `json:"local_key"`
	SourceID string `json:"source_id"`
	ItemID   string `json:"item_id"`
	Version  string `json:"version"`
	Hash     string `json:"hash"`
}

// writeLedger upserts one ledger row. A ledger failure never fails the install
// (the MCP config / skill files / app dir are the real state); it is logged,
// and a later update check simply treats the entry as "no known source".
func writeLedger(kind, localKey, sourceID, itemID, version, hash string) {
	if !store.ReadDBReady() {
		return
	}
	if _, err := store.WriteExec(`
		INSERT INTO market_installs (kind, local_key, source_id, item_id, version, hash, installed_at, checked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 0)
		ON CONFLICT(kind, local_key) DO UPDATE SET
			source_id = excluded.source_id,
			item_id = excluded.item_id,
			version = excluded.version,
			hash = excluded.hash,
			installed_at = excluded.installed_at`,
		kind, localKey, sourceID, itemID, version, hash, time.Now().Unix()); err != nil {
		slog.Warn("market: could not record the install provenance", "kind", kind, "local_key", localKey, "error", err)
	}
}

// DeleteLedger removes the provenance row for an uninstalled entry.
func DeleteLedger(kind, localKey string) {
	if !store.ReadDBReady() {
		return
	}
	if _, err := store.WriteExec(`DELETE FROM market_installs WHERE kind = ? AND local_key = ?`, kind, localKey); err != nil {
		slog.Warn("market: could not delete the install provenance", "kind", kind, "local_key", localKey, "error", err)
	}
}

// LedgerRows returns every ledger row of a kind.
func LedgerRows(kind string) ([]LedgerRow, error) {
	if !store.ReadDBReady() {
		return nil, nil
	}
	rows, err := store.ReadDB().Query(`
		SELECT kind, local_key, source_id, item_id, version, hash
		FROM market_installs WHERE kind = ? ORDER BY installed_at`, kind)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []LedgerRow
	for rows.Next() {
		var r LedgerRow
		if err := rows.Scan(&r.Kind, &r.LocalKey, &r.SourceID, &r.ItemID, &r.Version, &r.Hash); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LedgerRowFor returns one ledger row (kind + local key).
func LedgerRowFor(kind, localKey string) (LedgerRow, bool) {
	if !store.ReadDBReady() {
		return LedgerRow{}, false
	}
	r := LedgerRow{Kind: kind, LocalKey: localKey}
	err := store.ReadDB().QueryRow(`
		SELECT source_id, item_id, version, hash FROM market_installs
		WHERE kind = ? AND local_key = ?`, kind, localKey).
		Scan(&r.SourceID, &r.ItemID, &r.Version, &r.Hash)
	if err != nil {
		return LedgerRow{}, false
	}
	return r, true
}
