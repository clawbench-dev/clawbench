package model

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Enterprise login ("企业登录") lets a deployment verify the human user against
// the company's own directory instead of the local password. It is orthogonal
// to the local password: the local password is always kept as the emergency
// way in, and enterprise login only adds a second, authoritative identity.
const (
	// EnterpriseKindLDAP verifies a username/password pair against an
	// LDAP/Active Directory server.
	EnterpriseKindLDAP = "ldap"
	// EnterpriseKindOIDC sends the browser to the company's single sign-on
	// page and trusts the signed identity token that comes back.
	EnterpriseKindOIDC = "oidc"

	// DefaultEnterpriseOfflineGraceDays is how long a previously verified
	// account may still log in while the directory is unreachable. A negative
	// value disables offline login entirely.
	DefaultEnterpriseOfflineGraceDays = 7
	// MaxEnterpriseOfflineGraceDays bounds the grace window.
	MaxEnterpriseOfflineGraceDays = 90
)

// AuthConfig is the config.yaml `auth` section.
type AuthConfig struct {
	Enterprise EnterpriseAuthConfig `yaml:"enterprise"`
}

// EnterpriseAuthConfig describes how the deployment talks to the company
// directory. Exactly one of LDAP / OIDC is active at a time (Kind); the other
// block is kept so switching back does not lose the settings.
type EnterpriseAuthConfig struct {
	// Enabled turns the enterprise login entry on. When false the login page
	// behaves exactly as before.
	Enabled bool `yaml:"enabled"`
	// Kind is EnterpriseKindLDAP or EnterpriseKindOIDC.
	Kind string `yaml:"kind"`
	// Default makes the enterprise entry the one the login page opens with.
	// The local password entry stays reachable either way.
	Default bool `yaml:"default"`
	// OfflineGraceDays keeps a previously verified account usable while the
	// directory is unreachable. 0 means the default (7); negative disables it.
	OfflineGraceDays int `yaml:"offline_grace_days"`

	LDAP LDAPAuthConfig `yaml:"ldap"`
	OIDC OIDCAuthConfig `yaml:"oidc"`

	// Identity is the snapshot written after a successful verification. It is
	// runtime state, not user configuration: the settings UI never edits it,
	// and it is deliberately kept next to the login config so one file holds
	// "how to verify" and "who was verified".
	Identity EnterpriseIdentity `yaml:"identity"`
}

// LDAPAuthConfig is the Active Directory / LDAP block.
type LDAPAuthConfig struct {
	// URL is ldap://host:389 or ldaps://host:636.
	URL string `yaml:"url"`
	// StartTLS upgrades a plain ldap:// connection. Ignored for ldaps://.
	StartTLS bool `yaml:"start_tls"`
	// InsecureSkipVerify accepts a self-signed directory certificate. It is
	// opt-in because it removes the only guarantee that the server is the
	// company's.
	InsecureSkipVerify bool `yaml:"insecure_skip_verify"`
	// BindDN / BindPassword is the read-only service account used to look the
	// user up. Empty means an anonymous search.
	BindDN       string `yaml:"bind_dn"`
	BindPassword string `yaml:"bind_password"`
	// BaseDN is where the search starts.
	BaseDN string `yaml:"base_dn"`
	// UserFilter must contain the {{username}} placeholder; it is replaced
	// with the RFC 4515-escaped login name.
	UserFilter string `yaml:"user_filter"`

	// Attribute names are configurable because every directory spells them
	// differently. Empty means "use the default for that field".
	AttrDisplayName string `yaml:"attr_display_name"`
	AttrEmail       string `yaml:"attr_email"`
	AttrDepartment  string `yaml:"attr_department"`
	AttrEmployeeID  string `yaml:"attr_employee_id"`
	AttrTitle       string `yaml:"attr_title"`
}

// OIDCAuthConfig is the single sign-on block.
type OIDCAuthConfig struct {
	// Issuer is the base URL of the company's OpenID Provider, e.g.
	// https://login.example.com. Discovery is read from
	// <issuer>/.well-known/openid-configuration.
	Issuer       string `yaml:"issuer"`
	ClientID     string `yaml:"client_id"`
	ClientSecret string `yaml:"client_secret"`
	// Scopes is the space-separated scope list. openid is always added.
	Scopes string `yaml:"scopes"`
	// RedirectURL is the callback registered with the provider. Empty means
	// "derive it from the request that starts the flow".
	RedirectURL string `yaml:"redirect_url"`

	// Claim names map the provider's claims onto the identity fields.
	ClaimDisplayName string `yaml:"claim_display_name"`
	ClaimEmail       string `yaml:"claim_email"`
	ClaimDepartment  string `yaml:"claim_department"`
	ClaimEmployeeID  string `yaml:"claim_employee_id"`
	ClaimTitle       string `yaml:"claim_title"`
}

// EnterpriseIdentity is the snapshot of who the directory said the user is.
type EnterpriseIdentity struct {
	Username    string    `yaml:"username" json:"username"`
	DisplayName string    `yaml:"display_name" json:"display_name"`
	Email       string    `yaml:"email" json:"email"`
	Department  string    `yaml:"department" json:"department"`
	EmployeeID  string    `yaml:"employee_id" json:"employee_id"`
	Title       string    `yaml:"title" json:"title"`
	Source      string    `yaml:"source" json:"source"`
	VerifiedAt  time.Time `yaml:"verified_at" json:"verified_at"`
}

// IsZero reports whether no successful verification has been recorded.
func (i EnterpriseIdentity) IsZero() bool {
	return i.Username == "" && i.DisplayName == "" && i.VerifiedAt.IsZero()
}

// DisplayOrUsername is the name to show on screen: the directory's display
// name when present, otherwise the login name, never an empty string.
func (i EnterpriseIdentity) DisplayOrUsername() string {
	if v := strings.TrimSpace(i.DisplayName); v != "" {
		return v
	}
	return strings.TrimSpace(i.Username)
}

// EnterpriseAuthEnabled reports whether the deployment requires enterprise
// login. It reads the live config, so it is safe to call from middleware.
func EnterpriseAuthEnabled() bool {
	return ConfigInstance.Auth.Enterprise.Enabled
}

// AuthRequired reports whether requests must carry a session cookie. Before
// enterprise login existed this was "a password is configured"; now an enabled
// enterprise login also closes the deployment even if the local password is
// somehow empty.
func AuthRequired() bool {
	return SessionToken != "" || CookieToken != "" || EnterpriseAuthEnabled()
}

// LocalPasswordConfigured reports whether the emergency local password exists.
//
// It reads the password hash (SessionToken in SHA-256 mode, PasswordHash in
// bcrypt mode), NOT CookieToken: the cookie token only proves an existing
// session, it is not something the user can type to get back in. Enterprise
// login must never be the only way in, so enabling it — and every later config
// write that could change the answer — is gated on this.
func LocalPasswordConfigured() bool {
	return SessionToken != "" || PasswordHash != nil
}

// OfflineGraceWindow returns how long a verified account stays usable while
// the directory is unreachable. A negative value means "never".
func (e EnterpriseAuthConfig) OfflineGraceWindow() time.Duration {
	days := e.OfflineGraceDays
	if days == 0 {
		days = DefaultEnterpriseOfflineGraceDays
	}
	if days < 0 {
		return 0
	}
	if days > MaxEnterpriseOfflineGraceDays {
		days = MaxEnterpriseOfflineGraceDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// OfflineAllowed reports whether a snapshot taken at verifiedAt may still be
// trusted while the directory cannot be reached.
func (e EnterpriseAuthConfig) OfflineAllowed(verifiedAt time.Time) bool {
	window := e.OfflineGraceWindow()
	if window <= 0 || verifiedAt.IsZero() {
		return false
	}
	return time.Since(verifiedAt) <= window
}

// ApplyEnterpriseDefaults fills the optional fields with the values the UI
// shows as placeholders, so the runtime never has to branch on "unset".
func (e *EnterpriseAuthConfig) ApplyEnterpriseDefaults() {
	if strings.TrimSpace(e.Kind) == "" {
		e.Kind = EnterpriseKindLDAP
	}
	if e.OfflineGraceDays > MaxEnterpriseOfflineGraceDays {
		e.OfflineGraceDays = MaxEnterpriseOfflineGraceDays
	}

	e.LDAP.URL = strings.TrimSpace(e.LDAP.URL)
	e.LDAP.BindDN = strings.TrimSpace(e.LDAP.BindDN)
	e.LDAP.BaseDN = strings.TrimSpace(e.LDAP.BaseDN)
	e.LDAP.UserFilter = strings.TrimSpace(e.LDAP.UserFilter)
	if e.LDAP.UserFilter == "" {
		e.LDAP.UserFilter = "(sAMAccountName={{username}})"
	}
	if strings.TrimSpace(e.LDAP.AttrDisplayName) == "" {
		e.LDAP.AttrDisplayName = "displayName"
	}
	if strings.TrimSpace(e.LDAP.AttrEmail) == "" {
		e.LDAP.AttrEmail = "mail"
	}
	if strings.TrimSpace(e.LDAP.AttrDepartment) == "" {
		e.LDAP.AttrDepartment = "department"
	}
	if strings.TrimSpace(e.LDAP.AttrEmployeeID) == "" {
		e.LDAP.AttrEmployeeID = "employeeID"
	}
	if strings.TrimSpace(e.LDAP.AttrTitle) == "" {
		e.LDAP.AttrTitle = "title"
	}

	e.OIDC.Issuer = strings.TrimRight(strings.TrimSpace(e.OIDC.Issuer), "/")
	e.OIDC.ClientID = strings.TrimSpace(e.OIDC.ClientID)
	e.OIDC.RedirectURL = strings.TrimSpace(e.OIDC.RedirectURL)
	if strings.TrimSpace(e.OIDC.Scopes) == "" {
		e.OIDC.Scopes = "openid profile email"
	}
	if strings.TrimSpace(e.OIDC.ClaimDisplayName) == "" {
		e.OIDC.ClaimDisplayName = "name"
	}
	if strings.TrimSpace(e.OIDC.ClaimEmail) == "" {
		e.OIDC.ClaimEmail = "email"
	}
	if strings.TrimSpace(e.OIDC.ClaimDepartment) == "" {
		e.OIDC.ClaimDepartment = "department"
	}
	if strings.TrimSpace(e.OIDC.ClaimEmployeeID) == "" {
		e.OIDC.ClaimEmployeeID = "employee_id"
	}
	if strings.TrimSpace(e.OIDC.ClaimTitle) == "" {
		e.OIDC.ClaimTitle = "title"
	}
}

// Validate checks the block that the selected Kind actually uses. Fields of
// the inactive kind are not validated so a half-filled block can be saved
// while the other one is in use.
func (e EnterpriseAuthConfig) Validate() error {
	if !e.Enabled {
		return nil
	}
	if e.OfflineGraceDays > MaxEnterpriseOfflineGraceDays {
		return fmt.Errorf("offline_grace_days must be <= %d", MaxEnterpriseOfflineGraceDays)
	}
	switch e.Kind {
	case EnterpriseKindLDAP:
		return e.LDAP.validate()
	case EnterpriseKindOIDC:
		return e.OIDC.validate()
	default:
		return fmt.Errorf("unknown enterprise login kind %q", e.Kind)
	}
}

func (l LDAPAuthConfig) validate() error {
	u, err := url.Parse(strings.TrimSpace(l.URL))
	if err != nil || u.Host == "" {
		return fmt.Errorf("ldap url is required (ldap://host:389 or ldaps://host:636)")
	}
	if u.Scheme != "ldap" && u.Scheme != "ldaps" {
		return fmt.Errorf("ldap url scheme must be ldap or ldaps")
	}
	if strings.TrimSpace(l.BaseDN) == "" {
		return fmt.Errorf("base_dn is required")
	}
	if !strings.Contains(l.UserFilter, "{{username}}") {
		return fmt.Errorf("user_filter must contain {{username}}")
	}
	if l.StartTLS && u.Scheme == "ldaps" {
		return fmt.Errorf("start_tls cannot be combined with ldaps://")
	}
	return nil
}

func (o OIDCAuthConfig) validate() error {
	issuer, err := url.Parse(strings.TrimSpace(o.Issuer))
	if err != nil || issuer.Host == "" {
		return fmt.Errorf("issuer is required")
	}
	if issuer.Scheme != "https" && !(issuer.Scheme == "http" && isLoopbackHost(issuer.Hostname())) {
		return fmt.Errorf("issuer must be https")
	}
	if strings.TrimSpace(o.ClientID) == "" {
		return fmt.Errorf("client_id is required")
	}
	if strings.TrimSpace(o.ClientSecret) == "" {
		return fmt.Errorf("client_secret is required")
	}
	if o.RedirectURL != "" {
		cb, err := url.Parse(o.RedirectURL)
		if err != nil || cb.Host == "" || (cb.Scheme != "http" && cb.Scheme != "https") {
			return fmt.Errorf("redirect_url must be an absolute http(s) url")
		}
	}
	return nil
}

func isLoopbackHost(host string) bool {
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}
