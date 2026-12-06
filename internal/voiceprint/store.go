// Package voiceprint stores the user's own speaker embedding and answers
// "is this utterance mine?" for the speech recogniser.
//
// The heavy lifting happens in a separate helper binary (see ./helper): the
// main server must stay CGO_ENABLED=0, so it never links ONNX Runtime itself.
package voiceprint

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sync"

	"clawbench/internal/store"
)

// schemaStatements are applied from InitDB. They are separate statements
// because the SQLite driver runs one statement per Exec.
var schemaStatements = []string{
	`CREATE TABLE IF NOT EXISTS voiceprint_samples (
		id          INTEGER PRIMARY KEY AUTOINCREMENT,
		name        TEXT NOT NULL DEFAULT '',
		is_self     INTEGER NOT NULL DEFAULT 0,
		slot        INTEGER NOT NULL DEFAULT 0,
		vector      BLOB NOT NULL,
		duration_ms INTEGER NOT NULL DEFAULT 0,
		created_at  DATETIME DEFAULT CURRENT_TIMESTAMP
	)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_voiceprint_self_slot
		ON voiceprint_samples(is_self, slot)`,
	`CREATE TABLE IF NOT EXISTS voiceprint_settings (
		id          INTEGER PRIMARY KEY CHECK (id = 1),
		enabled     INTEGER NOT NULL DEFAULT 0,
		sensitivity TEXT NOT NULL DEFAULT 'standard'
	)`,
	`INSERT OR IGNORE INTO voiceprint_settings (id) VALUES (1)`,
}

// EnsureSchema creates the voiceprint tables. Safe to call on every start.
func EnsureSchema() error {
	for _, stmt := range schemaStatements {
		if _, err := store.WriteExec(stmt); err != nil {
			return err
		}
	}
	return nil
}

// Sample is one enrolled voiceprint.
type Sample struct {
	ID         int64
	Name       string
	IsSelf     bool
	Slot       int
	Vector     []float32
	DurationMS int
}

// EncodeVector packs float32s little-endian so the blob does not depend on the
// host's byte order.
func EncodeVector(v []float32) []byte {
	out := make([]byte, len(v)*4)
	for i, x := range v {
		binary.LittleEndian.PutUint32(out[i*4:], math.Float32bits(x))
	}
	return out
}

// DecodeVector is the inverse of EncodeVector.
func DecodeVector(b []byte) ([]float32, error) {
	if len(b)%4 != 0 {
		return nil, errors.New("voiceprint vector has a bad length")
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out, nil
}

// Samples returns every enrolled sample, oldest first.
func Samples() ([]Sample, error) {
	if !store.ReadDBReady() {
		return nil, errors.New("database is not ready")
	}
	rows, err := store.ReadDB().Query(
		`SELECT id, name, is_self, slot, vector, duration_ms
		   FROM voiceprint_samples ORDER BY slot, id`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []Sample
	for rows.Next() {
		var (
			s  Sample
			is int
			b  []byte
		)
		if err := rows.Scan(&s.ID, &s.Name, &is, &s.Slot, &b, &s.DurationMS); err != nil {
			return nil, err
		}
		s.IsSelf = is != 0
		v, err := DecodeVector(b)
		if err != nil {
			return nil, err
		}
		s.Vector = v
		out = append(out, s)
	}
	return out, rows.Err()
}

// SaveSelf stores one enrolled passage, replacing the same slot. Slots keep
// re-recording from piling up samples the user cannot see.
func SaveSelf(slot int, vector []float32, durationMS int) error {
	if slot < 1 {
		return fmt.Errorf("voiceprint: bad slot %d", slot)
	}
	if len(vector) == 0 {
		return errors.New("voiceprint: empty vector")
	}
	tx, err := store.WriteDBRaw().Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(
		`DELETE FROM voiceprint_samples WHERE is_self = 1 AND slot = ?`, slot,
	); err != nil {
		return err
	}
	if _, err := tx.Exec(
		`INSERT INTO voiceprint_samples (name, is_self, slot, vector, duration_ms)
		 VALUES ('', 1, ?, ?, ?)`, slot, EncodeVector(vector), durationMS,
	); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteSelfSlot removes one recorded passage.
func DeleteSelfSlot(slot int) error {
	_, err := store.WriteExec(
		`DELETE FROM voiceprint_samples WHERE is_self = 1 AND slot = ?`, slot,
	)
	return err
}

// Clear removes every enrolled sample.
func Clear() error {
	_, err := store.WriteExec(`DELETE FROM voiceprint_samples WHERE is_self = 1`)
	return err
}

// SelfSamples returns only the user's own samples.
func SelfSamples() ([]Sample, error) {
	all, err := Samples()
	if err != nil {
		return nil, err
	}
	out := make([]Sample, 0, len(all))
	for _, s := range all {
		if s.IsSelf {
			out = append(out, s)
		}
	}
	return out, nil
}

// Settings is the persisted switch and strictness.
type Settings struct {
	Enabled     bool   `json:"enabled"`
	Sensitivity string `json:"sensitivity"`
}

var settingsCache struct {
	mu     sync.Mutex
	loaded bool
	v      Settings
}

// LoadSettings returns the current configuration. The row is read once and then
// kept in memory; SaveSettings is the only writer.
func LoadSettings() Settings {
	settingsCache.mu.Lock()
	defer settingsCache.mu.Unlock()
	if settingsCache.loaded {
		return settingsCache.v
	}
	if !store.ReadDBReady() {
		return Settings{Sensitivity: "standard"}
	}
	var (
		enabled int
		sens    string
	)
	err := store.ReadDB().QueryRow(
		`SELECT enabled, sensitivity FROM voiceprint_settings WHERE id = 1`,
	).
		Scan(&enabled, &sens)
	if err == nil {
		settingsCache.v = Settings{Enabled: enabled != 0, Sensitivity: sens}
	}
	settingsCache.loaded = true
	return settingsCache.v
}

// SaveSettings persists and caches the configuration.
func SaveSettings(s Settings) error {
	if s.Sensitivity == "" {
		s.Sensitivity = "standard"
	}
	enabled := 0
	if s.Enabled {
		enabled = 1
	}
	if _, err := store.WriteExec(
		`UPDATE voiceprint_settings SET enabled = ?, sensitivity = ? WHERE id = 1`,
		enabled, s.Sensitivity,
	); err != nil {
		return err
	}
	settingsCache.mu.Lock()
	settingsCache.v = s
	settingsCache.loaded = true
	settingsCache.mu.Unlock()
	return nil
}
