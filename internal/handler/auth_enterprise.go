//nolint:goconst // JSON response field names are domain strings, not config constants
package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/service"
)

// --- enterprise login: shared state ---

// oidcFlow is the per-attempt state kept between the redirect to the identity
// provider and the callback. It is in memory because the server is a single
// process and the window is minutes; a restart in the middle of a login just
// asks the user to click again.
type oidcFlow struct {
	Nonce    string
	Verifier string
	Expires  time.Time
}

var oidcFlows = struct {
	sync.Mutex
	m map[string]oidcFlow
}{m: make(map[string]oidcFlow)}

const oidcFlowTTL = 10 * time.Minute

func putOIDCFlow(state string, flow oidcFlow) {
	oidcFlows.Lock()
	defer oidcFlows.Unlock()
	now := time.Now()
	for k, v := range oidcFlows.m {
		if now.After(v.Expires) {
			delete(oidcFlows.m, k)
		}
	}
	oidcFlows.m[state] = flow
}

// takeOIDCFlow consumes the state value. Single use is the point: a replayed
// callback must not be accepted a second time.
func takeOIDCFlow(state string) (oidcFlow, bool) {
	oidcFlows.Lock()
	defer oidcFlows.Unlock()
	flow, ok := oidcFlows.m[state]
	if ok {
		delete(oidcFlows.m, state)
	}
	if !ok || time.Now().After(flow.Expires) {
		return oidcFlow{}, false
	}
	return flow, true
}

// enterpriseAttempt bounds failed directory logins per source IP. It is
// deliberately stricter than the local-password limiter: Active Directory
// locks an account after a handful of failures, and a lockout also blocks the
// employee's company computer login. Three attempts, then a pause.
type enterpriseAttempt struct {
	fails        int
	lastFail     time.Time
	blockedUntil time.Time
}

var enterpriseLimiter = struct {
	sync.Mutex
	m map[string]*enterpriseAttempt
}{m: make(map[string]*enterpriseAttempt)}

const (
	enterpriseMaxFails  = 3
	enterpriseBlockTime = 10 * time.Minute
	enterpriseRecordTTL = time.Hour
)

func enterpriseBlocked(ip string) bool {
	enterpriseLimiter.Lock()
	defer enterpriseLimiter.Unlock()
	rec, ok := enterpriseLimiter.m[ip]
	if !ok {
		return false
	}
	return time.Now().Before(rec.blockedUntil)
}

func enterpriseRecordFailure(ip string) {
	enterpriseLimiter.Lock()
	defer enterpriseLimiter.Unlock()
	now := time.Now()
	rec, ok := enterpriseLimiter.m[ip]
	if !ok || now.Sub(rec.lastFail) > enterpriseRecordTTL {
		rec = &enterpriseAttempt{}
		enterpriseLimiter.m[ip] = rec
	}
	rec.fails++
	rec.lastFail = now
	if rec.fails >= enterpriseMaxFails {
		rec.blockedUntil = now.Add(enterpriseBlockTime)
	}
}

func enterpriseReset(ip string) {
	enterpriseLimiter.Lock()
	defer enterpriseLimiter.Unlock()
	delete(enterpriseLimiter.m, ip)
}

// --- responses ---

func writeEnterpriseError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": code, "message": message})
}

// writeEnterpriseErrorDetail also returns the human reason. Only settings
// endpoints use it: the caller is the authenticated admin and the detail (a
// rejected field, a certificate problem) is what makes the panel actionable.
func writeEnterpriseErrorDetail(w http.ResponseWriter, code, detail string) {
	writeJSON(w, http.StatusBadRequest, map[string]any{
		"ok":      false,
		"error":   code,
		"message": detail,
		"detail":  detail,
	})
}

// issueEnterpriseSession hands out the same cookie a local-password login
// would. Enterprise login does not create a second session mechanism.
func issueEnterpriseSession(w http.ResponseWriter) {
	token := model.CookieToken
	if token == "" {
		token = model.GenerateRandomToken(32)
		model.CookieToken = token
		model.PersistCookieToken(token)
	}
	setAppCookie(w, model.SessionCookie, token, int(7*24*3600))
}

// persistEnterpriseIdentity stores the snapshot and, when the user never chose
// a meeting name, adopts the directory's display name as 参会称呼. It never
// overwrites an explicit choice.
func persistEnterpriseIdentity(id *model.EnterpriseIdentity) {
	configMutex.Lock()
	defer configMutex.Unlock()

	prev := model.ConfigInstance.Auth.Enterprise.Identity
	prevAttendee := model.ConfigInstance.Meeting.AttendeeName
	model.ConfigInstance.Auth.Enterprise.Identity = *id

	patch := map[string]any{
		"auth": map[string]any{
			"enterprise": map[string]any{
				"identity": map[string]any{
					"username":     id.Username,
					"display_name": id.DisplayName,
					"email":        id.Email,
					"department":   id.Department,
					"employee_id":  id.EmployeeID,
					"title":        id.Title,
					"source":       id.Source,
					"verified_at":  id.VerifiedAt.Format(time.RFC3339),
				},
			},
		},
	}
	if strings.TrimSpace(prevAttendee) == "" {
		if name := model.SanitizeMeetingAttendeeName(id.DisplayOrUsername()); name != "" {
			model.ConfigInstance.Meeting.AttendeeName = name
			patch["meeting"] = map[string]any{"attendee_name": name}
		}
	}
	if err := writeConfigYAML(patch); err != nil {
		slog.Warn("enterprise login: failed to persist identity", "err", err)
		model.ConfigInstance.Auth.Enterprise.Identity = prev
		model.ConfigInstance.Meeting.AttendeeName = prevAttendee
	}
}

// --- endpoints ---

// ServeAuthMethods reports how the login page should present itself. It is
// public because the page needs it before the user is authenticated; it only
// reveals that enterprise login is on, which the login page shows anyway.
func ServeAuthMethods(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	cfg := model.ConfigInstance.Auth.Enterprise
	writeJSON(w, http.StatusOK, map[string]any{
		"local":              true,
		"local_password_set": model.SessionToken != "" || model.CookieToken != "",
		"enterprise": map[string]any{
			"enabled":      cfg.Enabled,
			"kind":         cfg.Kind,
			"default":      cfg.Default,
			"display_name": cfg.Identity.DisplayOrUsername(),
		},
	})
}

// ServeAuthIdentity returns the last verified identity. It is behind auth: it
// is "who this deployment belongs to", not a public fact.
func ServeAuthIdentity(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	id := model.ConfigInstance.Auth.Enterprise.Identity
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"identity":     id,
		"display_name": id.DisplayOrUsername(),
	})
}

// ServeEnterpriseLogin verifies a username/password against the directory
// (LDAP/AD only — the OIDC flow never sends the password here).
func ServeEnterpriseLogin(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	cfg := model.ConfigInstance.Auth.Enterprise
	if !cfg.Enabled || cfg.Kind != model.EnterpriseKindLDAP {
		writeEnterpriseError(w, http.StatusNotFound, "not_enabled", "enterprise LDAP login is not enabled")
		return
	}

	ip := clientIP(r)
	if enterpriseBlocked(ip) {
		writeEnterpriseError(w, http.StatusTooManyRequests, "too_many_attempts", "too many failed attempts; wait a few minutes")
		return
	}

	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8*1024)).Decode(&body); err != nil {
		writeEnterpriseError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	identity, err := service.AuthenticateLDAP(ctx, cfg.LDAP, body.Username, body.Password)
	if err != nil {
		status, code := enterpriseErrorResponse(err)
		// Only a genuine credential failure counts toward the lockout budget.
		// A directory outage must not lock the user out of their own account.
		if errors.Is(err, service.ErrEnterpriseInvalidCredentials) {
			enterpriseRecordFailure(ip)
		}
		// The raw error can name the directory, a DN or a certificate detail.
		// It goes to the server log; the caller only gets the stable code.
		slog.Warn("enterprise login failed", "ip", ip, "code", code, "err", err)
		writeEnterpriseError(w, status, code, enterpriseErrorMessage(code))
		return
	}

	enterpriseReset(ip)
	issueEnterpriseSession(w)
	persistEnterpriseIdentity(identity)
	// Per-user config is fetched in the background: a slow or unreachable
	// config center must not hold up the login response, and the generation
	// guard in fetchUserConfigAfterLogin discards stale results if another
	// login races this one.
	fetchUserConfigAfterLoginAsync(enterpriseIdentityKey(identity))
	reportEnterpriseProfileAsync(identity)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"display_name": identity.DisplayOrUsername(),
	})
}

// enterpriseErrorMessage is the short, user-safe text that accompanies a code.
// The frontend maps the code to a localized message; this exists so the raw
// directory error never leaves the server.
func enterpriseErrorMessage(code string) string {
	switch code {
	case "password_expired":
		return "the company password has expired"
	case "password_must_change":
		return "the company password must be changed"
	case "account_locked":
		return "the account is locked"
	case "account_disabled":
		return "the account is disabled"
	case "account_ambiguous":
		return "the account matches more than one directory entry"
	case "directory_unavailable", "directory_timeout":
		return "the company directory is unreachable"
	case "too_many_attempts":
		return "too many failed attempts"
	default:
		return "invalid credentials"
	}
}

func enterpriseErrorResponse(err error) (int, string) {
	switch {
	case errors.Is(err, service.ErrEnterprisePasswordExpired):
		return http.StatusForbidden, "password_expired"
	case errors.Is(err, service.ErrEnterprisePasswordMustChange):
		return http.StatusForbidden, "password_must_change"
	case errors.Is(err, service.ErrEnterpriseAccountLocked):
		return http.StatusForbidden, "account_locked"
	case errors.Is(err, service.ErrEnterpriseAccountDisabled):
		return http.StatusForbidden, "account_disabled"
	case errors.Is(err, service.ErrEnterpriseAccountAmbiguous):
		return http.StatusConflict, "account_ambiguous"
	case errors.Is(err, service.ErrEnterpriseDirectoryUnavailable):
		return http.StatusServiceUnavailable, "directory_unavailable"
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, "directory_timeout"
	default:
		return http.StatusUnauthorized, "invalid_credentials"
	}
}

// enterpriseRedirectURL is where the identity provider must send the browser
// back. A configured value wins; otherwise it is derived from the request so a
// fresh install works before anything is registered with IT.
func enterpriseRedirectURL(r *http.Request, cfg model.OIDCAuthConfig) string {
	if cfg.RedirectURL != "" {
		return cfg.RedirectURL
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	host := r.Host
	return scheme + "://" + host + "/api/auth/enterprise/callback"
}

// ServeEnterpriseOIDCStart sends the browser to the company's login page.
func ServeEnterpriseOIDCStart(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	cfg := model.ConfigInstance.Auth.Enterprise
	if !cfg.Enabled || cfg.Kind != model.EnterpriseKindOIDC {
		writeEnterpriseError(w, http.StatusNotFound, "not_enabled", "enterprise SSO is not enabled")
		return
	}

	client, err := service.NewOIDCClient(r.Context(), cfg.OIDC, enterpriseRedirectURL(r, cfg.OIDC))
	if err != nil {
		slog.Warn("enterprise sso: discovery failed", "err", err)
		redirectLoginError(w, r, "sso_unavailable")
		return
	}

	state := model.GenerateRandomToken(24)
	nonce := model.GenerateRandomToken(24)
	verifier := model.GenerateRandomToken(32)
	putOIDCFlow(state, oidcFlow{
		Nonce:    nonce,
		Verifier: verifier,
		Expires:  time.Now().Add(oidcFlowTTL),
	})
	// The target comes from the configured OAuth client, never from the request.
	http.Redirect(w, r, client.AuthCodeURL(state, nonce, verifier), http.StatusFound) //nolint:gosec // URL is built by the configured OAuth client
}

// ServeEnterpriseOIDCCallback redeems the code and issues the session.
func ServeEnterpriseOIDCCallback(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	cfg := model.ConfigInstance.Auth.Enterprise
	if !cfg.Enabled || cfg.Kind != model.EnterpriseKindOIDC {
		redirectLoginError(w, r, "not_enabled")
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		slog.Warn("enterprise sso: provider returned error", "error", e)
		redirectLoginError(w, r, "sso_denied")
		return
	}

	state := r.URL.Query().Get("state")
	code := r.URL.Query().Get("code")
	if state == "" || code == "" {
		redirectLoginError(w, r, "sso_bad_callback")
		return
	}
	flow, ok := takeOIDCFlow(state)
	if !ok {
		// Unknown, expired or replayed state: refuse rather than continue.
		redirectLoginError(w, r, "sso_expired")
		return
	}

	client, err := service.NewOIDCClient(r.Context(), cfg.OIDC, enterpriseRedirectURL(r, cfg.OIDC))
	if err != nil {
		slog.Warn("enterprise sso: discovery failed on callback", "err", err)
		redirectLoginError(w, r, "sso_unavailable")
		return
	}

	identity, err := client.Exchange(r.Context(), code, flow.Verifier, flow.Nonce)
	if err != nil {
		slog.Warn("enterprise sso: exchange failed", "err", err)
		_, code := enterpriseErrorResponse(err)
		redirectLoginError(w, r, code)
		return
	}

	issueEnterpriseSession(w)
	persistEnterpriseIdentity(identity)
	fetchUserConfigAfterLoginAsync(enterpriseIdentityKey(identity))
	reportEnterpriseProfileAsync(identity)
	http.Redirect(w, r, "/", http.StatusFound)
}

// redirectLoginError sends the browser back to the login page with a short
// machine-readable reason, never with the raw error text.
func redirectLoginError(w http.ResponseWriter, r *http.Request, reason string) {
	http.Redirect(w, r, "/login?sso_error="+reason, http.StatusFound)
}

// --- settings ---

// enterpriseConfigView is what the settings panel reads. Secrets are replaced
// by a boolean so they can be shown as "set" without ever leaving the server.
type enterpriseConfigView struct {
	Enabled          bool   `json:"enabled"`
	Kind             string `json:"kind"`
	Default          bool   `json:"default"`
	OfflineGraceDays int    `json:"offline_grace_days"`
	LDAP             struct {
		URL                string `json:"url"`
		StartTLS           bool   `json:"start_tls"`
		InsecureSkipVerify bool   `json:"insecure_skip_verify"`
		BindDN             string `json:"bind_dn"`
		BindPasswordSet    bool   `json:"bind_password_set"`
		BaseDN             string `json:"base_dn"`
		UserFilter         string `json:"user_filter"`
		AttrDisplayName    string `json:"attr_display_name"`
		AttrEmail          string `json:"attr_email"`
		AttrDepartment     string `json:"attr_department"`
		AttrEmployeeID     string `json:"attr_employee_id"`
		AttrTitle          string `json:"attr_title"`
	} `json:"ldap"`
	OIDC struct {
		Issuer           string `json:"issuer"`
		ClientID         string `json:"client_id"`
		ClientSecretSet  bool   `json:"client_secret_set"`
		Scopes           string `json:"scopes"`
		RedirectURL      string `json:"redirect_url"`
		ClaimDisplayName string `json:"claim_display_name"`
		ClaimEmail       string `json:"claim_email"`
		ClaimDepartment  string `json:"claim_department"`
		ClaimEmployeeID  string `json:"claim_employee_id"`
		ClaimTitle       string `json:"claim_title"`
	} `json:"oidc"`
}

func buildEnterpriseConfigView(cfg model.EnterpriseAuthConfig) enterpriseConfigView {
	var v enterpriseConfigView
	v.Enabled = cfg.Enabled
	v.Kind = cfg.Kind
	v.Default = cfg.Default
	v.OfflineGraceDays = cfg.OfflineGraceDays

	v.LDAP.URL = cfg.LDAP.URL
	v.LDAP.StartTLS = cfg.LDAP.StartTLS
	v.LDAP.InsecureSkipVerify = cfg.LDAP.InsecureSkipVerify
	v.LDAP.BindDN = cfg.LDAP.BindDN
	v.LDAP.BindPasswordSet = cfg.LDAP.BindPassword != ""
	v.LDAP.BaseDN = cfg.LDAP.BaseDN
	v.LDAP.UserFilter = cfg.LDAP.UserFilter
	v.LDAP.AttrDisplayName = cfg.LDAP.AttrDisplayName
	v.LDAP.AttrEmail = cfg.LDAP.AttrEmail
	v.LDAP.AttrDepartment = cfg.LDAP.AttrDepartment
	v.LDAP.AttrEmployeeID = cfg.LDAP.AttrEmployeeID
	v.LDAP.AttrTitle = cfg.LDAP.AttrTitle

	v.OIDC.Issuer = cfg.OIDC.Issuer
	v.OIDC.ClientID = cfg.OIDC.ClientID
	v.OIDC.ClientSecretSet = cfg.OIDC.ClientSecret != ""
	v.OIDC.Scopes = cfg.OIDC.Scopes
	v.OIDC.RedirectURL = cfg.OIDC.RedirectURL
	v.OIDC.ClaimDisplayName = cfg.OIDC.ClaimDisplayName
	v.OIDC.ClaimEmail = cfg.OIDC.ClaimEmail
	v.OIDC.ClaimDepartment = cfg.OIDC.ClaimDepartment
	v.OIDC.ClaimEmployeeID = cfg.OIDC.ClaimEmployeeID
	v.OIDC.ClaimTitle = cfg.OIDC.ClaimTitle
	return v
}

// enterpriseConfigPatch is the writable half of the panel.
type enterpriseConfigPatch struct {
	Enabled          *bool  `json:"enabled"`
	Kind             string `json:"kind"`
	Default          *bool  `json:"default"`
	OfflineGraceDays *int   `json:"offline_grace_days"`
	LDAP             *struct {
		URL                string `json:"url"`
		StartTLS           bool   `json:"start_tls"`
		InsecureSkipVerify bool   `json:"insecure_skip_verify"`
		BindDN             string `json:"bind_dn"`
		BindPassword       string `json:"bind_password"`
		BaseDN             string `json:"base_dn"`
		UserFilter         string `json:"user_filter"`
		AttrDisplayName    string `json:"attr_display_name"`
		AttrEmail          string `json:"attr_email"`
		AttrDepartment     string `json:"attr_department"`
		AttrEmployeeID     string `json:"attr_employee_id"`
		AttrTitle          string `json:"attr_title"`
	} `json:"ldap"`
	OIDC *struct {
		Issuer           string `json:"issuer"`
		ClientID         string `json:"client_id"`
		ClientSecret     string `json:"client_secret"`
		Scopes           string `json:"scopes"`
		RedirectURL      string `json:"redirect_url"`
		ClaimDisplayName string `json:"claim_display_name"`
		ClaimEmail       string `json:"claim_email"`
		ClaimDepartment  string `json:"claim_department"`
		ClaimEmployeeID  string `json:"claim_employee_id"`
		ClaimTitle       string `json:"claim_title"`
	} `json:"oidc"`
}

// applyEnterprisePatch copies the submitted fields onto cfg. An empty secret
// means "leave what is stored" because the panel never receives the current
// value and therefore cannot echo it back. A nil block leaves that whole block
// untouched, which is what lets the panel save only the method in use without
// wiping the other one.
func applyEnterprisePatch(cfg *model.EnterpriseAuthConfig, patch enterpriseConfigPatch) {
	if patch.Enabled != nil {
		cfg.Enabled = *patch.Enabled
	}
	if patch.Kind != "" {
		cfg.Kind = strings.TrimSpace(patch.Kind)
	}
	if patch.Default != nil {
		cfg.Default = *patch.Default
	}
	if patch.OfflineGraceDays != nil {
		cfg.OfflineGraceDays = *patch.OfflineGraceDays
	}
	if patch.LDAP != nil {
		l := patch.LDAP
		cfg.LDAP.URL = l.URL
		cfg.LDAP.StartTLS = l.StartTLS
		cfg.LDAP.InsecureSkipVerify = l.InsecureSkipVerify
		cfg.LDAP.BindDN = l.BindDN
		cfg.LDAP.BaseDN = l.BaseDN
		cfg.LDAP.UserFilter = l.UserFilter
		cfg.LDAP.AttrDisplayName = l.AttrDisplayName
		cfg.LDAP.AttrEmail = l.AttrEmail
		cfg.LDAP.AttrDepartment = l.AttrDepartment
		cfg.LDAP.AttrEmployeeID = l.AttrEmployeeID
		cfg.LDAP.AttrTitle = l.AttrTitle
		if l.BindPassword != "" {
			cfg.LDAP.BindPassword = l.BindPassword
		}
	}
	if patch.OIDC != nil {
		o := patch.OIDC
		cfg.OIDC.Issuer = o.Issuer
		cfg.OIDC.ClientID = o.ClientID
		cfg.OIDC.Scopes = o.Scopes
		cfg.OIDC.RedirectURL = o.RedirectURL
		cfg.OIDC.ClaimDisplayName = o.ClaimDisplayName
		cfg.OIDC.ClaimEmail = o.ClaimEmail
		cfg.OIDC.ClaimDepartment = o.ClaimDepartment
		cfg.OIDC.ClaimEmployeeID = o.ClaimEmployeeID
		cfg.OIDC.ClaimTitle = o.ClaimTitle
		if o.ClientSecret != "" {
			cfg.OIDC.ClientSecret = o.ClientSecret
		}
	}
}

// ServeEnterpriseConfig handles GET (current settings) and PUT (save).
func ServeEnterpriseConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, buildEnterpriseConfigView(model.ConfigInstance.Auth.Enterprise))
	case http.MethodPut:
		serveEnterpriseConfigPut(w, r)
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

func serveEnterpriseConfigPut(w http.ResponseWriter, r *http.Request) {
	var patch enterpriseConfigPatch
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&patch); err != nil {
		writeEnterpriseError(w, http.StatusBadRequest, "invalid_request", "invalid request body")
		return
	}

	configMutex.Lock()
	defer configMutex.Unlock()

	prev := model.ConfigInstance.Auth.Enterprise
	next := prev
	applyEnterprisePatch(&next, patch)

	next.ApplyEnterpriseDefaults()
	if err := next.Validate(); err != nil {
		writeEnterpriseErrorDetail(w, "invalid_config", err.Error())
		return
	}
	// Turning enterprise login on closes the deployment (model.AuthRequired).
	// Without a local password there would be no way back in if the company
	// directory is unreachable — refuse instead of locking the operator out.
	// The same invariant is enforced on every config write (cfgwrite.Patch) and
	// on the password endpoint, so it cannot be undone from another path.
	if next.Enabled && !model.LocalPasswordConfigured() {
		writeEnterpriseError(w, http.StatusBadRequest, "local_password_required",
			"set a local admin password before enabling enterprise login")
		return
	}

	model.ConfigInstance.Auth.Enterprise = next

	patchYAML := map[string]any{
		"auth": map[string]any{
			"enterprise": enterpriseConfigToPatch(next),
		},
	}
	if err := writeConfigYAML(patchYAML); err != nil {
		model.ConfigInstance.Auth.Enterprise = prev
		slog.Error("enterprise login: failed to write config", "err", err)
		writeEnterpriseError(w, http.StatusInternalServerError, "write_failed", "failed to write config")
		return
	}
	writeJSON(w, http.StatusOK, buildEnterpriseConfigView(next))
}

// enterpriseConfigToPatch serializes only the user-editable part. The
// identity snapshot is written by the login path, not by this panel, so it is
// deliberately left out here.
func enterpriseConfigToPatch(cfg model.EnterpriseAuthConfig) map[string]any {
	return map[string]any{
		"enabled":            cfg.Enabled,
		"kind":               cfg.Kind,
		"default":            cfg.Default,
		"offline_grace_days": cfg.OfflineGraceDays,
		"ldap": map[string]any{
			"url":                  cfg.LDAP.URL,
			"start_tls":            cfg.LDAP.StartTLS,
			"insecure_skip_verify": cfg.LDAP.InsecureSkipVerify,
			"bind_dn":              cfg.LDAP.BindDN,
			"bind_password":        cfg.LDAP.BindPassword,
			"base_dn":              cfg.LDAP.BaseDN,
			"user_filter":          cfg.LDAP.UserFilter,
			"attr_display_name":    cfg.LDAP.AttrDisplayName,
			"attr_email":           cfg.LDAP.AttrEmail,
			"attr_department":      cfg.LDAP.AttrDepartment,
			"attr_employee_id":     cfg.LDAP.AttrEmployeeID,
			"attr_title":           cfg.LDAP.AttrTitle,
		},
		"oidc": map[string]any{
			"issuer":             cfg.OIDC.Issuer,
			"client_id":          cfg.OIDC.ClientID,
			"client_secret":      cfg.OIDC.ClientSecret,
			"scopes":             cfg.OIDC.Scopes,
			"redirect_url":       cfg.OIDC.RedirectURL,
			"claim_display_name": cfg.OIDC.ClaimDisplayName,
			"claim_email":        cfg.OIDC.ClaimEmail,
			"claim_department":   cfg.OIDC.ClaimDepartment,
			"claim_employee_id":  cfg.OIDC.ClaimEmployeeID,
			"claim_title":        cfg.OIDC.ClaimTitle,
		},
	}
}

// ServeEnterpriseTest checks the saved (or submitted) directory settings
// without needing a user's password.
func ServeEnterpriseTest(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		SampleUsername string `json:"sample_username"`
		// The panel sends what is currently typed, so "test" exercises the
		// address and credentials on screen instead of the last saved ones.
		enterpriseConfigPatch
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(&body)

	cfg := model.ConfigInstance.Auth.Enterprise
	applyEnterprisePatch(&cfg, body.enterpriseConfigPatch)
	cfg.ApplyEnterpriseDefaults()

	// Validate the block being tested even when the switch has not been saved
	// yet; otherwise a first-time setup could never be tested.
	enabled := cfg.Enabled
	cfg.Enabled = true
	if err := cfg.Validate(); err != nil {
		cfg.Enabled = enabled
		writeEnterpriseErrorDetail(w, "invalid_config", err.Error())
		return
	}
	cfg.Enabled = enabled

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	switch cfg.Kind {
	case model.EnterpriseKindLDAP:
		attrs, err := service.TestLDAPConnection(ctx, cfg.LDAP, body.SampleUsername)
		if err != nil {
			// The admin is the only caller and the detail is what makes the
			// failure actionable (wrong DN, untrusted certificate, …).
			writeEnterpriseErrorDetail(w, "test_failed", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "attributes": attrs})
	case model.EnterpriseKindOIDC:
		_, err := service.NewOIDCClient(ctx, cfg.OIDC, enterpriseRedirectURL(r, cfg.OIDC))
		if err != nil {
			writeEnterpriseErrorDetail(w, "test_failed", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeEnterpriseError(w, http.StatusBadRequest, "not_enabled", "unknown enterprise login kind")
	}
}

// enterpriseIdentityKey picks the stable identity string used to look up
// per-user config at the config center: employee id first, then username,
// then email.
func enterpriseIdentityKey(id *model.EnterpriseIdentity) string {
	if id == nil {
		return ""
	}
	for _, v := range []string{id.EmployeeID, id.Username, id.Email} {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}
