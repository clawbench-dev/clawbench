package secretstore

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func setup(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(dbschema.SecretsDDL)
	require.NoError(t, err)
	restoreDB := store.SetDBForTest(db, db)
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() {
		model.DataDir = origDataDir
		restoreDB()
		_ = db.Close()
	})
	return db
}

// keyFileFor returns where the master key lives for a data directory:
// {dataDir}/secret.key, inside the data directory.
func keyFileFor(dataDir string) string {
	return filepath.Join(dataDir, "secret.key")
}

// externalKeyFileFor is the sibling "<dataDir>-keys/secret.key" location a
// build briefly used; only tests that simulate that on-disk state need it.
func externalKeyFileFor(dataDir string) string {
	return filepath.Join(dataDir+"-keys", "secret.key")
}

// readKeySetFile parses the key file at path (the same parser production uses).
func readKeySetFile(t *testing.T, path string) keySet {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	ks, err := parseKeySet(data)
	require.NoError(t, err)
	return ks
}

func TestPutAndListReturnsMetadataOnly(t *testing.T) {
	db := setup(t)
	require.NoError(t, Put("OPENAI_API_KEY", "调用 OpenAI 接口", "sk-secret-value-123"))
	require.NoError(t, Put("DB_PASSWORD", "生产库只读账号", "p@ssw0rd!"))

	list, err := List()
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "DB_PASSWORD", list[0].Name)
	assert.Equal(t, "生产库只读账号", list[0].Description)
	assert.NotEmpty(t, list[0].UpdatedAt)
	assert.Equal(t, "OPENAI_API_KEY", list[1].Name)
	assert.Equal(t, "调用 OpenAI 接口", list[1].Description)

	meta, err := GetMeta("OPENAI_API_KEY")
	require.NoError(t, err)
	assert.Equal(t, "调用 OpenAI 接口", meta.Description)

	// The stored value must not be plaintext.
	var stored string
	require.NoError(t, db.QueryRow(`SELECT value FROM secrets WHERE name = 'OPENAI_API_KEY'`).Scan(&stored))
	assert.NotEqual(t, "sk-secret-value-123", stored)
	assert.NotContains(t, stored, "sk-secret-value-123")
}

func TestResolveRoundTrip(t *testing.T) {
	setup(t)
	require.NoError(t, Put("OPENAI_API_KEY", "api", "sk-secret-value-123"))
	require.NoError(t, Put("DB_PASSWORD", "db", "p@ssw0rd!"))

	all, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"OPENAI_API_KEY": "sk-secret-value-123",
		"DB_PASSWORD":    "p@ssw0rd!",
	}, all)

	some, err := Resolve([]string{"OPENAI_API_KEY", "MISSING"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"OPENAI_API_KEY": "sk-secret-value-123"}, some)

	none, err := Resolve(nil)
	require.NoError(t, err)
	assert.Empty(t, none)
}

func TestPutUpsertsAndUpdates(t *testing.T) {
	setup(t)
	require.NoError(t, Put("API_KEY", "old", "old-value-123"))
	require.NoError(t, Put("API_KEY", "new", "new-value-456"))

	list, err := List()
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "new", list[0].Description)
	vals, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "new-value-456", vals["API_KEY"])
}

func TestUpdateMetaAndSetValueKeepEachOther(t *testing.T) {
	setup(t)
	require.NoError(t, Put("API_KEY", "old", "old-value-123"))

	require.NoError(t, UpdateMeta("API_KEY", "new desc"))
	meta, err := GetMeta("API_KEY")
	require.NoError(t, err)
	assert.Equal(t, "new desc", meta.Description)
	vals, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "old-value-123", vals["API_KEY"])

	require.NoError(t, SetValue("API_KEY", "new-value-456"))
	meta, err = GetMeta("API_KEY")
	require.NoError(t, err)
	assert.Equal(t, "new desc", meta.Description)
	vals, err = ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "new-value-456", vals["API_KEY"])

	assert.ErrorIs(t, UpdateMeta("NOPE", "x"), ErrNotFound)
	assert.ErrorIs(t, SetValue("NOPE", "x"), ErrNotFound)
	assert.ErrorIs(t, func() error { _, e := GetMeta("NOPE"); return e }(), ErrNotFound)
}

func TestDelete(t *testing.T) {
	setup(t)
	require.NoError(t, Put("API_KEY", "api", "value-123456"))
	require.NoError(t, Delete("API_KEY"))
	list, err := List()
	require.NoError(t, err)
	assert.Empty(t, list)
	assert.NoError(t, Delete("API_KEY"), "deleting a missing name is a no-op")
}

func TestNameValidation(t *testing.T) {
	setup(t)
	for _, name := range []string{"", "lower", "1ABC", "API-KEY", "API KEY", "API.KEY", strings.Repeat("A", MaxNameLen+1)} {
		err := Put(name, "x", "value-123456")
		assert.ErrorIs(t, err, ErrInvalidName, "name %q should be rejected", name)
	}
	assert.NoError(t, Put("_PRIVATE", "ok", "value-123456"))
	assert.NoError(t, Put("API_KEY_2", "ok", "value-123456"))
}

func TestReservedNamesRejected(t *testing.T) {
	setup(t)
	for _, name := range []string{"PATH", "HOME", "LD_PRELOAD", "NODE_OPTIONS", "BASH_ENV", "PYTHONPATH", "DYLD_INSERT_LIBRARIES"} {
		err := Put(name, "x", "value-123456")
		assert.ErrorIs(t, err, ErrReservedName, "reserved name %q should be rejected", name)
		assert.Error(t, ValidateName(name))
	}
}

func TestValueValidation(t *testing.T) {
	setup(t)
	assert.ErrorIs(t, Put("API_KEY", "x", ""), ErrInvalidValue)
	assert.ErrorIs(t, Put("API_KEY", "x", "abc\x00def"), ErrInvalidValue)
	assert.ErrorIs(t, SetValue("API_KEY", ""), ErrInvalidValue)
}

func TestTamperedCiphertextFailsToDecrypt(t *testing.T) {
	db := setup(t)
	require.NoError(t, Put("API_KEY", "x", "value-123456"))
	_, err := db.Exec(`UPDATE secrets SET value = 'not-valid-base64!!!' WHERE name = 'API_KEY'`)
	require.NoError(t, err)
	_, err = ResolveAll()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "API_KEY")
}

func TestWrongKeyFailsToDecrypt(t *testing.T) {
	setup(t)
	require.NoError(t, Put("API_KEY", "x", "value-123456"))
	keyFile := keyFileFor(model.DataDir)
	other := make([]byte, 32)
	for i := range other {
		other[i] = byte(i + 1)
	}
	require.NoError(t, os.WriteFile(keyFile, other, 0o600))
	_, err := ResolveAll()
	require.Error(t, err)
}

func TestKeyIsCreatedWithRestrictedPermissions(t *testing.T) {
	setup(t)
	require.NoError(t, Put("API_KEY", "x", "value-123456"))
	keyFile := keyFileFor(model.DataDir)
	info, err := os.Stat(keyFile)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		// Windows 不建模 POSIX 权限位（0600 会读回 0666），这条只在类 Unix 上有意义。
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	data, err := os.ReadFile(keyFile)
	require.NoError(t, err)
	assert.NotEmpty(t, data)

	// Subsequent writes reuse the same key rather than regenerating it.
	require.NoError(t, Put("OTHER_KEY", "y", "other-value-789"))
	after, err := os.ReadFile(keyFile)
	require.NoError(t, err)
	assert.Equal(t, data, after)
	vals, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "value-123456", vals["API_KEY"])
}

func TestKeyIsInsideDataDir(t *testing.T) {
	setup(t)
	require.NoError(t, Put("API_KEY", "x", "value-123456"))

	_, err := os.Stat(keyFileFor(model.DataDir))
	require.NoError(t, err, "the key lives in the data directory")
	_, err = os.Stat(externalKeyFileFor(model.DataDir))
	assert.True(t, os.IsNotExist(err), "nothing is written to a sibling directory")
}

// A key left in the sibling "<dataDir>-keys" directory (by the build that kept
// it outside) is adopted into the data directory with the same key material:
// nothing is regenerated, so stored credentials keep decrypting.
func TestExternalKeyIsAdoptedBackIntoDataDir(t *testing.T) {
	setup(t)
	external := externalKeyFileFor(model.DataDir)
	require.NoError(t, os.MkdirAll(filepath.Dir(external), 0o700))
	externalKey := make([]byte, 32)
	for i := range externalKey {
		externalKey[i] = byte(0x40 + i)
	}
	require.NoError(t, os.WriteFile(external, externalKey, 0o600))

	require.NoError(t, Put("API_KEY", "x", "value-123456"))

	// The same key now lives inside the data directory ...
	ks := readKeySetFile(t, keyFileFor(model.DataDir))
	active, err := ks.active()
	require.NoError(t, err)
	assert.Equal(t, externalKey, active)
	// ... and the outside copy and its directory are gone.
	_, err = os.Stat(external)
	assert.True(t, os.IsNotExist(err), "the external key file must be removed")
	_, err = os.Stat(filepath.Dir(external))
	assert.True(t, os.IsNotExist(err), "the empty external key directory must be removed")
	vals, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "value-123456", vals["API_KEY"])
}

func TestEmptyExternalKeyIsReplaced(t *testing.T) {
	setup(t)
	external := externalKeyFileFor(model.DataDir)
	require.NoError(t, os.MkdirAll(filepath.Dir(external), 0o700))
	require.NoError(t, os.WriteFile(external, nil, 0o600))

	require.NoError(t, Put("API_KEY", "x", "value-123456"))

	_, err := os.Stat(filepath.Dir(external))
	assert.True(t, os.IsNotExist(err), "the empty external file is not kept")
	_, err = os.Stat(keyFileFor(model.DataDir))
	require.NoError(t, err)
	vals, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "value-123456", vals["API_KEY"])
}

func TestInvalidExternalKeyIsKeptAndRejected(t *testing.T) {
	setup(t)
	external := externalKeyFileFor(model.DataDir)
	require.NoError(t, os.MkdirAll(filepath.Dir(external), 0o700))
	require.NoError(t, os.WriteFile(external, []byte("short"), 0o600))

	err := Put("API_KEY", "x", "value-123456")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "32 bytes")
	// The unreadable file is left where it is: deleting it would destroy the
	// only copy of a key someone might still need.
	_, statErr := os.Stat(external)
	assert.NoError(t, statErr)
}

func TestNoDataDir(t *testing.T) {
	setup(t)
	model.DataDir = ""
	err := Put("API_KEY", "x", "value-123456")
	assert.ErrorIs(t, err, ErrNoDataDir)
}

func TestInvalidKeyFileRejected(t *testing.T) {
	setup(t)
	require.NoError(t, os.WriteFile(keyFileFor(model.DataDir), []byte("short"), 0o600))
	err := Put("API_KEY", "x", "value-123456")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "32 bytes")
}

func TestTruncatedCiphertextRejected(t *testing.T) {
	db := setup(t)
	require.NoError(t, Put("API_KEY", "x", "value-123456"))
	_, err := db.Exec(`UPDATE secrets SET value = 'AAAA' WHERE name = 'API_KEY'`)
	require.NoError(t, err)
	_, err = ResolveAll()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "truncated")
}

func TestUpdateAndSetValidateName(t *testing.T) {
	setup(t)
	assert.ErrorIs(t, UpdateMeta("bad-name", "x"), ErrInvalidName)
	assert.ErrorIs(t, SetValue("bad-name", "value-123456"), ErrInvalidName)
}

func TestResolveMissingTableErrorSurfaces(t *testing.T) {
	// Sanity check that a DB failure is returned rather than silently treated as
	// an empty vault.
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	restore := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		restore()
		_ = db.Close()
	})
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = origDataDir })

	_, err = List()
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrNotFound))
	_, err = ResolveAll()
	require.Error(t, err)
}

func TestCreateRejectsDuplicate(t *testing.T) {
	setup(t)
	require.NoError(t, Create("API_KEY", "x", "value-123456"))
	assert.ErrorIs(t, Create("API_KEY", "y", "other-123456"), ErrNameExists)
	assert.ErrorIs(t, Create("bad-name", "y", "other-123456"), ErrInvalidName)
	assert.ErrorIs(t, Create("API_KEY_2", "y", ""), ErrInvalidValue)
}

func TestUpdateMetaRenameAndValue(t *testing.T) {
	setup(t)
	require.NoError(t, Put("OLD_NAME", "old desc", "value-123456"))

	// Meta-only update keeps the name and value.
	require.NoError(t, Update("OLD_NAME", "", "new desc", ""))
	meta, err := GetMeta("OLD_NAME")
	require.NoError(t, err)
	assert.Equal(t, "new desc", meta.Description)
	vals, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "value-123456", vals["OLD_NAME"])

	// Rename keeps the value when newValue is empty.
	require.NoError(t, Update("OLD_NAME", "NEW_NAME", "renamed", ""))
	_, err = GetMeta("OLD_NAME")
	assert.ErrorIs(t, err, ErrNotFound)
	vals, err = ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "value-123456", vals["NEW_NAME"])

	// Rename plus new value replaces the value.
	require.NoError(t, Update("NEW_NAME", "NEWER_NAME", "renamed twice", "new-value-789"))
	vals, err = ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "new-value-789", vals["NEWER_NAME"])

	// Renaming onto an existing name is rejected and leaves both untouched.
	require.NoError(t, Put("OTHER", "other", "other-value-1"))
	assert.ErrorIs(t, Update("NEWER_NAME", "OTHER", "x", ""), ErrNameExists)
	vals, err = ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "new-value-789", vals["NEWER_NAME"])
	assert.Equal(t, "other-value-1", vals["OTHER"])

	// Missing source / invalid target name / invalid new value.
	assert.ErrorIs(t, Update("MISSING", "", "x", ""), ErrNotFound)
	assert.ErrorIs(t, Update("NEWER_NAME", "bad-name", "x", ""), ErrInvalidName)
	assert.ErrorIs(t, Update("NEWER_NAME", "OTHER2", "x", "a\x00b"), ErrInvalidValue)
}

func TestUpdateMissingOldOntoExistingReportsNotFound(t *testing.T) {
	setup(t)
	require.NoError(t, Put("EXISTING", "x", "value-123456"))
	assert.ErrorIs(t, Update("MISSING", "EXISTING", "y", ""), ErrNotFound)
}

func TestEmptyKeyFileIsRecreated(t *testing.T) {
	setup(t)
	keyFile := keyFileFor(model.DataDir)
	require.NoError(t, os.WriteFile(keyFile, nil, 0o600))
	require.NoError(t, Put("API_KEY", "x", "value-123456"))
	info, err := os.Stat(keyFile)
	require.NoError(t, err)
	assert.Greater(t, info.Size(), int64(0))
	vals, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "value-123456", vals["API_KEY"])
}

func TestLooseKeyFilePermissionsAreTightened(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
	setup(t)
	keyFile := keyFileFor(model.DataDir)
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i + 1)
	}
	require.NoError(t, os.WriteFile(keyFile, raw, 0o644))

	_, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), mustMode(t, keyFile),
		"a key file other accounts can read is tightened on load")
}

func mustMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	require.NoError(t, err)
	return info.Mode().Perm()
}
