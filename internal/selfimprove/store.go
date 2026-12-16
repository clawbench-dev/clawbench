package selfimprove

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"clawbench/internal/model"
)

// storeMu 串行化本包的全部文件读写。自我提升的几个入口（HTTP handler、
// 夜间调度器、回合结束钩子）跑在不同的 goroutine 上，若只靠"每个文件独立
// 写"仍会在"读目录 + 逐个读文件"这种组合操作里看到半截状态（比如裁剪时刚
// 删掉一个文件、列表还在读它），因此这里用一把包级锁换简单和正确。
var storeMu sync.Mutex

// Root 返回自我提升数据的根目录；DataDir 未解析（启动早期）时返回空串，
// 调用方据此跳过所有文件操作而不是把文件写到当前目录。
func Root() string {
	if model.DataDir == "" {
		return ""
	}
	return filepath.Join(model.DataDir, "self-improve")
}

func suggestionsDir() string { return filepath.Join(Root(), "suggestions") }
func stateFile() string      { return filepath.Join(Root(), "state.json") }

// validID keeps an id from escaping the suggestions directory. The id reaches
// this package from an HTTP path segment, so "../" is the one thing it must
// never contain. The character set is otherwise permissive because ids are also
// hand-seeded in tests and E2E fixtures.
func validID(id string) bool {
	return id != "" && !strings.ContainsAny(id, `/\`) && !strings.Contains(id, "..")
}

// writeFileAtomic 先写临时文件再 rename。JSON 和建议列表都是"读整个文件"，
// 直接覆盖时若进程在写一半退出（或崩溃恢复前的写入者被强杀），留下的是
// 解析不了的半截 JSON，会让 GetSuggestion 永久报错。rename 在同一文件系统
// 内是原子的，读者要么看到旧内容要么看到完整新内容。
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		discardTemp(f, tmp)
		return err
	}
	// Sync 后再 rename：否则断电后可能看到新名字指向空内容。
	if err := f.Sync(); err != nil {
		discardTemp(f, tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// discardTemp closes and removes a half-written temp file after a failed write.
// The close/remove errors are irrelevant: the caller already has the real error
// and is about to return it.
func discardTemp(f *os.File, tmp string) {
	_ = f.Close()
	_ = os.Remove(tmp)
}

// SaveRunState 保存最近一次夜间任务的结果，供 UI 显示"上次跑成什么样"。
func SaveRunState(st RunState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("selfimprove: encode run state: %w", err)
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	if Root() == "" {
		return errors.New("selfimprove: data dir not resolved")
	}
	return writeFileAtomic(stateFile(), data)
}

// LoadRunState 读取夜间任务状态。文件尚不存在时返回 status="never"，让
// UI 能区分"从没跑过"和"跑过但失败了"。
func LoadRunState() (RunState, error) {
	storeMu.Lock()
	defer storeMu.Unlock()
	var st RunState
	data, err := os.ReadFile(stateFile())
	if errors.Is(err, os.ErrNotExist) {
		return RunState{Status: "never"}, nil
	}
	if err != nil {
		return st, fmt.Errorf("selfimprove: read run state: %w", err)
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return RunState{}, fmt.Errorf("selfimprove: decode run state: %w", err)
	}
	if st.Status == "" {
		st.Status = "never"
	}
	return st, nil
}
