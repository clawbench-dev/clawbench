package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// enterpriseConfigEnv sandboxes the data dir (the config write lands there) and
// restores the enterprise settings and the local-password state.
func enterpriseConfigEnv(t *testing.T) {
	t.Helper()
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	origCfg := model.ConfigInstance.Auth.Enterprise
	origSession, origCookie, origHash := model.SessionToken, model.CookieToken, model.PasswordHash
	t.Cleanup(func() {
		model.DataDir = origDataDir
		model.ConfigInstance.Auth.Enterprise = origCfg
		model.SessionToken, model.CookieToken, model.PasswordHash = origSession, origCookie, origHash
	})
	model.ConfigInstance.Auth.Enterprise = model.EnterpriseAuthConfig{}
	// A local password exists, so enabling enterprise login is allowed.
	model.SessionToken, model.CookieToken, model.PasswordHash = "token", "", nil
}

func TestServeEnterpriseConfigGetReturnsTheEditableView(t *testing.T) {
	enterpriseConfigEnv(t)
	model.ConfigInstance.Auth.Enterprise = model.EnterpriseAuthConfig{
		Enabled: false,
		Kind:    model.EnterpriseKindLDAP,
		LDAP:    model.LDAPAuthConfig{URL: "ldaps://ad.example:636", BindPassword: "secret"},
	}

	w := callHandler(ServeEnterpriseConfig, newRequest(t, http.MethodGet, "/api/auth/enterprise/config", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var view map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &view))
	ldap, ok := view["ldap"].(map[string]any)
	require.True(t, ok, "view = %v", view)
	assert.Equal(t, "ldaps://ad.example:636", ldap["url"])
	assert.Equal(t, true, ldap["bind_password_set"], "the panel is told a secret exists, never its value")
	assert.NotContains(t, w.Body.String(), `"secret"`, "the stored value must never be echoed")

	// PATCH is not a supported verb.
	if w := callHandler(ServeEnterpriseConfig, newRequest(t, http.MethodPatch, "/api/auth/enterprise/config", nil)); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("patch = %d", w.Code)
	}
}

func TestServeEnterpriseConfigPutSavesAndKeepsTheSecret(t *testing.T) {
	enterpriseConfigEnv(t)

	body := map[string]any{
		"enabled": false,
		"kind":    "ldap",
		"ldap": map[string]any{
			"url":           "ldaps://ad.example:636",
			"base_dn":       "dc=corp",
			"user_filter":   "(sAMAccountName={{username}})",
			"bind_dn":       "cn=svc,dc=corp",
			"bind_password": "first-secret",
		},
	}
	w := callHandler(ServeEnterpriseConfig, newRequest(t, http.MethodPut, "/api/auth/enterprise/config", body))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "ldaps://ad.example:636", model.ConfigInstance.Auth.Enterprise.LDAP.URL)
	assert.Equal(t, "first-secret", model.ConfigInstance.Auth.Enterprise.LDAP.BindPassword)

	// The file was written where a restart would read it.
	raw, err := os.ReadFile(filepath.Join(model.DataDir, "config", "config.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(raw), "ldaps://ad.example:636")

	// Saving without the secret keeps the stored one (the panel never receives
	// it, so it cannot echo it back).
	body["ldap"].(map[string]any)["bind_password"] = ""
	w = callHandler(ServeEnterpriseConfig, newRequest(t, http.MethodPut, "/api/auth/enterprise/config", body))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "first-secret", model.ConfigInstance.Auth.Enterprise.LDAP.BindPassword)

	// An OIDC block replaces only its own fields and keeps its secret too.
	oidc := map[string]any{
		"kind": "oidc",
		"oidc": map[string]any{
			"issuer":        "https://idp.example",
			"client_id":     "clawbench",
			"client_secret": "oidc-secret",
			"scopes":        "openid email",
		},
	}
	w = callHandler(ServeEnterpriseConfig, newRequest(t, http.MethodPut, "/api/auth/enterprise/config", oidc))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "https://idp.example", model.ConfigInstance.Auth.Enterprise.OIDC.Issuer)
	assert.Equal(t, "oidc-secret", model.ConfigInstance.Auth.Enterprise.OIDC.ClientSecret)

	oidc["oidc"].(map[string]any)["client_secret"] = ""
	w = callHandler(ServeEnterpriseConfig, newRequest(t, http.MethodPut, "/api/auth/enterprise/config", oidc))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "oidc-secret", model.ConfigInstance.Auth.Enterprise.OIDC.ClientSecret)
	// The LDAP block is untouched when the patch omits it.
	assert.Equal(t, "ldaps://ad.example:636", model.ConfigInstance.Auth.Enterprise.LDAP.URL)
}

func TestServeEnterpriseConfigPutRejectsBadInput(t *testing.T) {
	enterpriseConfigEnv(t)

	broken := newRequest(t, http.MethodPut, "/api/auth/enterprise/config", nil)
	broken.Body = http.NoBody
	if w := callHandler(ServeEnterpriseConfig, broken); w.Code != http.StatusBadRequest {
		t.Fatalf("empty body = %d", w.Code)
	}
	if w := callHandler(ServeEnterpriseConfig, newRequest(t, http.MethodPut, "/api/auth/enterprise/config", "not-an-object")); w.Code != http.StatusBadRequest {
		t.Fatalf("bad body = %d", w.Code)
	}

	// An LDAP address that is not a URL fails validation before anything is
	// written.
	invalid := map[string]any{
		"enabled": true,
		"kind":    "ldap",
		"ldap":    map[string]any{"url": "not-a-url", "base_dn": "dc=corp", "user_filter": "(uid={{username}})"},
	}
	w := callHandler(ServeEnterpriseConfig, newRequest(t, http.MethodPut, "/api/auth/enterprise/config", invalid))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_config") {
		t.Fatalf("invalid config = %d (%s)", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(model.DataDir, "config", "config.yaml")); !os.IsNotExist(err) {
		t.Fatalf("a refused save must not write the file, got %v", err)
	}
}

func TestServeEnterpriseTestReportsFailuresWithoutADirectory(t *testing.T) {
	enterpriseConfigEnv(t)

	// An LDAP address that cannot be reached: the panel gets the reason, not a
	// generic 500.
	ldapBody := map[string]any{
		"kind": "ldap",
		"ldap": map[string]any{
			"url":         "ldaps://127.0.0.1:1",
			"base_dn":     "dc=corp",
			"user_filter": "(sAMAccountName={{username}})",
		},
	}
	w := callHandler(ServeEnterpriseTest, newRequest(t, http.MethodPost, "/api/auth/enterprise/test", ldapBody))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "test_failed") {
		t.Fatalf("ldap test = %d (%s)", w.Code, w.Body.String())
	}

	// An OIDC issuer that does not answer discovery.
	oidcBody := map[string]any{
		"kind": "oidc",
		"oidc": map[string]any{"issuer": "http://127.0.0.1:1", "client_id": "c", "client_secret": "s"},
	}
	w = callHandler(ServeEnterpriseTest, newRequest(t, http.MethodPost, "/api/auth/enterprise/test", oidcBody))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "test_failed") {
		t.Fatalf("oidc test = %d (%s)", w.Code, w.Body.String())
	}

	// An incomplete config is reported as a validation failure.
	w = callHandler(ServeEnterpriseTest, newRequest(t, http.MethodPost, "/api/auth/enterprise/test", map[string]any{"kind": "ldap"}))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_config") {
		t.Fatalf("invalid config = %d (%s)", w.Code, w.Body.String())
	}

	// Only POST is accepted.
	if w := callHandler(ServeEnterpriseTest, newRequest(t, http.MethodGet, "/api/auth/enterprise/test", nil)); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("get = %d", w.Code)
	}
}

func TestServeAuthIdentityReturnsTheLastVerifiedUser(t *testing.T) {
	enterpriseConfigEnv(t)
	model.ConfigInstance.Auth.Enterprise.Identity = model.EnterpriseIdentity{
		Username:    "zhangsan",
		DisplayName: "张三",
		Source:      model.EnterpriseKindLDAP,
	}

	w := callHandler(ServeAuthIdentity, newRequest(t, http.MethodGet, "/api/auth/identity", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "张三", body["display_name"])

	if w := callHandler(ServeAuthIdentity, newRequest(t, http.MethodPost, "/api/auth/identity", nil)); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("post = %d", w.Code)
	}
}

// oidcDiscoveryServer answers only the discovery document: the start endpoint
// never talks to the token or JWKS endpoints.
func oidcDiscoveryServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var srv *httptest.Server
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                srv.URL,
			"authorization_endpoint":                srv.URL + "/authorize",
			"token_endpoint":                        srv.URL + "/token",
			"jwks_uri":                              srv.URL + "/keys",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestServeEnterpriseOIDCStartRedirectsToTheProvider(t *testing.T) {
	enterpriseConfigEnv(t)
	idp := oidcDiscoveryServer(t)
	model.ConfigInstance.Auth.Enterprise = model.EnterpriseAuthConfig{
		Enabled: true,
		Kind:    model.EnterpriseKindOIDC,
		OIDC:    model.OIDCAuthConfig{Issuer: idp.URL, ClientID: "clawbench", ClientSecret: "s"},
	}

	w := callHandler(ServeEnterpriseOIDCStart, newRequest(t, http.MethodGet, "/api/auth/enterprise/oidc/start", nil))
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	loc := w.Header().Get("Location")
	assert.Contains(t, loc, idp.URL+"/authorize")
	assert.Contains(t, loc, "client_id=clawbench")
	assert.Contains(t, loc, "code_challenge=", "PKCE is part of the request")
	assert.Contains(t, loc, "state=")

	// The redirect URL is derived from the request when the panel leaves it
	// blank, so a fresh install works before IT registers the callback.
	req := newRequest(t, http.MethodGet, "/api/auth/enterprise/oidc/start", nil)
	req.Host = "clawbench.example:8443"
	req.Header.Set("X-Forwarded-Proto", "https")
	w = callHandler(ServeEnterpriseOIDCStart, req)
	require.Equal(t, http.StatusFound, w.Code)
	assert.Contains(t, w.Header().Get("Location"), "redirect_uri=https%3A%2F%2Fclawbench.example%3A8443%2Fapi%2Fauth%2Fenterprise%2Fcallback")

	// A disabled deployment answers 404 rather than starting a flow.
	model.ConfigInstance.Auth.Enterprise.Enabled = false
	if w := callHandler(ServeEnterpriseOIDCStart, newRequest(t, http.MethodGet, "/api/auth/enterprise/oidc/start", nil)); w.Code != http.StatusNotFound {
		t.Fatalf("disabled = %d", w.Code)
	}

	// Only GET starts a flow.
	if w := callHandler(ServeEnterpriseOIDCStart, newRequest(t, http.MethodPost, "/api/auth/enterprise/oidc/start", nil)); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("post = %d", w.Code)
	}
}
