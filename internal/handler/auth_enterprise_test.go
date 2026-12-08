package handler

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/service"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// enterpriseTestEnv saves and restores the enterprise block plus the limiter,
// so one test's failures cannot leak into the next.
func enterpriseTestEnv(t *testing.T) (teardown func()) {
	t.Helper()
	prev := model.ConfigInstance.Auth.Enterprise
	enterpriseLimiter.Lock()
	enterpriseLimiter.m = make(map[string]*enterpriseAttempt)
	enterpriseLimiter.Unlock()
	oidcFlows.Lock()
	oidcFlows.m = make(map[string]oidcFlow)
	oidcFlows.Unlock()
	return func() {
		model.ConfigInstance.Auth.Enterprise = prev
		enterpriseLimiter.Lock()
		enterpriseLimiter.m = make(map[string]*enterpriseAttempt)
		enterpriseLimiter.Unlock()
	}
}

func TestServeAuthMethods(t *testing.T) {
	teardown := enterpriseTestEnv(t)
	defer teardown()

	t.Run("enterprise off", func(t *testing.T) {
		model.ConfigInstance.Auth.Enterprise = model.EnterpriseAuthConfig{}
		w := callHandler(ServeAuthMethods, newRequest(t, http.MethodGet, "/api/auth/methods", nil))
		require.Equal(t, http.StatusOK, w.Code)

		var body struct {
			Local      bool `json:"local"`
			Enterprise struct {
				Enabled bool   `json:"enabled"`
				Kind    string `json:"kind"`
			} `json:"enterprise"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.True(t, body.Local, "the local password entry always exists")
		assert.False(t, body.Enterprise.Enabled)
	})

	t.Run("enterprise ldap on", func(t *testing.T) {
		cfg := model.EnterpriseAuthConfig{Enabled: true, Kind: model.EnterpriseKindLDAP, Default: true}
		cfg.Identity.DisplayName = "张三"
		model.ConfigInstance.Auth.Enterprise = cfg

		w := callHandler(ServeAuthMethods, newRequest(t, http.MethodGet, "/api/auth/methods", nil))
		var body struct {
			Enterprise struct {
				Enabled     bool   `json:"enabled"`
				Kind        string `json:"kind"`
				Default     bool   `json:"default"`
				DisplayName string `json:"display_name"`
			} `json:"enterprise"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		assert.True(t, body.Enterprise.Enabled)
		assert.Equal(t, model.EnterpriseKindLDAP, body.Enterprise.Kind)
		assert.True(t, body.Enterprise.Default)
		assert.Equal(t, "张三", body.Enterprise.DisplayName)
	})
}

func TestServeEnterpriseLogin_Disabled(t *testing.T) {
	teardown := enterpriseTestEnv(t)
	defer teardown()

	// OIDC enabled: the password endpoint must refuse rather than try LDAP.
	model.ConfigInstance.Auth.Enterprise = model.EnterpriseAuthConfig{Enabled: true, Kind: model.EnterpriseKindOIDC}
	w := callHandler(ServeEnterpriseLogin, newRequest(t, http.MethodPost, "/api/auth/enterprise/login", map[string]string{
		"username": "a", "password": "b",
	}))
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeEnterpriseLogin_EmptyCredentialsRejectedBeforeNetwork(t *testing.T) {
	teardown := enterpriseTestEnv(t)
	defer teardown()

	// Point at an address nothing listens on: an empty password must be
	// rejected WITHOUT dialing, so the test also proves the check is first.
	cfg := model.EnterpriseAuthConfig{Enabled: true, Kind: model.EnterpriseKindLDAP}
	cfg.LDAP.URL = "ldap://127.0.0.1:1"
	cfg.LDAP.BaseDN = "dc=x"
	cfg.LDAP.UserFilter = "(uid={{username}})"
	model.ConfigInstance.Auth.Enterprise = cfg

	for _, body := range []map[string]string{
		{"username": "alice", "password": ""},
		{"username": "", "password": "secret"},
	} {
		w := callHandler(ServeEnterpriseLogin, newRequest(t, http.MethodPost, "/api/auth/enterprise/login", body))
		assert.Equal(t, http.StatusUnauthorized, w.Code)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, "invalid_credentials", resp["error"])
	}
}

func TestServeEnterpriseLogin_DirectoryUnavailable(t *testing.T) {
	teardown := enterpriseTestEnv(t)
	defer teardown()

	cfg := model.EnterpriseAuthConfig{Enabled: true, Kind: model.EnterpriseKindLDAP}
	cfg.LDAP.URL = "ldap://127.0.0.1:1" // closed port
	cfg.LDAP.BaseDN = "dc=x"
	cfg.LDAP.UserFilter = "(uid={{username}})"
	model.ConfigInstance.Auth.Enterprise = cfg

	w := callHandler(ServeEnterpriseLogin, newRequest(t, http.MethodPost, "/api/auth/enterprise/login", map[string]string{
		"username": "alice", "password": "secret",
	}))
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)

	// A directory outage must NOT count toward the lockout budget.
	assert.False(t, enterpriseBlocked("192.0.2.1"))
}

func TestEnterpriseLimiter(t *testing.T) {
	enterpriseLimiter.Lock()
	enterpriseLimiter.m = make(map[string]*enterpriseAttempt)
	enterpriseLimiter.Unlock()
	defer func() {
		enterpriseLimiter.Lock()
		enterpriseLimiter.m = make(map[string]*enterpriseAttempt)
		enterpriseLimiter.Unlock()
	}()

	const ip = "203.0.113.9"
	assert.False(t, enterpriseBlocked(ip))
	enterpriseRecordFailure(ip)
	enterpriseRecordFailure(ip)
	assert.False(t, enterpriseBlocked(ip), "two failures are still allowed")
	enterpriseRecordFailure(ip)
	assert.True(t, enterpriseBlocked(ip), "the third failure pauses the source")

	enterpriseReset(ip)
	assert.False(t, enterpriseBlocked(ip))
}

func TestOIDCFlowIsSingleUse(t *testing.T) {
	oidcFlows.Lock()
	oidcFlows.m = make(map[string]oidcFlow)
	oidcFlows.Unlock()

	putOIDCFlow("state-1", oidcFlow{Nonce: "n", Verifier: "v", Expires: time.Now().Add(time.Minute)})
	_, ok := takeOIDCFlow("state-1")
	assert.True(t, ok)

	// Replay must fail: a callback URL copied twice is not two logins.
	_, ok = takeOIDCFlow("state-1")
	assert.False(t, ok)

	_, ok = takeOIDCFlow("never-issued")
	assert.False(t, ok)
}

func TestServeEnterpriseOIDCStart_Disabled(t *testing.T) {
	teardown := enterpriseTestEnv(t)
	defer teardown()

	model.ConfigInstance.Auth.Enterprise = model.EnterpriseAuthConfig{Enabled: true, Kind: model.EnterpriseKindLDAP}
	w := callHandler(ServeEnterpriseOIDCStart, newRequest(t, http.MethodGet, "/api/auth/enterprise/start", nil))
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestServeEnterpriseOIDCCallback_RejectsUnknownState(t *testing.T) {
	teardown := enterpriseTestEnv(t)
	defer teardown()

	cfg := model.EnterpriseAuthConfig{Enabled: true, Kind: model.EnterpriseKindOIDC}
	cfg.OIDC.Issuer = "https://issuer.example"
	cfg.OIDC.ClientID = "c"
	cfg.OIDC.ClientSecret = "s"
	model.ConfigInstance.Auth.Enterprise = cfg

	w := callHandler(ServeEnterpriseOIDCCallback, newRequest(t,
		http.MethodGet, "/api/auth/enterprise/callback?code=x&state=forged", nil))
	assert.Equal(t, http.StatusFound, w.Code)
	assert.Equal(t, "/login?sso_error=sso_expired", w.Header().Get("Location"))
}

func TestServeEnterpriseOIDCCallback_ProviderError(t *testing.T) {
	teardown := enterpriseTestEnv(t)
	defer teardown()

	cfg := model.EnterpriseAuthConfig{Enabled: true, Kind: model.EnterpriseKindOIDC}
	model.ConfigInstance.Auth.Enterprise = cfg

	w := callHandler(ServeEnterpriseOIDCCallback, newRequest(t,
		http.MethodGet, "/api/auth/enterprise/callback?error=access_denied", nil))
	assert.Equal(t, "/login?sso_error=sso_denied", w.Header().Get("Location"))
}

func TestEnterpriseErrorResponse(t *testing.T) {
	tests := []struct {
		err    error
		status int
		code   string
	}{
		{service.ErrEnterprisePasswordExpired, http.StatusForbidden, "password_expired"},
		{service.ErrEnterprisePasswordMustChange, http.StatusForbidden, "password_must_change"},
		{service.ErrEnterpriseAccountLocked, http.StatusForbidden, "account_locked"},
		{service.ErrEnterpriseAccountDisabled, http.StatusForbidden, "account_disabled"},
		{service.ErrEnterpriseAccountAmbiguous, http.StatusConflict, "account_ambiguous"},
		{service.ErrEnterpriseDirectoryUnavailable, http.StatusServiceUnavailable, "directory_unavailable"},
		{service.ErrEnterpriseInvalidCredentials, http.StatusUnauthorized, "invalid_credentials"},
	}
	for _, tc := range tests {
		status, code := enterpriseErrorResponse(tc.err)
		assert.Equal(t, tc.status, status, tc.code)
		assert.Equal(t, tc.code, code)
	}
}

func TestBuildEnterpriseConfigViewHidesSecrets(t *testing.T) {
	cfg := model.EnterpriseAuthConfig{Enabled: true, Kind: model.EnterpriseKindLDAP}
	cfg.LDAP.BindPassword = "should-not-leak"
	cfg.OIDC.ClientSecret = "also-secret"

	v := buildEnterpriseConfigView(cfg)
	assert.True(t, v.LDAP.BindPasswordSet)
	assert.True(t, v.OIDC.ClientSecretSet)

	raw, err := json.Marshal(v)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "should-not-leak")
	assert.NotContains(t, string(raw), "also-secret")
}

// The enterprise switch is the only thing standing between "no local password"
// and open access. This pins the decision at the HANDLER level, not just in
// model.AuthRequired, so a revert of ServeAuthCheck's branch fails here.
func TestServeAuthCheck_EnterpriseEnabledClosesOpenAccess(t *testing.T) {
	origSession, origCookie := model.SessionToken, model.CookieToken
	origEnabled := model.ConfigInstance.Auth.Enterprise.Enabled
	defer func() {
		model.SessionToken, model.CookieToken = origSession, origCookie
		model.ConfigInstance.Auth.Enterprise.Enabled = origEnabled
	}()

	model.SessionToken, model.CookieToken = "", ""

	model.ConfigInstance.Auth.Enterprise.Enabled = true
	w := callHandler(ServeAuthCheck, newRequest(t, http.MethodGet, "/api/me", nil))
	assert.Equal(t, http.StatusUnauthorized, w.Code,
		"enterprise login on + no local password must still require a session")

	model.ConfigInstance.Auth.Enterprise.Enabled = false
	w = callHandler(ServeAuthCheck, newRequest(t, http.MethodGet, "/api/me", nil))
	assert.Equal(t, http.StatusOK, w.Code,
		"with neither a password nor enterprise login the deployment stays open")
}

// Enabling enterprise login without a local password would leave no way back in
// when the directory is down. The save must be refused instead.
func TestServeEnterpriseConfigPut_RequiresLocalPasswordToEnable(t *testing.T) {
	teardown := enterpriseTestEnv(t)
	defer teardown()

	// LocalPasswordConfigured also looks at the bcrypt hash, which earlier tests
	// in this package leave behind after loading a fixture config. Clear all
	// three or this test's premise ("no local password") depends on test order.
	origSession, origCookie, origHash := model.SessionToken, model.CookieToken, model.PasswordHash
	defer func() {
		model.SessionToken, model.CookieToken, model.PasswordHash = origSession, origCookie, origHash
	}()
	model.SessionToken, model.CookieToken, model.PasswordHash = "", "", nil
	model.ConfigInstance.Auth.Enterprise = model.EnterpriseAuthConfig{}

	body := map[string]any{
		"enabled": true,
		"kind":    "ldap",
		"ldap": map[string]any{
			"url":         "ldaps://ad.example:636",
			"base_dn":     "dc=corp",
			"user_filter": "(sAMAccountName={{username}})",
		},
	}
	w := callHandler(ServeEnterpriseConfig, newRequest(t, http.MethodPut, "/api/auth/enterprise/config", body))
	assert.Equal(t, http.StatusBadRequest, w.Code)

	var resp map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "local_password_required", resp["error"])
	assert.False(t, model.ConfigInstance.Auth.Enterprise.Enabled,
		"a refused save must not flip the in-memory switch")
}
