package service

import (
	"context"
	"errors"
	"testing"

	"github.com/go-ldap/ldap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

// ldapBindError builds the *ldap.Error Active Directory returns on a failed
// bind: result code 49 plus the real reason in the diagnostic message.
func ldapBindError(dataCode string) error {
	e := &ldap.Error{ResultCode: ldap.LDAPResultInvalidCredentials}
	if dataCode != "" {
		e.Err = errors.New("ldap: error code 49 - 80090308: LdapErr: DSID-0C090447, comment: AcceptSecurityContext error, data " +
			dataCode + ", v3839")
	}
	return e
}

func TestClassifyLDAPBindError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want error
	}{
		{"plain wrong password", ldapBindError(""), ErrEnterpriseInvalidCredentials},
		{"data 52e wrong password", ldapBindError("52e"), ErrEnterpriseInvalidCredentials},
		{"data 532 password expired", ldapBindError("532"), ErrEnterprisePasswordExpired},
		{"data 773 must change", ldapBindError("773"), ErrEnterprisePasswordMustChange},
		{"data 775 locked", ldapBindError("775"), ErrEnterpriseAccountLocked},
		{"data 533 disabled", ldapBindError("533"), ErrEnterpriseAccountDisabled},
		{"data 701 account expired", ldapBindError("701"), ErrEnterpriseAccountDisabled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyLDAPBindError(tc.err)
			assert.True(t, errors.Is(got, tc.want), "got %v", got)
		})
	}

	t.Run("network error is not a credential verdict", func(t *testing.T) {
		err := classifyLDAPBindError(errors.New("dial tcp: connection refused"))
		assert.True(t, errors.Is(err, ErrEnterpriseDirectoryUnavailable))
		assert.False(t, errors.Is(err, ErrEnterpriseInvalidCredentials),
			"a network failure must never be reported as a wrong password")
	})
}

func TestAuthenticateLDAPRejectsEmptyInputBeforeDialing(t *testing.T) {
	// The URL points at a closed port: if the empty-password check were not
	// first, this would come back as "directory unavailable" instead.
	cfg := model.LDAPAuthConfig{
		URL:        "ldap://127.0.0.1:1",
		BaseDN:     "dc=corp",
		UserFilter: "(uid={{username}})",
	}
	for _, tc := range []struct{ user, pass string }{
		{"alice", ""},
		{"", "secret"},
		{"   ", "secret"},
	} {
		_, err := AuthenticateLDAP(context.Background(), cfg, tc.user, tc.pass)
		assert.True(t, errors.Is(err, ErrEnterpriseInvalidCredentials), "%q/%q -> %v", tc.user, tc.pass, err)
	}
}

func TestAuthenticateLDAPUnreachable(t *testing.T) {
	cfg := model.LDAPAuthConfig{
		URL:        "ldap://127.0.0.1:1",
		BaseDN:     "dc=corp",
		UserFilter: "(uid={{username}})",
	}
	_, err := AuthenticateLDAP(context.Background(), cfg, "alice", "secret")
	assert.True(t, errors.Is(err, ErrEnterpriseDirectoryUnavailable))
}

func TestIdentityFromLDAPEntry(t *testing.T) {
	cfg := model.LDAPAuthConfig{
		AttrDisplayName: "displayName",
		AttrEmail:       "mail",
		AttrDepartment:  "department",
		AttrEmployeeID:  "employeeID",
		AttrTitle:       "title",
	}
	entry := &ldap.Entry{
		DN: "CN=张三,OU=研发,DC=corp",
		Attributes: []*ldap.EntryAttribute{
			{Name: "displayName", Values: []string{"张三"}},
			{Name: "mail", Values: []string{"zhangsan@corp.example"}},
			{Name: "department", Values: []string{"研发部"}},
			{Name: "employeeID", Values: []string{"E1001"}},
			{Name: "title", Values: []string{"工程师"}},
		},
	}
	id := identityFromLDAPEntry(entry, cfg, "zhangsan")
	assert.Equal(t, "zhangsan", id.Username)
	assert.Equal(t, "张三", id.DisplayName)
	assert.Equal(t, "研发部", id.Department)
	assert.Equal(t, "E1001", id.EmployeeID)
	assert.Equal(t, model.EnterpriseKindLDAP, id.Source)
	assert.False(t, id.VerifiedAt.IsZero())

	t.Run("missing attributes leave empty values, never the DN", func(t *testing.T) {
		barren := &ldap.Entry{DN: "CN=x,DC=corp"}
		id := identityFromLDAPEntry(barren, cfg, "zhangsan")
		assert.Empty(t, id.DisplayName)
		assert.Equal(t, "zhangsan", id.DisplayOrUsername(), "falls back to the login name")
	})
}

func TestClaimString(t *testing.T) {
	claims := map[string]any{
		"name":   " 张三 ",
		"email":  "z@corp.example",
		"groups": []any{"g1", "g2"},
		"strs":   []string{"s1"},
		"emp":    float64(1001),
	}
	assert.Equal(t, "张三", claimString(claims, "name"))
	assert.Equal(t, "g1", claimString(claims, "groups"))
	assert.Equal(t, "s1", claimString(claims, "strs"))
	assert.Equal(t, "1001", claimString(claims, "emp"))
	assert.Equal(t, "", claimString(claims, "missing"))
	assert.Equal(t, "", claimString(claims, ""), "unset mapping yields nothing")
}

func TestOIDCIdentityFromClaims(t *testing.T) {
	c := &OIDCClient{cfg: model.OIDCAuthConfig{
		ClaimDisplayName: "name",
		ClaimEmail:       "email",
		ClaimDepartment:  "dept",
		ClaimEmployeeID:  "eid",
		ClaimTitle:       "job",
	}}
	id := c.identityFromClaims(map[string]any{
		"preferred_username": "zhangsan",
		"name":               "张三",
		"email":              "z@corp.example",
		"dept":               "研发部",
		"eid":                "E1",
		"job":                "工程师",
	})
	assert.Equal(t, "zhangsan", id.Username)
	assert.Equal(t, "张三", id.DisplayName)
	assert.Equal(t, "研发部", id.Department)
	assert.Equal(t, model.EnterpriseKindOIDC, id.Source)

	t.Run("falls back sub then email for the username and name for display", func(t *testing.T) {
		id := c.identityFromClaims(map[string]any{"sub": "abc-123", "email": "z@corp"})
		assert.Equal(t, "z@corp", id.Username)
		assert.Equal(t, "z@corp", id.DisplayName, "display falls back to the username")
	})
}

func TestFirstNonEmpty(t *testing.T) {
	assert.Equal(t, "b", firstNonEmpty("", "  ", " b ", "c"))
	assert.Equal(t, "", firstNonEmpty("", ""))
}

func TestCompactNonEmpty(t *testing.T) {
	assert.Equal(t, []string{"a", "b"}, compactNonEmpty([]string{"a", " ", "", "b"}))
	require.Empty(t, compactNonEmpty(nil))
}

func TestNewOIDCClientRejectsUnreachableIssuer(t *testing.T) {
	_, err := NewOIDCClient(context.Background(), model.OIDCAuthConfig{
		Issuer:       "https://127.0.0.1:1",
		ClientID:     "c",
		ClientSecret: "s",
	}, "http://localhost/cb")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrEnterpriseDirectoryUnavailable))
}
