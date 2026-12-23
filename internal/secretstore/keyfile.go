package secretstore

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"clawbench/internal/model"
)

// The credential master key lives inside the data directory as
// {DataDir}/secret.key (mode 0600, first use generates it) and holds a JSON
// key set (see keySet). A key file written by an older build (a raw 32-byte
// key) is converted in place once at startup by MigrateKeyFile, so the reader
// only ever sees the JSON shape.
//
// The protection boundary of this file is the data directory's own mode:
// startup tightens it to 0700 (internal/permguard), so other accounts on the
// machine cannot read the key or the database. Same-account access can read
// both anyway; moving the key elsewhere never changed that.

const (
	// keySize is the AES-256 key length.
	keySize = 32
	// keyFileName is the master key file inside the data directory.
	keyFileName = "secret.key"

	// keyFileMode is the only acceptable mode for the key file: owner-only.
	keyFileMode os.FileMode = 0o600
)

// keyMu separates key-file rewrites from everything that encrypts or decrypts.
//
// Rotate() holds the write lock across "stage the new key, re-encrypt every
// row, drop the retired key"; every operation that encrypts or decrypts holds
// the read lock for the whole load→use span. The span matters: without it a
// writer could pick up the old active key just before a rotation retires it and
// then commit ciphertext nothing can open any more.
var keyMu sync.RWMutex

// keyInitMu serializes the first-use creation of the key.
//
// Reading an existing key is lock-free (keyMu's read lock is enough), but the
// create path must happen once. Two concurrent first uses — a chat turn and a
// tool call arriving in the same moment — otherwise race each other: both see
// "no key yet", both write, and the loser's rename fails on the shared temp
// file, so one of them fails to load credentials for no reason.
var keyInitMu sync.Mutex

// keySet is the on-disk master key material: the active key (used for every
// new ciphertext) plus retired keys that are still accepted for decryption.
// A retired key exists only while a rotation is in flight — Rotate() drops it
// once every row has been re-encrypted — and after a rotation that failed
// halfway, so the key file is never a state from which a stored credential
// cannot be read.
type keySet struct {
	Active  string   `json:"active"`
	Retired []string `json:"retired,omitempty"`
}

// keyFilePath returns the master key file location: {DataDir}/secret.key.
func keyFilePath() (string, error) {
	if model.DataDir == "" {
		return "", ErrNoDataDir
	}
	return filepath.Join(filepath.Clean(model.DataDir), keyFileName), nil
}

// tightenKeyPath sets path's mode when it is looser than want and warns about
// it: a key file other accounts can read is a finding, not a silent fix-up.
func tightenKeyPath(path string, want os.FileMode) {
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	have := info.Mode().Perm()
	if have&^want == 0 {
		return
	}
	if err := os.Chmod(path, want); err != nil {
		slog.Warn("master key permissions are too open and could not be tightened",
			"path", path, "mode", have.String(), "err", err)
		return
	}
	slog.Warn("master key permissions were too open and have been tightened",
		"path", path, "was", have.String(), "now", want.String())
}

// readExistingKey reads a complete key set from path. present=false means there
// is no usable key there yet: the file is missing or is the empty file a crash
// can leave between create and write (recreated instead of bricking every
// credential operation until someone deletes it).
func readExistingKey(path string) (keySet, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return keySet{}, false, nil
		}
		return keySet{}, false, err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return keySet{}, false, nil
	}
	tightenKeyPath(path, keyFileMode)
	ks, err := parseKeySet(data)
	if err != nil {
		// Name the file: without the path a caller reporting the error gives no
		// hint about which file in the data directory is unusable.
		return keySet{}, false, fmt.Errorf("%s: %w", path, err)
	}
	return ks, true, nil
}

// MigrateKeyFile converts a master key file written by an older build — a raw
// 32-byte key — into the JSON key set this package reads. The key material is
// unchanged, so existing ciphertexts keep decrypting.
//
// Idempotent and called once at startup: a file that already holds a key set
// (or no file at all) is left alone. The reader no longer accepts the raw
// shape, which is why this must run before any credential is touched.
func MigrateKeyFile() error {
	path, err := keyFilePath()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	key := data
	if len(data) != keySize {
		// A raw key is judged the same way the old reader judged it: untrimmed
		// first (any of its 32 bytes may be whitespace), then trimmed.
		trimmed := bytes.TrimSpace(data)
		if len(trimmed) != keySize {
			return nil // already a JSON key set (or unreadable: the reader reports it)
		}
		key = trimmed
	}
	keyMu.Lock()
	defer keyMu.Unlock()
	if err := writeKeySet(path, keySet{Active: encodeKey(key)}); err != nil {
		return fmt.Errorf("rewrite master key file: %w", err)
	}
	slog.Info("master key file converted to the key set format", "path", path)
	return nil
}

// loadKeySet reads the master key material, creating a key on first use.
//
// Callers must hold keyMu (read or write).
func loadKeySet() (keySet, error) {
	path, err := keyFilePath()
	if err != nil {
		return keySet{}, err
	}
	// Fast path: an existing key needs no coordination.
	var ks keySet
	var ok bool
	if ks, ok, err = readExistingKey(path); err != nil {
		return keySet{}, err
	} else if ok {
		return ks, nil
	}

	// No usable key yet. keyInitMu makes exactly one caller create it;
	// everybody else re-reads what that caller wrote.
	keyInitMu.Lock()
	defer keyInitMu.Unlock()

	if ks, ok, err = readExistingKey(path); err != nil {
		return keySet{}, err
	} else if ok {
		return ks, nil
	}

	key, err := newKeyBytes()
	if err != nil {
		return keySet{}, err
	}
	ks = keySet{Active: encodeKey(key)}
	err = writeKeySet(path, ks)
	if err != nil {
		return keySet{}, err
	}
	return ks, nil
}

// parseKeySet reads a key file: a JSON key set, the only shape this build
// writes or reads (a raw 32-byte key is rewritten at startup by MigrateKeyFile).
func parseKeySet(data []byte) (keySet, error) {
	trimmed := bytes.TrimSpace(data)
	var ks keySet
	if err := json.Unmarshal(trimmed, &ks); err != nil {
		return keySet{}, fmt.Errorf("master key file is not a JSON key set (got %d bytes): %w",
			len(trimmed), err)
	}
	if _, err := ks.active(); err != nil {
		return keySet{}, err
	}
	for _, retired := range ks.Retired {
		if _, err := decodeKey(retired); err != nil {
			return keySet{}, err
		}
	}
	return ks, nil
}

// writeKeySet stores the key set atomically: a uniquely named temp file in the
// same directory (0600) is synced and renamed over the key file, so a crash
// never leaves a half-written key behind and two writers never share a temp
// path. Callers hold keyMu for writing or keyInitMu, so this is not invoked
// concurrently — the unique name is the second line of defense.
func writeKeySet(path string, ks keySet) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(ks)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), keyFileName+".*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	// CreateTemp makes the file 0600 already; state it anyway so the mode of a
	// key file never depends on the umask or on a future change there.
	if err := f.Chmod(keyFileMode); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// newKeyBytes returns 32 fresh random bytes.
func newKeyBytes() ([]byte, error) {
	key := make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	return key, nil
}

func encodeKey(key []byte) string {
	return base64.StdEncoding.EncodeToString(key)
}

func decodeKey(encoded string) ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("master key is not valid base64: %w", err)
	}
	if len(key) != keySize {
		return nil, fmt.Errorf("master key must be 32 bytes, got %d", len(key))
	}
	return key, nil
}

// active returns the key new ciphertexts are sealed with.
func (ks keySet) active() ([]byte, error) {
	if ks.Active == "" {
		return nil, errors.New("master key file has no active key")
	}
	return decodeKey(ks.Active)
}

// encodedKeys returns the active key followed by the retired ones, in the order
// decryption should try them.
func (ks keySet) encodedKeys() []string {
	out := make([]string, 0, 1+len(ks.Retired))
	out = append(out, ks.Active)
	out = append(out, ks.Retired...)
	return out
}

// decryptKeySet opens encoded with whichever key in ks fits: the active key
// first, then any retired key a rotation still keeps.
func decryptKeySet(encoded string, ks keySet) (string, error) {
	var lastErr error
	for _, field := range ks.encodedKeys() {
		key, err := decodeKey(field)
		if err != nil {
			return "", err
		}
		plain, dErr := decryptWithKey(encoded, key)
		if dErr == nil {
			return plain, nil
		}
		lastErr = dErr
	}
	return "", lastErr
}
