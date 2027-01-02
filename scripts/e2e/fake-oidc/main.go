// Command fake-oidc is a minimal OpenID Connect provider for end-to-end tests
// of the enterprise config center login flow. It is NOT production code: it
// has two hard-coded users, no persistent state and no rate limiting.
//
// It implements just enough of OIDC for ClawBench's authorization-code + PKCE
// flow: discovery, JWKS, an authorization page that lets the tester pick a
// user, and a token endpoint that returns an RS256-signed id_token.
package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type user struct {
	Sub               string
	PreferredUsername string
	Name              string
	Email             string
	Department        string
	EmployeeID        string
	Title             string
}

var users = []user{
	{
		Sub:               "u-zhangsan",
		PreferredUsername: "zhangsan",
		Name:              "张三",
		Email:             "zhangsan@corp.example",
		Department:        "研发部",
		EmployeeID:        "E001",
		Title:             "高级工程师",
	},
	{
		Sub:               "u-lisi",
		PreferredUsername: "lisi",
		Name:              "李四",
		Email:             "lisi@corp.example",
		Department:        "产品部",
		EmployeeID:        "E002",
		Title:             "产品经理",
	},
}

type authCode struct {
	User          user
	ClientID      string
	RedirectURI   string
	Nonce         string
	CodeChallenge string
	Expires       time.Time
}

type server struct {
	issuer       string
	clientID     string
	clientSecret string
	key          *rsa.PrivateKey
	keyID        string

	mu    sync.Mutex
	codes map[string]*authCode
}

func (s *server) discovery(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                s.issuer,
		"authorization_endpoint":                s.issuer + "/authorize",
		"token_endpoint":                        s.issuer + "/token",
		"userinfo_endpoint":                     s.issuer + "/userinfo",
		"jwks_uri":                              s.issuer + "/keys",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"scopes_supported":                      []string{"openid", "profile", "email"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
		"code_challenge_methods_supported":      []string{"S256"},
	})
}

func (s *server) jwks(w http.ResponseWriter, r *http.Request) {
	pub := s.key.PublicKey
	writeJSON(w, http.StatusOK, map[string]any{
		"keys": []map[string]any{{
			"kty": "RSA",
			"kid": s.keyID,
			"use": "sig",
			"alg": "RS256",
			"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
		}},
	})
}

func (s *server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("user") != "" {
		s.approve(w, r)
		return
	}
	redirectURI := q.Get("redirect_uri")
	if q.Get("client_id") != s.clientID {
		http.Error(w, "unknown client_id", http.StatusBadRequest)
		return
	}
	if redirectURI == "" {
		http.Error(w, "missing redirect_uri", http.StatusBadRequest)
		return
	}
	if q.Get("response_type") != "code" {
		http.Error(w, "response_type must be code", http.StatusBadRequest)
		return
	}
	if q.Get("code_challenge") != "" && q.Get("code_challenge_method") != "S256" {
		http.Error(w, "only S256 PKCE is supported", http.StatusBadRequest)
		return
	}

	var b strings.Builder
	b.WriteString(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">`)
	b.WriteString(`<title>Fake OIDC 登录</title>`)
	b.WriteString(`<style>body{font-family:system-ui,sans-serif;background:#0b1120;color:#e6edf7;display:flex;min-height:100vh;align-items:center;justify-content:center;margin:0}main{background:#111c33;border:1px solid #263656;border-radius:12px;padding:28px 32px;width:360px}h1{font-size:18px;margin:0 0 6px}p{color:#8fa3c0;font-size:13px;margin:0 0 18px}a.user{display:block;text-decoration:none;color:#e6edf7;background:#16233d;border:1px solid #2b3d60;border-radius:8px;padding:12px 14px;margin-top:10px}a.user:hover{background:#1c2d4e}a.user small{display:block;color:#8fa3c0;margin-top:4px}form{margin:0}</style>`)
	b.WriteString(`</head><body><main><h1>Fake OIDC</h1><p>选择一个测试账号登录 ClawBench</p>`)
	for _, u := range users {
		next := url.Values{}
		for k, vals := range q {
			for _, v := range vals {
				next.Add(k, v)
			}
		}
		next.Set("user", u.PreferredUsername)
		fmt.Fprintf(&b, `<a class="user" href="/authorize?%s">%s<small>%s · %s · %s</small></a>`,
			html.EscapeString(next.Encode()),
			html.EscapeString(u.Name),
			html.EscapeString(u.PreferredUsername),
			html.EscapeString(u.EmployeeID),
			html.EscapeString(u.Department),
		)
	}
	b.WriteString(`</main></body></html>`)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

func (s *server) approve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != s.clientID {
		http.Error(w, "unknown client_id", http.StatusBadRequest)
		return
	}
	redirectURI := q.Get("redirect_uri")
	if redirectURI == "" {
		http.Error(w, "missing redirect_uri", http.StatusBadRequest)
		return
	}
	var picked *user
	for i := range users {
		if users[i].PreferredUsername == q.Get("user") {
			picked = &users[i]
			break
		}
	}
	if picked == nil {
		http.Error(w, "unknown user", http.StatusBadRequest)
		return
	}

	code := randomToken(24)
	s.mu.Lock()
	s.codes[code] = &authCode{
		User:          *picked,
		ClientID:      q.Get("client_id"),
		RedirectURI:   redirectURI,
		Nonce:         q.Get("nonce"),
		CodeChallenge: q.Get("code_challenge"),
		Expires:       time.Now().Add(5 * time.Minute),
	}
	s.mu.Unlock()

	target, err := url.Parse(redirectURI)
	if err != nil {
		http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
		return
	}
	v := target.Query()
	v.Set("code", code)
	if st := q.Get("state"); st != "" {
		v.Set("state", st)
	}
	target.RawQuery = v.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func (s *server) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()

	clientID, clientSecret := r.Form.Get("client_id"), r.Form.Get("client_secret")
	if u, p, ok := r.BasicAuth(); ok {
		clientID, clientSecret = u, p
	}
	if clientID != s.clientID || clientSecret != s.clientSecret {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "bad client credentials")
		return
	}
	if r.Form.Get("grant_type") != "authorization_code" {
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "only authorization_code is supported")
		return
	}
	code := r.Form.Get("code")
	s.mu.Lock()
	ac, ok := s.codes[code]
	if ok {
		delete(s.codes, code)
	}
	s.mu.Unlock()
	if !ok || time.Now().After(ac.Expires) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "unknown or expired code")
		return
	}
	if ac.RedirectURI != r.Form.Get("redirect_uri") {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri mismatch")
		return
	}
	if ac.CodeChallenge != "" {
		verifier := r.Form.Get("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != ac.CodeChallenge {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": "fake-access-" + randomToken(8),
		"token_type":   "Bearer",
		"expires_in":   3600,
		"id_token":     s.signIDToken(ac),
	})
}

func (s *server) signIDToken(ac *authCode) string {
	now := time.Now()
	claims := map[string]any{
		"iss":                s.issuer,
		"aud":                s.clientID,
		"sub":                ac.User.Sub,
		"iat":                now.Unix(),
		"exp":                now.Add(time.Hour).Unix(),
		"nonce":              ac.Nonce,
		"preferred_username": ac.User.PreferredUsername,
		"name":               ac.User.Name,
		"email":              ac.User.Email,
		"department":         ac.User.Department,
		"employee_id":        ac.User.EmployeeID,
		"title":              ac.User.Title,
	}
	header, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": s.keyID})
	body, _ := json.Marshal(claims)
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest[:])
	if err != nil {
		panic(err)
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (s *server) userinfo(w http.ResponseWriter, r *http.Request) {
	// ClawBench reads everything from the id_token, so this is a stub kept for
	// completeness: without a token->user mapping the response is minimal.
	writeJSON(w, http.StatusOK, map[string]any{"sub": ""})
}

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOAuthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]any{"error": code, "error_description": desc})
}

func main() {
	listen := flag.String("listen", "127.0.0.1:32110", "listen address")
	issuer := flag.String("issuer", "", "issuer URL (default http://<listen>)")
	clientID := flag.String("client-id", "clawbench", "expected OAuth client id")
	clientSecret := flag.String("client-secret", "fake-secret", "expected OAuth client secret")
	flag.Parse()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	iss := *issuer
	if iss == "" {
		iss = "http://" + *listen
	}
	s := &server{
		issuer:       strings.TrimRight(iss, "/"),
		clientID:     *clientID,
		clientSecret: *clientSecret,
		key:          key,
		keyID:        "fake-oidc-key",
		codes:        map[string]*authCode{},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", s.discovery)
	mux.HandleFunc("/keys", s.jwks)
	mux.HandleFunc("/authorize", s.authorize)
	mux.HandleFunc("/token", s.token)
	mux.HandleFunc("/userinfo", s.userinfo)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "issuer": s.issuer})
	})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.Printf("%s %s%s", r.Method, r.URL.Path, func() string {
			if r.URL.RawQuery != "" {
				return "?" + r.URL.RawQuery
			}
			return ""
		}())
		mux.ServeHTTP(w, r)
	})
	log.Printf("fake-oidc listening on %s (issuer %s, client_id %s)", *listen, s.issuer, s.clientID)
	log.Fatal(http.ListenAndServe(*listen, handler))
}
