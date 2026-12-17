// Package secretstore is ClawBench's credential vault: it stores secret values
// encrypted at rest and only ever exposes metadata (name + description) to the
// UI. Plaintext values are available solely through Resolve/ResolveAll, which
// exist for the execution layer that injects them into child processes.
package secretstore

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// ErrNotFound is returned when a credential name does not exist.
var ErrNotFound = errors.New("secret not found")

// ErrNameExists is returned when creating a credential whose name is already
// taken, or renaming onto an existing name.
var ErrNameExists = errors.New("secret name already exists")

// ErrInvalidName is returned when a credential name is not a valid environment
// variable identifier (uppercase letters, digits, underscore; must not start
// with a digit).
var ErrInvalidName = errors.New("invalid secret name")

// ErrReservedName is returned when a credential name would hijack the child
// process environment (PATH, LD_PRELOAD, NODE_OPTIONS, ...).
var ErrReservedName = errors.New("reserved secret name")

// ErrInvalidValue is returned when a secret value is empty or contains a NUL
// byte (which cannot be placed in an environment variable).
var ErrInvalidValue = errors.New("invalid secret value")

// ErrNoDataDir is returned when the data directory has not been configured, so
// the master key file has nowhere to live.
var ErrNoDataDir = errors.New("data directory is not configured")

// MaxNameLen bounds credential names so they stay readable in prompts and
// environment tables.
const MaxNameLen = 128

var namePattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// reservedNames are environment variables whose override would give arbitrary
// code execution (linker/preload hooks, shell startup hooks, runtime options,
// search paths) or break process operation. Stored names are checked here and
// the injection layer validates again before setting cmd.Env.
var reservedNames = map[string]bool{
	"PATH": true, "HOME": true, "SHELL": true, "PWD": true, "OLDPWD": true,
	"USER": true, "LOGNAME": true, "TMPDIR": true, "IFS": true, "ENV": true,
	"BASH_ENV": true, "TERM": true,
	"LD_PRELOAD": true, "LD_LIBRARY_PATH": true, "LD_AUDIT": true,
	"DYLD_INSERT_LIBRARIES": true, "DYLD_LIBRARY_PATH": true,
	"DYLD_FRAMEWORK_PATH": true,
	"NODE_OPTIONS":        true, "NODE_PATH": true,
	"PYTHONPATH": true, "PYTHONSTARTUP": true, "PYTHONHOME": true,
	"PERL5OPT": true, "PERL5LIB": true, "RUBYOPT": true, "RUBYLIB": true,
	"GIT_SSH_COMMAND": true, "GIT_EXEC_PATH": true, "GIT_ASKPASS": true,
	"SSH_AUTH_SOCK":     true,
	"JAVA_TOOL_OPTIONS": true, "_JAVA_OPTIONS": true, "CLASSPATH": true,
	"SYSTEMROOT": true, "COMSPEC": true, "PATHEXT": true,
}

// Meta is the only representation of a credential that leaves the store: it
// deliberately carries no value field.
type Meta struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	UpdatedAt   string `json:"updatedAt"`
}

// ValidateName checks that name is usable as a credential / environment
// variable name and is not one of the reserved process variables.
func ValidateName(name string) error {
	if name == "" || len(name) > MaxNameLen || !namePattern.MatchString(name) {
		return fmt.Errorf("%w: %q (use uppercase letters, digits and underscore, not starting with a digit)", ErrInvalidName, name)
	}
	if reservedNames[name] {
		return fmt.Errorf("%w: %q cannot be used as a credential name", ErrReservedName, name)
	}
	return nil
}

// ValidateValue checks that value can be stored and later injected into an
// environment variable.
func ValidateValue(value string) error {
	if value == "" {
		return fmt.Errorf("%w: value must not be empty", ErrInvalidValue)
	}
	if strings.ContainsRune(value, 0) {
		return fmt.Errorf("%w: value must not contain a NUL byte", ErrInvalidValue)
	}
	return nil
}

// List returns all credential metadata sorted by name. Values are never read
// from the database here.
func List() ([]Meta, error) {
	rows, err := store.ReadDB().Query(
		`SELECT name, description, CAST(updated_at AS TEXT) FROM secrets ORDER BY name`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []Meta
	for rows.Next() {
		var m Meta
		if err := rows.Scan(&m.Name, &m.Description, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetMeta returns metadata for a single credential.
func GetMeta(name string) (Meta, error) {
	var m Meta
	err := store.ReadDB().QueryRow(
		`SELECT name, description, CAST(updated_at AS TEXT) FROM secrets WHERE name = ?`,
		name,
	).Scan(&m.Name, &m.Description, &m.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Meta{}, ErrNotFound
	}
	if err != nil {
		return Meta{}, err
	}
	return m, nil
}

// Put creates a credential or replaces both its description and value.
func Put(name, description, value string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if err := ValidateValue(value); err != nil {
		return err
	}
	enc, err := encrypt(value)
	if err != nil {
		return err
	}
	_, err = store.WriteExec(
		`INSERT INTO secrets(name, description, value, created_at, updated_at)
		 VALUES(?, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
		 ON CONFLICT(name) DO UPDATE SET
		   description = excluded.description,
		   value = excluded.value,
		   updated_at = CURRENT_TIMESTAMP`,
		name, description, enc,
	)
	return err
}

// Create inserts a new credential and fails with ErrNameExists if the name is
// already taken. Put replaces an existing entry instead.
func Create(name, description, value string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if err := ValidateValue(value); err != nil {
		return err
	}
	enc, err := encrypt(value)
	if err != nil {
		return err
	}
	res, err := store.WriteExec(
		`INSERT INTO secrets(name, description, value, created_at, updated_at)
		 VALUES(?, ?, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
		 ON CONFLICT(name) DO NOTHING`,
		name, description, enc,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNameExists
	}
	return nil
}

// Update changes a credential's name and description, and replaces its value
// only when newValue is non-empty (an empty newValue keeps the stored value).
// An empty newName keeps the old name. Returns ErrNotFound when oldName does
// not exist and ErrNameExists when renaming onto a taken name.
func Update(oldName, newName, description, newValue string) error {
	if newName == "" {
		newName = oldName
	}
	if err := ValidateName(newName); err != nil {
		return err
	}
	enc := ""
	if newValue != "" {
		if err := ValidateValue(newValue); err != nil {
			return err
		}
		var err error
		if enc, err = encrypt(newValue); err != nil {
			return err
		}
	}

	var (
		res sql.Result
		err error
	)
	if oldName == newName {
		res, err = updateSameName(oldName, description, enc, newValue != "")
	} else {
		res, err = updateRename(oldName, newName, description, enc, newValue != "")
	}
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique constraint failed") {
			return ErrNameExists
		}
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func updateSameName(name, description, enc string, replaceValue bool) (sql.Result, error) {
	if replaceValue {
		return store.WriteExec(
			`UPDATE secrets SET description = ?, value = ?, updated_at = CURRENT_TIMESTAMP WHERE name = ?`,
			description, enc, name,
		)
	}
	return store.WriteExec(
		`UPDATE secrets SET description = ?, updated_at = CURRENT_TIMESTAMP WHERE name = ?`,
		description, name,
	)
}

func updateRename(oldName, newName, description, enc string, replaceValue bool) (sql.Result, error) {
	// Check the source row before the target collision: renaming a missing row
	// onto an existing name is "not found", not "name exists".
	var oldCount int
	if qerr := store.ReadDB().QueryRow(`SELECT COUNT(*) FROM secrets WHERE name = ?`, oldName).Scan(&oldCount); qerr != nil {
		return nil, qerr
	}
	if oldCount == 0 {
		return nil, ErrNotFound
	}
	var taken int
	if qerr := store.ReadDB().QueryRow(`SELECT COUNT(*) FROM secrets WHERE name = ?`, newName).Scan(&taken); qerr != nil {
		return nil, qerr
	}
	if taken > 0 {
		return nil, ErrNameExists
	}
	if replaceValue {
		return store.WriteExec(
			`UPDATE secrets SET name = ?, description = ?, value = ?, updated_at = CURRENT_TIMESTAMP WHERE name = ?`,
			newName, description, enc, oldName,
		)
	}
	return store.WriteExec(
		`UPDATE secrets SET name = ?, description = ?, updated_at = CURRENT_TIMESTAMP WHERE name = ?`,
		newName, description, oldName,
	)
}

// UpdateMeta changes a credential's description without touching its value.
func UpdateMeta(name, description string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	res, err := store.WriteExec(
		`UPDATE secrets SET description = ?, updated_at = CURRENT_TIMESTAMP WHERE name = ?`,
		description, name,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetValue replaces a credential's value without changing its description.
func SetValue(name, value string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if err := ValidateValue(value); err != nil {
		return err
	}
	enc, err := encrypt(value)
	if err != nil {
		return err
	}
	res, err := store.WriteExec(
		`UPDATE secrets SET value = ?, updated_at = CURRENT_TIMESTAMP WHERE name = ?`,
		enc, name,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Delete removes a credential. Deleting a missing name is a no-op.
func Delete(name string) error {
	_, err := store.WriteExec(`DELETE FROM secrets WHERE name = ?`, name)
	return err
}

// Resolve returns decrypted values for the requested names. Names that do not
// exist are omitted from the result. Intended only for the execution layer
// (environment injection and output redaction); never expose its output to the
// UI or to model-visible responses.
func Resolve(names []string) (map[string]string, error) {
	if len(names) == 0 {
		return map[string]string{}, nil
	}
	key, err := loadOrCreateKey()
	if err != nil {
		return nil, err
	}
	placeholders := make([]string, len(names))
	args := make([]any, len(names))
	for i, n := range names {
		placeholders[i] = "?"
		args[i] = n
	}
	rows, err := store.ReadDB().Query(
		`SELECT name, value FROM secrets WHERE name IN (`+strings.Join(placeholders, ",")+`)`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanValues(rows, key)
}

// ResolveAll returns every credential's decrypted value keyed by name. See
// Resolve for the intended audience.
func ResolveAll() (map[string]string, error) {
	key, err := loadOrCreateKey()
	if err != nil {
		return nil, err
	}
	rows, err := store.ReadDB().Query(`SELECT name, value FROM secrets ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanValues(rows, key)
}

func scanValues(rows *sql.Rows, key []byte) (map[string]string, error) {
	out := make(map[string]string)
	for rows.Next() {
		var name, enc string
		if err := rows.Scan(&name, &enc); err != nil {
			return nil, err
		}
		val, err := decryptWithKey(enc, key)
		if err != nil {
			return nil, fmt.Errorf("decrypt secret %q: %w", name, err)
		}
		out[name] = val
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func encrypt(plain string) (string, error) {
	key, err := loadOrCreateKey()
	if err != nil {
		return "", err
	}
	return encryptWithKey(plain, key)
}

func encryptWithKey(plain string, key []byte) (string, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func decryptWithKey(encoded string, key []byte) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	gcm, err := newGCM(key)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize()+gcm.Overhead() {
		return "", errors.New("ciphertext is truncated")
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// keyPath returns the master key file location inside the data directory.
func keyPath() (string, error) {
	if model.DataDir == "" {
		return "", ErrNoDataDir
	}
	return filepath.Join(model.DataDir, "secret.key"), nil
}

// loadOrCreateKey reads the 32-byte master key from {DataDir}/secret.key,
// generating it on first use. The file is created with 0600 permissions; if
// another process creates it concurrently, the existing file wins.
func loadOrCreateKey() ([]byte, error) {
	path, err := keyPath()
	if err != nil {
		return nil, err
	}
	if data, readErr := os.ReadFile(path); readErr == nil {
		if len(data) == 0 {
			// A crash between O_CREATE|O_EXCL and the write leaves an empty
			// file. Treat it as incomplete and recreate instead of bricking
			// every credential operation until someone deletes the file.
			if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
				return nil, rmErr
			}
		} else {
			return validateKey(data)
		}
	} else if !os.IsNotExist(readErr) {
		return nil, readErr
	}

	key := make([]byte, 32)
	if _, randErr := rand.Read(key); randErr != nil {
		return nil, randErr
	}
	f, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if openErr != nil {
		if os.IsExist(openErr) {
			data, rerr := os.ReadFile(path)
			if rerr != nil {
				return nil, rerr
			}
			return validateKey(data)
		}
		return nil, openErr
	}
	if _, writeErr := f.Write(key); writeErr != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, writeErr
	}
	if closeErr := f.Close(); closeErr != nil {
		return nil, closeErr
	}
	return key, nil
}

func validateKey(data []byte) ([]byte, error) {
	if len(data) != 32 {
		return nil, fmt.Errorf("secret.key must be 32 bytes, got %d", len(data))
	}
	return data, nil
}
