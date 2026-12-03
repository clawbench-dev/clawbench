package service

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-ldap/ldap/v3"
	"golang.org/x/oauth2"

	"clawbench/internal/model"
)

// Enterprise login failures. They are sentinels rather than free-form errors
// because the handler has to map each one onto a different message: "wrong
// password" and "your password expired" need different advice, and a directory
// that cannot be reached must not be reported as a wrong password (that would
// send the user into a retry loop and, on AD, lock the account).
var (
	ErrEnterpriseInvalidCredentials   = errors.New("enterprise: invalid credentials")
	ErrEnterprisePasswordExpired      = errors.New("enterprise: password expired")
	ErrEnterprisePasswordMustChange   = errors.New("enterprise: password must change")
	ErrEnterpriseAccountLocked        = errors.New("enterprise: account locked")
	ErrEnterpriseAccountDisabled      = errors.New("enterprise: account disabled")
	ErrEnterpriseAccountAmbiguous     = errors.New("enterprise: multiple accounts match")
	ErrEnterpriseDirectoryUnavailable = errors.New("enterprise: directory unavailable")
)

const (
	enterpriseDialTimeout     = 5 * time.Second
	enterpriseSearchSizeLimit = 2 // one match plus one to detect ambiguity
	enterpriseSearchTimeLimit = 5 // seconds
	enterpriseOIDCTimeout     = 10 * time.Second
)

// AuthenticateLDAP verifies username/password against the configured directory
// and returns the identity snapshot the directory reports.
//
// The verification is two binds: a service account looks the user up (so the
// search does not depend on the user's own read rights), then a second
// connection binds as the user's DN with the supplied password. The second
// connection is deliberate — a failed user bind can leave a connection in a
// state where the next operation is unreliable.
func AuthenticateLDAP(ctx context.Context, cfg model.LDAPAuthConfig, username, password string) (*model.EnterpriseIdentity, error) {
	username = strings.TrimSpace(username)
	// An empty password is not "no password configured": LDAP treats it as an
	// unauthenticated bind and answers SUCCESS, which would let anyone in.
	if username == "" || password == "" {
		return nil, ErrEnterpriseInvalidCredentials
	}

	conn, err := dialEnterpriseLDAP(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEnterpriseDirectoryUnavailable, err)
	}
	defer conn.Close()

	if cfg.BindDN != "" {
		if err := conn.Bind(cfg.BindDN, cfg.BindPassword); err != nil {
			return nil, fmt.Errorf("%w: service account bind failed", ErrEnterpriseDirectoryUnavailable)
		}
	}

	entry, err := searchEnterpriseUser(conn, cfg, username)
	if err != nil {
		return nil, err
	}

	userConn, err := dialEnterpriseLDAP(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEnterpriseDirectoryUnavailable, err)
	}
	defer userConn.Close()
	if err := userConn.Bind(entry.DN, password); err != nil {
		return nil, classifyLDAPBindError(err)
	}

	return identityFromLDAPEntry(entry, cfg, username), nil
}

// TestLDAPConnection checks the parts a login would exercise without knowing
// the user's password: reachability, TLS, the service bind, the base DN and
// (when a sample username is given) the user filter.
//
// It returns the attributes found for the sample user so the settings panel can
// show what the mapping actually produced.
func TestLDAPConnection(ctx context.Context, cfg model.LDAPAuthConfig, sampleUsername string) (map[string]string, error) {
	conn, err := dialEnterpriseLDAP(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	if cfg.BindDN != "" {
		if err := conn.Bind(cfg.BindDN, cfg.BindPassword); err != nil {
			return nil, fmt.Errorf("service account bind failed: %w", err)
		}
	}

	// Prove the base DN exists even when no sample user is supplied.
	if _, err := conn.Search(ldap.NewSearchRequest(
		cfg.BaseDN,
		ldap.ScopeBaseObject,
		ldap.NeverDerefAliases,
		0, 1, false,
		"(objectClass=*)",
		[]string{"objectClass"},
		nil,
	)); err != nil {
		return nil, fmt.Errorf("base_dn search failed: %w", err)
	}

	sampleUsername = strings.TrimSpace(sampleUsername)
	if sampleUsername == "" {
		return map[string]string{}, nil
	}
	entry, err := searchEnterpriseUser(conn, cfg, sampleUsername)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"dn":           entry.DN,
		"display_name": strings.TrimSpace(entry.GetAttributeValue(cfg.AttrDisplayName)),
		"email":        strings.TrimSpace(entry.GetAttributeValue(cfg.AttrEmail)),
		"department":   strings.TrimSpace(entry.GetAttributeValue(cfg.AttrDepartment)),
		"employee_id":  strings.TrimSpace(entry.GetAttributeValue(cfg.AttrEmployeeID)),
		"title":        strings.TrimSpace(entry.GetAttributeValue(cfg.AttrTitle)),
	}, nil
}

func dialEnterpriseLDAP(ctx context.Context, cfg model.LDAPAuthConfig) (*ldap.Conn, error) {
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: cfg.InsecureSkipVerify, //nolint:gosec // opt-in, documented in the settings panel
	}
	dialer := &net.Dialer{Timeout: enterpriseDialTimeout}
	conn, err := ldap.DialURL(cfg.URL, ldap.DialWithDialer(dialer), ldap.DialWithTLSConfig(tlsCfg))
	if err != nil {
		return nil, err
	}
	conn.SetTimeout(enterpriseDialTimeout)
	if cfg.StartTLS {
		if err := conn.StartTLS(tlsCfg); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func searchEnterpriseUser(conn *ldap.Conn, cfg model.LDAPAuthConfig, username string) (*ldap.Entry, error) {
	filter := strings.ReplaceAll(cfg.UserFilter, "{{username}}", ldap.EscapeFilter(username))
	attrs := compactNonEmpty([]string{
		cfg.AttrDisplayName,
		cfg.AttrEmail,
		cfg.AttrDepartment,
		cfg.AttrEmployeeID,
		cfg.AttrTitle,
	})
	res, err := conn.Search(ldap.NewSearchRequest(
		cfg.BaseDN,
		ldap.ScopeWholeSubtree,
		ldap.NeverDerefAliases,
		enterpriseSearchSizeLimit, enterpriseSearchTimeLimit, false,
		filter,
		attrs,
		nil,
	))
	if err != nil {
		return nil, fmt.Errorf("%w: user search failed", ErrEnterpriseDirectoryUnavailable)
	}
	switch len(res.Entries) {
	case 0:
		return nil, ErrEnterpriseInvalidCredentials
	case 1:
		return res.Entries[0], nil
	default:
		// Two matches mean the filter is not unique. Refusing is safer than
		// picking one: the wrong account would be reported as "verified".
		return nil, ErrEnterpriseAccountAmbiguous
	}
}

var ldapDataCode = regexp.MustCompile(`data ([0-9]{3})`)

// classifyLDAPBindError turns an AD bind failure into a user-facing verdict.
// Active Directory puts the real reason in the diagnostic message ("data 532,
// password expired") while the protocol code is always 49.
func classifyLDAPBindError(err error) error {
	var lerr *ldap.Error
	if errors.As(err, &lerr) {
		if lerr.ResultCode == ldap.LDAPResultInvalidCredentials {
			if lerr.Err != nil {
				if m := ldapDataCode.FindStringSubmatch(lerr.Err.Error()); len(m) == 2 {
					switch m[1] {
					case "532":
						return ErrEnterprisePasswordExpired
					case "773":
						return ErrEnterprisePasswordMustChange
					case "775":
						return ErrEnterpriseAccountLocked
					case "533", "701":
						return ErrEnterpriseAccountDisabled
					}
				}
			}
			return ErrEnterpriseInvalidCredentials
		}
	}
	// Timeout / refused / TLS failure: not a credential verdict.
	return fmt.Errorf("%w: %v", ErrEnterpriseDirectoryUnavailable, err)
}

func identityFromLDAPEntry(entry *ldap.Entry, cfg model.LDAPAuthConfig, username string) *model.EnterpriseIdentity {
	get := func(attr string) string {
		if strings.TrimSpace(attr) == "" {
			return ""
		}
		return strings.TrimSpace(entry.GetAttributeValue(attr))
	}
	return &model.EnterpriseIdentity{
		Username:    username,
		DisplayName: get(cfg.AttrDisplayName),
		Email:       get(cfg.AttrEmail),
		Department:  get(cfg.AttrDepartment),
		EmployeeID:  get(cfg.AttrEmployeeID),
		Title:       get(cfg.AttrTitle),
		Source:      model.EnterpriseKindLDAP,
		VerifiedAt:  time.Now().UTC(),
	}
}

// OIDCClient wraps the discovery document and the token exchange for one
// single-sign-on provider. It is built per login attempt because the provider
// metadata is cached by go-oidc, while the redirect URL depends on the request.
type OIDCClient struct {
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
	config   oauth2.Config
	cfg      model.OIDCAuthConfig
}

// NewOIDCClient performs discovery against the issuer and prepares the
// authorization-code configuration.
func NewOIDCClient(ctx context.Context, cfg model.OIDCAuthConfig, redirectURL string) (*OIDCClient, error) {
	ctx, cancel := context.WithTimeout(ctx, enterpriseOIDCTimeout)
	defer cancel()

	provider, err := oidc.NewProvider(ctx, cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("%w: discovery failed: %v", ErrEnterpriseDirectoryUnavailable, err)
	}
	scopes := strings.Fields(cfg.Scopes)
	if !slices.Contains(scopes, oidc.ScopeOpenID) {
		scopes = append([]string{oidc.ScopeOpenID}, scopes...)
	}
	return &OIDCClient{
		provider: provider,
		verifier: provider.Verifier(&oidc.Config{ClientID: cfg.ClientID}),
		config: oauth2.Config{
			ClientID:     cfg.ClientID,
			ClientSecret: cfg.ClientSecret,
			Endpoint:     provider.Endpoint(),
			RedirectURL:  redirectURL,
			Scopes:       scopes,
		},
		cfg: cfg,
	}, nil
}

// AuthCodeURL builds the URL the browser is sent to, binding the request to a
// state value, a nonce and a PKCE verifier.
func (c *OIDCClient) AuthCodeURL(state, nonce, pkceVerifier string) string {
	return c.config.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(pkceVerifier))
}

// Exchange redeems the authorization code and returns the verified identity.
func (c *OIDCClient) Exchange(ctx context.Context, code, pkceVerifier, nonce string) (*model.EnterpriseIdentity, error) {
	ctx, cancel := context.WithTimeout(ctx, enterpriseOIDCTimeout)
	defer cancel()

	token, err := c.config.Exchange(ctx, code, oauth2.VerifierOption(pkceVerifier))
	if err != nil {
		return nil, fmt.Errorf("%w: code exchange failed", ErrEnterpriseInvalidCredentials)
	}

	if raw, ok := token.Extra("id_token").(string); ok && raw != "" {
		idToken, err := c.verifier.Verify(ctx, raw)
		if err != nil {
			return nil, fmt.Errorf("%w: id_token verification failed", ErrEnterpriseInvalidCredentials)
		}
		if nonce != "" && idToken.Nonce != nonce {
			return nil, fmt.Errorf("%w: nonce mismatch", ErrEnterpriseInvalidCredentials)
		}
		var claims map[string]any
		if err := idToken.Claims(&claims); err != nil {
			return nil, fmt.Errorf("%w: id_token claims", ErrEnterpriseInvalidCredentials)
		}
		return c.identityFromClaims(claims), nil
	}

	// Providers that do not return an id_token still expose the userinfo
	// endpoint. The token is the one just redeemed, so its audience has already
	// been checked by the provider itself.
	userInfo, err := c.provider.UserInfo(ctx, oauth2.StaticTokenSource(token))
	if err != nil {
		return nil, fmt.Errorf("%w: userinfo failed", ErrEnterpriseInvalidCredentials)
	}
	var claims map[string]any
	if err := userInfo.Claims(&claims); err != nil {
		return nil, fmt.Errorf("%w: userinfo claims", ErrEnterpriseInvalidCredentials)
	}
	return c.identityFromClaims(claims), nil
}

func (c *OIDCClient) identityFromClaims(claims map[string]any) *model.EnterpriseIdentity {
	id := &model.EnterpriseIdentity{
		DisplayName: claimString(claims, c.cfg.ClaimDisplayName),
		Email:       claimString(claims, c.cfg.ClaimEmail),
		Department:  claimString(claims, c.cfg.ClaimDepartment),
		EmployeeID:  claimString(claims, c.cfg.ClaimEmployeeID),
		Title:       claimString(claims, c.cfg.ClaimTitle),
		Source:      model.EnterpriseKindOIDC,
		VerifiedAt:  time.Now().UTC(),
	}
	id.Username = firstNonEmpty(
		claimString(claims, "preferred_username"),
		claimString(claims, "email"),
		claimString(claims, "sub"),
	)
	if id.DisplayName == "" {
		id.DisplayName = firstNonEmpty(claimString(claims, "name"), id.Username)
	}
	return id
}

func claimString(claims map[string]any, key string) string {
	if strings.TrimSpace(key) == "" {
		return ""
	}
	switch v := claims[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case []string:
		if len(v) > 0 {
			return strings.TrimSpace(v[0])
		}
	case []any:
		if len(v) > 0 {
			if s, ok := v[0].(string); ok {
				return strings.TrimSpace(s)
			}
		}
	case float64:
		return strings.TrimSpace(fmt.Sprintf("%v", v))
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func compactNonEmpty(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return out
}
