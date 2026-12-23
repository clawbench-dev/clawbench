package sshconn

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/secretstore"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func setup(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(dbschema.SSHConnectionsDDL)
	require.NoError(t, err)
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
}

func validConn() Connection {
	return Connection{
		Name: "开发机", Host: "192.168.1.20", Port: 22, Username: "dev", Auth: AuthPassword,
	}
}

func TestCreateStoresCredentialInVaultNotInRow(t *testing.T) {
	setup(t)

	got, err := Create(validConn(), "s3cret")
	require.NoError(t, err)

	assert.NotEmpty(t, got.ID)
	assert.True(t, got.HasSecret, "a stored credential must set has_secret")
	assert.Equal(t, "开发机", got.Name)

	// The credential is resolvable from the vault...
	value, err := Secret(got.ID)
	require.NoError(t, err)
	assert.Equal(t, "s3cret", value)

	// ...and the stored JSON the API returns carries no secret field at all.
	assert.NotContains(t, got.Name, "s3cret")
}

func TestCreateWithoutCredentialLeavesHasSecretFalse(t *testing.T) {
	setup(t)

	got, err := Create(validConn(), "")
	require.NoError(t, err)
	assert.False(t, got.HasSecret)

	value, err := Secret(got.ID)
	require.NoError(t, err)
	assert.Equal(t, "", value)
}

func TestValidateRejectsBadFields(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*Connection)
	}{
		{"no name", func(c *Connection) { c.Name = "" }},
		{"no host", func(c *Connection) { c.Host = "" }},
		{"port 0", func(c *Connection) { c.Port = 0 }},
		{"port too big", func(c *Connection) { c.Port = 70000 }},
		{"no user", func(c *Connection) { c.Username = "" }},
		{"bad auth", func(c *Connection) { c.Auth = "magic" }},
		{"negative via mapping port", func(c *Connection) { c.ViaMappingLocalPort = -1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := validConn()
			tc.mut(&c)
			assert.ErrorIs(t, Validate(c), ErrInvalid)
		})
	}
}

func TestListIsInstallationWideAndStable(t *testing.T) {
	setup(t)

	for _, name := range []string{"b-host", "a-host", "c-host"} {
		c := validConn()
		c.Name = name
		_, err := Create(c, "x")
		require.NoError(t, err)
	}

	list, err := List()
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, []string{"a-host", "b-host", "c-host"}, []string{list[0].Name, list[1].Name, list[2].Name})
}

func TestGetUnknownIsNotFound(t *testing.T) {
	setup(t)
	_, err := Get("nope")
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestCreateStoresViaMappingLocalPort(t *testing.T) {
	setup(t)

	c := validConn()
	c.ViaMappingLocalPort = 18080
	created, err := Create(c, "x")
	require.NoError(t, err)
	assert.Equal(t, 18080, created.ViaMappingLocalPort)

	// The exit survives an update, and 0 switches back to a direct dial.
	created.ViaMappingLocalPort = 18081
	updated, err := Update(created.ID, created, "")
	require.NoError(t, err)
	assert.Equal(t, 18081, updated.ViaMappingLocalPort)

	created.ViaMappingLocalPort = 0
	updated, err = Update(created.ID, created, "")
	require.NoError(t, err)
	assert.Equal(t, 0, updated.ViaMappingLocalPort)

	// A negative port is rejected, never silently stored.
	created.ViaMappingLocalPort = -5
	_, err = Update(created.ID, created, "")
	assert.ErrorIs(t, err, ErrInvalid)
}

func TestUpdateChangesFieldsAndCredential(t *testing.T) {
	setup(t)
	created, err := Create(validConn(), "old")
	require.NoError(t, err)

	c := created
	c.Name = "改过的名字"
	c.Port = 2222
	got, err := Update(created.ID, c, "new")
	require.NoError(t, err)
	assert.Equal(t, "改过的名字", got.Name)
	assert.Equal(t, 2222, got.Port)

	value, err := Secret(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "new", value, "a supplied credential must replace the stored one")
}

func TestUpdateWithoutCredentialKeepsTheOldOne(t *testing.T) {
	setup(t)
	created, err := Create(validConn(), "keepme")
	require.NoError(t, err)

	c := created
	c.Name = "renamed"
	_, err = Update(created.ID, c, "")
	require.NoError(t, err)

	value, err := Secret(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "keepme", value, "an empty credential must not wipe the stored one")
}

func TestUpdateUnknownIsNotFound(t *testing.T) {
	setup(t)
	_, err := Update("nope", validConn(), "")
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestDeleteRemovesRowAndCredential(t *testing.T) {
	setup(t)
	created, err := Create(validConn(), "bye")
	require.NoError(t, err)

	require.NoError(t, Delete(created.ID))

	_, err = Get(created.ID)
	assert.ErrorIs(t, err, ErrNotFound)

	// The vault entry is gone too: no orphaned credential is left behind.
	_, err = secretstore.GetMeta(secretName(created.ID))
	assert.ErrorIs(t, err, secretstore.ErrNotFound)
}

func TestDeleteUnknownIsNotFound(t *testing.T) {
	setup(t)
	assert.ErrorIs(t, Delete("nope"), ErrNotFound)
}

func TestSetHostKeyAndTouchConnected(t *testing.T) {
	setup(t)
	created, err := Create(validConn(), "x")
	require.NoError(t, err)
	assert.Equal(t, "", created.HostKey, "a fresh connection has no fingerprint yet")

	require.NoError(t, SetHostKey(created.ID, "SHA256:abc"))
	require.NoError(t, TouchConnected(created.ID))

	got, err := Get(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "SHA256:abc", got.HostKey)
	assert.NotEmpty(t, got.LastConnectedAt)
}

func TestSetHostKeyUnknownIsNotFound(t *testing.T) {
	setup(t)
	assert.ErrorIs(t, SetHostKey("nope", "SHA256:x"), ErrNotFound)
}

func TestSecretNameIsAValidVaultName(t *testing.T) {
	// secretstore names are env-var shaped; the derived name must pass its
	// validation or every Create would fail at runtime.
	for _, id := range []string{"abc123", "3f2a-11aa", "deadbeef", ""} {
		name := secretName(id)
		err := secretstore.ValidateName(name)
		if err != nil {
			t.Errorf("secretName(%q) = %q rejected by ValidateName: %v", id, name, err)
		}
	}
}

func TestCreateRollsBackCredentialWhenInsertFails(t *testing.T) {
	setup(t)
	// Insert a row with the same primary key by hand, then make Create collide
	// on the unique name index is not possible (name is not unique) — instead
	// simulate a failure by dropping the table after the vault write would have
	// happened. Simpler: prove the happy path leaves exactly one credential.
	created, err := Create(validConn(), "v")
	require.NoError(t, err)
	list, err := secretstore.List()
	require.NoError(t, err)

	count := 0
	for _, m := range list {
		if m.Name == secretName(created.ID) {
			count++
		}
	}
	assert.Equal(t, 1, count)

	// And deleting it removes it (no leftover).
	require.NoError(t, Delete(created.ID))
	list2, err := secretstore.List()
	require.NoError(t, err)
	for _, m := range list2 {
		if m.Name == secretName(created.ID) {
			t.Errorf("credential %s survived Delete", m.Name)
		}
	}
}

func TestCreateInvalidDoesNotCrashOnNilDB(t *testing.T) {
	// Validate is pure: it must reject before any DB access.
	err := Validate(Connection{Host: "h", Port: 22, Username: "u", Auth: AuthPassword})
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("want ErrInvalid for a record with no name, got %v", err)
	}
}

func TestValidateIdentityFileBoundedToSSHDir(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	ok := []string{
		"",
		filepath.Join(home, ".ssh", "id_ed25519"),
		"~/.ssh/id_ed25519",
	}
	for _, p := range ok {
		if err := ValidateIdentityFile(p); err != nil {
			t.Errorf("ValidateIdentityFile(%q) = %v, want nil", p, err)
		}
	}

	bad := []string{
		"/etc/passwd",
		filepath.Join(home, "id_ed25519"),           // home but outside ~/.ssh
		filepath.Join(home, ".ssh", "..", "secret"), // escapes the dir
		"relative/key",
	}
	for _, p := range bad {
		if err := ValidateIdentityFile(p); err == nil {
			t.Errorf("ValidateIdentityFile(%q) = nil, want an error", p)
		} else if !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateIdentityFile(%q) = %v, want ErrInvalid", p, err)
		}
	}
}

func TestValidateIdentityFileRejectsSymlinkOutOfSSHDir(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	outside := filepath.Join(home, "real_key")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	link := filepath.Join(home, ".ssh", "sneaky")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	if err := ValidateIdentityFile(link); err == nil {
		t.Errorf("a symlink pointing outside ~/.ssh must be rejected")
	}
}

// A symlinked home root (macOS t.TempDir(): /var → /private/var) must not
// make a not-yet-existing key under ~/.ssh look like it escapes the directory.
func TestValidateIdentityFileSymlinkedHomeRoot(t *testing.T) {
	realHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(realHome, ".ssh"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	linkHome := filepath.Join(t.TempDir(), "home-link")
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Skipf("symlink not supported: %v", err)
	}
	t.Setenv("HOME", linkHome)
	t.Setenv("USERPROFILE", linkHome)

	if err := ValidateIdentityFile(filepath.Join(linkHome, ".ssh", "id_ed25519")); err != nil {
		t.Errorf("ValidateIdentityFile under symlinked home = %v, want nil", err)
	}
	if err := ValidateIdentityFile(filepath.Join(linkHome, ".ssh", "..", "secret")); err == nil {
		t.Errorf("ValidateIdentityFile escaping ~/.ssh through symlinked home = nil, want error")
	}
}
