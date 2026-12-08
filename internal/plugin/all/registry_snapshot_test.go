package all

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/plugins"

	"github.com/stretchr/testify/require"
)

// registrySnapshotPath 是前端读的那份服务端插件注册表快照。
//
// 它存在的理由只有一个：`feature: "<section>.enabled"` 两侧都是普通字符串，
// 前端写错一个字母不会编译失败、不会报错，只会让开关永远按"开"处理——页签
// 永远不消失。前端单测（`dockPluginManifest.test.ts`）拿这份文件对照每个
// feature 的前半段，所以"服务端真有这个 Section"变成了跑得起来的一条断言。
//
// 路径相对本包目录，因此 `go test ./...`（仓库根）与裸 `go test ./internal/plugin/all/`
// 都能找到同一份文件。
var registrySnapshotPath = filepath.Join(
	"..", "..", "..", "web", "src", "testUtils", "pluginSections.json",
)

type registrySnapshot struct {
	Comment string          `json:"comment"`
	Plugins []snapshotEntry `json:"plugins"`
}

type snapshotEntry struct {
	ID      string `json:"id"`
	Section string `json:"section"`
}

// TestRegistrySnapshot 把 RegisterAll 注册出来的插件导成前端可读的 JSON。
//
// 快照过期就红——不然它就成了第三份手抄清单：改了 Section 忘了更新文件，
// 前端照旧对着上一个版本校验，等于没校验。
func TestRegistrySnapshot(t *testing.T) {
	plugins.Reset()
	t.Cleanup(plugins.Reset)

	RegisterAll(0)

	registered := plugins.All()
	require.NotEmpty(t, registered)

	snap := registrySnapshot{
		Comment: "由 internal/plugin/all/registry_snapshot_test.go 生成，供前端 " +
			"web/src/composables/__tests__/dockPluginManifest.test.ts 校验 feature 键。不要手改。",
		Plugins: make([]snapshotEntry, 0, len(registered)),
	}
	for _, p := range registered {
		snap.Plugins = append(snap.Plugins, snapshotEntry{ID: p.ID, Section: p.Section})
	}

	want, err := json.MarshalIndent(snap, "", "  ")
	require.NoError(t, err)
	want = append(want, '\n')

	if os.Getenv("UPDATE_PLUGIN_SECTIONS") != "" {
		require.NoError(t, os.WriteFile(registrySnapshotPath, want, 0o644))
		return
	}

	got, err := os.ReadFile(registrySnapshotPath)
	require.NoError(t, err,
		"缺快照文件；生成：UPDATE_PLUGIN_SECTIONS=1 go test ./internal/plugin/all/ -run TestRegistrySnapshot")
	// The snapshot is committed; a Windows checkout has CRLF, the generator LF.
	require.Equal(t, string(want), strings.ReplaceAll(string(got), "\r\n", "\n"),
		"快照过期；重新生成：UPDATE_PLUGIN_SECTIONS=1 go test ./internal/plugin/all/ -run TestRegistrySnapshot")
}
