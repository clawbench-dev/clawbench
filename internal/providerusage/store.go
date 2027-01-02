package providerusage

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"clawbench/internal/store"
)

var (
	ErrNotFound  = errors.New("usage monitor not found")
	ErrNameTaken = errors.New("usage monitor name already taken")
	ErrInvalid   = errors.New("invalid usage monitor")
)

// MonitorPatch holds optional updates. Nil means leave alone.
type MonitorPatch struct {
	Name            *string
	Provider        *string
	Command         *string
	Secret          *string
	ClearSecret     bool
	IntervalSeconds *int
	TimeoutSeconds  *int
	Enabled         *bool
	NotifyThreshold *int
	NotifyExhausted *bool
	IsDefault       *bool
}

const monitorColumns = `id, name, provider, command, secret, interval_seconds, timeout_seconds,
	enabled, notify_threshold, notify_exhausted, notify_state, is_default, created_at, updated_at`

func scanMonitor(scanner interface{ Scan(...any) error }) (*Monitor, error) {
	m := &Monitor{}
	var enabled, notifyExhausted, isDefault int
	var createdAt, updatedAt sql.NullString
	err := scanner.Scan(
		&m.ID, &m.Name, &m.Provider, &m.Command, &m.Secret,
		&m.IntervalSeconds, &m.TimeoutSeconds, &enabled,
		&m.NotifyThreshold, &notifyExhausted, &m.NotifyState, &isDefault,
		&createdAt, &updatedAt,
	)
	if err != nil {
		return nil, err
	}
	m.Enabled = enabled != 0
	m.NotifyExhausted = notifyExhausted != 0
	m.IsDefault = isDefault != 0
	m.HasSecret = m.Secret != ""
	m.CreatedAt = createdAt.String
	m.UpdatedAt = updatedAt.String
	return m, nil
}

// ListMonitors returns every monitor in creation order.
func ListMonitors() ([]*Monitor, error) {
	rows, err := store.ReadDB().Query("SELECT " + monitorColumns + " FROM usage_monitors ORDER BY id ASC")
	if err != nil {
		return nil, fmt.Errorf("query usage monitors: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []*Monitor
	for rows.Next() {
		m, err := scanMonitor(rows)
		if err != nil {
			return nil, fmt.Errorf("scan usage monitor: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetMonitor reads one monitor by id.
func GetMonitor(id int64) (*Monitor, error) {
	m, err := scanMonitor(store.ReadDB().QueryRow("SELECT "+monitorColumns+" FROM usage_monitors WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get usage monitor: %w", err)
	}
	return m, nil
}

func monitorNameTaken(name string, excludeID int64) bool {
	var n int
	err := store.ReadDB().QueryRow("SELECT COUNT(*) FROM usage_monitors WHERE name = ? COLLATE NOCASE AND id != ?", name, excludeID).Scan(&n)
	return err == nil && n > 0
}

// CreateMonitor validates and inserts a monitor.
func CreateMonitor(m Monitor) (*Monitor, error) {
	m = m.Normalized()
	if err := ValidateMonitor(m); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if monitorNameTaken(m.Name, 0) {
		return nil, ErrNameTaken
	}
	enabled := 0
	if m.Enabled {
		enabled = 1
	}
	notifyExhausted := 0
	if m.NotifyExhausted {
		notifyExhausted = 1
	}
	res, err := store.WriteExec(`INSERT INTO usage_monitors
		(name, provider, command, secret, interval_seconds, timeout_seconds, enabled, notify_threshold, notify_exhausted)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.Name, m.Provider, m.Command, m.Secret, m.IntervalSeconds, m.TimeoutSeconds,
		enabled, m.NotifyThreshold, notifyExhausted)
	if err != nil {
		if isUniqueConstraint(err) {
			return nil, ErrNameTaken
		}
		return nil, fmt.Errorf("insert usage monitor: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("usage monitor id: %w", err)
	}
	return GetMonitor(id)
}

// UpdateMonitor applies a partial update.
func UpdateMonitor(id int64, patch MonitorPatch) (*Monitor, error) {
	current, err := GetMonitor(id)
	if err != nil {
		return nil, err
	}
	next := *current
	if patch.Name != nil {
		next.Name = *patch.Name
	}
	if patch.Provider != nil {
		next.Provider = *patch.Provider
	}
	if patch.Command != nil {
		next.Command = *patch.Command
	}
	if patch.ClearSecret {
		next.Secret = ""
	} else if patch.Secret != nil {
		next.Secret = *patch.Secret
	}
	if patch.IntervalSeconds != nil {
		next.IntervalSeconds = *patch.IntervalSeconds
	}
	if patch.TimeoutSeconds != nil {
		next.TimeoutSeconds = *patch.TimeoutSeconds
	}
	if patch.Enabled != nil {
		next.Enabled = *patch.Enabled
	}
	if patch.NotifyThreshold != nil {
		next.NotifyThreshold = *patch.NotifyThreshold
	}
	if patch.NotifyExhausted != nil {
		next.NotifyExhausted = *patch.NotifyExhausted
	}
	if patch.IsDefault != nil {
		next.IsDefault = *patch.IsDefault
	}
	next = next.Normalized()
	if err := ValidateMonitor(next); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if monitorNameTaken(next.Name, id) {
		return nil, ErrNameTaken
	}
	enabled := 0
	if next.Enabled {
		enabled = 1
	}
	notifyExhausted := 0
	if next.NotifyExhausted {
		notifyExhausted = 1
	}
	isDefault := 0
	if next.IsDefault {
		isDefault = 1
	}
	tx, err := store.WriteBegin()
	if err != nil {
		return nil, fmt.Errorf("update usage monitor: %w", err)
	}
	defer store.WriteUnlock()
	if isDefault != 0 {
		// Only one monitor is the default: clearing the others and setting this
		// one happen in the same transaction so two defaults can never coexist.
		if _, err := tx.Exec("UPDATE usage_monitors SET is_default = 0 WHERE id != ?", id); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("update usage monitor: %w", err)
		}
	}
	if _, err := tx.Exec(`UPDATE usage_monitors SET
		name = ?, provider = ?, command = ?, secret = ?, interval_seconds = ?, timeout_seconds = ?,
		enabled = ?, notify_threshold = ?, notify_exhausted = ?, is_default = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`,
		next.Name, next.Provider, next.Command, next.Secret, next.IntervalSeconds, next.TimeoutSeconds,
		enabled, next.NotifyThreshold, notifyExhausted, isDefault, id); err != nil {
		_ = tx.Rollback()
		if isUniqueConstraint(err) {
			return nil, ErrNameTaken
		}
		return nil, fmt.Errorf("update usage monitor: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("update usage monitor: %w", err)
	}
	return GetMonitor(id)
}

// DeleteMonitor removes a monitor row.
func DeleteMonitor(id int64) error {
	res, err := store.WriteExec("DELETE FROM usage_monitors WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("delete usage monitor: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SaveNotifyState persists the per-window notification stage map.
func SaveNotifyState(id int64, state string) error {
	_, err := store.WriteExec("UPDATE usage_monitors SET notify_state = ? WHERE id = ?", state, id)
	return err
}

func isUniqueConstraint(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") || strings.Contains(msg, "duplicate")
}
