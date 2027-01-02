package common

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
)

// CommandStyle describes how one channel renders the shared command replies.
//
// The command logic is identical across DingTalk, Feishu and WeChat; only the
// presentation differs: Markdown vs plain text, a title inside the body or a
// separate message field, and the per-channel list intro / failure wording.
// Keeping those differences in data (instead of a copy of every handler) is the
// whole point of this file.
type CommandStyle struct {
	// TitleInBody puts the message title at the top of the body. DingTalk and
	// WeChat do this; Feishu passes the title as a separate field.
	TitleInBody bool
	// HelpTitleInBody is the same for /help. WeChat puts the title on the help
	// text but not on show/stop/new, so it needs its own flag.
	HelpTitleInBody bool
	// ListTitleInBody is the same for the session list. WeChat has no title
	// line on the list, so it is false there.
	ListTitleInBody bool
	// HeadingPrefix is "### " for Markdown channels and "" for plain text.
	HeadingPrefix string
	// RunningMark follows a session that has a live turn (" 🟢" / " *").
	RunningMark string
	// IntroKey is the per-channel list intro.
	IntroKey string
	// ListErrorTitleKey heads the list's failure replies ("" = plain text).
	ListErrorTitleKey string
	// NoAvailableKey, ListFailedKey and NoSessionsKey are the list's failure
	// texts.
	NoAvailableKey string
	ListFailedKey  string
	NoSessionsKey  string
	// ErrorTitleKey heads command failures ("" = plain text).
	ErrorTitleKey string
	// NoTargetTitleKey heads the no-target hint ("" = plain text).
	NoTargetTitleKey string
	// MaxProjectListRunes caps the /new project list (<=0 = no cap).
	MaxProjectListRunes int
}

// CommandHost is what one channel provides to the shared runner: how to send,
// where its sticky session lives, and how to format text for its renderer.
type CommandHost interface {
	Send(ctx context.Context, title, body string) error
	SendText(ctx context.Context, body string) error
	// ScopeKey identifies this chat for the numbered-list cache.
	ScopeKey() string
	Target() string
	Remember(sessionID string)
	// FormatReply formats a session's last reply for this channel (truncate,
	// strip Markdown, ...).
	FormatReply(text string) string
	// FormatText formats a short notice, preserving every keep substring from
	// stripping (paths and labels must survive verbatim).
	FormatText(text string, keep ...string) string
}

// Runner executes the channel-independent slash commands. One per inbound
// message is fine: it holds no state beyond the channel and the messenger.
type Runner struct {
	Host      CommandHost
	Messenger SessionMessenger
	Style     CommandStyle
	// Channel names the backend in logs ("dingtalk", "feishu", "wechat").
	Channel string
}

// NewRunner builds the shared command runner for one inbound message.
func NewRunner(host IncomingHost, messenger SessionMessenger) *Runner {
	return &Runner{Host: host, Messenger: messenger, Style: host.Style(), Channel: host.Channel()}
}

// List replies with the recent sessions, sorted by project.
func (r *Runner) List(ctx context.Context) {
	r.SendList(ctx, "")
}

// SendList renders and sends the session list, replacing the stored number
// table. note, when set, is prepended to the reply body so a refresh triggered
// by a dead session explains why it appeared.
//
// Exported because every channel needs it outside a command: a stored session
// that no longer exists must hand back a freshly numbered list, and the number
// table lives here.
func (r *Runner) SendList(ctx context.Context, note string) {
	if r.Messenger == nil {
		r.listError(ctx, T(r.Style.NoAvailableKey))
		return
	}
	sessions, err := r.Messenger.ListRecentSessions(10)
	if err != nil {
		slog.Warn(r.Channel+": list sessions failed", "error", err)
		r.listError(ctx, T(r.Style.ListFailedKey))
		return
	}
	if len(sessions) == 0 {
		r.listError(ctx, T(r.Style.NoSessionsKey))
		return
	}

	// The rows are numbered exactly as they are printed, so the table the
	// numbers resolve against IS the list the user read. Building the display
	// order first and storing that order is what makes "1" mean the first row on
	// screen rather than the first row of the raw feed.
	ordered := orderForList(sessions)
	rememberList(r.Host.ScopeKey(), ordered)

	title := T("PushSessionListTitle")
	body := r.renderList(ordered)
	if note != "" {
		body = note + "\n\n" + body
	}
	if r.Style.ListTitleInBody {
		body = r.Style.HeadingPrefix + title + "\n" + body
	}
	_ = r.Host.Send(ctx, title, r.Host.FormatText(body))
}

// Show resends the target session's last finalized AI reply.
func (r *Runner) Show(ctx context.Context, arg string) {
	if r.Messenger == nil {
		r.fail(ctx, T("PushSessionServiceUnavailableCommand"))
		return
	}

	sessionID, title, err := ResolveCommandTarget(r.Messenger, r.Host.ScopeKey(), arg, r.Host.Target())
	if err != nil {
		slog.Warn(r.Channel+": show target resolve failed", "error", err, "arg", arg)
		r.fail(ctx, err.Error())
		return
	}

	label := FormatSessionLabelIn(r.sessionProject(sessionID), title)
	// Sample the running state BEFORE the read so the note and the text describe
	// the same moment: a turn that finishes in between would otherwise be
	// labeled "still running" while the text already includes it.
	running := r.Messenger.IsSessionRunning(sessionID)
	text, ok, err := r.Messenger.LastAssistantReply(sessionID)
	if err != nil {
		slog.Warn(r.Channel+": read last reply failed", "error", err, "session_id", sessionID)
		r.fail(ctx, T("PushSessionUnavailableCommand"))
		return
	}

	var sb strings.Builder
	sb.WriteString(r.Host.FormatText(T("PushShowSessionLabel", map[string]any{TemplateLabel: label}), label) + "\n\n")
	if ok && running {
		// The streaming row is deliberately excluded, so the text below belongs
		// to the PREVIOUS turn. Without this note the user reads it as the answer
		// to the question they just asked.
		sb.WriteString(r.Host.FormatText(T("PushShowRunning")) + "\n\n")
	}
	if !ok {
		sb.WriteString(r.Host.FormatText(T("PushShowEmpty")))
	} else {
		sb.WriteString(r.Host.FormatReply(text))
	}
	r.send(ctx, T("PushShowTitle"), sb.String())
}

// Stop stops the target session and drops its queue.
func (r *Runner) Stop(ctx context.Context, arg string) {
	if r.Messenger == nil {
		r.fail(ctx, T("PushSessionServiceUnavailableCommand"))
		return
	}

	sessionID, title, err := ResolveCommandTarget(r.Messenger, r.Host.ScopeKey(), arg, r.Host.Target())
	if err != nil {
		slog.Warn(r.Channel+": stop target resolve failed", "error", err, "arg", arg)
		r.fail(ctx, err.Error())
		return
	}

	wasRunning, cleared, err := r.Messenger.StopAndClearSession(sessionID)
	if err != nil {
		slog.Warn(r.Channel+": stop session failed", "error", err, "session_id", sessionID)
		r.fail(ctx, err.Error())
		return
	}

	key := "PushStoppedIdle"
	if wasRunning {
		key = "PushStoppedRunning"
	}
	label := FormatSessionLabelIn(r.sessionProject(sessionID), title)
	body := r.Host.FormatText(T(key, map[string]any{
		TemplateLabel: label,
		TemplateCount: cleared,
	}), label)
	r.send(ctx, T("PushStoppedTitle"), body)
}

// New renders the project list for a bare "/new", or creates an empty session
// in the selected project and makes it the sticky target.
func (r *Runner) New(ctx context.Context, arg string) {
	if r.Messenger == nil {
		r.fail(ctx, T("PushSessionServiceUnavailableCommand"))
		return
	}

	projects, err := r.Messenger.ListProjects()
	if err != nil {
		slog.Warn(r.Channel+": list projects failed", "error", err)
		r.fail(ctx, T("PushNewListFailed"))
		return
	}

	if strings.TrimSpace(arg) == "" {
		// The paths are data: stripping Markdown must not eat the underscores in
		// "/srv/my_project", because the user is told to type a path back.
		paths := make([]string, 0, len(projects))
		for _, p := range projects {
			paths = append(paths, p.Path)
		}
		_ = r.Host.Send(ctx, T("PushNewTitle"),
			r.Host.FormatText(RenderProjectList(projects, r.Style.MaxProjectListRunes), paths...))
		return
	}

	path, ref, err := SelectProject(projects, arg)
	if err != nil {
		slog.Warn(r.Channel+": project selector failed", "error", err, "arg", arg)
		r.fail(ctx, err.Error())
		return
	}

	sessionID, _, err := r.Messenger.CreateSessionInProject(path)
	if err != nil {
		slog.Warn(r.Channel+": create session failed", "error", err, "path", path)
		r.fail(ctx, err.Error())
		return
	}
	// Only a successful create moves the sticky target, mirroring deliverToSession.
	r.Host.Remember(sessionID)

	body := T("PushNewCreated", map[string]any{
		TemplateProject: path,
	})
	if !ref.Exists {
		body += "\n\n" + T("PushNewProjectMissingDir")
	}
	r.send(ctx, T("PushNewTitle"), r.Host.FormatText(body, path))
}

// Help replies with the command reference.
func (r *Runner) Help(ctx context.Context) {
	text := r.Host.FormatText(HelpText())
	title := T("PushHelpTitle")
	body := text
	if r.Style.HelpTitleInBody {
		body = r.Style.HeadingPrefix + title + "\n\n" + text
	}
	_ = r.Host.Send(ctx, title, body)
}

// NoTarget tells the user how to pick a session.
func (r *Runner) NoTarget(ctx context.Context) {
	text := T("PushNoSessionSelected")
	if r.Style.NoTargetTitleKey != "" {
		_ = r.Host.Send(ctx, T(r.Style.NoTargetTitleKey), text)
		return
	}
	_ = r.Host.SendText(ctx, text)
}

// send delivers a titled reply, folding the title into the body when the
// channel's renderer expects it there.
func (r *Runner) send(ctx context.Context, title, body string) {
	if r.Style.TitleInBody {
		body = r.Style.HeadingPrefix + title + "\n" + body
	}
	_ = r.Host.Send(ctx, title, body)
}

// fail answers a command that could not run.
func (r *Runner) fail(ctx context.Context, text string) {
	if r.Style.ErrorTitleKey != "" {
		_ = r.Host.Send(ctx, T(r.Style.ErrorTitleKey), text)
		return
	}
	_ = r.Host.SendText(ctx, text)
}

// listError answers a list request that could not be served.
func (r *Runner) listError(ctx context.Context, text string) {
	if r.Style.ListErrorTitleKey != "" {
		_ = r.Host.Send(ctx, T(r.Style.ListErrorTitleKey), text)
		return
	}
	_ = r.Host.SendText(ctx, text)
}

// orderForList returns the sessions in the order they will be printed: grouped
// by project path, stable within a project so the most recently updated session
// of each project stays first. This slice is what gets stored as the number
// table, so row n of the printed list is exactly sessions[n-1].
//
// Sessions with no project go last: an empty path sorts before every real one,
// which would put the project-less sessions on top of the list.
func orderForList(sessions []SessionInfo) []SessionInfo {
	ordered := make([]SessionInfo, len(sessions))
	copy(ordered, sessions)
	sort.SliceStable(ordered, func(i, j int) bool {
		pi, pj := ordered[i].ProjectPath, ordered[j].ProjectPath
		if (pi == "") != (pj == "") {
			return pj == ""
		}
		return pi < pj
	})
	return ordered
}

// renderList renders the sessions in the given order, numbered 1..N.
//
// The number is the row's position, so the list always starts at 1 and counts
// up — the caller stores this same order as the number table, which is what
// keeps "@N" and a bare N pointing at the row the user actually read.
//
// Project headings are deliberately gone: they used to put the rows of one
// project into a separate block, and DingTalk renumbers a block like that to a
// single value, so every row of a project showed the same number. For the same
// reason each row is written as "1. title" with no leading "-": a Markdown list
// item is what lets the client take the numbering over.
//
// The project is named, not pathed, and leads the row: a full path crowds out
// the title in the chat window. Only names that collide are widened by one
// parent segment each time, so two projects called "clawbench" still tell apart.
func (r *Runner) renderList(sessions []SessionInfo) string {
	names := projectShortNames(sessions)

	var sb strings.Builder
	sb.WriteString(T(r.Style.IntroKey) + "\n\n")
	for i, s := range sessions {
		title := s.Title
		if title == "" {
			title = T("PushNoTitle")
		}
		running := ""
		if r.Messenger.IsSessionRunning(s.ID) {
			running = r.Style.RunningMark
		}
		label := title + running
		if name := names[s.ProjectPath]; name != "" {
			// The separator is locale-owned: a list row is copy, not a format
			// string, and Chinese writes it full-width.
			label = LabelValuePlain(name, title) + running
		}
		fmt.Fprintf(&sb, "%d. %s\n", i+1, label)
	}
	return sb.String()
}

// projectShortNames maps each project path to the name shown next to a session.
//
// Every project starts as its last path segment. When two DIFFERENT paths share
// a name, each of them grows one parent segment ("beta/clawbench"), and the
// collision test runs again, so "a/x/clawbench" and "b/x/clawbench" end up with
// "a/x/clawbench" and "b/x/clawbench" instead of two identical labels. A path
// that is already shown in full stops growing.
func projectShortNames(sessions []SessionInfo) map[string]string {
	names := make(map[string]string, len(sessions))
	var paths []string
	seen := make(map[string]bool, len(sessions))
	for _, s := range sessions {
		if s.ProjectPath == "" || seen[s.ProjectPath] {
			continue
		}
		seen[s.ProjectPath] = true
		paths = append(paths, s.ProjectPath)
	}

	depth := make(map[string]int, len(paths))
	for _, p := range paths {
		depth[p] = 1
	}
	for {
		for _, p := range paths {
			names[p] = tailSegments(p, depth[p])
		}
		grew := false
		for _, p := range paths {
			if depth[p] >= segmentCount(p) {
				continue
			}
			for _, q := range paths {
				if p != q && names[p] == names[q] {
					depth[p]++
					grew = true
					break
				}
			}
		}
		if !grew {
			return names
		}
	}
}

// segmentCount is how many path segments p has, ignoring empty ones.
func segmentCount(p string) int {
	n := 0
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg != "" {
			n++
		}
	}
	return n
}

// tailSegments returns the last n non-empty segments of p joined by "/", or the
// whole path when n covers all of them. Both separators are accepted so a
// Windows project path still yields a readable name.
func tailSegments(p string, n int) string {
	segs := strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' })
	if n > 0 && n < len(segs) {
		segs = segs[len(segs)-n:]
	}
	return strings.Join(segs, "/")
}

// sessionProject reads a session's project path for labeling, or "" when it
// cannot be read (the label then shows the title alone rather than failing).
func (r *Runner) sessionProject(sessionID string) string {
	if r.Messenger == nil {
		return ""
	}
	info, err := r.Messenger.GetSessionInfo(sessionID)
	if err != nil {
		return ""
	}
	return info.ProjectPath
}

// Status reports the target session, its project and whether a turn is running.
func (r *Runner) Status(ctx context.Context, arg string) {
	sessionID, title, err := ResolveCommandTarget(r.Messenger, r.Host.ScopeKey(), strings.TrimSpace(arg), r.Host.Target())
	if err != nil {
		if strings.TrimSpace(arg) == "" {
			r.fail(ctx, T("PushNoSessionSelected"))
			return
		}
		r.fail(ctx, err.Error())
		return
	}

	state := T("PushStatusIdle")
	if r.Messenger.IsSessionRunning(sessionID) {
		state = T("PushStatusRunning")
	}
	// One name for a session everywhere. The project is inside that label, so
	// the body does not repeat it as a separate line: a status block that says
	// the project twice reads as two different values that happen to match.
	label := FormatSessionLabelIn(r.sessionProject(sessionID), title)
	r.send(ctx, T("PushStatusTitle"), T("PushStatusBody", map[string]any{
		"Label": label,
		"State": state,
	}))
}

// Model lists the target session's models, or switches to one. A model belongs
// to a session, so the target is always the current one; "@N" is how another
// session is named.
func (r *Runner) Model(ctx context.Context, selector string) {
	switcher, ok := r.Messenger.(ModelSwitcher)
	if !ok {
		r.fail(ctx, T("PushCommandUnsupportedHere", map[string]any{TemplateCommand: SessionModelCommand}))
		return
	}
	sessionID := r.Host.Target()
	if sessionID == "" {
		r.fail(ctx, T("PushNoSessionSelected"))
		return
	}
	info, err := r.Messenger.GetSessionInfo(sessionID)
	if err != nil {
		r.fail(ctx, T("PushNoSessionSelected"))
		return
	}
	models, current, err := switcher.ListSessionModels(sessionID)
	if err != nil {
		slog.Warn(r.Channel+": model list failed", "error", err, "session_id", sessionID)
		r.fail(ctx, T("PushModelListFailed"))
		return
	}
	label := FormatSessionLabelIn(info.ProjectPath, info.Title)
	if len(models) == 0 {
		r.fail(ctx, T("PushNoModelsAvailable", map[string]any{TemplateLabel: label}))
		return
	}

	title := T("PushModelTitle", map[string]any{TemplateLabel: label})
	selector = strings.TrimSpace(selector)
	if selector == "" {
		lines := make([]string, 0, len(models)+1)
		for i, mo := range models {
			suffix := ""
			if mo.ID == current {
				suffix = T("PushModelCurrentMark")
			}
			lines = append(lines, fmt.Sprintf("%d. %s%s", i+1, mo.Label, suffix))
		}
		lines = append(lines, T("PushModelSelectHint"))
		r.send(ctx, title, strings.Join(lines, "\n"))
		return
	}

	idx := modelIndex(models, selector)
	if idx < 0 {
		r.fail(ctx, T("PushModelUnknown", map[string]any{
			TemplateCount: len(models),
			"Value":       selector,
		}))
		return
	}
	if err := switcher.SetSessionModel(sessionID, models[idx].ID); err != nil {
		slog.Warn(r.Channel+": model switch failed", "error", err, "session_id", sessionID)
		r.fail(ctx, T("PushModelSwitchFailed")+err.Error())
		return
	}
	r.send(ctx, title, T("PushModelSelected", map[string]any{
		"Model":   models[idx].Label,
		"Session": label,
	}))
}

// Push shows or flips the "push while a client is online" switch
// (config.yaml push_always). Bare "/push" only reports, "on" / "off" sets it.
//
// The switch is global (one config.yaml for the whole server), not per chat —
// it is the same value the settings page writes, so either side sees the other
// side's change on the next read.
func (r *Runner) Push(ctx context.Context, arg string) {
	arg = strings.ToLower(strings.TrimSpace(arg))
	switch arg {
	case "":
		r.send(ctx, T("PushAlwaysTitle"), T("PushAlwaysStatus", map[string]any{
			TemplateValue: pushAlwaysLabel(PushAlways()),
		}))
	case "on", "off":
		want := arg == "on"
		if err := SetPushAlways(want); err != nil {
			slog.Warn(r.Channel+": set push_always failed", "error", err, "value", want)
			r.fail(ctx, T("PushAlwaysSaveFailed"))
			return
		}
		r.send(ctx, T("PushAlwaysTitle"), T("PushAlwaysSet", map[string]any{
			TemplateValue: pushAlwaysLabel(want),
		}))
	default:
		r.fail(ctx, T("PushAlwaysUsage"))
	}
}

// pushAlwaysLabel renders the on/off wording shared by the status and the
// confirmation replies.
func pushAlwaysLabel(on bool) string {
	if on {
		return T("PushAlwaysOn")
	}
	return T("PushAlwaysOff")
}

// modelIndex maps a 1-based row number or an id/name to a 0-based index, or -1.
func modelIndex(models []ModelOption, selector string) int {
	if n, err := strconv.Atoi(selector); err == nil && n >= 1 && n <= len(models) {
		return n - 1
	}
	for i, mo := range models {
		if strings.EqualFold(mo.ID, selector) || strings.EqualFold(mo.Label, selector) {
			return i
		}
	}
	return -1
}

// Handle executes one classified command. The channel only needs to route the
// non-command cases (delivery, no target) itself.
func (r *Runner) Handle(ctx context.Context, route Route) {
	switch route.Kind {
	case RouteListSessions:
		r.List(ctx)
	case RouteShowLastReply:
		r.Show(ctx, route.Arg)
	case RouteStopSession:
		r.Stop(ctx, route.Arg)
	case RouteNewSession:
		r.New(ctx, route.Arg)
	case RouteHelp:
		r.Help(ctx)
	case RouteStatus:
		r.Status(ctx, route.Arg)
	case RouteListModels, RouteSetModel:
		r.Model(ctx, route.Arg)
	case RoutePushAlways:
		r.Push(ctx, route.Arg)
	case RouteNoTarget:
		r.NoTarget(ctx)
	}
}

// ProjectShortName returns the project's display name for one path: the last
// path segment, e.g. "/home/me/projects/clawbench" → "clawbench".
//
// This is the same naming the "/ls" list uses (there a name collision widens by
// parent segments; with a single path there is nothing to collide with, so the
// bare segment is always enough).
func ProjectShortName(path string) string {
	return tailSegments(path, 1)
}
