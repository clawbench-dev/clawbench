package selfimprove

import (
	"regexp"
	"sort"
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
		// A pinned entry is not a candidate: the user said it stays.
		if e.Live() && !e.Pinned {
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
