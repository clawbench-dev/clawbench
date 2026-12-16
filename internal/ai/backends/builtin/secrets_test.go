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

	// No saved credentials: no tools, no scrubber.
	toolsOut, redact := attachSecrets(execPolicy)
	assert.Empty(t, toolsOut)
	assert.Nil(t, redact)

	require.NoError(t, secretstore.Create("API_KEY", "Call API", "sk-backend-secret-123456"))

	// Without exec: still nothing (secret_run/secret_http need exec reach).
	toolsOut, redact = attachSecrets(model.ToolPolicy{Allow: []string{model.CapFSRead}})
	assert.Empty(t, toolsOut)
	assert.Nil(t, redact)

	// With exec: the three credential tools plus a scrubber.
	toolsOut, redact = attachSecrets(execPolicy)
	names := make([]string, 0, len(toolsOut))
	for _, tl := range toolsOut {
		names = append(names, tl.Name())
	}
	assert.ElementsMatch(t, []string{"secret_list", "secret_http", "secret_run"}, names)
	require.NotNil(t, redact)
	assert.Equal(t, "token=[已隐藏:API_KEY]", redact("token=sk-backend-secret-123456"))
}
