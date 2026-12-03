package dingtalk

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"clawbench/internal/model"
	"clawbench/internal/push/common"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/client"
)

// startStream establishes the DingTalk Stream long-polling connection.
// This is non-blocking — the SDK manages reconnection internally.
func (m *Manager) startStream(ctx context.Context) error {
	cred := client.NewAppCredentialConfig(m.cfg.AppKey, m.cfg.AppSecret)
	m.streamCli = client.NewStreamClient(client.WithAppCredential(cred))

	// Register chatbot message handler for auto-subscribe
	m.streamCli.RegisterChatBotCallbackRouter(m.onChatBotMessage)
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

// onChatBotMessage handles incoming messages from DingTalk users.
//
// Every inbound message auto-subscribes the sender. Text is then routed by
// ClassifyIncoming: an explicit "@{shortID}" targets that session, "/ls" lists
// recent sessions, and anything else goes to the user's sticky session (the
// one they last addressed). A file/picture message carries no text and always
// targets the sticky session.
//
// The callback returns immediately. DingTalk expects a prompt ack and re-sends
// the frame when it does not get one; downloading a file (two round trips plus
// the transfer) would exceed that budget and duplicate the message. Media
// downloads therefore run in a goroutine and reply over the session webhook
// once done.
func (m *Manager) onChatBotMessage(ctx context.Context, data *chatbot.BotCallbackDataModel) ([]byte, error) {
	slog.Info("dingtalk: received message",
		"sender_id", data.SenderId,
		"sender_nick", data.SenderNick,
		"conversation_id", data.ConversationId,
		"conversation_type", data.ConversationType,
		"msgtype", data.Msgtype,
		"text", data.Text.Content,
	)

	if data.ConversationType != "1" {
		slog.Debug("dingtalk: ignoring non-single-chat message", "type", data.ConversationType)
		return []byte(""), nil
	}

	staffID := data.SenderStaffId
	if staffID == "" {
		slog.Warn("dingtalk: senderStaffId is empty, falling back to senderId", "sender_id", data.SenderId)
		staffID = data.SenderId
	}

	// Always auto-subscribe regardless of command outcomes
	if db != nil {
		if err := db.UpsertSubscriber(staffID, data.ConversationId, data.SenderNick, "stream"); err != nil {
			slog.Warn("dingtalk: auto-subscribe failed", "error", err, "staff_id", staffID)
		} else {
			slog.Info("dingtalk: auto-subscribed user", "user_id", staffID, "nick", data.SenderNick)
		}
	}

	// Parse the inbound message into the text the user composed and the media
	// it carried, then route on THAT TEXT. A richText message (text + images)
	// has an empty data.Text.Content, so routing on it would lose both the
	// "@{shortID}" target and the images.
	text, media := parseInbound(data.Msgtype, data)

	// A message we could neither read text from nor download anything from
	// (audio, video, unknown types) must not become an empty send. Tell the
	// user instead of silently posting a blank message.
	if strings.TrimSpace(text) == "" && len(media) == 0 {
		m.replyUnsupported(ctx, data)
		return []byte(""), nil
	}

	// Anything with media needs a download, which must not block the ack —
	// DingTalk re-sends a frame it does not get acknowledged promptly, and a
	// download is two round trips plus the transfer.
	if len(media) > 0 {
		go m.handleIncomingWithMedia(context.WithoutCancel(ctx), data, staffID, text, media)
		return []byte(""), nil
	}

	m.handleIncomingText(ctx, data, staffID, text)
	return []byte(""), nil
}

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

// handleIncomingText routes a text message. It is synchronous because the
// session-list and error replies are cheap (the send itself is fire-and-forget
// into the queue), so the ack is not delayed meaningfully.
func (m *Manager) handleIncomingText(ctx context.Context, data *chatbot.BotCallbackDataModel, staffID, text string) {
	// A pending text-fallback question consumes the next ordinary message as
	// its answer. Commands (and an explicit @target) stay commands so the user
	// can still /ls, /stop, or address another session while a question waits.
	if pending := pendingAskForUser(staffID); shouldConsumeAsTextAnswer(pending, text) {
		m.handleTextAnswer(ctx, data, staffID, pending, text)
		return
	}

	sticky := m.defaultSessionID(staffID)
	route := common.ClassifyIncoming(text, sticky)

	switch route.Kind {
	case common.RouteListSessions:
		m.handleSessionList(ctx, data)
	case common.RouteShowLastReply:
		m.handleShowLastReply(ctx, data, staffID, route.Arg)
	case common.RouteStopSession:
		m.handleStopSession(ctx, data, staffID, route.Arg)
	case common.RouteNewSession:
		m.handleNewSession(ctx, data, staffID, route.Arg)
	case common.RouteBindSession:
		m.handleBindSession(ctx, data, staffID, route.Arg)
	case common.RouteUnbindSession:
		m.handleUnbindSession(ctx, data, staffID)
	case common.RouteHelp:
		m.handleHelp(ctx, data)
	case common.RouteNoTarget:
		m.replyNoTarget(ctx, data)
	case common.RouteToSession:
		m.deliverToSession(ctx, data, staffID, route)
	}
}

// handleIncomingWithMedia downloads the message's attachments and sends them,
// together with any accompanying text, to the resolved target session. Runs in
// its own goroutine (see onChatBotMessage).
//
// The route is resolved from the parsed text first so an "@{shortID}" works for
// a media message exactly as it does for a text one; the resolved session also
// supplies ProjectPath, which is where the downloads land.
func (m *Manager) handleIncomingWithMedia(ctx context.Context, data *chatbot.BotCallbackDataModel, staffID, text string, media []mediaRef) {
	replier := chatbot.NewChatbotReplier()
	sticky := m.defaultSessionID(staffID)

	route := common.ClassifyIncoming(text, sticky)
	// A slash command is not addressed to a session, and Route.Message is empty
	// for one — falling through would post an empty message carrying the
	// attachments and silently drop the command word. Refuse instead of guessing
	// which half the user wanted.
	//
	// This must come BEFORE the "/ls" branch: /ls is a command too, and answering
	// it while discarding the attachment loses the user's file with no warning.
	if route.Kind.IsCommand() {
		slog.Info("dingtalk: command cannot carry attachments",
			"staff_id", staffID, "command", route.Kind.CommandWord(), "media", len(media))
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook,
			[]byte(common.CommandWithAttachmentText(route.Kind.CommandWord())))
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
	// AI sees the question and its attachments as a single turn.
	if err := sessionMessenger.SendMessageToSession(sessionID, route.Message, entries); err != nil {
		slog.Warn("dingtalk: send attachment to session failed", "error", err, "session_id", sessionID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSendFileFailed")+err.Error()))
		return
	}

	// Only a successful send moves the sticky target (mirrors deliverToSession),
	// so a failed one does not silently redirect the user's next message.
	m.rememberSession(staffID, sessionID)

	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		paths = append(paths, e.Path)
	}
	slog.Info("dingtalk: attachment sent to session",
		"session_id", sessionID, "count", len(entries), "paths", paths, "staff_id", staffID)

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

// attachmentAckExtra builds the attachment part of the immediate receipt,
// noting any partial failure or truncation so the user knows the message was
// not delivered in full.
func (m *Manager) attachmentAckExtra(sessionID, sessionTitle string, sent int, out downloadOutcome) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s",
		common.T("PushSentToSessionBold", map[string]any{common.TemplateLabel: common.FormatSessionLabel(sessionID, sessionTitle)}))
	if sent > 1 {
		fmt.Fprintf(&sb, "%s", common.T("PushFilesCount", map[string]any{common.TemplateCount: sent}))
	}
	if out.failed > 0 {
		fmt.Fprintf(&sb, "\n\n%s", common.T("PushPartialDownloadFailed", map[string]any{common.TemplateCount: out.failed}))
	}
	if out.truncated {
		fmt.Fprintf(&sb, "\n\n%s", common.T("PushAttachmentsTruncated", map[string]any{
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
// records the target as the user's sticky session.
func (m *Manager) deliverToSession(ctx context.Context, data *chatbot.BotCallbackDataModel, staffID string, route common.Route) {
	replier := chatbot.NewChatbotReplier()
	sticky := m.defaultSessionID(staffID)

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
	if err := sessionMessenger.SendMessageToSession(sessionID, route.Message, nil); err != nil {
		slog.Warn("dingtalk: send message to session failed", "error", err, "session_id", sessionID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSendMessageFailed")+err.Error()))
		return
	}

	// Only a successful send moves the sticky target, so a failed one does not
	// silently redirect the user's next message.
	m.rememberSession(staffID, sessionID)

	slog.Info("dingtalk: message sent to session", "session_id", sessionID, "msg", route.Message)
	m.replyAck(ctx, data, sessionID, sessionTitle, "")
}

// replyAck posts the immediate "received, processing" receipt. extra appends
// attachment details (an empty extra leaves just the ack).
//
// This is what makes the DingTalk conversation feel alive before the model has
// produced anything: without it the user stares at an empty chat until the
// final push arrives.
func (m *Manager) replyAck(ctx context.Context, data *chatbot.BotCallbackDataModel, sessionID, sessionTitle, extra string) {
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
func (m *Manager) defaultSessionID(staffID string) string {
	if store := bindStore(); store != nil {
		if id, err := store.GetBoundSessionID(staffID); err == nil && id != "" {
			return id
		}
	}
	return m.lastSessionID(staffID)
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

// rememberSession records the sticky target. A failure is logged but not
// surfaced: the message was already sent, and the user simply gets the "/ls"
// hint on their next unprefixed message.
func (m *Manager) rememberSession(staffID, sessionID string) {
	if db == nil {
		return
	}
	if err := db.SetLastSessionID(staffID, sessionID); err != nil {
		slog.Warn("dingtalk: record last session id failed", "error", err, "staff_id", staffID)
	}
}

// handleShowLastReply resends the target session's last finalized AI reply.
//
// The target is the command's argument or the sticky session; when neither
// exists the user gets the same "/ls" hint as any other untargeted message. A
// session with no finished reply gets an explicit hint rather than an empty
// message.
func (m *Manager) handleShowLastReply(ctx context.Context, data *chatbot.BotCallbackDataModel, staffID, arg string) {
	replier := chatbot.NewChatbotReplier()
	if sessionMessenger == nil {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}

	sessionID, title, err := common.ResolveCommandTarget(sessionMessenger, arg, m.defaultSessionID(staffID))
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
	} else {
		body += truncateForDingTalk(text)
	}
	_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook,
		[]byte(common.T("PushShowTitle")), []byte(body))
}

// handleStopSession stops the target session and drops its queue.
//
// The reply distinguishes "was running" from "already idle": a silent success
// on an idle session looks identical to a failed cancel, and the cleared count
// is the only evidence the queue was touched.
func (m *Manager) handleStopSession(ctx context.Context, data *chatbot.BotCallbackDataModel, staffID, arg string) {
	replier := chatbot.NewChatbotReplier()
	if sessionMessenger == nil {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}

	sessionID, title, err := common.ResolveCommandTarget(sessionMessenger, arg, m.defaultSessionID(staffID))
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
func (m *Manager) handleNewSession(ctx context.Context, data *chatbot.BotCallbackDataModel, staffID, arg string) {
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
			[]byte(common.T("PushNewTitle")), []byte(common.RenderProjectList(projects, dingtalkPreviewMaxRunes)))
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
	m.rememberSession(staffID, sessionID)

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

// handleBindSession pins a session as the user's default target, the ClawBench
// analogue of QoderWork's "/bind". A bare command lists recent sessions; the
// argument is either the 1-based list index or an 8+ hex short ID.
func (m *Manager) handleBindSession(ctx context.Context, data *chatbot.BotCallbackDataModel, staffID, arg string) {
	replier := chatbot.NewChatbotReplier()
	if sessionMessenger == nil {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}
	store := bindStore()
	if store == nil {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}

	sessions, err := sessionMessenger.ListRecentSessions(10)
	if err != nil {
		slog.Warn("dingtalk: list sessions for bind failed", "error", err)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSubscribedListFailedDingtalk")))
		return
	}

	if strings.TrimSpace(arg) == "" {
		if len(sessions) == 0 {
			_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSubscribedNoSessionsDingtalk")))
			return
		}
		var sb strings.Builder
		sb.WriteString("### " + common.T("PushBindTitle") + "\n")
		sb.WriteString(common.T("PushBindIntro") + "\n\n")
		for i, s := range sessions {
			title := s.Title
			if title == "" {
				title = common.T("PushNoTitle")
			}
			project := s.ProjectPath
			if project == "" {
				project = common.T("PushNoProject")
			}
			fmt.Fprintf(&sb, "%d. **%s** (`%s`) — %s\n", i+1, title, common.ShortSessionID(s.ID), project)
		}
		_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook, []byte(common.T("PushBindTitle")), []byte(sb.String()))
		return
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

	if err := store.SetBoundSessionID(staffID, sessionID); err != nil {
		slog.Warn("dingtalk: bind session failed", "error", err, "session_id", sessionID, "staff_id", staffID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushBindFailed")))
		return
	}
	// A binding also becomes the sticky target so /unbind leaves the user on
	// the session they were just using instead of a stale older one.
	m.rememberSession(staffID, sessionID)

	label := common.FormatSessionLabel(sessionID, title)
	body := "### " + common.T("PushBindTitle") + "\n" +
		common.T("PushBindDone", map[string]any{
			common.TemplateLabel: label,
			common.TemplateID:    common.ShortSessionID(sessionID),
		})
	_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook, []byte(common.T("PushBindTitle")), []byte(body))
}

// handleUnbindSession clears the pinned session. The sticky target is kept, so
// after /unbind the default falls back to the session the user last used.
func (m *Manager) handleUnbindSession(ctx context.Context, data *chatbot.BotCallbackDataModel, staffID string) {
	replier := chatbot.NewChatbotReplier()
	store := bindStore()
	if store == nil {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}
	bound, err := store.GetBoundSessionID(staffID)
	if err != nil {
		slog.Warn("dingtalk: read binding failed", "error", err, "staff_id", staffID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushUnbindFailed")))
		return
	}
	if bound == "" {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushUnbindNone")))
		return
	}
	if err := store.ClearBoundSessionID(staffID); err != nil {
		slog.Warn("dingtalk: clear binding failed", "error", err, "staff_id", staffID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushUnbindFailed")))
		return
	}
	_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushUnbindDone")))
}

// handleHelp replies with the command reference. The body comes from the shared
// i18n string (see common.HelpText) so all three channels list the same
// commands.
func (m *Manager) handleHelp(ctx context.Context, data *chatbot.BotCallbackDataModel) {
	replier := chatbot.NewChatbotReplier()
	body := "### " + common.T("PushHelpTitle") + "\n\n" + common.HelpText()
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
	_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook, []byte(common.T("PushSessionListTitle")), []byte(sb.String()))
}
