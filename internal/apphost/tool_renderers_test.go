package apphost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validToolManifest() *Manifest {
	return &Manifest{
		ID:   "acme-app",
		Name: "Acme",
		Kind: KindFrontend,
		MCP:  []AppMCP{{Name: "acme", Transport: "http", URL: "https://acme.example.com/mcp"}},
		ToolRenderers: []ToolRenderer{
			{Server: "acme", Tools: []string{"deploy"}, Entry: "deploy-tool.js", Presentation: "expand"},
		},
	}
}

func TestManifestValidateToolRenderers(t *testing.T) {
	cases := []struct {
		name      string
		renderers []ToolRenderer
		mcp       []AppMCP
		wantErr   string
	}{
		{
			name:      "完整声明通过",
			renderers: []ToolRenderer{{Server: "acme", Tools: []string{"deploy"}, Entry: "deploy-tool.js", Presentation: "expand"}},
		},
		{
			name:      "最小声明通过（默认 tool.js / expand / 整个服务）",
			renderers: []ToolRenderer{{Server: "acme"}},
		},
		{
			name:      "点名多条工具通过",
			renderers: []ToolRenderer{{Server: "acme", Tools: []string{"deploy", "status"}, Presentation: "inline"}},
		},
		{
			name:      "通配单独一条通过",
			renderers: []ToolRenderer{{Server: "acme", Tools: []string{"*"}}},
		},
		{
			name:      "缺 server 被拒绝",
			renderers: []ToolRenderer{{Tools: []string{"deploy"}}},
			wantErr:   "toolRenderers[0]: server is required",
		},
		{
			name:      "server 不在 mcp[] 里被拒绝",
			renderers: []ToolRenderer{{Server: "other", Tools: []string{"deploy"}}},
			wantErr:   "toolRenderers[0] (other/deploy)",
		},
		{
			name:      "server 不在 mcp[] 里拒绝理由是 mcp 规则",
			renderers: []ToolRenderer{{Server: "other", Tools: []string{"deploy"}}},
			wantErr:   "is not in its mcp[]",
		},
		{
			name:      "* 与点名并存被拒绝",
			renderers: []ToolRenderer{{Server: "acme", Tools: []string{"*", "deploy"}}},
			wantErr:   "not both",
		},
		{
			name: "同 (server, tool) 两条声明被拒绝",
			renderers: []ToolRenderer{
				{Server: "acme", Tools: []string{"deploy"}},
				{Server: "acme", Tools: []string{"deploy"}},
			},
			wantErr: "toolRenderers[1] (acme/deploy): tool acme/deploy is already declared by toolRenderers[0]",
		},
		{
			name: "通配之后点名被拒绝",
			renderers: []ToolRenderer{
				{Server: "acme", Tools: []string{"*"}},
				{Server: "acme", Tools: []string{"deploy"}},
			},
			wantErr: "already covered by the wildcard in toolRenderers[0]",
		},
		{
			name: "点名之后通配被拒绝",
			renderers: []ToolRenderer{
				{Server: "acme", Tools: []string{"deploy"}},
				{Server: "acme"},
			},
			wantErr: "cannot be combined with named tools",
		},
		{
			name:      "tools 元素为空串被拒绝",
			renderers: []ToolRenderer{{Server: "acme", Tools: []string{"deploy", " "}}},
			wantErr:   "tools[1] must not be empty",
		},
		{
			name:      "tools 重复点同一工具被拒绝",
			renderers: []ToolRenderer{{Server: "acme", Tools: []string{"deploy", "deploy"}}},
			wantErr:   "listed twice",
		},
		{
			name:      "entry 绝对路径被拒绝",
			renderers: []ToolRenderer{{Server: "acme", Tools: []string{"deploy"}, Entry: "/tmp/tool.js"}},
			wantErr:   "relative path inside the app",
		},
		{
			name:      "entry 跳出应用目录被拒绝",
			renderers: []ToolRenderer{{Server: "acme", Tools: []string{"deploy"}, Entry: "../other/tool.js"}},
			wantErr:   "relative path inside the app",
		},
		{
			name:      "entry 反斜杠被拒绝",
			renderers: []ToolRenderer{{Server: "acme", Tools: []string{"deploy"}, Entry: `lib\tool.js`}},
			wantErr:   "relative path inside the app",
		},
		{
			name:      "entry 必须是 js",
			renderers: []ToolRenderer{{Server: "acme", Tools: []string{"deploy"}, Entry: "tool.ts"}},
			wantErr:   ".js module",
		},
		{
			name:      "presentation 必须合法",
			renderers: []ToolRenderer{{Server: "acme", Tools: []string{"deploy"}, Presentation: "drawer"}},
			wantErr:   "presentation",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := validToolManifest()
			m.ToolRenderers = tc.renderers
			if tc.mcp != nil {
				m.MCP = tc.mcp
			}
			err := m.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Validate() = %v, want error containing %q", err, tc.wantErr)
			}
		})
	}
}

// 未知的 toolRenderers 字段要被 DisallowUnknownFields 拒掉（手写清单拼错
// 字段名，静默忽略会让人以为生效了）。
func TestManifestToolRenderersUnknownField(t *testing.T) {
	raw := `{"id":"acme-app","name":"Acme","kind":"frontend",
		"mcp":[{"name":"acme","transport":"http","url":"https://acme.example.com/mcp"}],
		"toolRenderers":[{"server":"acme","tool":["deploy"]}]}`
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(path); err == nil {
		t.Fatal("unknown field inside toolRenderers must be rejected")
	}
}

// 绑定解析只认语法：tool:Bash 是一条合法绑定（内置工具），拒绝它的是
// canDeclare 的声明期规则，不是解析器。
func TestParseBindingAcceptsBuiltinToolName(t *testing.T) {
	b, err := ParseBinding("tool:Bash")
	if err != nil {
		t.Fatalf("tool:Bash must be a valid binding string, got %v", err)
	}
	if b.Kind != bindingKindTool || b.Server != "" || b.Tool != "Bash" {
		t.Fatalf("parsed = %+v", b)
	}

	good := map[string]Binding{
		"card:todo":        {Kind: bindingKindCard, Tag: "todo"},
		"tool:acme/deploy": {Kind: bindingKindTool, Server: "acme", Tool: "deploy"},
		"tool:acme/*":      {Kind: bindingKindTool, Server: "acme", Tool: "*"},
	}
	for raw, want := range good {
		got, err := ParseBinding(raw)
		if err != nil || got != want {
			t.Errorf("ParseBinding(%q) = %+v, %v; want %+v", raw, got, err, want)
		}
	}
	for _, bad := range []string{"", "todo", "card:", "tool:", "tool:/deploy", "tool:acme/", "tool:a/b/c", "other:x"} {
		if _, err := ParseBinding(bad); err == nil {
			t.Errorf("ParseBinding(%q) = nil error, want syntax error", bad)
		}
	}
}

// 「应用不能声明 tool:Bash」必须是 canDeclare 这条规则拒的，而不是解析器
// 不认识它。将来放开「允许某个应用覆盖内置工具渲染」只改 canDeclare。
func TestCanDeclareRejectsBuiltinToolByRule(t *testing.T) {
	source := declSource{app: "acme-app", cards: []string{"todo"}, mcps: []string{"acme"}}

	// 先证明绑定本身是合法的：解析器认它。
	if _, err := ParseBinding("tool:Bash"); err != nil {
		t.Fatalf("the parser must accept tool:Bash, got %v", err)
	}
	err := canDeclare(source, "tool:Bash")
	if err == nil {
		t.Fatal("an app declaring tool:Bash must be rejected")
	}
	if !strings.Contains(err.Error(), "mcp[]") {
		t.Fatalf("rejection must cite the mcp[] rule, got %q", err.Error())
	}
	if !strings.Contains(err.Error(), "tool:Bash") {
		t.Fatalf("rejection must name the binding, got %q", err.Error())
	}
}

func TestCanDeclareRules(t *testing.T) {
	source := declSource{app: "acme-app", cards: []string{"todo"}, mcps: []string{"acme"}}

	allowed := []string{"card:todo", "tool:acme/deploy", "tool:acme/*"}
	for _, b := range allowed {
		if err := canDeclare(source, b); err != nil {
			t.Errorf("canDeclare(%q) = %v, want nil", b, err)
		}
	}
	denied := map[string]string{
		"card:other":        "cards[]",
		"tool:other/deploy": "mcp[]",
		"tool:other/*":      "mcp[]",
		"tool:Bash":         "mcp[]",
	}
	for b, want := range denied {
		err := canDeclare(source, b)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("canDeclare(%q) = %v, want error containing %q", b, err, want)
		}
	}

	// 内置源认内置表自己的声明：card:scheduled-task 可以，别的应用的卡片不行。
	builtin := builtinSource()
	if err := canDeclare(builtin, "card:scheduled-task"); err != nil {
		t.Fatalf("builtin must declare card:scheduled-task: %v", err)
	}
	if err := canDeclare(builtin, "card:todo"); err == nil {
		t.Fatal("builtin must not declare an app's card tag")
	}
}

func TestRegistryToolRenderers(t *testing.T) {
	root := t.TempDir()
	writeApp(t, root, "acme-app", `{
		"id":"acme-app","name":"Acme","kind":"frontend",
		"mcp":[{"name":"acme","transport":"http","url":"https://acme.example.com/mcp"}],
		"toolRenderers":[
			{"server":"acme","tools":["deploy"],"entry":"deploy-tool.js","presentation":"expand"},
			{"server":"acme","tools":["status"]}
		]
	}`)
	if err := os.WriteFile(filepath.Join(root, "acme-app", "deploy-tool.js"), []byte("export function mount() {}"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeApp(t, root, "wild-app", `{
		"id":"wild-app","name":"Wild","kind":"frontend",
		"mcp":[{"name":"wild","transport":"http","url":"https://wild.example.com/mcp"}],
		"toolRenderers":[{"server":"wild","tools":["*"],"presentation":"inline"}]
	}`)

	r := NewRegistry(root)
	if err := r.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}

	list := r.ToolRenderers()
	if len(list) != 3 {
		t.Fatalf("got %d entries, want 3: %+v", len(list), list)
	}
	// 按 binding 排序：acme/deploy < acme/status < wild/*。
	byBinding := map[string]ToolRendererEntry{}
	for _, e := range list {
		byBinding[ToolBinding(e.Server, e.Tool)] = e
	}
	deploy, ok := byBinding["tool:acme/deploy"]
	if !ok {
		t.Fatalf("missing tool:acme/deploy in %+v", list)
	}
	if deploy.App != "acme-app" || deploy.Kind != KindFrontend || deploy.Entry != "deploy-tool.js" || deploy.Presentation != PresentationExpand {
		t.Fatalf("deploy = %+v", deploy)
	}
	if deploy.Version == "" {
		t.Fatal("deploy-tool.js exists: version must be its mtime")
	}

	status, ok := byBinding["tool:acme/status"]
	if !ok {
		t.Fatalf("missing tool:acme/status in %+v", list)
	}
	if status.Entry != "tool.js" {
		t.Fatalf("entry default = %q, want tool.js", status.Entry)
	}
	if status.Presentation != PresentationExpand {
		t.Fatalf("presentation default = %q, want expand", status.Presentation)
	}
	if status.Version != "" {
		t.Fatalf("missing module file must leave version empty, got %q", status.Version)
	}

	wild, ok := byBinding["tool:wild/*"]
	if !ok {
		t.Fatalf("missing tool:wild/* in %+v", list)
	}
	if wild.Presentation != PresentationInline {
		t.Fatalf("wildcard presentation = %q, want inline", wild.Presentation)
	}
}
