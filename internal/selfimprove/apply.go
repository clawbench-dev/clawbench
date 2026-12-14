package selfimprove

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/skill"
	"clawbench/internal/summarize"
)

// ApplyFailure is one suggestion that could not be written. The caller keeps
// the record in "agreed" with this error so the user can see what happened and
// retry — a failed write is never silently dropped.
type ApplyFailure struct {
	ID    string `json:"id"`
	Error string `json:"error"`
}

// ApplyAgreed writes every accepted suggestion for projectID, one at a time.
//
// Serial is not a limitation to remove later: two suggestions editing the same
// file concurrently would each read the pre-edit content and the second would
// overwrite the first. One at a time also means the second write sees the
// first's result, which is why a batch can be applied without conflicts.
func ApplyAgreed(ctx context.Context, projectID int64) (int, []ApplyFailure) {
	defaultManager.applyMu.Lock()
	defer defaultManager.applyMu.Unlock()
	// Memory writes hold memoryMu for the whole batch so the scope snapshot
	// inside UpsertMemory sees no half-applied sibling from another goroutine.
	memoryMu.Lock()
	defer memoryMu.Unlock()

	agreed, err := ListSuggestions(projectID, StatusAgreed)
	if err != nil {
		return 0, []ApplyFailure{{ID: "", Error: err.Error()}}
	}
	var s summarize.Summarizer
	if needsModel(agreed) {
		var modelName string
		s, modelName = summarizerFactory()
		_ = modelName
	}

	applied := 0
	var failed []ApplyFailure
	for _, sg := range agreed {
		if sg.Type == SuggestionMemory {
			// Memory entries are files under memory/, not skill text: no model,
			// no anchor. A memory apply is a store write plus a snapshot.
			if err := applyMemory(sg); err != nil {
				sg.Status = StatusAgreed
				sg.Error = err.Error()
				_ = SaveSuggestion(sg)
				failed = append(failed, ApplyFailure{ID: sg.ID, Error: err.Error()})
				continue
			}
			applied++
			continue
		}
		sg.Status = StatusWriting
		sg.Error = ""
		if err := SaveSuggestion(sg); err != nil {
			failed = append(failed, ApplyFailure{ID: sg.ID, Error: err.Error()})
			continue
		}
		if err := applyOne(ctx, sg, s); err != nil {
			sg.Status = StatusAgreed
			sg.Error = err.Error()
			_ = SaveSuggestion(sg)
			failed = append(failed, ApplyFailure{ID: sg.ID, Error: err.Error()})
			continue
		}
		applied++
	}
	return applied, failed
}

// needsModel reports whether any suggestion requires the writer model. Creating
// a brand-new skill is mechanical (frontmatter + one rule), so it does not.
func needsModel(list []Suggestion) bool {
	for _, s := range list {
		if s.Type == SuggestionMemory {
			continue
		}
		if !s.NewSkill {
			return true
		}
	}
	return false
}

// applyMemory writes one memory suggestion (design 9.3). Caller holds memoryMu.
//
//   - add: a new subject; a subject that already became live is treated as a
//     confirmation instead of a second entry.
//   - revise: same subject, new content; the preset rule replaces the old
//     entry (the old content is already in the scope snapshot).
//   - merge: fold the listed entries into MemoryKeep.
//   - promote: write the entry into the global scope (design 8.7).
func applyMemory(sg Suggestion) error {
	now := time.Now()
	if sg.Memory == nil {
		return errors.New("记忆建议缺少内容")
	}
	scope := sg.Scope
	projectID := scopeOf(scope, sg.ProjectID)
	if sg.MemorySource == nil {
		return errors.New("记忆建议缺少来源")
	}
	src := *sg.MemorySource

	switch sg.Action {
	case SuggestionAction(memMerge):
		if sg.MemoryKeep == "" || len(sg.MemoryDrop) == 0 {
			return errors.New("合并建议缺少保留条目")
		}
		if err := mergeMemoryLocked(scope, projectID, sg.MemoryKeep, sg.MemoryDrop, now); err != nil {
			return err
		}
	case SuggestionAction(memRevise), SuggestionAction(memPromote), SuggestionAction(memAdd), "":
		entry := MemoryEntry{
			Scope:      scope,
			ProjectID:  projectID,
			Kind:       sg.Memory.Kind,
			Subject:    sg.Memory.Subject,
			Content:    sg.Memory.Content,
			Confidence: sg.Confidence,
			Sources:    []MemorySource{src},
		}
		if entry.Confidence == "" {
			entry.Confidence = ConfidenceFact
		}
		if _, _, err := upsertMemoryLocked(entry, now); err != nil {
			return err
		}
	default:
		return fmt.Errorf("未知的记忆动作 %q", sg.Action)
	}

	sg.Status = StatusApplied
	applied := now
	sg.AppliedAt = &applied
	sg.Error = ""
	return SaveSuggestion(sg)
}

func applyOne(ctx context.Context, sg Suggestion, s summarize.Summarizer) error {
	cfg := model.ConfigInstance.SelfImprove

	// Re-read the target RIGHT NOW. The suggestion may be days old and the file
	// may have been edited by hand since; writing from memory would silently
	// clobber that.
	path, current, err := ReadManagedSkill(sg.Scope, sg.ProjectID, sg.Skill)
	if err != nil && !sg.NewSkill {
		return fmt.Errorf("读不到目标技能：%w", err)
	}

	path, next, err := produceSkillContent(ctx, s, cfg, sg, path, current)
	if err != nil {
		return err
	}

	// First write ever: keep the pre-edit state so the user can go back past
	// the first automatic change.
	if versions, _ := ListVersions(sg.Scope, sg.ProjectID, sg.Skill); len(versions) == 0 {
		if _, snapErr := Snapshot(sg.Scope, sg.ProjectID, sg.Skill, current, "最初创建", "initial", ""); snapErr != nil {
			return snapErr
		}
	}
	if werr := writeFileAtomic(path, []byte(next)); werr != nil {
		return werr
	}
	summary := truncateRunes(strings.TrimSpace(sg.Desired), 60)
	v, err := Snapshot(sg.Scope, sg.ProjectID, sg.Skill, next, summary, "apply", sg.ID)
	if err != nil {
		return err
	}
	_ = PruneHistory(sg.Scope, sg.ProjectID, sg.Skill, cfg.HistoryKeepVersions, cfg.HistoryKeepDays)

	sg.Status = StatusApplied
	now := time.Now()
	sg.AppliedAt = &now
	sg.VersionID = v.ID
	sg.Error = ""
	if err := SaveSuggestion(sg); err != nil {
		return err
	}
	// A just-written rule must be visible to the next turn without a manual
	// rescan.
	skill.Global().Invalidate()
	return nil
}

// produceSkillContent computes the file's next content: a brand-new skill is
// mechanical, an edit asks the writer model for one anchored operation.
func produceSkillContent(ctx context.Context, s summarize.Summarizer, cfg model.SelfImproveConfig, sg Suggestion, path, current string) (string, string, error) {
	if !sg.NewSkill {
		if s == nil {
			return path, "", errors.New("没有可用的模型")
		}
		op, err := requestEdit(ctx, s, cfg, current, sg)
		if err != nil {
			return path, "", err
		}
		if strings.TrimSpace(op.Content) == "" {
			return path, "", errors.New("模型认为技能里已经有这条规则，未做改动；请确认后取消采纳")
		}
		next, err := ApplyEditOp(current, op)
		if err != nil {
			return path, "", fmt.Errorf("无法安全地落到文件：%w", err)
		}
		return path, next, nil
	}
	if !cfg.AllowCreateSkill {
		return path, "", errors.New("当前设置不允许新建技能")
	}
	body := "## " + sg.Section + "\n\n- " + sg.Desired
	if _, err := CreateManagedSkill(sg.Scope, sg.ProjectID, sg.Skill, sg.NewSkillDescription, body); err != nil {
		return path, "", err
	}
	newPath, next, err := ReadManagedSkill(sg.Scope, sg.ProjectID, sg.Skill)
	if err != nil {
		return path, "", err
	}
	return newPath, next, nil
}

func requestEdit(ctx context.Context, s summarize.Summarizer, cfg model.SelfImproveConfig, current string, sg Suggestion) (EditOp, error) {
	intent := fmt.Sprintf(
		"技能：%s\n哪一块：%s\n现在的问题：%s\n该变成什么样：%s\n",
		sg.Skill, sg.Section, sg.Problem, sg.Desired)
	raw, err := summarize.AskAboutContext(ctx, s, writerSystemPromptOf(cfg), "当前 SKILL.md 全文：\n\n```markdown\n"+current+"\n```", intent, 2048)
	if err != nil {
		return EditOp{}, fmt.Errorf("模型调用失败：%w", err)
	}
	text := strings.TrimSpace(raw)
	if i := strings.Index(text, "{"); i >= 0 {
		if j := strings.LastIndex(text, "}"); j > i {
			text = text[i : j+1]
		}
	}
	var op EditOp
	if err := json.Unmarshal([]byte(text), &op); err != nil {
		return EditOp{}, fmt.Errorf("模型返回的不是约定的编辑指令：%w", err)
	}
	return op, nil
}

const writerSystemPrompt = `你在编辑一个 SKILL.md。用户给你当前全文和一条修改意图，你要给出一个最小改动操作。

只输出 JSON，不要解释，不要 Markdown 代码块：
{"action":"insert_after","anchor":"从当前文件逐字复制的连续几行","content":"要插入的文本"}

action 只能是：
- "insert_after"：把 content 插到 anchor 后面（首选）
- "replace"：用 content 替换 anchor
- "append"：把 content 加到文件末尾

硬性规则：
1. anchor 必须逐字出现在当前文件中，并且只出现一次。不要改写 anchor，不要用行号。
2. 优先 insert_after，把新规则插到对应章节下面；不要重写整个文件。
3. content 只包含新增或替换的那一小段，不要重复 anchor。
4. 不要动与这条意图无关的任何内容。
5. 如果技能里已经用别的话表达过这条规则，返回 {"action":"append","content":""}，表示无需改动。
6. content 用中文，动词开头，一条规则一行。`

// writerSystemPromptOf returns the skill-writing brief, honoring the user's
// override (SelfImproveConfig.WritePrompt) when one is set.
//
// This is a SEPARATE field from the analysis brief (AnalyzePrompt): the two do
// different jobs and have different contracts, so they are edited separately.
// The built-in writer brief is included after the custom text rather than
// dropped: the edit OP contract (the JSON shape and the "anchor must appear
// verbatim" rule) is what makes the result parseable and safe to apply.
// Overriding the reasoning should not be able to break the apply step.
func writerSystemPromptOf(cfg model.SelfImproveConfig) string {
	if custom := strings.TrimSpace(cfg.WritePrompt); custom != "" {
		return custom + "\n\n" + writerSystemPrompt
	}
	return writerSystemPrompt
}
