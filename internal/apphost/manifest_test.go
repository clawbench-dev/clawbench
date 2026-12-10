package apphost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validHosted() *Manifest {
	return &Manifest{
		ID:      "demo-app",
		Name:    "Demo",
		Kind:    KindHosted,
		Command: []string{"./demo-app"},
	}
}

func TestManifestValidate(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Manifest)
		wantErr string // 空表示应当通过
	}{
		{"hosted 完整清单", func(*Manifest) {}, ""},

		{"纯前端只要入口就够", func(m *Manifest) {
			*m = Manifest{ID: "lite", Name: "Lite", Kind: KindFrontend}
		}, ""},

		// 零值必须被拒绝，不能悄悄当成某种形态跑起来。
		// kind 不再必填：它由 command 推导（见 deriveKind）。所以这条从
		// "必须写"变成"写了不许与 command 打架"——两件事，后者才是现在的约束。
		{"kind 说有后端但没有 command", func(m *Manifest) { m.Kind = KindHosted; m.Command = nil }, "requires command"},
		{"kind 说前端但有 command", func(m *Manifest) { m.Command = []string{}; m.Kind = KindFrontend; m.Command = []string{"./run"} }, "must not set command"},
		{"kind 写了个不认识的", func(m *Manifest) { m.Kind = "server" }, "invalid"},
		{"乱写 kind 被拒绝", func(m *Manifest) { m.Kind = "server" }, "kind"},

		{"缺 id", func(m *Manifest) { m.ID = "" }, "id is required"},
		{"id 含大写被拒绝", func(m *Manifest) { m.ID = "Demo" }, "id"},
		{"id 含下划线被拒绝", func(m *Manifest) { m.ID = "demo_app" }, "id"},
		{"id 以连字符开头被拒绝", func(m *Manifest) { m.ID = "-demo" }, "id"},
		{"id 为空串以外的空白被拒绝", func(m *Manifest) { m.ID = " " }, "id"},
		{"id 长 64 通过", func(m *Manifest) { m.ID = strings.Repeat("a", 64) }, ""},
		{"id 长 65 被拒绝", func(m *Manifest) { m.ID = strings.Repeat("a", 65) }, "id"},

		{"缺 name", func(m *Manifest) { m.Name = "" }, "name is required"},
		{"name 全是空白被拒绝", func(m *Manifest) { m.Name = "   " }, "name is required"},

		{"hosted 缺 command", func(m *Manifest) { m.Command = nil }, "requires command"},
		{"hosted command 首个为空", func(m *Manifest) { m.Command = []string{" "} }, "command[0]"},
		{"hosted command 含 NUL 被拒绝", func(m *Manifest) { m.Command = []string{"./x", "a\x00b"} }, "NUL"},

		// 端口由平台分配，清单里写死会让两个应用抢同一个端口。
		{"hosted env 不许自带 APP_PORT", func(m *Manifest) {
			m.Env = map[string]string{envAppPort: "8080"}
		}, "the platform provides it"},

		// 纯前端的启动配置是误配，报错比默默忽略好。
		{"frontend 自带 command 被拒绝", func(m *Manifest) {
			*m = Manifest{ID: "lite", Name: "Lite", Kind: KindFrontend, Command: []string{"./x"}}
		}, "must not set command"},
		{"frontend 自带 healthPath 被拒绝", func(m *Manifest) {
			*m = Manifest{ID: "lite", Name: "Lite", Kind: KindFrontend, HealthPath: "/healthz"}
		}, "must not set healthPath"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := validHosted()
			tc.mutate(m)
			err := m.Validate()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected valid, got error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}

func TestManifestHasCapability(t *testing.T) {
	m := &Manifest{Capabilities: []string{"file.read", "File.Write"}}

	// 清单是人手写的，大小写不该成为坑。
	if !m.HasCapability("file.read") {
		t.Error("file.read should be granted")
	}
	if !m.HasCapability("file.write") {
		t.Error("hasCapability should be case-insensitive")
	}
	// 没声明的一律不许——白名单，不是黑名单。
	if m.HasCapability("terminal.exec") {
		t.Error("undeclared capability must not be granted")
	}
	if m.HasCapability("") {
		t.Error("empty capability must not be granted")
	}
}

func TestManifestEntryFile(t *testing.T) {
	if got := (&Manifest{}).EntryFile(); got != "index.html" {
		t.Errorf("default entry = %q, want index.html", got)
	}
	if got := (&Manifest{Entry: "app/main.html"}).EntryFile(); got != "app/main.html" {
		t.Errorf("explicit entry = %q, want app/main.html", got)
	}
}

func TestLoadManifest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "manifest.json")

	write := func(t *testing.T, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("正常读入", func(t *testing.T) {
		write(t, `{"id":"demo-app","name":"Demo","kind":"hosted","command":["./run"],"healthPath":"/healthz"}`)
		m, err := LoadManifest(path)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if m.ID != "demo-app" || m.Kind != KindHosted || m.HealthPath != "/healthz" {
			t.Fatalf("wrong parse: %+v", m)
		}
	})

	// 拼错字段名静默忽略，用户会以为配置生效了。
	t.Run("未知字段报错", func(t *testing.T) {
		write(t, `{"id":"demo-app","name":"Demo","kind":"hosted","command":["./run"],"healtPath":"/x"}`)
		_, err := LoadManifest(path)
		if err == nil {
			t.Fatal("expected error for unknown field, got nil")
		}
		if !strings.Contains(err.Error(), "healtPath") {
			t.Fatalf("error should name the offending field, got %q", err.Error())
		}
	})

	t.Run("校验失败会带上文件名", func(t *testing.T) {
		write(t, `{"id":"Demo","name":"D","kind":"hosted","command":["./run"]}`)
		_, err := LoadManifest(path)
		if err == nil {
			t.Fatal("expected validation error, got nil")
		}
		if !strings.Contains(err.Error(), "manifest.json") {
			t.Fatalf("error should name the file, got %q", err.Error())
		}
	})

	t.Run("文件不存在", func(t *testing.T) {
		if _, err := LoadManifest(filepath.Join(dir, "nope.json")); err == nil {
			t.Fatal("expected error for missing file, got nil")
		}
	})
}

func validCardManifest() *Manifest {
	return &Manifest{
		ID:           "task-card",
		Name:         "任务卡",
		Kind:         KindFrontend,
		Capabilities: []string{CapabilityCardRead},
		Card: &Card{
			Tag:         "scheduled-task",
			Title:       "定时任务",
			Fallback:    "已创建定时任务 #{{id}}",
			Attributes:  []CardAttribute{{Name: "id", Required: true, Type: "number"}},
			Prompt:      `After creating a task emit <scheduled-task id="task-id" />`,
			PromptScope: "command:cb-task",
			DataSource:  "task",
		},
	}
}

func TestManifestValidateCard(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Manifest)
		wantErr string
	}{
		{"完整卡片清单通过", func(*Manifest) {}, ""},
		{"hosted 卡片不能用平台 dataSource", func(m *Manifest) {
			*m = *validHosted()
			m.Card = validCardManifest().Card
		}, "requires kind \"frontend\""},
		{"标签名必须小写", func(m *Manifest) { m.Card.Tag = "Scheduled-Task" }, "invalid"},
		{"缺 prompt 被拒绝", func(m *Manifest) { m.Card.Prompt = " " }, "prompt is required"},
		{"作用域必须合法", func(m *Manifest) { m.Card.PromptScope = "sometimes" }, "promptScope"},
		{"title 和 fallback 至少要有一个", func(m *Manifest) {
			m.Card.Title = ""
			m.Card.Fallback = ""
		}, "title or fallback"},
		{"只带 id 却没声明读能力被拒绝", func(m *Manifest) {
			m.Capabilities = nil
		}, "requires capability"},
		{"属性类型必须合法", func(m *Manifest) { m.Card.Attributes[0].Type = "bool" }, "unknown type"},
		{"隐藏但没有卡片被拒绝", func(m *Manifest) { m.Card = nil; m.Hidden = true }, "hidden requires"},
		{"卡片模块必须是 js", func(m *Manifest) { m.Card.Entry = "card.html" }, ".js module"},
		{"readPath 必须带 id 占位", func(m *Manifest) { m.Card.ReadPath = "/api/todos" }, "{{id}}"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := validCardManifest()
			c.mutate(m)
			err := m.Validate()
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("Validate() = %v, want error containing %q", err, c.wantErr)
			}
		})
	}
}

func TestManifestCardSpec(t *testing.T) {
	m := validCardManifest()
	spec, ok := m.CardSpec()
	if !ok {
		t.Fatal("CardSpec() reported no card")
	}
	if spec.Tag != "scheduled-task" || spec.App != "task-card" {
		t.Fatalf("spec = %+v", spec)
	}
	if len(spec.Attributes) != 1 || spec.Attributes[0].Type != "number" || !spec.Attributes[0].Required {
		t.Fatalf("attributes = %+v", spec.Attributes)
	}

	plain := &Manifest{ID: "x", Name: "X", Kind: KindFrontend}
	if _, ok := plain.CardSpec(); ok {
		t.Fatal("a manifest without a card returned a spec")
	}
}

func TestValidateCardReadPath(t *testing.T) {
	for _, bad := range []string{"/api/todos", "api/todos/{{id}}", "/../x/{{id}}", "/a//b/{{id}}", "/a\\b/{{id}}"} {
		if err := validateCardReadPath(bad); err == nil {
			t.Fatalf("validateCardReadPath(%q) = nil", bad)
		}
	}
	if err := validateCardReadPath("/api/todos/{{id}}"); err != nil {
		t.Fatalf("valid readPath rejected: %v", err)
	}
}

func TestManifestHostedCardWithReadPath(t *testing.T) {
	m := validHosted()
	m.Card = validCardManifest().Card
	m.Card.DataSource = ""
	m.Card.ReadPath = "/api/todos/{{id}}"
	if err := m.Validate(); err != nil {
		t.Fatalf("hosted card rejected: %v", err)
	}
	spec, ok := m.CardSpec()
	if !ok || spec.Kind != string(KindHosted) || spec.ReadPath != "/api/todos/{{id}}" {
		t.Fatalf("spec = %+v, ok=%v", spec, ok)
	}
}

func TestManifestValidateAppMCP(t *testing.T) {
	ok := func(t *testing.T, mcp []AppMCP) {
		t.Helper()
		m := validHosted()
		m.MCP = mcp
		if err := m.Validate(); err != nil {
			t.Fatalf("expected a valid manifest, got %v", err)
		}
	}
	bad := func(t *testing.T, mcp []AppMCP, want string) {
		t.Helper()
		m := validHosted()
		m.MCP = mcp
		err := m.Validate()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("want an error containing %q, got %v", want, err)
		}
	}

	ok(t, []AppMCP{{Name: "local", Transport: "stdio", Command: "server"}})
	ok(t, []AppMCP{{Name: "remote", Transport: "http", URL: "https://mcp.example.com"}})

	bad(t, []AppMCP{{Name: "x", Transport: "sse", URL: "https://mcp.example.com"}}, "not supported")
	bad(t, []AppMCP{{Name: "x", Transport: "http"}}, "http(s) URL")
	bad(t, []AppMCP{{Name: "x", Transport: "stdio"}}, "stdio requires command")
	bad(t, []AppMCP{{Name: "", Transport: "http", URL: "https://mcp.example.com"}}, "name is required")
	bad(t, []AppMCP{
		{Name: "same", Transport: "http", URL: "https://a.example.com"},
		{Name: "same", Transport: "http", URL: "https://b.example.com"},
	}, "duplicated")
}

// TestKindIsDerivedFromCommand 钉住"作者不用回答我是哪种"这件事。
//
// 它同时说明另一点：kind 与 command 只能有一个事实来源。两个都写且不一致时
// 必须报错——静默选一个会让作者以为自己的声明生效了。
func TestKindIsDerivedFromCommand(t *testing.T) {
	t.Run("只写页面：推导成不带后端", func(t *testing.T) {
		m := &Manifest{ID: "lite", Name: "Lite"}
		if err := m.Validate(); err != nil {
			t.Fatalf("不写 kind 也不写 command 应当合法: %v", err)
		}
		if m.Kind != KindFrontend {
			t.Fatalf("推导结果 = %q, want %q", m.Kind, KindFrontend)
		}
	})

	t.Run("只写 command：推导成带后端", func(t *testing.T) {
		m := &Manifest{ID: "full", Name: "Full", Command: []string{"./run"}}
		if err := m.Validate(); err != nil {
			t.Fatalf("不写 kind 但写了 command 应当合法: %v", err)
		}
		if m.Kind != KindHosted {
			t.Fatalf("推导结果 = %q, want %q", m.Kind, KindHosted)
		}
	})

	t.Run("显式写且一致：通过", func(t *testing.T) {
		m := &Manifest{ID: "full", Name: "Full", Kind: KindHosted, Command: []string{"./run"}}
		if err := m.Validate(); err != nil {
			t.Fatalf("显式且一致应当通过: %v", err)
		}
	})

	t.Run("显式写但不一致：报错", func(t *testing.T) {
		m := &Manifest{ID: "full", Name: "Full", Kind: KindFrontend, Command: []string{"./run"}}
		if err := m.Validate(); err == nil {
			t.Fatal("kind 说没有后端却写了 command，应当报错而不是静默选一个")
		}
	})
}
