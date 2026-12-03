package dingtalk

import (
	"archive/zip"
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"clawbench/internal/push/common"

	"github.com/google/uuid"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

const (
	// segMaxRunes bounds one DingTalk markdown segment. sampleMarkdown accepts
	// ~20000 bytes, but a card that tall is unreadable on a phone; 3200 runes
	// (~9.6 KB of CJK) is the balance between message count and scroll.
	segMaxRunes = 3200
	// segMaxCount bounds how many text segments one logical message may become
	// before the remainder is delivered as a file instead of continuing to
	// flood the chat.
	segMaxCount = 6
	// segSendDelay spaces consecutive segment sends. DingTalk publishes no
	// explicit per-minute cap for robot single-chat messages; a conservative
	// gap avoids tripping send.too.fast on multi-subscriber fan-out.
	segSendDelay = 300 * time.Millisecond

	// tableDegradeMaxCols/Rows bound when a GFM table may be rewritten as a
	// field:value bullet list. Beyond them the aligned columns keep more
	// information in a code block than a wall of bullets.
	tableDegradeMaxCols = 3
	tableDegradeMaxRows = 10
)

// fenceMarker returns the fence marker ("```" / "~~~") when the line opens or
// closes a fenced code block, else "". Leading indentation up to 3 spaces is
// tolerated (CommonMark).
func fenceMarker(line string) string {
	t := line
	if s := strings.TrimLeft(t, " "); len(t)-len(s) <= 3 {
		t = s
	} else {
		return ""
	}
	if strings.HasPrefix(t, "```") {
		return "```"
	}
	if strings.HasPrefix(t, "~~~") {
		return "~~~"
	}
	return ""
}

// isHeading reports whether a line starts an ATX heading ("# ...").
func isHeading(line string) bool {
	t := strings.TrimLeft(line, " ")
	return strings.HasPrefix(t, "#") && len(t) > 1 && (t[1] == ' ' || t[1] == '\t')
}

// mdBlock is one atomic unit for splitting: a paragraph/list (consecutive
// non-blank lines outside fences), a heading block, or a complete fenced code
// block. paraBreak records that a blank line (or a heading cut) separated it
// from the previous block, so the renderer can re-insert the paragraph gap.
type mdBlock struct {
	lines     []string
	paraBreak bool
}

// blockRunes counts the runes a joined block occupies, including newlines.
func blockRunes(lines []string) int {
	n := 0
	for _, l := range lines {
		n += utf8.RuneCountInString(l) + 1
	}
	return n
}

// mdBlocks cuts a document into blocks with fence awareness: a fence opens a
// block that only its matching closing fence may end, so a split can never
// fall inside a code block.
func mdBlocks(text string) []mdBlock {
	var blocks []mdBlock
	var cur []string
	fence := ""
	para := false

	closeBlock := func() {
		if len(cur) > 0 {
			blocks = append(blocks, mdBlock{lines: cur, paraBreak: para})
			cur = nil
			para = false
		}
	}

	for _, line := range strings.Split(text, "\n") {
		marker := fenceMarker(line)
		if fence != "" {
			cur = append(cur, line)
			if marker == fence {
				fence = ""
				closeBlock()
			}
			continue
		}
		if marker != "" {
			closeBlock()
			fence = marker
			cur = append(cur, line)
			continue
		}
		if strings.TrimSpace(line) == "" {
			closeBlock()
			para = true
			continue
		}
		if isHeading(line) && len(cur) > 0 {
			closeBlock()
			para = true
		}
		cur = append(cur, line)
	}
	closeBlock()
	return blocks
}

// splitMarkdown breaks a markdown document into segments of at most maxRunes
// runes each. Cuts happen at block boundaries (paragraph gaps, headings,
// complete code fences); a single oversized block is split line-by-line, and a
// cut forced while a code fence is open closes the fence at the segment end
// and re-opens it (with the original info hint) at the next segment start, so
// every segment renders as self-contained markdown.
func splitMarkdown(text string, maxRunes int) []string {
	if text == "" {
		return []string{""}
	}
	if maxRunes < 32 {
		maxRunes = 32
	}

	var segs []string
	var cur []string
	curRunes := 0
	flush := func() {
		if len(cur) > 0 {
			segs = append(segs, strings.Trim(strings.Join(cur, "\n"), "\n"))
			cur = nil
			curRunes = 0
		}
	}

	for _, blk := range mdBlocks(text) {
		n := blockRunes(blk.lines)
		if n > maxRunes {
			flush()
			segs = append(segs, splitOversized(blk, maxRunes)...)
			continue
		}
		gap := 0
		if blk.paraBreak && len(cur) > 0 {
			gap = 1
		}
		if len(cur) > 0 && curRunes+gap+n > maxRunes {
			flush()
			gap = 0
		}
		if gap == 1 {
			cur = append(cur, "")
			curRunes++
		}
		cur = append(cur, blk.lines...)
		curRunes += n
	}
	flush()

	if len(segs) == 0 {
		return []string{text}
	}
	return segs
}

// splitOversized packs one oversized block into its own segments. Lines
// longer than the cap are first exploded at rune boundaries; a cut while the
// block's fence is open closes and re-opens the fence around the boundary.
func splitOversized(blk mdBlock, maxRunes int) []string {
	var chunks []string
	var cur []string
	curRunes := 0
	fence := ""
	reopen := ""

	flush := func(midFence bool) {
		if len(cur) == 0 {
			return
		}
		s := strings.Join(cur, "\n")
		if midFence {
			s += "\n" + fence
		}
		chunks = append(chunks, s)
		cur = nil
		curRunes = 0
	}

	for _, line := range explodeLongLines(blk.lines, maxRunes) {
		marker := fenceMarker(line)
		if fence != "" && marker == fence {
			cur = append(cur, line)
			curRunes += utf8.RuneCountInString(line) + 1
			fence = ""
			reopen = ""
			continue
		}
		if fence == "" && marker != "" {
			fence = marker
			reopen = line
		}
		ln := utf8.RuneCountInString(line) + 1
		if len(cur) > 0 && curRunes+ln > maxRunes {
			mid := fence != ""
			flush(mid)
			if mid {
				cur = append(cur, reopen)
				curRunes += utf8.RuneCountInString(reopen) + 1
			}
		}
		cur = append(cur, line)
		curRunes += ln
	}
	flush(false)
	return chunks
}

// explodeLongLines splits single lines longer than maxRunes at rune
// boundaries so the packer can always cut between lines.
func explodeLongLines(lines []string, maxRunes int) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		for utf8.RuneCountInString(l) > maxRunes {
			r := []rune(l)
			out = append(out, string(r[:maxRunes]))
			l = string(r[maxRunes:])
		}
		out = append(out, l)
	}
	return out
}

// tableSeparator reports whether a line is the "|---|---|" separator under a
// GFM table header.
func tableSeparator(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" || !strings.Contains(t, "-") || !strings.Contains(t, "|") {
		return false
	}
	t = strings.TrimPrefix(t, "|")
	t = strings.TrimSuffix(t, "|")
	for _, cell := range strings.Split(t, "|") {
		c := strings.TrimSpace(cell)
		c = strings.TrimPrefix(c, ":")
		c = strings.TrimSuffix(c, ":")
		if c == "" || strings.Trim(c, "-") != "" {
			return false
		}
	}
	return true
}

// tableCells splits one table row into trimmed cells, tolerating the optional
// leading/trailing pipes.
func tableCells(line string) []string {
	t := strings.TrimSpace(line)
	t = strings.TrimPrefix(t, "|")
	t = strings.TrimSuffix(t, "|")
	parts := strings.Split(t, "|")
	cells := make([]string, 0, len(parts))
	for _, p := range parts {
		cells = append(cells, strings.TrimSpace(p))
	}
	return cells
}

// looksLikeTableRow reports whether a line could be part of a table.
func looksLikeTableRow(line string) bool {
	return strings.Contains(line, "|") && strings.TrimSpace(line) != ""
}

// degradeTables rewrites GFM tables for renderers that handle them poorly
// (DingTalk mobile). A narrow, short table becomes a per-row "field: value"
// bullet list; anything wider or longer becomes a fenced code block so the
// aligned columns stay readable in monospace. Content outside tables and
// inside code fences is untouched.
func degradeTables(md string) string {
	lines := strings.Split(md, "\n")
	var out []string
	fence := ""
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		marker := fenceMarker(line)
		if fence != "" {
			out = append(out, line)
			if marker == fence {
				fence = ""
			}
			continue
		}
		if marker != "" {
			fence = marker
			out = append(out, line)
			continue
		}
		if looksLikeTableRow(line) && i+1 < len(lines) && tableSeparator(lines[i+1]) {
			header := tableCells(line)
			var rows [][]string
			j := i + 2
			for ; j < len(lines) && looksLikeTableRow(lines[j]); j++ {
				rows = append(rows, tableCells(lines[j]))
			}
			out = append(out, renderTable(header, rows, lines[i:j])...)
			i = j - 1
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// renderTable converts one parsed table into its degraded form. raw is the
// verbatim lines, kept for the code-block fallback.
func renderTable(header []string, rows [][]string, raw []string) []string {
	cols, rowCount := len(header), len(rows)
	if cols == 0 || rowCount == 0 {
		return raw
	}
	if cols > tableDegradeMaxCols || rowCount > tableDegradeMaxRows {
		block := make([]string, 0, rowCount+3)
		block = append(block, "```")
		block = append(block, raw...)
		block = append(block, "```")
		return block
	}
	var out []string
	for _, row := range rows {
		if cols == 1 {
			out = append(out, "- "+cellAt(row, 0))
			continue
		}
		out = append(out, fmt.Sprintf("**%s**", cellAt(row, 0)))
		for c := 1; c < cols; c++ {
			out = append(out, fmt.Sprintf("- %s: %s", header[c], cellAt(row, c)))
		}
	}
	return out
}

func cellAt(row []string, i int) string {
	if i < len(row) {
		return row[i]
	}
	return ""
}

// markdownZipPath writes the full markdown into a temp zip (an extension
// sampleFile reliably accepts) and returns its path. The caller owns removal.
func markdownZipPath(name, content string) (string, error) {
	tmp, err := os.CreateTemp("", "clawbench-dingtalk-*.zip")
	if err != nil {
		return "", fmt.Errorf("dingtalk: create temp zip: %w", err)
	}
	defer func() { _ = tmp.Close() }()
	w := zip.NewWriter(tmp)
	f, err := w.Create(sanitizeZipEntryName(name) + ".md")
	if err != nil {
		_ = w.Close()
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("dingtalk: zip create entry: %w", err)
	}
	if _, err := f.Write([]byte(content)); err != nil {
		_ = w.Close()
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("dingtalk: zip write: %w", err)
	}
	if err := w.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("dingtalk: zip close: %w", err)
	}
	return tmp.Name(), nil
}

// sanitizeZipEntryName keeps a title-influenced name from escaping the zip
// root (zip-slip) and from breaking archive listings.
func sanitizeZipEntryName(name string) string {
	name = strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', 0:
			return '_'
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		name = "clawbench-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	}
	if utf8.RuneCountInString(name) > 60 {
		name = string([]rune(name)[:60])
	}
	return name
}

// sendLongMarkdown delivers one logical markdown message to one chat (a user's
// robot single-chat, or a group conversation): tables are degraded, the body is
// split into sequential segments, and past the segment cap the complete text is
// attached as a zip file instead of flooding the chat. Errors on individual
// segments are logged; the send continues so a transient failure cannot silently
// swallow the rest of the answer.
func (m *Manager) sendLongMarkdown(ctx context.Context, target chatTarget, title, markdown string) error {
	body := degradeTables(markdown)
	parts := splitMarkdown(body, segMaxRunes)
	if len(parts) == 1 {
		return m.sendChatMarkdown(ctx, target, title, parts[0])
	}

	truncated := len(parts) > segMaxCount
	if truncated {
		parts = parts[:segMaxCount]
	}
	total := len(parts)
	last := total - 1
	var firstErr error
	delivered := 0
	sendPart := func(i int, extra string) error {
		msg := parts[i]
		if total > 1 {
			msg = common.T("PushLongPart", map[string]any{"I": i + 1, "N": total}) + "\n\n" + parts[i]
		}
		if extra != "" {
			msg += "\n\n" + extra
		}
		return m.sendChatMarkdown(ctx, target, title, msg)
	}
	for i := 0; i < last; i++ {
		if i > 0 && !sleepCtx(ctx, segSendDelay) {
			return ctx.Err()
		}
		if err := sendPart(i, ""); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			slog.Warn("dingtalk: long markdown segment failed",
				"error", err, "target", target, "part", i+1, "total", total)
			continue
		}
		delivered++
	}

	// The tail waits for the zip: its notice must not promise a file that never
	// went out (the old order told the user the full text was attached, then
	// failed to attach it).
	zipOK := true
	if truncated {
		if err := m.sendMarkdownZipFile(ctx, target, title, markdown); err != nil {
			zipOK = false
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	if total > 1 && !sleepCtx(ctx, segSendDelay) {
		return ctx.Err()
	}
	extra := ""
	if truncated {
		extra = common.T("PushLongTruncatedFile")
		if !zipOK {
			extra = common.T("PushAttachmentDeliveryFailed")
		}
	}
	if err := sendPart(last, extra); err != nil {
		if firstErr == nil {
			firstErr = err
		}
		slog.Warn("dingtalk: long markdown segment failed",
			"error", err, "target", target, "part", total, "total", total)
	} else {
		delivered++
	}

	// Only a send where nothing landed is a failure: a partially delivered
	// answer must not trigger the group's private-member fallback, which would
	// re-send the segments that did arrive.
	if delivered == 0 {
		return firstErr
	}
	return nil
}

// SendLongMarkdownMessage sends one logical Markdown message with the same
// table degradation and segmentation as the session push path. Exactly one of
// userID / conversationID is set; conversationID wins. Exported for the
// service layer's explicit task-result delivery, which used to bypass the
// segmentation and could be rejected for an over-long body.
func (m *Manager) SendLongMarkdownMessage(ctx context.Context, userID, conversationID, title, markdown string) error {
	if conversationID != "" {
		return m.sendLongMarkdown(ctx, chatTarget{conversationID: conversationID}, title, markdown)
	}
	return m.sendLongMarkdown(ctx, userTarget(userID), title, markdown)
}

// sendChatMarkdown routes one markdown message to whichever robot API owns the
// target: batchSend for a person, groupMessages/send for a group.
func (m *Manager) sendChatMarkdown(ctx context.Context, target chatTarget, title, markdown string) error {
	if target.isGroup() {
		return m.SendGroupMarkdownMessage(ctx, target.conversationID, title, markdown)
	}
	return m.SendMarkdownMessage(ctx, target.userID, title, markdown)
}

// sendMarkdownZipFile packages the full text as <title>.md inside a zip and
// sends it as a file message to the same chat the text went to.
func (m *Manager) sendMarkdownZipFile(ctx context.Context, target chatTarget, name, content string) error {
	path, err := markdownZipPath(name, content)
	if err != nil {
		slog.Warn("dingtalk: markdown zip failed", "error", err, "target", target)
		return err
	}
	defer func() { _ = os.Remove(path) }()
	if !sleepCtx(ctx, segSendDelay) {
		return ctx.Err()
	}
	var sendErr error
	if target.isGroup() {
		sendErr = m.SendGroupFileMessage(ctx, target.conversationID, path)
	} else {
		sendErr = m.SendFileMessage(ctx, target.userID, path)
	}
	if sendErr != nil {
		slog.Warn("dingtalk: markdown zip send failed", "error", sendErr, "target", target)
		return sendErr
	}
	return nil
}

// replyLongMarkdown is the session-webhook counterpart of sendLongMarkdown,
// used by immediate command replies (e.g. /show) whose target is the inbound
// webhook rather than a robot batchSend. head is prepended to the first
// segment (heading/intro lines); past the segment cap the tail is simply not
// sent — the numbered prefix tells the user the view is partial, and the
// webhook cannot attach files.
func (m *Manager) replyLongMarkdown(ctx context.Context, webhook, title, head, body string) {
	replier := chatbot.NewChatbotReplier()
	parts := splitMarkdown(degradeTables(head+body), segMaxRunes)
	if len(parts) > segMaxCount {
		parts = parts[:segMaxCount]
	}
	total := len(parts)
	for i, part := range parts {
		if i > 0 && !sleepCtx(ctx, segSendDelay) {
			return
		}
		msg := part
		if total > 1 {
			msg = common.T("PushLongPart", map[string]any{"I": i + 1, "N": total}) + "\n\n" + part
		}
		_ = replier.SimpleReplyMarkdown(ctx, webhook, []byte(title), []byte(msg))
	}
}

// sleepCtx waits d, returning false when ctx is done first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
