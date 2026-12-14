package selfimprove

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/projectdoc"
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

// SessionResult is what one session produced.
type SessionResult struct {
	Skills int
	// Memory counts memory findings (new + revised). Confirmations are metadata
	// only and are counted in Confirmed.
	Memory int
	// Confirmed counts entries whose metadata was bumped this run.
	Confirmed int
	// Dropped is how many validated findings the per-session budget cut.
	Dropped int
	// Messages is how much there was to read. 0 means the session held nothing
	// but tool noise: the model was never called and this is not an answer
	// about the conversation, so the on-demand path must not report "nothing
	// to learn" for it.
	Messages int
}

// AnalyzeSession reads one archived (or soft-deleted) session and turns it into
// intent suggestions: skills ("how to do it") and memories ("what is true") in
// ONE model call.
//
// It writes ONLY records into the review queue. No skill file and no memory is
// touched here: that is the write gate, the user reviews the intent first.
func AnalyzeSession(ctx context.Context, src SessionSource, session SourceSession) (SessionResult, error) {
	cfg := model.ConfigInstance.SelfImprove
	if !cfg.Enabled {
		return SessionResult{}, fmt.Errorf("%w：夜间不会自动整理，手动补跑也不读会话", ErrDisabled)
	}
	s, modelName := summarizerFactory()
	if s == nil {
		return SessionResult{}, errNoModel
	}
	if modelName == "" {
		modelName = cfg.Model
	}

	msgs, err := src.ReadMessages(session.ID)
	if err != nil {
		// Wrapped with a sentinel: "could not read" and "there was nothing to
		// read" lead to different answers, and only the caller can tell them
		// apart (see ErrReadSession).
		return SessionResult{}, fmt.Errorf("%w: %w", ErrReadSession, err)
	}
	transcript := truncateSessionMessages(msgs)
	if len(transcript) == 0 {
		return SessionResult{}, nil
	}
	res := SessionResult{Messages: len(transcript)}
	skills, err := ListManagedSkills(session.ProjectID)
	if err != nil {
		return res, err
	}
	existingMem := allVisibleMemory(session.ProjectID)
	projectDoc := projectContextFor(cfg, session.ProjectID)
	contextBlock := buildSessionContext(transcript, skills, otherSkillsOf(cfg, skills), existingMem, projectDoc)

	// max_input_tokens caps ONE session (design 14). 0 derives a safe ceiling
	// from the design's ~4 runes/token estimate for Chinese.
	limitRunes := cfg.MaxInputTokens * 4
	if limitRunes <= 0 {
		limitRunes = 30_000
	}
	if n := len([]rune(contextBlock)); n > limitRunes {
		contextBlock = string([]rune(contextBlock)[:limitRunes])
	}
	raw, err := summarize.AskAboutContext(ctx, s, sessionSystemPrompt(cfg), contextBlock, sessionQuestion, 4096)
	if err != nil {
		return res, fmt.Errorf("模型调用失败: %w", err)
	}
	items, err := parseItems(raw)
	if err != nil {
		return res, err
	}

	q := &queueWriter{
		session:    session,
		skills:     skills,
		existing:   existingMem,
		cfg:        cfg,
		seenSkill:  existingSkillKeys(session.ProjectID),
		seenMemory: queuedMemorySubjects(session.ProjectID),
	}
	// `write` fills in the counts; the fields assigned here are the ones it
	// owns (the Messages already set above must survive).
	wrote, err := q.write(items)
	res.Skills = wrote.Skills
	res.Memory = wrote.Memory
	res.Confirmed = wrote.Confirmed
	res.Dropped = wrote.Dropped
	if err != nil {
		return res, err
	}

	// Rejected records are a memory of "do not propose this again"; keep the
	// list bounded by count, not age (design 6.7).
	_ = PruneRejected(cfg.RejectedKeep)

	slog.Info("self-improve: session analyzed",
		slog.String("session", session.ID),
		slog.Int64("project", session.ProjectID),
		slog.String("model", modelName),
		slog.Int("messages", len(msgs)),
		slog.Int("proposed", len(items)),
		slog.Int("created", res.Skills+res.Memory),
		slog.Int("memory", res.Memory),
		slog.Int("skills", res.Skills),
		slog.Int("confirmed", res.Confirmed),
		slog.Int("dropped", res.Dropped))
	return res, nil
}

// otherSkillsOf lists skills the loop cannot edit but must not re-propose rules
// from. Empty when inject_managed_only is on.
func mustListGlobalMemory() []MemoryEntry {
	g, _ := ListMemory(ScopeGlobal, 0)
	return g
}

func mustListProjectMemory(projectID int64) []MemoryEntry {
	p, _ := ListMemory(ScopeProject, projectID)
	return p
}

// existingSkillKeys is every skill rule already on file for the project, in any
// status: a rule that was proposed, rejected or applied is not proposed again.
func existingSkillKeys(projectID int64) map[string]bool {
	existing, _ := ListSuggestions(projectID, "")
	out := make(map[string]bool, len(existing))
	for _, e := range existing {
		if e.Type == SuggestionMemory {
			continue
		}
		out[dedupeKey(e.Skill, e.Section, e.Desired)] = true
	}
	return out
}

func otherSkillsOf(cfg model.SelfImproveConfig, skills []ManagedSkill) []skill.Skill {
	if cfg.InjectManagedOnly {
		return nil
	}
	managedNames := make(map[string]bool, len(skills))
	for _, s := range skills {
		managedNames[s.Name] = true
	}
	var out []skill.Skill
	for _, s := range skill.Global().All() {
		if !managedNames[s.Name] {
			out = append(out, s)
		}
	}
	return out
}

func allVisibleMemory(projectID int64) []MemoryEntry {
	out := mustListGlobalMemory()
	return append(out, mustListProjectMemory(projectID)...)
}

func queuedMemorySubjects(projectID int64) map[string]bool {
	seen := map[string]bool{}
	list, _ := ListSuggestions(projectID, "")
	for _, e := range list {
		if e.Type == SuggestionMemory && e.Memory != nil {
			seen[subjectKey(e.Memory.Subject)] = true
		}
	}
	return seen
}

// queueWriter turns parsed items into queue records. It carries the per-session
// dedupe state and the budget so the loop body stays flat.
type queueWriter struct {
	session    SourceSession
	skills     []ManagedSkill
	existing   []MemoryEntry
	cfg        model.SelfImproveConfig
	seenSkill  map[string]bool
	seenMemory map[string]bool
	// confirms counts metadata-only confirmations (they never consume the
	// budget, and they are reported separately from queued findings).
	confirms int
}

// write turns candidates into queue records.
//
// The per-session budget (MaxSkillWrites, SHARED by memories and skills —
// design 6.5) is applied AFTER every candidate has been processed, never by
// stopping early: a confirmation still has to bump metadata, and a cut-off
// candidate must be visible (res.Dropped + a log line), not silently vanish.
func (q *queueWriter) write(items []item) (SessionResult, error) {
	var res SessionResult
	var pending []Suggestion
	for _, it := range items {
		var sg Suggestion
		var queued bool
		switch it.Type {
		case "skill":
			sg, queued = q.stageSkill(it)
		case "memory":
			sg, queued = q.stageMemory(it)
		}
		if queued {
			pending = append(pending, sg)
		}
	}

	budget := q.cfg.MaxSkillWrites
	if budget <= 0 {
		budget = 5
	}
	keep := pending
	if len(keep) > budget {
		res.Dropped = len(keep) - budget
		keep = keep[:budget]
		slog.Info("self-improve: session findings truncated to budget",
			slog.String("session", q.session.ID),
			slog.Int("proposed", len(pending)),
			slog.Int("dropped", res.Dropped),
			slog.Int("budget", budget))
	}
	for _, sg := range keep {
		if err := SaveSuggestion(sg); err != nil {
			return res, err
		}
		if sg.Type == SuggestionMemory {
			res.Memory++
		} else {
			res.Skills++
		}
	}
	res.Confirmed = q.confirms
	return res, nil
}

// stageSkill validates and dedupes one skill candidate. It returns queued=false
// when the candidate is not usable; the caller only keeps queue-ready records.
func (q *queueWriter) stageSkill(it item) (Suggestion, bool) {
	sg, ok := normalizeProposal(it.proposal(), q.session.ProjectID, q.skills, nil)
	if !ok {
		return Suggestion{}, false
	}
	key := dedupeKey(sg.Skill, sg.Section, sg.Desired)
	if q.seenSkill[key] {
		return Suggestion{}, false
	}
	q.seenSkill[key] = true
	sg.ID = NewID(time.Now())
	sg.Type = SuggestionSkill
	sg.Status = StatusPending
	sg.CreatedAt = time.Now()
	return sg, true
}

// stageMemory validates one memory candidate. A confirmation is recorded
// immediately (metadata only, never affects the budget or res.Memory); a new or
// revised memory is returned ready to queue.
func (q *queueWriter) stageMemory(it item) (Suggestion, bool) {
	sg, ok := normalizeMemoryItem(it, q.session, q.existing, q.cfg)
	if !ok {
		return Suggestion{}, false
	}
	key := subjectKey(sg.Memory.Subject)
	if q.seenMemory[key] {
		return Suggestion{}, false
	}
	q.seenMemory[key] = true
	if sg.Action == SuggestionAction(memConfirm) {
		if err := ConfirmMemory(sg.Scope, scopeOf(sg.Scope, q.session.ProjectID), sg.MemoryID, *sg.MemorySource, time.Now()); err != nil {
			slog.Warn("self-improve: confirm memory failed", slog.String("err", err.Error()))
		}
		q.confirms++
		return Suggestion{}, false
	}
	sg.ID = NewID(time.Now())
	sg.Type = SuggestionMemory
	sg.Status = StatusPending
	sg.CreatedAt = time.Now()
	return sg, true
}

// validateMemoryFields enforces the memory half of design 6.5/7.9: required
// fields, the 80-rune sentence cap, a real confidence value, "a guess alone is
// not a finding", and server-side redaction of secrets.
func validateMemoryFields(it item, sessionID string) (subject, content string, confidence Confidence, ok bool) {
	subject = strings.TrimSpace(it.Subject)
	content = strings.TrimSpace(it.Content)
	evidence := strings.TrimSpace(it.Evidence)
	quote := strings.TrimSpace(it.Quote)
	if subject == "" || content == "" || evidence == "" {
		return "", "", "", false
	}
	// The quote is the actual words from the message, not a paraphrase: it is
	// what lets a reviewer check the record without reopening the session
	// (design 7.5 "必须带来源：会话 + 消息 + 原话"). Missing quote = same verdict
	// as missing evidence.
	if quote == "" {
		slog.Info("self-improve: memory candidate dropped (no quote)",
			slog.String("session", sessionID), slog.String("subject", subject))
		return "", "", "", false
	}
	if len([]rune(content)) > 80 {
		content = truncateRunes(content, 80)
	}
	confidence = Confidence(strings.TrimSpace(it.Confidence))
	if confidence != ConfidenceFact && confidence != ConfidenceGuess {
		confidence = ConfidenceGuess
	}
	// A guess with no message pointer is "看着合理但站不住". Either it names the
	// message it came from, or it is dropped.
	if confidence == ConfidenceGuess && it.MessageID <= 0 {
		return "", "", "", false
	}
	// Server-side redaction runs regardless of what the model claimed.
	if pat, hit := RedactMemoryText(subject + "\n" + content + "\n" + evidence + "\n" + quote); hit {
		LogDiscardedMemory(sessionID, pat)
		return "", "", "", false
	}
	return subject, content, confidence, true
}

// proposal is the skill half of one item, shaped for normalizeProposal.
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

// item is one entry of the model's {"items":[...]} reply. Skills and memories
// share the envelope; unused fields stay empty.
type item struct {
	Type       string `json:"type"`
	Action     string `json:"action"`
	Skill      string `json:"skill"`
	Scope      string `json:"scope"`
	Section    string `json:"section"`
	Problem    string `json:"problem"`
	Desired    string `json:"desired"`
	Subject    string `json:"subject"`
	Kind       string `json:"kind"`
	Content    string `json:"content"`
	Evidence   string `json:"evidence"`
	Quote      string `json:"quote"`
	MessageID  int64  `json:"message_id"`
	Confidence string `json:"confidence"`
}

func (it item) proposal() proposal {
	return proposal{
		Skill:      it.Skill,
		Scope:      it.Scope,
		Section:    it.Section,
		Problem:    it.Problem,
		Desired:    it.Desired,
		Evidence:   it.Evidence,
		Confidence: it.Confidence,
	}
}

func parseItems(raw string) ([]item, error) {
	text := strings.TrimSpace(raw)
	// Models sometimes wrap JSON in a fence despite being told not to.
	if i := strings.Index(text, "{"); i >= 0 {
		if j := strings.LastIndex(text, "}"); j > i {
			text = text[i : j+1]
		}
	}
	var envelope struct {
		Items []item `json:"items"`
	}
	if err := json.Unmarshal([]byte(text), &envelope); err != nil {
		return nil, fmt.Errorf("模型返回的不是约定的 JSON: %w", err)
	}
	return envelope.Items, nil
}

// normalizeMemoryItem validates one memory candidate (design 6.5, 6.6, 7.9)
// and decides what applying it will do.
//
// Returns ok=false for anything that must not reach the queue: empty fields, a
// guess without a pointer, sensitive content, or a missing quote.
func normalizeMemoryItem(it item, session SourceSession, existing []MemoryEntry, cfg model.SelfImproveConfig) (Suggestion, bool) {
	subject, content, confidence, ok := validateMemoryFields(it, session.ID)
	if !ok {
		return Suggestion{}, false
	}
	evidence := strings.TrimSpace(it.Evidence)
	scope := ScopeProject
	if it.Scope == string(ScopeGlobal) && cfg.AllowCrossProject && cfg.AllowPromoteGlobal {
		scope = ScopeGlobal
	}
	candidate := candidateMemory{
		Scope:      string(scope),
		Kind:       it.Kind,
		Subject:    subject,
		Content:    content,
		Evidence:   evidence,
		Quote:      it.Quote,
		Confidence: string(confidence),
	}
	// Compare against the entries of the candidate's own scope.
	var sameScope []MemoryEntry
	for _, e := range existing {
		if e.Scope == scope {
			sameScope = append(sameScope, e)
		}
	}
	decision := DecideMemory(candidate, sameScope)

	src := &MemorySource{
		SessionID: session.ID,
		MessageID: it.MessageID,
		Quote:     truncateRunes(strings.TrimSpace(it.Quote), 200),
		At:        time.Now(),
	}
	sg := Suggestion{
		ProjectID:    session.ProjectID,
		Scope:        scope,
		Evidence:     truncateRunes(evidence, 500),
		Confidence:   confidence,
		MemorySource: src,
		Memory: &MemoryProposal{
			Kind:    decision.entry.Kind,
			Subject: decision.entry.Subject,
			Content: decision.entry.Content,
		},
	}
	switch decision.outcome {
	case memConfirm:
		sg.Action = SuggestionAction(memConfirm)
		sg.MemoryID = decision.entry.ID
	case memRevise:
		// decision.entry is the candidate (new content); the stored entry with
		// the old content is Replaces, so the card can show "old → new".
		sg.Action = SuggestionAction(memRevise)
		sg.MemoryID = decision.entry.ID
		old := oldEntryByID(existing, decision.entry.ID)
		sg.Replaces = &old
	case memAdd:
		sg.Action = SuggestionAction(memAdd)
	default:
		return Suggestion{}, false
	}
	return sg, true
}

func oldEntryByID(list []MemoryEntry, id string) MemoryEntry {
	for _, e := range list {
		if e.ID == id {
			return e
		}
	}
	return MemoryEntry{ID: id}
}

// normalizeProposal enforces the writing rules that keep skill suggestions
// usable: non-empty fields, bounded length, evidence required, and project
// scope by default (design 8.5: upgrading to global is a user decision).
// already is every suggestion on file for the project; a desired rule that is
// already queued under any status is not proposed again.
func normalizeProposal(p proposal, projectID int64, skills []ManagedSkill, _ []Suggestion) (Suggestion, bool) {
	cfg := model.ConfigInstance.SelfImprove
	skillName := strings.TrimSpace(p.Skill)
	if p.NewSkill != nil {
		skillName = strings.TrimSpace(p.NewSkill.Name)
	}
	if !skillTargetAllowed(skillName, p.NewSkill != nil, skills, cfg.AllowCreateSkill) {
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
		Type:                SuggestionSkill,
		Action:              "add",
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

// skillTargetAllowed checks the name and the edit permission: an existing
// managed skill is always editable, a new one only with allow_create_skill.
func skillTargetAllowed(name string, isNew bool, skills []ManagedSkill, allowCreate bool) bool {
	if !managedSkillNameRE.MatchString(name) {
		return false
	}
	if isNew {
		return allowCreate
	}
	for _, s := range skills {
		if s.Name == name {
			return true
		}
	}
	return false
}

func buildSessionContext(transcript []string, skills []ManagedSkill, otherSkills []skill.Skill, memory []MemoryEntry, projectDoc []string) string {
	var b strings.Builder
	if len(projectDoc) > 0 {
		// The project's own description file goes FIRST: it is the stable
		// prefix (which lets prompt caching hit) and, more importantly, it is
		// what tells the model what this project IS before it reads a
		// conversation about it. Without it a rule like "产物输出到
		// .clawbench-web/" is indistinguishable from a global preference.
		b.WriteString("## 这个项目是什么（项目自带的说明文件）\n\n")
		b.WriteString(strings.Join(projectDoc, "\n\n"))
		b.WriteString("\n\n")
	}
	if len(memory) > 0 {
		b.WriteString("## 已有的记忆（同作用域同主题视为同一条，新内容会替换旧的）\n\n")
		for _, e := range sortedByInjectOrder(liveOnly(memory)) {
			scope := "本项目"
			if e.Scope == ScopeGlobal {
				scope = "全局"
			}
			b.WriteString("- [")
			b.WriteString(scope)
			b.WriteString("·")
			b.WriteString(kindLabel(e.Kind))
			b.WriteString("] 主题：")
			b.WriteString(e.Subject)
			b.WriteString("；内容：")
			b.WriteString(e.Content)
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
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
	b.WriteString("## 这一段对话\n\n")
	for _, l := range transcript {
		b.WriteString(l)
		b.WriteString("\n")
	}
	return b.String()
}

// projectContextFor returns the project's own description file (AGENTS.md and
// siblings, falling back to README.md) as a one-entry prompt block, or nil when
// there is none or the user switched it off.
//
// The switch (self_improve.project_context, default ON) exists because the file
// is project CONTENT leaving the machine on every review call: helpful for
// accuracy, but a user may not want to ship their AGENTS.md to the provider.
//
// It goes through internal/projectdoc rather than reimplementing the file list:
// the recommendation, the voice-input enhancer and the live-notes background
// already ask the same question, and one reader keeps every feature agreeing on
// which file describes a project (and on the 4 KiB cap).
func projectContextFor(cfg model.SelfImproveConfig, projectID int64) []string {
	if !cfg.ProjectContext {
		return nil
	}
	return projectdoc.Read(projectPathFor(projectID))
}

// sessionSystemPrompt is the analysis brief. The two rules that matter most are
// "memory = what is true, skill = how to do it, when both fit use skill" and
// "evidence must point at a message id".
//
// A non-empty cfg.AnalyzePrompt replaces the built-in text entirely (see
// SelfImproveConfig.AnalyzePrompt): the built-in brief carries the output JSON
// shape and the evidence rules, so a user who wants to change how the model
// reasons must be able to swap it, not only append to it. The scope rule below
// is still appended, because it is derived from the permission switches and the
// model cannot see those; a user brief that already states its own scope rules
// just gets a second, consistent one.
//
// The skill-writing brief is a separate field (WritePrompt) — this function
// never reads it.
func sessionSystemPrompt(cfg model.SelfImproveConfig) string {
	globalAllowed := cfg.AllowCrossProject && cfg.AllowPromoteGlobal
	scopeRule := `关于项目级还是全局：
- 说这个代码库的事（产物目录、测试怎么跑、目录结构）→ project。上面如果有「这个项目是什么」，那就是这个项目的说明文件，可以据此判断。
- 说这个人本人的偏好（别堆术语、先给结论、回答别太长）→ global。
- 拿不准的一律 project：错放全局会污染所有项目，代价大得多。`
	if !globalAllowed {
		scopeRule += "\n- 当前设置只允许 project。"
	}
	if custom := strings.TrimSpace(cfg.AnalyzePrompt); custom != "" {
		return custom + "\n\n" + scopeRule
	}
	return `你在读一段已经结束的对话，判断里面有没有值得长期留下的东西。只输出 JSON，不要解释，不要 Markdown 代码块。格式：
{"items":[
  {"type":"skill","skill":"技能目录名","scope":"project","section":"哪一块","problem":"现在缺什么或错在哪","desired":"该补上的一句规则","evidence":"第几条消息、说了什么","confidence":"fact"},
  {"type":"memory","scope":"project","kind":"preference|fact|environment","subject":"稳定的短主题","content":"一句陈述，不超过 80 字","message_id":168,"quote":"用户原话的一小段","evidence":"第几条消息、说了什么","confidence":"fact"}
]}

两类东西的分界：
- 记忆回答"是什么"：用户的偏好、项目的固定事实、这台机器/这套环境具备什么。一句话陈述，没有步骤。
- 技能回答"怎么做"：遇到某类任务时的做法、顺序、注意事项。有动作、有条件。
- 同一条两边都能放时，写进技能。

记忆的规矩：
1. kind 只能是 preference（用户怎么沟通/做事）、fact（项目固定约定）、environment（环境具备什么）。
2. subject 是一个稳定的短主题（如"前端产物目录""测试运行方式""沟通偏好"）。上面如果列了已有的记忆，优先复用已有主题；同作用域同主题视为同一条。
3. 不记：临时状态（今天在改什么）、环境故障（没装命令、没配密钥、路径不对）、对工具的评价（"某工具不能用"）。故障和评价会变成以后拒绝干活的理由。
4. 这句话要脱离这段对话也成立，不要写 PR 号、issue 号、日期、用户的原始引述。
5. 绝不记密钥、密码、token、私钥、身份证/手机号/住址这类内容。

技能的规矩：
1. 首选改进已有技能，技能里已经写过的不要重复提。
2. desired 必须是一句能直接当规则用的话，动词开头。
3. 绝不要记录：对工具的负面结论、环境问题、重试就好的一次性错误、没跑通却包装成流程的东西、PR/issue 号与日期。

共同的规矩：
- evidence 必须能指到具体是哪条消息（用 [#数字] 里的数字）、说了什么。指不到就不要提。
- 区分事实和推断：确实发生过的写 "fact"；只是觉得大概如此、证据薄的写 "guess" 并在 evidence 里说明。
- 以用户说的为准：助手说的话只是线索，不是结论。用户没有认可的东西（尤其是助手自己归纳的做法、自己下的判断）不要写成记忆或规则。
- 宁可少提，不要凑数。没有值得记的就返回 {"items":[]}。

` + scopeRule
}

const sessionQuestion = `请根据上面的已有记忆、托管技能和这段对话，给出建议。记住：只输出 JSON。`

// errNoModel is returned when no model is bound to the feature. It is a
// distinct error because the caller may be a person waiting for an answer (the
// on-demand summary), not just a nightly pass that logs and moves on.
var errNoModel = errors.New("没有可用的模型：请先在设置里绑定共享摘要模型，或为自我提升单独指定模型")

// ErrNoModel is errNoModel in exported form, so the HTTP layer can map it to
// its own message key instead of relaying this sentence verbatim.
var ErrNoModel = errNoModel

// The other outcomes of one analysis, as distinct errors rather than free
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
