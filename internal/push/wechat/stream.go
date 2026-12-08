package wechat

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"clawbench/internal/push/common"

	ilink "github.com/openilink/openilink-sdk-go"
)

// onInbound handles one message from the long-poll stream.
//
// It runs synchronously inside the poll loop, so it returns as soon as the
// routing decision is made: a media download is several network round trips and
// would stall every message queued behind it. Downloads therefore run in a
// goroutine (see handleIncomingWithMedia).
//
// Replies carry the context token from THIS message, not a value looked up per
// reply: it is the token the platform expects to see echoed back, and it costs
// no extra query.
func (m *Manager) onInbound(ctx context.Context, msg ilink.WeixinMessage) {
	// Only 1:1 chats from a human. Group messages carry GroupID, and bot
	// echoes carry MsgTypeBot — replying to our own echo would loop.
	//
	// Group support is not merely unverified: the outbound message struct has no
	// group addressing field at all (only ToUserID), so a group reply cannot be
	// expressed with this SDK.
	if msg.MessageType != ilink.MsgTypeUser || msg.GroupID != "" {
		slog.Debug("wechat: ignoring non-1:1 message",
			"message_type", msg.MessageType, "group_id", msg.GroupID)
		return
	}

	userID := msg.FromUserID
	if userID == "" {
		slog.Warn("wechat: inbound message without from_user_id")
		return
	}
	token := msg.ContextToken

	text, media := parseInbound(msg)

	slog.Info("wechat: received message",
		"user_id", userID,
		"text", text,
		"media_count", len(media),
		"has_context_token", token != "")

	// Always auto-subscribe, regardless of what the message turns out to be:
	// the subscription is what makes outbound push possible at all.
	if db != nil {
		if err := db.UpsertSubscriber(userID, msg.SessionID, "", "stream"); err != nil {
			slog.Warn("wechat: auto-subscribe failed", "error", err, "user_id", userID)
		}
		// Persist the reply token. This is the whole reason the column exists:
		// the SDK's cache is process-local, so without it every restart would
		// disable push until the user messaged again.
		if token != "" {
			if err := db.SetContextToken(userID, token); err != nil {
				slog.Warn("wechat: persist context token failed", "error", err, "user_id", userID)
			}
		}
	}

	// Nothing readable and nothing downloadable: say so instead of posting an
	// empty message into a session.
	if strings.TrimSpace(text) == "" && len(media) == 0 {
		m.replyUnsupported(ctx, userID, describeUnsupported(msg), token)
		return
	}

	if len(media) > 0 {
		go m.handleIncomingWithMedia(ctx, userID, token, text, media)
		return
	}

	m.handleIncomingText(ctx, userID, token, text)
}

// mediaRef is one attachment to download.
type mediaRef struct {
	kind     string // "image" | "file" | "video"
	filename string
	item     ilink.MessageItem
	// declaredSize is the size the platform claims, used to reject an oversized
	// attachment before buffering it. 0 means unknown.
	declaredSize int64
}

// parseInbound extracts the user's text and the attachments from a message.
//
// WeChat can mix a text item with media items in one message, so unlike a
// Feishu "file" message the text is not necessarily empty. There is no title
// field, so the "route on the title-less body but send the full text" split
// that Feishu needs collapses into a single string.
//
// A quoted message (RefMsg) contributes a prefix. ilink.ExtractText prepends it,
// but that would push a leading "@N" off the start of the string and
// defeat the ^-anchored address match — so the quote is appended at the END
// instead, where it cannot break routing.
func parseInbound(msg ilink.WeixinMessage) (text string, media []mediaRef) {
	var parts []string
	var quoted []string

	for i := range msg.ItemList {
		item := &msg.ItemList[i]
		if piece := textOfItem(item); piece != "" {
			parts = append(parts, piece)
		}
		if q := quoteText(item.RefMsg); q != "" {
			quoted = append(quoted, q)
		}
		if ref, ok := mediaOfItem(item); ok {
			media = append(media, ref)
		}
	}

	text = strings.Join(parts, "\n")
	if len(quoted) > 0 {
		text = strings.TrimSpace(text + "\n\n" + strings.Join(quoted, "\n"))
	}
	return text, media
}

// textOfItem returns the user-composed text an item carries, or "".
//
// Voice prefers the platform's speech-to-text. A raw .silk payload is useless to
// every AI backend, and decoding it would require an injected SILK decoder
// (breaking the zero-dependency property) for something the model cannot consume
// anyway.
func textOfItem(item *ilink.MessageItem) string {
	switch item.Type {
	case ilink.ItemText:
		if item.TextItem != nil {
			return item.TextItem.Text
		}
	case ilink.ItemVoice:
		if item.VoiceItem != nil {
			return item.VoiceItem.Text
		}
	}
	return ""
}

// mediaOfItem converts a downloadable item into a mediaRef, reporting false for
// text/voice items and for malformed media without a CDN descriptor.
func mediaOfItem(item *ilink.MessageItem) (mediaRef, bool) {
	switch item.Type {
	case ilink.ItemImage:
		if item.ImageItem != nil && item.ImageItem.Media != nil {
			return mediaRef{
				kind:         "image",
				filename:     "image.png",
				item:         *item,
				declaredSize: imageSize(item.ImageItem),
			}, true
		}
	case ilink.ItemFile:
		if item.FileItem != nil && item.FileItem.Media != nil {
			name := item.FileItem.FileName
			if name == "" {
				name = "attachment"
			}
			return mediaRef{
				kind:         "file",
				filename:     name,
				item:         *item,
				declaredSize: parseLen(item.FileItem.Len),
			}, true
		}
	case ilink.ItemVideo:
		if item.VideoItem != nil && item.VideoItem.Media != nil {
			return mediaRef{
				kind:         "video",
				filename:     "video.mp4",
				item:         *item,
				declaredSize: item.VideoItem.VideoSize,
			}, true
		}
	}
	return mediaRef{}, false
}

// quoteText renders a quoted message as a trailing block.
//
// The bracketed prefix is localized rather than written inline: this text is
// shown to the user, so it must follow the configured language like every other
// bot reply (the push backends run without an HTTP request, hence common.T).
func quoteText(ref *ilink.RefMessage) string {
	if ref == nil {
		return ""
	}
	var body string
	if ref.MessageItem != nil {
		if ref.MessageItem.TextItem != nil {
			body = ref.MessageItem.TextItem.Text
		} else if ilink.IsMediaItem(ref.MessageItem) {
			body = common.T("PushQuoteMedia")
		}
	}
	label := common.T("PushQuoteLabel")
	switch {
	case ref.Title != "" && body != "":
		return fmt.Sprintf("[%s: %s | %s]", label, ref.Title, body)
	case body != "":
		return fmt.Sprintf("[%s: %s]", label, body)
	case ref.Title != "":
		return fmt.Sprintf("[%s: %s]", label, ref.Title)
	default:
		return ""
	}
}

// imageSize returns the largest declared dimension of an image item, used for
// the pre-download size check.
func imageSize(img *ilink.ImageItem) int64 {
	size := img.HDSize
	if img.MidSize > size {
		size = img.MidSize
	}
	if img.ThumbSize > size {
		size = img.ThumbSize
	}
	return size
}

// parseLen converts the string-typed FileItem.Len into a byte count, returning
// 0 when it is absent or unparseable.
func parseLen(s string) int64 {
	var n int64
	if _, err := fmt.Sscanf(strings.TrimSpace(s), "%d", &n); err != nil {
		return 0
	}
	return n
}

// describeUnsupported names the message type for the user-facing reply.
func describeUnsupported(msg ilink.WeixinMessage) string {
	for _, item := range msg.ItemList {
		switch item.Type {
		case ilink.ItemVoice:
			return "voice"
		case ilink.ItemImage:
			return "image"
		case ilink.ItemFile:
			return "file"
		case ilink.ItemVideo:
			return "video"
		}
	}
	return "unknown"
}

// handleIncomingText routes a text message.
func (m *Manager) handleIncomingText(ctx context.Context, userID, token, text string) {
	common.HandleIncomingText(ctx, m.commandHost(userID, token), sessionMessenger, text, text)
}

// commandRunner wires this channel's send/target/format behavior into the
// shared command logic (see internal/push/common/command_runner.go).
func (m *Manager) commandHost(userID, token string) wechatCommandHost {
	return wechatCommandHost{m: m, userID: userID, token: token}
}

func (m *Manager) commandRunner(userID, token string) *common.Runner {
	return common.NewRunner(m.commandHost(userID, token), sessionMessenger)
}

// wechatCommandHost is the only channel-specific part of the commands: WeChat
// has no message titles, and every body must be flattened to plain text.
type wechatCommandHost struct {
	m      *Manager
	userID string
	token  string
}

func (h wechatCommandHost) Send(ctx context.Context, _, body string) error {
	return h.m.SendText(ctx, h.userID, body, h.token)
}

func (h wechatCommandHost) SendText(ctx context.Context, body string) error {
	return h.m.SendText(ctx, h.userID, body, h.token)
}

func (h wechatCommandHost) Target() string { return h.m.lastSessionID(h.userID) }

func (h wechatCommandHost) Remember(sessionID string) {
	h.m.rememberSession(h.userID, sessionID)
}

func (h wechatCommandHost) FormatReply(text string) string { return truncateForWeChat(text) }

func (h wechatCommandHost) FormatText(text string, keep ...string) string {
	return stripMarkdownKeeping(text, keep...)
}

func (h wechatCommandHost) ScopeKey() string { return h.userID }

func (h wechatCommandHost) ReplyText(ctx context.Context, body string) error {
	return h.SendText(ctx, body)
}

func (h wechatCommandHost) Deliver(ctx context.Context, route common.Route) {
	h.m.deliverToSession(ctx, h.userID, h.token, route)
}

func (h wechatCommandHost) NoTarget(ctx context.Context) {
	h.m.commandRunner(h.userID, h.token).NoTarget(ctx)
}

func (h wechatCommandHost) Style() common.CommandStyle { return wechatCommandStyle }

func (h wechatCommandHost) Channel() string { return "wechat" }

// wechatCommandStyle keeps WeChat's existing rendering: plain text, no message
// title on the list, and a plain running marker.
var wechatCommandStyle = common.CommandStyle{
	TitleInBody:         false,
	HelpTitleInBody:     true,
	ListTitleInBody:     false,
	RunningMark:         " *",
	IntroKey:            "PushSessionListIntroWechat",
	NoAvailableKey:      "PushSubscribedNoAvailableWechat",
	ListFailedKey:       "PushSubscribedListFailedWechat",
	NoSessionsKey:       "PushSubscribedNoSessionsWechat",
	MaxProjectListRunes: wechatPreviewMaxRunes,
}

// deliverToSession resolves the route's target, sends the message, then records
// the target as the user's sticky session.
func (m *Manager) deliverToSession(ctx context.Context, userID, token string, route common.Route) {
	sticky := m.lastSessionID(userID)

	sessionID, sessionTitle, err := common.ResolveTarget(sessionMessenger, route, sticky)
	if err != nil {
		slog.Warn("wechat: session command resolve failed", "error", err, "session_id", route.SessionID)
		// The stored session was deleted: report it AND hand back a fresh list,
		// because every number past the deleted one has shifted.
		if errors.Is(err, common.ErrSessionGone) {
			m.commandRunner(userID, token).SendList(ctx, common.T("PushPickSessionGone"))
			return
		}
		_ = m.SendText(ctx, userID, err.Error(), token)
		return
	}

	sessionLabel := common.FormatSessionLabel(sessionID, sessionTitle)

	// SendMessageToSession routes through the unified enqueue path: running
	// sessions get the message queued for the drain loop, idle sessions start an
	// execution. Its B2 self-heal covers the drain-loop exit race.
	if err := sessionMessenger.SendMessageToSession(sessionID, route.Message, nil); err != nil {
		slog.Warn("wechat: send message to session failed", "error", err, "session_id", sessionID)
		_ = m.SendText(ctx, userID, common.T("PushSendMessageFailed")+err.Error(), token)
		return
	}

	// Only a successful send moves the sticky target.
	m.rememberSession(userID, sessionID)

	slog.Info("wechat: message sent to session", "session_id", sessionID, "msg", route.Message)
	_ = m.SendText(ctx, userID,
		common.T("PushSentToSessionPlain", map[string]any{"Label": sessionLabel}), token)
}

// replyUnsupported tells the user the message type is not handled, instead of
// posting an empty message to the session.
func (m *Manager) replyUnsupported(ctx context.Context, userID, kind, token string) {
	slog.Info("wechat: unsupported message type", "kind", kind)
	_ = m.SendText(ctx, userID,
		common.T("PushUnsupportedMsgType", map[string]any{"Type": kind}), token)
}

// lastSessionID reads the user's sticky target, treating any failure as "none
// recorded" so the caller falls back to the "/ls" hint.
func (m *Manager) lastSessionID(userID string) string {
	if db == nil {
		return ""
	}
	id, err := db.GetLastSessionID(userID)
	if err != nil {
		slog.Warn("wechat: read last session id failed", "error", err, "user_id", userID)
		return ""
	}
	return id
}

// rememberSession records the sticky target. A failure is logged but not
// surfaced: the message was already sent.
func (m *Manager) rememberSession(userID, sessionID string) {
	if db == nil {
		return
	}
	if err := db.SetLastSessionID(userID, sessionID); err != nil {
		slog.Warn("wechat: record last session id failed", "error", err, "user_id", userID)
	}
}
