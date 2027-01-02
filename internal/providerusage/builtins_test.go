package providerusage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeTransport lets a test answer requests that would otherwise hit a
// hard-coded https endpoint (Claude / Codex / CodeBuddy / OpenCode Go).
type fakeTransport struct {
	fn func(*http.Request) (*http.Response, error)
}

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f.fn(r) }

func fakeResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// withFakeHTTP swaps the default transport for the duration of the test.
func withFakeHTTP(t *testing.T, fn func(*http.Request) (*http.Response, error)) {
	t.Helper()
	orig := http.DefaultTransport
	http.DefaultTransport = fakeTransport{fn: fn}
	t.Cleanup(func() { http.DefaultTransport = orig })
}

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func clearCredentialEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	// os.UserHomeDir() reads USERPROFILE on Windows, not HOME: without this the
	// test would read the runner's real home and find its ~/.kimi credentials.
	t.Setenv("USERPROFILE", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "claude-empty"))
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex-empty"))
	t.Setenv("CODEBUDDY_CLI_AUTH_FILE", filepath.Join(dir, "no-auth-file"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "xdg-empty"))
	t.Setenv("OPENCODE_GO_API_KEY", "")
	t.Setenv("KIMI_API_KEY", "")
	return dir
}

func TestFlexFloatUnmarshal(t *testing.T) {
	cases := []struct {
		in      string
		want    float64
		wantErr bool
	}{
		{`null`, 0, false},
		{`""`, 0, false},
		{`"42.5%"`, 42.5, false},
		{`"1,234.5"`, 1234.5, false},
		{`12`, 12, false},
		{`"abc"`, 0, true},
	}
	for _, c := range cases {
		var f flexFloat
		err := json.Unmarshal([]byte(c.in), &f)
		if c.wantErr {
			assert.Error(t, err, c.in)
		} else {
			require.NoError(t, err, c.in)
			assert.Equal(t, c.want, float64(f), c.in)
		}
	}
	// A quoted "null" is not treated as null; it fails to parse.
	var f flexFloat
	assert.Error(t, json.Unmarshal([]byte(`"null"`), &f))

	assert.Nil(t, fptr(nil))
	assert.Nil(t, parsePercentFlex(nil))
	v := flexFloat(3.5)
	p := fptr(&v)
	require.NotNil(t, p)
	assert.Equal(t, 3.5, *p)
	p2 := parsePercentFlex(&v)
	require.NotNil(t, p2)
	assert.Equal(t, 3.5, *p2)
}

func TestHTTPJSON(t *testing.T) {
	// Successful GET with a body decoded into out.
	var gotUA, gotAccept, gotCT string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotAccept = r.Header.Get("Accept")
		gotCT = r.Header.Get("Content-Type")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	var out struct {
		OK bool `json:"ok"`
	}
	require.NoError(t, httpJSON(context.Background(), http.MethodGet, srv.URL, nil, nil, &out))
	assert.True(t, out.OK)
	assert.Equal(t, "ClawBench", gotUA)
	assert.Equal(t, "application/json", gotAccept)
	assert.Empty(t, gotCT, "no body means no Content-Type")

	// With a body, Content-Type is set.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCT = r.Header.Get("Content-Type")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv2.Close()
	require.NoError(t, httpJSON(context.Background(), http.MethodPost, srv2.URL, nil, []byte(`{}`), nil))
	assert.Equal(t, "application/json", gotCT)

	// HTTP error status, with a long body truncated.
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(strings.Repeat("x", 500)))
	}))
	defer srv3.Close()
	err := httpJSON(context.Background(), http.MethodGet, srv3.URL, nil, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "HTTP 400")

	// Invalid JSON body.
	srv4 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`not json`))
	}))
	defer srv4.Close()
	err = httpJSON(context.Background(), http.MethodGet, srv4.URL, nil, nil, &out)
	assert.Error(t, err)

	// Invalid URL.
	assert.Error(t, httpJSON(context.Background(), http.MethodGet, "://bad", nil, nil, nil))

	// Transport error.
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("dial fail")
	})
	assert.Error(t, httpJSON(context.Background(), http.MethodGet, "https://example.invalid/x", nil, nil, nil))
}

func TestReadJSONFile(t *testing.T) {
	dir := t.TempDir()
	good := writeFile(t, dir, "good.json", `{"a":1}`)
	var out struct {
		A int `json:"a"`
	}
	require.NoError(t, readJSONFile(good, &out))
	assert.Equal(t, 1, out.A)

	assert.Error(t, readJSONFile(filepath.Join(dir, "missing.json"), &out))

	bad := writeFile(t, dir, "bad.json", `not json`)
	assert.Error(t, readJSONFile(bad, &out))
}

func TestFindStringKey(t *testing.T) {
	var raw any
	require.NoError(t, json.Unmarshal([]byte(`{
		"outer":{"inner":{"accessToken":"  tok  "}},
		"list":[{"x":1},{"api_key":""},{"apiKey":"fromList"}]
	}`), &raw))
	assert.Equal(t, "fromList", findStringKey(raw, "apikey", "api_key"))
	assert.Equal(t, "tok", findStringKey(raw, "accessToken"))
	assert.Equal(t, "", findStringKey(raw, "nope"))
	assert.Equal(t, "", findStringKey(nil, "x"))
}

func TestClaudeAccessToken(t *testing.T) {
	clearCredentialEnv(t)
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)

	// Missing file.
	assert.Equal(t, "", claudeAccessToken())

	// Nested claudeAiOauth wins.
	writeFile(t, dir, ".credentials.json", `{"claudeAiOauth":{"accessToken":"nested"}}`)
	assert.Equal(t, "nested", claudeAccessToken())

	// Top-level fallback.
	writeFile(t, dir, ".credentials.json", `{"accessToken":"top"}`)
	assert.Equal(t, "top", claudeAccessToken())

	// Empty -> empty.
	writeFile(t, dir, ".credentials.json", `{}`)
	assert.Equal(t, "", claudeAccessToken())
}

func TestCodexCredentials(t *testing.T) {
	clearCredentialEnv(t)
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)

	tok, acct := codexCredentials()
	assert.Equal(t, "", tok)
	assert.Equal(t, "", acct)

	writeFile(t, dir, "auth.json", `{"tokens":{"access_token":"at","account_id":"aid"}}`)
	tok, acct = codexCredentials()
	assert.Equal(t, "at", tok)
	assert.Equal(t, "aid", acct)

	writeFile(t, dir, "auth.json", `{"OPENAI_API_KEY":"sk-key"}`)
	tok, acct = codexCredentials()
	assert.Equal(t, "sk-key", tok)
	assert.Equal(t, "", acct)
}

func TestCodeBuddyCredentials(t *testing.T) {
	dir := clearCredentialEnv(t)
	// Missing file.
	_, _, _, err := codeBuddyCredentials()
	assert.Error(t, err)

	// Token present but domain not allowed.
	auth := filepath.Join(dir, "cb.json")
	t.Setenv("CODEBUDDY_CLI_AUTH_FILE", auth)
	writeFile(t, dir, "cb.json", `{"auth":{"accessToken":"t","domain":"evil.example.com"}}`)
	_, _, _, err = codeBuddyCredentials()
	assert.Error(t, err)

	// Token present but empty domain.
	writeFile(t, dir, "cb.json", `{"auth":{"accessToken":"t","domain":""}}`)
	_, _, _, err = codeBuddyCredentials()
	assert.Error(t, err)

	// No token.
	writeFile(t, dir, "cb.json", `{"auth":{"domain":"codebuddy.cn"}}`)
	_, _, _, err = codeBuddyCredentials()
	assert.Error(t, err)

	// Valid domain and token.
	writeFile(t, dir, "cb.json", `{"auth":{"accessToken":"t","domain":"x.codebuddy.cn"},"account":{"nickname":"nick"}}`)
	tok, domain, account, err := codeBuddyCredentials()
	require.NoError(t, err)
	assert.Equal(t, "t", tok)
	assert.Equal(t, "x.codebuddy.cn", domain)
	assert.Equal(t, "nick", account)

	// XDG_DATA_HOME default path is used when CODEBUDDY_CLI_AUTH_FILE is empty.
	t.Setenv("CODEBUDDY_CLI_AUTH_FILE", "")
	xdg := filepath.Join(dir, "xdg")
	t.Setenv("XDG_DATA_HOME", xdg)
	writeFile(t, xdg, filepath.Join("CodeBuddyExtension", "Data", "Public", "auth", "Tencent-Cloud.coding-copilot.info"),
		`{"auth":{"accessToken":"x","domain":"workbuddy.ai"}}`)
	tok, _, _, err = codeBuddyCredentials()
	require.NoError(t, err)
	assert.Equal(t, "x", tok)
}

func TestCodeBuddyDomainAllowed(t *testing.T) {
	assert.True(t, codeBuddyDomainAllowed("codebuddy.cn"))
	assert.True(t, codeBuddyDomainAllowed("sub.codebuddy.cn"))
	assert.True(t, codeBuddyDomainAllowed("workbuddy.ai"))
	assert.True(t, codeBuddyDomainAllowed("copilot.qq.com"))
	assert.False(t, codeBuddyDomainAllowed(""))
	assert.False(t, codeBuddyDomainAllowed("notcodebuddy.cn"))
	assert.False(t, codeBuddyDomainAllowed("example.com"))
}

func TestOpenCodeGoKey(t *testing.T) {
	dir := clearCredentialEnv(t)
	assert.Equal(t, "", openCodeGoKey())

	// Env var wins.
	t.Setenv("OPENCODE_GO_API_KEY", " envkey ")
	assert.Equal(t, "envkey", openCodeGoKey())
	t.Setenv("OPENCODE_GO_API_KEY", "")

	// auth.json under XDG_DATA_HOME/opencode.
	xdg := filepath.Join(dir, "xdg-oc")
	t.Setenv("XDG_DATA_HOME", xdg)
	writeFile(t, xdg, filepath.Join("opencode", "auth.json"), `{"opencode-go":{"key":"oc-go"}}`)
	assert.Equal(t, "oc-go", openCodeGoKey())

	writeFile(t, xdg, filepath.Join("opencode", "auth.json"), `{"opencode":{"key":"oc"}}`)
	assert.Equal(t, "oc", openCodeGoKey())

	writeFile(t, xdg, filepath.Join("opencode", "auth.json"), `{"other":{"key":"no"}}`)
	assert.Equal(t, "", openCodeGoKey())
}

func TestKimiKey(t *testing.T) {
	dir := clearCredentialEnv(t)
	assert.Equal(t, "", kimiKey())

	t.Setenv("KIMI_API_KEY", "env-kimi")
	assert.Equal(t, "env-kimi", kimiKey())
	t.Setenv("KIMI_API_KEY", "")

	writeFile(t, dir, filepath.Join(".kimi", "credentials", "kimi-code.json"), `{"access_token":"file-kimi"}`)
	assert.Equal(t, "file-kimi", kimiKey())
}

func TestAPIKeyFor(t *testing.T) {
	t.Setenv("TEST_USAGE_ENV_A", "")
	t.Setenv("TEST_USAGE_ENV_B", "fromB")

	assert.Equal(t, "secret", apiKeyFor(Monitor{Secret: "secret"}, "TEST_USAGE_ENV_A", "TEST_USAGE_ENV_B"))
	assert.Equal(t, "fromB", apiKeyFor(Monitor{}, "TEST_USAGE_ENV_A", "TEST_USAGE_ENV_B"))
	assert.Equal(t, "", apiKeyFor(Monitor{}, "TEST_USAGE_ENV_A"))
}

func TestDetectBuiltin(t *testing.T) {
	dir := clearCredentialEnv(t)

	// All not detected by default.
	for _, id := range []string{ProviderClaude, ProviderCodex, ProviderCodeBuddy, ProviderOpenCodeGo, ProviderKimi} {
		ok, hint := detectBuiltin(id)
		assert.False(t, ok, id)
		assert.NotEmpty(t, hint, id)
	}

	// Claude.
	cdir := filepath.Join(dir, "claude")
	t.Setenv("CLAUDE_CONFIG_DIR", cdir)
	writeFile(t, cdir, ".credentials.json", `{"claudeAiOauth":{"accessToken":"t"}}`)
	ok, hint := detectBuiltin(ProviderClaude)
	assert.True(t, ok)
	assert.NotEmpty(t, hint)

	// Codex.
	codexDir := filepath.Join(dir, "codex")
	t.Setenv("CODEX_HOME", codexDir)
	writeFile(t, codexDir, "auth.json", `{"tokens":{"access_token":"t"}}`)
	ok, _ = detectBuiltin(ProviderCodex)
	assert.True(t, ok)

	// CodeBuddy.
	cb := filepath.Join(dir, "cb.json")
	t.Setenv("CODEBUDDY_CLI_AUTH_FILE", cb)
	writeFile(t, dir, "cb.json", `{"auth":{"accessToken":"t","domain":"codebuddy.cn"}}`)
	ok, _ = detectBuiltin(ProviderCodeBuddy)
	assert.True(t, ok)

	// OpenCode Go.
	t.Setenv("OPENCODE_GO_API_KEY", "k")
	ok, _ = detectBuiltin(ProviderOpenCodeGo)
	assert.True(t, ok)

	// Kimi.
	t.Setenv("KIMI_API_KEY", "k")
	ok, _ = detectBuiltin(ProviderKimi)
	assert.True(t, ok)

	// Unknown id -> false, empty hint.
	ok, hint = detectBuiltin("nope")
	assert.False(t, ok)
	assert.Equal(t, "", hint)
}

func TestListBuiltinProviders(t *testing.T) {
	clearCredentialEnv(t)
	list := ListBuiltinProviders()
	require.Len(t, list, 8)
	ids := map[string]bool{}
	for _, p := range list {
		ids[p.ID] = true
		assert.NotEmpty(t, p.Name)
		assert.NotEmpty(t, p.Description)
		if p.RequiresKey {
			assert.NotEmpty(t, p.Hint)
		} else if p.ID != ProviderCommand {
			assert.False(t, p.Detected)
			assert.NotEmpty(t, p.Hint)
		}
	}
	for _, want := range []string{
		ProviderClaude, ProviderCodex, ProviderCodeBuddy, ProviderOpenCodeGo,
		ProviderKimi, ProviderGLM, ProviderMiniMax, ProviderCommand,
	} {
		assert.True(t, ids[want], want)
	}
}

func TestFetchBuiltin_UnknownProvider(t *testing.T) {
	_, err := FetchBuiltin(context.Background(), Monitor{Provider: "nope"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown provider")
}

func TestFetchBuiltin_NormalizesOutput(t *testing.T) {
	// Kimi response that yields a window with no ResetsAt; FetchBuiltin should
	// fill MonitorID and FetchedAt and normalize.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"usage":{"limit":"100","used":"10"}}`))
	}))
	defer srv.Close()
	t.Setenv("KIMI_BASE_URL", srv.URL)
	snap, err := FetchBuiltin(context.Background(), Monitor{ID: 42, Provider: ProviderKimi, Secret: "k"})
	require.NoError(t, err)
	assert.Equal(t, int64(42), snap.MonitorID)
	assert.NotEmpty(t, snap.FetchedAt)
	require.NotNil(t, snap.Windows[WindowWeek])
	assert.Equal(t, "ok", snap.Windows[WindowWeek].Status)
}

func TestClaudeToWindow(t *testing.T) {
	assert.Nil(t, claudeToWindow(nil))
	assert.Nil(t, claudeToWindow(&claudeWindow{}))
	v := flexFloat(25)
	w := claudeToWindow(&claudeWindow{Utilization: &v, ResetsAt: "2027-01-01T00:00:00Z"})
	require.NotNil(t, w)
	assert.Equal(t, 25.0, *w.UsedPercent)
	assert.Equal(t, "2027-01-01T00:00:00Z", w.ResetsAt)
}

func TestFetchClaude_NoToken(t *testing.T) {
	clearCredentialEnv(t)
	_, err := fetchClaude(context.Background(), Monitor{Provider: ProviderClaude})
	assert.Error(t, err)
}

func TestFetchClaude_Response(t *testing.T) {
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		assert.Contains(t, r.URL.Path, "/api/oauth/usage")
		return fakeResponse(200, `{
			"five_hour":{"utilization":30,"resets_at":"2027-01-01T00:00:00Z"},
			"seven_day":{"utilization":60},
			"seven_day_opus":{"utilization":70},
			"seven_day_sonnet":{"utilization":40},
			"limits":[
				{"scope":{"model":{"display_name":"Opus"}},"percent":50},
				{"scope":{"model":{"display_name":"Fable"}},"percent":20,"resets_at":"2027-01-02T00:00:00Z"},
				{"scope":{"model":{"display_name":"Empty"}}},
				{"scope":{},"percent":10}
			]
		}`), nil
	})
	snap, err := fetchClaude(context.Background(), Monitor{Provider: ProviderClaude, Secret: "tok"})
	require.NoError(t, err)
	require.NotNil(t, snap.Windows[Window5h])
	assert.Equal(t, 30.0, *snap.Windows[Window5h].UsedPercent)
	require.NotNil(t, snap.Windows[WindowWeek])
	assert.Equal(t, 60.0, *snap.Windows[WindowWeek].UsedPercent)
	// Opus + Sonnet + Fable; "Opus" limit is deduped by name, Empty/nil-percent skipped.
	assert.Len(t, snap.Extras, 3)

	// HTTP error propagates.
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		return fakeResponse(500, "server boom"), nil
	})
	_, err = fetchClaude(context.Background(), Monitor{Provider: ProviderClaude, Secret: "tok"})
	assert.Error(t, err)
}

func TestFetchCodex_NoToken(t *testing.T) {
	clearCredentialEnv(t)
	_, err := fetchCodex(context.Background(), Monitor{Provider: ProviderCodex})
	assert.Error(t, err)
}

func TestFetchCodex_Response(t *testing.T) {
	dir := clearCredentialEnv(t)
	codexDir := filepath.Join(dir, "codex")
	t.Setenv("CODEX_HOME", codexDir)
	writeFile(t, codexDir, "auth.json", `{"tokens":{"access_token":"filetok","account_id":"acct"}}`)
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		assert.Equal(t, "acct", r.Header.Get("ChatGPT-Account-Id"))
		return fakeResponse(200, `{
			"plan_type":"plus",
			"rate_limit":{
				"primary_window":{"used_percent":10,"limit_window_seconds":18000,"reset_after_seconds":3600},
				"secondary_window":{"used_percent":20,"limit_window_seconds":604800,"reset_at":1700000000}
			},
			"additional_rate_limits":[
				{"limit_name":"Extra1","rate_limit":{"primary_window":{"used_percent":30,"limit_window_seconds":300}}},
				{"limit_name":"NoLimit","rate_limit":null}
			],
			"credits":{"has_credits":true,"unlimited":false,"balance":"12.5"}
		}`), nil
	})
	snap, err := fetchCodex(context.Background(), Monitor{Provider: ProviderCodex, Secret: "tok"})
	require.NoError(t, err)
	assert.Equal(t, "plus", snap.Plan)
	require.NotNil(t, snap.Windows[Window5h])
	assert.Equal(t, 10.0, *snap.Windows[Window5h].UsedPercent)
	require.NotNil(t, snap.Windows[WindowWeek])
	assert.Equal(t, 20.0, *snap.Windows[WindowWeek].UsedPercent)
	require.Len(t, snap.Extras, 1)
	assert.Equal(t, "Extra1", snap.Extras[0].Label)
	require.Len(t, snap.Balances, 1)
	assert.Equal(t, 12.5, *snap.Balances[0].Remaining)
	assert.Equal(t, "usd", snap.Balances[0].Unit)
}

func TestFetchCodex_404Fallback(t *testing.T) {
	calls := 0
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if strings.HasSuffix(r.URL.Path, "/codex/usage") {
			return fakeResponse(404, "not found"), nil
		}
		assert.True(t, strings.HasSuffix(r.URL.Path, "/wham/usage"))
		return fakeResponse(200, `{"plan_type":"free","rate_limit":{"primary_window":{"used_percent":5,"limit_window_seconds":18000}}}`), nil
	})
	snap, err := fetchCodex(context.Background(), Monitor{Provider: ProviderCodex, Secret: "tok"})
	require.NoError(t, err)
	assert.Equal(t, "free", snap.Plan)
	require.NotNil(t, snap.Windows[Window5h])
	assert.Equal(t, 5.0, *snap.Windows[Window5h].UsedPercent)
	assert.Equal(t, 2, calls)

	// Both attempts 404 -> error.
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		return fakeResponse(404, "nope"), nil
	})
	_, err = fetchCodex(context.Background(), Monitor{Provider: ProviderCodex, Secret: "tok"})
	assert.Error(t, err)

	// Non-404 error -> returned directly (no retry).
	calls = 0
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		calls++
		return fakeResponse(500, "boom"), nil
	})
	_, err = fetchCodex(context.Background(), Monitor{Provider: ProviderCodex, Secret: "tok"})
	assert.Error(t, err)
	assert.Equal(t, 1, calls)
}

func TestCodexToWindowAndKind(t *testing.T) {
	assert.Nil(t, codexToWindow(nil, time.Now()))
	assert.Nil(t, codexToWindow(&codexWindow{}, time.Now()))

	up := flexFloat(42)
	ra := flexFloat(60)
	now := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	w := codexToWindow(&codexWindow{UsedPercent: &up, ResetAfterSeconds: &ra}, now)
	require.NotNil(t, w)
	assert.Equal(t, 42.0, *w.UsedPercent)
	assert.Equal(t, now.Add(60*time.Second).Format(time.RFC3339), w.ResetsAt)

	// ResetAt takes priority over ResetAfterSeconds.
	rat := flexFloat(1700000000)
	w = codexToWindow(&codexWindow{UsedPercent: &up, ResetAt: &rat, ResetAfterSeconds: &ra}, now)
	require.NotNil(t, w)
	assert.Equal(t, time.Unix(1700000000, 0).UTC().Format(time.RFC3339), w.ResetsAt)

	assert.Equal(t, "", codexWindowKind(nil))
	assert.Equal(t, "", codexWindowKind(&codexWindow{}))
	for secs, want := range map[float64]string{
		18000: Window5h, 17000: Window5h, 19000: Window5h,
		604800: WindowWeek, 600000: WindowWeek, 610000: WindowWeek,
		2592000: WindowMonth, 2500000: WindowMonth, 2700000: WindowMonth,
		100: "", 20000: "",
	} {
		v := flexFloat(secs)
		assert.Equal(t, want, codexWindowKind(&codexWindow{LimitWindowSeconds: &v}), "%v", secs)
	}
}

func TestCodeBuddyTotals(t *testing.T) {
	type acct = struct {
		CycleTotalCapacity  *flexFloat `json:"CycleTotalCapacity"`
		CycleRemainCapacity *flexFloat `json:"CycleRemainCapacity"`
		CycleUsedCapacity   *flexFloat `json:"CycleUsedCapacity"`
	}
	a, b, c := flexFloat(100), flexFloat(80), flexFloat(20)
	total, remain, used := codeBuddyTotals([]acct{
		{CycleTotalCapacity: &a, CycleRemainCapacity: &b, CycleUsedCapacity: &c},
		{},
	})
	assert.Equal(t, 100.0, total)
	assert.Equal(t, 80.0, remain)
	assert.Equal(t, 20.0, used)

	total, remain, used = codeBuddyTotals(nil)
	assert.Equal(t, 0.0, total)
	assert.Equal(t, 0.0, remain)
	assert.Equal(t, 0.0, used)
}

func TestFetchCodeBuddy_NoCredentials(t *testing.T) {
	clearCredentialEnv(t)
	_, err := fetchCodeBuddy(context.Background(), Monitor{Provider: ProviderCodeBuddy})
	assert.Error(t, err)
}

func TestFetchCodeBuddy_Response(t *testing.T) {
	dir := clearCredentialEnv(t)
	cb := filepath.Join(dir, "cb.json")
	t.Setenv("CODEBUDDY_CLI_AUTH_FILE", cb)
	writeFile(t, dir, "cb.json", `{"auth":{"accessToken":"t","domain":"codebuddy.cn"},"account":{"nickname":"nick"}}`)

	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, "codebuddy.cn", r.URL.Host)
		assert.Equal(t, "Bearer sec", r.Header.Get("Authorization"))
		return fakeResponse(200, `{"code":0,"data":{"Response":{"Data":{
			"TotalDosage":500,
			"Accounts":[
				{"CycleTotalCapacity":100,"CycleRemainCapacity":60,"CycleUsedCapacity":40},
				{"CycleTotalCapacity":50}
			]
		}}}}`), nil
	})
	snap, err := fetchCodeBuddy(context.Background(), Monitor{Provider: ProviderCodeBuddy, Secret: "sec"})
	require.NoError(t, err)
	assert.Equal(t, "nick", snap.Account)
	require.Len(t, snap.Balances, 1)
	assert.Equal(t, 150.0, *snap.Balances[0].Limit)
	assert.Equal(t, 40.0, *snap.Balances[0].Used)
	assert.Equal(t, 60.0, *snap.Balances[0].Remaining)

	// Accounts empty -> TotalDosage fallback, and used/remain derived.
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		return fakeResponse(200, `{"code":0,"data":{"Response":{"Data":{"TotalDosage":200,"Accounts":[
			{"CycleUsedCapacity":50}
		]}}}}`), nil
	})
	snap, err = fetchCodeBuddy(context.Background(), Monitor{Provider: ProviderCodeBuddy, Secret: "sec"})
	require.NoError(t, err)
	require.Len(t, snap.Balances, 1)
	assert.Equal(t, 150.0, *snap.Balances[0].Remaining)

	// remain given, used derived.
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		return fakeResponse(200, `{"code":0,"data":{"Response":{"Data":{"TotalDosage":200,"Accounts":[
			{"CycleRemainCapacity":70}
		]}}}}`), nil
	})
	snap, err = fetchCodeBuddy(context.Background(), Monitor{Provider: ProviderCodeBuddy, Secret: "sec"})
	require.NoError(t, err)
	require.Len(t, snap.Balances, 1)
	assert.Equal(t, 130.0, *snap.Balances[0].Used)

	// Non-zero API code is an error.
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		return fakeResponse(200, `{"code":5,"msg":"denied"}`), nil
	})
	_, err = fetchCodeBuddy(context.Background(), Monitor{Provider: ProviderCodeBuddy, Secret: "sec"})
	assert.Error(t, err)

	// HTTP failure propagates.
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		return fakeResponse(500, "boom"), nil
	})
	_, err = fetchCodeBuddy(context.Background(), Monitor{Provider: ProviderCodeBuddy, Secret: "sec"})
	assert.Error(t, err)

	// No total -> no balances.
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		return fakeResponse(200, `{"code":0}`), nil
	})
	snap, err = fetchCodeBuddy(context.Background(), Monitor{Provider: ProviderCodeBuddy, Secret: "sec"})
	require.NoError(t, err)
	assert.Empty(t, snap.Balances)
}

func TestFetchOpenCodeGo_NoKey(t *testing.T) {
	clearCredentialEnv(t)
	_, err := fetchOpenCodeGo(context.Background(), Monitor{Provider: ProviderOpenCodeGo})
	assert.Error(t, err)
}

func TestFetchOpenCodeGo_Response(t *testing.T) {
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, "Bearer k", r.Header.Get("Authorization"))
		return fakeResponse(200, `{"usage":{
			"rolling":{"status":"ok","percent":10,"resetsAt":"2027-01-01T00:00:00Z"},
			"weekly":{"status":"rate-limited","percent":100},
			"monthly":{"status":"ok"}
		}}`), nil
	})
	snap, err := fetchOpenCodeGo(context.Background(), Monitor{Provider: ProviderOpenCodeGo, Secret: "k"})
	require.NoError(t, err)
	require.NotNil(t, snap.Windows[Window5h])
	assert.Equal(t, 10.0, *snap.Windows[Window5h].UsedPercent)
	require.NotNil(t, snap.Windows[WindowWeek])
	assert.Equal(t, statusExhausted, snap.Windows[WindowWeek].Status)
	assert.Nil(t, snap.Windows[WindowMonth], "nil percent means no window")

	// HTTP error.
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		return fakeResponse(500, "boom"), nil
	})
	_, err = fetchOpenCodeGo(context.Background(), Monitor{Provider: ProviderOpenCodeGo, Secret: "k"})
	assert.Error(t, err)
}

func TestKimiToWindow(t *testing.T) {
	assert.Nil(t, kimiToWindow(kimiDetail{}))
	z := flexFloat(0)
	assert.Nil(t, kimiToWindow(kimiDetail{Limit: &z}))

	lim := flexFloat(100)
	used := flexFloat(30)
	w := kimiToWindow(kimiDetail{Limit: &lim, Used: &used})
	require.NotNil(t, w)
	assert.Equal(t, 30.0, *w.UsedPercent)
	assert.Equal(t, 70.0, *w.Remaining)

	rem := flexFloat(25)
	w = kimiToWindow(kimiDetail{Limit: &lim, Remaining: &rem})
	require.NotNil(t, w)
	assert.Equal(t, 75.0, *w.UsedPercent)
	assert.Equal(t, 75.0, *w.Used)

	assert.Nil(t, kimiToWindow(kimiDetail{Limit: &lim}), "neither used nor remaining")
}

func TestKimiWindowMinutes(t *testing.T) {
	m, ok := kimiWindowMinutes(5, "TIME_UNIT_MINUTE")
	assert.True(t, ok)
	assert.Equal(t, 5.0, m)

	m, ok = kimiWindowMinutes(2, "time_unit_hour")
	assert.True(t, ok)
	assert.Equal(t, 120.0, m)

	m, ok = kimiWindowMinutes(1, "TIME_UNIT_DAY")
	assert.True(t, ok)
	assert.Equal(t, 1440.0, m)

	_, ok = kimiWindowMinutes(1, "TIME_UNIT_YEAR")
	assert.False(t, ok)
}

func TestKimiPlaceWindow(t *testing.T) {
	snap := &Snapshot{Windows: NewEmptyWindows()}
	pct := func(v float64) *float64 { return &v }

	// 5h range.
	w := &Window{UsedPercent: pct(1)}
	kimiPlaceWindow(snap, w, 300)
	assert.Equal(t, w, snap.Windows[Window5h])

	// Week first, then a second week window goes to extras with a label.
	w2 := &Window{UsedPercent: pct(2)}
	kimiPlaceWindow(snap, w2, 10080)
	assert.Equal(t, w2, snap.Windows[WindowWeek])

	w3 := &Window{UsedPercent: pct(3)}
	kimiPlaceWindow(snap, w3, 10080)
	require.Len(t, snap.Extras, 1)
	assert.Equal(t, w3, snap.Extras[0])
	assert.NotEmpty(t, w3.Label)

	// Other durations go to extras with a minute label.
	w4 := &Window{UsedPercent: pct(4)}
	kimiPlaceWindow(snap, w4, 45)
	require.Len(t, snap.Extras, 2)
	assert.Contains(t, w4.Label, "45")
}

func TestFetchKimi_ErrorAndBranches(t *testing.T) {
	clearCredentialEnv(t)
	_, err := fetchKimi(context.Background(), Monitor{Provider: ProviderKimi})
	assert.Error(t, err)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"usage":{"limit":"100","used":"10"},
			"limits":[
				{"window":{"duration":300,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"limit":"100","remaining":"80"}},
				{"window":{"duration":10080,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"limit":"100","remaining":"50"}},
				{"window":{"duration":10080,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"limit":"100","remaining":"40"}},
				{"window":{"duration":60,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"limit":"100","remaining":"30"}},
				{"window":{"duration":1,"timeUnit":"TIME_UNIT_YEAR"},"detail":{"limit":"100","remaining":"20"}},
				{"window":{"duration":300,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"limit":"0"}},
				{"detail":{"limit":"100","remaining":"10"}}
			]}`))
	}))
	defer srv.Close()
	t.Setenv("KIMI_BASE_URL", srv.URL)
	snap, err := fetchKimi(context.Background(), Monitor{Provider: ProviderKimi, Secret: "k"})
	require.NoError(t, err)
	require.NotNil(t, snap.Windows[Window5h])
	require.NotNil(t, snap.Windows[WindowWeek])
	assert.InDelta(t, 20.0, *snap.Windows[Window5h].UsedPercent, 0.001)
	// Three extras: the second week window, the duplicate week window and the
	// 60-minute window.
	assert.Len(t, snap.Extras, 3)

	// HTTP error propagates.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer srv2.Close()
	t.Setenv("KIMI_BASE_URL", srv2.URL)
	_, err = fetchKimi(context.Background(), Monitor{Provider: ProviderKimi, Secret: "k"})
	assert.Error(t, err)
}

func TestFetchGLM_NoKey(t *testing.T) {
	t.Setenv("ZAI_API_KEY", "")
	t.Setenv("GLM_API_KEY", "")
	_, err := fetchGLM(context.Background(), Monitor{Provider: ProviderGLM})
	assert.Error(t, err)
}

func TestFetchGLM_Branches(t *testing.T) {
	// 401 then retry with bare key succeeds.
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			assert.Equal(t, "Bearer k", r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("unauthorized"))
			return
		}
		assert.Equal(t, "k", r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{"success":true,"code":200,"data":{"level":"pro","limits":[
			{"type":"TOKENS_LIMIT","unit":3,"percentage":10},
			{"type":"TOKENS_LIMIT","unit":6,"percentage":20},
			{"type":"TIME_LIMIT","unit":5,"usage":100,"currentValue":25},
			{"type":"TOKENS_LIMIT","unit":9,"percentage":30},
			{"type":"TIME_LIMIT","unit":5,"usage":100}
		]}}`))
	}))
	defer srv.Close()
	t.Setenv("GLM_BASE_URL", srv.URL)
	snap, err := fetchGLM(context.Background(), Monitor{Provider: ProviderGLM, Secret: "k"})
	require.NoError(t, err)
	assert.Equal(t, 2, calls)
	require.NotNil(t, snap.Windows[Window5h])
	assert.Equal(t, 10.0, *snap.Windows[Window5h].UsedPercent)
	require.NotNil(t, snap.Windows[WindowWeek])
	assert.Equal(t, 20.0, *snap.Windows[WindowWeek].UsedPercent)
	// Three extras: TIME_LIMIT (25%), TOKENS_LIMIT unit 9 (30%), and the
	// TIME_LIMIT with no percentage is skipped.
	require.Len(t, snap.Extras, 2)
	assert.Equal(t, 25.0, *snap.Extras[0].UsedPercent)
	assert.Equal(t, 30.0, *snap.Extras[1].UsedPercent)
	assert.Equal(t, "TOKENS_LIMIT", snap.Extras[1].Label)

	// 403 without retry success -> error.
	srv403 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv403.Close()
	t.Setenv("GLM_BASE_URL", srv403.URL)
	_, err = fetchGLM(context.Background(), Monitor{Provider: ProviderGLM, Secret: "k"})
	assert.Error(t, err)

	// success=false.
	srvFalse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":false,"code":400,"msg":"bad"}`))
	}))
	defer srvFalse.Close()
	t.Setenv("GLM_BASE_URL", srvFalse.URL)
	_, err = fetchGLM(context.Background(), Monitor{Provider: ProviderGLM, Secret: "k"})
	assert.Error(t, err)

	// Missing data.
	srvNil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"code":0,"data":null}`))
	}))
	defer srvNil.Close()
	t.Setenv("GLM_BASE_URL", srvNil.URL)
	_, err = fetchGLM(context.Background(), Monitor{Provider: ProviderGLM, Secret: "k"})
	assert.Error(t, err)
}

func TestGLMAddWindow_Branches(t *testing.T) {
	snap := &Snapshot{Windows: NewEmptyWindows()}

	// No percentage, no usage -> skipped.
	glmAddWindow(snap, "TOKENS_LIMIT", nil, nil, nil, nil, nil)
	assert.Empty(t, snap.Extras)

	// Percentage nil but currentValue/usage present -> derived.
	usage := flexFloat(200)
	cur := flexFloat(50)
	unit := flexFloat(6)
	glmAddWindow(snap, "TOKENS_LIMIT", &unit, nil, &usage, &cur, nil)
	require.NotNil(t, snap.Windows[WindowWeek])
	assert.InDelta(t, 25.0, *snap.Windows[WindowWeek].UsedPercent, 0.001)

	// TIME_LIMIT without unit -> labeled extra.
	pct := flexFloat(40)
	glmAddWindow(snap, "TIME_LIMIT", nil, &pct, nil, nil, nil)
	require.Len(t, snap.Extras, 1)
	assert.Equal(t, tr("UsageMonitorLabelMCPMonthly"), snap.Extras[0].Label)

	// Other type without unit -> label is the type.
	pct2 := flexFloat(50)
	glmAddWindow(snap, "OTHER_TYPE", nil, &pct2, nil, nil, nil)
	require.Len(t, snap.Extras, 2)
	assert.Equal(t, "OTHER_TYPE", snap.Extras[1].Label)

	// usage = 0 -> no percent derived, skipped.
	zero := flexFloat(0)
	glmAddWindow(snap, "TOKENS_LIMIT", nil, nil, &zero, &cur, nil)
	assert.Len(t, snap.Extras, 2)
}

func TestFetchMiniMax_NoKey(t *testing.T) {
	t.Setenv("MINIMAX_API_KEY", "")
	_, err := fetchMiniMax(context.Background(), Monitor{Provider: ProviderMiniMax})
	assert.Error(t, err)
}

func TestFetchMiniMax_Branches(t *testing.T) {
	// status_code != 0 -> error.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"base_resp":{"status_code":1001,"status_msg":"bad"}}`))
	}))
	defer srv.Close()
	t.Setenv("MINIMAX_BASE_URL", srv.URL)
	_, err := fetchMiniMax(context.Background(), Monitor{Provider: ProviderMiniMax, Secret: "k"})
	assert.Error(t, err)

	// No model_remains -> error.
	srvEmpty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"model_remains":[],"base_resp":{"status_code":0}}`))
	}))
	defer srvEmpty.Close()
	t.Setenv("MINIMAX_BASE_URL", srvEmpty.URL)
	_, err = fetchMiniMax(context.Background(), Monitor{Provider: ProviderMiniMax, Secret: "k"})
	assert.Error(t, err)

	// Non-general model falls back to the first row; status 3 -> unlimited;
	// status 2 -> exhausted; nil percent -> nil window.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"model_remains":[
			{"model_name":"other","current_interval_used_percent":"55%","current_interval_status":2,"end_time":1796731215319,
			 "current_weekly_status":3}
		],"base_resp":{"status_code":0}}`))
	}))
	defer srv2.Close()
	t.Setenv("MINIMAX_BASE_URL", srv2.URL)
	snap, err := fetchMiniMax(context.Background(), Monitor{Provider: ProviderMiniMax, Secret: "k"})
	require.NoError(t, err)
	require.NotNil(t, snap.Windows[Window5h])
	assert.Equal(t, statusExhausted, snap.Windows[Window5h].Status)
	require.NotNil(t, snap.Windows[WindowWeek])
	assert.Equal(t, "unlimited", snap.Windows[WindowWeek].Status)

	// General row is preferred over an earlier non-general row.
	srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"model_remains":[
			{"model_name":"other","current_interval_used_percent":"99%","current_interval_status":1},
			{"model_name":"general","current_interval_status":1}
		],"base_resp":{"status_code":0}}`))
	}))
	defer srv3.Close()
	t.Setenv("MINIMAX_BASE_URL", srv3.URL)
	snap, err = fetchMiniMax(context.Background(), Monitor{Provider: ProviderMiniMax, Secret: "k"})
	require.NoError(t, err)
	assert.Nil(t, snap.Windows[Window5h], "general row has no percent")
}

func TestFakeHTTPErrorPropagates(t *testing.T) {
	// Generic sanity: FetchBuiltin wraps transport errors from httpJSON.
	withFakeHTTP(t, func(r *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("net down")
	})
	_, err := fetchClaude(context.Background(), Monitor{Provider: ProviderClaude, Secret: "tok"})
	assert.Error(t, err)
}
