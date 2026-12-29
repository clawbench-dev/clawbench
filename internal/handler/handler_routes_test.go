package handler

import (
	"net/http"
	"testing"

	pluginall "clawbench/internal/plugin/all"
	"clawbench/internal/plugins"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRegisteredRoutes_CoversEveryRoute guards the route-table refactor: the
// table must capture exactly the routes mounted on the mux, with no route
// registered through mux.HandleFunc directly (which would escape the table and
// silently drop out of the OpenAPI drift check).
func TestRegisteredRoutes_CoversEveryRoute(t *testing.T) {
	mux := http.NewServeMux()
	registerAllPluginsForTest(t)
	RegisterRoutes(mux)

	routes := RegisteredRoutes()
	require.NotEmpty(t, routes, "route table must not be empty")

	seen := make(map[string]bool, len(routes))
	for _, r := range routes {
		require.NotEmpty(t, r.Pattern, "route pattern must not be empty")
		assert.Falsef(t, seen[r.Pattern], "duplicate route pattern in table: %s", r.Pattern)
		seen[r.Pattern] = true
	}

	// Every registered pattern must actually be served: a GET to a concrete
	// path under it must not fall through to the catch-all 404. We probe the
	// mux's handler map indirectly via ServeMux.Handler, which reports the
	// matched pattern.
	for _, r := range routes {
		probe := r.Pattern
		if len(probe) > 1 && probe[len(probe)-1] == '/' {
			// Subtree pattern: probe a concrete child path.
			probe += "__probe__"
		}
		_, matched := mux.Handler(newRequest(t, http.MethodGet, probe, nil))
		assert.Equalf(t, r.Pattern, matched,
			"pattern %q is in the route table but the mux resolves %q to %q",
			r.Pattern, probe, matched)
	}
}

// TestRegisteredRoutes_AuthFlagMatchesSpec pins the public/authenticated split.
// The count and membership are asserted explicitly so that flipping a route's
// auth without updating the OpenAPI spec fails here first.
func TestRegisteredRoutes_AuthFlagMatchesSpec(t *testing.T) {
	mux := http.NewServeMux()
	registerAllPluginsForTest(t)
	RegisterRoutes(mux)

	got := map[string]bool{}
	for _, r := range RegisteredRoutes() {
		got[r.Pattern] = r.Authenticated
	}

	// The intentionally-public routes (each documented at its call site and
	// marked `security: []` in the spec).
	publicPatterns := []string{
		"/",
		"/login",
		"/api/health",
		"/api/me",
		"/api/share/",
		"/share/",
		"/api/apk",
		"/api/desktop/latest",
		"/api/ssh/info",
		// Signaling proxy for the relay: the viewer page is public, so the
		// socket it opens must be too. The LiveKit token it carries is the
		// credential, and the handler only ever dials the configured relay.
		"/livekit/",
		// The draw.io editor files themselves are served unauthenticated (they
		// hold no user data), so whether the editor is installed is already
		// observable from a HEAD request on that path. The share page needs it
		// to decide whether a shared .drawio file can render at all.
		"/api/drawio/status",
		// WebDAV: file managers (Finder, Explorer, phone apps) cannot carry a
		// session cookie, so this endpoint authenticates with HTTP Basic inside
		// the handler. The feature gate still runs in front of it, so a disabled
		// share refuses before the handler is reached.
		"/dav/",
		// The app-client protocol script: app pages run in a sandboxed, opaque
		// origin and may load it without cookies. The script only relays calls
		// to the parent page and holds no secret; gating it would 401 the script
		// and silently disable every capability the app uses.
		"/clawbench-app-client.js",
		// The voice bridge has the same constraint: the sandboxed page loads it
		// without cookies, and a 401 would silently disable F9 in app inputs.
		// Enterprise login. The login page asks which methods exist before it
		// has a session, posts the directory credentials, and is then bounced
		// through the identity provider and back. Configuration, the test
		// button and the identity snapshot stay authenticated.
		"/api/auth/methods",
		"/api/auth/enterprise/login",
		"/api/auth/enterprise/start",
		"/api/auth/enterprise/callback",
		// Bridge pairing: a freshly downloaded bridge has no session cookie.
		// The single-use pairing code in the body is the credential.
		"/api/connections/pair",
		// Bridge download page + release manifest: public by design (the page
		// explains how to download and pair; no user data is exposed).
		"/api/connections/bridge/release",
		"/api/connections/bridge/download",
		"/bridge/",
		// Webhook receiver: the per-task token in the URL path is the sole
		// credential, and an external caller carries no session cookie.
		"/api/webhook/tasks/",
	}
	for _, p := range publicPatterns {
		auth, ok := got[p]
		require.Truef(t, ok, "expected public route %q in table", p)
		assert.Falsef(t, auth, "route %q must be marked unauthenticated", p)
	}

	// Everything else must be auth-protected.
	for pattern, auth := range got {
		if isPublicPattern(pattern) {
			continue
		}
		assert.Truef(t, auth, "route %q must be marked authenticated", pattern)
	}
}

func isPublicPattern(p string) bool {
	switch p {
	case "/", "/login", "/api/health", "/api/me", "/api/share/", "/share/",
		"/api/apk", "/api/desktop/latest", "/api/ssh/info", "/livekit/",
		"/api/drawio/status", "/dav/", "/clawbench-app-client.js",
		"/api/auth/methods", "/api/auth/enterprise/login",
		"/api/auth/enterprise/start", "/api/auth/enterprise/callback",
		"/api/connections/pair", "/api/connections/bridge/release",
		"/api/connections/bridge/download", "/bridge/", "/api/webhook/tasks/":
		return true
	}
	return false
}

// registerAllPluginsForTest fills the registry so RegisterRoutes mounts the
// plugin routes too. handler 自己的测试默认在空注册表下跑（那时只挂核心
// 路由），但"路由表 vs OpenAPI spec"这类用例需要完整集合。
func registerAllPluginsForTest(t *testing.T) {
	t.Helper()
	plugins.Reset()
	t.Cleanup(plugins.Reset)
	pluginall.RegisterAll(0)
}
