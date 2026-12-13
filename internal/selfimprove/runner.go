package selfimprove

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/skill"
	"clawbench/internal/summarize"
)

// runSummarizer resolves the model for the nightly pass.
//
// Priority: the feature's own provider/model when set, otherwise the shared
// AI-summary model. The shared one is the natural "cheap model" on this install
// and needs no second credential; a user who wants a different one binds it in
// the self-improve settings.
// summarizerFactory is a package var so tests can inject a deterministic fake.
// Production always uses runSummarizer.
var summarizerFactory = runSummarizer

func runSummarizer() (summarize.Summarizer, string) {
	cfg := model.ConfigInstance.SelfImprove
	asc := model.ConfigInstance.AISummary
	if cfg.ProviderID != nil {
		asc = model.AISummaryConfig{ProviderID: cfg.ProviderID, Model: cfg.Model}
	} else if strings.TrimSpace(cfg.Model) != "" {
		asc.Model = cfg.Model
	}
	s := summarize.NewAISummarizer(asc)
	if s == nil {
		return nil, ""
	}
	return s, asc.SummaryModel()
}

// AnalyzeProject turns the project's drafts into intent suggestions.
//
// It writes ONLY suggestion records; no skill file is touched here. That is the
// write gate: the user reviews the intent first.
func AnalyzeProject(ctx context.Context, projectID int64) (int, error) {
	cfg := model.ConfigInstance.SelfImprove
	s, modelName := summarizerFactory()
	if s == nil {
		return 0, errors.New("没有可用的模型：请先在设置里绑定共享摘要模型，或为自我提升单独指定模型")
	}
	if modelName == "" {
		modelName = cfg.Model
	}

	last, _ := LoadRunState()
	since := time.Now().AddDate(0, 0, -7)
	if last.At != nil {
		since = last.At.Add(-time.Hour)
	}
	drafts, err := ReadDrafts(projectID, since)
	if err != nil {
		return 0, err
	}
	if len(drafts) < cfg.MinDrafts {
		return 0, nil
	}

	skills, err := ListManagedSkills(projectID)
	if err != nil {
		return 0, err
	}
	if len(skills) == 0 && !cfg.AllowCreateSkill {
		return 0, errors.New("还没有托管技能；请先允许新建，或在技能目录里放一个技能")
	}

	var otherSkills []skill.Skill
	if !cfg.InjectManagedOnly {
		// With the switch off, the model also sees what OTHER skills exist. It
		// still cannot edit them; the list only stops it from re-proposing a
		// rule that already lives in a skill the loop does not own.
		managedNames := make(map[string]bool, len(skills))
		for _, s := range skills {
			managedNames[s.Name] = true
		}
		for _, s := range skill.Global().All() {
			if !managedNames[s.Name] {
				otherSkills = append(otherSkills, s)
			}
		}
	}
	contextBlock := buildAnalysisContext(drafts, skills, otherSkills)
	// Bound the payload. A configured cap is authoritative; 0 derives a safe
	// ceiling from the design's 600k-token limit (~4 runes/token for Chinese).
	// Without any bound, a month of drafts would be sent whole and the provider
	// would reject it after paying for the upload.
	limitRunes := cfg.MaxInputTokens * 4
	if limitRunes <= 0 {
		limitRunes = 600_000 * 4
	}
	if len([]rune(contextBlock)) > limitRunes {
		contextBlock = string([]rune(contextBlock)[:limitRunes])
	}
	raw, err := summarize.AskAboutContext(ctx, s, analysisSystemPrompt, contextBlock, analysisQuestion, 4096)
	if err != nil {
		return 0, fmt.Errorf("模型调用失败: %w", err)
	}
	proposed, err := parseProposals(raw)
	if err != nil {
		return 0, err
	}

	existing, _ := ListSuggestions(projectID, "")
	seen := make(map[string]bool, len(existing))
	for _, e := range existing {
		seen[dedupeKey(e.Skill, e.Section, e.Desired)] = true
	}

	created := 0
	for _, p := range proposed {
		if created >= cfg.MaxSkillWrites {
			break
		}
		sg, ok := normalizeProposal(p, projectID, skills, cfg)
		if !ok {
			continue
		}
		key := dedupeKey(sg.Skill, sg.Section, sg.Desired)
		if seen[key] {
			continue
		}
		seen[key] = true
		sg.ID = NewID(time.Now())
		sg.Status = StatusPending
		sg.CreatedAt = time.Now()
		if err := SaveSuggestion(sg); err != nil {
			return created, err
		}
		created++
	}

	// Rejected records are a memory of "do not propose this again"; keep the
	// list bounded by count, not age (design 6.7).
	_ = PruneRejected(cfg.RejectedKeep)

	slog.Info("self-improve: analysis finished",
		slog.Int64("project", projectID),
		slog.String("model", modelName),
		slog.Int("drafts", len(drafts)),
		slog.Int("proposed", len(proposed)),
		slog.Int("created", created))
	return created, nil
}

type proposal struct {
	Skill      string `json:"skill"`
	Scope      string `json:"scope"`
	Section    string `json:"section"`
	Problem    string `json:"problem"`
	Desired    string `json:"desired"`
	Evidence   string `json:"evidence"`
	Confidence string `json:"confidence"`
	NewSkill   *struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"newSkill"`
}

func parseProposals(raw string) ([]proposal, error) {
	text := strings.TrimSpace(raw)
	// Models sometimes wrap JSON in a fence despite being told not to.
	if i := strings.Index(text, "{"); i >= 0 {
		if j := strings.LastIndex(text, "}"); j > i {
			text = text[i : j+1]
		}
	}
	var envelope struct {
		Suggestions []proposal `json:"suggestions"`
	}
	if err := json.Unmarshal([]byte(text), &envelope); err != nil {
		return nil, fmt.Errorf("模型返回的不是约定的 JSON: %w", err)
	}
	return envelope.Suggestions, nil
}

// normalizeProposal enforces the writing rules that keep suggestions usable:
// non-empty fields, bounded length, evidence required, and project scope by
// default (design 8.5: upgrading to global is a user decision).
func normalizeProposal(p proposal, projectID int64, skills []ManagedSkill, cfg model.SelfImproveConfig) (Suggestion, bool) {
	skillName := strings.TrimSpace(p.Skill)
	if p.NewSkill != nil {
		skillName = strings.TrimSpace(p.NewSkill.Name)
	}
	if !managedSkillNameRE.MatchString(skillName) {
		return Suggestion{}, false
	}
	if p.NewSkill == nil {
		found := false
		for _, s := range skills {
			if s.Name == skillName {
				found = true
				break
			}
		}
		if !found {
			return Suggestion{}, false
		}
	} else if !cfg.AllowCreateSkill {
		return Suggestion{}, false
	}

	section := strings.TrimSpace(p.Section)
	problem := strings.TrimSpace(p.Problem)
	desired := strings.TrimSpace(p.Desired)
	evidence := strings.TrimSpace(p.Evidence)
	if section == "" || problem == "" || desired == "" || evidence == "" {
		return Suggestion{}, false
	}
	// A guess without a pointer to a turn is exactly what must never become a
	// rule. The prompt asks for evidence; this is the enforcement.
	confidence := Confidence(strings.TrimSpace(p.Confidence))
	if confidence != ConfidenceFact && confidence != ConfidenceGuess {
		confidence = ConfidenceGuess
	}
	scope := ScopeProject
	if p.Scope == string(ScopeGlobal) && cfg.AllowCrossProject && cfg.AllowPromoteGlobal {
		scope = ScopeGlobal
	}
	newSkillDescription := ""
	if p.NewSkill != nil {
		newSkillDescription = truncateRunes(strings.TrimSpace(p.NewSkill.Description), 200)
		if newSkillDescription == "" {
			newSkillDescription = truncateRunes(section, 200)
		}
	}
	return Suggestion{
		ProjectID:           projectID,
		Scope:               scope,
		Skill:               skillName,
		Section:             truncateRunes(section, 80),
		Problem:             truncateRunes(problem, 500),
		Desired:             truncateRunes(desired, 1000),
		Evidence:            truncateRunes(evidence, 500),
		Confidence:          confidence,
		NewSkill:            p.NewSkill != nil,
		NewSkillDescription: newSkillDescription,
	}, true
}

func dedupeKey(skill, section, desired string) string {
	norm := func(s string) string {
		return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
	}
	return norm(skill) + "\x00" + norm(section) + "\x00" + norm(desired)
}

func buildAnalysisContext(drafts []Draft, skills []ManagedSkill, otherSkills []skill.Skill) string {
	var b strings.Builder
	b.WriteString("## 托管技能（只能改这些）\n\n")
	readNames := make([]string, 0, len(skills))
	for _, s := range skills {
		_, content, err := ReadManagedSkill(s.Scope, s.ProjectID, s.Name)
		if err != nil {
			continue
		}
		b.WriteString("### ")
		b.WriteString(s.Name)
		b.WriteString("（")
		if s.Scope == ScopeGlobal {
			b.WriteString("全局")
		} else {
			b.WriteString("本项目")
		}
		b.WriteString("）\n简介：")
		b.WriteString(s.Description)
		b.WriteString("\n\n```markdown\n")
		b.WriteString(truncateRunes(content, 6000))
		b.WriteString("\n```\n\n")
		readNames = append(readNames, s.Name)
	}
	if model.ConfigInstance.SelfImprove.LogReads && len(readNames) > 0 {
		slog.Info("self-improve: read managed skills", slog.Any("skills", readNames))
	}
	if len(otherSkills) > 0 {
		b.WriteString("## 其它已安装技能（只读，不能改；不要重复它们已有的规则）\n\n")
		for _, s := range otherSkills {
			b.WriteString("- ")
			b.WriteString(s.Name)
			b.WriteString("：")
			b.WriteString(truncateRunes(s.Description, 120))
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("## 最近的对话笔记\n\n")
	for _, d := range drafts {
		b.WriteString("[")
		b.WriteString(d.At.Local().Format("01-02 15:04"))
		b.WriteString("] 会话 ")
		b.WriteString(d.SessionID)
		if d.Outcome != "" {
			b.WriteString(" · 结果 ")
			b.WriteString(d.Outcome)
		}
		b.WriteString("\n用户：")
		b.WriteString(d.User)
		if d.Assistant != "" {
			b.WriteString("\n助手：")
			b.WriteString(truncateRunes(d.Assistant, 1200))
		}
		if len(d.Tools) > 0 {
			b.WriteString("\n工具：")
			b.WriteString(strings.Join(d.Tools, ", "))
		}
		b.WriteString("\n\n")
	}
	return b.String()
}

// draftProjectIDs lists projects that have at least one draft file.
func draftProjectIDs() []int64 {
	root := Root()
	if root == "" {
		return nil
	}
	entries, err := os.ReadDir(filepath.Join(root, "drafts"))
	if err != nil {
		return nil
	}
	var out []int64
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "p") {
			continue
		}
		id, err := strconv.ParseInt(strings.TrimPrefix(e.Name(), "p"), 10, 64)
		if err == nil && id > 0 {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

const analysisSystemPrompt = `你是技能库的维护者。你的工作不是写总结，而是判断：这批对话笔记里，有没有哪一条值得变成某个技能里的一句规则。

只输出 JSON，不要解释，不要 Markdown 代码块。格式：
{"suggestions":[{"skill":"技能目录名","scope":"project","section":"哪一块","problem":"现在缺什么或错在哪","desired":"该补上的一句规则","evidence":"依据：哪天的哪轮对话、说了什么","confidence":"fact"}]}

写建议的规矩：
1. 首选改进已有技能。只有确实没有同类技能时，才用 "newSkill":{"name":"...","description":"..."} 新建；名字必须是一类事（如 "frontend-conventions"），不能是今天这个 bug。
2. section 写清是哪一块（构建/测试/发布/沟通方式…）。
3. problem 写清现在缺什么或哪句说反了，不要写 "需要完善"。
4. desired 必须是一句能直接当规则用的话，动词开头。
5. evidence 必须能指到具体的一轮对话或用户原话。指不到就不要提。
6. 区分事实和推断：确实发生过的写 "fact"；只是你觉得大概如此、没有直接证据的写 "guess"，并且 evidence 里说明依据薄弱。
7. 绝不要记录：对工具的负面结论（"某工具不能用"）、环境问题（没装命令/没配密钥）、重试就好了的一次性错误、没跑通却被包装成流程的东西、PR/issue 号与日期。
8. 同一个教训只提一条。技能里已经写过的，不要重复提。
9. 宁可少提，不要凑数。一晚一条真的，胜过十条掺水的；没有值得记的就返回 {"suggestions":[]}。

关于项目级还是全局：
- 说这个代码库的事（用 pnpm、测试怎么跑、目录结构）→ project。
- 说这个人本人的偏好（别堆术语、先给结论、回答别太长）→ global。
- 拿不准的一律 project：错放全局会污染所有项目，代价大得多。
- 只有 allow_cross_project 打开时才允许 global，否则一律 project。`

const analysisQuestion = `请根据上面的托管技能和对话笔记，给出建议。记住：只输出 JSON。`
