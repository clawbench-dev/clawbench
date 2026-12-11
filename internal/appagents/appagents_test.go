package appagents

import (
	"strings"
	"testing"

	"clawbench/internal/apphost"
	"clawbench/internal/model"
)

func TestToolPolicyFromManifest(t *testing.T) {
	cases := []struct {
		name  string
		tools *apphost.AppAgentTools
		want  []string
	}{
		{"nil grants nothing", nil, []string{}},
		{"read only", &apphost.AppAgentTools{Read: true}, []string{model.CapFSRead}},
		{"write implies read", &apphost.AppAgentTools{Write: true}, []string{model.CapFSRead, model.CapFSWrite}},
		{"exec implies both", &apphost.AppAgentTools{Exec: true}, []string{model.CapFSRead, model.CapFSWrite, model.CapExec}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := toolPolicy(tc.tools).Normalized().Allow
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("allow = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMCPPolicyFromManifest(t *testing.T) {
	if got := mcpPolicy(nil); got.Mode != model.MCPPolicyNone {
		t.Fatalf("empty mcp should be none, got %q", got.Mode)
	}
	got := mcpPolicy([]string{"search", "todo"})
	if got.Mode != model.MCPPolicySelected {
		t.Fatalf("mode = %q, want selected", got.Mode)
	}
	if strings.Join(got.Names, ",") != "search,todo" {
		t.Fatalf("names = %v", got.Names)
	}
}

func TestAvatarSrc(t *testing.T) {
	if got := avatarSrc(""); got != "" {
		t.Fatalf("empty avatar should stay empty, got %q", got)
	}
	if got := avatarSrc("data:image/png;base64,abc"); got != "data:image/png;base64,abc" {
		t.Fatalf("data URI must pass through, got %q", got)
	}
	svg := `<svg xmlns="http://www.w3.org/2000/svg"></svg>`
	got := avatarSrc(svg)
	if !strings.HasPrefix(got, "data:image/svg+xml;base64,") {
		t.Fatalf("raw SVG must be wrapped, got %q", got)
	}
}
