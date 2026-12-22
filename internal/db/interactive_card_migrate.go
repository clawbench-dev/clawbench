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
// Two shapes of old row are converted, because which migration reached the
// database first decides where the block's payload lives:
//
//   - the block still carries its own `input` (a database that has not run
//     MigrateToolCallsFromContent yet), and
//   - the block was already slimmed: `input` (and `output`) moved into
//     chat_tool_calls, keyed by (message_id, tool_id = the block's id). Those
//     are filled back in from the table before converting, and the row is
//     dropped afterwards — the block is a card now, so the row would be an
//     orphan in the tool-detail table.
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
		  WHERE role = 'assistant' AND streaming = 0
		    AND (instr(content, '"name":"AskUserQuestion"') > 0
		         OR instr(content, '"name":"PermissionApproval"') > 0)`)
	if err != nil {
		slog.Error("interactive card migration: scan failed", slog.String("err", err.Error()))
		return false
	}
	defer func() { _ = rows.Close() }()
	type candidate struct {
		id      int64
		content string
	}
	var todo []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.content); err != nil {
			slog.Error("interactive card migration: read failed", slog.String("err", err.Error()))
			return false
		}
		todo = append(todo, c)
	}
	if err := rows.Err(); err != nil {
		slog.Error("interactive card migration: iterate failed", slog.String("err", err.Error()))
		return false
	}

	for _, c := range todo {
		toolCalls := &legacyToolCallSource{messageID: c.id}
		rewritten, convertedIDs, changed := rewriteInteractiveCardBlocks(c.content, toolCalls)
		if toolCalls.err != nil {
			slog.Error("interactive card migration: tool call lookup failed",
				slog.Int64("message_id", c.id), slog.String("err", toolCalls.err.Error()))
			return false
		}
		if !changed {
			continue
		}
		if err := writeInteractiveCardRow(c.id, rewritten, convertedIDs); err != nil {
			slog.Error("interactive card migration: write failed",
				slog.Int64("message_id", c.id), slog.String("err", err.Error()))
			return false
		}
	}
	return true
}

// legacyToolCall is what a slimmed tool_use block left in chat_tool_calls: the
// payload that used to sit in the block.
type legacyToolCall struct {
	input  json.RawMessage
	output string
}

// legacyToolCallSource reads one message's chat_tool_calls rows on first use.
//
// The read is lazy on purpose: only a block that has already been slimmed (its
// own `input` is gone) needs the table, while a row still carrying its payload
// inline — the common shape on a database that never ran the extraction
// migration — would otherwise pay one query per candidate row.
type legacyToolCallSource struct {
	messageID int64
	loaded    bool
	byID      map[string]legacyToolCall
	// err is the failure of that read. The caller checks it before writing
	// anything back, so a failed lookup stops the migration instead of
	// rewriting blocks whose payload it could not see.
	err error
}

// get returns the tool call row for toolID, loading the message's rows the
// first time anything asks for one.
func (s *legacyToolCallSource) get(toolID string) (legacyToolCall, bool) {
	if !s.loaded {
		s.loaded = true
		s.byID, s.err = loadLegacyToolCalls(s.messageID)
	}
	if s.err != nil {
		return legacyToolCall{}, false
	}
	tc, ok := s.byID[toolID]
	return tc, ok
}

// loadLegacyToolCalls reads one message's chat_tool_calls rows keyed by
// tool_id, which is the same string its tool_use block carries as its id (both
// the extraction migration and the live writer store the block's id there).
func loadLegacyToolCalls(messageID int64) (map[string]legacyToolCall, error) {
	rows, err := store.ReadDB().Query(
		`SELECT tool_id, input, output FROM chat_tool_calls WHERE message_id = ?`, messageID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	byID := map[string]legacyToolCall{}
	for rows.Next() {
		var toolID, input, output string
		if err := rows.Scan(&toolID, &input, &output); err != nil {
			return nil, err
		}
		byID[toolID] = legacyToolCall{input: json.RawMessage(input), output: output}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return byID, nil
}

// writeInteractiveCardRow stores the rewritten content and drops the
// chat_tool_calls rows of the blocks that became cards, in one transaction: a
// half-applied row would either keep an orphan tool call, or lose the payload
// of a block that was never converted.
func writeInteractiveCardRow(messageID int64, content string, convertedToolIDs []string) error {
	ctx := context.Background()
	tx, err := store.WriteBegin()
	if err != nil {
		return err
	}
	defer store.WriteUnlock()
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE chat_history SET content = ? WHERE id = ?`, content, messageID); err != nil {
		return err
	}
	for _, toolID := range convertedToolIDs {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM chat_tool_calls WHERE message_id = ? AND tool_id = ?`, messageID, toolID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// rewriteInteractiveCardBlocks turns the retired tool blocks of one row into
// card blocks. toolCalls supplies the payload of a block that was already
// slimmed (it reads chat_tool_calls only when such a block turns up). It returns
// the new content, the ids of the blocks that were converted (their
// chat_tool_calls row is no longer needed), and whether anything changed.
func rewriteInteractiveCardBlocks(content string, toolCalls *legacyToolCallSource) (string, []string, bool) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		return content, nil, false
	}
	rawBlocks, ok := doc["blocks"]
	if !ok {
		return content, nil, false
	}
	var blocks []map[string]json.RawMessage
	if err := json.Unmarshal(rawBlocks, &blocks); err != nil {
		return content, nil, false
	}
	changed := false
	var converted []string
	for i, b := range blocks {
		var typ, name string
		_ = json.Unmarshal(b["type"], &typ)
		if typ != "tool_use" {
			continue
		}
		_ = json.Unmarshal(b["name"], &name)
		if name != "AskUserQuestion" && name != "PermissionApproval" {
			continue
		}
		var toolID string
		_ = json.Unmarshal(b["id"], &toolID)

		payload := legacyCardPayload(b, toolID, toolCalls)
		var card map[string]json.RawMessage
		convertedOK := false
		if payload != nil {
			if name == "AskUserQuestion" {
				card, convertedOK = askCardFromToolBlock(payload)
			} else {
				card, convertedOK = confirmCardFromToolBlock(payload)
			}
		}
		if !convertedOK {
			warnUnconvertibleBlock(toolCalls.messageID, name, toolID, payload != nil)
			continue
		}
		blocks[i] = card
		changed = true
		if toolID != "" {
			converted = append(converted, toolID)
		}
	}
	if !changed {
		return content, nil, false
	}
	newBlocks, err := json.Marshal(blocks)
	if err != nil {
		return content, nil, false
	}
	doc["blocks"] = newBlocks
	out, err := json.Marshal(doc)
	if err != nil {
		return content, nil, false
	}
	return string(out), converted, true
}

// legacyCardPayload returns the block to convert: the block itself when it
// still carries its `input`, else the block with the payload filled back in
// from chat_tool_calls. nil means neither source had it — the block cannot be
// converted (and its chat_tool_calls row, if any, must be kept).
func legacyCardPayload(b map[string]json.RawMessage, toolID string, toolCalls *legacyToolCallSource) map[string]json.RawMessage {
	if len(b["input"]) > 0 {
		return b
	}
	if toolID == "" {
		return nil
	}
	tc, found := toolCalls.get(toolID)
	if !found {
		return nil
	}
	payload := map[string]json.RawMessage{}
	for k, v := range b {
		payload[k] = v
	}
	payload["input"] = tc.input
	if strings.TrimSpace(tc.output) != "" {
		payload["output"] = mustJSON(tc.output)
	}
	return payload
}

// warnUnconvertibleBlock reports a retired tool block that is being left
// exactly as stored. Nothing rewrites it again — the ledger records this run
// either way — so the row keeps a tool block the chat renderer draws as a plain
// tool card; without this line there is no way to tell afterwards which row was
// skipped and why. hasPayload=false is the "neither source had the payload"
// case, the one that cannot be recovered from the database later.
func warnUnconvertibleBlock(messageID int64, tool, toolID string, hasPayload bool) {
	reason := "payload unusable"
	if !hasPayload {
		reason = "no payload: the block has no input and chat_tool_calls has no row for its id"
	}
	slog.Warn("interactive card migration: legacy tool block left unconverted",
		slog.Int64("message_id", messageID),
		slog.String("tool", tool),
		slog.String("tool_id", toolID),
		slog.String("reason", reason))
}

// askCardFromToolBlock converts an AskUserQuestion block into an `ask` card
// block. The old input kept the questions under "questions"; option shapes
// varied (bare strings, {label, description}, elicitation options carrying
// key/value/customKey), so only what the ask card declares is kept.
func askCardFromToolBlock(b map[string]json.RawMessage) (map[string]json.RawMessage, bool) { //nolint:gocognit,gocyclo // many independent branches; splitting would scatter the shared validation flow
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
func confirmCardFromToolBlock(b map[string]json.RawMessage) (map[string]json.RawMessage, bool) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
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
		//
		// The old approval block's output was only ever "Approved…" or
		// "Cancelled…". Any other text recorded no decision, so the card is
		// migrated as cancelled — an answered card whose chosen option nobody
		// can name would read as a decision the user made. (Guessing from
		// allowID/denyID is not an alternative: the first kind-less option
		// counts as allow, so allowID is almost always set and the guess would
		// turn every foreign text into an approval.)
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
			card["state"] = mustJSON("cancelled")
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
