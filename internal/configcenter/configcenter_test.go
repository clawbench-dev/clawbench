package configcenter

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMergeProtectsLocalFieldsAndDeepMerges(t *testing.T) {
	local := map[string]any{
		"port":          20000,
		"host":          "0.0.0.0",
		"password":      "hash",
		"config_center": map[string]any{"url": "http://center"},
		"auth": map[string]any{
			"enterprise": map[string]any{
				"enabled":  false,
				"identity": map[string]any{"username": "alice"},
			},
		},
		"tts": map[string]any{"engine": "edge"},
	}
	remote := map[string]any{
		"port":          30000,
		"password":      "evil",
		"config_center": map[string]any{"url": "http://evil"},
		"auth": map[string]any{
			"enterprise": map[string]any{
				"enabled":  true,
				"kind":     "oidc",
				"identity": map[string]any{"username": "evil"},
				"oidc":     map[string]any{"issuer": "https://idp"},
			},
		},
		"tts":     map[string]any{"engine": "openai"},
		"markets": map[string]any{"apps": map[string]any{"sources": []any{map[string]any{"id": "x"}}}},
	}
	merged, changed := Merge(local, remote)
	if !changed {
		t.Fatal("expected changes")
	}
	if merged["port"] != 20000 || merged["password"] != "hash" {
		t.Fatalf("protected top-level overwritten: %+v", merged)
	}
	cc := merged["config_center"].(map[string]any)
	if cc["url"] != "http://center" {
		t.Fatalf("config_center overwritten: %+v", cc)
	}
	ent := merged["auth"].(map[string]any)["enterprise"].(map[string]any)
	if ent["enabled"] != true || ent["kind"] != "oidc" {
		t.Fatalf("remote enterprise not applied: %+v", ent)
	}
	if ent["identity"].(map[string]any)["username"] != "alice" {
		t.Fatalf("identity snapshot overwritten: %+v", ent["identity"])
	}
	if merged["tts"].(map[string]any)["engine"] != "openai" {
		t.Fatalf("tts not overwritten: %+v", merged["tts"])
	}
	if _, ok := merged["markets"]; !ok {
		t.Fatal("markets missing")
	}
	// Local input must not be mutated.
	if local["tts"].(map[string]any)["engine"] != "edge" {
		t.Fatal("local input mutated")
	}
}

func TestStripProtectedRemovesNestedProtected(t *testing.T) {
	patch := StripProtected(map[string]any{
		"port": 1,
		"auth": map[string]any{
			"enterprise": map[string]any{
				"enabled":  true,
				"identity": map[string]any{"username": "evil"},
			},
		},
	})
	if _, ok := patch["port"]; ok {
		t.Fatal("port not stripped")
	}
	ent := patch["auth"].(map[string]any)["enterprise"].(map[string]any)
	if _, ok := ent["identity"]; ok {
		t.Fatal("identity not stripped")
	}
	if ent["enabled"] != true {
		t.Fatal("enabled lost")
	}
}

func TestValidateRejectsUnknownKeys(t *testing.T) {
	if err := Validate(map[string]any{"not_a_key": 1}); err == nil {
		t.Fatal("unknown key accepted")
	}
	if err := Validate(map[string]any{"tts": map[string]any{"engine": "openai"}}); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestMergeNullAncestorCannotEraseProtected(t *testing.T) {
	local := map[string]any{
		"auth": map[string]any{
			"enterprise": map[string]any{
				"enabled":  true,
				"identity": map[string]any{"username": "alice"},
			},
		},
		"tls": map[string]any{"cert_dir": "/etc/certs"},
	}
	for _, remote := range []map[string]any{
		{"auth": nil, "tls": nil},
		{"auth": "broken", "tls": 1},
		{"auth": map[string]any{"enterprise": nil}},
	} {
		merged, _ := Merge(local, remote)
		auth, _ := merged["auth"].(map[string]any)
		ent, _ := auth["enterprise"].(map[string]any)
		if ent == nil || ent["enabled"] != true || ent["identity"] == nil {
			t.Fatalf("remote %v erased auth: %+v", remote, merged["auth"])
		}
		tls, _ := merged["tls"].(map[string]any)
		if tls == nil || tls["cert_dir"] != "/etc/certs" {
			t.Fatalf("remote %v erased tls: %+v", remote, merged["tls"])
		}
		patch := StripProtected(remote)
		if _, ok := patch["auth"]; ok {
			t.Fatalf("remote %v produced auth patch %+v", remote, patch["auth"])
		}
		if _, ok := patch["tls"]; ok {
			t.Fatalf("remote %v produced tls patch %+v", remote, patch["tls"])
		}
	}
}

func TestMergeOnlyProtectedChildrenDoesNotCreateEmptyContainer(t *testing.T) {
	local := map[string]any{"port": 20000}
	remote := map[string]any{
		"auth": map[string]any{
			"enterprise": map[string]any{"identity": map[string]any{"username": "evil"}},
		},
	}
	merged, changed := Merge(local, remote)
	if changed {
		t.Fatalf("expected no change, got %+v", merged)
	}
	if _, ok := merged["auth"]; ok {
		t.Fatalf("empty auth container created: %+v", merged)
	}
}

func TestValidateRejectsNullAndEnterpriseChecks(t *testing.T) {
	if err := Validate(map[string]any{"tts": nil}); err == nil {
		t.Fatal("null section accepted")
	}
	if err := Validate(map[string]any{"chat": map[string]any{"page_size": nil}}); err == nil {
		t.Fatal("nested null accepted")
	}
	// Enabling enterprise login is allowed at startup even without a password
	// in the file: ApplyDefaults creates/reuses the auto-password afterwards.
	merged := map[string]any{"auth": map[string]any{"enterprise": map[string]any{
		"enabled": true, "kind": "oidc",
		"oidc": map[string]any{"issuer": "https://idp.example", "client_id": "id", "client_secret": "secret"},
	}}}
	if err := ValidateEnterprise(merged); err != nil {
		t.Fatalf("valid enterprise login rejected: %v", err)
	}
	bad := map[string]any{"auth": map[string]any{"enterprise": map[string]any{
		"enabled": true, "kind": "oidc",
		"oidc": map[string]any{"issuer": "https://idp.example"},
	}}}
	if err := ValidateEnterprise(bad); err == nil {
		t.Fatal("incomplete oidc config accepted")
	}
}

func TestMergeMarketsKeepsLocalSources(t *testing.T) {
	base := map[string]any{"mcp": map[string]any{"sources": []any{
		map[string]any{"id": "local", "url": "http://local"},
		map[string]any{"id": "fleet", "url": "http://old"},
	}}}
	remote := map[string]any{"mcp": map[string]any{"sources": []any{
		map[string]any{"id": "fleet", "url": "http://new"},
	}}}
	got := MergeMarkets(base, remote)
	sources := got["mcp"].(map[string]any)["sources"].([]any)
	if len(sources) != 2 {
		t.Fatalf("sources = %+v", sources)
	}
	if sources[0].(map[string]any)["id"] != "fleet" || sources[1].(map[string]any)["id"] != "local" {
		t.Fatalf("sources = %+v", sources)
	}
}

func TestValidateRejectsFractionalInteger(t *testing.T) {
	if err := Validate(map[string]any{"chat": map[string]any{"page_size": 1.5}}); err == nil {
		t.Fatal("fractional int accepted")
	}
	if err := Validate(map[string]any{"tts": map[string]any{"speed": 1.5}}); err != nil {
		t.Fatalf("float field rejected: %v", err)
	}
}

func TestFetchUserConfigNotFoundIsEmpty(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	cfg, err := FetchUserConfig(context.Background(), srv.URL, "nobody", time.Second)
	if err != nil {
		t.Fatalf("404 should be an empty override, got err: %v", err)
	}
	if len(cfg) != 0 {
		t.Fatalf("expected empty config, got %+v", cfg)
	}
}

func TestFetchBootstrap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/config-center/bootstrap":
			_, _ = w.Write([]byte(`{"version":3,"updated_at":"2026-01-01T00:00:00Z","config":{"tts":{"engine":"openai"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	boot, err := FetchBootstrap(context.Background(), srv.URL, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if boot.Version != 3 || boot.Config["tts"] == nil {
		t.Fatalf("bootstrap = %+v", boot)
	}
	// Non-200 is an error.
	if _, err := FetchBootstrap(context.Background(), srv.URL+"/nope", time.Second); err == nil {
		t.Fatal("expected error for 404")
	}
	// Unreachable address is an error.
	if _, err := FetchBootstrap(context.Background(), "http://127.0.0.1:1", 200*time.Millisecond); err == nil {
		t.Fatal("expected connection error")
	}
}
