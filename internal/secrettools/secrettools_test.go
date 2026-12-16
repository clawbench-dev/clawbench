package secrettools

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/agentcore/tools"
	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/secretredact"
	"clawbench/internal/secretstore"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

const testSecret = "sk-secret-value-123456"

func setup(t *testing.T) {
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

func testTools(t *testing.T, values map[string]string) map[string]tools.Tool {
	t.Helper()
	reg := secretredact.NewRegistry()
	reg.RegisterAll(values)
	out := make(map[string]tools.Tool)
	for _, tool := range Tools(values, reg) {
		out[tool.Name()] = tool
	}
	return out
}

func TestToolsExposeExpectedNames(t *testing.T) {
	setup(t)
	ts := testTools(t, map[string]string{"API_KEY": testSecret})
	assert.Contains(t, ts, ToolList)
	assert.Contains(t, ts, ToolHTTP)
	assert.Contains(t, ts, ToolRun)
}

func TestSecretListReturnsMetadataOnly(t *testing.T) {
	setup(t)
	require.NoError(t, secretstore.Create("API_KEY", "Call OpenAI", testSecret))
	require.NoError(t, secretstore.Create("DB_PASSWORD", "Prod read-only", "db-pass-987654"))

	ts := testTools(t, map[string]string{"API_KEY": testSecret})
	res := ts[ToolList].Run(tools.Env{}, json.RawMessage(`{}`))
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, res.Text, "API_KEY: Call OpenAI")
	assert.Contains(t, res.Text, "DB_PASSWORD: Prod read-only")
	assert.NotContains(t, res.Text, testSecret)
	assert.NotContains(t, res.Text, "db-pass-987654")
}

func TestSecretHTTPSubstitutesAndRedacts(t *testing.T) {
	setup(t)
	var gotAuth, gotBody, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		// Echo the credential back to verify response scrubbing.
		_, _ = fmt.Fprintf(w, "auth=%s body=%s", gotAuth, gotBody)
	}))
	defer srv.Close()

	ts := testTools(t, map[string]string{"API_KEY": testSecret})
	args := map[string]any{
		"method":  "POST",
		"url":     srv.URL + "/v1/$API_KEY",
		"headers": map[string]string{"Authorization": "Bearer $API_KEY"},
		"body":    `{"key":"${API_KEY}"}`,
	}
	raw, _ := json.Marshal(args)
	res := ts[ToolHTTP].Run(tools.Env{Ctx: t.Context()}, raw)
	require.False(t, res.IsError, res.Text)

	assert.Equal(t, "Bearer "+testSecret, gotAuth)
	assert.Equal(t, "/v1/"+testSecret, gotPath)
	assert.Equal(t, `{"key":"`+testSecret+`"}`, gotBody)
	assert.Contains(t, res.Text, "HTTP 200")
	assert.Contains(t, res.Text, "[已隐藏:API_KEY]")
	assert.NotContains(t, res.Text, testSecret)
}

func TestSecretHTTPUnknownPlaceholderFails(t *testing.T) {
	setup(t)
	ts := testTools(t, map[string]string{"API_KEY": testSecret})
	res := ts[ToolHTTP].Run(tools.Env{}, json.RawMessage(`{"url":"https://example.invalid/$MISSING_KEY"}`))
	assert.True(t, res.IsError)
	assert.Contains(t, res.Text, "MISSING_KEY")
	assert.NotContains(t, res.Text, testSecret)
}

func TestSecretRunInjectsEnvAndRedacts(t *testing.T) {
	setup(t)
	ts := testTools(t, map[string]string{"API_KEY": testSecret})
	res := ts[ToolRun].Run(tools.Env{Ctx: t.Context(), Root: t.TempDir()},
		json.RawMessage(`{"command":"echo key=$API_KEY","description":"print key"}`))
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, res.Text, "[已隐藏:API_KEY]")
	assert.NotContains(t, res.Text, testSecret)
}

func TestPlainBashDoesNotReceiveSecrets(t *testing.T) {
	setup(t)
	values := map[string]string{"SECRETTEST_KEY_XYZ": testSecret}
	ts := testTools(t, values)
	// Secret run works...
	res := ts[ToolRun].Run(tools.Env{Ctx: t.Context(), Root: t.TempDir()},
		json.RawMessage(`{"command":"echo val=$SECRETTEST_KEY_XYZ","description":"print"}`))
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, res.Text, "[已隐藏:SECRETTEST_KEY_XYZ]")

	// ...while the ordinary bash tool has no such variable.
	plain := tools.BashTool{}.Run(tools.Env{Ctx: t.Context(), Root: t.TempDir()},
		json.RawMessage(`{"command":"echo val=[$SECRETTEST_KEY_XYZ]","description":"print"}`))
	require.False(t, plain.IsError, plain.Text)
	assert.NotContains(t, plain.Text, testSecret)
	assert.Contains(t, plain.Text, "val=[]")
}

func TestSecretRunSkipsInvalidNames(t *testing.T) {
	setup(t)
	ts := testTools(t, map[string]string{"BAD-NAME": testSecret})
	res := ts[ToolRun].Run(tools.Env{Ctx: t.Context(), Root: t.TempDir()},
		json.RawMessage(`{"command":"env","description":"list env"}`))
	require.False(t, res.IsError, res.Text)
	assert.False(t, strings.Contains(res.Text, "BAD-NAME="+testSecret))
}

func TestSecretHTTPErrorBranches(t *testing.T) {
	setup(t)
	ts := testTools(t, map[string]string{"API_KEY": testSecret})

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"invalid json", `{`, "invalid arguments"},
		{"empty url", `{"url":"  "}`, "url is required"},
		{"bad url", `{"url":"://bad"}`, "could not build request"},
		{"unknown in header", `{"url":"https://example.invalid","headers":{"X-Key":"$NOPE"}}`, "NOPE"},
		{"unknown in body", `{"url":"https://example.invalid","body":"k=$NOPE"}`, "NOPE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := ts[ToolHTTP].Run(tools.Env{Ctx: t.Context()}, json.RawMessage(tc.raw))
			assert.True(t, res.IsError)
			assert.Contains(t, res.Text, tc.want)
			assert.NotContains(t, res.Text, testSecret)
		})
	}
}

func TestSecretListErrorSurfaces(t *testing.T) {
	// A database without the secrets table: listing must report an error rather
	// than pretending the vault is empty.
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	restore := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		restore()
		_ = db.Close()
	})
	ts := testTools(t, nil)
	res := ts[ToolList].Run(tools.Env{}, nil)
	assert.True(t, res.IsError)
	assert.Contains(t, res.Text, "could not list credentials")
}
