package common

import (
	"context"
	"fmt"
	"log/slog"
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
	// BoldProject and BoldTitle wrap names in ** for Markdown channels.
	BoldProject bool
	BoldTitle   bool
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

// List replies with the recent sessions, grouped by project.
func (r *Runner) List(ctx context.Context) {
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

	rememberList(r.Host.ScopeKey(), sessions)

	title := T("PushSessionListTitle")
	body := r.renderList(sessions)
	if r.Style.ListTitleInBody {
		body = r.Style.HeadingPrefix + title + "\n" + body
	}
	_ = r.Host.Send(ctx, title, r.Host.FormatText(body))
}

// Show resends the target session's last finalized AI reply.
func (r *Runner) Show(ctx context.Context, arg string) {
	if r.Messenger == nil {
		r.fail(ctx, T("PushSessionServiceUnavailable"))
		return
	}

	sessionID, title, err := ResolveCommandTarget(r.Messenger, r.Host.ScopeKey(), arg, r.Host.Target())
	if err != nil {
		slog.Warn(r.Channel+": show target resolve failed", "error", err, "arg", arg)
		r.fail(ctx, err.Error())
		return
	}

	label := FormatSessionLabel(sessionID, title)
	// Sample the running state BEFORE the read so the note and the text describe
	// the same moment: a turn that finishes in between would otherwise be
	// labeled "still running" while the text already includes it.
	running := r.Messenger.IsSessionRunning(sessionID)
	text, ok, err := r.Messenger.LastAssistantReply(sessionID)
	if err != nil {
		slog.Warn(r.Channel+": read last reply failed", "error", err, "session_id", sessionID)
		r.fail(ctx, T("PushSessionUnavailable"))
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
		r.fail(ctx, T("PushSessionServiceUnavailable"))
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
	label := FormatSessionLabel(sessionID, title)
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
		r.fail(ctx, T("PushSessionServiceUnavailable"))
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

// renderList renders the sessions grouped by project, numbered across the
// whole list. The number is the session's index in the input slice, so a pick
// resolved against that slice always names the session the user saw.
func (r *Runner) renderList(sessions []SessionInfo) string {
	var sb strings.Builder
	sb.WriteString(T(r.Style.IntroKey) + "\n\n")

	type group struct {
		project string
		idxs    []int
	}
	var groups []group
	groupIdx := map[string]int{}
	for i, s := range sessions {
		project := s.ProjectPath
		if project == "" {
			project = T("PushNoProject")
		}
		if gi, ok := groupIdx[project]; ok {
			groups[gi].idxs = append(groups[gi].idxs, i)
		} else {
			groupIdx[project] = len(groups)
			groups = append(groups, group{project: project, idxs: []int{i}})
		}
	}

	for _, g := range groups {
		if r.Style.BoldProject {
			fmt.Fprintf(&sb, "**%s**\n", g.project)
		} else {
			fmt.Fprintf(&sb, "%s\n", g.project)
		}
		for _, i := range g.idxs {
			s := sessions[i]
			title := s.Title
			if title == "" {
				title = T("PushNoTitle")
			}
			// A bullet with the number written out, not a Markdown ordered
			// list: an ordered list restarts at 1 for every block, so the
			// second project would show 1 again and the number on screen would
			// stop matching the index a pick resolves.
			running := ""
			if r.Messenger.IsSessionRunning(s.ID) {
				running = r.Style.RunningMark
			}
			fmt.Fprintf(&sb, "- %d. %s%s\n", i+1, r.projectTitle(title), running)
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// projectTitle wraps a session title the way the channel renders emphasis.
func (r *Runner) projectTitle(title string) string {
	if r.Style.BoldTitle {
		return "**" + title + "**"
	}
	return title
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
	case RouteNoTarget:
		r.NoTarget(ctx)
	}
}
