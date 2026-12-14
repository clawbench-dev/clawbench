package selfimprove

import (
	"encoding/json"
	"fmt"
	"strings"

	"clawbench/internal/model"
)

// Session-size limits (design 6.2): 800 runes per message, 30k runes per
// session. Within a session, the head and the tail are kept and the middle is
// elided: the start says what the conversation was about, the end says whether
// it worked, and the repetitive middle is the least valuable part.
const (
	messageRuneLimit = 800
	sessionRuneLimit = 30_000
)

// truncateSessionMessages turns stored messages into (role, text) pairs with
// the 6.1/6.2 limits applied. Assistant rows are decoded from their blocks
// JSON: text blocks only, tools reduced to "name" / "name:error" — never full
// tool input, which is where secrets and noise live.
func truncateSessionMessages(msgs []SourceMessage) []string {
	lines := make([]string, 0, len(msgs))
	for _, m := range msgs {
		text := messageText(m)
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		text = truncateRunes(text, messageRuneLimit)
		label := "用户"
		if m.Role != "user" {
			label = "助手"
		}
		lines = append(lines, fmt.Sprintf("[#%d] %s：%s", m.ID, label, text))
	}
	return fitSession(lines, sessionRuneLimit)
}

// messageText extracts the comparable text of one stored message.
func messageText(m SourceMessage) string {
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
			t := strings.TrimSpace(blk.Text)
			if t == "" {
				continue
			}
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(t)
		case "tool_use":
			if blk.Name == "" {
				continue
			}
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString("（工具 ")
			b.WriteString(blk.Name)
			if blk.Status == "error" {
				b.WriteString("，失败")
			}
			b.WriteString("）")
		}
	}
	return b.String()
}

// fitSession keeps head and tail within limit runes, replacing the middle with
// "（省略 N 条）". Head gets a third of the budget, tail the rest: the outcome
// matters more than the setup.
func fitSession(lines []string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	total := 0
	for _, l := range lines {
		total += len([]rune(l)) + 1
	}
	if total <= limit {
		return lines
	}
	headBudget, tailBudget := limit/3, limit-limit/3
	head := takeHead(lines, headBudget)
	tail := takeTail(lines, tailBudget)
	omitted := len(lines) - len(head) - len(tail)
	if omitted <= 0 {
		return lines
	}
	out := make([]string, 0, len(head)+len(tail)+1)
	out = append(out, head...)
	out = append(out, fmt.Sprintf("（省略 %d 条）", omitted))
	out = append(out, tail...)
	return out
}

func takeHead(lines []string, budget int) []string {
	var out []string
	used := 0
	for _, l := range lines {
		n := len([]rune(l)) + 1
		if used+n > budget {
			break
		}
		out = append(out, l)
		used += n
	}
	return out
}

func takeTail(lines []string, budget int) []string {
	var out []string
	used := 0
	for i := len(lines) - 1; i >= 0; i-- {
		n := len([]rune(lines[i])) + 1
		if used+n > budget {
			break
		}
		out = append([]string{lines[i]}, out...)
		used += n
	}
	return out
}
