package apphost

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
)

// builtinFS holds the sample apps that ship with the server. They are copied
// into {data-dir}/apps/ once, so an installation gets a working card without
// the user having to author one first.
//
//go:embed builtin
var builtinFS embed.FS

// builtinMarker records that the built-in apps were already offered. It lives
// next to the app directories (not inside one) so Registry.Reload ignores it.
//
// The marker is what keeps a deliberate deletion deleted: without it, every
// restart would resurrect an app the user removed on purpose.
const builtinMarker = ".builtin-seeded"

// todoMCPMarker records that the built-in todo app was upgraded to ship its own
// MCP server. It is a separate marker because the app was seeded long before
// app-provided MCP existed; the seed marker alone would skip the upgrade.
const todoMCPMarker = ".todo-app-mcp-v1"

// SeedBuiltinApps copies the embedded sample apps into root on first run, then
// upgrades an already-seeded todo app so it carries its own MCP server.
func SeedBuiltinApps(root string) error {
	if err := seedBuiltinApps(root); err != nil {
		return err
	}
	return upgradeTodoAppMCP(root)
}

func seedBuiltinApps(root string) error {
	if _, err := os.Stat(filepath.Join(root, builtinMarker)); err == nil {
		return nil
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return fmt.Errorf("create apps dir: %w", err)
	}

	entries, err := fs.ReadDir(builtinFS, "builtin")
	if err != nil {
		return fmt.Errorf("read embedded apps: %w", err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dest := filepath.Join(root, e.Name())
		if _, err := os.Stat(dest); err == nil {
			continue
		}
		if err := copyEmbeddedTree(path.Join("builtin", e.Name()), dest); err != nil {
			return fmt.Errorf("seed app %s: %w", e.Name(), err)
		}
	}

	if err := os.WriteFile(filepath.Join(root, builtinMarker), []byte("1\n"), 0o600); err != nil {
		return fmt.Errorf("write seed marker: %w", err)
	}
	return nil
}

// upgradeTodoAppMCP 给已存在的内置待办补上自带的 MCP 服务。
//
// 内置应用只在首次启动时整目录拷贝一次，老安装里没有 mcp/ 与清单里的 mcp 段。
// 这里只补这两样，不改用户改过的页面/后端；识别不出是原版样例时整段跳过，
// 避免把一个用户自己写的同名应用改坏。
func upgradeTodoAppMCP(root string) error {
	marker := filepath.Join(root, todoMCPMarker)
	if _, err := os.Stat(marker); err == nil {
		return nil
	}
	appDir := filepath.Join(root, "todo-app")
	if !isStockTodoApp(appDir) {
		return nil
	}

	if err := copyEmbeddedFile("builtin/todo-app/mcp/main.go", filepath.Join(appDir, "mcp", "main.go")); err != nil {
		slog.Warn("upgrade built-in todo app: cannot copy the MCP server", "err", err)
		return nil
	}
	if err := addMCPToManifest(filepath.Join(appDir, "manifest.json")); err != nil {
		slog.Warn("upgrade built-in todo app: cannot update the manifest", "err", err)
		return nil
	}
	if err := os.WriteFile(marker, []byte("1\n"), 0o600); err != nil {
		return fmt.Errorf("write todo mcp marker: %w", err)
	}
	return nil
}

// isStockTodoApp 判断目录里是不是原版待办样例（而不是用户换掉的应用）。
func isStockTodoApp(appDir string) bool {
	raw, err := os.ReadFile(filepath.Join(appDir, "manifest.json"))
	if err != nil {
		return false
	}
	var m struct {
		Command []string `json:"command"`
		Card    *struct {
			Tag string `json:"tag"`
		} `json:"card"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	if m.Card == nil || m.Card.Tag != "todo" || len(m.Command) != 3 {
		return false
	}
	if m.Command[0] != "go" || m.Command[1] != "run" || m.Command[2] != "main.go" {
		return false
	}
	if _, err := os.Stat(filepath.Join(appDir, "main.go")); err != nil {
		return false
	}
	return true
}

// addMCPToManifest 在清单里补上 mcp 段；已经有（新安装）时不动。
//
// 用 map 重排后写回，JSON 语义不变；字段顺序会变成字典序，这对机器读取没有
// 影响，也避免用字符串拼接去改一个可能被用户改过的文件。
func addMCPToManifest(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var m map[string]any
	if uerr := json.Unmarshal(raw, &m); uerr != nil {
		return uerr
	}
	if _, ok := m["mcp"]; ok {
		return nil
	}
	embedded, err := builtinFS.ReadFile("builtin/todo-app/manifest.json")
	if err != nil {
		return err
	}
	var want map[string]any
	if uerr := json.Unmarshal(embedded, &want); uerr != nil {
		return uerr
	}
	mcp, ok := want["mcp"]
	if !ok {
		return nil
	}
	m["mcp"] = mcp
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return os.WriteFile(path, out, 0o644)
}

// copyEmbeddedFile 只拷一个文件；目标已存在时保留（用户可能改过）。
func copyEmbeddedFile(src, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	in, err := builtinFS.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	if mkdirErr := os.MkdirAll(filepath.Dir(dst), 0o755); mkdirErr != nil {
		return mkdirErr
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644) //nolint:gosec // public app source
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	if err := out.Close(); copyErr == nil {
		copyErr = err
	}
	return copyErr
}

// copyEmbeddedTree copies one embedded directory tree to dest.
//
// fs.WalkDir yields slash-separated paths (embed.FS is slash-only, whatever the
// host OS); joining them with filepath would produce `builtin\todo-app` on
// Windows, which the embedded FS cannot open. So the walk side stays on
// path/FromSlash and only the on-disk target uses filepath.
func copyEmbeddedTree(src, dest string) error {
	return fs.WalkDir(builtinFS, src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(filepath.FromSlash(src), filepath.FromSlash(p))
		if err != nil {
			return err
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := builtinFS.Open(p)
		if err != nil {
			return err
		}
		// 0644 is deliberate: these are static assets the server reads back and
		// serves; they contain no secrets.
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644) //nolint:gosec // public app assets
		if err != nil {
			_ = in.Close()
			return err
		}
		_, copyErr := io.Copy(out, in)
		if err := in.Close(); copyErr == nil {
			copyErr = err
		}
		if err := out.Close(); copyErr == nil {
			copyErr = err
		}
		return copyErr
	})
}
