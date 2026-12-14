package selfimprove

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/model"
)

// sensitivePattern is one redaction rule. The server runs these over every
// candidate AFTER validation, regardless of what the model returned: a memory
// is injected into every prompt and leaves the machine with it, so a leaked
// key would be leaked forever.
type sensitivePattern struct {
	name string
	re   *regexp.Regexp
}

var sensitivePatterns = []sensitivePattern{
	{"api-key", regexp.MustCompile(`(?i)\bsk-[A-Za-z0-9_\-]{8,}`)},
	{"bearer", regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._\-]{8,}`)},
	{"password", regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token)\s*[:=]\s*\S{4,}`)},
	{"private-key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`)},
	// 11+ consecutive digits: phone numbers, ID numbers, card numbers. Short
	// numbers (ports, versions) are normal.
	{"long-digits", regexp.MustCompile(`\d{11,}`)},
}

// candidateMemory is the model's memory proposal before validation.
type candidateMemory struct {
	Scope      string `json:"scope"`
	Kind       string `json:"kind"`
	Subject    string `json:"subject"`
	Content    string `json:"content"`
	Evidence   string `json:"evidence"`
	Quote      string `json:"quote"`
	Confidence string `json:"confidence"`
}

const (
	// staleDays is the "久未确认" threshold (design 8.5).
	staleDays = 90
)

// memoryOutcome is what happened to one candidate.
type memoryOutcome string

const (
	memConfirm memoryOutcome = "confirm" // same subject, same content: metadata only
	memRevise  memoryOutcome = "revise"  // same subject, new content: pending revise
	memAdd     memoryOutcome = "add"     // new subject: pending add
	memMerge   memoryOutcome = "merge"   // two entries folded into one (8.4)
	memPromote memoryOutcome = "promote" // project entry proposed for global (8.7)
	memDrop    memoryOutcome = "drop"
)

// memoryDecision is the metabolism verdict for one candidate.
type memoryDecision struct {
	outcome memoryOutcome
	entry   MemoryEntry // the existing entry (confirm/revise) or the candidate
	reason  string
}

// DecideMemory compares one candidate against the stored entries of its scope
// and decides confirm / revise / add (design 8.2, 8.3).
//
// Pure: no I/O, no writes. Confirmation is server-side string comparison —
// the model is never asked "is this the same memory?".
func DecideMemory(candidate candidateMemory, existing []MemoryEntry) memoryDecision {
	entry := MemoryEntry{
		Scope:      ScopeProject,
		Kind:       MemoryKind(candidate.Kind),
		Subject:    strings.TrimSpace(candidate.Subject),
		Content:    strings.TrimSpace(candidate.Content),
		Confidence: Confidence(candidate.Confidence),
	}
	if entry.Kind != MemoryPreference && entry.Kind != MemoryFact && entry.Kind != MemoryEnvironment {
		entry.Kind = MemoryFact
	}
	if entry.Confidence != ConfidenceFact {
		entry.Confidence = ConfidenceGuess
	}
	i, ok := findLiveBySubject(existing, entry.Subject)
	if !ok {
		return memoryDecision{outcome: memAdd, entry: entry}
	}
	old := existing[i]
	entry.ID = old.ID
	if sameMemoryContent(old.Content, entry.Content) {
		return memoryDecision{outcome: memConfirm, entry: old}
	}
	return memoryDecision{outcome: memRevise, entry: entry}
}

// sameMemoryContent is the "内容基本一致" test for confirmation: identical after
// normalizing case, whitespace and trailing punctuation.
func sameMemoryContent(a, b string) bool {
	return normMemoryText(a) == normMemoryText(b)
}

func normMemoryText(s string) string {
	s = strings.Join(strings.Fields(strings.ToLower(s)), "")
	// Equality only, so stripping trailing punctuation and a trailing slash
	// (".clawbench-web/。" vs ".clawbench-web") is enough — but it must be a
	// loop, not TrimRight: TrimRight's cutset is a set of runes and the mixed
	// CJK/ASCII set is easy to get wrong.
	for {
		r := []rune(s)
		if len(r) == 0 {
			return s
		}
		switch r[len(r)-1] {
		case '。', '.', '！', '!', '？', '?', '；', ';', '，', ',', ':', '：', '、', '/':
			s = string(r[:len(r)-1])
		default:
			return s
		}
	}
}

// ConfirmMemory bumps the metadata of an entry that a later session restated.
// Content is untouched and nothing enters the review queue (design 8.2).
//
// src is appended to Sources only when this message is not already recorded,
// so re-reading the same session (e.g. after a failed pass) cannot inflate the
// list.
func ConfirmMemory(scope Scope, projectID int64, id string, src MemorySource, now time.Time) error {
	memoryMu.Lock()
	defer memoryMu.Unlock()
	list, err := loadMemoryLocked(scope, projectID)
	if err != nil {
		return err
	}
	for i := range list {
		if list[i].ID != id {
			continue
		}
		dup := false
		for _, s := range list[i].Sources {
			if s.SessionID == src.SessionID && s.MessageID == src.MessageID {
				dup = true
				break
			}
		}
		if dup {
			// Re-reading the same message (a retried pass) is not a second
			// confirmation: the count must track independent evidence.
			return nil
		}
		src.At = now
		list[i].Sources = append(list[i].Sources, src)
		list[i].ConfirmedCount++
		at := now
		list[i].LastConfirmedAt = &at
		list[i].UpdatedAt = now
		return saveMemoryLocked(scope, projectID, list)
	}
	return nil
}

// WeakestMemory picks the entry to archive when a scope is at capacity
// (design 8.6): oldest confirmation first, fewest confirmations next, and
// non-preferences before preferences (a preference is the last thing to give
// up).
func WeakestMemory(list []MemoryEntry) (MemoryEntry, bool) {
	var live []MemoryEntry
	for _, e := range list {
		if e.Live() {
			live = append(live, e)
		}
	}
	if len(live) == 0 {
		return MemoryEntry{}, false
	}
	sort.SliceStable(live, func(i, j int) bool {
		pi, pj := live[i].Kind == MemoryPreference, live[j].Kind == MemoryPreference
		if pi != pj {
			return !pi // preference sinks to the end (least likely chosen)
		}
		ti, tj := confirmedAt(live[i]), confirmedAt(live[j])
		if !ti.Equal(tj) {
			return ti.Before(tj)
		}
		return live[i].ConfirmedCount < live[j].ConfirmedCount
	})
	return live[0], true
}

// Checkup is the weekly report (design 8.8). It only produces hints; nothing
// is changed.
type Checkup struct {
	At           time.Time     `json:"at"`
	Global       MemoryCounts  `json:"global"`
	Project      MemoryCounts  `json:"project,omitempty"`
	ProjectID    int64         `json:"projectId,omitempty"`
	Stale        []MemoryEntry `json:"stale"`
	MergeHints   []MergeHint   `json:"mergeHints"`
	PromoteHints []PromoteHint `json:"promoteHints"`
}

// MergeHint suggests merging two entries whose subjects differ but which were
// removed as duplicates by the periodic pass; v1 only lists same-subject
// duplicates that ended up in two scopes (possible after a manual edit).
type MergeHint struct {
	Subject string   `json:"subject"`
	IDs     []string `json:"ids"`
	Reason  string   `json:"reason"`
}

// PromoteHint suggests a project memory may belong in the global scope: the
// same subject is live in several projects. It is a hint only.
type PromoteHint struct {
	Subject    string  `json:"subject"`
	Content    string  `json:"content"`
	ProjectIDs []int64 `json:"projectIds"`
}

func checkupFile() string { return filepath.Join(Root(), "memory-health.json") }

func readFile(path string) ([]byte, error) { return os.ReadFile(path) }

// RunCheckup scans memory and returns the report. projectIDs is the set of
// project scopes to include for the cross-project promotion hint; pass the
// project ids that have memory files.
func RunCheckup(projectID int64, projectIDs []int64, now time.Time) Checkup {
	cutoff := now.AddDate(0, 0, -staleDays)
	scopes := checkupScopes(projectID)
	out := Checkup{
		At:         now,
		Global:     CountMemory(ScopeGlobal, 0, cutoff),
		Stale:      staleEntries(scopes, cutoff),
		MergeHints: mergeHints(scopes),
	}
	if projectID > 0 {
		out.ProjectID = projectID
		out.Project = CountMemory(ScopeProject, projectID, cutoff)
	}
	if model.ConfigInstance.SelfImprove.AllowPromoteGlobal {
		out.PromoteHints = promoteHints(projectIDs)
	}
	sortHints(out)
	return out
}

type checkupScope struct {
	scope Scope
	pid   int64
}

func checkupScopes(projectID int64) []checkupScope {
	out := []checkupScope{{ScopeGlobal, 0}}
	if projectID > 0 {
		out = append(out, checkupScope{ScopeProject, projectID})
	}
	return out
}

// staleEntries lists live entries not confirmed within the window.
func staleEntries(scopes []checkupScope, cutoff time.Time) []MemoryEntry {
	var out []MemoryEntry
	for _, sc := range scopes {
		list, _ := ListMemory(sc.scope, sc.pid)
		for _, e := range list {
			if e.Live() && e.StaleBefore(cutoff) {
				out = append(out, e)
			}
		}
	}
	return out
}

// mergeHints flags the same subject live in more than one scope: one of them
// should be merged or dropped.
func mergeHints(scopes []checkupScope) []MergeHint {
	bySubject := make(map[string][]string)
	order := make([]string, 0)
	for _, sc := range scopes {
		list, _ := ListMemory(sc.scope, sc.pid)
		for _, e := range list {
			if !e.Live() {
				continue
			}
			k := subjectKey(e.Subject)
			if _, ok := bySubject[k]; !ok {
				order = append(order, k)
			}
			bySubject[k] = append(bySubject[k], e.ID)
		}
	}
	var out []MergeHint
	for _, k := range order {
		if ids := bySubject[k]; len(ids) >= 2 {
			out = append(out, MergeHint{Subject: k, IDs: ids, Reason: "同一主题出现在多个作用域，可能重复"})
		}
	}
	return out
}

// promoteHints flags the same subject + content live in two or more project
// scopes: the project rule may belong to everyone (design 8.7, hint only).
func promoteHints(projectIDs []int64) []PromoteHint {
	type group struct {
		projects []int64
		entry    MemoryEntry
	}
	seen := make(map[string]*group)
	var order []string
	for _, pid := range projectIDs {
		if pid <= 0 {
			continue
		}
		list, _ := ListMemory(ScopeProject, pid)
		for _, e := range list {
			if !e.Live() {
				continue
			}
			k := subjectKey(e.Subject) + "\x00" + normMemoryText(e.Content)
			if g, ok := seen[k]; ok {
				g.projects = append(g.projects, pid)
				continue
			}
			seen[k] = &group{projects: []int64{pid}, entry: e}
			order = append(order, k)
		}
	}
	var out []PromoteHint
	for _, k := range order {
		g := seen[k]
		if len(g.projects) >= 2 {
			out = append(out, PromoteHint{Subject: g.entry.Subject, Content: g.entry.Content, ProjectIDs: g.projects})
		}
	}
	return out
}

func sortHints(c Checkup) {
	sort.Slice(c.Stale, func(i, j int) bool { return c.Stale[i].ID < c.Stale[j].ID })
	sort.Slice(c.MergeHints, func(i, j int) bool { return c.MergeHints[i].Subject < c.MergeHints[j].Subject })
	sort.Slice(c.PromoteHints, func(i, j int) bool { return c.PromoteHints[i].Subject < c.PromoteHints[j].Subject })
}

// CheckupState is when the last checkup ran, so the nightly pass only reports
// weekly (design 8.8: same pass, gated by memory_checkup_days).
type CheckupState struct {
	At *time.Time `json:"at,omitempty"`
	// Report is the last emitted checkup, kept so the panel can show it
	// between runs.
	Report *Checkup `json:"report,omitempty"`
}

// LoadCheckupState reads the last checkup; a missing file is "never".
func LoadCheckupState() CheckupState {
	var st CheckupState
	data, err := readFile(checkupFile())
	if err != nil {
		return st
	}
	_ = json.Unmarshal(data, &st)
	return st
}

// SaveCheckupState records the last checkup.
func SaveCheckupState(st CheckupState) error {
	if Root() == "" {
		return errors.New("selfimprove: data dir not resolved")
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(checkupFile(), data)
}

// LogDiscardedMemory logs a redaction. The reason is a pattern name, never the
// matched text: the log itself must not leak the secret.
func LogDiscardedMemory(sessionID, pattern string) {
	slog.Info("self-improve: memory candidate dropped (sensitive content)",
		slog.String("session", sessionID), slog.String("pattern", pattern))
}

// CheckupDue reports whether the weekly checkup should run (design 8.8: same
// nightly pass, gated by memory_checkup_days; 0 keeps the 7-day default).
func CheckupDue(now time.Time) bool {
	days := model.ConfigInstance.SelfImprove.MemoryCheckupDays
	st := LoadCheckupState()
	if days <= 0 {
		days = 7
	}
	if st.At == nil {
		return true
	}
	return !now.Before(st.At.AddDate(0, 0, days))
}

// RunAndSaveCheckup scans memory for projectID (0 = global only) and persists
// the report. projectIDs for the promotion hint are discovered from the memory
// directory: those are exactly the projects with memory to promote.
func RunAndSaveCheckup(projectID int64, now time.Time) (*Checkup, error) {
	if Root() == "" {
		return nil, errors.New("selfimprove: data dir not resolved")
	}
	rep := RunCheckup(projectID, memoryProjectIDs(), now)
	err := SaveCheckupState(CheckupState{At: &now, Report: &rep})
	return &rep, err
}

// memoryProjectIDs lists project ids that have a memory file.
func memoryProjectIDs() []int64 {
	entries, err := os.ReadDir(memoryDir())
	if err != nil {
		return nil
	}
	var out []int64
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "p") || !strings.HasSuffix(name, ".json") {
			continue
		}
		id, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(name, "p"), ".json"), 10, 64)
		if err == nil && id > 0 {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
