package service_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
	"clawbench/internal/service"
)

// fakeIDP is a minimal OpenID provider: discovery, a JWKS and a token endpoint
// that signs an id_token with the key it publishes.
type fakeIDP struct {
	key     *rsa.PrivateKey
	srv     *httptest.Server
	nonce   string
	claims  map[string]any
	noToken bool
	badSig  bool
}

func newFakeIDP(t *testing.T) *fakeIDP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	idp := &fakeIDP{key: key}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                idp.srv.URL,
			"authorization_endpoint":                idp.srv.URL + "/authorize",
			"token_endpoint":                        idp.srv.URL + "/token",
			"jwks_uri":                              idp.srv.URL + "/keys",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		pub := idp.key.PublicKey
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{{
				"kty": "RSA",
				"kid": "test-key",
				"use": "sig",
				"alg": "RS256",
				"n":   base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
			}},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		// oauth2 decides how to parse the body from this header.
		w.Header().Set("Content-Type", "application/json")
		if idp.noToken {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "a", "token_type": "Bearer"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "a",
			"token_type":   "Bearer",
			"id_token":     idp.sign(t),
		})
	})
	idp.srv = httptest.NewServer(mux)
	t.Cleanup(idp.srv.Close)
	return idp
}

// sign builds an RS256 id_token with the claims the exchange will read.
func (i *fakeIDP) sign(t *testing.T) string {
	t.Helper()
	claims := map[string]any{
		"iss":                i.srv.URL,
		"aud":                "clawbench",
		"sub":                "abc-123",
		"exp":                time.Now().Add(time.Hour).Unix(),
		"iat":                time.Now().Unix(),
		"preferred_username": "zhangsan",
		"name":               "张三",
		"email":              "z@example.com",
		"nonce":              i.nonce,
	}
	for k, v := range i.claims {
		claims[k] = v
	}
	header, err := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": "test-key"})
	require.NoError(t, err)
	body, err := json.Marshal(claims)
	require.NoError(t, err)
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, i.key, 5 /* crypto.SHA256 */, digest[:])
	require.NoError(t, err)
	if i.badSig {
		sig[0] ^= 0xFF
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestOIDCExchangeVerifiesTheIDToken(t *testing.T) {
	idp := newFakeIDP(t)
	idp.nonce = "nonce-1"

	client, err := service.NewOIDCClient(t.Context(), model.OIDCAuthConfig{
		Issuer:     idp.srv.URL,
		ClientID:   "clawbench",
		Scopes:     "email",
		ClaimEmail: "email",
		ClaimTitle: "title",
	}, "http://localhost/callback")
	require.NoError(t, err, "discovery must succeed against the fake provider")

	// The authorization URL carries the state, nonce and PKCE challenge.
	url := client.AuthCodeURL("state-1", "nonce-1", "verifier-1")
	assert.Contains(t, url, "state=state-1")
	assert.Contains(t, url, "nonce=nonce-1")
	assert.Contains(t, url, "code_challenge=")
	assert.Contains(t, url, "scope=openid+email", "openid is added when the config omits it")

	id, err := client.Exchange(t.Context(), "code-1", "verifier-1", "nonce-1")
	require.NoError(t, err)
	assert.Equal(t, "zhangsan", id.Username)
	assert.Equal(t, "张三", id.DisplayName)
	assert.Equal(t, "z@example.com", id.Email)
	assert.Equal(t, model.EnterpriseKindOIDC, id.Source)

	// A nonce that does not match the token is refused: it is the only binding
	// between the browser that started the flow and this response.
	_, err = client.Exchange(t.Context(), "code-1", "verifier-1", "other-nonce")
	assert.ErrorIs(t, err, service.ErrEnterpriseInvalidCredentials)

	// A provider that returns no id_token is non-compliant and refused.
	idp.noToken = true
	_, err = client.Exchange(t.Context(), "code-1", "verifier-1", "nonce-1")
	assert.ErrorIs(t, err, service.ErrEnterpriseInvalidCredentials)

	// A tampered signature fails verification.
	idp.noToken = false
	idp.badSig = true
	_, err = client.Exchange(t.Context(), "code-1", "verifier-1", "nonce-1")
	assert.ErrorIs(t, err, service.ErrEnterpriseInvalidCredentials)
}

func TestOIDCExchangeRejectsAnUnknownCode(t *testing.T) {
	idp := newFakeIDP(t)
	idp.noToken = true
	client, err := service.NewOIDCClient(t.Context(), model.OIDCAuthConfig{
		Issuer:   idp.srv.URL,
		ClientID: "clawbench",
	}, "http://localhost/callback")
	require.NoError(t, err)
	// The provider's token endpoint answers without an id_token: the exchange
	// still fails as invalid credentials, never as a panic.
	if _, err := client.Exchange(t.Context(), "nope", "", ""); err == nil {
		t.Fatal("a token response without id_token must be refused")
	}
}
