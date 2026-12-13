package backends_test

import (
	"testing"

	"clawbench/internal/model"

	_ "clawbench/internal/ai/backends/all"
)

// TestModelSources pins the three-way model-source capability of the backends
// whose storage path is unambiguous:
//
//   - custom:   a provider with an address + key (BYOK)
//   - official: the vendor's own token (BackendSpec.OfficialToken)
//   - login:    the backend's own account (declared by LoginHint/LoginCmd/QR)
//
// Getting a cell wrong is silent at runtime: the picker offers a source the
// backend cannot use, or hides one it can.
func TestModelSources(t *testing.T) {
	cases := []struct {
		backend    string
		custom     bool
		official   bool
		tokenName  string
		tokenProto string
	}{
		// A full BYOK backend that also has its own key and login.
		{"claude", true, true, "Claude", model.ProviderProtocolAnthropic},
		// Own-service credential: the address is fixed, so custom is false.
		{"cursor", false, true, "Cursor", model.ProviderProtocolPrivate},
		{"codebuddy", true, true, "CodeBuddy", model.ProviderProtocolPrivate},
		{"commandcode", false, true, "Command Code", model.ProviderProtocolPrivate},
		{"kiro", false, true, "Kiro", model.ProviderProtocolPrivate},
		{"trae", false, true, "TRAE", model.ProviderProtocolPrivate},
		// Native API-key backends: the token is stored under the wire protocol.
		{"grok", true, true, "Grok", model.ProviderProtocolOpenAI},
		{"dsh", true, true, "DeepSeek Harness", model.ProviderProtocolOpenAI},
		// Login-only backends have neither a custom endpoint nor a token.
		{"qoder", false, false, "", ""},
		{"qodercn", false, false, "", ""},
		{"cline", false, false, "", ""},
		{"minimax", false, false, "", ""},
		{"doubao", false, false, "", ""},
		// The built-in agent calls the endpoint itself: custom only.
		{"builtin", true, false, "", ""},
		// User-defined ACP agents decide their own configuration.
		{"custom-acp", false, false, "", ""},
	}
	for _, c := range cases {
		t.Run(c.backend, func(t *testing.T) {
			if got := model.BackendSupportsCustomProvider(c.backend); got != c.custom {
				t.Errorf("BackendSupportsCustomProvider(%q) = %v, want %v", c.backend, got, c.custom)
			}
			if got := model.BackendSupportsOfficialToken(c.backend); got != c.official {
				t.Errorf("BackendSupportsOfficialToken(%q) = %v, want %v", c.backend, got, c.official)
			}
			if got := model.BackendOfficialTokenName(c.backend); got != c.tokenName {
				t.Errorf("BackendOfficialTokenName(%q) = %q, want %q", c.backend, got, c.tokenName)
			}
			if got := model.BackendOfficialTokenProtocol(c.backend); got != c.tokenProto {
				t.Errorf("BackendOfficialTokenProtocol(%q) = %q, want %q", c.backend, got, c.tokenProto)
			}
		})
	}
}
