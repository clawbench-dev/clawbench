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
		{"漏写 kind 被拒绝", func(m *Manifest) { m.Kind = "" }, "kind"},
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
			m.Env = map[string]string{envKeyAppPort: "8080"}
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
