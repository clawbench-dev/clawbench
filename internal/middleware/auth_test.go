package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"clawbench/internal/middleware"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
)

// okHandler is an always-200 handler used as the "next" in middleware chains.
func okHandler(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
}

// withSavedToken saves model.SessionToken and model.CookieToken, runs f, then restores them.
func withSavedToken(f func()) {
	origSession := model.SessionToken
	origCookie := model.CookieToken
	defer func() {
		model.SessionToken = origSession
		model.CookieToken = origCookie
	}()
	f()
}

// --- Auth: no password configured ---

func TestAuth_NoPassword_PassThrough(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = ""
		model.CookieToken = ""

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)

		middleware.Auth(okHandler).ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
	})
}

// --- Auth: localhost WITHOUT a token must not bypass ---

// The core of the change: a loopback address alone no longer grants access.
func TestAuth_LocalhostWithoutToken_Rejected(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = "valid-token"
		model.CookieToken = "instance-key"

		for _, remote := range []string{"127.0.0.1:12345", "[::1]:12345"} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.RemoteAddr = remote

			middleware.Auth(okHandler).ServeHTTP(rec, req)

			assert.Equalf(t, http.StatusUnauthorized, rec.Code,
				"loopback %s without a token must be rejected", remote)
		}
	})
}

// --- Auth: localhost WITH a valid AI token bypasses ---

func TestAuth_LocalhostWithAIToken_PassThrough(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = "valid-token"
		model.CookieToken = "instance-key"

		for _, remote := range []string{"127.0.0.1:12345", "[::1]:12345"} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
			req.RemoteAddr = remote
			req.Header.Set(model.AITokenHeader, model.SignAIToken(time.Now()))

			middleware.Auth(okHandler).ServeHTTP(rec, req)

			assert.Equalf(t, http.StatusOK, rec.Code,
				"loopback %s with a valid token must pass", remote)
		}
	})
}

// A leaked token must not be replayable from off-machine: the address half of
// IsAITokenRequest is what makes the token non-transferable.
func TestAuth_RemoteWithValidAIToken_Rejected(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = "valid-token"
		model.CookieToken = "instance-key"

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
		req.RemoteAddr = "192.168.1.100:12345"
		req.Header.Set(model.AITokenHeader, model.SignAIToken(time.Now()))

		middleware.Auth(okHandler).ServeHTTP(rec, req)

		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})
}

func TestAuth_LocalhostWithExpiredAIToken_Rejected(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = "valid-token"
		model.CookieToken = "instance-key"

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set(model.AITokenHeader, model.SignAIToken(time.Now().Add(-2*model.AITokenTTL)))

		middleware.Auth(okHandler).ServeHTTP(rec, req)

		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})
}

func TestAuth_LocalhostWithGarbageAIToken_Rejected(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = "valid-token"
		model.CookieToken = "instance-key"

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set(model.AITokenHeader, "not-a-real-token")

		middleware.Auth(okHandler).ServeHTTP(rec, req)

		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})
}

// --- IsAITokenRequest: direct unit coverage ---

func TestIsAITokenRequest(t *testing.T) {
	withSavedToken(func() {
		model.CookieToken = "instance-key"
		valid := model.SignAIToken(time.Now())

		cases := []struct {
			name       string
			remote     string
			token      string
			wantBypass bool
		}{
			{"loopback with valid token", "127.0.0.1:12345", valid, true},
			{"loopback no token", "127.0.0.1:12345", "", false},
			{"loopback garbage token", "127.0.0.1:12345", "garbage", false},
			{"remote with valid token", "192.168.1.100:12345", valid, false},
			{"remote no token", "192.168.1.100:12345", "", false},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
				req.RemoteAddr = tc.remote
				if tc.token != "" {
					req.Header.Set(model.AITokenHeader, tc.token)
				}
				assert.Equal(t, tc.wantBypass, middleware.IsAITokenRequest(req))
			})
		}
	})
}

// --- Auth: remote with valid cookie ---

func TestAuth_ValidCookie_PassThrough(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = "valid-token"
		model.CookieToken = "valid-token"

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
		req.RemoteAddr = "192.168.1.100:12345"
		req.AddCookie(&http.Cookie{
			Name:  model.SessionCookie,
			Value: "valid-token",
		})

		middleware.Auth(okHandler).ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
	})
}

// --- Auth: remote with invalid/missing cookie ---

func TestAuth_InvalidCookieValue_Returns401(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = "valid-token"
		model.CookieToken = "valid-token"

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
		req.RemoteAddr = "192.168.1.100:12345"
		req.AddCookie(&http.Cookie{
			Name:  model.SessionCookie,
			Value: "wrong-token",
		})

		middleware.Auth(okHandler).ServeHTTP(rec, req)

		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})
}

func TestAuth_MissingCookie_Returns401(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = "valid-token"
		model.CookieToken = "valid-token"

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
		req.RemoteAddr = "192.168.1.100:12345"

		middleware.Auth(okHandler).ServeHTTP(rec, req)

		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})
}

// --- IsAuthenticated: direct unit coverage ---

// IsAuthenticated is the accept-side of Auth exposed for handlers that grant a
// capability to a logged-in browser session. It must accept exactly what Auth
// accepts and nothing more.
func TestIsAuthenticated(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = "valid-token"
		model.CookieToken = "instance-key"
		valid := model.SignAIToken(time.Now())

		cases := []struct {
			name     string
			remote   string
			token    string
			cookie   string
			wantAuth bool
		}{
			{"session cookie", "192.168.1.100:12345", "", "instance-key", true},
			{"legacy token cookie is not the key when CookieToken is set", "192.168.1.100:12345", "", "valid-token", false},
			{"wrong cookie", "192.168.1.100:12345", "", "wrong", false},
			{"no credentials", "192.168.1.100:12345", "", "", false},
			{"local AI token", "127.0.0.1:12345", valid, "", true},
			{"remote AI token replay", "192.168.1.100:12345", valid, "", false},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
				req.RemoteAddr = tc.remote
				if tc.token != "" {
					req.Header.Set(model.AITokenHeader, tc.token)
				}
				if tc.cookie != "" {
					req.AddCookie(&http.Cookie{Name: model.ScopedCookieName(model.SessionCookie), Value: tc.cookie})
				}
				assert.Equal(t, tc.wantAuth, middleware.IsAuthenticated(req))
			})
		}
	})
}

// With no password configured the app is open access, so IsAuthenticated must
// report true — otherwise a capability gated on it would be unreachable in the
// default no-password setup.
func TestIsAuthenticated_NoPassword_True(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = ""
		model.CookieToken = ""

		req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
		req.RemoteAddr = "192.168.1.100:12345"
		assert.True(t, middleware.IsAuthenticated(req))
	})
}

// --- GetProjectFromCookie ---

func TestGetProjectFromCookie_NormalExtraction(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.AddCookie(&http.Cookie{
		Name:  model.ScopedCookieName("clawbench_project"),
		Value: "/home/user/myproject",
	})

	result := middleware.GetProjectFromCookie(req)
	// Canonicalized: on Windows filepath.Abs("/home/...") yields a drive-rooted
	// path, so the raw cookie spelling is not what the caller sees.
	assert.Equal(t, model.NormalizeProjectPath("/home/user/myproject"), result)
}

func TestGetProjectFromCookie_URLEncodedValueDecoded(t *testing.T) {
	encoded := url.QueryEscape("/home/user/my project")
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.AddCookie(&http.Cookie{
		Name:  model.ScopedCookieName("clawbench_project"),
		Value: encoded,
	})

	result := middleware.GetProjectFromCookie(req)
	assert.Equal(t, model.NormalizeProjectPath("/home/user/my project"), result)
}

func TestGetProjectFromCookie_NoCookie_ReturnsEmpty(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)

	result := middleware.GetProjectFromCookie(req)
	assert.Equal(t, "", result)
}

func TestGetProjectFromCookie_EmptyValue_ReturnsEmpty(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.AddCookie(&http.Cookie{
		Name:  model.ScopedCookieName("clawbench_project"),
		Value: "",
	})

	result := middleware.GetProjectFromCookie(req)
	assert.Equal(t, "", result)
}

// The cookie value is canonicalized before it is returned. Handlers compare it
// against project paths from the registry, which are canonical, so a raw value
// with an unresolved symlink ancestor (macOS /var -> /private/var) would fail
// every ownership check. A symlinked temp dir reproduces the mismatch on any OS.
func TestGetProjectFromCookie_CanonicalizesSymlinkedPath(t *testing.T) {
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.AddCookie(&http.Cookie{
		Name:  model.ScopedCookieName("clawbench_project"),
		Value: url.QueryEscape(link),
	})

	result := middleware.GetProjectFromCookie(req)
	// The symlinked spelling must resolve to the canonical target. Compare via
	// NormalizeProjectPath rather than the raw t.TempDir() value: on macOS that
	// raw path is /var/... while the canonical form is /private/var/....
	assert.Equal(t, model.NormalizeProjectPath(target), result)
	assert.NotEqual(t, link, result, "the raw symlinked spelling must not survive")
}

// A malformed percent-escape must fall back to the raw value rather than
// dropping the project: the cookie is still the user's selection.
func TestGetProjectFromCookie_MalformedEscapeFallsBackToRaw(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	req.Header.Set("Cookie", model.ScopedCookieName("clawbench_project")+"=%zz")

	result := middleware.GetProjectFromCookie(req)
	assert.Equal(t, model.NormalizeProjectPath("%zz"), result)
}

// --- Auth: MCP subprocess token ---

// MCP 子进程带长期令牌回调主进程，在开了密码的部署里也必须放行。
// 而且它必须在 Auth 这一层就放行：路由是 middleware.Auth(confirm.Guard(h))，
// Auth 在外层，它不放行危险动作的确认闸就没机会跑。
func TestAuth_LocalhostWithMCPToken_PassThrough(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = "valid-token"
		model.CookieToken = "valid-token"
		middleware.SetMCPToken("mcp-token-value")
		t.Cleanup(func() { middleware.SetMCPToken("") })

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodDelete, "/api/tasks/1", http.NoBody)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set(middleware.MCPTokenHeader, "mcp-token-value")

		middleware.Auth(okHandler).ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.True(t, middleware.IsAuthenticated(req))
	})
}

func TestAuth_WrongMCPToken_Returns401(t *testing.T) {
	withSavedToken(func() {
		model.SessionToken = "valid-token"
		model.CookieToken = "valid-token"
		middleware.SetMCPToken("mcp-token-value")
		t.Cleanup(func() { middleware.SetMCPToken("") })

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodDelete, "/api/tasks/1", http.NoBody)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set(middleware.MCPTokenHeader, "guess")

		middleware.Auth(okHandler).ServeHTTP(rec, req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
	})
}
