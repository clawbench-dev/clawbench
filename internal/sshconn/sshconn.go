// Package sshconn stores saved SSH targets for the terminal's SSH tabs.
//
// It is deliberately small: CRUD over the ssh_connections table plus the
// credential-vault coupling (a connection's password/private key lives in
// internal/secretstore, never in this table). The dialing lives in
// internal/sshclient; the terminal session model lives in internal/terminal.
//
// Scope is installation-wide: there is no project_id. See
// docs/plans/2026-12-21-ssh-terminal-anywhere-design.md §6.
package sshconn

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"clawbench/internal/secretstore"
	"clawbench/internal/store"
)

// Errors returned by this package.
var (
	// ErrNotFound: no connection with that id.
	ErrNotFound = errors.New("ssh connection not found")
	// ErrInvalid: the submitted fields are not acceptable (empty host, bad
	// port, unknown auth kind, missing credential).
	ErrInvalid = errors.New("invalid ssh connection")
)

// Auth kinds. The stored value decides which credential the secretstore entry
// is interpreted as (a password string or a PEM private key).
const (
	AuthPassword = "password"
	AuthKey      = "key"
)

// Connection is one saved SSH target.
type Connection struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	// Auth is "password" or "key".
	Auth string `json:"auth"`
	// HasSecret reports whether a credential is stored in the vault. The value
	// itself is never returned; use Secret() when dialing.
	HasSecret bool `json:"has_secret"`
	// IdentityFile is an optional path to a private key file on the server
	// (from ~/.ssh/config import or typed in). Read only when Auth is "key" and
	// no stored secret is present.
	IdentityFile string `json:"identity_file,omitempty"`
	// HostKey is the TOFU fingerprint recorded on the first successful connect
	// (ssh.FingerprintSHA256 form). Empty means "never connected".
	HostKey         string `json:"host_key,omitempty"`
	LastConnectedAt string `json:"last_connected_at,omitempty"`
	CreatedAt       string `json:"created_at,omitempty"`
}

// secretName is the vault entry name holding the credential for a connection.
// secretstore names are env-var-shaped (uppercase + digits + underscore), so
// the id is uppercased and prefixed.
func secretName(id string) string {
	return "SSH_CONN_" + strings.ToUpper(strings.ReplaceAll(id, "-", "_"))
}

// newID returns a random 16-byte hex id.
func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// Validate checks a candidate record's fields (without touching storage).
func Validate(c Connection) error {
	name := strings.TrimSpace(c.Name)
	if name == "" || len(name) > 100 {
		return fmt.Errorf("%w: name is required (max 100)", ErrInvalid)
	}
	if strings.TrimSpace(c.Host) == "" || len(c.Host) > 253 {
		return fmt.Errorf("%w: host is required", ErrInvalid)
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("%w: port must be 1-65535", ErrInvalid)
	}
	if strings.TrimSpace(c.Username) == "" || len(c.Username) > 128 {
		return fmt.Errorf("%w: username is required", ErrInvalid)
	}
	if c.Auth != AuthPassword && c.Auth != AuthKey {
		return fmt.Errorf("%w: auth must be password or key", ErrInvalid)
	}
	return nil
}

// List returns every saved connection (installation-wide), newest name first
// then by id so the order is stable.
func List() ([]Connection, error) {
	rows, err := store.ReadDB().Query(`
		SELECT id, name, host, port, username, auth, secret_ref, identity_file,
		       host_key, COALESCE(CAST(last_connected_at AS TEXT), ''),
		       COALESCE(CAST(created_at AS TEXT), '')
		FROM ssh_connections ORDER BY name COLLATE NOCASE, id`)
	if err != nil {
		return nil, fmt.Errorf("list ssh connections: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := []Connection{}
	for rows.Next() {
		var c Connection
		var secretRef string
		if err := rows.Scan(&c.ID, &c.Name, &c.Host, &c.Port, &c.Username, &c.Auth,
			&secretRef, &c.IdentityFile, &c.HostKey, &c.LastConnectedAt, &c.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan ssh connection: %w", err)
		}
		c.HasSecret = secretRef != ""
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate ssh connections: %w", err)
	}
	return out, nil
}

// Get returns one connection by id.
func Get(id string) (Connection, error) {
	var c Connection
	var secretRef string
	err := store.ReadDB().QueryRow(`
		SELECT id, name, host, port, username, auth, secret_ref, identity_file,
		       host_key, COALESCE(CAST(last_connected_at AS TEXT), ''),
		       COALESCE(CAST(created_at AS TEXT), '')
		FROM ssh_connections WHERE id = ?`, id).Scan(
		&c.ID, &c.Name, &c.Host, &c.Port, &c.Username, &c.Auth,
		&secretRef, &c.IdentityFile, &c.HostKey, &c.LastConnectedAt, &c.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Connection{}, ErrNotFound
	}
	if err != nil {
		return Connection{}, fmt.Errorf("get ssh connection: %w", err)
	}
	c.HasSecret = secretRef != ""
	return c, nil
}

// Secret returns the stored credential for a connection ("" when none).
// Callers are the dial path and the test-connection path only.
func Secret(id string) (string, error) {
	values, err := secretstore.Resolve([]string{secretName(id)})
	if err != nil {
		return "", fmt.Errorf("resolve ssh credential: %w", err)
	}
	return values[secretName(id)], nil
}

// Create saves a new connection, storing the credential in the vault when one
// is supplied. The returned Connection never contains the credential itself.
func Create(c Connection, credential string) (Connection, error) {
	if err := Validate(c); err != nil {
		return Connection{}, err
	}
	id, err := newID()
	if err != nil {
		return Connection{}, err
	}
	c.ID = id
	c.Port = c.Port
	secretRef := ""
	if strings.TrimSpace(credential) != "" {
		if err := secretstore.Create(secretName(id), "SSH connection: "+c.Name, credential); err != nil {
			return Connection{}, fmt.Errorf("store ssh credential: %w", err)
		}
		secretRef = secretName(id)
	}
	_, err = store.WriteExec(`
		INSERT INTO ssh_connections(id, name, host, port, username, auth, secret_ref, identity_file)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, strings.TrimSpace(c.Name), strings.TrimSpace(c.Host), c.Port,
		strings.TrimSpace(c.Username), c.Auth, secretRef, strings.TrimSpace(c.IdentityFile))
	if err != nil {
		// Do not leave an orphaned credential behind if the row failed.
		if secretRef != "" {
			_ = secretstore.Delete(secretRef)
		}
		return Connection{}, fmt.Errorf("insert ssh connection: %w", err)
	}
	c.HasSecret = secretRef != ""
	return Get(c.ID)
}

// Update changes the editable fields of a connection. A non-empty credential
// replaces the stored one; an empty one leaves it untouched (the UI never sees
// the old value, so it cannot send it back).
func Update(id string, c Connection, credential string) (Connection, error) {
	if c.Host == "" || c.Username == "" || c.Name == "" {
		return Connection{}, fmt.Errorf("%w: name, host and username are required", ErrInvalid)
	}
	if c.Port < 1 || c.Port > 65535 {
		return Connection{}, fmt.Errorf("%w: port must be 1-65535", ErrInvalid)
	}
	if c.Auth != AuthPassword && c.Auth != AuthKey {
		return Connection{}, fmt.Errorf("%w: auth must be password or key", ErrInvalid)
	}
	res, err := store.WriteExec(`
		UPDATE ssh_connections
		SET name = ?, host = ?, port = ?, username = ?, auth = ?, identity_file = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?`,
		strings.TrimSpace(c.Name), strings.TrimSpace(c.Host), c.Port, strings.TrimSpace(c.Username),
		c.Auth, strings.TrimSpace(c.IdentityFile), id)
	if err != nil {
		return Connection{}, fmt.Errorf("update ssh connection: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Connection{}, ErrNotFound
	}
	if strings.TrimSpace(credential) != "" {
		name := secretName(id)
		if err := secretstore.SetValue(name, credential); err != nil {
			// No existing entry (e.g. the connection was created without a
			// credential): create it instead of failing the edit.
			if errors.Is(err, secretstore.ErrNotFound) {
				if cErr := secretstore.Create(name, "SSH connection: "+c.Name, credential); cErr != nil {
					return Connection{}, fmt.Errorf("store ssh credential: %w", cErr)
				}
			} else {
				return Connection{}, fmt.Errorf("store ssh credential: %w", err)
			}
		}
		_, _ = store.WriteExec(`UPDATE ssh_connections SET secret_ref = ? WHERE id = ?`, name, id)
	}
	return Get(id)
}

// Delete removes a connection and its stored credential. A missing credential
// is not an error (a connection may have none).
func Delete(id string) error {
	if _, err := Get(id); err != nil {
		return err
	}
	if _, err := store.WriteExec(`DELETE FROM ssh_connections WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete ssh connection: %w", err)
	}
	if err := secretstore.Delete(secretName(id)); err != nil && !errors.Is(err, secretstore.ErrNotFound) {
		return fmt.Errorf("delete ssh credential: %w", err)
	}
	return nil
}

// SetHostKey stores the TOFU fingerprint for a connection.
func SetHostKey(id, fingerprint string) error {
	res, err := store.WriteExec(
		`UPDATE ssh_connections SET host_key = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		fingerprint, id)
	if err != nil {
		return fmt.Errorf("set host key: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchConnected records "we just connected" (the last_connected_at column).
func TouchConnected(id string) error {
	_, err := store.WriteExec(
		`UPDATE ssh_connections SET last_connected_at = CURRENT_TIMESTAMP, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
		id)
	if err != nil {
		return fmt.Errorf("touch last connected: %w", err)
	}
	return nil
}

// CreatedAtTime parses the stored timestamp (used by tests).
func (c Connection) CreatedAtTime() time.Time {
	t, _ := time.Parse(time.RFC3339, c.CreatedAt)
	return t
}
