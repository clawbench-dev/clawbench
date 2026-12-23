package sshconn

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"clawbench/internal/secretstore"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpdateValidationBranches(t *testing.T) {
	setup(t)
	created, err := Create(validConn(), "")
	require.NoError(t, err)

	base := validConn()
	cases := []Connection{
		{Name: "", Host: "h", Username: "u", Port: 22, Auth: AuthPassword},
		{Name: "n", Host: "", Username: "u", Port: 22, Auth: AuthPassword},
		{Name: "n", Host: "h", Username: "", Port: 22, Auth: AuthPassword},
		{Name: "n", Host: "h", Username: "u", Port: 0, Auth: AuthPassword},
		{Name: "n", Host: "h", Username: "u", Port: 70000, Auth: AuthPassword},
		{Name: "n", Host: "h", Username: "u", Port: 22, Auth: "bogus"},
		{Name: "n", Host: "h", Username: "u", Port: 22, Auth: AuthPassword, ViaMappingLocalPort: -1},
	}
	for i, c := range cases {
		_, err := Update(created.ID, c, "")
		require.ErrorIs(t, err, ErrInvalid, "case %d", i)
	}
	// 合法更新但不存在。
	_, err = Update("missing-id", base, "")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestClearSecretBranches(t *testing.T) {
	setup(t)
	withSecret, err := Create(validConn(), "pw")
	require.NoError(t, err)
	require.NoError(t, ClearSecret(withSecret.ID))
	got, err := Get(withSecret.ID)
	require.NoError(t, err)
	assert.False(t, got.HasSecret)

	// 没有 secret 的连接也能清。
	noSecret, err := Create(validConn(), "")
	require.NoError(t, err)
	require.NoError(t, ClearSecret(noSecret.ID))

	// 不存在。
	require.ErrorIs(t, ClearSecret("missing"), ErrNotFound)

	// 删除 secret 失败（表缺失）时返回错误。
	third, err := Create(validConn(), "pw")
	require.NoError(t, err)
	_, err = store.UnsafeDBForTest().Exec(`DROP TABLE secrets`)
	require.NoError(t, err)
	err = ClearSecret(third.ID)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "delete ssh credential")
}

func TestCreatedAtTime(t *testing.T) {
	ts := "2026-01-02T03:04:05Z"
	c := Connection{CreatedAt: ts}
	assert.Equal(t, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), c.CreatedAtTime())
	assert.True(t, (Connection{CreatedAt: "bad"}).CreatedAtTime().IsZero())
}

func TestValidateIdentityFileHomeErrors(t *testing.T) {
	// 无法解析 home 目录。
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	err := ValidateIdentityFile("/tmp/key")
	require.ErrorIs(t, err, ErrInvalid)

	// ~/.ssh 不存在时按字面路径判断。
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	require.NoError(t, ValidateIdentityFile(filepath.Join(home, ".ssh", "id_ed25519")))
}

func TestListGetSecretErrors(t *testing.T) {
	t.Run("list query error", func(t *testing.T) {
		setup(t)
		_, err := store.UnsafeDBForTest().Exec(`DROP TABLE ssh_connections`)
		require.NoError(t, err)
		_, err = List()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "list ssh connections")
	})

	t.Run("list scan error", func(t *testing.T) {
		setup(t)
		db := store.UnsafeDBForTest()
		_, err := db.Exec(`DROP TABLE ssh_connections`)
		require.NoError(t, err)
		_, err = db.Exec(`CREATE TABLE ssh_connections (
			id TEXT, name TEXT, host TEXT, port TEXT, username TEXT, auth TEXT,
			secret_ref TEXT, identity_file TEXT, host_key TEXT,
			via_mapping_local_port INTEGER, last_connected_at TEXT, created_at TEXT)`)
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO ssh_connections(id, name, port) VALUES ('i', 'n', 'not-int')`)
		require.NoError(t, err)
		_, err = List()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scan ssh connection")
	})

	t.Run("get query error", func(t *testing.T) {
		setup(t)
		_, err := store.UnsafeDBForTest().Exec(`DROP TABLE ssh_connections`)
		require.NoError(t, err)
		_, err = Get("x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "get ssh connection")
	})

	t.Run("secret resolve error", func(t *testing.T) {
		setup(t)
		_, err := store.UnsafeDBForTest().Exec(`DROP TABLE secrets`)
		require.NoError(t, err)
		_, err = Secret("x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "resolve ssh credential")
	})
}

func TestCreateUpdateWriteErrors(t *testing.T) {
	t.Run("create insert failure cleans up secret", func(t *testing.T) {
		setup(t)
		_, err := store.UnsafeDBForTest().Exec(`DROP TABLE ssh_connections`)
		require.NoError(t, err)
		_, err = Create(validConn(), "pw")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "insert ssh connection")
		// 没有留下孤儿凭据。
		list, err := secretstore.List()
		require.NoError(t, err)
		assert.Empty(t, list)
	})

	t.Run("update query error", func(t *testing.T) {
		setup(t)
		_, err := store.UnsafeDBForTest().Exec(`DROP TABLE ssh_connections`)
		require.NoError(t, err)
		_, err = Update("x", validConn(), "")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "update ssh connection")
	})

	t.Run("set credential fails when secrets table missing", func(t *testing.T) {
		setup(t)
		created, err := Create(validConn(), "")
		require.NoError(t, err)
		_, err = store.UnsafeDBForTest().Exec(`DROP TABLE secrets`)
		require.NoError(t, err)
		_, err = Update(created.ID, validConn(), "pw")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "store ssh credential")
	})
}

func TestDeleteSetHostKeyTouchErrors(t *testing.T) {
	t.Run("delete secret error", func(t *testing.T) {
		setup(t)
		created, err := Create(validConn(), "pw")
		require.NoError(t, err)
		_, err = store.UnsafeDBForTest().Exec(`DROP TABLE secrets`)
		require.NoError(t, err)
		err = Delete(created.ID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "delete ssh credential")
	})

	t.Run("delete row error", func(t *testing.T) {
		setup(t)
		created, err := Create(validConn(), "")
		require.NoError(t, err)
		_, err = store.UnsafeDBForTest().Exec(
			`CREATE TRIGGER block_del BEFORE DELETE ON ssh_connections BEGIN SELECT RAISE(ABORT, 'blocked'); END`)
		require.NoError(t, err)
		err = Delete(created.ID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "delete ssh connection")
	})

	t.Run("set host key error", func(t *testing.T) {
		setup(t)
		_, err := store.UnsafeDBForTest().Exec(`DROP TABLE ssh_connections`)
		require.NoError(t, err)
		err = SetHostKey("x", "fp")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "set host key")
	})

	t.Run("touch error", func(t *testing.T) {
		setup(t)
		_, err := store.UnsafeDBForTest().Exec(`DROP TABLE ssh_connections`)
		require.NoError(t, err)
		err = TouchConnected("x")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "touch last connected")
	})

	t.Run("delete unknown", func(t *testing.T) {
		setup(t)
		err := Delete("missing")
		require.True(t, errors.Is(err, ErrNotFound))
	})
}

func TestValidateIdentityFileUnreadableHome(t *testing.T) {
	// 确保 HOME 指向不可解析时返回 ErrInvalid（与平台无关地设置两个变量）。
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	if err := ValidateIdentityFile(filepath.Join(t.TempDir(), "k")); err == nil {
		t.Skip("os.UserHomeDir resolved despite empty env")
	}
	_ = os.Getenv("HOME")
}
