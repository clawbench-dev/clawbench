package selfimprove

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"clawbench/internal/agentcore/tools"
	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// The learning agent: what one archived conversation is handed to.
//
// Design (docs/plans/2026-12-15-self-improve-builtin-agent-design.md) §5: the
// session is exported to a file verbatim, and a built-in agent is pointed at
// that file with the skill and memory tools in hand. It reads, it decides, and
// it writes — there is no review queue any more.
//
// This package stays a leaf, so the agent itself is reached through
// SessionLearner, which internal/service implements (it has the built-in agent
// and the LLM client). Everything the agent needs FROM this package — the
// skill lookup, the write hooks, the memory store — is wired here.
type SessionLearner interface {
	// Learn runs the agent over one exported transcript file. The agent may call
	// skill_write and memory_write while it runs; the hooks for both are
	// installed by the caller of this interface (see LearnSpec).
	Learn(ctx context.Context, spec LearnSpec) (LearnOutcome, error)
}

// LearnSpec is everything the agent gets for one session.
type LearnSpec struct {
	// SystemPrompt is the agent's brief. It is NOT the user's agent prompt: this
	// run is a different job (design §5).
	SystemPrompt string
	// Prompt is the one-shot instruction naming the transcript file.
	Prompt string
	// WorkDir is the session's temporary directory: the transcript file lives
	// here, and it is the base for relative paths.
	WorkDir string
	// AllowedPaths is the fence: the temp dir, the project directory (to read
	// AGENTS.md) and the managed skills root (to write skills).
	AllowedPaths []string
	// SessionID / ProjectID identify the conversation being learned from.
	SessionID string
	ProjectID int64
	// Skills is the lookup the skill_* tools read from. It must include the
	// managed skills of this project.
	Skills tools.SkillLookup
	// SkillWriter announces every skill write (a write takes effect immediately;
	// there is no history or revert).
	SkillWriter tools.SkillWriter
	// AllowCreateSkill mirrors the feature setting of the same name.
	AllowCreateSkill bool
	// CreateDir is the managed skills directory a NEW skill is written into:
	// the scope directory of this project (or global). The first skill has to
	// be creatable while the library is still empty, so this is passed in
	// rather than derived from an existing skill.
	CreateDir string
	// MemoryStore is the memory_* tool's backend.
	MemoryStore tools.MemoryStore
	// Scope / ProjectID for memory writes. A run works on one conversation in
	// one project, so the model does not get to choose.
	MemoryScope string
}

// LearnOutcome is what the agent did, for the pass log and the UI line.
type LearnOutcome struct {
	// Rounds / ToolCalls bound what happened; a run that used none did nothing.
	Rounds    int
	ToolCalls int
	// SkillsWritten and MemoryWritten are the counts the agent reported.
	SkillsWritten int
	MemoryWritten int
	// Messages is how many messages the pass had to read. 0 means there was
	// nothing to read: the UI must not call that "nothing new to learn".
	Messages int
	// LastMessageID is the id of the last message read: the ledger stores it so
	// the next pass only revisits the session when new messages arrive.
	LastMessageID int64
	// Report is the agent's closing text: its own account of what it changed
	// (or "nothing to save"). Kept for the pass log.
	Report string
	// Error is a non-fatal note (a write that was refused and retried, a
	// sub-agent that failed). Empty when everything went cleanly.
	Error string
}

var (
	learnerMu      sync.RWMutex
	sessionLearner SessionLearner
)

// SetSessionLearner installs the agent runner. Called once from the plugin's
// start (it lives in internal/service, which may import this package).
func SetSessionLearner(l SessionLearner) {
	learnerMu.Lock()
	sessionLearner = l
	learnerMu.Unlock()
}

// DefaultLearner returns the installed runner, or nil when none is wired.
func DefaultLearner() SessionLearner {
	learnerMu.RLock()
	defer learnerMu.RUnlock()
	return sessionLearner
}

// learnerSystemPrompt is the brief the agent gets for one session.
//
// It is a DIFFERENT job from the user's own agent prompt: no chat rules, no
// persona — just "read this conversation and leave the library better". The
// rules that matter are the ones the tools enforce (a quote, an exact match, a
// subject); the prompt repeats them because a rule the model has read is a rule
// it will not trip over.
func learnerSystemPrompt(cfg model.SelfImproveConfig) string {
	return `你在读一段已经结束的对话，从中提炼值得长期留下的东西，并直接写进技能库或记忆库。

你会拿到一个文件：这次对话的全文（逐条消息，包括工具调用及其输出）。
先用 read 看它的开头，再用 offset/limit 或 grep 按需看需要的段落——文件可能很长，不要一次全读进来。

你能改的东西只有两样：
- 技能（skill_list / skill_read / skill_write）：遇到某类任务时的做法、顺序、注意事项。
- 记忆（memory_write）：用户的偏好、项目的固定事实、这台机器具备什么。

分界：记忆回答"是什么"（一句话陈述），技能回答"怎么做"（有动作有步骤）。
同一条两边都能放时写进技能——技能能写细节、能按需读。

规矩（工具会强制检查，不是建议）：
1. 改已有技能前必须先 skill_read 它；只有"自我提升托管"的技能能改（skill_list 里能看到）。
2. 改技能只能做一处精确替换：old_string 必须逐字来自你刚读到的内容，且只出现一次。
3. 写记忆必须带 quote（用户的原话）和 message_id，内容不超过 80 字。
4. 动手前先 memory_write action=list 把现有的记忆整个看一遍（见下）。
5. 不确定就别写。没有值得留下的就什么都不做——空手而归是正常结果。

同一件事以前记过、这次又说了一遍：
- 用 memory_write action=confirm，id 是那条记忆，quote 这次的原话，message_id 这次的消息。
- 内容是原来那句，一个字都不动；确认次数会 +1。
- 跟「新增」的区别：内容不一样的才用 add（那是修订）；内容一样的用 confirm。

每次动手之前，先把现有的记忆理顺一遍（每次都要，不管这次写不写）：
- 用 memory_write action=list 看现在存着的全部记忆，一条条过。
- 已经不对的（跟这个项目的事实对不上、说过时了、自相矛盾）、跟这次要做的事冲突的，
  用 memory_write action=archive 删掉，id 是那条，reason 写清楚为什么删
  （比如「跟已有的这条冲突」「这条已经过时」）。
- 同一个 subject 是替换，不是新增。
- 这些删除和你的写入一样会留记录（删的是谁、为什么、还剩几天能反悔），不会悄悄丢。
- 没有要删的就一条都别动，别为了清理而清理。

不要记：
- 临时状态、环境故障（没装命令、没配密钥）、对工具的负面结论、重试就好的一次性错误。
- 没跑通却包装成"推荐流程"的东西。
- PR 号、issue 号、日期、用户的原始引述（规则要能脱离事件独立成立）。
- 密钥、密码、token、私钥、身份证/手机号这类内容。

` + when(cfg.ProjectContext, "项目自带的说明文件（AGENTS.md）如果存在，可以读它来判断一件事是项目级的还是全局级的。") + `
` + when(cfg.AllowCreateSkill, "可以新建技能，但名字要用大类名，不要用某个具体任务的名字。")
}

// when returns text if cond holds, else the empty string.
//
// The name is deliberately positive ("say this WHEN the switch is on"): the
// first version of these two call sites used a negated helper and read as the
// opposite of what was meant — one sentence never appeared and the other
// appeared only with the feature turned OFF.
func when(cond bool, text string) string {
	if cond {
		return text
	}
	return ""
}

// transcriptSessionIDRE is the shape of a session id: letters, digits, - and _.
// It mirrors the HTTP layer's sessionIDRE (internal/plugin/selfimprove); the
// id becomes a file name here, so anything else is refused outright instead of
// producing a path outside transcripts/.
var transcriptSessionIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// validTranscriptID reports whether sessionID may be used as a transcript name.
func validTranscriptID(sessionID string) bool {
	return transcriptSessionIDRE.MatchString(sessionID)
}

// TranscriptPath is where one session's raw transcript is exported for the
// agent to read. One file per session, inside the data directory, deleted when
// the pass moves on. Returns "" for a malformed session id.
func TranscriptPath(sessionID string) string {
	if !validTranscriptID(sessionID) {
		return ""
	}
	return filepath.Join(Root(), "transcripts", sessionID+".txt")
}

// ExportTranscript writes the session's full text, verbatim, to a file.
//
// Design §5.1: no truncation and no elision — tools keep their name, their input
// and their output, because "how it was done" is exactly what a skill has to
// record. The old truncation (800 chars a message, 30k a session, middle cut)
// is what made the advice vague.
//
// The file is temporary: the caller removes it after the run. It contains
// whatever the conversation contained, secrets included, so it must not outlive
// the pass.
func ExportTranscript(sessionID string, msgs []SourceMessage) (string, int, error) {
	path := TranscriptPath(sessionID)
	if path == "" {
		return "", 0, fmt.Errorf("invalid session id %q", sessionID)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", 0, err
	}
	var b strings.Builder
	n := 0
	for _, m := range msgs {
		text := transcriptLine(m)
		if text == "" {
			continue
		}
		b.WriteString(text)
		b.WriteString("\n")
		n++
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		return "", 0, err
	}
	return path, n, nil
}

// RemoveTranscript deletes the exported file. Best effort: a leftover file is
// cleaned up by the next pass, and failing to delete it must not fail the pass.
func RemoveTranscript(sessionID string) {
	path := TranscriptPath(sessionID)
	if path == "" {
		return
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		slog.Warn("self-improve: could not remove the exported transcript",
			slog.String("session", sessionID), slog.String("err", err.Error()))
	}
}

// cleanupTranscripts removes every export left behind by an earlier pass that
// died before it could delete its own. Called at the start of a pass.
func cleanupTranscripts() {
	dir := filepath.Dir(TranscriptPath("x"))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
}

// transcriptLine renders one message for the exported file: the role, the
// message id (so the agent can quote a message_id into a memory), and the text.
//
// The text is the FULL content: for an assistant row that means the text blocks
// AND every tool call with its input and its output. That is the point of
// exporting instead of truncating.
func transcriptLine(m SourceMessage) string {
	label := "助手"
	if m.Role == "user" {
		label = "用户"
	}
	body := fullMessageText(m)
	if strings.TrimSpace(body) == "" {
		return ""
	}
	return fmt.Sprintf("=== [#%d] %s ===\n%s\n", m.ID, label, body)
}

// learnOne runs the agent over one session and reports what happened.
//
// The transcript file is exported, the agent runs, the file is removed. A
// failure to export is a failure of this session (nothing was read); a failure
// INSIDE the agent is recorded and the pass moves on — one bad conversation must
// not cost the whole night.
func learnOne(ctx context.Context, src SessionSource, s SourceSession, cfg model.SelfImproveConfig) (LearnOutcome, error) {
	learner := DefaultLearner()
	if learner == nil {
		return LearnOutcome{}, errors.New("没有可用的学习智能体（内置智能体未接入）")
	}
	msgs, err := src.ReadMessages(s.ID)
	if err != nil {
		return LearnOutcome{}, fmt.Errorf("%w: %w", ErrReadSession, err)
	}
	if len(msgs) == 0 {
		// A session purged between listing and reading is normal, not a failure.
		return LearnOutcome{}, nil
	}
	path, count, err := ExportTranscript(s.ID, msgs)
	if err != nil {
		return LearnOutcome{}, fmt.Errorf("导出会话失败: %w", err)
	}
	defer RemoveTranscript(s.ID)

	spec := LearnSpec{
		SystemPrompt:     learnerSystemPrompt(cfg),
		Prompt:           learnerPrompt(s.ID, path, count),
		WorkDir:          filepath.Dir(path),
		AllowedPaths:     learnAllowedPaths(s.ProjectID, filepath.Dir(path)),
		SessionID:        s.ID,
		ProjectID:        s.ProjectID,
		Skills:           SkillLookupFor(s.ProjectID),
		SkillWriter:      skillWriterHook(s.ID),
		AllowCreateSkill: cfg.AllowCreateSkill,
		CreateDir:        ManagedScopeDir(scopeForSession(s.ProjectID), s.ProjectID),
		MemoryStore:      NewMemoryToolStore(),
		MemoryScope:      string(scopeForSession(s.ProjectID)),
	}
	out, err := learner.Learn(ctx, spec)
	if err != nil {
		out.Messages = count
		out.LastMessageID = msgs[len(msgs)-1].ID
		return out, err
	}
	out.Messages = count
	out.LastMessageID = msgs[len(msgs)-1].ID
	slog.Info("self-improve: session learned",
		slog.String("session", s.ID),
		slog.Int64("project", s.ProjectID),
		slog.Int("messages", count),
		slog.Int("rounds", out.Rounds),
		slog.Int("toolCalls", out.ToolCalls),
		slog.Int("skills", out.SkillsWritten),
		slog.Int("memories", out.MemoryWritten))
	return out, nil
}

// learnAllowedPaths is the fence for one run: the transcript's directory, the
// project's own directory (so the agent can read AGENTS.md), and the managed
// skills root (so a skill_write that creates a directory stays inside the fence
// the file tools enforce).
//
// Anything else is refused by the file tools. The order matters: the FIRST
// entry is the base for relative paths (design §8.3).
func learnAllowedPaths(projectID int64, transcriptDir string) []string {
	paths := []string{transcriptDir}
	if doc := projectPathFor(projectID); doc != "" {
		paths = append(paths, doc)
	}
	if root := ManagedSkillsRoot(); root != "" {
		paths = append(paths, root)
	}
	return paths
}

// scopeForSession is the scope a run's memories go into: the project, unless
// the feature allows cross-project writes.
func scopeForSession(projectID int64) Scope {
	cfg := model.ConfigInstance.SelfImprove
	if cfg.AllowCrossProject && cfg.AllowPromoteGlobal {
		return ScopeProject // the model may still pick global; see the prompt
	}
	_ = projectID
	return ScopeProject
}

// learnerPrompt is the one-shot instruction: what this session is and where its
// transcript is.
func learnerPrompt(sessionID, path string, count int) string {
	return fmt.Sprintf(`这次要读的对话在 %s（共 %d 条消息）。
先 read 它的开头，再按需往下看。
看完自己决定要改哪些技能、写哪些记忆，直接用工具写进去。`,
		filepath.Base(path), count)
}

// The outcomes of one learning pass, as distinct errors rather than free
// sentences: the on-demand path shows its failures to a person, and only the
// caller knows which of "the switch is off" / "already busy" / "there was
// nothing to read" / "the model call failed" it is looking at. String matching
// on a Chinese sentence is not a contract.
var (
	// ErrDisabled means the feature switch is off.
	ErrDisabled = errors.New("自我提升未启用")
	// ErrBusy means a pass (nightly or another on-demand summary) is running.
	ErrBusy = errors.New("整理正在进行中，等这一轮结束再总结这一段")
	// ErrNoSource means the database-backed session reader was never installed.
	ErrNoSource = errors.New("没有可用的会话来源（数据库未就绪）")
	// ErrReadSession means the session's messages could not be read at all —
	// a storage failure, NOT "the conversation is empty".
	ErrReadSession = errors.New("读取会话失败")
)

// errNoModel is returned when the learning agent is not installed (no built-in
// agent, no model bound). It is a distinct error because the caller may be a
// person waiting for an answer (the on-demand summary), not just a nightly pass
// that logs and moves on.
var errNoModel = errors.New("没有可用的学习智能体：请确认内置智能体已启用并绑定了模型")

// ErrNoModel is errNoModel in exported form, so the HTTP layer can map it to
// its own message key instead of relaying this sentence verbatim.
var ErrNoModel = errNoModel

// fullMessageText is the message text WITH everything: the text, each tool
// call's name, its INPUT and its OUTPUT.
//
// This is the deliberate opposite of messageText (design §5.1): the old path
// kept only the tool NAME and dropped the rest, which threw away exactly the
// part a skill has to record — what was run, against what, and what came back.
// The exported file carries the whole thing.
//
// Thinking blocks are dropped on purpose: they are not what was said, and they
// would roughly double the file.
func fullMessageText(m SourceMessage) string {
	if m.Role == "user" {
		return m.Content
	}
	var payload struct {
		Blocks []model.ContentBlock `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(m.Content), &payload); err != nil || payload.Blocks == nil {
		// Plain-text assistant rows (older data / other clients) are used as-is.
		return m.Content
	}
	var b strings.Builder
	for _, blk := range payload.Blocks {
		switch blk.Type {
		case "text":
			if t := strings.TrimSpace(blk.Text); t != "" {
				writeBlock(&b, t)
			}
		case "tool_use":
			if blk.Name == "" {
				continue
			}
			label := "工具 " + blk.Name
			if blk.Status == "error" {
				label += "（失败）"
			}
			var line strings.Builder
			fmt.Fprintf(&line, "[%s]", label)
			if len(blk.Input) > 0 {
				if raw, err := json.Marshal(blk.Input); err == nil {
					fmt.Fprintf(&line, "\n输入: %s", string(raw))
				}
			}
			if out := strings.TrimSpace(blk.Output); out != "" {
				fmt.Fprintf(&line, "\n输出:\n%s", out)
			}
			writeBlock(&b, line.String())
		}
	}
	return b.String()
}

func writeBlock(b *strings.Builder, text string) {
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	b.WriteString(text)
}

// SkillLookupFor builds the skill lookup one self-improve run reads from.
//
// It returns the MANAGED skills visible to this project only: the loop may only
// change what it owns, so those are the only skills the agent is offered. A
// user's own skill or a market install is not listed here, which is also what
// keeps skill_write from ever being pointed at one.
func SkillLookupFor(projectID int64) tools.SkillLookup {
	return func() []skill.Skill {
		managed, err := ListManagedSkills(projectID)
		if err != nil {
			return nil
		}
		out := make([]skill.Skill, 0, len(managed))
		for _, ms := range managed {
			out = append(out, skill.Skill{
				Name:        ms.Name,
				Description: ms.Description,
				Path:        ms.Path,
				Source: skill.Source{
					Kind:    skill.SourceUserDir,
					Label:   "self-improve",
					Dir:     ManagedScopeDir(ms.Scope, ms.ProjectID),
					Managed: true,
				},
			})
		}
		return out
	}
}

// skillWriterHook is the hook every skill write goes through. It only announces
// the write now: there is no version history to record.
func skillWriterHook(sessionID string) tools.SkillWriter {
	_ = sessionID
	return tools.SkillWriter{
		Announce: func(line string) { slog.Info("self-improve: " + line) },
	}
}

// locateManagedSkillForWrite finds which scope owns a skill name: the project
// one wins over a global one of the same name (the more specific record).
func locateManagedSkillForWrite(name string) (Scope, int64, error) {
	dirs := listManagedScopeDirs()
	for _, d := range dirs {
		if _, err := os.Stat(filepath.Join(d.dir, name, "SKILL.md")); err == nil {
			return d.scope, d.projectID, nil
		}
	}
	return "", 0, fmt.Errorf("找不到这个技能 %q", name)
}

type managedScopeDir struct {
	scope     Scope
	projectID int64
	dir       string
}

// listManagedScopeDirs lists every scope directory that exists, global first.
func listManagedScopeDirs() []managedScopeDir {
	root := ManagedSkillsRoot()
	if root == "" {
		return nil
	}
	var out []managedScopeDir
	if dir := filepath.Join(root, "global"); dirExists(dir) {
		out = append(out, managedScopeDir{scope: ScopeGlobal, projectID: 0, dir: dir})
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "p") {
			continue
		}
		pid, ok := parseProjectDirName(e.Name())
		if !ok {
			continue
		}
		out = append(out, managedScopeDir{
			scope: ScopeProject, projectID: pid, dir: filepath.Join(root, e.Name()),
		})
	}
	return out
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// parseProjectDirName turns "p12" into 12.
func parseProjectDirName(name string) (int64, bool) {
	if len(name) < 2 || name[0] != 'p' {
		return 0, false
	}
	var pid int64
	for _, r := range name[1:] {
		if r < '0' || r > '9' {
			return 0, false
		}
		pid = pid*10 + int64(r-'0')
	}
	return pid, true
}
