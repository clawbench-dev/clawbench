package common

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// SessionCmdRe matches the retired "@<8+ hex chars> message" form. It is NOT an
// addressing path any more: ResolveAtPick uses it to recognize the old shape
// and refuse it out loud, so the user learns to reply with a row number. The
// (?s) flag keeps a multi-line payload intact.
var SessionCmdRe = regexp.MustCompile(`(?s)^@([0-9a-fA-F]{8,})(?:\s|$)(.*)`)

// Session list / reply / stop / new / help commands. Only these exact words are
// commands; everything else is ordinary text for the AI.
const (
	// SessionListCommand lists recent sessions.
	SessionListCommand = "/ls"
	// SessionShowCommand resends the target session's last AI reply.
	SessionShowCommand = "/show"
	// SessionStopCommand stops the target session and clears its queue.
	SessionStopCommand = "/stop"
	// SessionNewCommand creates a session, or lists projects when bare.
	SessionNewCommand = "/new"
	// SessionHelpCommand replies with the command reference.
	SessionHelpCommand = "/help"
	// SessionStatusCommand reports the current session, its project and
	// whether a turn is running ("/status").
	SessionStatusCommand = "/status"
	// SessionModelCommand lists the session's selectable models, or switches
	// to one ("/model").
	SessionModelCommand = "/model"
	// SessionPushCommand shows or flips the "push while a client is online"
	// switch ("/push", "/push on", "/push off"). It needs no session, so it
	// works before any target is picked.
	SessionPushCommand = "/push"
)

// RouteKind identifies how an inbound IM message should be handled.
type RouteKind int

const (
	// RouteToSession targets a specific session. SessionID is set when the user
	// named one with "@N"; when empty the caller uses the sticky session
	// instead. Message is the text to send (may be empty for a bare file/image).
	RouteToSession RouteKind = iota
	// RouteListSessions asks for the recent-session list ("/ls").
	RouteListSessions
	// RouteShowLastReply asks for the target session's last AI reply ("/show").
	// Arg carries an optional session prefix; empty means the sticky session.
	RouteShowLastReply
	// RouteStopSession asks to stop the target session and clear its queue
	// ("/stop"). Arg carries an optional session prefix; empty means sticky.
	RouteStopSession
	// RouteNewSession creates a session ("/new"). Arg is the project selector
	// (a 1-based index into the project list, or a full path); empty means the
	// user wants the project list.
	RouteNewSession
	// RouteHelp asks for the command reference ("/help"). It needs no session
	// and no argument, so it works before any target is picked (like /ls,
	// /status and /push).
	RouteHelp
	// RouteStatus reports the target session, its project and whether a turn
	// is running ("/status"). Arg carries an optional row number.
	RouteStatus
	// RouteListModels lists the target session's selectable models ("/model").
	RouteListModels
	// RouteSetModel switches the target session's model ("/model <序号|名称>").
	RouteSetModel
	// RoutePushAlways shows or flips push_always ("/push [on|off]"). Arg is the
	// raw argument: "" = show, "on" / "off" = set.
	RoutePushAlways
	// RouteNoTarget means the user sent something routable but has no sticky
	// session yet. The caller must reply with the "/ls" hint.
	RouteNoTarget
)

// IsCommand reports whether this kind is a slash command rather than text to
// deliver to a session.
//
// A command keeps its word in Route.Arg, so Route.Message is empty. Any caller
// that delivers Route.Message (in particular the attachment paths) must consult
// this first: without it a command sent together with an image becomes an empty
// message posted to a session — the command does not run and the text the user
// typed is lost.
func (k RouteKind) IsCommand() bool {
	return k == RouteListSessions || k == RouteShowLastReply ||
		k == RouteStopSession || k == RouteNewSession || k == RouteHelp ||
		k == RouteStatus || k == RouteListModels || k == RouteSetModel ||
		k == RoutePushAlways
}

// CommandWord returns the slash word that produced this kind, or "" when the
// kind is not a command. Callers use it to name the command back to the user
// without re-parsing the message.
func (k RouteKind) CommandWord() string {
	switch k {
	case RouteListSessions:
		return SessionListCommand
	case RouteShowLastReply:
		return SessionShowCommand
	case RouteStopSession:
		return SessionStopCommand
	case RouteNewSession:
		return SessionNewCommand
	case RouteHelp:
		return SessionHelpCommand
	case RouteStatus:
		return SessionStatusCommand
	case RouteListModels, RouteSetModel:
		return SessionModelCommand
	case RoutePushAlways:
		return SessionPushCommand
	}
	return ""
}

// Route is the outcome of classifying an inbound IM message.
type Route struct {
	Kind      RouteKind
	SessionID string // set only for an explicit "@序号" target (already resolved)
	Message   string // text payload; empty for a bare file/image
	Arg       string // command argument (row number or project selector)
}

// ClassifyIncoming routes an inbound text message from an IM user.
//
// Precedence: a leading command word (/ls, /show, /stop, /new, /status,
// /model, /push, /help); then any other text goes to the sticky session (SessionID
// left empty for the caller to resolve). An empty/whitespace-only text with no
// sticky session is RouteNoTarget — the same hint a bare file gets when nothing
// was ever chosen. "@N" is handled by the caller before this point.
//
// stickySessionID is the caller's already-resolved sticky target ("" when
// none). It is passed in rather than looked up so this stays pure and testable.
func ClassifyIncoming(text, stickySessionID string) Route {
	trimmed := strings.TrimSpace(text)
	if cmd, arg := splitCommand(trimmed); cmd != "" {
		if route, ok := classifyCommandWord(cmd, arg, stickySessionID); ok {
			return route
		}
	}

	if stickySessionID == "" {
		return Route{Kind: RouteNoTarget}
	}
	return Route{Kind: RouteToSession, Message: trimmed}
}

// classifyCommandWord maps one slash word to its Route. ok is false when the
// word is not a command, which leaves the caller to route the text to the
// sticky session.
func classifyCommandWord(cmd, arg, stickySessionID string) (Route, bool) {
	switch cmd {
	case SessionListCommand:
		// "/ls" takes no argument; a trailing argument means the user meant
		// something else, so fall through to the session path.
		if arg == "" {
			return Route{Kind: RouteListSessions}, true
		}
	case SessionShowCommand:
		return sessionTargetCommand(RouteShowLastReply, arg, stickySessionID), true
	case SessionStopCommand:
		return sessionTargetCommand(RouteStopSession, arg, stickySessionID), true
	case SessionNewCommand:
		return Route{Kind: RouteNewSession, Arg: arg}, true
	case SessionHelpCommand:
		// Same rule as "/ls": a trailing argument falls through to the session.
		if arg == "" {
			return Route{Kind: RouteHelp}, true
		}
	case SessionStatusCommand:
		// A bare "/status" reports the sticky session; "/status 2" reports row
		// 2. It answers even with no target (the runner says "no session
		// selected"), so it never degrades to RouteNoTarget.
		return Route{Kind: RouteStatus, Arg: arg}, true
	case SessionModelCommand:
		// Bare "/model" lists; an argument selects by row number or name.
		if arg == "" {
			return Route{Kind: RouteListModels}, true
		}
		return Route{Kind: RouteSetModel, Arg: arg}, true
	case SessionPushCommand:
		// Bare "/push" shows the current setting; "on" / "off" sets it. The
		// argument is passed through verbatim so the handler can answer a bad
		// value with the usage line instead of silently sending it to the AI.
		return Route{Kind: RoutePushAlways, Arg: arg}, true
	}
	return Route{}, false
}

// sessionTargetCommand 处理「要指定一个会话」的命令（/show、/stop）：没给参数
// 也没粘着会话时没有可操作的目标，回 RouteNoTarget；否则带上参数走该命令。
func sessionTargetCommand(kind RouteKind, arg, stickySessionID string) Route {
	if arg == "" && stickySessionID == "" {
		return Route{Kind: RouteNoTarget}
	}
	return Route{Kind: kind, Arg: arg}
}

// splitCommand splits a trimmed message into its leading command word and the
// remaining argument, preserving the argument verbatim (a project path may
// contain spaces). Returns ("", "") when the message is not a leading slash
// word at all.
//
// The argument is the rest of the FIRST line only. A trailing block that is not
// part of the command must not become the argument: WeChat appends a quoted
// message after a blank line (see wechat.parseInbound), so "/show" sent as a
// reply to a push would otherwise parse as "/show <the quote>" and be rejected
// as a malformed session id.
func splitCommand(trimmed string) (cmd, arg string) {
	if !strings.HasPrefix(trimmed, "/") {
		return "", ""
	}
	idx := strings.IndexAny(trimmed, " \t\n")
	if idx < 0 {
		return trimmed, ""
	}
	rest := trimmed[idx+1:]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		rest = rest[:nl]
	}
	return trimmed[:idx], strings.TrimSpace(rest)
}

// ResolveTarget resolves a Route to a concrete session.
//
// An explicit target (route.SessionID non-empty, already resolved from "@N")
// wins outright. Otherwise the sticky session is used: stickySessionID is the
// user's recorded target and its title is read back for the confirmation
// reply. A sticky ID pointing at a deleted/archived session yields an error so
// the caller can ask the user to pick again rather than send into the void.
func ResolveTarget(messenger SessionMessenger, route Route, stickySessionID string) (sessionID, title string, err error) {
	if route.SessionID != "" {
		if messenger == nil {
			return "", "", fmt.Errorf("session messenger not available")
		}
		info, infoErr := messenger.GetSessionInfo(route.SessionID)
		if infoErr != nil {
			return "", "", fmt.Errorf("%w: %w", ErrSessionGone, infoErr)
		}
		return info.ID, info.Title, nil
	}

	if stickySessionID == "" {
		return "", "", fmt.Errorf("no target session")
	}
	if messenger == nil {
		return "", "", fmt.Errorf("session messenger not available")
	}
	info, err := messenger.GetSessionInfo(stickySessionID)
	if err != nil {
		// Keep the underlying error reachable via errors.Is/As: the localized
		// message is what the user sees, but callers may still want to match the
		// cause. Wrapping with %w (not errors.New) preserves that.
		return "", "", fmt.Errorf("%w: %w", ErrSessionGone, err)
	}
	return info.ID, info.Title, nil
}

// ErrSessionGone marks a resolve failure whose stored session no longer exists
// (deleted or archived since it was shown). Channels match it with errors.Is to
// refresh the numbered list instead of only reporting the failure: the numbers
// the user holds shifted with the deletion.
var ErrSessionGone = errors.New("session gone")

// ResolveCommandTarget resolves the target of a /show or /stop command.
//
// The argument is a row number from the list the user last saw. An empty
// argument means the sticky session, whose title is read back so the reply can
// name it. Returns an error when there is no sticky target at all — the caller
// turns that into the "/ls" hint rather than acting on a guess.
func ResolveCommandTarget(messenger SessionMessenger, scopeKey, arg, stickySessionID string) (sessionID, title string, err error) {
	if arg != "" {
		// The argument is a row of the list the user just saw: short ids are no
		// longer an addressing form, so a hex-looking argument is not a target.
		n, convErr := strconv.Atoi(arg)
		if convErr != nil || n < 1 {
			return "", "", errors.New(pickInvalidNotice(arg))
		}
		// Same rule as "@N", through the same function: an expired list is
		// refused instead of being re-read, which used to re-point "/stop 3" at
		// row 3 of a list the user had never seen.
		sessions, ok := pickableList(scopeKey, messenger)
		if !ok {
			return "", "", errors.New(T("PushPickNoList"))
		}
		if n > len(sessions) {
			return "", "", errors.New(T("PushPickOutOfRange", map[string]any{TemplateCount: len(sessions)}))
		}
		return sessions[n-1].ID, sessions[n-1].Title, nil
	}
	return ResolveTarget(messenger, Route{Kind: RouteToSession}, stickySessionID)
}

// FormatSessionLabel returns a human-readable label for a session.
//
// The session ID never appears: sessions are addressed by list number, so a
// label carrying a truncated ID only gave the user a second, unroutable name
// to read. An untitled session falls back to the untitled placeholder rather
// than to its ID, for the same reason.
func FormatSessionLabel(sessionID, sessionTitle string) string {
	return FormatSessionLabelIn("", sessionTitle)
}

// FormatSessionLabelIn is FormatSessionLabel with the session's project, so the
// same label shape is used wherever a session is named.
//
// The project leads because it is what tells two identically titled sessions
// apart; a notification that says only "fix the bug" leaves the user guessing
// which project ran it. The separator is a slash, and the project is its short
// name — the same one "/ls" prints, so the chat and the list never disagree.
func FormatSessionLabelIn(projectPath, sessionTitle string) string {
	title := strings.TrimSpace(sessionTitle)
	if title == "" {
		title = T("PushNoTitle")
	}
	project := ProjectShortName(projectPath)
	if project == "" {
		return title
	}
	return T("PushSessionLabelWithProject", map[string]any{
		"Project":     project,
		TemplateLabel: title,
	})
}
