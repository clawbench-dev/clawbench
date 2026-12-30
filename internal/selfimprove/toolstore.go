package selfimprove

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"clawbench/internal/agentcore/tools"
)

// memoryToolStore implements tools.MemoryStore on top of the memory store.
//
// It lives here rather than in the tools package because the tools package is a
// leaf (it cannot import this one), and it lives in its own file because the
// tool needs the STORE's rules — capacity, secret filtering, the
// same-subject-replaces rule — not a second copy of them.
type memoryToolStore struct{}

// NewMemoryToolStore returns the adapter the self-improve run installs on its
// memory_write tool.
func NewMemoryToolStore() tools.MemoryStore { return memoryToolStore{} }

// scopeOfString maps the tool's scope word to the store's Scope. An unknown
// word falls back to the project scope: a memory put in the wrong place is
// recoverable, one written into every project is not.
func scopeOfString(s string) Scope {
	if strings.EqualFold(strings.TrimSpace(s), string(ScopeGlobal)) {
		return ScopeGlobal
	}
	return ScopeProject
}

func memoryEntryFromFact(fact tools.MemoryFact, now time.Time) MemoryEntry {
	scope := scopeOfString(fact.Scope)
	pid := fact.ProjectID
	if scope == ScopeGlobal {
		pid = 0
	}
	kind := MemoryKind(strings.TrimSpace(fact.Kind))
	switch kind {
	case MemoryPreference, MemoryFact, MemoryEnvironment:
	default:
		kind = MemoryFact
	}
	conf := Confidence(strings.TrimSpace(fact.Confidence))
	if conf != ConfidenceFact && conf != ConfidenceGuess {
		conf = ConfidenceFact
	}
	return MemoryEntry{
		Scope:      scope,
		ProjectID:  pid,
		Kind:       kind,
		Subject:    strings.TrimSpace(fact.Subject),
		Content:    strings.TrimSpace(fact.Content),
		Confidence: conf,
		Sources: []MemorySource{{
			SessionID: fact.SessionID,
			MessageID: fact.MessageID,
			Quote:     truncateRunes(strings.TrimSpace(fact.Quote), 200),
			At:        now,
		}},
	}
}

// Check runs the store's own refusals BEFORE the write: the secret filter and
// the per-scope cap. Both already exist in the store; this is where the tool
// reaches them.
func (memoryToolStore) Check(fact tools.MemoryFact) error {
	// The secret filter (design 7.9): a model can quote a key back at us even
	// though the prompt forbade it, so the server checks again.
	if pat, hit := RedactMemoryText(fact.Subject + "\n" + fact.Content + "\n" + fact.Quote); hit {
		return fmt.Errorf("这条记忆里含有敏感内容（%s），已丢弃，不要重试。", pat)
	}
	// The per-scope cap: a full scope refuses a NEW subject and names the
	// weakest entry, rather than silently evicting one.
	scope := scopeOfString(fact.Scope)
	pid := fact.ProjectID
	if scope == ScopeGlobal {
		pid = 0
	}
	list, err := ListMemory(scope, pid)
	if err != nil {
		return err
	}
	if i, exists := findLiveBySubject(list, fact.Subject); exists {
		if list[i].Pinned {
			// Pinned = locked: the user froze this entry, the agent may not
			// revise it through a same-subject add.
			return fmt.Errorf("这条记忆「%s」已被用户钉住，不能修改，跳过它。", list[i].Subject)
		}
		// A replacement is not a new entry, so the cap does not apply.
		return nil
	}
	return checkMemoryCapacity(list)
}

// Add writes one memory. The same subject replaces the live entry, a new
// subject appends (the store's own rule).
func (memoryToolStore) Add(fact tools.MemoryFact) (string, error) {
	now := time.Now()
	entry := memoryEntryFromFact(fact, now)
	stored, _, err := UpsertMemory(entry, now)
	if err != nil {
		return "", err
	}
	return stored.ID, nil
}

// Archive takes one entry out of injection. This is a deletion, not a purge:
// the entry stays listed as 已删除 for the retention window and is thrown away
// once that window passes.
//
// reason is stored on the entry (see MemoryEntry.DeletedReason): a memory the
// review agent deleted keeps a note saying why, so the deletion is visible on
// the entry rather than being a silent disappearance.
func (memoryToolStore) Archive(scope string, projectID int64, id, reason string) error {
	s := scopeOfString(scope)
	pid := projectID
	if s == ScopeGlobal {
		pid = 0
	}
	if err := DeleteMemory(s, pid, id, DeletedByAI, reason, time.Now()); err != nil {
		if errors.Is(err, ErrMemoryNotFound) {
			return fmt.Errorf("没有找到这条记忆（%s）。用 memory_write action=list 看看有哪些。", id)
		}
		if errors.Is(err, ErrMemoryPinned) {
			return fmt.Errorf("记忆 %s 已被用户钉住，不能删除，跳过它。", id)
		}
		return err
	}
	return nil
}

// Confirm records that this conversation said the same thing again: the entry's
// confirmation count goes up and the quote becomes one more source. The content
// is untouched — a memory that turned out wrong is a revise, not a confirm.
//
// ConfirmMemory drops a source it already has (a retried pass must not inflate
// the count), so calling this twice on the same message is harmless.
func (memoryToolStore) Confirm(scope string, projectID int64, id, sessionID, quote string, messageID int64) error {
	s := scopeOfString(scope)
	pid := projectID
	if s == ScopeGlobal {
		pid = 0
	}
	src := MemorySource{
		SessionID: sessionID,
		MessageID: messageID,
		Quote:     truncateRunes(strings.TrimSpace(quote), 200),
	}
	if err := ConfirmMemory(s, pid, id, src, time.Now()); err != nil {
		if errors.Is(err, ErrMemoryNotFound) {
			return fmt.Errorf("没有找到这条记忆（%s）。用 memory_write action=list 看看有哪些。", id)
		}
		return err
	}
	return nil
}

// List renders the live entries of a scope one line each, so the model can see
// what is already stored before it writes (the memory half of read-before-write).
func (memoryToolStore) List(scope string, projectID int64) ([]string, error) {
	s := scopeOfString(scope)
	pid := projectID
	if s == ScopeGlobal {
		pid = 0
	}
	list, err := ListMemory(s, pid)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range list {
		if !e.Live() {
			continue
		}
		// The id is in the line so the model can archive a specific entry
		// (action=archive takes an id, and the self-check archives the entry it
		// just wrote). A pinned entry is marked so the model leaves it alone.
		pin := ""
		if e.Pinned {
			pin = "，已钉住、不可删改"
		}
		out = append(out, fmt.Sprintf("- [%s] %s（主题「%s」，id %s，确认过 %d 次%s）",
			kindLabel(e.Kind), e.Content, e.Subject, e.ID, e.ConfirmedCount, pin))
	}
	return out, nil
}

// Subject names one entry by id for the confirmation card. Ids are globally
// unique (see routes.go findMemory), so the id alone identifies the entry and
// the lookup need not stay inside this tool's scope.
func (memoryToolStore) Subject(_ string, _ int64, id string) (string, bool) {
	return FindMemorySubject(id)
}
