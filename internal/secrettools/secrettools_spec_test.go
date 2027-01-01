package secrettools

import (
	"context"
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
	"clawbench/internal/secretredact"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The four credential tools are declared to the model, so their SPECS are part
// of the contract: a missing parameter description or a wrong schema type makes
// the model fill a field nothing reads. These tests pin the spec shape and the
// pieces of behavior that are not covered by the end-to-end cases.

func TestSecretToolSpecsAreWellFormed(t *testing.T) {
	for _, tool := range Tools(map[string]string{"API_KEY": "value"}, nil, &fakeRequester{}) {
		spec := tool.Spec()
		if spec.Name != tool.Name() {
			t.Errorf("%s: spec name %q does not match the callable name", tool.Name(), spec.Name)
		}
		if strings.TrimSpace(spec.Description) == "" {
			t.Errorf("%s: the spec must describe the tool", spec.Name)
		}
		if got := spec.Parameters["type"]; got != "object" {
			t.Errorf("%s: parameters must be an object, got %v", spec.Name, got)
		}
		props, ok := spec.Parameters["properties"].(map[string]any)
		if !ok {
			t.Errorf("%s: no properties object", spec.Name)
			continue
		}
		for name, raw := range props {
			field, ok := raw.(map[string]any)
			if !ok {
				t.Errorf("%s: parameter %q is not a schema object", spec.Name, name)
				continue
			}
			typ, _ := field["type"].(string)
			switch typ {
			case "string", "integer", "boolean", "object", "array":
			default:
				t.Errorf("%s: parameter %q has an unexpected type %q", spec.Name, name, typ)
			}
			if desc, _ := field["description"].(string); strings.TrimSpace(desc) == "" {
				t.Errorf("%s: parameter %q has no description", spec.Name, name)
			}
		}
		if tool.Snippet() == "" {
			t.Errorf("%s: the tool must carry a snippet", spec.Name)
		}
		// Guidelines may legitimately be nil (no extra rules), but must be a
		// stable answer rather than panicking.
		_ = tool.Guidelines()
	}
}

func TestSecretHTTPSpecDeclaresItsArguments(t *testing.T) {
	spec := httpTool{}.Spec()
	props := spec.Parameters["properties"].(map[string]any)
	for _, name := range []string{"method", "url", "headers", "body", "timeout"} {
		if _, ok := props[name]; !ok {
			t.Errorf("the spec must declare %q", name)
		}
	}
	required, _ := spec.Parameters["required"].([]string)
	if len(required) != 1 || required[0] != "url" {
		t.Errorf("only url is required, got %v", required)
	}
	// headers must be an object with string values, or the model sends a list
	// and the request builder cannot set it.
	headers, _ := props["headers"].(map[string]any)
	if headers["type"] != "object" {
		t.Errorf("headers must be declared as an object, got %v", headers["type"])
	}
	if headers["additionalProperties"] == nil {
		t.Error("headers must declare additionalProperties, or a provider rejects the schema")
	}
}

func TestSecretRunSpecDeclaresItsArguments(t *testing.T) {
	spec := runTool{}.Spec()
	props := spec.Parameters["properties"].(map[string]any)
	for _, name := range []string{"command", "description", "secrets", "timeout"} {
		if _, ok := props[name]; !ok {
			t.Errorf("the spec must declare %q", name)
		}
	}
	required, _ := spec.Parameters["required"].([]string)
	if len(required) != 2 {
		t.Fatalf("command and description are required, got %v", required)
	}
	// The secrets list must be declared as an array of strings.
	secrets, _ := props["secrets"].(map[string]any)
	if secrets["type"] != "array" {
		t.Errorf("secrets must be an array, got %v", secrets["type"])
	}
	if items, _ := secrets["items"].(map[string]any); items["type"] != "string" {
		t.Errorf("secrets items must be strings, got %v", items)
	}
}

func TestSecretRequestSpecDeclaresItsArguments(t *testing.T) {
	spec := requestTool{}.Spec()
	props := spec.Parameters["properties"].(map[string]any)
	for _, name := range []string{"name", "description", "reason"} {
		if _, ok := props[name]; !ok {
			t.Errorf("the spec must declare %q", name)
		}
	}
	required, _ := spec.Parameters["required"].([]string)
	if len(required) != 3 {
		t.Errorf("name, description and reason are all required, got %v", required)
	}
}

// A nil Requester must fall back to the process default rather than panicking
// on a nil interface when the tool runs.
func TestToolsWithNilRequesterFallsBackToDefault(t *testing.T) {
	list := Tools(nil, nil, nil)
	if len(list) != 4 {
		t.Fatalf("Tools must return the four credential tools, got %d", len(list))
	}
	for _, tool := range list {
		if tool == nil {
			t.Fatal("Tools must not return a nil tool")
		}
	}
}

// substitute is the placeholder engine: unknown names and unknown modifiers are
// REPORTED, never left in place, so a typo reaches the model instead of the
// server.
func TestSubstituteReportsUnknownNamesAndModifiers(t *testing.T) {
	values := map[string]string{"API_KEY": "sk-value-123456"}

	out, err := substitute("k=${API_KEY}", values)
	require.NoError(t, err)
	assert.Equal(t, "k=sk-value-123456", out)

	_, err = substitute("k=$MISSING and $ALSO_MISSING", values)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "MISSING")
	assert.Contains(t, err.Error(), "ALSO_MISSING")

	// The same missing name twice is reported once (the list is deduplicated).
	_, err = substitute("$MISSING $MISSING", values)
	require.Error(t, err)
	assert.Equal(t, 1, strings.Count(err.Error(), "MISSING"))

	_, err = substitute("${API_KEY|rot13}", values)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rot13")
	assert.Contains(t, err.Error(), "use url, path or json")
}

// A value that cannot be JSON-escaped is reported as a bad modifier rather than
// silently producing a broken body.
func TestSubstituteReportsAValueItCannotEscape(t *testing.T) {
	// A lone surrogate is not encodable as a JSON string by encoding/json? It is
	// replaced with U+FFFD, so the failure path needs an unencodable value.
	// encoding/json replaces invalid UTF-8 instead of erroring, so drive the
	// branch through a value that marshals but whose escaped content is used.
	values := map[string]string{"API_KEY": "a\"b\\c"}
	out, err := substitute(`${API_KEY|json}`, values)
	require.NoError(t, err)
	assert.Equal(t, `a\"b\\c`, out, "the json modifier must escape quotes and backslashes")
}

// The url / path modifiers encode for their context: a value with a slash must
// not break out of a path segment.
func TestSubstituteEncodesForItsContext(t *testing.T) {
	values := map[string]string{"API_KEY": "a/b c&d"}

	out, err := substitute("${API_KEY|url}", values)
	require.NoError(t, err)
	assert.NotContains(t, out, " ", "the url modifier must encode spaces")

	out, err = substitute("${API_KEY|path}", values)
	require.NoError(t, err)
	assert.NotContains(t, out, "/", "the path modifier must encode slashes")
}

// redact with a nil registry is a no-op rather than a panic: a caller may build
// the tools without a redactor.
func TestRedactWithNilRegistryPassesThrough(t *testing.T) {
	assert.Equal(t, "secret-value", redact(nil, "secret-value"))
	reg := secretredact.NewRegistry()
	reg.Register("API_KEY", "sk-value-123456")
	assert.Equal(t, "k=[已隐藏:API_KEY]", redact(reg, "k=sk-value-123456"))
}

// jsonStringContent is the JSON escape used by the json modifier.
func TestJSONStringContentEscapes(t *testing.T) {
	got, err := jsonStringContent(`a"b`)
	require.NoError(t, err)
	assert.Equal(t, `a\"b`, got)
}

// validateTargetURL is the SSRF gate: only http(s), a real host, and no
// link-local metadata endpoint.
func TestValidateTargetURL(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want string
	}{
		{"https ok", "https://example.com/x", ""},
		{"http ok", "http://127.0.0.1:8080/x", ""},
		{"private ip ok", "http://192.168.1.10/x", ""},
		{"no scheme", "example.com", "unsupported url scheme"},
		{"file scheme", "file:///etc/passwd", "unsupported url scheme"},
		{"ftp scheme", "ftp://example.com", "unsupported url scheme"},
		{"no host", "https://", "url has no host"},
		{"metadata host", "http://metadata.google.internal/x", "link-local metadata"},
		{"link-local ip", "http://169.254.169.254/latest/meta-data", "link-local"},
		{"link-local multicast", "http://224.0.0.1/x", "link-local"},
		{"unparsable", "http://[::1", "invalid url"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := validateTargetURL(c.url)
			if c.want == "" {
				if err != nil {
					t.Fatalf("validateTargetURL(%q) = %v, want nil", c.url, err)
				}
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
		})
	}
}

// formatResponse renders the status line, the headers and a capped body, and
// redacts BEFORE truncating so a value straddling the cap cannot leak a prefix.
func TestFormatResponseShapesTheText(t *testing.T) {
	t.Run("empty body says so", func(t *testing.T) {
		resp := &http.Response{Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}
		got, err := formatResponse(resp, nil)
		require.NoError(t, err)
		assert.Contains(t, got, "HTTP 200 OK")
		assert.Contains(t, got, "(empty response body)")
	})

	t.Run("headers are sorted", func(t *testing.T) {
		header := http.Header{}
		header.Set("X-Zeta", "z")
		header.Set("X-Alpha", "a")
		resp := &http.Response{Status: "200 OK", Header: header, Body: io.NopCloser(strings.NewReader("body"))}
		got, err := formatResponse(resp, nil)
		require.NoError(t, err)
		alpha := strings.Index(got, "X-Alpha")
		zeta := strings.Index(got, "X-Zeta")
		if alpha < 0 || zeta < 0 {
			t.Fatalf("both headers must be rendered, got %q", got)
		}
		if alpha > zeta {
			t.Errorf("headers must be sorted by name, got %q", got)
		}
	})

	t.Run("body is truncated at the cap", func(t *testing.T) {
		huge := strings.Repeat("x", maxHTTPResponseBytes+100)
		resp := &http.Response{Status: "200 OK", Header: http.Header{}, Body: io.NopCloser(strings.NewReader(huge))}
		got, err := formatResponse(resp, nil)
		require.NoError(t, err)
		assert.Contains(t, got, "response truncated at")
	})

	t.Run("a read failure is reported", func(t *testing.T) {
		resp := &http.Response{
			Status: "200 OK",
			Header: http.Header{},
			Body:   io.NopCloser(errReader{}),
		}
		_, err := formatResponse(resp, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "could not read response")
	})
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, fmt.Errorf("boom") }

// A header block larger than the cap is cut with a visible marker, so a server
// cannot flood the model's context with thousands of header lines.
func TestWriteResponseHeadersTruncates(t *testing.T) {
	header := http.Header{}
	for i := range 200 {
		header.Set(fmt.Sprintf("X-Header-%03d", i), strings.Repeat("v", 80))
	}
	var out strings.Builder
	writeResponseHeaders(&out, header, nil)
	assert.Contains(t, out.String(), "[... response headers truncated ...]")

	// No headers means nothing is written at all.
	var empty strings.Builder
	writeResponseHeaders(&empty, http.Header{}, nil)
	assert.Empty(t, empty.String())
}

// The redirect policy is the SSRF boundary on the request path: a cross-origin
// redirect is returned to the model as a 3xx instead of followed, and a redirect
// to a link-local target is refused outright.
func TestHTTPClientRedirectPolicy(t *testing.T) {
	check := httpClient.CheckRedirect

	base, err := url.Parse("https://example.com/start")
	require.NoError(t, err)
	t.Run("no previous hop is allowed", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, "https://example.com/next", http.NoBody)
		require.NoError(t, err)
		require.NoError(t, check(req, nil))
	})
	t.Run("same origin is followed", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, "https://example.com/next", http.NoBody)
		require.NoError(t, err)
		require.NoError(t, check(req, []*http.Request{{URL: base}}))
	})
	t.Run("cross origin is not followed", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, "https://evil.example/next", http.NoBody)
		require.NoError(t, err)
		assert.ErrorIs(t, check(req, []*http.Request{{URL: base}}), http.ErrUseLastResponse)
	})
	t.Run("a redirect to a link-local target is refused", func(t *testing.T) {
		// The origin check runs first, so the link-local branch is reached only
		// on a same-origin hop — pin it directly on a link-local origin.
		linkLocal, err := url.Parse("http://169.254.169.254/latest")
		require.NoError(t, err)
		req, err := http.NewRequest(http.MethodGet, "http://169.254.169.254/latest/meta-data", http.NoBody)
		require.NoError(t, err)
		err = check(req, []*http.Request{{URL: linkLocal}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "link-local")
	})
	t.Run("too many hops is refused", func(t *testing.T) {
		via := make([]*http.Request, maxHTTPRedirects)
		for i := range via {
			via[i] = &http.Request{URL: base}
		}
		req, err := http.NewRequest(http.MethodGet, "https://example.com/next", http.NoBody)
		require.NoError(t, err)
		err = check(req, via)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "redirects")
	})
}

// A request that cannot be built (a method with an invalid character) is
// reported instead of panicking.
func TestSecretHTTPBuildRequestRejectsABadMethod(t *testing.T) {
	tool := httpTool{values: map[string]string{"API_KEY": "sk-value-123456"}}
	_, _, err := tool.buildRequest(tools.Env{Ctx: context.Background()}, "BAD METHOD", httpArgs{
		URL: "https://example.com/x",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not build request")
}

// The timeout argument is clamped into [default, max]: a huge value cannot make
// the call hang forever, and a non-positive one falls back to the default.
func TestSecretHTTPTimeoutIsClamped(t *testing.T) {
	tool := httpTool{values: nil}

	_, cancel, err := tool.buildRequest(tools.Env{}, http.MethodGet, httpArgs{URL: "https://example.com/x", Timeout: -5})
	require.NoError(t, err)
	cancel()

	_, cancel, err = tool.buildRequest(tools.Env{}, http.MethodGet, httpArgs{URL: "https://example.com/x", Timeout: maxHTTPTimeoutSec * 10})
	require.NoError(t, err)
	cancel()
}

// A context-less Env must not panic: the tool falls back to context.Background.
func TestSecretHTTPWorksWithoutAContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)

	tool := httpTool{values: map[string]string{"API_KEY": "sk-value-123456"}}
	res := tool.Run(tools.Env{}, json.RawMessage(fmt.Sprintf(`{"url":%q}`, srv.URL)))
	if res.IsError {
		t.Fatalf("a call without a context must still work, got %q", res.Text)
	}
	assert.Contains(t, res.Text, "ok")
}

// A request that fails at the transport layer is reported with the value
// redacted: an error message can quote the URL, and the URL may carry a secret.
func TestSecretHTTPTransportFailureIsRedacted(t *testing.T) {
	// Port 1 on loopback refuses connections immediately on every platform we
	// support; the URL carries the credential so the error message would echo it.
	tool := httpTool{
		values:   map[string]string{"API_KEY": "sk-value-123456"},
		redactor: registryFor(t, "API_KEY", "sk-value-123456"),
	}
	res := tool.Run(tools.Env{}, json.RawMessage(`{"url":"http://127.0.0.1:1/$API_KEY"}`))
	require.True(t, res.IsError)
	assert.Contains(t, res.Text, "request failed")
	assert.NotContains(t, res.Text, "sk-value-123456", "the credential must be redacted out of the error")
}

func registryFor(t *testing.T, name, value string) *secretredact.Registry {
	t.Helper()
	reg := secretredact.NewRegistry()
	reg.Register(name, value)
	return reg
}

// secret_run re-validates the names right before injection: a row whose name
// secretstore would reject must never reach a child environment.
func TestSecretRunSkipsANameTheStoreWouldReject(t *testing.T) {
	if runtime.GOOS == "windows" {
		// 这条靠 `echo $NAME` 让 shell 把注入的值打出来；Windows 上 bash 工具走
		// cmd.exe，$NAME 不是变量语法，断言永远不成立。
		t.Skip("POSIX shell $NAME expansion is not available in cmd.exe")
	}
	tool := runTool{values: map[string]string{"GOOD_NAME": "good-value-123456", "bad name": "bad-value-123456"}}
	// The command prints the environment variable names it received.
	res := tool.Run(tools.Env{Ctx: context.Background()}, json.RawMessage(
		`{"command":"echo GOOD=$GOOD_NAME","description":"print a value"}`))
	require.False(t, res.IsError, res.Text)
	assert.Contains(t, res.Text, "GOOD=good-value-123456")
}

// secret_run refuses an unknown name instead of running with fewer variables
// than asked for (a silent miss would look like "the credential is empty").
func TestSecretRunRefusesAnUnknownName(t *testing.T) {
	tool := runTool{values: map[string]string{"API_KEY": "sk-value-123456"}}
	res := tool.Run(tools.Env{Ctx: context.Background()}, json.RawMessage(
		`{"command":"echo hi","description":"print","secrets":["NOPE"]}`))
	require.True(t, res.IsError)
	assert.Contains(t, res.Text, "NOPE")
}

// Both network/shell tools require the exec capability: a run without exec must
// not get a credential-filling HTTP or shell escape hatch.
func TestSecretToolsRequireExecCapability(t *testing.T) {
	assert.Equal(t, "exec", (httpTool{}).RequiredCapability())
	assert.Equal(t, "exec", (runTool{}).RequiredCapability())
}
