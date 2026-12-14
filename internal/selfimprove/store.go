package selfimprove

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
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

// SaveSuggestion 全量覆盖写入一条建议（调用方负责带上 id）。
func SaveSuggestion(s Suggestion) error {
	if !validID(s.ID) {
		return errors.New("selfimprove: suggestion id is empty")
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("selfimprove: encode suggestion %s: %w", s.ID, err)
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	if Root() == "" {
		return errors.New("selfimprove: data dir not resolved")
	}
	return writeFileAtomic(suggestionPath(s.ID), data)
}

// GetSuggestion 读取单条建议。与列表不同，这里不吞坏数据：调用方通常是要
// 基于它做状态迁移，读到半截 JSON 却返回"不存在"会让后续写入覆盖坏文件、
// 丢掉可恢复的内容，所以把解析错误原样报上去。
func GetSuggestion(id string) (Suggestion, bool, error) {
	if !validID(id) {
		return Suggestion{}, false, errors.New("selfimprove: invalid suggestion id")
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	var s Suggestion
	data, err := os.ReadFile(suggestionPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return s, false, nil
	}
	if err != nil {
		return s, false, fmt.Errorf("selfimprove: read suggestion %s: %w", id, err)
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return Suggestion{}, true, fmt.Errorf("selfimprove: decode suggestion %s: %w", id, err)
	}
	return s, true, nil
}

// ListSuggestions 列出建议。projectID < 0 表示不限项目，status 为空表示不限
// 状态；结果按 CreatedAt 降序（新的在上）。单个损坏文件跳过：一条坏记录
// 不应该让整个面板变成空白，用户至少要能看到其余的。
func ListSuggestions(projectID int64, status Status) ([]Suggestion, error) {
	storeMu.Lock()
	defer storeMu.Unlock()
	if Root() == "" {
		return nil, errors.New("selfimprove: data dir not resolved")
	}
	entries, err := os.ReadDir(suggestionsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("selfimprove: list suggestions: %w", err)
	}
	out := make([]Suggestion, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(suggestionsDir(), name))
		if err != nil {
			continue
		}
		var s Suggestion
		if err := json.Unmarshal(data, &s); err != nil {
			continue
		}
		// Global-scope suggestions are visible from every project: they propose
		// a change to a skill that applies everywhere, so hiding them in the
		// project that did not happen to produce them would leave the review
		// half-done. Project-scoped records stay scoped.
		if projectID >= 0 && s.ProjectID != projectID && s.Scope != ScopeGlobal {
			continue
		}
		if status != "" && s.Status != status {
			continue
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

// DeleteSuggestion 删除一条建议；不存在视为成功（重复删除应当是幂等的）。
func DeleteSuggestion(id string) error {
	if !validID(id) {
		return errors.New("selfimprove: invalid suggestion id")
	}
	storeMu.Lock()
	defer storeMu.Unlock()
	err := os.Remove(suggestionPath(id))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("selfimprove: delete suggestion %s: %w", id, err)
	}
	return nil
}

// CountSuggestions 统计各状态条数，返回的 map 只含出现过的状态。缺省计数
// 交给调用方按 0 处理，省得这里为每种状态都预置 0。
func CountSuggestions(projectID int64) (map[Status]int, error) {
	list, err := ListSuggestions(projectID, "")
	if err != nil {
		return nil, err
	}
	counts := make(map[Status]int, 5)
	for _, s := range list {
		counts[s.Status]++
	}
	return counts, nil
}

// PruneRejected 按条数保留最近的拒绝记录，超出部分从最旧的开始删。
// 为什么要裁剪：拒绝记录只服务于"看错了能不能反悔"，不需要归档；而夜间
// 任务会持续产出建议，若不裁剪目录会无限增长、面板列表也随之变慢。
func PruneRejected(keep int) error {
	if keep <= 0 {
		keep = defaultRejectKeep
	}
	rejected, err := ListSuggestions(-1, StatusRejected)
	if err != nil {
		return err
	}
	if len(rejected) <= keep {
		return nil
	}
	// ListSuggestions 是降序，尾部就是最旧的 keep 条之外的部分。
	for _, s := range rejected[keep:] {
		if err := DeleteSuggestion(s.ID); err != nil {
			return err
		}
	}
	return nil
}

// RecoverWriting 把崩溃时停在 writing 的建议改回 agreed，以便应用器可以
// 重新拾起它们。保留 Error：上一次失败的说明对用户仍有价值，清掉反而让人
// 以为"从没失败过"。
func RecoverWriting() error {
	list, err := ListSuggestions(-1, StatusWriting)
	if err != nil {
		return err
	}
	for _, s := range list {
		s.Status = StatusAgreed
		if err := SaveSuggestion(s); err != nil {
			return err
		}
	}
	return nil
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
