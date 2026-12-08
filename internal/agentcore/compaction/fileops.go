package compaction

import (
	"encoding/json"
	"sort"
	"strings"

	"clawbench/internal/agentcore/llm"
)

// FileOps is the cumulative record of files a conversation read and changed.
//
// It mirrors pi's CompactionDetails (readFiles / modifiedFiles): the lists are
// appended to the summary as <read-files> / <modified-files> tags, so the model
// still knows WHICH files matter after the messages that contained their
// contents have been folded away. A summary that only says "the user changed
// the parser" is much less useful than one that names the file.
type FileOps struct {
	Read     []string
	Modified []string
}

// Merge folds other into o, preserving the cumulative history. A file that was
// previously read-only and is now modified ends up only in Modified (see
// lists), which is how pi computes its two lists.
func (o *FileOps) Merge(other FileOps) {
	for _, p := range other.Read {
		o.Read = appendUnique(o.Read, p)
	}
	for _, p := range other.Modified {
		o.Modified = appendUnique(o.Modified, p)
	}
}

// ExtractFileOps collects the read/write/edit targets from tool calls.
//
// Only these three tool names are tracked, exactly like pi: bash can touch
// arbitrary files through a command string, and guessing paths out of a shell
// line produces wrong entries, which are worse than a missing one.
func ExtractFileOps(messages []llm.Message) FileOps {
	var ops FileOps
	for _, m := range messages {
		for _, p := range m.Parts {
			if p.ToolCall == nil {
				continue
			}
			path := toolCallPath(p.ToolCall.Arguments)
			if path == "" {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(p.ToolCall.Name)) {
			case "read":
				ops.Read = appendUnique(ops.Read, path)
			case "write", "edit":
				ops.Modified = appendUnique(ops.Modified, path)
			}
		}
	}
	return ops
}

// toolCallPath reads the "path" argument of a tool call.
//
// A malformed blob yields "" rather than an error: a summary must never fail
// because one stored argument is not valid JSON.
func toolCallPath(args string) string {
	var payload struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(args), &payload); err != nil {
		return ""
	}
	return strings.TrimSpace(payload.Path)
}

const (
	readFilesOpen      = "<read-files>"
	readFilesClose     = "</read-files>"
	modifiedFilesOpen  = "<modified-files>"
	modifiedFilesClose = "</modified-files>"
)

// ParseFileOps reads the file lists a previous summary carries.
//
// The previous summary is the ONLY place earlier compactions recorded their
// files, so a new summary must start from it to stay cumulative.
func ParseFileOps(summary string) FileOps {
	var ops FileOps
	if files, ok := parseFileBlock(summary, readFilesOpen, readFilesClose); ok {
		ops.Read = append(ops.Read, files...)
	}
	if files, ok := parseFileBlock(summary, modifiedFilesOpen, modifiedFilesClose); ok {
		ops.Modified = append(ops.Modified, files...)
	}
	return ops
}

// parseFileBlock extracts the non-empty lines between two tags.
func parseFileBlock(text, open, closeTag string) ([]string, bool) {
	start := strings.Index(text, open)
	if start < 0 {
		return nil, false
	}
	rest := text[start+len(open):]
	end := strings.Index(rest, closeTag)
	if end < 0 {
		return nil, false
	}
	var out []string
	for _, line := range strings.Split(rest[:end], "\n") {
		if p := strings.TrimSpace(line); p != "" {
			out = append(out, p)
		}
	}
	return out, true
}

// StripFileOps removes the file-list tags from a summary.
//
// The model may echo the previous summary's tags (the update prompt asks it to
// preserve context), but the authoritative lists are rebuilt by the caller.
// Keeping the echoed copy would duplicate every path on each compaction.
func StripFileOps(summary string) string {
	out := stripFileBlock(summary, readFilesOpen, readFilesClose)
	out = stripFileBlock(out, modifiedFilesOpen, modifiedFilesClose)
	return strings.TrimSpace(out)
}

func stripFileBlock(text, open, closeTag string) string {
	for {
		start := strings.Index(text, open)
		if start < 0 {
			return text
		}
		rest := text[start+len(open):]
		end := strings.Index(rest, closeTag)
		if end < 0 {
			// An unclosed block can only be model output: the blocks this code
			// appends are always closed. Leaving it would make the newly
			// appended block the SECOND <read-files> in the text, and the next
			// parse would read the wrong (unterminated) region. Cut it to the
			// end; the authoritative lists are re-appended below.
			return strings.TrimRight(text[:start], "\n")
		}
		text = text[:start] + rest[end+len(closeTag):]
	}
}

// AppendFileOps adds the cumulative file lists to a summary.
//
// It is appended by CODE, not asked of the model: the model may forget a file
// or write the tag in a slightly different shape, and a missing path silently
// loses context.
func AppendFileOps(summary string, ops FileOps) string {
	readOnly, modified := ops.lists()
	var sections []string
	if len(readOnly) > 0 {
		sections = append(sections,
			readFilesOpen+"\n"+strings.Join(readOnly, "\n")+"\n"+readFilesClose)
	}
	if len(modified) > 0 {
		sections = append(sections,
			modifiedFilesOpen+"\n"+strings.Join(modified, "\n")+"\n"+modifiedFilesClose)
	}
	body := strings.TrimSpace(summary)
	if len(sections) == 0 {
		return body
	}
	if body == "" {
		return strings.Join(sections, "\n\n")
	}
	return body + "\n\n" + strings.Join(sections, "\n\n")
}

// lists returns the two rendered lists, sorted and deduplicated, with files
// that were also modified removed from the read-only list (pi's rule: a file
// appears under exactly one heading).
func (o FileOps) lists() (readOnly, modified []string) {
	modified = sortedUnique(o.Modified)
	seen := make(map[string]bool, len(modified))
	for _, p := range modified {
		seen[p] = true
	}
	for _, p := range sortedUnique(o.Read) {
		if !seen[p] {
			readOnly = append(readOnly, p)
		}
	}
	return readOnly, modified
}

func sortedUnique(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, p := range in {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func appendUnique(list []string, value string) []string {
	for _, existing := range list {
		if existing == value {
			return list
		}
	}
	return append(list, value)
}
