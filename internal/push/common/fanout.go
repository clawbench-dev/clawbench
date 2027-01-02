package common

import (
	"context"
	"log/slog"
	"time"
)

// FanOutTimeout bounds one whole broadcast. Fire-and-forget: past this the
// notification is simply dropped rather than retried.
const FanOutTimeout = 15 * time.Second

// SubscriptionSource is what a broadcast needs from the subscriber store.
type SubscriptionSource interface {
	GetSubscribers() ([]SubscriberInfo, error)
}

// ConnectedClients reports whether a UI is currently open, which suppresses
// the push: a user looking at the app does not need the same event in IM.
type ConnectedClients interface {
	HasConnectedClients() bool
}

// FanOutArgs is one notification broadcast.
type FanOutArgs struct {
	// Channel names the backend in logs ("dingtalk", "feishu", "wechat").
	Channel string
	// Mode is the push_mode this channel answers to; the broadcast is a no-op
	// unless the configured mode is exactly this one.
	Mode string
	// Title is used for logs only (WeChat sends the body alone).
	Title string
	// Clients suppresses the broadcast while a UI is connected, unless
	// push_always is on (see PushAlways).
	Clients ConnectedClients
	// Subscribers is the recipient list.
	Subscribers SubscriptionSource
	// SkipUser, when set, drops a subscriber without being an error. WeChat
	// uses it for rows the protocol cannot reach.
	SkipUser func(SubscriberInfo) bool
	// Send delivers to one subscriber.
	Send func(ctx context.Context, sub SubscriberInfo) error
}

// FanOut pushes one notification to every subscriber, and reports whether at
// least one got it.
//
// The suppression rule lives here rather than in each channel so all three
// behave identically — including the over-suppression on desktop, which is
// deliberate:
//
//	On desktop browsers WS connections persist when the tab is backgrounded, so
//	IM notifications may be over-suppressed. This is acceptable because:
//	1. On Android (the primary IM use case), WS disconnects on background, so
//	   foreground detection is accurate.
//	2. On desktop, native browser notifications are the primary channel
//	   (push_mode=native), so IM over-suppression is a non-issue.
func FanOut(ctx context.Context, args FanOutArgs) bool {
	if PushMode() != args.Mode {
		// Skipping is by design here, so it must still be visible: "no
		// notification arrived" and "the notification was suppressed" look
		// identical from a phone, and at Debug level every one of these was
		// invisible in a default deployment.
		slog.Info(args.Channel+": push skipped", "reason", "push-mode", "mode", PushMode(), "title", args.Title)
		return false
	}

	if args.Clients != nil && args.Clients.HasConnectedClients() && !PushAlways() {
		slog.Info(args.Channel+": push skipped", "reason", "client-online", "title", args.Title)
		return false
	}

	subscribers, err := args.Subscribers.GetSubscribers()
	if err != nil {
		slog.Warn(args.Channel+": get subscribers failed", "error", err)
		return false
	}
	if len(subscribers) == 0 {
		slog.Info(args.Channel+": push skipped", "reason", "no-subscriber", "title", args.Title)
		return false
	}

	ctx, cancel := context.WithTimeout(ctx, FanOutTimeout)
	defer cancel()

	sent := 0
	for _, sub := range subscribers {
		if args.SkipUser != nil && args.SkipUser(sub) {
			continue
		}
		if err := args.Send(ctx, sub); err != nil {
			slog.Warn(args.Channel+": send failed", "error", err, "user_id", sub.UserID)
			continue
		}
		sent++
	}

	slog.Debug(args.Channel+": sent notifications", "sent", sent, "total", len(subscribers), "title", args.Title)
	return sent > 0
}
