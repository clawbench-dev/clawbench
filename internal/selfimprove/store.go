package selfimprove

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"clawbench/internal/model"
)

// storeMu 串行化本包的全部文件读写。自我提升的几个入口（HTTP handler、
// 夜间调度器、回合结束钩子）跑在不同的 goroutine 上，若只靠"每个文件独立
// 写"仍会在"读目录 + 逐个读文件"这种组合操作里看到半截状态（比如裁剪时刚
// 删掉一个文件、列表还在读它），因此这里用一把包级锁换简单和正确。
var storeMu sync.Mutex

// defaultRejectKeep 是未指定 keep 时保留的拒绝记录条数。拒绝列表的用途只是
// "最近做了什么决定、能不能反悔"，用户不会回翻几百条，留多了只会让目录越塞
// 越大、列表接口越慢；200 条足够覆盖最近几次会话。
const defaultRejectKeep = 200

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

// EnsureDirs 创建根、建议、进度、记忆、技能四个目录。它们由不同入口写入
// （建议与记忆来自夜间整理，技能来自应用器），任何一个缺失都会让对应的写入
// 在启动后第一次落空。
func EnsureDirs() error {
	storeMu.Lock()
	defer storeMu.Unlock()
	root := Root()
	if root == "" {
		return errors.New("selfimprove: data dir not resolved")
	}
	for _, d := range []string{root, suggestionsDir(), processedDir(), memoryDir(), ManagedSkillsRoot()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("selfimprove: create %s: %w", d, err)
		}
	}
	return nil
}

// NewID 生成建议 id：UTC 时间到秒 + 6 位随机 hex。时间前缀让按文件名排序
// 就近似按创建时间排序，随机后缀保证同一秒内并发的多条建议不撞名。
func NewID(now time.Time) string {
	b := make([]byte, 3)
	if _, err := rand.Read(b); err != nil {
		// 随机源不可用时就退化为纳秒低位；ID 只需在一个数据目录内唯一。
		n := uint32(now.UnixNano() & 0xFFFFFFFF) // 只取低位做后缀，溢出无意义
		b = []byte{byte((n >> 16) & 0xFF), byte((n >> 8) & 0xFF), byte(n & 0xFF)}
	}
	return now.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// validID keeps an id from escaping the suggestions directory. The id reaches
// this package from an HTTP path segment, so "../" is the one thing it must
// never contain. The character set is otherwise permissive because ids are also
// hand-seeded in tests and E2E fixtures.
func validID(id string) bool {
	return id != "" && !strings.ContainsAny(id, `/\`) && !strings.Contains(id, "..")
}

func suggestionPath(id string) string {
	return filepath.Join(suggestionsDir(), id+".json")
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
