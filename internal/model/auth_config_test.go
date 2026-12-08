package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnterpriseDefaults(t *testing.T) {
	var e EnterpriseAuthConfig
	e.ApplyEnterpriseDefaults()

	assert.Equal(t, EnterpriseKindLDAP, e.Kind)
	assert.Equal(t, "(sAMAccountName={{username}})", e.LDAP.UserFilter)
	assert.Equal(t, "displayName", e.LDAP.AttrDisplayName)
	assert.Equal(t, "mail", e.LDAP.AttrEmail)
	assert.Equal(t, "department", e.LDAP.AttrDepartment)
	assert.Equal(t, "employeeID", e.LDAP.AttrEmployeeID)
	assert.Equal(t, "title", e.LDAP.AttrTitle)
	assert.Equal(t, "openid profile email", e.OIDC.Scopes)
	assert.Equal(t, "name", e.OIDC.ClaimDisplayName)
}

func TestEnterpriseDefaultsKeepExplicitValues(t *testing.T) {
	e := EnterpriseAuthConfig{
		Kind: EnterpriseKindOIDC,
		LDAP: LDAPAuthConfig{UserFilter: "(uid={{username}})", AttrDisplayName: "cn"},
		OIDC: OIDCAuthConfig{Issuer: "https://login.example.com/", Scopes: "openid"},
	}
	e.ApplyEnterpriseDefaults()

	assert.Equal(t, EnterpriseKindOIDC, e.Kind)
	assert.Equal(t, "(uid={{username}})", e.LDAP.UserFilter)
	assert.Equal(t, "cn", e.LDAP.AttrDisplayName)
	assert.Equal(t, "https://login.example.com", e.OIDC.Issuer, "trailing slash trimmed")
	assert.Equal(t, "openid", e.OIDC.Scopes)
}

func TestEnterpriseValidateDisabledIsInert(t *testing.T) {
	// A half-filled block must be savable while the feature is off.
	e := EnterpriseAuthConfig{Enabled: false, Kind: EnterpriseKindLDAP}
	require.NoError(t, e.Validate())
}

func TestEnterpriseValidateLDAP(t *testing.T) {
	valid := func() EnterpriseAuthConfig {
		e := EnterpriseAuthConfig{
			Enabled: true,
			Kind:    EnterpriseKindLDAP,
			LDAP: LDAPAuthConfig{
				URL:        "ldaps://ad.corp.example:636",
				BaseDN:     "dc=corp,dc=example",
				UserFilter: "(sAMAccountName={{username}})",
			},
		}
		e.ApplyEnterpriseDefaults()
		return e
	}
	require.NoError(t, valid().Validate())

	tests := []struct {
		name   string
		mutate func(*EnterpriseAuthConfig)
		want   string
	}{
		{"missing url", func(e *EnterpriseAuthConfig) { e.LDAP.URL = "" }, "ldap url is required"},
		{"bad scheme", func(e *EnterpriseAuthConfig) { e.LDAP.URL = "http://ad.corp" }, "scheme must be ldap or ldaps"},
		{"missing base", func(e *EnterpriseAuthConfig) { e.LDAP.BaseDN = "" }, "base_dn is required"},
		{"filter without placeholder", func(e *EnterpriseAuthConfig) { e.LDAP.UserFilter = "(uid=*)" }, "must contain {{username}}"},
		{"starttls over ldaps", func(e *EnterpriseAuthConfig) {
			e.LDAP.StartTLS = true
		}, "start_tls cannot be combined with ldaps://"},
		{"unknown kind", func(e *EnterpriseAuthConfig) { e.Kind = "saml" }, "unknown enterprise login kind"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := valid()
			tc.mutate(&e)
			err := e.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestEnterpriseValidateOIDC(t *testing.T) {
	valid := func() EnterpriseAuthConfig {
		e := EnterpriseAuthConfig{
			Enabled: true,
			Kind:    EnterpriseKindOIDC,
			OIDC: OIDCAuthConfig{
				Issuer:       "https://login.corp.example",
				ClientID:     "clawbench",
				ClientSecret: "secret",
			},
		}
		e.ApplyEnterpriseDefaults()
		return e
	}
	require.NoError(t, valid().Validate())

	t.Run("http issuer only allowed on loopback", func(t *testing.T) {
		e := valid()
		e.OIDC.Issuer = "http://login.corp.example"
		require.Error(t, e.Validate())

		e.OIDC.Issuer = "http://localhost:8080"
		require.NoError(t, e.Validate())
	})

	t.Run("client id and secret required", func(t *testing.T) {
		e := valid()
		e.OIDC.ClientID = ""
		require.Error(t, e.Validate())

		e = valid()
		e.OIDC.ClientSecret = ""
		require.Error(t, e.Validate())
	})

	t.Run("redirect url must be absolute http(s)", func(t *testing.T) {
		e := valid()
		e.OIDC.RedirectURL = "/callback"
		require.Error(t, e.Validate())

		e.OIDC.RedirectURL = "https://cb.example.com/api/auth/enterprise/callback"
		require.NoError(t, e.Validate())
	})
}

func TestOfflineAllowed(t *testing.T) {
	e := EnterpriseAuthConfig{OfflineGraceDays: 7}
	assert.True(t, e.OfflineAllowed(time.Now().Add(-24*time.Hour)))
	assert.False(t, e.OfflineAllowed(time.Now().Add(-8*24*time.Hour)))
	assert.False(t, e.OfflineAllowed(time.Time{}), "no snapshot means no offline login")

	zero := EnterpriseAuthConfig{}
	assert.True(t, zero.OfflineAllowed(time.Now().Add(-3*24*time.Hour)), "0 means the 7-day default")

	disabled := EnterpriseAuthConfig{OfflineGraceDays: -1}
	assert.False(t, disabled.OfflineAllowed(time.Now()))

	assert.Equal(t, time.Duration(0), disabled.OfflineGraceWindow())
	assert.Equal(t, time.Duration(MaxEnterpriseOfflineGraceDays)*24*time.Hour,
		EnterpriseAuthConfig{OfflineGraceDays: 1000}.OfflineGraceWindow())
}

func TestAuthRequired(t *testing.T) {
	origSession, origCookie := SessionToken, CookieToken
	origEnabled := ConfigInstance.Auth.Enterprise.Enabled
	defer func() {
		SessionToken, CookieToken = origSession, origCookie
		ConfigInstance.Auth.Enterprise.Enabled = origEnabled
	}()

	SessionToken, CookieToken = "", ""
	ConfigInstance.Auth.Enterprise.Enabled = false
	assert.False(t, AuthRequired(), "nothing configured means open access")

	// An enabled enterprise login closes the deployment even with no local
	// password — otherwise an empty password would walk straight in.
	ConfigInstance.Auth.Enterprise.Enabled = true
	assert.True(t, AuthRequired())

	ConfigInstance.Auth.Enterprise.Enabled = false
	SessionToken = "sha"
	assert.True(t, AuthRequired())
}

// TestLocalPasswordConfigured pins what counts as "the emergency way back in".
//
// It is the password hash, not the session cookie: a deployment can hold a
// cookie token (issued by a login) and still have no password to type. The
// enterprise-login invariant depends on this distinction.
func TestLocalPasswordConfigured(t *testing.T) {
	origSession, origCookie, origHash := SessionToken, CookieToken, PasswordHash
	defer func() { SessionToken, CookieToken, PasswordHash = origSession, origCookie, origHash }()

	SessionToken, CookieToken, PasswordHash = "", "", nil
	assert.False(t, LocalPasswordConfigured())

	// A cookie token alone is not a password.
	CookieToken = "cookie"
	assert.False(t, LocalPasswordConfigured())

	// SHA-256 mode keeps the hash in SessionToken.
	SessionToken = "sha256:abc"
	assert.True(t, LocalPasswordConfigured())

	// bcrypt mode keeps it in PasswordHash.
	SessionToken = ""
	PasswordHash = []byte("bcrypt")
	assert.True(t, LocalPasswordConfigured())
}

func TestEnterpriseIdentityDisplay(t *testing.T) {
	assert.Equal(t, "张三", EnterpriseIdentity{Username: "zhangsan", DisplayName: " 张三 "}.DisplayOrUsername())
	assert.Equal(t, "zhangsan", EnterpriseIdentity{Username: "zhangsan"}.DisplayOrUsername())
	assert.Equal(t, "", EnterpriseIdentity{}.DisplayOrUsername())
	assert.True(t, EnterpriseIdentity{}.IsZero())
	assert.False(t, EnterpriseIdentity{VerifiedAt: time.Now()}.IsZero())
}

func TestEnterpriseEnabledBlocksOpenAccessWhenNoPassword(t *testing.T) {
	// ServeAuthCheck's open-access branch is the same predicate; guard it at
	// the model level so a future change cannot reintroduce the hole.
	origSession, origCookie := SessionToken, CookieToken
	origEnabled := ConfigInstance.Auth.Enterprise.Enabled
	defer func() {
		SessionToken, CookieToken = origSession, origCookie
		ConfigInstance.Auth.Enterprise.Enabled = origEnabled
	}()
	SessionToken, CookieToken = "", ""
	ConfigInstance.Auth.Enterprise.Enabled = true
	require.True(t, AuthRequired())
}
