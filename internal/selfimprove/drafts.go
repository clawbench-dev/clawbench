package selfimprove

import (
	"strings"
	"time"

	"clawbench/internal/model"
)

// RecordTurn appends one raw draft at the end of a turn.
//
// It deliberately makes NO model call and reaches NO conclusion: judging "is
// this worth a rule" right after the words were spoken is too close to the
// event (the outcome may not be known yet), and for most external CLIs a second
// pass would be a full-price repeat. The nightly pass does the judging.
//
// It is safe to call on every finalized turn; it returns immediately when the
// feature is off or there is no project scope.
func RecordTurn(projectID int64, sessionID, agent, user string, blocks []model.ContentBlock, outcome string) {
	if projectID < 0 || !model.ConfigInstance.SelfImprove.Enabled {
		return
	}
	user = strings.TrimSpace(user)
	if user == "" {
		return
	}
	d := Draft{
		At:        time.Now(),
		ProjectID: projectID,
		SessionID: sessionID,
		Agent:     agent,
		User:      truncateRunes(user, 1500),
		Assistant: truncateRunes(assistantText(blocks), 2000),
		Tools:     toolNotes(blocks),
		Outcome:   outcome,
	}
	// A draft is a note, not a transaction: a failed append must not fail the
	// turn that just finished.
	_ = AppendDraft(d)
}

// assistantText joins the reply's text blocks. Thinking is excluded: it is the
// model's scratchpad, not what it concluded.
func assistantText(blocks []model.ContentBlock) string {
	var b strings.Builder
	for _, blk := range blocks {
		if blk.Type != "text" {
			continue
		}
		t := strings.TrimSpace(blk.Text)
		if t == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(t)
	}
	return b.String()
}

// toolNotes records which tools ran and which failed. Failures are the most
// valuable raw material ("this command does not exist here"), but they are
// recorded as raw events — the nightly pass decides whether they are an
// environment problem (never a rule) or a real lesson.
func toolNotes(blocks []model.ContentBlock) []string {
	var out []string
	seen := make(map[string]bool)
	for _, blk := range blocks {
		if blk.Type != "tool_use" || blk.Name == "" {
			continue
		}
		note := blk.Name
		if blk.Status == "error" {
			note += ":error"
		}
		if seen[note] {
			continue
		}
		seen[note] = true
		out = append(out, note)
		if len(out) >= 20 {
			break
		}
	}
	return out
}

func truncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "…"
}
