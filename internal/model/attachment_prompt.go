package model

import (
	"fmt"
	"sort"
	"strings"
)

// This file owns the ONE classification of attachments into prompt prefixes.
//
// It lives in model because BOTH internal/handler and internal/service build
// prompts from []FileEntry, and they cannot import each other (handler already
// imports service, so service importing handler would be a cycle). Keeping a
// copy in each package is what let the two drift: one path dropped URL
// attachments entirely, the other rendered the URL's human label as a local
// file path. Any new prompt-building path must call these helpers rather than
// reimplementing the loop.

// FileEntryLabel returns a prompt label for a FileEntry, appending line info
// when present: "path", "path:10", or "path:10-20".
//
// Line info is what lets the AI focus on a region of a large file, so it must
// be preserved — the deprecated PathsFromFileEntries drops it.
func FileEntryLabel(f FileEntry) string {
	if f.StartLine > 0 && f.EndLine > 0 && f.StartLine != f.EndLine {
		return fmt.Sprintf("%s:%d-%d", f.Path, f.StartLine, f.EndLine)
	}
	if f.StartLine > 0 {
		return fmt.Sprintf("%s:%d", f.Path, f.StartLine)
	}
	return f.Path
}

// AttachmentPromptParts classifies attachments into the buckets the prompt
// prefixer needs.
type AttachmentPromptParts struct {
	// FileLabels are "path", "path:10" or "path:10-20".
	FileLabels []string
	// DirPaths are directories attached as context.
	DirPaths []string
	// URLs are external addresses (Kind == "url"). They are NOT filesystem
	// paths: prefixing one as [Current file]/[User uploaded] hands the AI a
	// path that does not exist. The address itself must still reach the
	// prompt, or the AI has no way to reach the referenced item.
	URLs []string
	// Quotes are quoted snippets (Kind == "quote"). They are RENDERED BLOCKS,
	// not paths: the quoted text and the user's annotation must reach the
	// prompt verbatim, or the AI sees an annotation about content it cannot
	// read. Kept in their own bucket so a quote's Path is never emitted as a
	// [User uploaded ...] file label.
	Quotes []QuotePrompt
	// Items are structured items dragged in from a hosted app (Kind ==
	// "item"). Also rendered blocks: an item has no Path at all, and its
	// pictures live in Images rather than in Path, so no other bucket can
	// carry them.
	Items []ItemPrompt
}

// QuotePrompt is one quote entry reduced to what the prompt renderer needs.
type QuotePrompt struct {
	// Label identifies the source: "path", "path:10-20" for a file quote, or
	// the forge/chat label the client supplied. Empty for an unlabeled quote.
	Label string
	// Language is the fence info string's language prefix (may be empty).
	Language string
	// Note is the user's annotation.
	Note string
	// Text is the quoted content, verbatim. EMPTY for a whole-file or
	// whole-issue quote: those reference the object rather than inlining it, so
	// the prompt carries the path/address and the AI reads it itself. A quote
	// with empty Text must NOT render a fence — an empty code block is noise
	// and would misrepresent "reference this file" as "here is its content".
	Text string
	// URL is the external address for a forge-sourced quote (empty otherwise).
	// Without it the prompt names an issue/PR the AI cannot reach.
	URL string
	// StartLine/EndLine are 1-based file lines, 0 when not applicable.
	StartLine int
	EndLine   int
	// Locators are the machine keys that let the AI (and the client's jump
	// handler) find the origin. They are emitted in the header's parenthetical
	// group; the human-readable name stays in Label.
	//
	// An open bag for the same reason as FileEntry.Locators: one field per
	// source meant every new source touched this struct, the classifier, the
	// renderer and the client's mirror. Keys are the prompt vocabulary itself
	// ("commit", "task", "dir", …), so `Locators["task"] = "12"` renders as
	// `task: 12`.
	Locators map[string]string
}

// ItemPrompt is one item entry reduced to what the prompt renderer needs.
type ItemPrompt struct {
	// Title is the item's name as the app supplied it ("把导出功能补上").
	Title string
	// Subtitle is the app's one-line label ("待办 · 未完成"). May be empty.
	Subtitle string
	// Text is the item's own content, verbatim. May be empty: an item can be
	// nothing but a picture.
	Text string
	// Images are the picture paths that belong to this item, already resolved
	// to absolute paths inside the project so the AI can open them itself.
	Images []string
}

// ClassifyAttachments splits entries into prompt buckets. excludePaths holds
// paths already carried by the legacy filePaths channel; those are skipped so
// the same path is not prefixed twice.
//
// A nil excludePaths is valid and means "exclude nothing".
func ClassifyAttachments(entries []FileEntry, excludePaths map[string]struct{}) AttachmentPromptParts {
	var parts AttachmentPromptParts
	for _, f := range entries {
		// Quotes are checked BEFORE excludePaths: a quote's Path is a label
		// that may coincide with an attached file's path, and skipping it
		// there would silently drop the quoted text from the prompt.
		if f.IsQuote() {
			parts.Quotes = append(parts.Quotes, QuotePrompt{
				Label:     f.Path,
				Language:  f.Language,
				Note:      f.Note,
				Text:      f.Text,
				URL:       f.URL,
				StartLine: f.StartLine,
				EndLine:   f.EndLine,
				// Copied whole: a new locator key needs no change here.
				Locators: f.Locators,
			})
			continue
		}
		if f.IsItem() {
			// Checked before excludePaths for the same reason as quotes: an
			// item has no path, and skipping it there would drop its text and
			// its pictures from the prompt entirely.
			parts.Items = append(parts.Items, ItemPrompt{
				Title:    f.Title,
				Subtitle: f.Subtitle,
				Text:     f.Text,
				Images:   f.Images,
			})
			continue
		}
		if f.IsURL() {
			parts.URLs = append(parts.URLs, f.URL)
			continue
		}
		if _, exists := excludePaths[f.Path]; exists {
			continue // already covered by the filePaths channel
		}
		if f.IsDir {
			parts.DirPaths = append(parts.DirPaths, f.Path)
		} else {
			parts.FileLabels = append(parts.FileLabels, FileEntryLabel(f))
		}
	}
	return parts
}

// ReferencedLinkPrefix is the machine header for an external-link attachment.
//
// Exported so the session-title stripper (internal/handler) and any test can
// reference the exact string instead of duplicating a literal that could drift.
const ReferencedLinkPrefix = "[Referenced external link: "

// QuotePromptPrefix is the machine header for a quoted-snippet attachment.
//
// It opens a numbered envelope, e.g. "[Quote 1/3] /src/a.go:3". The number and
// total are what make consecutive quotes visually separable: blank lines alone
// were used at every structural boundary (between quotes, between a header and
// its note, between a note and the content), so the AI could not tell from the
// layout where one quote ended and the next began.
//
// Exported so the session-title stripper (internal/handler) can reference the
// exact string instead of duplicating a literal that could drift — a header
// with no strip rule would become the session title.
const QuotePromptPrefix = "[Quote "

// QuoteNotePrefix labels a quote's annotation.
//
// The annotation used to be emitted as a bare line, which read as a stray
// sentence — or as part of the quoted content. The label states that it belongs
// to the quote above it.
const QuoteNotePrefix = "[Note] "

// ItemPromptPrefix is the machine header for an item dragged in from a hosted
// app, opening a numbered envelope: "[Item 1/2] 把导出功能补上 (待办 · 未完成)".
//
// Exported for the same reason as QuotePromptPrefix: it must be registered in
// clientInjectedStripRules, or the header becomes the session title.
const ItemPromptPrefix = "[Item "

// ItemImagesPrefix labels an item's picture list.
//
// Its own constant (and its own strip rule) because it sits on a SEPARATE line
// from the header, and stripToNewline consumes exactly one line: without a rule
// of its own this line would leak into a derived session title.
const ItemImagesPrefix = "[Images: "

// locatorKeyOrder is the canonical rendering order for known locator keys.
//
// Most-specific first, with `dir` last: it is the widest handle, and the header
// stays readable when the specific id leads.
//
// Order must be STABLE, not map iteration order: the same quote rendered twice
// has to produce byte-identical prompt text. Tests pin exact prompt strings, and
// the session-title derivation reads this line — a shuffling header would make
// both flaky in a way that looks like a model problem.
//
// Keys NOT listed here still render (the bag is open by design); they are
// appended afterwards in sorted order, so an unknown key is deterministic too.
var locatorKeyOrder = []string{
	"commit",
	"task",
	"todo",
	"workflow",
	"session",
	"message",
	"execution",
	"meeting",
	"mail",
	"dir",
}

// quoteSourceKeys renders the machine-readable source locators for a quote, in
// a stable order, as "key: value" pairs. Empty when the quote has none.
//
// These are what let the AI reach the origin rather than merely knowing a
// human-readable name: "每日构建" is not addressable, "task: 12" is. They are
// the same keys the client uses to jump, so the AI and the UI agree on what
// identifies a source.
func quoteSourceKeys(q QuotePrompt) []string {
	if len(q.Locators) == 0 {
		return nil
	}
	keys := make([]string, 0, len(q.Locators))
	seen := make(map[string]bool, len(q.Locators))
	emit := func(name string) {
		v := strings.TrimSpace(q.Locators[name])
		if v == "" {
			return
		}
		seen[name] = true
		keys = append(keys, name+": "+v)
	}
	for _, name := range locatorKeyOrder {
		emit(name)
	}
	// Anything the client invented that this build does not know about still
	// reaches the AI — that is the point of an open bag. Sorted so the output
	// stays deterministic.
	extra := make([]string, 0, len(q.Locators))
	for name := range q.Locators {
		if !seen[name] {
			extra = append(extra, name)
		}
	}
	sort.Strings(extra)
	for _, name := range extra {
		emit(name)
	}
	return keys
}

// quoteHeader renders a quote's header line, e.g.
//
//	[Quote 1/3] /src/a.go:10-20
//	[Quote 2/3] acme/widgets#7 (https://github.com/acme/widgets/issues/7)
//	[Quote 1/2] 每日构建 (#12) (task: 12)
//	[Quote 2/2] 修复登录 (session: sess-abc, message: 42)
//
// index/total number the envelope. They are what separates consecutive quotes
// now that the same blank-line separator is used at every structural boundary
// (between quotes, between a header and its note, between a note and the
// content) — without them the AI had no cue for where one quote ended.
//
// The address is included for forge quotes: without it the AI knows an
// issue/PR was referenced but has no way to reach it. Source locators (commit,
// task, session, message, execution) join it in the same parenthetical group,
// comma-separated, so the AI can address the origin too.
//
// Everything stays on ONE line so the session-title stripper's stripToNewline
// rule consumes the whole header (a second line would leak into the derived
// title).
//
// The parenthetical group is emitted ONLY when it has content, so a plain file
// quote stays as short as it can be.
func quoteHeader(q QuotePrompt, index, total int) string {
	label := q.Label
	if q.StartLine > 0 && q.EndLine > 0 && q.StartLine != q.EndLine {
		label = fmt.Sprintf("%s:%d-%d", q.Label, q.StartLine, q.EndLine)
	} else if q.StartLine > 0 {
		label = fmt.Sprintf("%s:%d", q.Label, q.StartLine)
	}
	var detail []string
	if q.URL != "" {
		detail = append(detail, q.URL)
	}
	detail = append(detail, quoteSourceKeys(q)...)
	if len(detail) > 0 {
		label = fmt.Sprintf("%s (%s)", label, strings.Join(detail, ", "))
	}
	return fmt.Sprintf("%s%d/%d] %s", QuotePromptPrefix, index, total, label)
}

// RenderQuoteBlock renders one quote's content as a fenced block whose fence
// info string carries the language, source label and optional line range.
//
// This is the only place the quoted CONTENT is rendered, and the fence is
// deliberately left alone by the envelope change: it is the channel the AI
// reads the content through, and its shape is depended on elsewhere.
func RenderQuoteBlock(q QuotePrompt) string {
	langPrefix := ":"
	if q.Language != "" {
		langPrefix = q.Language + ":"
	}
	lineSuffix := ""
	switch {
	case q.StartLine > 0 && q.EndLine > 0 && q.StartLine != q.EndLine:
		lineSuffix = fmt.Sprintf(":%d-%d", q.StartLine, q.EndLine)
	case q.StartLine > 0:
		lineSuffix = fmt.Sprintf(":%d", q.StartLine)
	}
	return fmt.Sprintf("```%s%s%s\n%s\n```", langPrefix, q.Label, lineSuffix, q.Text)
}

// itemHeader renders an item's header line, e.g.
//
//	[Item 1/2] 把导出功能补上 (待办 · 未完成)
//
// The title falls back to the item's first text line when the app supplied
// none, so an unnamed item is still recognizable instead of reaching the AI as
// an empty bracket. Everything stays on ONE line: the session-title stripper
// consumes exactly one line per rule.
func itemHeader(it ItemPrompt, index, total int) string {
	label := strings.TrimSpace(it.Title)
	if label == "" {
		label = firstLine(it.Text)
	}
	if label == "" {
		label = "(untitled)"
	}
	if sub := strings.TrimSpace(it.Subtitle); sub != "" {
		label = fmt.Sprintf("%s (%s)", label, sub)
	}
	return fmt.Sprintf("%s%d/%d] %s", ItemPromptPrefix, index, total, label)
}

// firstLine returns the first non-empty line of s, trimmed.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}

// ApplyAttachmentPrefixes prepends the attachment headers to the prompt.
//
// Every header is a single line so the session-title stripper can drop it with
// its stripToNewline rule; a new header MUST be registered in
// clientInjectedStripRules (internal/handler/session_resume.go) or it would be
// mistaken for the user's own words when deriving a session title.
//
// Quotes are APPENDED (not prepended): they are the subject of the message and
// the user's own words lead, matching the pre-refactor
// buildMultiQuoteMessage ordering ("prompt\n\nnote\n\nfence"). This is a
// deliberate unification — the composer flow used to put the block first.
func ApplyAttachmentPrefixes(prompt string, filePaths, dirPaths []string, parts AttachmentPromptParts) string {
	if len(filePaths) > 0 {
		prompt = fmt.Sprintf("[Current file: %s]\n%s", strings.Join(filePaths, ", "), prompt)
	}
	if len(dirPaths) > 0 {
		prompt = fmt.Sprintf("[Current directory: %s]\n%s", strings.Join(dirPaths, ", "), prompt)
	}
	if len(parts.FileLabels) > 0 {
		prompt = fmt.Sprintf("[User uploaded %d file(s): %s]\n%s", len(parts.FileLabels), strings.Join(parts.FileLabels, ", "), prompt)
	}
	if len(parts.DirPaths) > 0 {
		prompt = fmt.Sprintf("[Current directory: %s]\n%s", strings.Join(parts.DirPaths, ", "), prompt)
	}
	// Prepended last so the link leads the attachment block — it is the subject
	// of the message when the user quoted an issue/PR.
	if len(parts.URLs) > 0 {
		prompt = fmt.Sprintf("%s%s]\n%s", ReferencedLinkPrefix, strings.Join(parts.URLs, ", "), prompt)
	}
	// Appended after everything, including the user's own words.
	//
	// Each quote is wrapped in a NUMBERED envelope ("[Quote i/n] …") and its
	// annotation is labeled ("[Note] …"). Both exist because the same blank
	// line separates every structural boundary here — between quotes, between a
	// header and its note, and between a note and the content — so the layout
	// alone gave no cue for where one quote ended and the next began, and a bare
	// annotation line read as either a stray sentence or part of the content.
	if len(parts.Quotes) > 0 {
		prompt = appendQuoteBlocks(prompt, parts.Quotes)
	}
	// Items last: they are the subject of the message like quotes are, and the
	// numbered envelope keeps consecutive items separable.
	if len(parts.Items) > 0 {
		prompt = appendItemBlocks(prompt, parts.Items)
	}
	return prompt
}

// appendQuoteBlocks renders every quote under a numbered envelope.
//
// Each quote is wrapped in a NUMBERED envelope ("[Quote i/n] …") and its
// annotation is labeled ("[Note] …"). Both exist because the same blank line
// separates every structural boundary here — between quotes, between a header
// and its note, and between a note and the content — so the layout alone gave
// no cue for where one quote ended and the next began, and a bare annotation
// line read as either a stray sentence or part of the content.
func appendQuoteBlocks(prompt string, quotes []QuotePrompt) string {
	var b strings.Builder
	b.WriteString(prompt)
	total := len(quotes)
	for i, q := range quotes {
		// Separate only when something precedes it — a quote-only message must
		// not open with blank lines, or the title stripper's trim would be doing
		// load-bearing work it was not written for.
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(quoteHeader(q, i+1, total))
		if note := strings.TrimSpace(q.Note); note != "" {
			b.WriteString("\n")
			b.WriteString(QuoteNotePrefix)
			b.WriteString(note)
		}
		// A fence only when there IS quoted content. A whole-file or
		// whole-issue quote references the object instead of inlining it, so it
		// emits the path/address above and nothing else — an empty fence would
		// be noise and would misrepresent "reference this file" as "here is its
		// (empty) content".
		if q.Text != "" {
			b.WriteString("\n\n")
			b.WriteString(RenderQuoteBlock(q))
		}
	}
	return b.String()
}

// appendItemBlocks renders every dragged-in item under a numbered envelope.
func appendItemBlocks(prompt string, items []ItemPrompt) string {
	var b strings.Builder
	b.WriteString(prompt)
	total := len(items)
	for i, it := range items {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(itemHeader(it, i+1, total))
		// The pictures are named as PATHS on their own line: that is the handle
		// the AI opens them with, and a comma-joined list inside the header
		// would blur with the title.
		if len(it.Images) > 0 {
			b.WriteString("\n")
			b.WriteString(ItemImagesPrefix)
			b.WriteString(strings.Join(it.Images, ", "))
			b.WriteString("]")
		}
		if body := strings.TrimSpace(it.Text); body != "" {
			b.WriteString("\n\n")
			b.WriteString(body)
		}
	}
	return b.String()
}

// HasAttachmentEntries reports whether any attachment entry was supplied.
// It is the single definition of "this message carries attachments", used to
// gate the media-handling rules injection.
//
// Quote-only and item-only messages are NOT counted. Both DO reference
// something concrete (a file, an issue/PR, a todo with a screenshot), but they
// are an explicit "look at this" from the user, whereas the media rules exist
// to stop the AI from reading media files on an ambiguous request — so
// injecting them here would contradict the attachment itself.
func HasAttachmentEntries(entries []FileEntry) bool {
	for _, f := range entries {
		if !f.IsQuote() && !f.IsItem() {
			return true
		}
	}
	return false
}
