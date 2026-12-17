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
	m := &apphost.Manifest{
		MCP: []apphost.AppMCP{
			{Name: "search", Transport: "http", URL: "https://mcp.example.com"},
			{Name: "todo", Transport: "stdio", Command: "todo-mcp"},
			{Name: "other", Transport: "stdio", Command: "other-mcp"},
		},
	}
	// 点名的勾上，同一个应用里没点名的取消。
	got := mcpPolicy(m, &apphost.AppAgent{ID: "helper", MCP: []string{"search", "todo"}})
	if strings.Join(got.Picked, ",") != "search,todo" {
		t.Fatalf("picked = %v", got.Picked)
	}
	if strings.Join(got.Unpicked, ",") != "other" {
		t.Fatalf("unpicked = %v", got.Unpicked)
	}

	// 一个都没点名：应用自带的全部取消（默认勾上的那批）。
	none := mcpPolicy(m, &apphost.AppAgent{ID: "helper"})
	if len(none.Picked) != 0 {
		t.Fatalf("picked = %v, want empty", none.Picked)
	}
	if len(none.Unpicked) != 3 {
		t.Fatalf("unpicked = %v, want all three", none.Unpicked)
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
