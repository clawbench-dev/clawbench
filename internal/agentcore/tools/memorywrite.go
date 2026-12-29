package tools

import (
	"encoding/json"
	"fmt"
	"strings"

	"clawbench/internal/model"
)

// memory_write — the ONE way the self-improvement loop may change memory.
//
// It is the memory half of skill_write, and it exists for the same reason: the
// rules that keep a memory trustworthy (a quote, a subject, a length, a secret
// filter, a per-scope cap) are all enforced in code today. Handing the agent the
// ordinary file tools would put a JSON file behind those rules and let it write
// whatever shape it liked.
//
// This package is a leaf: it cannot import the memory store. So the store is
// reached through MemoryStore below, which the self-improve package implements.
// What lives here is the CONTRACT — the tool schema, the argument validation
// that needs no store, and the refusals.
const (
	toolMemoryWriteName = "memory_write"
	argSubject          = "subject"
	argKind             = "kind"
	argQuote            = "quote"
	argMessageID        = "message_id"
	argAction           = "action"
	argID               = "id"

	// memoryContentRunes is the cap on one memory sentence (design 7.2). A
	// memory is injected into every prompt, so it stays one short statement.
	memoryContentRunes = model.MaxMemoryContentRunes
	// memorySubjectRunes caps the stable topic phrase.
	memorySubjectRunes = model.MaxMemorySubjectRunes

	// memoryWriteActions: add (or replace the same-subject entry), archive,
	// confirm (the same thing said again).
	memoryActionAdd     = "add"
	memoryActionArchive = "archive"
	memoryActionConfirm = "confirm"
)

// MemoryFact is one memory the tool proposes to store. It mirrors the memory
// store's own entry fields, minus everything the store fills in (id, version,
// snapshot).
type MemoryFact struct {
	Scope     string
	ProjectID int64
	Kind      string
	Subject   string
	Content   string
	// SessionID / MessageID / Quote are the SOURCE of the memory: which
	// conversation, which message, and the words it came from. A memory without
	// a quote cannot be checked by a human later, which is why the store demands
	// it.
	SessionID string
	MessageID int64
	Quote     string
	// Confidence is "fact" or "guess".
	Confidence string
}

// MemoryStore is what the tool needs from the memory package. Implemented in
// internal/selfimprove.
//
// Every method returns a human-readable refusal on failure — the tool shows it
// to the model verbatim, which is how the model learns what to change.
type MemoryStore interface {
	// Add writes one memory: a new subject appends, the same subject replaces.
	// Returns the entry's id.
	Add(fact MemoryFact) (string, error)
	// Archive takes one entry out of injection (never deletes). id names it.
	// reason is recorded on the entry: it is how a memory that the self-check
	// took back stays visible ("withdrawn: contradicts an existing entry")
	// instead of quietly disappearing.
	Archive(scope string, projectID int64, id, reason string) error
	// Confirm records that this conversation said the same thing again: the
	// entry's confirmation count goes up and the quote becomes one more source.
	// The content is NOT touched, and nothing is queued for review.
	//
	// sessionID identifies the conversation; a source already recorded for that
	// session+message is not counted twice (a retried pass cannot inflate it).
	Confirm(scope string, projectID int64, id, sessionID, quote string, messageID int64) error
	// List returns the live entries of a scope, one line each, for the model to
	// read before it writes (the memory half of "read before write").
	List(scope string, projectID int64) ([]string, error)
	// Check refuses a fact the store itself will not take (capacity, a secret in
	// the text). It runs BEFORE Add so the refusal names the store's own reason
	// rather than a write failure.
	Check(fact MemoryFact) error
	// Subject returns the entry's subject (its title) for one id, so the
	// confirmation card can name the entry being archived instead of showing
	// only its id. A miss returns false and the card degrades to the id.
	Subject(scope string, projectID int64, id string) (string, bool)
}

// MemoryWriteTool writes or archives one memory.
type MemoryWriteTool struct {
	Store MemoryStore
	// Scope / ProjectID are the scope this turn writes into. They are NOT model
	// arguments: a run works on one conversation in one project, and letting the
	// model pick "global" would let a single conversation rewrite every project.
	Scope     string
	ProjectID int64
	// SessionID is the conversation this run is reading; it becomes the memory's
	// source.
	SessionID string
}

func (MemoryWriteTool) Name() string { return toolMemoryWriteName }

func (MemoryWriteTool) Snippet() string { return "Add, confirm or archive a memory (memory_write)" }

func (MemoryWriteTool) Guidelines() []string {
	return []string{
		"Use memory_write for anything a later session should know; never edit a memory file with the file tools.",
		"Every memory needs a quote: the user's own words from the message it came from. Without one it is refused.",
		"One sentence, 80 characters at most: a memory is repeated in every prompt.",
		"Check the existing memories first (memory_write with action=list): the same subject is replaced, not added twice, and anything there that no longer holds gets deleted (action=archive).",
		"A memory marked pinned was locked by the user: do not archive it and do not replace its content — skip it.",
		"The same thing said again is action=confirm (count +1, content unchanged), not another add.",
		"Do NOT store what code, AGENTS.md or docs/spec already answers (file paths, field values, component names, UI styles), one-off implementation decisions (a card's layout/colour/button shape, a field's wording), or a convention the docs already state. Test: still true next month, and a new session cannot know it without reading the code.",
	}
}

func (MemoryWriteTool) Spec() Spec {
	return Spec{
		Name: toolMemoryWriteName,
		Description: "Write or archive a memory — a fact about the user, the project or the environment that a later session should know. " +
			"action=add stores one memory (the same subject replaces, a new subject appends); " +
			"action=list shows what is already stored; action=archive takes one entry out of the prompt; " +
			"action=confirm records that this conversation said the same thing again (the entry's count goes up, its content is not touched). " +
			"Every memory carries a quote from the conversation and is one sentence of at most " +
			fmt.Sprintf("%d characters.", memoryContentRunes),
		Parameters: map[string]any{
			schemaType: schemaObject,
			schemaProperties: map[string]any{
				argAction: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "add (default), list, archive, or confirm (the same thing said again).",
				},
				argKind: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "preference (how the user wants things), fact (a fixed convention of this project), or environment (what this machine has).",
				},
				argSubject: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "A stable short topic (for example \"test command\"). Same subject = same memory, so reuse the topic of an existing entry when it says the same thing.",
				},
				"content": map[string]any{
					schemaType:        schemaString,
					schemaDescription: fmt.Sprintf("One sentence stating the memory, at most %d characters. It must stand on its own without the conversation.", memoryContentRunes),
				},
				argQuote: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "The user's own words from the message this came from, quoted verbatim.",
				},
				argMessageID: map[string]any{
					schemaType:        schemaInteger,
					schemaDescription: "The message id the quote comes from, as printed in the transcript.",
				},
				argID: map[string]any{
					schemaType:        schemaString,
					schemaDescription: "For archive: the id of the entry to take out of the prompt (from action=list).",
				},
				"reason": map[string]any{
					schemaType:        schemaString,
					schemaDescription: "For archive: why this memory is being deleted. Before writing, read the existing memories (action=list) and archive any that no longer hold — contradicts another entry, outdated, or a wrong sentence — with the note here. The note is kept on the entry.",
				},
			},
			schemaRequired: []string{argAction},
		},
	}
}

type memoryWriteArgs struct {
	Action    string `json:"action"`
	Kind      string `json:"kind"`
	Subject   string `json:"subject"`
	Content   string `json:"content"`
	Quote     string `json:"quote"`
	MessageID int64  `json:"message_id"`
	ID        string `json:"id"`
	// Reason is why this entry is being deleted: the review agent writes it
	// when it archives an existing memory it found no longer true. The note is
	// stored on the entry so the deletion is visible, not silent.
	Reason string `json:"reason"`
}

func (t MemoryWriteTool) Run(env Env, raw json.RawMessage) Result {
	if t.Store == nil {
		return Result{Text: "记忆存储未就绪（自我提升的数据目录没有初始化）。", IsError: true}
	}
	var args memoryWriteArgs
	if err := decodeArgs(raw, &args); err != nil {
		return Result{Text: err.Error(), IsError: true}
	}
	action := strings.TrimSpace(args.Action)
	if action == "" {
		action = memoryActionAdd
	}
	switch action {
	case memoryActionAdd:
		return t.add(env, args)
	case "list":
		return t.list()
	case memoryActionArchive:
		return t.archive(env, args)
	case memoryActionConfirm:
		return t.confirm(env, args)
	default:
		return Result{
			Text:    fmt.Sprintf("unknown action %q: use add, list, archive or confirm.", action),
			IsError: true,
		}
	}
}

func (t MemoryWriteTool) list() Result {
	lines, err := t.Store.List(t.Scope, t.ProjectID)
	if err != nil {
		return Result{Text: fmt.Sprintf("读取已有记忆失败：%v", err), IsError: true}
	}
	if len(lines) == 0 {
		return Result{Text: "还没有已经生效的记忆。", Display: "0 memories"}
	}
	return Result{
		Text:    strings.Join(lines, "\n"),
		Display: fmt.Sprintf("%d memories", len(lines)),
	}
}

func (t MemoryWriteTool) add(env Env, args memoryWriteArgs) Result {
	subject := strings.TrimSpace(args.Subject)
	content := strings.TrimSpace(args.Content)
	quote := strings.TrimSpace(args.Quote)
	if subject == "" {
		return Result{Text: "subject is required: a stable short topic for this memory.", IsError: true}
	}
	if content == "" {
		return Result{Text: "content is required: the sentence this memory states.", IsError: true}
	}
	if quote == "" {
		// The store demands a source, and the quote is the part a human can
		// check. Refusing here (rather than in the store) lets the message tell
		// the model to go back and quote the user.
		return Result{
			Text:    "quote is required: the user's own words from the message this memory came from. Without it the memory cannot be checked later.",
			IsError: true,
		}
	}
	if n := len([]rune(subject)); n > memorySubjectRunes {
		return Result{
			Text:    fmt.Sprintf("subject is %d characters, over the %d-character limit for a topic.", n, memorySubjectRunes),
			IsError: true,
		}
	}
	if n := len([]rune(content)); n > memoryContentRunes {
		return Result{
			Text: fmt.Sprintf("content is %d characters, over the %d-character limit. "+
				"A memory is injected into every prompt, so it stays one short sentence: cut it down.",
				n, memoryContentRunes),
			IsError: true,
		}
	}
	fact := MemoryFact{
		Scope:      t.Scope,
		ProjectID:  t.ProjectID,
		Kind:       strings.TrimSpace(args.Kind),
		Subject:    subject,
		Content:    content,
		SessionID:  t.SessionID,
		MessageID:  args.MessageID,
		Quote:      quote,
		Confidence: "fact",
	}
	// The store's own rules (capacity, secrets) run first so the model gets the
	// store's reason rather than a write error.
	if err := t.Store.Check(fact); err != nil {
		return Result{Text: err.Error(), IsError: true}
	}
	if err := env.confirmChange(toolMemoryWriteName, "写入记忆",
		fmt.Sprintf("主题：%s\n\n内容：%s\n\n原话：%s", subject, content, clipText(quote, confirmDetailMaxRunes))); err != nil {
		return Result{Text: "写入记忆未获用户确认：" + err.Error(), IsError: true}
	}
	id, err := t.Store.Add(fact)
	if err != nil {
		return Result{Text: err.Error(), IsError: true}
	}
	return Result{
		// The id goes in the TEXT: the self-check may need to take this very
		// entry back (action=archive needs its id), and Display is for the card,
		// not for the model.
		Text:    fmt.Sprintf("已记住 %s：%s（主题「%s」）。", id, content, subject),
		Display: id,
	}
}

func (t MemoryWriteTool) archive(env Env, args memoryWriteArgs) Result {
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return Result{Text: "id is required for archive: take it from memory_write action=list.", IsError: true}
	}
	reason := strings.TrimSpace(args.Reason)
	if reason == "" {
		reason = "（未说明原因）"
	}
	target := "记忆 " + id
	if t.Store != nil {
		if subject, ok := t.Store.Subject(t.Scope, t.ProjectID, id); ok && subject != "" {
			target = fmt.Sprintf("记忆「%s」（%s）", subject, id)
		}
	}
	if err := env.confirmChange(toolMemoryWriteName, "删除记忆",
		fmt.Sprintf("%s\n\n原因：%s", target, clipText(reason, confirmDetailMaxRunes))); err != nil {
		return Result{Text: "删除记忆未获用户确认：" + err.Error(), IsError: true}
	}
	if err := t.Store.Archive(t.Scope, t.ProjectID, id, strings.TrimSpace(args.Reason)); err != nil {
		return Result{Text: err.Error(), IsError: true}
	}
	return Result{Text: fmt.Sprintf("已把记忆 %s 移出提示词（不是删除，能恢复）。", id), Display: id}
}

// confirm records that this conversation said the same thing again: the
// entry's confirmation count goes up and the quote becomes one more source.
//
// The wording matters — the model has to tell "I am restating this" apart from
// "this is new" (add) and "this is different" (add replaces the same subject).
// A confirmation changes NO content: a memory that turned out wrong is a
// revise, not a confirm.
func (t MemoryWriteTool) confirm(env Env, args memoryWriteArgs) Result {
	id := strings.TrimSpace(args.ID)
	if id == "" {
		return Result{Text: "id is required for confirm: take it from memory_write action=list.", IsError: true}
	}
	quote := strings.TrimSpace(args.Quote)
	if quote == "" {
		// Same reason as add: a confirmation is one more source, and a source
		// a human cannot check is not worth recording.
		return Result{
			Text:    "quote is required for confirm: the user's own words from the message that said it again.",
			IsError: true,
		}
	}
	if err := env.confirmChange(toolMemoryWriteName, "确认记忆",
		fmt.Sprintf("记忆 %s\n\n原话：%s", id, clipText(quote, confirmDetailMaxRunes))); err != nil {
		return Result{Text: "确认记忆未获用户确认：" + err.Error(), IsError: true}
	}
	if err := t.Store.Confirm(t.Scope, t.ProjectID, id, t.SessionID, quote, args.MessageID); err != nil {
		return Result{Text: err.Error(), IsError: true}
	}
	return Result{Text: fmt.Sprintf("已确认记忆 %s：又见到一次。", id), Display: id}
}
