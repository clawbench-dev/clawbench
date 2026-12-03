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
	// Target is the chat the card went to: the user's robot single-chat, or the
	// group whose session this is (staffID then being the member whose turn is
	// running, and empty when no requester is known). Its nick is kept so a group
	// answer can be attributed to a speaker in the shared session.
	Target    chatScope
	Questions []model.AskQuestionCard
	Created   time.Time

	// Public records which template contract the card was created under: the
	// shared public interaction template (qN_choice/qN_custom + submitAll) or
	// a self-built template (legacy q0..qN form_data). The callback must
	// update the card with the matching parameter set.
	Public bool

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

// askCardWork tracks the cancel path's detached card-lock goroutine. Tests wait
// on it before restoring the package-level card URLs; production never does.
var askCardWork sync.WaitGroup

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
	p, state := lookupAskTrack(outTrackID, userID)
	if state != askTrackOK {
		return nil
	}
	return p
}

// askTrackState distinguishes the reasons a card callback cannot be honoured.
// Qoder's handle() answers them differently: a click from the wrong person is
// `interactionOwner` (the card stays live for its owner), a superseded card is
// `interactionChanged`, and a card whose request is gone is
// `interactionResolved`. Collapsing all three into "unknown card" would either
// lock a still-live card or leave a dead form clickable.
type askTrackState int

const (
	askTrackResolved   askTrackState = iota // no request behind this card any more
	askTrackWrongOwner                      // card belongs to another user
	askTrackChanged                         // a newer card replaced it
	askTrackOK
)

func lookupAskTrack(outTrackID, userID string) (*pendingAsk, askTrackState) {
	now := time.Now()
	askStore.Lock()
	defer askStore.Unlock()
	askStore.cleanupLocked(now)
	p := askStore.byTrack[outTrackID]
	if p == nil {
		return nil, askTrackResolved
	}
	// Return a copy in every state so the owner prompt can still render the
	// live card for a wrong-respondent click.
	cp := *p
	if p.UserID != "" && userID != "" && p.UserID != userID {
		return &cp, askTrackWrongOwner
	}
	if cur := askStore.byUser[p.UserID]; cur != nil && cur.OutTrackID != p.OutTrackID {
		return &cp, askTrackChanged
	}
	return &cp, askTrackOK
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

// askResolvedParams renders one question card's terminal state. Public and
// self-built templates use different parameter names, so the card's own Public
// flag decides which form to lock.
func askResolvedParams(m *Manager, p *pendingAsk) map[string]string {
	if p == nil || p.Public {
		return publicAskResolvedParams()
	}
	heading := ""
	if m != nil {
		heading = m.sessionDisplayLabel(p.SessionID, p.SessionTitle)
	}
	status := common.T("PushAskCardResolved")
	params := askCardParams(heading, cardFormJSON(p.Questions), p.Questions, "expired", "")
	params["lastMessage"] = status
	params["form_btn_text"] = status
	return params
}

// retireSessionAsks drops every pending question of a session (Qoder retires
// all interactions belonging to the stopped turn), marks each card terminal so
// a late callback replays a locked card, and returns the tracks whose rendered
// card still needs the terminal state pushed.
func retireSessionAsks(sessionID string, clicked string, m *Manager) []string {
	if sessionID == "" {
		return nil
	}
	askStore.Lock()
	defer askStore.Unlock()
	var tracks []string
	for track, p := range askStore.byTrack {
		if p.SessionID != sessionID {
			continue
		}
		askStore.submitted[track] = askSubmission{Params: askResolvedParams(m, p), At: time.Now()}
		if track != clicked {
			tracks = append(tracks, track)
		}
		delete(askStore.byTrack, track)
	}
	for user, p := range askStore.byUser {
		if p.SessionID == sessionID {
			delete(askStore.byUser, user)
		}
	}
	return tracks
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

// pushTargetsDB is the wider reverse lookup for IM-originated output: sync ∪
// bound ∪ last, plus the matching groups. Kept optional so test doubles and
// other channels' adapters keep working with the sync-only GetSubscribersForSession.
type pushTargetsDB interface {
	GetPushSubscribersForSession(string) ([]common.SubscriberInfo, error)
	GetPushGroupsForSession(string) ([]common.GroupTargetInfo, error)
}

// sessionPushSubscribers resolves the user chats a session's output must reach.
// It prefers the wide lookup (sync ∪ bound ∪ last) and falls back to the
// sync-only one for adapters that do not implement it. The turn's own origin
// is always included for a single-chat turn: a person who asked from DingTalk
// must get the answer and any question even if their binding has moved on.
func sessionPushSubscribers(sessionID string) ([]common.SubscriberInfo, error) {
	var subs []common.SubscriberInfo
	if db != nil && sessionID != "" {
		if targeted, ok := db.(pushTargetsDB); ok {
			found, err := targeted.GetPushSubscribersForSession(sessionID)
			if err != nil {
				return nil, err
			}
			subs = found
		} else if targeted, ok := db.(interface {
			GetSubscribersForSession(string) ([]common.SubscriberInfo, error)
		}); ok {
			found, err := targeted.GetSubscribersForSession(sessionID)
			if err != nil {
				return nil, err
			}
			subs = found
		}
	}
	if origin := turnOriginFor(sessionID); origin != nil && !origin.isGroup() && origin.staffID != "" {
		seen := false
		for _, s := range subs {
			if s.UserID == origin.staffID {
				seen = true
				break
			}
		}
		if !seen {
			subs = append(subs, common.SubscriberInfo{UserID: origin.staffID, UserName: origin.nick})
		}
	}
	return subs, nil
}

// sessionPushTargets resolves the chats a session may push into. There is no
// broadcast fallback: only chats with an explicit relationship (sync, /bind,
// sticky) and the chat that originated this turn are eligible. Sticky and
// /bind targets address inbound messages and own the turn they started; they
// are not used by the desktop-input mirror, which stays sync-only.
func sessionPushTargets(sessionID string) ([]common.SubscriberInfo, []common.GroupTargetInfo, error) {
	groups := sessionPushGroups(sessionID)
	subs, err := sessionPushSubscribers(sessionID)
	if err != nil {
		return nil, groups, err
	}
	return subs, groups, nil
}

// PushAskQuestion delivers an AskUserQuestion card (the shared public
// interaction template by default, a self-built template when configured, or
// a numbered text fallback when the card cannot be sent) to the chats related
// to the session. Returns true when at least one chat received it.
//
// A group that shares the session gets ONE card in its own space — any member
// can read the question, and the answer is still booked to the member whose
// turn it is, so the confirmation and the delivery ledger stay per person.
func PushAskQuestion(sessionID, sessionTitle string, questions []model.AskQuestionCard) bool {
	questions = normalizeAskQuestions(questions)
	if len(questions) == 0 {
		return false
	}
	if !IsStarted() {
		pushBlocked("ask", sessionID, "manager_not_started")
		return false
	}
	if db == nil {
		pushBlocked("ask", sessionID, "no_db_adapter")
		return false
	}
	if mode := GetPushMode(); mode != "dingtalk" {
		pushBlocked("ask", sessionID, "push_mode="+mode)
		return false
	}
	if clientOnline(sessionID) {
		pushBlocked("ask", sessionID, "ui_client_online")
		return false
	}
	mgr := GetManager()
	if mgr == nil {
		pushBlocked("ask", sessionID, "no_manager")
		return false
	}

	subs, groups, err := sessionPushTargets(sessionID)
	if err != nil {
		slog.Warn("dingtalk: ask card subscribers failed", "error", err, "session_id", sessionID)
		return false
	}
	if len(subs) == 0 && len(groups) == 0 {
		pushBlocked("ask", sessionID, "no_recipients")
		return false
	}

	// This runs inside the executor's Finalize on purpose: the pending ask must
	// be registered before the terminal "completed" push so that push can be
	// suppressed (consumeAskPushSuppression). Keep the window short — a slow
	// card API must not delay the turn's terminal event by the full 15s.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	heading := mgr.sessionDisplayLabel(sessionID, sessionTitle)
	public := mgr.config().CardTemplateID == ""
	sent := 0

	// Group targets first: the shared card is the one the group will answer. Its
	// requester (the member whose turn is running) owns the pending state so the
	// text fallback and the confirmation stay with a real person; a turn with no
	// known requester yields a card any member may submit.
	for _, g := range groups {
		sc := chatScope{conversationID: g.ConversationID, groupName: g.GroupName}
		if origin := turnOriginFor(sessionID); origin != nil && origin.conversationID == g.ConversationID {
			sc.staffID, sc.nick = origin.staffID, origin.nick
		}
		if mgr.deliverAskCard(ctx, sessionID, sessionTitle, heading, questions, sc, public) {
			sent++
		}
	}

	for _, sub := range subs {
		if mgr.deliverAskCard(ctx, sessionID, sessionTitle, heading, questions,
			chatScope{staffID: sub.UserID}, public) {
			sent++
		}
	}
	slog.Info("dingtalk: ask questions delivered", "session_id", sessionID,
		"sent", sent, "users", len(subs), "groups", len(groups))
	return sent > 0
}

// deliverAskCard sends one ask card (or its numbered-text fallback) to a single
// chat and registers the pending question under it.
func (m *Manager) deliverAskCard(ctx context.Context, sessionID, sessionTitle, heading string,
	questions []model.AskQuestionCard, sc chatScope, public bool) bool {

	target := targetOf(sc)
	trackID := "clawbench-ask-" + uuid.NewString()
	var params map[string]string
	if public {
		params = publicAskPendingParams(heading, questions)
	} else {
		params = askCardParams(heading, cardFormJSON(questions), questions, "pending", "")
	}
	if err := m.createAndDeliverTemplate(ctx, m.askTemplateID(), target, trackID, params); err == nil {
		registerPendingAsk(&pendingAsk{
			OutTrackID:   trackID,
			SessionID:    sessionID,
			SessionTitle: sessionTitle,
			UserID:       sc.staffID,
			Target:       sc,
			Questions:    questions,
			Public:       public,
		})
		return true
	} else {
		slog.Warn("dingtalk: ask card send failed, using text fallback",
			"error", err, "target", target, "session_id", sessionID)
	}

	body := askFallbackMarkdown(heading, questions)
	if err := m.sendLongMarkdown(ctx, target, common.T("PushAskTitle"), body); err == nil {
		registerPendingAsk(&pendingAsk{
			SessionID:    sessionID,
			SessionTitle: sessionTitle,
			UserID:       sc.staffID,
			Target:       sc,
			Questions:    questions,
		})
		return true
	} else {
		slog.Warn("dingtalk: ask fallback send failed", "error", err, "target", target, "session_id", sessionID)
	}
	return false
}

// askFallbackMarkdown renders the numbered-option fallback used when the
// card cannot be delivered.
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
	if hasMultiSelectQuestion(questions) {
		// Qoder's interactionMulti: a multi-select can be answered with a
		// comma-separated list or free text. The card-less fallback has the
		// same rule, so its hint must say so too.
		sb.WriteString("\n" + common.T("PushAskMultiHint"))
	}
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

// askCardParams is the self-built (legacy contract) card variable map. Keys
// shown in the doc contract: title, form, form_status, form_btn_text,
// lastMessage, submitted, answer.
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

	// Approval cards share this router and are told apart by their outTrackId
	// prefix (the card payload itself carries no type discriminator). Pairing
	// asks do the same.
	if strings.HasPrefix(req.OutTrackId, approvalTrackPrefix) {
		return m.onApprovalCallback(ctx, req), nil
	}
	if strings.HasPrefix(req.OutTrackId, pairingTrackPrefix) {
		return m.onPairingCallback(ctx, req), nil
	}

	if sub, ok := submittedAnswer(req.OutTrackId); ok {
		// DingTalk retried a callback we already handled. Acknowledge with the
		// submitted state instead of sending the answer twice.
		return &card.CardResponse{
			CardUpdateOptions: &card.CardUpdateOptions{UpdateCardDataByKey: true},
			CardData:          &card.CardDataDto{CardParamMap: sub.Params},
		}, nil
	}

	pending, state := lookupAskTrack(req.OutTrackId, req.UserId)
	if state != askTrackOK {
		// Decision order mirrors Qoder's handle(): owner, changed, resolved.
		// Only the resolved path locks the card; a wrong respondent or a
		// superseded card keeps its chip locked for the right person but still
		// must not leave a form that looks answerable to the clicker.
		switch state {
		case askTrackWrongOwner:
			slog.Warn("dingtalk: ask card callback from a different user",
				"out_track_id", req.OutTrackId, "clicker", req.UserId)
			return m.cardErrorResponse(pending, common.T("PushInteractionOwner")), nil
		case askTrackChanged:
			slog.Warn("dingtalk: ask card callback for a superseded question", "out_track_id", req.OutTrackId)
			return cardParamsResponse(publicAskChangedParams()), nil
		default:
			slog.Warn("dingtalk: card callback for unknown/expired question", "out_track_id", req.OutTrackId)
			return cardParamsResponse(publicAskResolvedParams()), nil
		}
	}

	if isUserCancel(params) {
		return m.onAskCancel(req, pending), nil
	}

	var answer string
	var form map[string]any
	if pending.Public {
		var ok bool
		var id string
		id, form, ok = publicCallbackAction(req.CardActionData.CardPrivateData.ActionIdList, params)
		if !ok || id != askSubmitActionID {
			return m.cardErrorResponse(pending, common.T("PushAskAnswerRequired")), nil
		}
		var invalid bool
		answer, invalid = parsePublicAskForm(pending.Questions, form)
		if invalid {
			msg := common.T("PushAskAnswerRequired")
			if publicAskOtherNeedsText(pending.Questions, form) {
				msg = common.T("PushAskOtherRequired")
			}
			return m.cardErrorResponse(pending, msg), nil
		}
	} else {
		answer = formatCardAnswer(pending.Questions, params)
	}
	if strings.TrimSpace(answer) == "" {
		// Nothing usable selected. Keep the question answerable and tell the
		// user why nothing was submitted. "其他" with no text produces an
		// empty answer WITHOUT the invalid flag, so name that case here too.
		msg := common.T("PushAskAnswerRequired")
		if pending.Public && publicAskOtherNeedsText(pending.Questions, form) {
			msg = common.T("PushAskOtherRequired")
		}
		return m.cardErrorResponse(pending, msg), nil
	}

	if sessionMessenger == nil {
		// Qoder's interactionNotReady: the answer is well formed but the
		// session bridge cannot accept it *yet*. Keep the card answerable and
		// tell the user to re-check with /pending instead of echoing a
		// transport-level "service unavailable".
		return m.cardErrorResponse(pending, common.T("PushInteractionNotReady")), nil
	}
	sc := pendingAskScope(pending)
	if err := sessionMessenger.SendMessageToSession(pending.SessionID, groupSpeakerLine(sc, answer), nil); err != nil {
		// Qoder's interactionFailed says the outcome is unconfirmed and points
		// at /pending; it deliberately does not promise a retry.
		slog.Warn("dingtalk: submit card answer failed", "error", err, "session_id", pending.SessionID)
		return m.cardErrorResponse(pending, common.T("PushAnswerSubmitUnconfirmed")), nil
	}

	removePendingAsk(pending)
	m.rememberSession(sc, pending.SessionID)
	// The answer starts a new turn in the same chat: re-arm the card there and
	// refresh the turn's origin so this turn's own cards and pushes follow it.
	setTurnOrigin(pending.SessionID, sc)
	WatchStreamCard(pending.SessionID, targetOf(sc),
		m.sessionDisplayLabel(pending.SessionID, pending.SessionTitle))

	heading := m.sessionDisplayLabel(pending.SessionID, pending.SessionTitle)
	var submittedParams map[string]string
	if pending.Public {
		submittedParams = publicAskSubmittedParams(pending.Questions, answer)
	} else {
		submittedParams = askCardParams(heading, cardFormJSON(pending.Questions), pending.Questions, "submitted", answer)
	}
	markAnswerSubmitted(req.OutTrackId, answer, submittedParams)

	// No separate receipt bubble: the card itself flips to 「已将你的回答提交给
	// ClawBench。」, and Qoder suppresses the receipt text whenever the
	// interaction card exists (channel.mjs:75179) — one decision, one box.
	// The typed-answer path below keeps its receipt only when there is no card.

	slog.Info("dingtalk: card answer submitted", "session_id", pending.SessionID,
		"user_id", pending.UserID, "conversation_id", sc.conversationID)
	return &card.CardResponse{
		CardUpdateOptions: &card.CardUpdateOptions{UpdateCardDataByKey: true},
		CardData:          &card.CardDataDto{CardParamMap: submittedParams},
	}, nil
}

func (m *Manager) cardErrorResponse(p *pendingAsk, message string) *card.CardResponse {
	heading := m.sessionDisplayLabel(p.SessionID, p.SessionTitle)
	var params map[string]string
	if p.Public {
		params = publicAskPendingParams(heading, p.Questions)
		// The public interaction template renders question_desc, NOT
		// lastMessage. Writing only lastMessage made a rejected submit
		// (e.g. choosing 其他 with an empty text field) look like the button
		// was dead. Keep the hint in the visible body and the card remains
		// answerable.
		if desc, ok := params["question_desc"]; ok {
			params["question_desc"] = message + "\n\n" + desc
		}
	} else {
		params = askCardParams(heading, cardFormJSON(p.Questions), p.Questions, "pending", "")
	}
	params["lastMessage"] = message
	return cardParamsResponse(params)
}

// onAskCancel handles the public template's cancel button: it ends the
// current execution and locks the card to its terminal state.
func (m *Manager) onAskCancel(req *card.CardRequest, p *pendingAsk) *card.CardResponse {
	statusText := common.T("PushAskCardCancelling")
	if sessionMessenger != nil {
		if _, _, err := sessionMessenger.StopAndClearSession(p.SessionID); err != nil {
			slog.Warn("dingtalk: ask cancel stop failed", "error", err, "session_id", p.SessionID)
		}
	}
	var params map[string]string
	if p.Public {
		// Keep the question visible with the cancel status in the chip: a body
		// that only repeats the status reads like the question was deleted.
		desc := statusText + "\n\n" + askDescriptionsMarkdown(p.Questions)
		params = publicFormParams("readonly", common.T("PushAskCardTitle"), desc,
			"submitted", statusText, publicEmptyFormJSON())
	} else {
		params = askCardParams(m.sessionDisplayLabel(p.SessionID, p.SessionTitle),
			cardFormJSON(p.Questions), p.Questions, "submitted", "")
		params["form_btn_text"] = statusText
	}
	params["lastMessage"] = statusText

	// The immediate response keeps Qoder's `cancelledText` ("正在结束本次执行。").
	// Qoder's stopCardTurn then retires every interaction of that turn and
	// renders the request as resolved; without the second step the card stays
	// in the transitional chip forever and the session still looks answerable.
	final := askResolvedParams(m, p)
	otherTracks := retireSessionAsks(p.SessionID, req.OutTrackId, m)
	markAnswerSubmitted(req.OutTrackId, "", final)
	tracks := append([]string{req.OutTrackId}, otherTracks...)
	askCardWork.Add(1)
	go func() {
		defer askCardWork.Done()
		m.finalizeCancelledAskCards(tracks, final)
	}()
	slog.Info("dingtalk: ask card cancelled", "session_id", p.SessionID, "user_id", req.UserId)
	return cardParamsResponse(params)
}

// finalizeCancelledAskCards flips the cancelled cards to their terminal state
// once DingTalk has applied the callback response. A late click on any of them
// is already answered by the submitted map written in onAskCancel.
func (m *Manager) finalizeCancelledAskCards(tracks []string, final map[string]string) {
	if len(tracks) == 0 || m == nil {
		return
	}
	time.Sleep(askCancelCardSettle)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, track := range tracks {
		if track == "" {
			continue
		}
		if err := m.updateCardParams(ctx, track, final); err != nil {
			slog.Warn("dingtalk: cancelled ask card could not be locked", "error", err, "out_track_id", track)
		}
	}
}

// askCancelCardSettle gives the synchronous callback response time to land
// before the terminal card update, so the two PUTs cannot race each other.
const askCancelCardSettle = 200 * time.Millisecond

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

// unambiguousAskAnswer maps a typed reply onto a question card's options, and
// returns "" unless EVERY part names one — a 1-based number in range, or a label
// that matches exactly. Qoder lets a card be answered from the keyboard this way
// (「回复序号或选项文字」); requiring an exact match is what makes it safe here,
// because anything looser would start eating the user's next instruction as an
// answer while the card is still on screen.
func unambiguousAskAnswer(questions []model.AskQuestionCard, text string) string {
	if len(questions) == 0 {
		return ""
	}
	if len(questions) == 1 {
		labels, ok := optionTokens(questions[0], text)
		if !ok {
			return ""
		}
		return strings.Join(prefixBullets(labels), "\n")
	}
	lines := strings.Split(text, "\n")
	if len(lines) != len(questions) {
		return ""
	}
	bullets := make([]string, 0, len(questions))
	for i, q := range questions {
		labels, ok := optionTokens(q, strings.TrimSpace(lines[i]))
		if !ok {
			return ""
		}
		bullets = append(bullets, prefixBullets(labels)...)
	}
	return strings.Join(bullets, "\n")
}

// optionTokens resolves one answer line for one question. A multi-select answer
// may list several values separated by commas (or spaces); a single-select value
// is tried whole first, so a label containing a space is not split apart.
func optionTokens(q model.AskQuestionCard, value string) ([]string, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil, false
	}
	if label, ok := matchOption(q, trimmed, true); ok {
		return []string{label}, true
	}
	if !q.MultiSelect {
		return nil, false
	}
	tokens := strings.FieldsFunc(trimmed, func(r rune) bool {
		// Fullwidth comma and ideographic comma are the separators a Chinese
		// reply actually uses. Written as escapes: the CJK guard scans source.
		return r == ',' || r == '\uFF0C' || r == '\u3001' || r == ' '
	})
	labels := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		label, ok := matchOption(q, tok, true)
		if !ok {
			return nil, false
		}
		labels = append(labels, label)
	}
	if len(labels) == 0 {
		return nil, false
	}
	return labels, true
}

// malformedAskAnswer reports a typed reply that is clearly an attempt to
// answer a pending card but cannot be resolved — an option number outside the
// 1-based range, for a single question or for any comma-separated token of a
// multi-select. Qoder's questionReply() returns null for exactly these, and
// handle() answers `interactionSyntax` instead of forwarding the reply.
//
// Free-form text is deliberately NOT malformed: Qoder accepts it as the answer
// text, and our documented divergence lets an unmappable free-text reply reach
// the session as an ordinary message (see shouldConsumeAsTextAnswer). Only a
// numeric token that claims to be an option but resolves to nothing is clearly
// malformed enough to suppress that message.
func malformedAskAnswer(questions []model.AskQuestionCard, text string) bool {
	if len(questions) == 0 {
		return false
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) != len(questions) {
		// Not shaped like one answer per question (a single line for a
		// multi-question card is ambiguous): leave it as ordinary text.
		return false
	}
	for i, line := range lines {
		q := questions[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || len(q.Options) == 0 {
			continue
		}
		tokens := []string{trimmed}
		if q.MultiSelect {
			tokens = strings.FieldsFunc(trimmed, func(r rune) bool {
				return r == ',' || r == '\uFF0C' || r == '\u3001' || r == ';' || r == '\uFF1B' || r == ' ' || r == '\n'
			})
		}
		for _, token := range tokens {
			token = strings.TrimSpace(token)
			if !isOptionNumber(token) {
				continue
			}
			if _, ok := matchOption(q, token, true); !ok {
				return true
			}
		}
	}
	return false
}

func isOptionNumber(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// prefixBullets renders option labels in the bullet format the agent expects.
func prefixBullets(labels []string) []string {
	out := make([]string, 0, len(labels))
	for _, label := range labels {
		out = append(out, "- "+label)
	}
	return out
}

// shouldConsumeAsTextAnswer reports whether an ordinary chat message is the
// answer to a pending question.
//
// A text-fallback question (no card) consumes any ordinary message: that is the
// contract its 「直接回复序号或内容」 wording makes. A question shown as a CARD is
// stricter — only an unambiguous option reply is taken (see unambiguousAskAnswer),
// so an unrelated instruction typed while the card is on screen still reaches the
// session. Commands and @{shortID} messages are never consumed either, so the
// user can keep using /ls, /stop, /bind or address another session.
func shouldConsumeAsTextAnswer(pending *pendingAsk, text string) bool {
	if pending == nil {
		return false
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" ||
		strings.HasPrefix(trimmed, "/") ||
		common.SessionCmdRe.MatchString(trimmed) {
		return false
	}
	if pending.OutTrackID == "" {
		return true
	}
	// A well-formed option reply is the answer. A reply that LOOKS like an
	// option number but cannot be resolved is also consumed here — not as an
	// answer, but so handleTextAnswer can answer Qoder's `interactionSyntax`
	// instead of forwarding a broken number into the session. Everything else
	// (free text, unrelated instructions) keeps reaching the session as before.
	return unambiguousAskAnswer(pending.Questions, trimmed) != "" ||
		malformedAskAnswer(pending.Questions, trimmed)
}

// pendingAskScope is the chat a pending question belongs to. A record made
// before the group fields existed (or by a channel that never fills them) falls
// back to the answering user's own single chat.
func pendingAskScope(p *pendingAsk) chatScope {
	if p == nil {
		return chatScope{}
	}
	if p.Target.staffID != "" || p.Target.conversationID != "" {
		return p.Target
	}
	return chatScope{staffID: p.UserID}
}

// handleTextAnswer consumes the next ordinary message as the answer to the
// pending text-fallback question.
func (m *Manager) handleTextAnswer(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope, pending *pendingAsk, text string) {
	replier := chatbot.NewChatbotReplier()
	if pending.OutTrackID != "" && malformedAskAnswer(pending.Questions, text) {
		// Qoder's interactionSyntax: the numeric reply claims to answer the
		// card but resolves to no option. Keep the card pending and say so
		// instead of forwarding the broken number into the session.
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushInteractionSyntax")))
		return
	}
	// The speaker label goes with a group answer just like a plain group message,
	// so the shared session knows whose constraint this is.
	answer := formatTextAnswer(pending.Questions, text)
	if pending.OutTrackID != "" {
		answer = unambiguousAskAnswer(pending.Questions, text)
	}
	if strings.TrimSpace(answer) == "" {
		return
	}
	if sessionMessenger == nil {
		// Qoder's interactionNotReady: a well-formed answer exists but the
		// session bridge cannot accept it yet. The card stays answerable.
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushInteractionNotReady")))
		return
	}
	if err := sessionMessenger.SendMessageToSession(pending.SessionID, groupSpeakerLine(sc, answer), nil); err != nil {
		slog.Warn("dingtalk: submit text answer failed", "error", err, "session_id", pending.SessionID)
		// Qoder states the uncertainty instead of echoing a transport error: what
		// the user needs to know is that the answer may not have landed, and that
		// /pending is how to check.
		_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushAnswerSubmitUnconfirmed")))
		return
	}
	removePendingAsk(pending)
	cardLocked := pending.OutTrackID != ""
	if cardLocked {
		m.lockAskCardSubmitted(pending, answer)
	}
	m.rememberSession(sc, pending.SessionID)
	setTurnOrigin(pending.SessionID, sc)
	WatchStreamCard(pending.SessionID, targetOf(sc),
		m.sessionDisplayLabel(pending.SessionID, pending.SessionTitle))
	slog.Info("dingtalk: text answer submitted", "session_id", pending.SessionID, "user_id", sc.staffID)

	// The card already shows the receipt when one exists; a second bubble would
	// be the same answer twice (Qoder's rule, channel.mjs:75179). Only the
	// card-less text fallback needs the receipt here.
	if !cardLocked {
		_ = replier.SimpleReplyMarkdown(ctx, data.SessionWebhook,
			[]byte(common.T("PushAnswerTitle")),
			[]byte(answerConfirmationMarkdown(m, answer)))
	}
}

// lockAskCardSubmitted flips a card the user answered by TYPING (instead of
// pressing its submit button) to the same submitted state the form callback
// produces, and records it so a delayed button-press replay cannot submit the
// answer a second time.
func (m *Manager) lockAskCardSubmitted(pending *pendingAsk, answer string) {
	heading := m.sessionDisplayLabel(pending.SessionID, pending.SessionTitle)
	var params map[string]string
	if pending.Public {
		params = publicAskSubmittedParams(pending.Questions, answer)
	} else {
		params = askCardParams(heading, cardFormJSON(pending.Questions), pending.Questions, "submitted", answer)
	}
	markAnswerSubmitted(pending.OutTrackID, answer, params)

	ctx, cancel := context.WithTimeout(context.Background(), streamAPITimeout)
	defer cancel()
	if err := m.updateCardParams(ctx, pending.OutTrackID, params); err != nil {
		// The answer already reached the session; a card stuck on 待回答 is a
		// cosmetic loss, and the submission record still blocks a replay.
		slog.Debug("dingtalk: ask card lock failed", "error", err, "out_track_id", pending.OutTrackID)
	}
}
