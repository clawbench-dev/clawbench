package builtin

import (
	"database/sql"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/secretstore"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func setupSecretBackendTest(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(dbschema.SecretsDDL)
	require.NoError(t, err)
	restore := store.SetDBForTest(db, db)
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() {
		model.DataDir = origDataDir
		restore()
		_ = db.Close()
	})
}

func TestAttachSecrets_GatedByExecAndPresence(t *testing.T) {
	setupSecretBackendTest(t)
	execPolicy := model.ToolPolicy{Allow: []string{model.CapExec}}

	// Without exec: no credential tools at all (secret_run/secret_http need exec reach).
	toolsOut, redact, active := attachSecrets(model.ToolPolicy{Allow: []string{model.CapFSRead}})
	assert.Empty(t, toolsOut)
	assert.Nil(t, redact)
	assert.Nil(t, active)

	// With exec even before any credential exists: all four tools are present so
	// secret_list can report an empty vault and secret_request can ask the user.
	toolsOut, redact, active = attachSecrets(execPolicy)
	assert.NotNil(t, active)
	assert.False(t, active(), "no secrets yet: progress redaction is inactive")
	names := make([]string, 0, len(toolsOut))
	for _, tl := range toolsOut {
		names = append(names, tl.Name())
	}
	assert.ElementsMatch(t, []string{"secret_list", "secret_http", "secret_run", "secret_request"}, names)
	require.NotNil(t, redact)

	require.NoError(t, secretstore.Create("API_KEY", "Call API", "sk-backend-secret-123456"))
	toolsOut, redact, active = attachSecrets(execPolicy)
	assert.Len(t, toolsOut, 4)
	require.NotNil(t, redact)
	require.NotNil(t, active)
	assert.True(t, active())
	assert.Equal(t, "token=[已隐藏:API_KEY]", redact("token=sk-backend-secret-123456"))
}
