package delegate

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"clawbench/internal/httpx"
)

const batchLimit = 4000

func summaryLimit(n int) int {
	switch n {
	case 120, 600:
		return n
	default:
		return 300
	}
}

// The task row owns the original Markdown. Project only the first paragraph
// for delivery, and flag clipped free-form replies as extracts.
func summarize(t *taskState, limit int) {
	text := strings.TrimSpace(strings.ReplaceAll(t.Result, "\r\n", "\n"))
	summary, _, details := strings.Cut(text, "\n## ")
	summary = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(summary), "摘要："))
	t.Report = details || utf8.RuneCountInString(summary) > limit || utf8.RuneCountInString(t.Error) > 160
	t.Result = clip(summary, limit)
	t.Error, t.Warning = clip(t.Error, 160), clip(t.Warning, 120)
}

func batchMessage(batch string, tasks []taskState, limit int) string {
	var b strings.Builder
	b.WriteString(batchHeader(batch))
	b.WriteString("\n需要证据时用 delegate_status(task_id, page=1) 分页读 Markdown。")
	// Preserve blockers ahead of successes in an unusually large batch.
	slices.SortStableFunc(tasks, func(a, b taskState) int {
		priority := func(t taskState) int {
			if t.Warning != "" || t.Error != "" || t.Status == "needs_input" {
				return 0
			}
			return 1
		}
		return priority(a) - priority(b)
	})
	left := batchLimit - utf8.RuneCountInString(b.String()) - 48
	for i, t := range tasks {
		summarize(&t, limit)
		line := fmt.Sprintf("\n%s %s %s %s", t.Member, t.Kind, t.Status, t.ID)
		if t.Error != "" {
			line += " 错误：" + t.Error
		}
		if t.Warning != "" {
			line += " 警告：" + t.Warning
		}
		n := min(limit, max(0, left/(len(tasks)-i)-utf8.RuneCountInString(line)-20))
		if t.Report || utf8.RuneCountInString(t.Result) > n {
			line += " [结果已截断，见 MD]"
		}
		line += " " + clip(t.Result, n)
		left -= utf8.RuneCountInString(line)
		if left < 0 {
			fmt.Fprintf(&b, "\n另有 %d 项，见 delegate_status。", len(tasks)-i)
			break
		}
		b.WriteString(line)
	}
	return b.String()
}

func reportMarkdown(t taskState) string {
	body := fmt.Sprintf("# %s · %s\n\n%s · %s\n\n", t.Member, t.Kind, t.Status, t.ID)
	if t.Warning != "" {
		body += "警告：" + t.Warning + "\n\n"
	}
	if t.Error != "" {
		body += "错误：" + t.Error + "\n\n"
	}
	return body + t.Result
}

func writeReport(w http.ResponseWriter, r *http.Request, task taskState, limit int, mcp bool) {
	if !mcp {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+task.ID+`.md"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, no-store")
		// #nosec G705 -- This is a nosniff Markdown attachment. HTML escaping would corrupt the downloaded source.
		_, _ = w.Write([]byte(reportMarkdown(task)))
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page > 0 {
		const size = 1500
		runes := []rune(reportMarkdown(task))
		pages := (len(runes) + size - 1) / size
		if page > pages {
			httpx.WriteLocalizedErrorf(w, r, 404, "DelegateNotFound")
			return
		}
		httpx.WriteJSON(w, 200, map[string]any{"id": task.ID, "page": page, "pages": pages, "markdown": string(runes[(page-1)*size : min(page*size, len(runes))])})
		return
	}
	summarize(&task, summaryLimit(limit))
	task.Task = clip(task.Task, 180)
	httpx.WriteJSON(w, 200, task)
}
