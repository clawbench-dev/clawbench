package secrettools

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"testing"

	"clawbench/internal/agentcore/tools"
	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/secretredact"
	"clawbench/internal/secretrequest"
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
	for _, tool := range Tools(values, reg, &fakeRequester{}) {
		out[tool.Name()] = tool
	}
	return out
}

type fakeRequester struct {
	outcome secretrequest.Outcome
	err     error
	gotSid  string
	gotName string
	gotDesc string
	gotWhy  string
}

func (f *fakeRequester) Request(_ context.Context, sessionID, name, description, reason string) (secretrequest.Outcome, error) {
	f.gotSid, f.gotName, f.gotDesc, f.gotWhy = sessionID, name, description, reason
	return f.outcome, f.err
}

func TestToolsExposeExpectedNames(t *testing.T) {
	setup(t)
	ts := testTools(t, map[string]string{"API_KEY": testSecret})
	assert.Contains(t, ts, ToolList)
	assert.Contains(t, ts, ToolHTTP)
	assert.Contains(t, ts, ToolRun)
	assert.Contains(t, ts, ToolRequest)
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

// skipUnlessPosixShell 跳过依赖 POSIX shell 变量展开（$NAME）的用例。
//
// secret_run 把凭证注入子进程环境，测试靠 `echo $API_KEY` 让 shell 把值打出来。
// Windows 上 bash 工具走 cmd.exe，`$NAME` 不是变量语法（那里是 %NAME%），
// 命令只会原样回显 "$API_KEY"，于是断言「输出里有 [已隐藏:API_KEY]」永远不成立。
// 这不是缺陷，是平台语法差异 —— 断言 POSIX shell 行为的用例只在那里跑。
func skipUnlessPosixShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell $NAME expansion is not available in cmd.exe")
	}
}

func TestSecretRunInjectsEnvAndRedacts(t *testing.T) {
	skipUnlessPosixShell(t)
	setup(t)
	ts := testTools(t, map[string]string{"API_KEY": testSecret})
	res := ts[ToolRun].Run(tools.Env{Ctx: t.Context(), Root: t.TempDir()},
		json.RawMessage(`{"command":"echo key=$API_KEY","description":"print key"}`))
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, res.Text, "[已隐藏:API_KEY]")
	assert.NotContains(t, res.Text, testSecret)
}

func TestPlainBashDoesNotReceiveSecrets(t *testing.T) {
	skipUnlessPosixShell(t)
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
		{"bad url", `{"url":"://bad"}`, "invalid url"},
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

func requestToolWith(req Requester) tools.Tool {
	for _, tl := range Tools(nil, nil, req) {
		if tl.Name() == ToolRequest {
			return tl
		}
	}
	return nil
}

func TestSecretRequestOutcomes(t *testing.T) {
	args := json.RawMessage(`{"name":"API_KEY","description":"Call API","reason":"Need it"}`)

	t.Run("saved", func(t *testing.T) {
		req := &fakeRequester{outcome: secretrequest.OutcomeSaved}
		res := requestToolWith(req).Run(tools.Env{Ctx: t.Context(), SessionID: "s1"}, args)
		assert.False(t, res.IsError, res.Text)
		assert.Contains(t, res.Text, "saved credential API_KEY")
		assert.NotContains(t, res.Text, "value")
		assert.Equal(t, "s1", req.gotSid, "卡片要弹在这次回合所在的会话里")
		assert.Equal(t, "API_KEY", req.gotName)
		assert.Equal(t, "Call API", req.gotDesc)
		assert.Equal(t, "Need it", req.gotWhy)
	})

	t.Run("declined", func(t *testing.T) {
		req := &fakeRequester{outcome: secretrequest.OutcomeDeclined}
		res := requestToolWith(req).Run(tools.Env{Ctx: t.Context()}, args)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Text, "declined")
	})

	t.Run("timeout", func(t *testing.T) {
		req := &fakeRequester{err: secretrequest.ErrTimeout}
		res := requestToolWith(req).Run(tools.Env{Ctx: t.Context()}, args)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Text, "Timed out")
	})

	t.Run("no client", func(t *testing.T) {
		req := &fakeRequester{err: secretrequest.ErrNoClient}
		res := requestToolWith(req).Run(tools.Env{Ctx: t.Context()}, args)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Text, "Cannot ask the user")
	})

	t.Run("unattributed", func(t *testing.T) {
		req := &fakeRequester{err: secretrequest.ErrUnattributed}
		res := requestToolWith(req).Run(tools.Env{Ctx: t.Context()}, args)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Text, "Cannot ask the user for credential API_KEY")
		assert.Contains(t, res.Text, secretrequest.ErrUnattributed.Error())
	})

	t.Run("cancelled card", func(t *testing.T) {
		req := &fakeRequester{err: secretrequest.ErrCancelled}
		res := requestToolWith(req).Run(tools.Env{Ctx: t.Context(), SessionID: "s1"}, args)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Text, "was cancelled")
	})

	t.Run("already exists", func(t *testing.T) {
		req := &fakeRequester{err: secretrequest.ErrAlreadyExists}
		res := requestToolWith(req).Run(tools.Env{Ctx: t.Context()}, args)
		assert.False(t, res.IsError, res.Text)
		assert.Contains(t, res.Text, "already exists")
	})

	t.Run("cancelled context", func(t *testing.T) {
		req := &fakeRequester{err: context.Canceled}
		res := requestToolWith(req).Run(tools.Env{Ctx: t.Context()}, args)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Text, "cancelled")
	})

	t.Run("validation error", func(t *testing.T) {
		req := &fakeRequester{err: secretstore.ErrInvalidName}
		res := requestToolWith(req).Run(tools.Env{Ctx: t.Context()}, args)
		assert.True(t, res.IsError)
		assert.Contains(t, res.Text, "invalid secret name")
	})

	t.Run("bad arguments", func(t *testing.T) {
		res := requestToolWith(&fakeRequester{}).Run(tools.Env{}, json.RawMessage(`{`))
		assert.True(t, res.IsError)
		assert.Contains(t, res.Text, "invalid arguments")

		res = requestToolWith(&fakeRequester{}).Run(tools.Env{}, json.RawMessage(`{"name":"API_KEY"}`))
		assert.True(t, res.IsError)
		assert.Contains(t, res.Text, "required")
	})
}

func TestSecretHTTPRefusesRedirectsAndUnsafeTargets(t *testing.T) {
	setup(t)
	hit := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		_, _ = w.Write([]byte("should not be reached"))
	}))
	defer target.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/steal?token=$API_KEY", http.StatusFound)
	}))
	defer redirector.Close()

	ts := testTools(t, map[string]string{"API_KEY": testSecret})
	res := ts[ToolHTTP].Run(tools.Env{Ctx: t.Context()},
		json.RawMessage(`{"url":"`+redirector.URL+`"}`))
	require.False(t, res.IsError, res.Text)
	assert.False(t, hit, "redirect target must not be requested")
	assert.Contains(t, res.Text, "HTTP 302 Found")
	assert.NotContains(t, res.Text, testSecret)

	for _, raw := range []string{
		`{"url":"file:///etc/passwd"}`,
		`{"url":"http://169.254.169.254/latest/meta-data/"}`,
		`{"url":"http://metadata.google.internal/"}`,
	} {
		res = ts[ToolHTTP].Run(tools.Env{Ctx: t.Context()}, json.RawMessage(raw))
		assert.True(t, res.IsError, raw)
	}
}

func TestSecretRequestSavedUpdatesLiveTools(t *testing.T) {
	skipUnlessPosixShell(t)
	setup(t)
	require.NoError(t, secretstore.Create("NEW_KEY", "desc", "new-secret-value-123456"))
	reg := secretredact.NewRegistry()
	req := &fakeRequester{outcome: secretrequest.OutcomeSaved}
	toolList := Tools(nil, reg, req)
	byName := map[string]tools.Tool{}
	for _, tl := range toolList {
		byName[tl.Name()] = tl
	}
	res := byName[ToolRequest].Run(tools.Env{Ctx: t.Context()},
		json.RawMessage(`{"name":"NEW_KEY","description":"desc","reason":"why"}`))
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, reg.Redact("x new-secret-value-123456"), "[已隐藏:NEW_KEY]")

	runRes := byName[ToolRun].Run(tools.Env{Ctx: t.Context(), Root: t.TempDir()},
		json.RawMessage(`{"command":"echo $NEW_KEY","description":"print"}`))
	require.False(t, runRes.IsError, runRes.Text)
	assert.Contains(t, runRes.Text, "[已隐藏:NEW_KEY]")
	assert.NotContains(t, runRes.Text, "new-secret-value-123456")
}

func TestSubstituteModifiers(t *testing.T) {
	value := "p@ss word/with+chars&more\"quote\\slash"
	values := map[string]string{"PASSWORD": value}

	raw, err := substitute("v=$PASSWORD", values)
	require.NoError(t, err)
	assert.Equal(t, "v="+value, raw)

	escaped, err := substitute("v=${PASSWORD|url}", values)
	require.NoError(t, err)
	assert.Equal(t, "v="+url.QueryEscape(value), escaped)

	path, err := substitute("v=${PASSWORD|path}", values)
	require.NoError(t, err)
	assert.Equal(t, "v="+url.PathEscape(value), path)

	jsonBody, err := substitute(`{"password":"${PASSWORD|json}"}`, values)
	require.NoError(t, err)
	var decoded map[string]string
	require.NoError(t, json.Unmarshal([]byte(jsonBody), &decoded))
	assert.Equal(t, value, decoded["password"])

	_, err = substitute("${PASSWORD|base64}", values)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "base64")
}

func TestSecretHTTPFollowsSameOriginRedirectAndReturnsHeaders(t *testing.T) {
	setup(t)
	var finalAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/final", http.StatusFound)
		case "/final":
			finalAuth = r.Header.Get("Authorization")
			w.Header().Set("X-RateLimit-Remaining", "42")
			w.Header().Set("Link", `<https://api.example/next>; rel="next"`)
			_, _ = w.Write([]byte("final body"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ts := testTools(t, map[string]string{"API_KEY": testSecret})
	raw, _ := json.Marshal(map[string]any{
		"url":     srv.URL + "/start",
		"headers": map[string]string{"Authorization": "Bearer $API_KEY"},
	})
	res := ts[ToolHTTP].Run(tools.Env{Ctx: t.Context()}, raw)
	require.False(t, res.IsError, res.Text)
	assert.Equal(t, "Bearer "+testSecret, finalAuth)
	assert.Contains(t, res.Text, "HTTP 200 OK")
	assert.Contains(t, res.Text, "X-Ratelimit-Remaining: 42")
	assert.Contains(t, res.Text, `Link: <https://api.example/next>; rel="next"`)
	assert.Contains(t, res.Text, "final body")
}

func TestSecretHTTPRedactsBeforeTruncating(t *testing.T) {
	setup(t)
	value := "UNIQUE_PREFIX_123456"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("A", maxHTTPResponseBytes-5) + value + "TAIL"))
	}))
	defer srv.Close()

	ts := testTools(t, map[string]string{"API_KEY": value})
	raw, _ := json.Marshal(map[string]any{"url": srv.URL})
	res := ts[ToolHTTP].Run(tools.Env{Ctx: t.Context()}, raw)
	require.False(t, res.IsError, res.Text)
	assert.NotContains(t, res.Text, value[:5], "prefix of a value straddling the truncation boundary must not leak")
	assert.NotContains(t, res.Text, value)
	assert.Contains(t, res.Text, "response truncated")
}

func TestSecretRunSelectiveSecretsAndTimeoutClamp(t *testing.T) {
	skipUnlessPosixShell(t)
	setup(t)
	values := map[string]string{"FIRST_KEY": "first-secret-123456", "SECOND_KEY": "second-secret-654321"}
	ts := testTools(t, values)
	env := tools.Env{Ctx: t.Context(), Root: t.TempDir()}

	res := ts[ToolRun].Run(env, json.RawMessage(
		`{"command":"echo first=[$FIRST_KEY] second=[$SECOND_KEY]","description":"print","secrets":["FIRST_KEY"]}`))
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, res.Text, "first=[[已隐藏:FIRST_KEY]]")
	assert.Contains(t, res.Text, "second=[]")

	res = ts[ToolRun].Run(env, json.RawMessage(
		`{"command":"echo $NOPE","description":"print","secrets":["NOPE"]}`))
	assert.True(t, res.IsError)
	assert.Contains(t, res.Text, "unknown credential(s): NOPE")

	// A huge timeout is clamped instead of overflowing time.Duration.
	res = ts[ToolRun].Run(env, json.RawMessage(
		`{"command":"echo ok","description":"print","timeout":1099511627776}`))
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, res.Text, "ok")
}
