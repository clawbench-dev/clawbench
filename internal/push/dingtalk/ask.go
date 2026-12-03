package dingtalk

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"

	"github.com/google/uuid"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/card"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

const (
	// askPendingTTL bounds how long an unanswered question stays attached to a
	// user. Without it a question the user ignores would swallow their next
	// ordinary message as an "answer" long after the turn ended.
	askPendingTTL = 30 * time.Minute

	// submittedAnswerTTL keeps a short replay window for DingTalk callback
	// retries. A retried callback must not submit the same answer twice.
	submittedAnswerTTL = 10 * time.Minute
)

// pendingAsk is one question card awaiting an answer from one user.
type pendingAsk struct {
	OutTrackID   string // empty for the text fallback
	SessionID    string
	SessionTitle string
	UserID       string
	Questions    []model.AskQuestionCard
	Created      time.Time

	// pushSuppressed is consumed by the first terminal "completed" push of the
	// session. The answer card already told the user the turn is waiting, so a
	// second "session completed" notification would contradict it.
	pushSuppressed bool
}

type askSubmission struct {
	Answer string
	Params map[string]string
	At     time.Time
}

type askRegistry struct {
	sync.Mutex
	byTrack   map[string]*pendingAsk
	byUser    map[string]*pendingAsk
	submitted map[string]askSubmission
}

var askStore = &askRegistry{
	byTrack:   map[string]*pendingAsk{},
	byUser:    map[string]*pendingAsk{},
	submitted: map[string]askSubmission{},
}

// normalizeAskQuestions trims empty questions and clamps the per-card count.
// DingTalk's form component renders comfortably with a handful of fields; the
// same cap as the frontend's practical card size keeps the template readable.
func normalizeAskQuestions(in []model.AskQuestionCard) []model.AskQuestionCard {
	out := make([]model.AskQuestionCard, 0, len(in))
	for _, q := range in {
		if strings.TrimSpace(q.Question) == "" || len(q.Options) == 0 {
			continue
		}
		out = append(out, q)
		if len(out) == 10 {
			break
		}
	}
	return out
}

func (s *askRegistry) cleanupLocked(now time.Time) {
	for key, p := range s.byTrack {
		if now.Sub(p.Created) > askPendingTTL {
			delete(s.byTrack, key)
			if s.byUser[p.UserID] == p {
				delete(s.byUser, p.UserID)
			}
		}
	}
	for key, p := range s.byUser {
		if now.Sub(p.Created) > askPendingTTL {
			delete(s.byUser, key)
		}
	}
	for key, sub := range s.submitted {
		if now.Sub(sub.At) > submittedAnswerTTL {
			delete(s.submitted, key)
		}
	}
}

func registerPendingAsk(p *pendingAsk) {
	if p == nil {
		return
	}
	if p.Created.IsZero() {
		p.Created = time.Now()
	}
	askStore.Lock()
	defer askStore.Unlock()
	askStore.cleanupLocked(p.Created)
	if p.OutTrackID != "" {
		askStore.byTrack[p.OutTrackID] = p
	}
	if p.UserID != "" {
		// One pending question per user: the newest card wins. Keeping an older
		// one would make an answer ambiguous.
		askStore.byUser[p.UserID] = p
	}
}

func pendingAskForUser(userID string) *pendingAsk {
	now := time.Now()
	askStore.Lock()
	defer askStore.Unlock()
	askStore.cleanupLocked(now)
	p := askStore.byUser[userID]
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func pendingAskByTrack(outTrackID, userID string) *pendingAsk {
	now := time.Now()
	askStore.Lock()
	defer askStore.Unlock()
	askStore.cleanupLocked(now)
	p := askStore.byTrack[outTrackID]
	if p == nil || (p.UserID != "" && userID != "" && p.UserID != userID) {
		return nil
	}
	cp := *p
	return &cp
}

// removePendingAsk drops exactly the question that was answered. Comparing the
// card id (and, for the text fallback, the empty id) prevents a slow answer to
// an older card from deleting a newer question.
func removePendingAsk(p *pendingAsk) {
	if p == nil {
		return
	}
	askStore.Lock()
	defer askStore.Unlock()
	if p.OutTrackID != "" {
		if askStore.byTrack[p.OutTrackID] == nil {
			return
		}
		delete(askStore.byTrack, p.OutTrackID)
	}
	if cur := askStore.byUser[p.UserID]; cur != nil && cur.OutTrackID == p.OutTrackID {
		delete(askStore.byUser, p.UserID)
	}
}

func markAnswerSubmitted(outTrackID, answer string, params map[string]string) {
	if outTrackID == "" {
		return
	}
	askStore.Lock()
	defer askStore.Unlock()
	askStore.submitted[outTrackID] = askSubmission{Answer: answer, Params: params, At: time.Now()}
}

func submittedAnswer(outTrackID string) (askSubmission, bool) {
	askStore.Lock()
	defer askStore.Unlock()
	askStore.cleanupLocked(time.Now())
	sub, ok := askStore.submitted[outTrackID]
	return sub, ok
}

// consumeAskPushSuppression reports whether a completion push for this session
// should be skipped because an unanswered question card is on screen. It marks
// the pending question as consumed so only the immediate terminal push is
// suppressed; later turns notify normally.
func consumeAskPushSuppression(sessionID string) bool {
	askStore.Lock()
	defer askStore.Unlock()
	askStore.cleanupLocked(time.Now())
	found := false
	for _, p := range askStore.byTrack {
		if p.SessionID == sessionID && !p.pushSuppressed {
			p.pushSuppressed = true
			found = true
		}
	}
	for _, p := range askStore.byUser {
		if p.SessionID == sessionID && !p.pushSuppressed {
			p.pushSuppressed = true
			found = true
		}
	}
	return found
}

// sessionSubscribers returns the DingTalk users related to a session. The
// optional DB method is implemented by the server adapter; when it is absent
// (other channels' test doubles) or returns nothing, the caller falls back to
// every subscriber to preserve the existing broadcast behavior.
func sessionSubscribers(sessionID string) ([]common.SubscriberInfo, error) {
	if db == nil {
		return nil, nil
	}
	if targeted, ok := db.(interface {
		GetSubscribersForSession(string) ([]common.SubscriberInfo, error)
	}); ok {
		subs, err := targeted.GetSubscribersForSession(sessionID)
		if err != nil {
			return nil, err
		}
		if len(subs) > 0 {
			return subs, nil
		}
	}
	return db.GetSubscribers()
}

// PushAskQuestion delivers an AskUserQuestion card (or a numbered text fallback
// when no card template is configured) to the users related to the session.
// Returns true when at least one user received it.
func PushAskQuestion(sessionID, sessionTitle string, questions []model.AskQuestionCard) bool {
	questions = normalizeAskQuestions(questions)
	if len(questions) == 0 || !IsStarted() || db == nil {
		return false
	}
	if GetPushMode() != "dingtalk" || clientOnline() {
		return false
	}
	mgr := GetManager()
	if mgr == nil {
		return false
	}

	subs, err := sessionSubscribers(sessionID)
	if err != nil {
		slog.Warn("dingtalk: ask card subscribers failed", "error", err, "session_id", sessionID)
		return false
	}
	if len(subs) == 0 {
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	heading := mgr.sessionDisplayLabel(sessionID, sessionTitle)
	formJSON := cardFormJSON(questions)
	sent := 0
	for _, sub := range subs {
		delivered := false
		if mgr.cfg != nil && mgr.cfg.CardTemplateID != "" {
			trackID := "clawbench-ask-" + uuid.NewString()
			params := askCardParams(heading, formJSON, questions, "pending", "")
			if err := mgr.createAndDeliverCard(ctx, sub.UserID, trackID, params); err == nil {
				registerPendingAsk(&pendingAsk{
					OutTrackID:   trackID,
					SessionID:    sessionID,
					SessionTitle: sessionTitle,
					UserID:       sub.UserID,
					Questions:    questions,
				})
				delivered = true
			} else {
				slog.Warn("dingtalk: ask card send failed, using text fallback",
					"error", err, "user_id", sub.UserID, "session_id", sessionID)
			}
		}
		if !delivered {
			body := askFallbackMarkdown(heading, questions)
			if err := mgr.SendMarkdownMessage(ctx, sub.UserID, common.T("PushAskTitle"), body); err == nil {
				registerPendingAsk(&pendingAsk{
					SessionID:    sessionID,
					SessionTitle: sessionTitle,
					UserID:       sub.UserID,
					Questions:    questions,
				})
				delivered = true
			} else {
				slog.Warn("dingtalk: ask fallback send failed",
					"error", err, "user_id", sub.UserID, "session_id", sessionID)
			}
		}
		if delivered {
			sent++
		}
	}
	slog.Info("dingtalk: ask questions delivered", "session_id", sessionID, "sent", sent, "users", len(subs))
	return sent > 0
}

// askFallbackMarkdown renders the numbered-option fallback used when no card
// template is configured.
func askFallbackMarkdown(heading string, questions []model.AskQuestionCard) string {
	var sb strings.Builder
	sb.WriteString("### " + heading + "\n\n")
	sb.WriteString(common.T("PushAskIntro") + "\n\n")
	for qi, q := range questions {
		if len(questions) > 1 {
			fmt.Fprintf(&sb, "**Q%d. %s**\n", qi+1, q.Question)
		} else {
			fmt.Fprintf(&sb, "**%s**\n", q.Question)
		}
		if q.Header != "" {
			fmt.Fprintf(&sb, "%s\n", q.Header)
		}
		for oi, opt := range q.Options {
			fmt.Fprintf(&sb, "%d. %s", oi+1, opt.Label)
			if opt.Description != "" && opt.Description != opt.Label {
				fmt.Fprintf(&sb, " — %s", opt.Description)
			}
			sb.WriteString("\n")
		}
		sb.WriteString("\n")
	}
	sb.WriteString(common.T("PushAskFallbackHint"))
	return sb.String()
}

// cardFormJSON builds the dynamic form variable of the DingTalk card template.
// The template must render this variable as a form; see
// docs/spec/features/dingtalk-interactive.md for the contract.
func cardFormJSON(questions []model.AskQuestionCard) string {
	fields := make([]map[string]any, 0, len(questions))
	for i, q := range questions {
		label := q.Question
		if q.Header != "" {
			label = q.Header + " · " + label
		}
		options := make([]map[string]string, 0, len(q.Options))
		for j, opt := range q.Options {
			text := opt.Label
			if opt.Description != "" && opt.Description != opt.Label {
				text += " — " + opt.Description
			}
			options = append(options, map[string]string{
				"value": strconv.Itoa(j),
				"text":  text,
			})
		}
		fieldType := "SELECT"
		if q.MultiSelect {
			fieldType = "MULTI_SELECT"
		}
		fields = append(fields, map[string]any{
			"name":     fmt.Sprintf("q%d", i),
			"label":    label,
			"type":     fieldType,
			"required": true,
			"options":  options,
		})
	}
	form, _ := json.Marshal(map[string]any{"fields": fields})
	return string(form)
}

// askCardParams is the card variable map. Keys shown in the doc contract:
// title, form, form_status, form_btn_text, lastMessage, submitted, answer.
func askCardParams(heading, formJSON string, questions []model.AskQuestionCard, status, answer string) map[string]string {
	var preview strings.Builder
	for i, q := range questions {
		if i > 0 {
			preview.WriteString("\n")
		}
		fmt.Fprintf(&preview, "Q%d: %s", i+1, q.Question)
	}
	params := map[string]string{
		"title":         heading,
		"form":          formJSON,
		"form_status":   status,
		"form_btn_text": common.T("PushAskCardSubmit"),
		"lastMessage":   preview.String(),
		"submitted":     "false",
		"answer":        "",
	}
	if status == "submitted" {
		params["submitted"] = "true"
		params["answer"] = answer
		params["lastMessage"] = common.T("PushAnswerSubmitted", map[string]any{"Name": displayNameOfManager()})
	}
	return params
}

func displayNameOfManager() string {
	if mgr := GetManager(); mgr != nil {
		return mgr.displayName()
	}
	return defaultDisplayName
}

// onCardCallback handles the Stream callback of an interactive card. It runs
// on the same long connection as chat messages; no public endpoint is needed.
func (m *Manager) onCardCallback(ctx context.Context, req *card.CardRequest) (*card.CardResponse, error) {
	if req == nil {
		return &card.CardResponse{}, nil
	}
	params := req.CardActionData.CardPrivateData.Params
	slog.Info("dingtalk: card callback",
		"out_track_id", req.OutTrackId, "user_id", req.UserId, "params", params)

	if sub, ok := submittedAnswer(req.OutTrackId); ok {
		// DingTalk retried a callback we already handled. Acknowledge with the
		// submitted state instead of sending the answer twice.
		return &card.CardResponse{
			CardUpdateOptions: &card.CardUpdateOptions{UpdateCardDataByKey: true},
			CardData:          &card.CardDataDto{CardParamMap: sub.Params},
		}, nil
	}

	pending := pendingAskByTrack(req.OutTrackId, req.UserId)
	if pending == nil {
		slog.Warn("dingtalk: card callback for unknown/expired question", "out_track_id", req.OutTrackId)
		return &card.CardResponse{}, nil
	}

	answer := formatCardAnswer(pending.Questions, params)
	if strings.TrimSpace(answer) == "" {
		// Nothing selected. Keep the question answerable and tell the user why
		// nothing was submitted.
		formJSON := cardFormJSON(pending.Questions)
		heading := m.sessionDisplayLabel(pending.SessionID, pending.SessionTitle)
		fields := askCardParams(heading, formJSON, pending.Questions, "pending", "")
		fields["lastMessage"] = common.T("PushAskAnswerRequired")
		return &card.CardResponse{
			CardUpdateOptions: &card.CardUpdateOptions{UpdateCardDataByKey: true},
			CardData:          &card.CardDataDto{CardParamMap: fields},
		}, nil
	}

	if sessionMessenger == nil {
		return m.cardErrorResponse(pending, common.T("PushSessionServiceUnavailable")), nil
	}
	if err := sessionMessenger.SendMessageToSession(pending.SessionID, answer, nil); err != nil {
		slog.Warn("dingtalk: submit card answer failed", "error", err, "session_id", pending.SessionID)
		return m.cardErrorResponse(pending, common.T("PushAnswerSubmitFailed")), nil
	}

	removePendingAsk(pending)
	m.rememberSession(pending.UserID, pending.SessionID)

	heading := m.sessionDisplayLabel(pending.SessionID, pending.SessionTitle)
	formJSON := cardFormJSON(pending.Questions)
	submittedParams := askCardParams(heading, formJSON, pending.Questions, "submitted", answer)
	markAnswerSubmitted(req.OutTrackId, answer, submittedParams)

	// Confirmation in the chat, matching the desktop card's "your answer /
	// submitted" receipt. Best-effort: the answer already reached the session.
	if err := m.SendMarkdownMessage(ctx, pending.UserID, common.T("PushAnswerTitle"),
		answerConfirmationMarkdown(m, answer)); err != nil {
		slog.Warn("dingtalk: answer confirmation send failed", "error", err, "user_id", pending.UserID)
	}

	slog.Info("dingtalk: card answer submitted", "session_id", pending.SessionID, "user_id", pending.UserID)
	return &card.CardResponse{
		CardUpdateOptions: &card.CardUpdateOptions{UpdateCardDataByKey: true},
		CardData:          &card.CardDataDto{CardParamMap: submittedParams},
	}, nil
}

func (m *Manager) cardErrorResponse(p *pendingAsk, message string) *card.CardResponse {
	heading := m.sessionDisplayLabel(p.SessionID, p.SessionTitle)
	params := askCardParams(heading, cardFormJSON(p.Questions), p.Questions, "pending", "")
	params["lastMessage"] = message
	return &card.CardResponse{
		CardUpdateOptions: &card.CardUpdateOptions{UpdateCardDataByKey: true},
		CardData:          &card.CardDataDto{CardParamMap: params},
	}
}

// answerConfirmationMarkdown is the receipt shown after an answer is submitted.
func answerConfirmationMarkdown(m *Manager, answer string) string {
	name := defaultDisplayName
	if m != nil {
		name = m.displayName()
	}
	return fmt.Sprintf("### %s\n\n%s\n\n---\n%s",
		common.T("PushAnswerTitle"),
		answer,
		common.T("PushAnswerSubmitted", map[string]any{"Name": name}))
}

// formatCardAnswer maps the card form values (q0, q1, ... in form_data) to the
// same Markdown bullet format the desktop ask card sends: one bullet list per
// question, questions joined by a blank line.
func formatCardAnswer(questions []model.AskQuestionCard, params map[string]any) string {
	data := params
	decoded := false
	for _, key := range []string{"form_data", "formData"} {
		raw, ok := params[key]
		if !ok {
			continue
		}
		switch v := raw.(type) {
		case map[string]any:
			data = v
			decoded = true
		case string:
			var parsed map[string]any
			if json.Unmarshal([]byte(v), &parsed) == nil {
				data = parsed
				decoded = true
			}
		}
		if decoded {
			break
		}
	}

	var answers []string
	for i, q := range questions {
		raw, ok := data[fmt.Sprintf("q%d", i)]
		if !ok {
			continue
		}
		labels := resolveAnswerLabels(q, raw)
		if len(labels) == 0 {
			continue
		}
		answers = append(answers, "- "+strings.Join(labels, "\n- "))
	}
	if len(answers) > 0 {
		return strings.Join(answers, "\n\n")
	}

	// Templates that bind a single generic field instead of q0..qN.
	for _, key := range []string{"selected", "answer", "value", "choice", "option"} {
		if raw, ok := data[key]; ok {
			if labels := resolveAnswerLabels(questions[0], raw); len(labels) > 0 {
				return "- " + strings.Join(labels, "\n- ")
			}
			if s := strings.TrimSpace(fmt.Sprint(raw)); s != "" && s != "<nil>" {
				return s
			}
		}
	}
	return ""
}

func resolveAnswerLabels(q model.AskQuestionCard, raw any) []string {
	var tokens []string
	switch v := raw.(type) {
	case []any:
		for _, item := range v {
			tokens = append(tokens, fmt.Sprint(item))
		}
	case []string:
		tokens = append(tokens, v...)
	case string:
		trimmed := strings.TrimSpace(v)
		if strings.HasPrefix(trimmed, "[") {
			var arr []any
			if json.Unmarshal([]byte(trimmed), &arr) == nil {
				for _, item := range arr {
					tokens = append(tokens, fmt.Sprint(item))
				}
			}
		}
		if len(tokens) == 0 {
			// A template may send the option label itself (which can contain
			// spaces), so try the whole value before treating commas/spaces as
			// multi-value separators.
			if label, ok := matchOption(q, trimmed, false); ok {
				return []string{label}
			}
			tokens = strings.FieldsFunc(trimmed, func(r rune) bool { return r == ',' || r == '\uFF0C' || r == ' ' })
		}
	case float64:
		tokens = append(tokens, strconv.Itoa(int(v)))
	case map[string]any:
		for _, key := range []string{"value", "label", "text"} {
			if v, ok := v[key]; ok {
				tokens = append(tokens, fmt.Sprint(v))
				break
			}
		}
	default:
		if raw != nil {
			tokens = append(tokens, fmt.Sprint(raw))
		}
	}

	var labels []string
	for _, tok := range tokens {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		if label, ok := matchOption(q, tok, false); ok {
			labels = append(labels, label)
		} else {
			labels = append(labels, tok)
		}
	}
	return labels
}

// matchOption resolves one card value to an option label. Card values are
// 0-based option indices (that is what cardFormJSON emits), while the numbered
// text fallback shows 1-based numbers; oneBased picks the interpretation so
// "1" cannot silently mean the second option in a text reply.
func matchOption(q model.AskQuestionCard, token string, oneBased bool) (string, bool) {
	if idx, err := strconv.Atoi(token); err == nil {
		pos := idx
		if oneBased {
			pos = idx - 1
		}
		if pos >= 0 && pos < len(q.Options) {
			return q.Options[pos].Label, true
		}
		return "", false
	}
	for _, opt := range q.Options {
		if strings.EqualFold(strings.TrimSpace(opt.Label), token) {
			return opt.Label, true
		}
	}
	return "", false
}

// formatTextAnswer converts a free-text reply to an ask card into the bullet
// format. When the reply cannot be mapped to options it is sent verbatim: the
// agent can still understand a free-form answer, and dropping it would strand
// the question.
func formatTextAnswer(questions []model.AskQuestionCard, text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	if len(questions) == 1 {
		if label, ok := matchOption(questions[0], trimmed, true); ok {
			return "- " + label
		}
		return trimmed
	}

	lines := strings.Split(trimmed, "\n")
	if len(lines) == len(questions) {
		bullets := make([]string, 0, len(questions))
		matchedAny := false
		for i, line := range lines {
			if label, ok := matchOption(questions[i], strings.TrimSpace(line), true); ok {
				bullets = append(bullets, "- "+label)
				matchedAny = true
			} else {
				bullets = append(bullets, strings.TrimSpace(line))
			}
		}
		if matchedAny {
			return strings.Join(bullets, "\n")
		}
	}
	return trimmed
}

// shouldConsumeAsTextAnswer reports whether an ordinary chat message is the
// answer to a pending text-fallback question. Only questions without a card id
// participate: an interactive card stays answerable through its form, so an
// unrelated instruction typed while the card is on screen must still reach the
// session. Commands and @{shortID} messages are never consumed either, so the
// user can keep using /ls, /stop, /bind or address another session.
func shouldConsumeAsTextAnswer(pending *pendingAsk, text string) bool {
	if pending == nil || pending.OutTrackID != "" {
		return false
	}
	trimmed := strings.TrimSpace(text)
	return trimmed != "" &&
		!strings.HasPrefix(trimmed, "/") &&
		!common.SessionCmdRe.MatchString(trimmed)
}

// handleTextAnswer consumes the next ordinary message as the answer to the
// pending text-fallback question.
func (m *Manager) handleTextAnswer(ctx context.Context, data *chatbot.BotCallbackDataModel, staffID string, pending *pendingAsk, text string) {
	replier := chatbot.NewChatbotReplier()
	answer := formatTextAnswer(pending.Questions, text)
	if strings.TrimSpace(answer) == "" {
		return
	}
	if sessionMessenger == nil {
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushSessionServiceUnavailable")))
		return
	}
	if err := sessionMessenger.SendMessageToSession(pending.SessionID, answer, nil); err != nil {
		slog.Warn("dingtalk: submit text answer failed", "error", err, "session_id", pending.SessionID)
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushAnswerSubmitFailed")+err.Error()))
		return
	}
	removePendingAsk(pending)
	m.rememberSession(staffID, pending.SessionID)
	slog.Info("dingtalk: text answer submitted", "session_id", pending.SessionID, "user_id", staffID)

	_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook,
		[]byte(common.T("PushAnswerTitle")),
		[]byte(answerConfirmationMarkdown(m, answer)))
}
