package db

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"clawbench/internal/i18n"
	"clawbench/internal/store"
)

// MigrateInteractiveToolCards rewrites the old interactive "tool calls" — the
// AskUserQuestion block a converted question card became, and the
// PermissionApproval block an ACP approval request became — into the card
// blocks that replaced them (ask / confirm).
//
// Both were fake tool calls: the chat renderer only knew tools, so a question
// card and an approval request were smuggled through tool_use blocks. They are
// platform cards now (internal/cardkit), which is why the renderer for the old
// shapes is gone. Rewriting the stored rows once at startup keeps an upgraded
// database readable by the card renderer, and stops the retired tool name from
// reaching the built-in agent's own history replay.
//
// Only the blocks change: every other key of the row (metadata, warnings, the
// ordering of the surrounding text blocks) is written back as stored.
//
// Idempotent: the scan keys on the two tool names, which a converted row no
// longer contains. Ledger-gated (see data_migrations.go).
func MigrateInteractiveToolCards() bool {
	if !store.DBReady() {
		return false
	}
	ctx := context.Background()
	rows, err := store.ReadDB().QueryContext(ctx,
		`SELECT id, content FROM chat_history
		  WHERE instr(content, '"name":"AskUserQuestion"') > 0
		     OR instr(content, '"name":"PermissionApproval"') > 0`)
	if err != nil {
		slog.Error("interactive card migration: scan failed", slog.String("err", err.Error()))
		return false
	}
	type candidate struct {
		id      int64
		content string
	}
	var todo []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.content); err != nil {
			_ = rows.Close()
			slog.Error("interactive card migration: read failed", slog.String("err", err.Error()))
			return false
		}
		todo = append(todo, c)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		slog.Error("interactive card migration: iterate failed", slog.String("err", err.Error()))
		return false
	}

	for _, c := range todo {
		rewritten, changed := rewriteInteractiveCardBlocks(c.content)
		if !changed {
			continue
		}
		if _, err := store.WriteExec(`UPDATE chat_history SET content = ? WHERE id = ?`, rewritten, c.id); err != nil {
			slog.Error("interactive card migration: write failed",
				slog.Int64("message_id", c.id), slog.String("err", err.Error()))
			return false
		}
	}
	return true
}

// rewriteInteractiveCardBlocks turns the retired tool blocks of one row into
// card blocks. It reports false when nothing in the row changed.
func rewriteInteractiveCardBlocks(content string) (string, bool) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		return content, false
	}
	rawBlocks, ok := doc["blocks"]
	if !ok {
		return content, false
	}
	var blocks []map[string]json.RawMessage
	if err := json.Unmarshal(rawBlocks, &blocks); err != nil {
		return content, false
	}
	changed := false
	for i, b := range blocks {
		var typ, name string
		_ = json.Unmarshal(b["type"], &typ)
		if typ != "tool_use" {
			continue
		}
		_ = json.Unmarshal(b["name"], &name)
		switch name {
		case "AskUserQuestion":
			if card, ok := askCardFromToolBlock(b); ok {
				blocks[i] = card
				changed = true
			}
		case "PermissionApproval":
			if card, ok := confirmCardFromToolBlock(b); ok {
				blocks[i] = card
				changed = true
			}
		}
	}
	if !changed {
		return content, false
	}
	newBlocks, err := json.Marshal(blocks)
	if err != nil {
		return content, false
	}
	doc["blocks"] = newBlocks
	out, err := json.Marshal(doc)
	if err != nil {
		return content, false
	}
	return string(out), true
}

// askCardFromToolBlock converts an AskUserQuestion block into an `ask` card
// block. The old input kept the questions under "questions"; option shapes
// varied (bare strings, {label, description}, elicitation options carrying
// key/value/customKey), so only what the ask card declares is kept.
func askCardFromToolBlock(b map[string]json.RawMessage) (map[string]json.RawMessage, bool) {
	var input struct {
		Questions []map[string]any `json:"questions"`
	}
	if err := json.Unmarshal(b["input"], &input); err != nil || len(input.Questions) == 0 {
		return nil, false
	}
	questions := make([]any, 0, len(input.Questions))
	for i, q := range input.Questions {
		text := strings.TrimSpace(anyString(q["question"]))
		if text == "" {
			text = strings.TrimSpace(anyString(q["header"]))
		}
		if text == "" {
			continue
		}
		id := strings.TrimSpace(anyString(q["id"]))
		if id == "" {
			id = "q" + itoa(i+1)
		}
		item := map[string]any{"id": id, "question": text, "multiSelect": q["multiSelect"] == true}
		if h := strings.TrimSpace(anyString(q["header"])); h != "" {
			item["header"] = h
		}
		var opts []any
		for _, o := range anySlice(q["options"]) {
			switch t := o.(type) {
			case string:
				if t = strings.TrimSpace(t); t != "" {
					opts = append(opts, map[string]any{"label": t})
				}
			case map[string]any:
				label := strings.TrimSpace(anyString(t["label"]))
				if label == "" {
					// Elicitation options name the value; keep it readable.
					label = strings.TrimSpace(anyString(t["value"]))
				}
				if label == "" {
					continue
				}
				opt := map[string]any{"label": label}
				if d := strings.TrimSpace(anyString(t["description"])); d != "" {
					opt["description"] = d
				}
				opts = append(opts, opt)
			}
		}
		if len(opts) > 0 {
			item["options"] = opts
		}
		questions = append(questions, item)
	}
	if len(questions) == 0 {
		return nil, false
	}
	card := cardBlockShell(b, "ask", i18n.BackgroundText("CardAskFallback"))
	card["channel"] = mustJSON("message")
	card["state"] = mustJSON("settled")
	card["input"] = mustJSON(map[string]any{"questions": questions})
	return card, true
}

// confirmCardFromToolBlock converts a PermissionApproval block into a `confirm`
// card block. The old input carried the ACP option list (optionId / name /
// kind) plus the requesting tool and its JSON input; the option ids are kept
// verbatim because that is what the answer records.
func confirmCardFromToolBlock(b map[string]json.RawMessage) (map[string]json.RawMessage, bool) {
	var input struct {
		ToolName  string `json:"toolName"`
		ToolInput string `json:"toolInput"`
		Options   []struct {
			OptionID string `json:"optionId"`
			Name     string `json:"name"`
			Label    string `json:"label"`
			Kind     string `json:"kind"`
		} `json:"options"`
	}
	if err := json.Unmarshal(b["input"], &input); err != nil {
		return nil, false
	}
	options := make([]any, 0, len(input.Options))
	allowID, denyID := "", ""
	for _, o := range input.Options {
		id := strings.TrimSpace(o.OptionID)
		label := strings.TrimSpace(o.Name)
		if label == "" {
			label = strings.TrimSpace(o.Label)
		}
		if id == "" || label == "" {
			continue
		}
		opt := map[string]any{"id": id, "label": label}
		if k := confirmKind(o.Kind); k != "" {
			opt["kind"] = k
		}
		if (strings.HasPrefix(o.Kind, "allow") || (o.Kind == "" && allowID == "")) && allowID == "" {
			allowID = id
		}
		if strings.HasPrefix(o.Kind, "reject") && denyID == "" {
			denyID = id
		}
		options = append(options, opt)
	}
	if len(options) == 0 {
		return nil, false
	}
	title := strings.TrimSpace(input.ToolName)
	if title == "" {
		title = i18n.BackgroundText("CardPermissionRequestTitle")
	}
	detail := describeLegacyToolInput(input.ToolInput)
	if detail == "" {
		detail = title
	}
	data := map[string]any{"title": title, "detail": detail, "options": options}

	var output string
	_ = json.Unmarshal(b["output"], &output)
	card := cardBlockShell(b, "confirm", i18n.BackgroundText("CardConfirmFallback"))
	card["channel"] = mustJSON("waiter")
	card["input"] = mustJSON(data)
	if strings.TrimSpace(output) != "" {
		card["state"] = mustJSON("settled")
		// An answered request names the option that was chosen; the old block
		// only kept a word, so the matching option id is the best record there is.
		switch {
		case strings.HasPrefix(output, "Approved"):
			if allowID != "" {
				card["answers"] = mustJSON([]map[string]any{{"id": "decision", "selected": []string{allowID}}})
			}
		case strings.HasPrefix(output, "Cancelled"):
			if denyID != "" {
				card["answers"] = mustJSON([]map[string]any{{"id": "decision", "selected": []string{denyID}}})
			}
		default:
			if allowID == "" && denyID == "" {
				card["state"] = mustJSON("cancelled")
			}
		}
	} else {
		card["state"] = mustJSON("cancelled")
	}
	return card, true
}

// cardBlockShell builds the shared fields of a migrated card block: the old
// block's id and done flag, the new type and name, and the fallback text.
func cardBlockShell(b map[string]json.RawMessage, name, fallback string) map[string]json.RawMessage {
	card := map[string]json.RawMessage{}
	if id, ok := b["id"]; ok {
		card["id"] = id
	}
	card["type"] = mustJSON("card")
	card["name"] = mustJSON(name)
	card["text"] = mustJSON(fallback)
	card["done"] = mustJSON(true)
	return card
}

// describeLegacyToolInput renders what the asking tool wanted to do: the
// command, else a path, else the raw input trimmed — the same wording the
// confirm card's detail uses today.
func describeLegacyToolInput(toolInput string) string {
	if strings.TrimSpace(toolInput) == "" {
		return ""
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(toolInput), &parsed); err == nil {
		if cmd := strings.TrimSpace(anyString(parsed["command"])); cmd != "" {
			return truncateRunes(cmd, 120)
		}
		for _, key := range []string{"file_path", "path", "url", "pattern"} {
			if v := strings.TrimSpace(anyString(parsed[key])); v != "" {
				return truncateRunes(v, 120)
			}
		}
	}
	return truncateRunes(strings.TrimSpace(toolInput), 120)
}

// confirmKind maps an ACP option kind onto the confirm card's vocabulary; an
// unknown kind is dropped (the card payload only accepts the four).
func confirmKind(kind string) string {
	switch kind {
	case "allow_once", "allow_always", "reject_once", "reject_always":
		return kind
	}
	return ""
}

func anyString(v any) string {
	s, _ := v.(string)
	return s
}

func anySlice(v any) []any {
	list, _ := v.([]any)
	return list
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
