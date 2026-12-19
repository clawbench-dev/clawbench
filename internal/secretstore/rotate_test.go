package secretstore

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ciphertexts(t *testing.T) map[string]string {
	t.Helper()
	rows, err := store.ReadDB().Query(`SELECT name, value FROM secrets`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var name, value string
		require.NoError(t, rows.Scan(&name, &value))
		out[name] = value
	}
	require.NoError(t, rows.Err())
	return out
}

func TestRotateReencryptsEveryCredentialAndRetiresTheOldKey(t *testing.T) {
	db := setup(t)
	require.NoError(t, Put("API_KEY", "api", "sk-secret-value-123"))
	require.NoError(t, Put("DB_PASSWORD", "db", "p@ssw0rd!"))
	before := ciphertexts(t)
	oldKey := readKeySetFile(t, keyFileFor(model.DataDir))
	oldActive, err := oldKey.active()
	require.NoError(t, err)

	n, err := Rotate()
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	// Values still decrypt, under the new key.
	vals, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"API_KEY":     "sk-secret-value-123",
		"DB_PASSWORD": "p@ssw0rd!",
	}, vals)

	// The stored ciphertexts changed ...
	after := ciphertexts(t)
	assert.NotEqual(t, before["API_KEY"], after["API_KEY"])
	assert.NotEqual(t, before["DB_PASSWORD"], after["DB_PASSWORD"])

	// ... the key is new, and the old one is gone from the file.
	newKey := readKeySetFile(t, keyFileFor(model.DataDir))
	newActive, err := newKey.active()
	require.NoError(t, err)
	assert.NotEqual(t, oldActive, newActive)
	assert.Empty(t, newKey.Retired, "a finished rotation keeps no retired key")

	// The old key opens nothing that is stored any more — that is the whole
	// point of rotating after a leak.
	var stored string
	require.NoError(t, db.QueryRow(`SELECT value FROM secrets WHERE name = 'API_KEY'`).Scan(&stored))
	_, dErr := decryptWithKey(stored, oldActive)
	assert.Error(t, dErr, "ciphertext must no longer be openable with the old key")

	// The metadata timestamps were not bumped by the re-encryption.
	meta, err := GetMeta("API_KEY")
	require.NoError(t, err)
	assert.NotEmpty(t, meta.UpdatedAt)
}

func TestRotateOnEmptyVaultStillReplacesTheKey(t *testing.T) {
	setup(t)
	// Materialise a key first so there is something to compare against.
	_, err := ResolveAll()
	require.NoError(t, err)
	oldActive, err := readKeySetFile(t, keyFileFor(model.DataDir)).active()
	require.NoError(t, err)

	n, err := Rotate()
	require.NoError(t, err)
	assert.Zero(t, n)

	newActive, err := readKeySetFile(t, keyFileFor(model.DataDir)).active()
	require.NoError(t, err)
	assert.NotEqual(t, oldActive, newActive)
}

func TestRotateRollsBackWhenARowCannotBeDecrypted(t *testing.T) {
	db := setup(t)
	require.NoError(t, Put("GOOD", "ok", "good-value-123"))
	require.NoError(t, Put("BROKEN", "bad", "broken-value-123"))
	_, err := db.Exec(`UPDATE secrets SET value = 'not-valid-base64!!!' WHERE name = 'BROKEN'`)
	require.NoError(t, err)
	before, err := os.ReadFile(keyFileFor(model.DataDir))
	require.NoError(t, err)

	n, err := Rotate()
	require.Error(t, err)
	assert.Zero(t, n)
	assert.Contains(t, err.Error(), "BROKEN")

	// A failed rotation changes nothing: the key file is the original one and
	// the rows that were readable still are.
	after, err := os.ReadFile(keyFileFor(model.DataDir))
	require.NoError(t, err)
	assert.Equal(t, before, after)
	vals, err := Resolve([]string{"GOOD"})
	require.NoError(t, err)
	assert.Equal(t, "good-value-123", vals["GOOD"])
}

func TestRetiredKeyStillDecryptsUntilRotationFinishes(t *testing.T) {
	setup(t)
	require.NoError(t, Put("API_KEY", "api", "sk-secret-value-123"))
	current := readKeySetFile(t, keyFileFor(model.DataDir))
	oldActive, err := current.active()
	require.NoError(t, err)

	// Simulate the state between step 1 and step 3 of Rotate(): the new key is
	// active while the old one is still listed as retired and rows are still
	// old-key ciphertexts.
	fresh, err := newKeyBytes()
	require.NoError(t, err)
	staged := keySet{Active: encodeKey(fresh), Retired: current.encodedKeys()}
	require.NoError(t, writeKeySet(keyFileFor(model.DataDir), staged))

	vals, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "sk-secret-value-123", vals["API_KEY"])

	// New writes already use the new active key.
	require.NoError(t, Put("NEW_KEY", "n", "new-value-456"))
	ks := readKeySetFile(t, keyFileFor(model.DataDir))
	newActive, err := ks.active()
	require.NoError(t, err)
	assert.NotEqual(t, oldActive, newActive)
	vals, err = ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "new-value-456", vals["NEW_KEY"])

	// A rotation from this mixed state converges on one key.
	n, err := Rotate()
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	final := readKeySetFile(t, keyFileFor(model.DataDir))
	assert.Empty(t, final.Retired)
	vals, err = ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"API_KEY": "sk-secret-value-123",
		"NEW_KEY": "new-value-456",
	}, vals)
}

func TestRotateWithoutDataDir(t *testing.T) {
	setup(t)
	model.DataDir = ""
	_, err := Rotate()
	assert.ErrorIs(t, err, ErrNoDataDir)
}

// Concurrent first uses must all succeed against the single key the winner
// creates — they used to race each other's temp file and one failed.
func TestConcurrentFirstUseCreatesOneKey(t *testing.T) {
	setup(t)
	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := Put("API_KEY", "api", "sk-secret-value-123"); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent first use failed: %v", err)
	}

	// One key, and what was written can be read back with it.
	vals, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "sk-secret-value-123", vals["API_KEY"])
	ks := readKeySetFile(t, keyFileFor(model.DataDir))
	assert.Empty(t, ks.Retired)
	entries, err := os.ReadDir(filepath.Dir(keyFileFor(model.DataDir)))
	require.NoError(t, err)
	assert.Len(t, entries, 1, "no temp files left behind: %s", entries[0].Name())
}

// The same race on the adoption path: several first uses find the key in the
// sibling directory and only one of them may move it back.
func TestConcurrentExternalKeyAdoption(t *testing.T) {
	setup(t)
	external := externalKeyFileFor(model.DataDir)
	require.NoError(t, os.MkdirAll(filepath.Dir(external), 0o700))
	externalKey := make([]byte, 32)
	for i := range externalKey {
		externalKey[i] = byte(0x40 + i)
	}
	require.NoError(t, os.WriteFile(external, externalKey, 0o600))

	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := ResolveAll(); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent adoption failed: %v", err)
	}

	ks := readKeySetFile(t, keyFileFor(model.DataDir))
	active, err := ks.active()
	require.NoError(t, err)
	assert.Equal(t, externalKey, active, "the external key is the one adopted")
	_, err = os.Stat(external)
	assert.True(t, os.IsNotExist(err))
}

func TestParseKeySetAcceptsRawLegacyKey(t *testing.T) {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i + 1)
	}
	ks, err := parseKeySet(raw)
	require.NoError(t, err)
	active, err := ks.active()
	require.NoError(t, err)
	assert.Equal(t, raw, active)
	assert.Empty(t, ks.Retired)
}

func TestParseKeySetRejectsBadKeys(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"not json", "short"},
		{"base64 garbage", `{"active":"!!!!"}`},
		{"wrong length", `{"active":"AAAA"}`},
		{"missing active", `{"retired":[]}`},
		{"bad retired", `{"active":"` + encodeKey(make([]byte, 32)) + `","retired":["AAAA"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseKeySet([]byte(tc.body))
			assert.Error(t, err)
		})
	}
}
