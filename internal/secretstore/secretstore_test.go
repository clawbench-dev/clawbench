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
	_, err = os.Stat(model.DataDir + "-keys")
	assert.True(t, os.IsNotExist(err), "nothing is written outside the data directory")
}

// 老版本把主密钥写成裸 32 字节。启动时 MigrateKeyFile 把它就地改成 JSON key
// set，密钥材料不变，已存密文照常解密；此后读取端只认 JSON 形状。
func TestMigrateKeyFileConvertsRawKey(t *testing.T) {
	setup(t)
	rawKey := make([]byte, 32)
	for i := range rawKey {
		rawKey[i] = byte(0x40 + i)
	}
	require.NoError(t, os.WriteFile(keyFileFor(model.DataDir), rawKey, 0o600))

	// 迁移前：裸密钥不再被读取端接受。
	require.Error(t, Put("API_KEY", "x", "value-123456"))

	require.NoError(t, MigrateKeyFile())

	ks := readKeySetFile(t, keyFileFor(model.DataDir))
	active, err := ks.active()
	require.NoError(t, err)
	assert.Equal(t, rawKey, active, "key material must be unchanged")

	// 同一把密钥现在能正常写读凭证。
	require.NoError(t, Put("API_KEY", "x", "value-123456"))
	vals, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "value-123456", vals["API_KEY"])
}

func TestMigrateKeyFileIsIdempotent(t *testing.T) {
	setup(t)
	require.NoError(t, Put("API_KEY", "x", "value-123456"))
	before, err := os.ReadFile(keyFileFor(model.DataDir))
	require.NoError(t, err)

	require.NoError(t, MigrateKeyFile())

	after, err := os.ReadFile(keyFileFor(model.DataDir))
	require.NoError(t, err)
	assert.Equal(t, before, after, "an already-migrated key file must not be rewritten")

	vals, err := ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "value-123456", vals["API_KEY"])
}

func TestMigrateKeyFileWithoutFileIsNoop(t *testing.T) {
	setup(t)
	require.NoError(t, MigrateKeyFile())
	_, err := os.Stat(keyFileFor(model.DataDir))
	assert.True(t, os.IsNotExist(err), "no key file means nothing to convert")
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
	assert.Contains(t, err.Error(), "not a JSON key set")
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
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	require.NoError(t, os.WriteFile(keyFile, []byte(`{"active":"`+encodeKey(key)+`"}`), 0o644))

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
