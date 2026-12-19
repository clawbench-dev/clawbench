package service_test

import (
	"errors"
	"testing"

	"github.com/go-ldap/ldap/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dbmig "clawbench/internal/db"
	"clawbench/internal/model"
	"clawbench/internal/service"
)

// --- LDAP error classification ----------------------------------------------

func TestClassifyLDAPBindErrorMapsEveryDirectoryCode(t *testing.T) {
	ldapErr := func(code uint16, msg string) error {
		return &ldap.Error{ResultCode: code, Err: errors.New(msg)}
	}
	cases := []struct {
		err  error
		want error
	}{
		{ldapErr(ldap.LDAPResultInvalidCredentials, "data 532"), service.ErrEnterprisePasswordExpired},
		{ldapErr(ldap.LDAPResultInvalidCredentials, "data 773"), service.ErrEnterprisePasswordMustChange},
		{ldapErr(ldap.LDAPResultInvalidCredentials, "data 775"), service.ErrEnterpriseAccountLocked},
		{ldapErr(ldap.LDAPResultInvalidCredentials, "data 533"), service.ErrEnterpriseAccountDisabled},
		{ldapErr(ldap.LDAPResultInvalidCredentials, "data 701"), service.ErrEnterpriseAccountDisabled},
		{ldapErr(ldap.LDAPResultInvalidCredentials, "data 52e"), service.ErrEnterpriseInvalidCredentials},
	}
	for _, c := range cases {
		if got := service.ClassifyLDAPBindErrorForTest(c.err); !errors.Is(got, c.want) {
			t.Errorf("classify(%v) = %v, want %v", c.err, got, c.want)
		}
	}

	// A connection failure is not a credential verdict: it must stay
	// distinguishable from "wrong password" or the user retries into a lockout.
	timeout := ldapErr(ldap.LDAPResultBusy, "timeout")
	if got := service.ClassifyLDAPBindErrorForTest(timeout); !errors.Is(got, service.ErrEnterpriseDirectoryUnavailable) {
		t.Fatalf("timeout = %v, want directory-unavailable", got)
	}
}

// --- OIDC claim mapping -----------------------------------------------------

func TestOIDCIdentityFromClaims(t *testing.T) {
	cfg := model.OIDCAuthConfig{
		ClaimDisplayName: "name",
		ClaimEmail:       "email",
		ClaimDepartment:  "dept",
		ClaimEmployeeID:  "employee_id",
		ClaimTitle:       "title",
	}
	claims := map[string]any{
		"preferred_username": "zhangsan",
		"name":               " 张三 ",
		"email":              []any{"z@example.com"},
		"dept":               []string{"研发部"},
		"employee_id":        float64(1001),
		"title":              "",
	}
	id := service.OIDCIdentityForTest(cfg, claims)
	if id.Username != "zhangsan" || id.DisplayName != "张三" {
		t.Fatalf("identity = %+v", id)
	}
	if id.Email != "z@example.com" || id.Department != "研发部" || id.EmployeeID != "1001" {
		t.Fatalf("identity = %+v", id)
	}
	if id.Source != model.EnterpriseKindOIDC || id.VerifiedAt.IsZero() {
		t.Fatalf("identity = %+v, want the OIDC source and a timestamp", id)
	}

	// Without a preferred_username the email (then the subject) is the name,
	// and without a display name the username stands in for it.
	fallback := service.OIDCIdentityForTest(model.OIDCAuthConfig{}, map[string]any{
		"email": "li@example.com",
	})
	if fallback.Username != "li@example.com" || fallback.DisplayName != "li@example.com" {
		t.Fatalf("fallback identity = %+v", fallback)
	}
	subject := service.OIDCIdentityForTest(model.OIDCAuthConfig{}, map[string]any{"sub": "abc-123"})
	if subject.Username != "abc-123" || subject.DisplayName != "abc-123" {
		t.Fatalf("subject identity = %+v", subject)
	}
}

func TestNewOIDCClientReportsDiscoveryFailure(t *testing.T) {
	_, err := service.NewOIDCClient(t.Context(), model.OIDCAuthConfig{
		Issuer:   "http://127.0.0.1:1/nope",
		ClientID: "client",
	}, "http://localhost/callback")
	if !errors.Is(err, service.ErrEnterpriseDirectoryUnavailable) {
		t.Fatalf("err = %v, want directory-unavailable", err)
	}
}

// --- conversation index backfill -------------------------------------------

func TestMigrateChatMessagePreviewsBackfillsAssistantRows(t *testing.T) {
	db := setupDB(t)
	_, err := db.Exec(`INSERT INTO chat_sessions (id, project_id, backend, session_type, title) VALUES ('s1', 1, 'claude', 'chat', 'T')`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO chat_history (project_id, session_id, role, content, preview, backend) VALUES
		(1, 's1', 'assistant', '{"blocks":[{"type":"text","text":"conclusion"}]}', '', 'claude'),
		(1, 's1', 'user', 'question', '', 'claude'),
		(1, 's1', 'assistant', 'plain answer', '', 'claude')`)
	require.NoError(t, err)

	if !dbmig.MigrateChatMessagePreviews() {
		t.Fatal("the backfill must report success")
	}

	rows, err := db.Query(`SELECT role, preview FROM chat_history ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var previews []string
	for rows.Next() {
		var role, preview string
		require.NoError(t, rows.Scan(&role, &preview))
		previews = append(previews, role+":"+preview)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"assistant:conclusion", "user:", "assistant:plain answer"}, previews)

	// Idempotent: a second pass finds nothing to fill and still succeeds.
	assert.True(t, dbmig.MigrateChatMessagePreviews())
}
