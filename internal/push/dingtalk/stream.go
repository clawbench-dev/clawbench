package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/client"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/payload"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/utils"
)

// bindLists caches the last "/bind" list per chat scope so "/bind <序号>"
// selects exactly what the user read, the Qoder contract. Without it a turn
// finishing between the two commands could re-sort the list and pin the wrong
// session. Keyed by chatScope.cacheKey: in a group the list — and the binding it
// selects — belongs to the whole group, not to whoever typed the command.
// Entries expire: a list read hours ago must not pin a session whose order has
// long since changed.
const bindListTTL = 10 * time.Minute

type bindListEntry struct {
	sessions []common.SessionInfo
	at       time.Time
}

var bindLists sync.Map // scope key -> bindListEntry

// loadBindList returns a cached list only while it is still fresh.
func loadBindList(scopeKey string) ([]common.SessionInfo, bool) {
	v, ok := bindLists.Load(scopeKey)
	if !ok {
		return nil, false
	}
	entry, ok := v.(bindListEntry)
	if !ok || time.Since(entry.at) > bindListTTL {
		bindLists.Delete(scopeKey)
		return nil, false
	}
	return entry.sessions, true
}

// startStream establishes the DingTalk Stream long-polling connection.
// This is non-blocking — the SDK manages reconnection internally.
func (m *Manager) startStream(ctx context.Context) error {
	cfg := m.config()
	cred := client.NewAppCredentialConfig(cfg.AppKey, cfg.AppSecret)
	m.streamCli = client.NewStreamClient(client.WithAppCredential(cred))

	// The chatbot route is registered on the raw frame, not through
	// RegisterChatBotCallbackRouter: the SDK's BotCallbackDataModel has no field
	// for text.isReplyMsg / text.repliedMsg, and the quoted message is half of
	// what a user means when they answer one (see quote.go).
	m.streamCli.RegisterRouter(utils.SubscriptionTypeKCallback, payload.BotMessageCallbackTopic, m.onChatBotFrame)
	// Register interactive-card callbacks on the SAME Stream connection. Cards
	// created with callbackType=STREAM post their submit action here; no public
	// endpoint is exposed.
	m.streamCli.RegisterCardCallbackRouter(m.onCardCallback)

	if err := m.streamCli.Start(ctx); err != nil {
		return err
	}

	slog.Info("dingtalk: stream connected")
	return nil
}

// onChatBotFrame is the raw /v1.0/im/bot/messages/get entry point. It decodes
// the frame twice: once into the SDK's model, once for the reply fields the SDK
// does not declare.
//
// The ack goes out BEFORE the message is handled. DingTalk re-sends any frame it
// does not get an answer for, and one turn legitimately takes seconds — waiting
// would deliver the same message to the session twice. Qoder does the same
// (socketCallBackResponse first, handler after — im/channel.mjs:93560), and
// catches the redelivery that still arrives on the msgId ledger below.
func (m *Manager) onChatBotFrame(ctx context.Context, df *payload.DataFrame) (*payload.DataFrameResponse, error) {
	data, textModel, err := decodeInboundFrame([]byte(df.Data))
	if err != nil {
		slog.Warn("dingtalk: cannot decode callback frame", "error", err)
		// A frame this build cannot read will not become readable on retry, so
		// acknowledge it rather than letting DingTalk redeliver forever.
		return payload.NewSuccessDataFrameResponse(), nil
	}
	if !markInboundSeen(data.MsgId) {
		slog.Info("dingtalk: duplicate callback frame dropped", "msg_id", data.MsgId)
		return payload.NewSuccessDataFrameResponse(), nil
	}
	// Commands reply over sessionWebhook, not the API. An empty webhook here
	// explains "message received but no reply" without any other log line,
	// because the SDK reply error is swallowed at every call site.
	slog.Info("dingtalk: inbound frame decoded", "msg_id", data.MsgId,
		"webhook_len", len(data.SessionWebhook), "msgtype", data.Msgtype)
	inboundWork.Add(1)
	go func() {
		defer inboundWork.Done()
		defer func() {
			if r := recover(); r != nil {
				// The success ack already went out, so DingTalk will NOT
				// redeliver this frame: releasing the id only lets a duplicate
				// that is already in flight be retried. A panic therefore
				// loses the message — log it as such instead of pretending a
				// redelivery will save it.
				slog.Error("dingtalk: inbound handler panicked, message lost (frame already acked)",
					"panic", r, "msg_id", data.MsgId)
				unmarkInboundSeen(data.MsgId)
			}
		}()
		if _, err := m.inbound(context.WithoutCancel(ctx), data, textModel); err != nil {
			slog.Warn("dingtalk: inbound handling failed (frame already acked; only an in-flight duplicate can retry)",
				"error", err, "msg_id", data.MsgId)
			unmarkInboundSeen(data.MsgId)
		}
	}()
	return payload.NewSuccessDataFrameResponse(), nil
}

// inboundSeenCap is how many msgIds are remembered, Qoder's bot.seen window
// (slice(-2000)): wide enough to cover a redelivery burst, small enough to stay
// a rounding error in memory.
const inboundSeenCap = 2000

// inboundSeen remembers the msgIds already accepted, so a redelivered frame is
// a no-op instead of a second turn. It is process-local: the window a
// redelivery can span is seconds, far inside one run of the server.
var inboundSeen = struct {
	mu    sync.Mutex
	ids   map[string]struct{}
	order []string
}{ids: map[string]struct{}{}}

// inboundWork counts the asynchronous inbound handlers (frame handling, media
// downloads). Production never waits on it; tests drain it before restoring
// package globals, so `go test -race` stays meaningful.
var inboundWork sync.WaitGroup

// markInboundSeen reports whether this msgId is new. An unnamed frame has no
// identity to dedupe on, so it is always accepted.
func markInboundSeen(msgID string) bool {
	if msgID == "" {
		return true
	}
	inboundSeen.mu.Lock()
	defer inboundSeen.mu.Unlock()
	if _, dup := inboundSeen.ids[msgID]; dup {
		return false
	}
	inboundSeen.ids[msgID] = struct{}{}
	inboundSeen.order = append(inboundSeen.order, msgID)
	if len(inboundSeen.order) > inboundSeenCap {
		oldest := inboundSeen.order[0]
		inboundSeen.order = inboundSeen.order[1:]
		delete(inboundSeen.ids, oldest)
	}
	return true
}

// unmarkInboundSeen releases an id whose handling failed. The frame was
// already acked, so this does not trigger a redelivery; it only lets a
// duplicate that is already in flight be processed instead of deduped away.
func unmarkInboundSeen(msgID string) {
	if msgID == "" {
		return
	}
	inboundSeen.mu.Lock()
	defer inboundSeen.mu.Unlock()
	if _, ok := inboundSeen.ids[msgID]; !ok {
		return
	}
	delete(inboundSeen.ids, msgID)
	for i, id := range inboundSeen.order {
		if id == msgID {
			inboundSeen.order = append(inboundSeen.order[:i], inboundSeen.order[i+1:]...)
			break
		}
	}
}

// decodeInboundFrame splits a callback frame into the SDK model plus the
// extended text object.
func decodeInboundFrame(raw []byte) (*chatbot.BotCallbackDataModel, *inboundTextModel, error) {
	data := &chatbot.BotCallbackDataModel{}
	if err := json.Unmarshal(raw, data); err != nil {
		return nil, nil, fmt.Errorf("dingtalk: decode callback: %w", err)
	}
	var wrapped struct {
		Text inboundTextModel `json:"text"`
	}
	if err := json.Unmarshal(raw, &wrapped); err != nil {
		return nil, nil, fmt.Errorf("dingtalk: decode quoted text: %w", err)
	}
	return data, &wrapped.Text, nil
}

// onChatBotMessage handles incoming messages from DingTalk users.
//
// A single chat auto-subscribes the sender; a group registers the conversation
// and its member instead (see inboundScope). Text is then routed by
// ClassifyIncoming: an explicit "@{shortID}" targets that session, "/ls" lists
// recent sessions, and anything else goes to the scope's sticky session. A
// file/picture message carries no text and always targets that sticky session.
//
// The callback returns immediately. DingTalk expects a prompt ack and re-sends
// the frame when it does not get one; downloading a file (two round trips plus
// the transfer) would exceed that budget and duplicate the message. Media
// downloads therefore run in a goroutine and reply over the session webhook
// once done.
func (m *Manager) onChatBotMessage(ctx context.Context, data *chatbot.BotCallbackDataModel) ([]byte, error) {
	return m.inbound(ctx, data, &inboundTextModel{Content: data.Text.Content})
}

func (m *Manager) inbound(ctx context.Context, data *chatbot.BotCallbackDataModel, textModel *inboundTextModel) ([]byte, error) {
	slog.Info("dingtalk: received message",
		"sender_id", data.SenderId,
		"sender_nick", data.SenderNick,
		"conversation_id", data.ConversationId,
		"conversation_type", data.ConversationType,
		"is_in_at_list", data.IsInAtList,
		"msgtype", data.Msgtype,
		"text", data.Text.Content,
		"quoted", textModel.isReply(),
	)

	// Every send this channel makes identifies itself with cfg.AppKey as
	// robotCode, so a callback naming a different robot belongs to another bot
	// sharing the app — Qoder drops those frames outright (messageRejectionReason,
	// im/channel.mjs:86714). An absent field is not a mismatch: the Go SDK
	// leaves it empty on some payload shapes.
	if appKey := m.config().AppKey; data.RobotCode != "" && appKey != "" && data.RobotCode != appKey {
		slog.Warn("dingtalk: frame addressed to another robot, ignored",
			"robot_code", data.RobotCode, "msg_id", data.MsgId)
		return []byte(""), nil
	}

	sc, accepted := inboundScope(data)
	if !accepted {
		slog.Debug("dingtalk: ignoring message the bot was not addressed in",
			"conversation_type", data.ConversationType, "is_in_at_list", data.IsInAtList)
		return []byte(""), nil
	}

	// Admission runs before anything is created: an unadmitted sender must not
	// end up subscribed, must not get a session, and must not have their message
	// routed at all. When it is refused, the frame is kept for replay so the
	// owner's "允许配对" also runs what the applicant already sent.
	if !m.admit(ctx, data, sc, func() {
		inboundWork.Add(1)
		go func() {
			defer inboundWork.Done()
			if _, err := m.inbound(context.WithoutCancel(ctx), data, textModel); err != nil {
				slog.Warn("dingtalk: replayed message failed", "error", err, "msg_id", data.MsgId)
			}
		}()
	}) {
		return []byte(""), nil
	}

	// Always register the sender regardless of command outcomes. A group writes
	// its own conversation-scoped rows: the member is not a push subscriber
	// unless they ever DM the bot, and a group row there would be an address the
	// single-chat send API cannot use.
	if db != nil {
		if sc.isGroup() {
			noteGroupMessage(sc)
		} else if err := db.UpsertSubscriber(sc.staffID, data.ConversationId, data.SenderNick, "stream"); err != nil {
			slog.Warn("dingtalk: auto-subscribe failed", "error", err, "staff_id", sc.staffID)
		} else {
			slog.Info("dingtalk: auto-subscribed user", "user_id", sc.staffID, "nick", data.SenderNick)
		}
	}

	// Parse the inbound message into the text the user composed and the media
	// it carried, then route on THAT TEXT. A richText message (text + images)
	// has an empty data.Text.Content, so routing on it would lose both the
	// "@{shortID}" target and the images.
	text, media := parseInbound(data.Msgtype, data)

	// A message quoting another one brings that message's attachments along:
	// they download through the same path and are numbered in the merged list,
	// which is what the 「引用附件」 line names.
	quote := parseQuote(textModel)
	var attachmentNote string
	if quote != nil {
		media, attachmentNote = mergeQuoteMedia(media, quote.media)
		quote.note = attachmentNote
	}

	// A message we could neither read text from nor download anything from
	// (audio, video, unknown types) must not become an empty send. Tell the
	// user instead of silently posting a blank message.
	if strings.TrimSpace(text) == "" && len(media) == 0 {
		// A blank TEXT message is Qoder's empty_content path: accepted and
		// dropped without a word (im/channel.mjs:72858). Answering "暂不支持该
		// 消息类型（text）" tells someone who typed a space that their message
		// type is broken, which sends them hunting for a setting that is fine.
		if strings.EqualFold(data.Msgtype, msgTypeText) {
			slog.Info("dingtalk: empty text message ignored", "msg_id", data.MsgId)
			return []byte(""), nil
		}
		m.replyUnsupported(ctx, data)
		return []byte(""), nil
	}

	// Anything with media needs a download, which must not block the ack —
	// DingTalk re-sends a frame it does not get acknowledged promptly, and a
	// download is two round trips plus the transfer.
	if len(media) > 0 {
		inboundWork.Add(1)
		go func() {
			defer inboundWork.Done()
			m.handleIncomingWithMedia(context.WithoutCancel(ctx), data, sc, text, media, quote)
		}()
		return []byte(""), nil
	}

	m.handleIncomingText(ctx, data, sc, text, quote)
	return []byte(""), nil
}

// inboundScope turns a callback into the routing scope the bot will act on, or
// ok=false when the message is not addressed to the bot at all.
//
// Group gating is DingTalk's own flag, not a text heuristic: the callback
// carries isInAtList ("是否在@列表中", see DingTalk's 机器人接收消息 message-body
// table; the Go SDK exposes it as
// chatbot.BotCallbackDataModel.IsInAtList), and the official Qoder plugin
// refuses a group message unless it is true —
// `conversationType === "2" && isInAtList !== true` → "not_mentioned"
// (im/channel.mjs:86724). That is also why "/command" words need an @ in a
// group: an unmentioned message never reaches the router.
//
// DingTalk strips the "@机器人" token out of text.content itself (its group
// callback sample sends " 你好" for a member who typed "@Bot 你好"), so the text
// needs no mention removal — only trimming.
func inboundScope(data *chatbot.BotCallbackDataModel) (chatScope, bool) {
	staffID := data.SenderStaffId
	if staffID == "" {
		slog.Warn("dingtalk: senderStaffId is empty, falling back to senderId", "sender_id", data.SenderId)
		staffID = data.SenderId
	}
	sc := chatScope{staffID: staffID, nick: data.SenderNick}

	switch data.ConversationType {
	case convTypeSingle:
		return sc, true
	case convTypeGroup:
		if !data.IsInAtList {
			return chatScope{}, false
		}
		// The whole group is one scope: one shared session, one shared card
		// space, one /bind target.
		sc.conversationID = data.ConversationId
		sc.groupName = data.ConversationTitle
		if sc.staffID == "" {
			// An external-group member has no staffId. The group can still talk
			// (the target is the conversation), but nothing person-keyed works:
			// no ledger, no approval card, no private fallback.
			slog.Warn("dingtalk: group sender has no staff id; person-keyed replies degraded",
				"conversation_id", sc.conversationID)
		}
		return sc, true
	default:
		return chatScope{}, false
	}
}

// groupSpeakerLine labels who is talking when a group's shared session receives
// a message, so the model can tell members apart across turns.
//
// The nickname is display text only. It is deliberately NOT an identity or a
// permission handle — Qoder says the same of a shared group (共享群聊不推断当前
// 成员身份): any member's message carries the same authority because the group
// paired as a whole.
func groupSpeakerLine(s chatScope, text string) string {
	if !s.isGroup() {
		return text
	}
	name := strings.TrimSpace(s.nick)
	if name == "" {
		name = strings.TrimSpace(s.staffID)
	}
	if name == "" {
		return text
	}
	if r := []rune(name); len(r) > groupSpeakerNameMaxRunes {
		name = string(r[:groupSpeakerNameMaxRunes])
	}
	return common.T("PushGroupSpeakerLine", map[string]any{"Name": name, "Text": text})
}

// groupSpeakerNameMaxRunes bounds the nickname that goes into a session's
// history; a DingTalk nickname is user data of no fixed length.
const groupSpeakerNameMaxRunes = 80

// mediaRef is one attachment to download: the downloadCode plus the filename to
// save it under. The name travels with the code because only the parser knows
// what the source message type implies (a picture has no name of its own).
type mediaRef struct {
	code     string
	filename string
}

// parseInbound extracts the user's text and the attachments to download from an
// inbound callback. It is the single place that knows how each DingTalk message
// type is shaped, so routing always sees real text.
//
// The text body normally lives in data.Text.Content; a richText message is the
// exception, carrying it inside data.Content instead. Both are handled here so
// the caller never has to know which.
func parseInbound(msgType string, data *chatbot.BotCallbackDataModel) (text string, media []mediaRef) {
	// DingTalk's own dispatch compares lowercased types (im/channel.mjs:86647);
	// a "RichText"/"TEXT" variant must not fall through to "unsupported".
	msgType = strings.ToLower(msgType)
	// file/picture: the attachment IS the whole message.
	if code, filename, ok := extractMedia(msgType, data.Content); ok {
		return "", []mediaRef{{code: code, filename: filename}}
	}
	if msgType == msgTypeRichText {
		rtText, codes, ok := parseRichText(data.Content)
		if !ok {
			return "", nil
		}
		refs := make([]mediaRef, 0, len(codes))
		for _, c := range codes {
			// A richText picture element carries no name; use the same derived
			// default the picture message type uses.
			refs = append(refs, mediaRef{code: c, filename: "image.png"})
		}
		return rtText, refs
	}
	// Text, and any type we do not model: the body is here when there is one,
	// and empty for types that carry no text (audio/video/unknown), which the
	// caller's guard turns into an "unsupported" hint.
	return data.Text.Content, nil
}

// classifyInbound routes one inbound message, with the one thing a plain
// ClassifyIncoming cannot know: whether it carries a quoted message.
//
// Qoder's gate is `commandEligible = msgtype === "text" && !quote &&
// !inboundError` (im/channel.mjs normalizeMessage) — a slash word inside a
// quoted reply is the user pointing at a message, not issuing a command, so it
// is delivered verbatim. "@短ID" still addresses a session in every case; that
// prefix is the documented escape hatch, not a command.
//
// The message-type half of Qoder's rule is deliberately not copied: a slash word
// sent WITH an attachment stays a command here, and handleIncomingWithMedia
// refuses it with an explanation. Treating it as ordinary caption text would
// discard the command silently, which is worse for the user than what Qoder does.
func classifyInbound(text, sticky string, quoted bool) common.Route {
	if !quoted {
		return common.ClassifyIncoming(text, sticky)
	}
	if shortID, msg, ok := common.ParseSessionCommand(text); ok {
		return common.Route{Kind: common.RouteToSession, ShortID: shortID, Message: msg}
	}
	if sticky == "" {
		return common.Route{Kind: common.RouteNoTarget}
	}
	return common.Route{Kind: common.RouteToSession, Message: strings.TrimSpace(text)}
}

// handleIncomingText routes a text message. It is synchronous because the
// session-list and error replies are cheap (the send itself is fire-and-forget
// into the queue), so the ack is not delayed meaningfully.
//
// quote is the replied-to message's context (nil for the ordinary case). It
// decides two things: the message can no longer be a slash command or a pending
// question's answer, and its text grows the quoted context block before delivery.
func (m *Manager) handleIncomingText(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope, text string, quote *inboundQuote) {
	// A pending text-fallback question consumes the next ordinary message as
	// its answer. Commands (and an explicit @target) stay commands so the user
	// can still /ls, /stop, or address another session while a question waits.
	// A quoted message is not an answer: its text is about another message.
	if pending := pendingAskForUser(sc.staffID); quote == nil && shouldConsumeAsTextAnswer(pending, text) {
		m.handleTextAnswer(ctx, data, sc, pending, text)
		return
	}

	sticky := m.defaultSessionID(sc)
	route := classifyInbound(text, sticky, quote != nil)
	if quote != nil && route.Kind == common.RouteToSession {
		route.Message = wrapQuoteEnvelope(route.Message, quote.text, quote.note)
	}

	switch route.Kind {
	case common.RouteListSessions:
		m.handleSessionList(ctx, data)
	case common.RouteShowLastReply:
		m.handleShowLastReply(ctx, data, sc, route.Arg)
	case common.RouteStopSession:
		m.handleStopSession(ctx, data, sc, route.Arg)
	case common.RouteNewSession:
		m.handleNewSession(ctx, data, sc, route.Arg, route.CommandLabel())
	case common.RouteBindSession:
		m.handleBindSession(ctx, data, sc, route.Arg)
	case common.RouteUnbindSession:
		m.handleUnbindSession(ctx, data, sc)
	case common.RouteHelp:
		m.handleHelp(ctx, data)
	case common.RouteStatus:
		m.handleStatus(ctx, data, sc, route.Arg)
	case common.RoutePending:
		m.handlePending(ctx, data, sc)
	case common.RouteListModels:
		m.handleModel(ctx, data, sc, "")
	case common.RouteSetModel:
		m.handleModel(ctx, data, sc, route.Arg)
	case common.RouteNoTarget:
		m.replyNoTarget(ctx, data)
	case common.RouteUnknownCommand:
		// Refuse the word instead of opening a turn to answer it (Qoder does the
		// same, channel.mjs:72561): the agent would spend a real turn learning
		// that the user mistyped.
		slog.Info("dingtalk: unknown command ignored", "command", route.CommandLabel())
		replier := chatbot.NewChatbotReplier()
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushUnknownCommand",
			map[string]any{common.TemplateCommand: route.CommandLabel()})))
	case common.RouteCommandUsage:
		// A real command carrying an argument it does not take: name the correct
		// usage instead of running it, swallowing it, or sending the typo to the
		// agent (channel.mjs:72563).
		slog.Info("dingtalk: command called with an unexpected argument", "command", route.CommandLabel())
		replier := chatbot.NewChatbotReplier()
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushCommandUsage",
			map[string]any{common.TemplateCommand: route.CommandLabel()})))
	case common.RouteToSession:
		m.deliverToSession(ctx, data, sc, route)
	}
}

// handleIncomingWithMedia downloads the message's attachments and sends them,
// together with any accompanying text, to the resolved target session. Runs in
// its own goroutine (see onChatBotMessage).
//
// The route is resolved from the parsed text first so an "@{shortID}" works for
// a media message exactly as it does for a text one; the resolved session also
// supplies ProjectPath, which is where the downloads land.
//
// quote carries the replied-to message's context: its attachments are already
// merged into media, and its text becomes the envelope prefix of the message.
func (m *Manager) handleIncomingWithMedia(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope, text string, media []mediaRef, quote *inboundQuote) {
	replier := chatbot.NewChatbotReplier()
	sticky := m.defaultSessionID(sc)

	route := classifyInbound(text, sticky, quote != nil)
	// A slash command is not addressed to a session, and Route.Message is empty
	// for one — falling through would post an empty message carrying the
	// attachments and silently drop the command word. Refuse instead of guessing
	// which half the user wanted.
	//
	// This must come BEFORE the "/ls" branch: /ls is a command too, and answering
	// it while discarding the attachment loses the user's file with no warning.
	if route.Kind.IsCommand() {
		slog.Info("dingtalk: command cannot carry attachments",
			"staff_id", sc.staffID, "command", route.CommandLabel(), "media", len(media))
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook,
			[]byte(common.CommandWithAttachmentText(route.CommandLabel())))
		return
	}
	if route.Kind == common.RouteNoTarget {
		m.replyNoTarget(ctx, data)
		return
	}

	if sessionMessenger == nil {
		slog.Warn("dingtalk: no session messenger for attachment")
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}

	sessionID, sessionTitle, err := common.ResolveTarget(sessionMessenger, route, sticky)
	if err != nil {
		slog.Warn("dingtalk: session command resolve failed", "error", err, "short_id", route.ShortID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(err.Error()))
		return
	}

	// ProjectPath decides where the downloads land, so it must come from the
	// resolved session — not the sticky one, which may differ when the user
	// named a target explicitly.
	info, err := sessionMessenger.GetSessionInfo(sessionID)
	if err != nil {
		slog.Warn("dingtalk: session unavailable", "error", err, "session_id", sessionID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionUnavailable")))
		return
	}

	entries, dl := m.downloadAll(ctx, media, info.ProjectPath)
	if len(entries) == 0 {
		// Nothing downloadable: report why rather than sending an empty message.
		slog.Warn("dingtalk: all media downloads failed",
			"session_id", sessionID, "requested", len(media), "failed", dl.failed)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(m.downloadFailureText(dl)))
		return
	}

	// One send carrying the text and every successfully downloaded file, so the
	// AI sees the question and its attachments as a single turn. A group message
	// is labelled with its speaker, since the shared session has no other way to
	// tell members apart.
	if quote != nil {
		route.Message = wrapQuoteEnvelope(route.Message, quote.text, quote.note)
	}
	if err := sessionMessenger.SendMessageToSession(sessionID, groupSpeakerLine(sc, route.Message), entries); err != nil {
		slog.Warn("dingtalk: send attachment to session failed", "error", err, "session_id", sessionID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSendFileFailed")+err.Error()))
		return
	}

	// Only a successful send moves the sticky target (mirrors deliverToSession),
	// so a failed one does not silently redirect the user's next message.
	m.rememberSession(sc, sessionID)
	if route.ShortID != "" {
		m.rememberSyncSession(sc, sessionID)
	}
	setTurnOrigin(sessionID, sc)
	target := targetOf(sc)
	WatchStreamCard(sessionID, target, m.sessionDisplayLabel(sessionID, sessionTitle))

	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		paths = append(paths, e.Path)
	}
	slog.Info("dingtalk: attachment sent to session",
		"session_id", sessionID, "count", len(entries), "paths", paths,
		"staff_id", sc.staffID, "conversation_id", sc.conversationID)

	m.replyAck(ctx, data, sessionID, sessionTitle, m.attachmentAckExtra(sessionID, sessionTitle, len(entries), dl))
}

// downloadOutcome summarizes a batch download for the user-facing reply.
type downloadOutcome struct {
	sent      int  // files that downloaded and were handed to the session
	failed    int  // files that could not be downloaded
	truncated bool // the request exceeded the per-message count cap
	tooLarge  bool // at least one failure was the size limit
}

// downloadAll downloads every code into projectPath.
//
// A partial failure is not fatal: the caller still sends what did download, so
// one bad image cannot discard a message that also carried a valid one.
func (m *Manager) downloadAll(ctx context.Context, media []mediaRef, projectPath string) (entries []model.FileEntry, out downloadOutcome) {
	maxFiles := common.AttachmentMaxFiles()
	if len(media) > maxFiles {
		slog.Warn("dingtalk: truncating attachments to the configured cap",
			"requested", len(media), "max", maxFiles)
		media = media[:maxFiles]
		out.truncated = true
	}

	for _, ref := range media {
		entry, err := m.downloadRef(ctx, ref, projectPath)
		if err != nil {
			slog.Warn("dingtalk: media download failed", "error", err, "filename", ref.filename)
			out.failed++
			if errors.Is(err, common.ErrAttachmentTooLarge) {
				out.tooLarge = true
			}
			continue
		}
		entries = append(entries, entry)
	}
	out.sent = len(entries)
	return entries, out
}

// downloadRef resolves one media reference and saves it under its filename.
func (m *Manager) downloadRef(ctx context.Context, ref mediaRef, projectPath string) (model.FileEntry, error) {
	url, err := m.resolveDownloadURL(ctx, ref.code)
	if err != nil {
		return model.FileEntry{}, err
	}
	entry, err := common.DownloadAttachment(m.httpClient, url, projectPath, ref.filename)
	if err != nil {
		return model.FileEntry{}, fmt.Errorf("dingtalk: %w", err)
	}
	return entry, nil
}

// downloadFailureText explains why nothing could be sent. The size-limit case
// names the configured cap, which is the actionable part for the user.
func (m *Manager) downloadFailureText(out downloadOutcome) string {
	if out.tooLarge {
		return common.T("PushFileTooLarge", map[string]any{"MaxMB": common.AttachmentMaxBytes() / (1024 * 1024)})
	}
	if out.failed > 1 {
		return common.T("PushFilesDownloadFailed", map[string]any{common.TemplateCount: out.failed})
	}
	return common.T("PushFileDownloadFailed")
}

// attachmentAckExtra builds the warning part of the acknowledgement: only a
// partial download failure or a truncated attachment list produces text (and
// with it a Markdown receipt instead of the plain reaction chip). A fully
// successful send returns "".
func (m *Manager) attachmentAckExtra(sessionID, sessionTitle string, sent int, out downloadOutcome) string {
	var sb strings.Builder
	if out.failed > 0 {
		fmt.Fprintf(&sb, "%s", common.T("PushPartialDownloadFailed", map[string]any{common.TemplateCount: out.failed}))
	}
	if out.truncated {
		if sb.Len() > 0 {
			sb.WriteString("\n\n")
		}
		fmt.Fprintf(&sb, "%s", common.T("PushAttachmentsTruncated", map[string]any{
			"Max": common.AttachmentMaxFiles(), "Sent": sent,
		}))
	}
	return sb.String()
}

// replyUnsupported tells the user the message type is not handled, instead of
// posting an empty message to the session (which is what used to happen).
func (m *Manager) replyUnsupported(ctx context.Context, data *chatbot.BotCallbackDataModel) {
	slog.Info("dingtalk: unsupported message type", "msgtype", data.Msgtype)
	replier := chatbot.NewChatbotReplier()
	_ = replier.SimpleReplyText(ctx, data.SessionWebhook,
		[]byte(common.T("PushUnsupportedMsgType", map[string]any{"Type": data.Msgtype})))
}

// deliverToSession resolves the route's target and sends the message, then
// records the target as the scope's sticky session.
func (m *Manager) deliverToSession(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope, route common.Route) {
	replier := chatbot.NewChatbotReplier()
	sticky := m.defaultSessionID(sc)

	sessionID, sessionTitle, err := common.ResolveTarget(sessionMessenger, route, sticky)
	if err != nil {
		slog.Warn("dingtalk: session command resolve failed", "error", err, "short_id", route.ShortID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(err.Error()))
		return
	}

	// SendMessageToSession routes through the unified enqueue path
	// (EnqueueAndMaybeStart): if the session is running the message is queued
	// and the drain loop picks it up; if not, the execution is started. The B2
	// self-heal inside handles the drain-loop exit race, so no separate
	// IsSessionRunning branching is needed here.
	//
	// A group message carries its speaker label so the shared session can tell
	// members apart; the label is display text, never an identity grant.
	if err := sessionMessenger.SendMessageToSession(sessionID, groupSpeakerLine(sc, route.Message), nil); err != nil {
		slog.Warn("dingtalk: send message to session failed", "error", err, "session_id", sessionID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSendMessageFailed")+err.Error()))
		return
	}

	// Only a successful send moves the sticky target, so a failed one does not
	// silently redirect the user's next message.
	m.rememberSession(sc, sessionID)
	// Bidirectional sync follows only an explicit @短ID. A later @ to another
	// session replaces this marker; sticky/bound addressing never sets it.
	if route.ShortID != "" {
		m.rememberSyncSession(sc, sessionID)
	}

	// Arm the AI card for this turn (no-op unless ai_card_template_id is set) in
	// the chat the message came from, and remember that chat for the rest of the
	// turn's notifications (ask card space, approval recipient, delivery ledger).
	setTurnOrigin(sessionID, sc)
	target := targetOf(sc)
	WatchStreamCard(sessionID, target, m.sessionDisplayLabel(sessionID, sessionTitle))

	slog.Info("dingtalk: message sent to session", "session_id", sessionID,
		"msg", route.Message, "conversation_id", sc.conversationID)
	m.replyAck(ctx, data, sessionID, sessionTitle, "")
}

// replyAck acknowledges the inbound message. The primary form is the 👌收到
// text reaction on the user's own message (Qoder-style: the receipt never
// becomes a second chat bubble). extra carries warnings that must stay
// visible (failed or truncated attachments); with warnings, or when the
// reaction API is unavailable, a Markdown receipt is sent instead.
//
// This is what makes the DingTalk conversation feel alive before the model has
// produced anything: without it the user stares at an empty chat until the
// final push arrives.
func (m *Manager) replyAck(ctx context.Context, data *chatbot.BotCallbackDataModel, sessionID, sessionTitle, extra string) {
	if extra == "" && m.addReceivedEmotion(ctx, data) {
		return
	}
	replier := chatbot.NewChatbotReplier()
	heading := m.sessionDisplayLabel(sessionID, sessionTitle)
	body := "### " + heading + "\n\n" + common.T("PushAckProcessing")
	if extra != "" {
		body += "\n\n" + extra
	}
	_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook, []byte(common.T("PushAckTitle")), []byte(body))
}

// bindDB is the optional DB surface for /bind. Kept out of common.PushDB so
// Feishu/WeChat test doubles do not need no-op methods.
type bindDB interface {
	GetBoundSessionID(userID string) (string, error)
	SetBoundSessionID(userID, sessionID string) error
	ClearBoundSessionID(userID string) error
	// SetSyncSessionID marks the single session this user is syncing with
	// DingTalk. Only an explicit @短ID writes it; see rememberSyncSession.
	SetSyncSessionID(userID, sessionID string) error
}

func bindStore() bindDB {
	if db == nil {
		return nil
	}
	store, _ := db.(bindDB)
	return store
}

// defaultSessionID is the target for messages without "@{shortID}":
// an explicit /bind wins, then the sticky session from the last successful
// send. This mirrors QoderWork's task binding while keeping the existing
// sticky behavior for users who never bind.
//
// The lookup is scope-shaped: a group reads the group's own binding and sticky
// target (the group shares one session, so one member's /bind is everyone's),
// while a single chat keeps the per-person rows.
func (m *Manager) defaultSessionID(sc chatScope) string {
	if sc.isGroup() {
		store := groupStore()
		if store == nil {
			return ""
		}
		id, err := store.GetGroupBoundSessionID(sc.conversationID)
		if err != nil {
			slog.Warn("dingtalk: read group binding failed", "error", err, "conversation_id", sc.conversationID)
		} else if id != "" {
			return id
		}
		id, err = store.GetGroupLastSessionID(sc.conversationID)
		if err != nil {
			slog.Warn("dingtalk: read group sticky target failed", "error", err, "conversation_id", sc.conversationID)
			return ""
		}
		return id
	}

	if store := bindStore(); store != nil {
		if id, err := store.GetBoundSessionID(sc.staffID); err == nil && id != "" {
			return id
		}
	}
	return m.lastSessionID(sc.staffID)
}

// lastSessionID reads the user's sticky target, treating any failure as "none
// recorded" so the caller falls back to the "/ls" hint instead of failing the
// whole message.
func (m *Manager) lastSessionID(staffID string) string {
	if db == nil {
		return ""
	}
	id, err := db.GetLastSessionID(staffID)
	if err != nil {
		slog.Warn("dingtalk: read last session id failed", "error", err, "staff_id", staffID)
		return ""
	}
	return id
}

// rememberSession records the sticky target of one scope. A failure is logged
// but not surfaced: the message was already sent, and the user simply gets the
// "/ls" hint on their next unprefixed message.
func (m *Manager) rememberSession(sc chatScope, sessionID string) {
	if sc.isGroup() {
		groupAction("record group sticky target", func(store groupDB) error {
			return store.SetGroupLastSessionID(sc.conversationID, sessionID)
		})
		return
	}
	if db == nil {
		return
	}
	if err := db.SetLastSessionID(sc.staffID, sessionID); err != nil {
		slog.Warn("dingtalk: record last session id failed", "error", err, "staff_id", sc.staffID)
	}
}

// rememberSyncSession marks the one session this chat is bidirectionally
// syncing with the Web/desktop UI. It is called ONLY for a message that
// explicitly named a session with "@{shortID}": a new @ replaces the previous
// marker, so at any time one chat syncs one session. Sticky targets and /bind
// still address ordinary messages but deliberately do not enable sync.
func (m *Manager) rememberSyncSession(sc chatScope, sessionID string) {
	if sessionID == "" {
		return
	}
	if sc.isGroup() {
		groupAction("record group sync session", func(store groupDB) error {
			return store.SetGroupSyncSessionID(sc.conversationID, sessionID)
		})
		return
	}
	store := bindStore()
	if store == nil {
		return
	}
	if err := store.SetSyncSessionID(sc.staffID, sessionID); err != nil {
		slog.Warn("dingtalk: record sync session id failed", "error", err, "staff_id", sc.staffID)
	}
}

// handleShowLastReply resends the target session's last finalized AI reply.
//
// The target is the command's argument or the sticky session; when neither
// exists the user gets the same "/ls" hint as any other untargeted message. A
// session with no finished reply gets an explicit hint rather than an empty
// message.
func (m *Manager) handleShowLastReply(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope, arg string) {
	replier := chatbot.NewChatbotReplier()
	if sessionMessenger == nil {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}

	sessionID, title, err := common.ResolveCommandTarget(sessionMessenger, arg, m.defaultSessionID(sc))
	if err != nil {
		slog.Warn("dingtalk: show target resolve failed", "error", err, "arg", arg)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(err.Error()))
		return
	}

	label := common.FormatSessionLabel(sessionID, title)
	// Sample the running state BEFORE the read so the note and the text describe
	// the same moment: a turn that finishes in between would otherwise be
	// labeled "still running" while the text already includes it.
	running := sessionMessenger.IsSessionRunning(sessionID)
	text, ok, err := sessionMessenger.LastAssistantReply(sessionID)
	if err != nil {
		slog.Warn("dingtalk: read last reply failed", "error", err, "session_id", sessionID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionUnavailable")))
		return
	}

	body := "### " + common.T("PushShowTitle") + "\n" +
		common.T("PushShowSessionLabel", map[string]any{common.TemplateLabel: label}) + "\n\n"
	if ok && running {
		// The streaming row is deliberately excluded, so the text below belongs
		// to the PREVIOUS turn. Without this note the user reads it as the answer
		// to the question they just asked.
		body += common.T("PushShowRunning") + "\n\n"
	}
	if !ok {
		body += common.T("PushShowEmpty")
		_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook,
			[]byte(common.T("PushShowTitle")), []byte(body))
		return
	}
	// The full reply, split over the webhook instead of truncated at 4000
	// runes: the intro rides on the first segment so short answers stay a
	// single message.
	m.replyLongMarkdown(ctx, data.SessionWebhook, common.T("PushShowTitle"), body, text)
}

// handleStopSession stops the target session and drops its queue.
//
// The reply distinguishes "was running" from "already idle": a silent success
// on an idle session looks identical to a failed cancel, and the cleared count
// is the only evidence the queue was touched.
func (m *Manager) handleStopSession(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope, arg string) {
	replier := chatbot.NewChatbotReplier()
	if sessionMessenger == nil {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}

	sessionID, title, err := common.ResolveCommandTarget(sessionMessenger, arg, m.defaultSessionID(sc))
	if err != nil {
		slog.Warn("dingtalk: stop target resolve failed", "error", err, "arg", arg)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(err.Error()))
		return
	}

	wasRunning, cleared, err := sessionMessenger.StopAndClearSession(sessionID)
	if err != nil {
		slog.Warn("dingtalk: stop session failed", "error", err, "session_id", sessionID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(err.Error()))
		return
	}

	key := "PushStoppedIdle"
	if wasRunning {
		key = "PushStoppedRunning"
	}
	body := "### " + common.T("PushStoppedTitle") + "\n" +
		common.T(key, map[string]any{
			common.TemplateLabel: common.FormatSessionLabel(sessionID, title),
			common.TemplateCount: cleared,
		})
	_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook,
		[]byte(common.T("PushStoppedTitle")), []byte(body))
}

// handleNewSession renders the project list for a bare "/new", or creates an
// empty session in the selected project and makes it the sticky target.
func (m *Manager) handleNewSession(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope, arg, command string) {
	replier := chatbot.NewChatbotReplier()
	if sessionMessenger == nil {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}

	projects, err := sessionMessenger.ListProjects()
	if err != nil {
		slog.Warn("dingtalk: list projects failed", "error", err)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushNewListFailed")))
		return
	}

	if strings.TrimSpace(arg) == "" {
		_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook,
			[]byte(common.T("PushNewTitle")), []byte(common.RenderProjectList(projects, dingtalkPreviewMaxRunes, command)))
		return
	}

	path, ref, err := common.SelectProject(projects, arg)
	if err != nil {
		slog.Warn("dingtalk: project selector failed", "error", err, "arg", arg)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(err.Error()))
		return
	}

	sessionID, _, err := sessionMessenger.CreateSessionInProject(path)
	if err != nil {
		slog.Warn("dingtalk: create session failed", "error", err, "path", path)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(err.Error()))
		return
	}
	// Only a successful create moves the sticky target, mirroring deliverToSession.
	m.rememberSession(sc, sessionID)

	body := "### " + common.T("PushNewTitle") + "\n" +
		common.T("PushNewCreated", map[string]any{
			common.TemplateProject: path,
			common.TemplateID:      common.ShortSessionID(sessionID),
		})
	if !ref.Exists {
		body += "\n\n" + common.T("PushNewProjectMissingDir")
	}
	_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook,
		[]byte(common.T("PushNewTitle")), []byte(body))
}

// handleBindSession pins a session as the scope's default target, the ClawBench
// analogue of QoderWork's "/bind". A bare command lists recent sessions; the
// argument is either the 1-based list index or an 8+ hex short ID.
//
// In a group the pin is the whole group's: Qoder pairs a group as one scope
// (群配对以整个群为范围), so whoever @-mentions the bot with "/bind 2" moves the
// group's default, and the reply says so instead of implying it was personal.
func (m *Manager) handleBindSession(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope, arg string) {
	replier := chatbot.NewChatbotReplier()
	if sessionMessenger == nil {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}
	if !bindAvailable(sc) {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}

	sessions, err := sessionMessenger.ListRecentSessions(common.BindLimitMax)
	if err != nil {
		slog.Warn("dingtalk: list sessions for bind failed", "error", err)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSubscribedListFailedDingtalk")))
		return
	}

	arg = strings.TrimSpace(arg)
	limit, isLimit := common.ParseBindLimit(arg)
	if isLimit {
		if limit <= len(sessions) {
			sessions = sessions[:limit]
		}
		arg = ""
	} else if arg != "" && strings.HasPrefix(arg, "--") {
		// Any other "--flag" is a malformed option, not a session id: say so
		// instead of trying to resolve it as one.
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushBindLimitUsage")))
		return
	}

	if arg == "" {
		if len(sessions) == 0 {
			_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSubscribedNoSessionsDingtalk")))
			return
		}
		introKey := "PushBindIntro"
		if sc.isGroup() {
			introKey = "PushBindIntroGroup"
		}
		var sb strings.Builder
		sb.WriteString("### " + common.T("PushBindTitle") + "\n")
		sb.WriteString(common.T(introKey) + "\n\n")
		for i, s := range sessions {
			title := s.Title
			if title == "" {
				title = common.T("PushNoTitle")
			}
			project := s.ProjectPath
			if project == "" {
				project = common.T("PushNoProject")
			}
			stamp := common.FormatRelativeTime(s.UpdatedAt, time.Now())
			if stamp != "" {
				stamp = " · " + stamp
			}
			fmt.Fprintf(&sb, "%d. **%s** (`%s`) — %s%s\n", i+1, title, common.ShortSessionID(s.ID), project, stamp)
		}
		sb.WriteString("\n" + common.T("PushBindLimitUsage"))
		bindLists.Store(sc.cacheKey(), bindListEntry{sessions: sessions, at: time.Now()})
		_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook, []byte(common.T("PushBindTitle")), []byte(sb.String()))
		return
	}

	// A numbered pick reads the list the user actually saw; an argument that
	// is not a number is a session prefix and resolves against the live set.
	if cached, ok := loadBindList(sc.cacheKey()); ok {
		if _, convErr := strconv.Atoi(arg); convErr == nil {
			sessions = cached
		}
	}

	var sessionID, title string
	if idx, convErr := strconv.Atoi(strings.TrimSpace(arg)); convErr == nil {
		if idx < 1 || idx > len(sessions) {
			_ = replier.SimpleReplyText(ctx, data.SessionWebhook,
				[]byte(common.T("PushBindOutOfRange", map[string]any{common.TemplateCount: len(sessions)})))
			return
		}
		sessionID, title = sessions[idx-1].ID, sessions[idx-1].Title
	} else {
		sessionID, title, err = common.ResolveShortSessionID(sessionMessenger, strings.TrimSpace(arg))
		if err != nil {
			_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(err.Error()))
			return
		}
	}

	if err := setBindTarget(sc, sessionID); err != nil {
		slog.Warn("dingtalk: bind session failed", "error", err, "session_id", sessionID,
			"staff_id", sc.staffID, "conversation_id", sc.conversationID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushBindFailed")))
		return
	}
	// A binding also becomes the sticky target so /unbind leaves the scope on
	// the session it was just using instead of a stale older one.
	m.rememberSession(sc, sessionID)

	doneKey := "PushBindDone"
	if sc.isGroup() {
		doneKey = "PushBindDoneGroup"
	}
	label := common.FormatSessionLabel(sessionID, title)
	body := "### " + common.T("PushBindTitle") + "\n" +
		common.T(doneKey, map[string]any{
			common.TemplateLabel: label,
			common.TemplateID:    common.ShortSessionID(sessionID),
		})
	_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook, []byte(common.T("PushBindTitle")), []byte(body))
}

// bindAvailable reports whether the scope's binding store is reachable. A group
// needs the group table; without it /bind would silently bind nothing.
func bindAvailable(sc chatScope) bool {
	if sc.isGroup() {
		return groupStore() != nil
	}
	return bindStore() != nil
}

// setBindTarget pins a session for the scope: the whole group, or one person.
func setBindTarget(sc chatScope, sessionID string) error {
	if !sc.isGroup() {
		return bindStore().SetBoundSessionID(sc.staffID, sessionID)
	}
	store := groupStore()
	if store == nil {
		return errNoGroupStore
	}
	return store.SetGroupBoundSessionID(sc.conversationID, sessionID)
}

// getBindTarget reads the scope's pinned session ("" when none).
func getBindTarget(sc chatScope) (string, error) {
	if !sc.isGroup() {
		if store := bindStore(); store != nil {
			return store.GetBoundSessionID(sc.staffID)
		}
		return "", nil
	}
	store := groupStore()
	if store == nil {
		return "", errNoGroupStore
	}
	return store.GetGroupBoundSessionID(sc.conversationID)
}

// clearBindTarget drops the scope's pinned session.
func clearBindTarget(sc chatScope) error {
	if !sc.isGroup() {
		return bindStore().ClearBoundSessionID(sc.staffID)
	}
	store := groupStore()
	if store == nil {
		return errNoGroupStore
	}
	return store.ClearGroupBoundSessionID(sc.conversationID)
}

// handleUnbindSession clears the pinned session. The sticky target is kept, so
// after /unbind the default falls back to the session the scope last used. In a
// group this unpins the whole group, matching how the pin was set.
func (m *Manager) handleUnbindSession(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope) {
	replier := chatbot.NewChatbotReplier()
	if !bindAvailable(sc) {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}
	bound, err := getBindTarget(sc)
	if err != nil {
		slog.Warn("dingtalk: read binding failed", "error", err, "staff_id", sc.staffID,
			"conversation_id", sc.conversationID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushUnbindFailed")))
		return
	}
	if bound == "" {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushUnbindNone")))
		return
	}
	if err := clearBindTarget(sc); err != nil {
		slog.Warn("dingtalk: clear binding failed", "error", err, "staff_id", sc.staffID,
			"conversation_id", sc.conversationID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushUnbindFailed")))
		return
	}
	doneKey := "PushUnbindDone"
	if sc.isGroup() {
		doneKey = "PushUnbindDoneGroup"
	}
	_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T(doneKey)))
}

// handleStatus reports the current session and whether a turn is running in
// it, the Qoder "/status" contract. An argument names another session by
// short ID; without one the scope's default target is reported, and a scope
// with no target yet gets the hint rather than an error.
func (m *Manager) handleStatus(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope, arg string) {
	replier := chatbot.NewChatbotReplier()
	if sessionMessenger == nil {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}

	sessionID, title, err := common.ResolveCommandTarget(sessionMessenger, strings.TrimSpace(arg), m.defaultSessionID(sc))
	if err != nil {
		if strings.TrimSpace(arg) == "" {
			_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushNoSessionSelected")))
			return
		}
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(err.Error()))
		return
	}

	state := common.T("PushStatusIdle")
	if sessionMessenger.IsSessionRunning(sessionID) {
		state = common.T("PushStatusRunning")
	}
	_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushStatusBody", map[string]any{
		"Label": common.FormatSessionLabel(sessionID, title),
		"ID":    common.ShortSessionID(sessionID),
		"State": state,
	})))
}

// handleModel is the Qoder "/model" contract: a bare command lists the models
// the session's agent offers and marks the one in effect, and "/model <序号|ID>"
// switches to one. It always acts on the scope's current session — a model
// belongs to a session, and naming another one is what "@短ID" is for.
func (m *Manager) handleModel(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope, selector string) {
	replier := chatbot.NewChatbotReplier()
	switcher, ok := sessionMessenger.(common.ModelSwitcher)
	if sessionMessenger == nil || !ok {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook,
			[]byte(common.T("PushCommandUnsupportedHere", map[string]any{common.TemplateCommand: common.SessionModelCommand})))
		return
	}
	sticky := m.defaultSessionID(sc)
	if sticky == "" {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushNoSessionSelected")))
		return
	}
	sessionID, title, err := common.ResolveTarget(sessionMessenger, common.Route{Kind: common.RouteToSession}, sticky)
	if err != nil {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(err.Error()))
		return
	}

	models, current, err := switcher.ListSessionModels(sessionID)
	if err != nil {
		slog.Warn("dingtalk: model list failed", "error", err, "session_id", sessionID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushModelListFailed")))
		return
	}
	label := common.FormatSessionLabel(sessionID, title)
	if len(models) == 0 {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook,
			[]byte(common.T("PushNoModelsAvailable", map[string]any{common.TemplateLabel: label})))
		return
	}

	selector = strings.TrimSpace(selector)
	if selector == "" {
		m.replyModelList(ctx, data, label, models, current)
		return
	}

	idx := -1
	if n, convErr := strconv.Atoi(selector); convErr == nil && n >= 1 && n <= len(models) {
		idx = n - 1
	} else {
		for i, mo := range models {
			if strings.EqualFold(mo.ID, selector) || strings.EqualFold(mo.Label, selector) {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		// Naming the range is the actionable part of this reply.
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook,
			[]byte(common.T("PushModelUnknown", map[string]any{
				common.TemplateCount: len(models),
				common.TemplateValue: selector,
			})))
		return
	}
	if err := switcher.SetSessionModel(sessionID, models[idx].ID); err != nil {
		slog.Warn("dingtalk: model switch failed", "error", err, "session_id", sessionID, "model", models[idx].ID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook,
			[]byte(common.T("PushModelSwitchFailed")+err.Error()))
		return
	}
	// A busy agent defers the switch to the next prompt rather than refusing it,
	// which is still the outcome the user asked for; the wording says so.
	_ = replier.SimpleReplyText(ctx, data.SessionWebhook,
		[]byte(common.T("PushModelSelected", map[string]any{
			"Model":   models[idx].Label,
			"Session": label,
		})))
	slog.Info("dingtalk: session model switched", "session_id", sessionID, "model", models[idx].ID)
}

// replyModelList renders the model picker as a numbered list, the /bind style:
// the number is what the user replies with, so it must be the list they see.
func (m *Manager) replyModelList(ctx context.Context, data *chatbot.BotCallbackDataModel, label string, models []common.ModelOption, current string) {
	replier := chatbot.NewChatbotReplier()
	lines := make([]string, 0, len(models)+2)
	lines = append(lines, common.T("PushModelTitle", map[string]any{common.TemplateLabel: label}))
	for i, mo := range models {
		suffix := ""
		if mo.ID == current {
			suffix = common.T("PushModelCurrentMark")
		}
		lines = append(lines, fmt.Sprintf("%d. %s%s", i+1, mo.Label, suffix))
	}
	lines = append(lines, common.T("PushModelSelectHint"))
	_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(strings.Join(lines, "\n")))
}

// handlePending reports the CURRENT interaction, matching Qoder's "/pending"
// (im/channel.mjs:72173-72187): unlike our old text list it does not enumerate
// every request. States are checked in Qoder's order — empty, owned by another
// member (queued), resolved, uncertain, otherwise re-render the current card.
//
// Deliberate difference: Qoder's "resolved"/"uncertain" states come from a
// per-card submission ledger it owns. Our answer path (ask.go) has no such
// registry — a resolved card is already locked by the callback itself
// (PushAskCardResolved) and a failed submission immediately answers
// PushAnswerSubmitUnconfirmed — so /pending cannot distinguish those two after
// the fact and re-renders a still-live card instead. This is called out in the
// report rather than faked with a second, conflicting state source.
func (m *Manager) handlePending(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope) {
	replier := chatbot.NewChatbotReplier()
	mine := pendingAskForUser(sc.staffID)
	approvals := pendingApprovalsForUser(sc.staffID)

	// A group shares one session and one card; the ask is registered under the
	// member whose turn is running. Find it by conversation, not by sender.
	sharedAsk := pendingAskInChat(sc)
	// A card with no owner belongs to the chat — any member may answer it, so
	// treat it as the caller's current card rather than as someone else's.
	if mine == nil && sharedAsk != nil && sharedAsk.UserID == "" {
		mine = sharedAsk
	}

	// interactionQueued: a live request in this chat awaits its requester. The
	// card is real, but this user may not act on it; offering it would be a lie.
	if mine == nil && len(approvals) == 0 && pendingOwnedByOther(sc, sharedAsk, m.defaultSessionID(sc)) {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushInteractionQueued")))
		return
	}

	// interactionEmpty: nothing is waiting on this user.
	if mine == nil && len(approvals) == 0 {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushPendingEmpty")))
		return
	}

	// A live question card wins over approvals, the same priority Qoder uses
	// (userQuestion first, channel.mjs:72153). Re-render it instead of listing.
	if mine != nil {
		m.replayPendingAsk(ctx, data, mine)
		return
	}

	// Approvals are locked to their terminal state at click time (approval.go),
	// so what remains here is still actionable — name the tools and sessions.
	var lines []string
	for _, p := range approvals {
		lines = append(lines, common.T("PushPendingApprovalLine", map[string]any{
			"Label": common.FormatSessionLabel(p.SessionID, p.SessionTitle),
			"Tool":  p.ToolName,
		}))
	}
	body := "### " + common.T("PushPendingTitle") + "\n\n" + strings.Join(lines, "\n\n")
	_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook, []byte(common.T("PushPendingTitle")), []byte(body))
}

// pendingAskInChat finds the live question card addressed to this chat,
// regardless of which member owns it. Only groups need the chat lookup: a
// single chat's card is already found by pendingAskForUser. Reading askStore
// under its own lock is safe — /pending only observes it, never mutates it.
func pendingAskInChat(sc chatScope) *pendingAsk {
	if !sc.isGroup() {
		return nil
	}
	askStore.Lock()
	defer askStore.Unlock()
	askStore.cleanupLocked(time.Now())
	for _, p := range askStore.byTrack {
		if pendingAskScope(p).conversationID == sc.conversationID {
			cp := *p
			return &cp
		}
	}
	return nil
}

// pendingOwnedByOther reports whether a live request in this chat belongs to a
// different member — Qoder's interactionQueued (channel.mjs:72181). Both the
// shared ask and a group approval are keyed to their requester's userId.
func pendingOwnedByOther(sc chatScope, shared *pendingAsk, sessionID string) bool {
	if !sc.isGroup() {
		return false
	}
	if shared != nil && shared.UserID != "" && shared.UserID != sc.staffID {
		return true
	}
	if sessionID == "" {
		return false
	}
	approvals.mu.Lock()
	defer approvals.mu.Unlock()
	approvals.cleanupLocked(time.Now())
	for _, p := range approvals.byTrack {
		if p.UserID != "" && p.UserID != sc.staffID && p.SessionID == sessionID {
			return true
		}
	}
	return false
}

// replayPendingAsk re-presents the still-live question — Qoder's /pending
// re-renders the current card (channel.mjs:72185) instead of listing requests.
// askFallbackMarkdown is the textual form of the very same card, so an option
// the user types next still consumes the pending answer.
func (m *Manager) replayPendingAsk(ctx context.Context, data *chatbot.BotCallbackDataModel, p *pendingAsk) {
	body := askFallbackMarkdown(m.sessionDisplayLabel(p.SessionID, p.SessionTitle), p.Questions)
	if len(p.Questions) > 1 {
		// Qoder's interactionText adds interactionProgress (current/total) only
		// for a multi-question card (channel.mjs:48318). Our count line carries
		// that same "how many questions" information, so keep it ONLY here: for
		// one question it would add a line Qoder never shows. This is the one
		// deliberate wording difference from Qoder's re-render.
		body += "\n\n" + common.T("PushPendingAskLine", map[string]any{
			"Label": common.FormatSessionLabel(p.SessionID, p.SessionTitle),
			"Count": len(p.Questions),
		})
	}
	m.replyLongMarkdown(ctx, data.SessionWebhook, common.T("PushAskTitle"), body, "")
}

// handleHelp replies with the command reference. The body comes from the shared
// i18n string (see common.HelpText) so all three channels list the same
// commands. Qoder's help closes with an answer hint and a group-mention note
// (channel.mjs:48230-48232); our PushHelpAnswer deliberately describes typing
// an answer, because ClawBench has no /answer command.
func (m *Manager) handleHelp(ctx context.Context, data *chatbot.BotCallbackDataModel) {
	replier := chatbot.NewChatbotReplier()
	body := "### " + common.T("PushHelpTitle") + "\n\n" + common.HelpText() +
		"\n\n" + common.T("PushHelpAnswer") + "\n\n" + common.T("PushHelpGroupMention")
	_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook,
		[]byte(common.T("PushHelpTitle")), []byte(body))
}

// replyNoTarget tells the user how to pick a session. It is the fallback when
// no sticky target exists yet (a first-time sender, or a message after the
// previous session was archived/deleted).
func (m *Manager) replyNoTarget(ctx context.Context, data *chatbot.BotCallbackDataModel) {
	replier := chatbot.NewChatbotReplier()
	_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushNoSessionSelected")))
}

// handleSessionList lists recent sessions so the user can pick one to send a message to.
func (m *Manager) handleSessionList(ctx context.Context, data *chatbot.BotCallbackDataModel) {
	replier := chatbot.NewChatbotReplier()

	if sessionMessenger == nil {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSubscribedNoAvailableDingtalk")))
		return
	}

	sessions, err := sessionMessenger.ListRecentSessions(10)
	if err != nil {
		slog.Warn("dingtalk: list sessions failed", "error", err)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSubscribedListFailedDingtalk")))
		return
	}

	if len(sessions) == 0 {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSubscribedNoSessionsDingtalk")))
		return
	}

	var sb strings.Builder
	sb.WriteString("### " + common.T("PushSessionListTitle") + "\n" + common.T("PushSessionListIntro") + "\n\n")

	// Group sessions by project path
	type group struct {
		project string
		items   []common.SessionInfo
	}
	var groups []group
	groupIdx := map[string]int{}
	for _, s := range sessions {
		project := s.ProjectPath
		if project == "" {
			project = common.T("PushNoProject")
		}
		if idx, ok := groupIdx[project]; ok {
			groups[idx].items = append(groups[idx].items, s)
		} else {
			groupIdx[project] = len(groups)
			groups = append(groups, group{project: project, items: []common.SessionInfo{s}})
		}
	}

	for _, g := range groups {
		fmt.Fprintf(&sb, "**%s**\n", g.project)
		for _, s := range g.items {
			id := common.ShortSessionID(s.ID)
			title := s.Title
			if title == "" {
				title = common.T("PushNoTitle")
			}
			running := ""
			if sessionMessenger.IsSessionRunning(s.ID) {
				running = " 🟢"
			}
			fmt.Fprintf(&sb, "- **@%s** %s%s\n", id, title, running)
		}
		sb.WriteString("\n")
	}
	if err := replier.SimpleReplyMarkdown(ctx, data.SessionWebhook, []byte(common.T("PushSessionListTitle")), []byte(sb.String())); err != nil {
		// The webhook only exists on the callback payload and has been observed
		// empty on raw-frame registrations. Fall back to the robot API, which
		// resolves the chat from sender/conversation ids instead.
		slog.Warn("dingtalk: /ls webhook reply failed, retrying via robot API", "error", err, "webhook_len", len(data.SessionWebhook))
		target := userTarget(data.SenderStaffId)
		if data.ConversationType == convTypeGroup {
			target = chatTarget{conversationID: data.ConversationId}
		}
		if err := m.sendLongMarkdown(ctx, target, common.T("PushSessionListTitle"), sb.String()); err != nil {
			slog.Warn("dingtalk: /ls robot API reply failed", "error", err)
		}
	}
}
