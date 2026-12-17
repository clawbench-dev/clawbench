package appagents

import (
	"os"
	"path/filepath"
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

// TestSkillChecklist_UnpicksUndeclaredAppSkills pins the checklist an app's
// agent is born with: the manifest's `skills` are ticked, and every OTHER skill
// the app ships is explicitly unticked (app skills default to ticked, so
// without the entry they would be injected).
//
// The undeclared skills here are deliberately placed where a hand-rolled
// directory listing would miss them: one nested in a subdirectory, one whose
// directory name differs from the `name` in its SKILL.md. The skill registry's
// scan finds both, so the checklist has to as well.
func TestSkillChecklist_UnpicksUndeclaredAppSkills(t *testing.T) {
	appDir := t.TempDir()
	write := func(rel, body string) {
		full := filepath.Join(appDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fm := func(name string) string {
		return "---\nname: " + name + "\ndescription: a test skill\n---\n# " + name + "\n"
	}
	write("skills/declared/SKILL.md", fm("declared"))
	write("skills/undeclared/SKILL.md", fm("undeclared"))
	write("skills/nested/deep/SKILL.md", fm("nested-deep"))
	write("skills/dir-name/SKILL.md", fm("frontmatter-name"))

	picked, unpicked := skillChecklist(&apphost.AppAgent{ID: "helper", Skills: []string{"declared"}}, appDir)

	if strings.Join(picked, ",") != "declared" {
		t.Fatalf("picked = %v, want [declared]", picked)
	}
	want := []string{"frontmatter-name", "nested-deep", "undeclared"}
	if strings.Join(unpicked, ",") != strings.Join(want, ",") {
		t.Fatalf("unpicked = %v, want %v", unpicked, want)
	}
}
