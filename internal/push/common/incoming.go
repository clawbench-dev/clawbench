package common

import (
	"context"
	"strconv"
	"strings"
)

// IncomingHost is what a channel must provide to run the shared inbound-text
// pipeline. The three channels differ only in how a notice is sent, where a
// route is delivered and how the sticky target is stored, so that whole
// sequence lives here instead of three times.
type IncomingHost interface {
	CommandHost
	// Style and Channel describe how this channel renders command replies.
	Style() CommandStyle
	Channel() string
	// ReplyText answers with a plain notice (pick errors, expired list).
	ReplyText(ctx context.Context, body string) error
	// Deliver sends a message to the route's target session.
	Deliver(ctx context.Context, route Route)
	// NoTarget answers a message that has nowhere to go.
	NoTarget(ctx context.Context)
}

// HandleIncomingText runs the addressing rules every channel shares:
//
//   - a bare number right after a list selects that row as the current target;
//   - "@N" sends one message to row N;
//   - an address that cannot be applied (no such row, expired list, the retired
//     hex form) is answered with a notice instead of being delivered anywhere;
//   - otherwise the text is classified as command / plain message and routed.
//
// text is the message body; bodyText is what the command parser sees (Feishu
// strips a quoted block from it, WeChat passes the same string for both).
func HandleIncomingText(ctx context.Context, host IncomingHost, messenger SessionMessenger, text, bodyText string) {
	scope := host.ScopeKey()

	if n, err := strconv.Atoi(strings.TrimSpace(bodyText)); err == nil && n > 0 {
		if PickStateFor(scope) == PickFresh {
			selectRow(ctx, host, messenger, scope, n)
			return
		}
		// No list was ever shown here, so the number is ordinary text and
		// must reach the session like any other message.
	}

	if pick := ResolveAtPick(bodyText, scope, messenger); pick.Kind == AtHit {
		pick.Route.Message = PickPayload(text, bodyText, pick.Route.Message)
		// "@2" on its own is a switch, not a message: the user named the
		// session they want to talk to and said nothing yet. Delivering would
		// post an empty turn and make the AI answer nothing.
		if strings.TrimSpace(pick.Route.Message) == "" {
			selectRow(ctx, host, messenger, scope, pick.Row)
			return
		}
		host.Deliver(ctx, pick.Route)
		return
	} else if pick.Kind == AtMiss {
		// It looked like an address and cannot be applied. Saying so is the
		// whole point: falling through would deliver it as a plain message —
		// silently, and to a session the user did not name.
		_ = host.ReplyText(ctx, pick.Notice)
		return
	}

	route := ClassifyIncoming(bodyText, host.Target())
	if route.Kind == RouteToSession && route.SessionID == "" {
		route.Message = text
	}

	switch route.Kind {
	case RouteNoTarget:
		host.NoTarget(ctx)
	case RouteToSession:
		host.Deliver(ctx, route)
	default:
		NewRunner(host, messenger).Handle(ctx, route)
	}
}

// selectRow makes row n of the list the user last saw the current target.
func selectRow(ctx context.Context, host IncomingHost, messenger SessionMessenger, scope string, n int) {
	sessions, ok := RecallList(scope)
	if !ok {
		// The caller only reaches here with a list present; this is the list
		// disappearing underneath it, so show one rather than guessing.
		refreshList(ctx, host, messenger, T("PushPickNoList"))
		return
	}
	if n > len(sessions) {
		_ = host.ReplyText(ctx, T("PushPickOutOfRange", map[string]any{TemplateCount: len(sessions)}))
		return
	}
	session := sessions[n-1]
	// The stored list can name a session deleted since it was shown. Answering
	// with a notice alone leaves the user holding numbers that no longer line up
	// with anything, so hand back a freshly numbered list instead.
	if messenger != nil {
		if _, err := messenger.GetSessionInfo(session.ID); err != nil {
			refreshList(ctx, host, messenger, T("PushPickSessionGone"))
			return
		}
	}
	host.Remember(session.ID)
	_ = host.ReplyText(ctx, T("PushSelectedSession", map[string]any{
		TemplateLabel: FormatSessionLabelIn(session.ProjectPath, session.Title),
	}))
}

// refreshList re-reads the session list and sends it, so the numbers the user
// holds are replaced by ones that match the sessions that still exist. Used
// whenever a stored row turns out to be dead: the alternative is leaving the
// user with a table whose every number past the deleted one has shifted.
func refreshList(ctx context.Context, host IncomingHost, messenger SessionMessenger, note string) {
	if messenger == nil {
		_ = host.ReplyText(ctx, note)
		return
	}
	NewRunner(host, messenger).SendList(ctx, note)
}
