package selfimprove

import (
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"time"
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


// LogDiscardedMemory logs a redaction. The reason is a pattern name, never the
// matched text: the log itself must not leak the secret.
func LogDiscardedMemory(sessionID, pattern string) {
	slog.Info("self-improve: memory candidate dropped (sensitive content)",
		slog.String("session", sessionID), slog.String("pattern", pattern))
}
