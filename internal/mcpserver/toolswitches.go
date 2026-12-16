package mcpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
)

// ToolsFileName 是工具级开关在数据目录里的文件名。
const ToolsFileName = "mcp-tools.json"

// toolSwitchFile 是落盘格式：**只记被用户关掉的工具**。
//
// 存「禁用名单」而不是「启用名单」是产品决定：默认全部启用，以后新增的工具
// 对老数据目录也是开箱即用。存启用名单时每加一个工具都得再做一次迁移，否则
// 新工具在老用户那里默认是关的（真出过：四个凭证工具对已配置的用户不可见）。
type toolSwitchFile struct {
	Disabled []string `json:"disabled"`
}

// ToolsPath 返回数据目录下的工具开关文件路径。
func ToolsPath(dataDir string) string {
	return filepath.Join(dataDir, ToolsFileName)
}

// LoadEnabled 读取工具开关，返回 name → 是否启用。
//
// 规则：
//   - 文件不存在 → 写入默认值（一个都不禁用）并返回全部启用；
//   - 文件存在 → 只认目录里真实存在的工具名，未知名字（工具改名/删除后残留）
//     **忽略**，不让旧配置报错；
//   - 旧格式（启用名单）→ 换算成禁用名单并改写文件，只做这一次；
//   - 文件损坏 / 读不出来 → 返回错误。**绝不静默退回默认值**：那会让一次
//     磁盘问题把用户的勾选全部覆盖成默认。
func LoadEnabled(dataDir string) (map[string]bool, error) {
	// 空目录会让 filepath.Join 落到当前工作目录，把 mcp-tools.json 写进仓库。
	// 数据目录没初始化就是调用方的错误，直接报出来。
	if dataDir == "" {
		return nil, fmt.Errorf("读取 MCP 工具开关失败: 数据目录为空")
	}
	path := ToolsPath(dataDir)
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("读取 MCP 工具开关 %s 失败: %w", path, err)
		}
		cfg := toolSwitchFile{Disabled: []string{}}
		if err := writeToolsConfig(path, cfg); err != nil {
			return nil, err
		}
		return enabledFromDisabled(nil), nil
	}

	// 用两个可空指针区分「没有这个键」与「键的值是空数组」：旧格式里
	// enabled: [] 表示一个都不开，不能被当成「没配过」。
	var probe struct {
		Disabled *[]string `json:"disabled"`
		Enabled  *[]string `json:"enabled"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, fmt.Errorf("解析 MCP 工具开关 %s 失败（文件可能损坏，请修复或删除后重启）: %w", path, err)
	}
	if probe.Disabled == nil && probe.Enabled != nil {
		// 旧格式（启用名单）：一次性改写为新格式，**不保留旧的勾选**。
		//
		// 原因是旧格式分不清两件事：用户取消了某个工具，和「这个工具是之后
		// 才加进来的」。旧格式的默认值本来就是「全部启用」，所以几乎每份旧
		// 文件里写的都是当时那份完整名单——照着它换算禁用名单，只会把后来
		// 新增的工具永久锁成关的（真出过：四个凭证工具对老用户不可见）。
		// 按新规则「没被用户禁用就是启用」，旧文件一律按「没禁用任何工具」处理。
		if err := writeToolsConfig(path, toolSwitchFile{Disabled: []string{}}); err != nil {
			return nil, err
		}
		return enabledFromDisabled(nil), nil
	}
	var disabled []string
	if probe.Disabled != nil {
		disabled = *probe.Disabled
	}
	return enabledFromDisabled(disabled), nil
}

// SaveEnabled 保存启用集合（换算成禁用名单落盘）。未知名字会被忽略并记一条
// 日志。写盘失败时原文件保持不变（临时文件 + rename）。
func SaveEnabled(dataDir string, names []string) error {
	known := make(map[string]bool, len(toolNames()))
	for _, n := range toolNames() {
		known[n] = true
	}
	clean := make([]string, 0, len(names))
	var dropped []string
	for _, n := range names {
		if known[n] {
			clean = append(clean, n)
		} else {
			dropped = append(dropped, n)
		}
	}
	if len(dropped) > 0 {
		slog.Warn("mcp-tools: 忽略未知工具名", "names", dropped)
	}
	return writeToolsConfig(ToolsPath(dataDir), toolSwitchFile{Disabled: disabledFromEnabled(clean)})
}

// disabledFromEnabled 把启用名单换算成禁用名单：目录里不在名单上的都算禁用。
func disabledFromEnabled(enabled []string) []string {
	on := make(map[string]bool, len(enabled))
	for _, n := range enabled {
		on[n] = true
	}
	disabled := make([]string, 0, len(toolNames()))
	for _, n := range toolNames() {
		if !on[n] {
			disabled = append(disabled, n)
		}
	}
	sort.Strings(disabled)
	return disabled
}

// enabledFromDisabled 把禁用名单换算成 name → 是否启用。
// 目录外的名字直接丢弃（见 LoadEnabled 的说明）：工具改名/删除后残留的
// 禁用记录不该让新工具莫名其妙地消失。
func enabledFromDisabled(disabled []string) map[string]bool {
	off := make(map[string]bool, len(disabled))
	for _, n := range disabled {
		off[n] = true
	}
	out := make(map[string]bool, len(toolNames()))
	for _, n := range toolNames() {
		if !off[n] {
			out[n] = true
		}
	}
	return out
}

// writeToolsConfig 写 {dataDir}/mcp-tools.json（0600）。与令牌文件同一套
// 临时文件 + rename，避免读到写了一半的内容。
func writeToolsConfig(path string, cfg toolSwitchFile) error {
	dataDir := filepath.Dir(path)
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("创建数据目录失败: %w", err)
	}
	if cfg.Disabled == nil {
		cfg.Disabled = []string{}
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 MCP 工具开关失败: %w", err)
	}
	tmp, err := os.CreateTemp(dataDir, ToolsFileName+".tmp-*")
	if err != nil {
		return fmt.Errorf("创建 MCP 工具开关临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("设置 MCP 工具开关权限失败: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("写入 MCP 工具开关失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("关闭 MCP 工具开关失败: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("替换 MCP 工具开关 %s 失败: %w", path, err)
	}
	return nil
}

// ToolsResponse 是 GET / PUT /api/mcp/tools 的响应体。
type ToolsResponse struct {
	Tools        []ToolInfo `json:"tools"`
	EnabledCount int        `json:"enabledCount"`
	TotalCount   int        `json:"totalCount"`
}

// ToolsPayload 按启用集合生成 API 响应。
func ToolsPayload(enabled map[string]bool) ToolsResponse {
	tools := Catalog(enabled)
	count := 0
	for _, t := range tools {
		if t.Enabled {
			count++
		}
	}
	return ToolsResponse{Tools: tools, EnabledCount: count, TotalCount: len(tools)}
}
