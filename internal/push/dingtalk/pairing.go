package dingtalk

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"clawbench/internal/push/common"

	"github.com/google/uuid"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/card"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
)

// Pairing (准入配对) is the first-contact gate. `dingtalk.users` is the owner
// list; while it is non-empty, a person or group that was never admitted cannot
// reach a session — Qoder's model, where the bot owner approves an applicant
// before the bot answers (ConversationPairing, im/channel.mjs:73131).
//
// Two things make this more than a filter: the applicant is TOLD why nothing
// happened, and their message is kept for ten minutes so approving it also runs
// what they already sent (Qoder's resume() after pairingApproved).

const (
	// pairingKindPerson / pairingKindGroup are the row's scope kinds, matching
	// the service constants so the gate and the table agree.
	pairingKindPerson = "person"
	pairingKindGroup  = "group"

	// pairingTrackPrefix marks a pairing card's outTrackId, the same trick the
	// approval card uses to share the one card callback router.
	pairingTrackPrefix = "pair-"
	// pairingHoldTTL is how long an applicant message waits for approval —
	// Qoder's resumeLifetime (10 * 6e4).
	pairingHoldTTL = 10 * time.Minute
	// pairingAPITimeout bounds one owner-notification round trip.
	pairingAPITimeout = 15 * time.Second

	// pairingDecisionAllow / pairingDecisionIgnore are the two card options,
	// mirroring Qoder's action list (允许配对 / 忽略配对).
	pairingDecisionAllow  = "allow"
	pairingDecisionIgnore = "ignore"

	// pairingFormActionID is the submit action of the pairing card. The public
	// interaction template has one form section, so the pairing card reuses it
	// with its own action id.
	pairingFormActionID = "pairing:form"

	// pairingReaskWindow is how long one filed request counts as "still on the
	// owner's desk". Qoder can keep a request silent forever because its queue
	// lives in the app, where the owner scrolls it; here the queue lives in a
	// DingTalk card that gets buried, archived, or simply missed. Without a
	// re-ask, an applicant whose card went unseen is muted for good — the row
	// says pending, so no new card is ever raised.
	pairingReaskWindow = 30 * time.Minute
)

// PairingRecord is one admission row: who asked, in which scope, and what
// status the owner left it in.
type PairingRecord struct {
	PairKey        string
	Kind           string // "person" | "group"
	StaffID        string
	ConversationID string
	RequesterName  string
	GroupName      string
	Status         string // "pending" | "approved" | "rejected"
	UpdatedAt      time.Time
}

// PairingStore is the gate's persistence. It is an interface rather than a
// direct service call because service imports push, not the reverse; cmd/server
// wires the real one, and an unset store means no gate.
type PairingStore interface {
	GetPairing(pairKey string) (rec PairingRecord, found bool, err error)
	UpsertPairing(rec PairingRecord) error
	// RefreshPairingNames updates the display names of a pending request
	// WITHOUT touching its updated_at: the re-ask window is measured from the
	// last card, not from the last message, so a chatty applicant cannot keep
	// refreshing its own silence.
	RefreshPairingNames(rec PairingRecord) error
	SetPairingStatus(pairKey, status string) error
}

// pairingHold is one applicant message kept for replay. Only the newest message
// per scope is held: replaying a backlog of four questions sent while waiting
// would start four turns.
type pairingHold struct {
	expireAt time.Time
	replay   func()
}

// pendingPairing is one live ask. Every owner gets their own card but they share
// a pairKey, so the first click decides for all of them and the rest are told
// the request was handled.
type pendingPairing struct {
	pairKey   string
	kind      string
	requester string
	trackIDs  []string
	params    map[string]string
	created   time.Time
}

// pairingTTL bounds how long an unanswered ask stays clickable. Past it the
// card's callback finds nothing and the applicant's hold is gone, so the owner
// sees a dead card rather than a button that silently does nothing.
const pairingTTL = 2 * time.Hour

type pairingRegistry struct {
	mu    sync.Mutex
	store PairingStore
	holds map[string]*pairingHold
	cards map[string]*pendingPairing
	// handled keeps the terminal card params of every decided (or stale) card.
	// A redelivered callback replays that locked card instead of deciding the
	// same request twice — Qoder keeps a handled event's decision on re-render.
	handled map[string]map[string]string
}

func (r *pairingRegistry) setStore(s PairingStore) {
	r.mu.Lock()
	r.store = s
	r.mu.Unlock()
}

func (r *pairingRegistry) getStore() PairingStore {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.store
}

// hold keeps one message for replay, replacing any older one for the scope.
func (r *pairingRegistry) hold(pairKey string, replay func()) {
	if replay == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.holds[pairKey] = &pairingHold{expireAt: time.Now().Add(pairingHoldTTL), replay: replay}
}

// takeHold returns the scope's replay closure once, and only inside the window.
// Taking it is what makes an approval idempotent: a retried callback finds no
// message to run.
func (r *pairingRegistry) takeHold(pairKey string) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	h := r.holds[pairKey]
	if h == nil {
		return nil
	}
	delete(r.holds, pairKey)
	if time.Now().After(h.expireAt) {
		return nil
	}
	return h.replay
}

func (r *pairingRegistry) dropHold(pairKey string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.holds, pairKey)
}

func (r *pairingRegistry) registerCard(rec PairingRecord, params map[string]string, tracks []string, requester string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	r.cleanupLocked(now)
	for _, track := range tracks {
		r.cards[track] = &pendingPairing{
			pairKey: rec.PairKey, kind: rec.Kind, requester: requester,
			trackIDs: tracks, params: params, created: now,
		}
	}
}

// takeCard consumes one card entry AND every sibling of the same request, so a
// second owner's click lands on the "already handled" replay path instead of
// deciding the same scope twice.
func (r *pairingRegistry) takeCard(track string) *pendingPairing {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.cards[track]
	if p == nil {
		return nil
	}
	if time.Since(p.created) > pairingTTL {
		delete(r.cards, track)
		return nil
	}
	for _, sibling := range p.trackIDs {
		delete(r.cards, sibling)
	}
	return p
}

var pairing = &pairingRegistry{
	holds:   map[string]*pairingHold{},
	cards:   map[string]*pendingPairing{},
	handled: map[string]map[string]string{},
}

// cleanupLocked drops entries past their TTL. The lookup paths call it under
// mu, so an idle server needs no janitor goroutine.
func (r *pairingRegistry) cleanupLocked(now time.Time) {
	for k, c := range r.cards {
		if now.Sub(c.created) > pairingTTL {
			delete(r.cards, k)
		}
	}
	for track, params := range r.handled {
		at, err := time.Parse(time.RFC3339Nano, params["__at__"])
		if err == nil && now.Sub(at) > pairingTTL {
			delete(r.handled, track)
		}
	}
}

// handledParams returns the locked terminal card of an already-answered ask.
func (r *pairingRegistry) handledParams(track string) (map[string]string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleanupLocked(time.Now())
	params, ok := r.handled[track]
	if !ok {
		return nil, false
	}
	out := make(map[string]string, len(params))
	for k, v := range params {
		if k == "__at__" {
			continue
		}
		out[k] = v
	}
	return out, true
}

// resolve locks every card of one request to the same terminal state. The
// entries leave the live registry, so a later callback can only replay what is
// stored here — it cannot decide the request a second time.
func (r *pairingRegistry) resolve(tracks []string, params map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := cloneParams(params)
	cp["__at__"] = time.Now().Format(time.RFC3339Nano)
	for _, track := range tracks {
		delete(r.cards, track)
		r.handled[track] = cp
	}
}

// peekCard reads a live ask WITHOUT consuming it. Validating a callback must
// not bury the request: a click by a non-owner, or a malformed submission,
// leaves the card actionable for the owner who still has to decide.
func (r *pairingRegistry) peekCard(track string) *pendingPairing {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleanupLocked(time.Now())
	p := r.cards[track]
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

// RegisterPairingStore installs the gate's persistence. Passing nil disables the
// gate, which is how a deployment with no configured owners stays on the old
// auto-subscribe behaviour.
func RegisterPairingStore(s PairingStore) { pairing.setStore(s) }

// pairKeyForScope is the admission identity of one inbound frame: a group is
// admitted as a whole (its members share one session, so one decision covers
// them), a person by their own staff id.
func pairKeyForScope(sc chatScope) (key, kind string) {
	if sc.isGroup() {
		return "group:" + sc.conversationID, pairingKindGroup
	}
	return "person:" + sc.staffID, pairingKindPerson
}

// isPairingOwner reports whether one staff id is on the configured owner list —
// the people allowed to answer "may this stranger talk to my agent?".
func (m *Manager) isPairingOwner(staffID string) bool {
	if m == nil || staffID == "" {
		return false
	}
	for _, u := range m.config().Users {
		if u == staffID {
			return true
		}
	}
	return false
}

// admit decides whether an inbound frame may proceed. It runs BEFORE the
// auto-subscribe and before any session is touched, because the point is that an
// unadmitted person never creates anything on this server.
//
// false means the frame was handled: the request is filed, the applicant told
// (or left silent when the request is already pending), and the message held for
// replay if the owner says yes.
func (m *Manager) admit(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope, replay func()) bool {
	store := pairing.getStore()
	owners := m.config().Users
	if store == nil || len(owners) == 0 {
		return true
	}
	pairKey, kind := pairKeyForScope(sc)

	row, found, err := store.GetPairing(pairKey)
	if err != nil {
		// A store that cannot answer is not a licence to talk: the safe reading
		// of "unknown" is "not approved yet". Dropping the message with a logged
		// error is visible to the operator and cannot leak a session.
		slog.Warn("dingtalk: pairing lookup failed, message dropped", "error", err, "pair_key", pairKey)
		return false
	}
	// A configured owner's own chat is admitted without a row: `users` IS the
	// owner list, so making the owner ask first would mean nobody could answer a
	// request. That exemption is personal — an owner who happens to type in an
	// unadmitted group must not open that group for everyone in it, which is why
	// the group scope always needs its own approved row.
	if (found && row.Status == "approved") || (!sc.isGroup() && m.isPairingOwner(sc.staffID)) {
		pairing.dropHold(pairKey)
		return true
	}

	rec := PairingRecord{
		PairKey: pairKey, Kind: kind, StaffID: sc.staffID,
		ConversationID: sc.conversationID, RequesterName: sc.nick, GroupName: sc.groupName,
	}
	if found && row.Status == "pending" && time.Since(row.UpdatedAt) < pairingReaskWindow {
		// Already asked and the ask is still fresh: refresh the names (a renamed
		// group should show its new title) and stay silent, so a chatty applicant
		// does not raise one card per message — Qoder's early return on a
		// duplicate pending entry (im/channel.mjs:73202). The refresh must NOT
		// bump updated_at: the re-ask window is measured from the last card, and
		// bumping it on every message would mute a chatty applicant forever.
		_ = store.RefreshPairingNames(rec)
		slog.Info("dingtalk: pairing already requested, message dropped", "pair_key", pairKey)
		return false
	}

	if err := store.UpsertPairing(rec); err != nil {
		slog.Warn("dingtalk: pairing request not filed", "error", err, "pair_key", pairKey)
		return false
	}
	pairing.hold(pairKey, replay)

	// The applicant learns what happened, then the owners are asked. Both are
	// best-effort: a failed notice must not become a retry of whole turns.
	m.notifyPairingApplicant(ctx, data, sc)
	m.notifyPairingOwners(ctx, rec)
	return false
}

// notifyPairingApplicant answers the person who was just gated. Qoder's text
// points at the owner's configuration page; here the owner answers in DingTalk
// itself, so the notice says who to wait for rather than where to click.
func (m *Manager) notifyPairingApplicant(ctx context.Context, data *chatbot.BotCallbackDataModel, sc chatScope) {
	if sc.isGroup() {
		// A group reply is visible to everyone in it, and "waiting for the bot
		// owner" is not a group announcement. The owners get the card; the group
		// simply gets no answer until it is admitted.
		slog.Info("dingtalk: group pairing requested", "conversation_id", sc.conversationID)
		return
	}
	replier := chatbot.NewChatbotReplier()
	_ = replier.SimpleReplyText(ctx, data.SessionWebhook, []byte(common.T("PushPairingRequested")))
}

// notifyPairingOwners asks every configured owner, one card each. When no card
// lands the ask degrades to a Markdown message: an invisible queue is worse than
// an ugly one.
func (m *Manager) notifyPairingOwners(ctx context.Context, rec PairingRecord) {
	ctx, cancel := context.WithTimeout(ctx, pairingAPITimeout)
	defer cancel()

	params := m.pairingCardParams(rec)
	owners := m.config().Users
	tracks := make([]string, 0, len(owners))
	var lastErr error
	for _, owner := range owners {
		if owner == "" {
			continue
		}
		track := pairingTrackPrefix + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
		if err := m.createAndDeliverTemplate(ctx, m.approvalTemplateID(),
			userTarget(owner), track, params); err != nil {
			lastErr = err
			slog.Warn("dingtalk: pairing card failed", "error", err, "owner", owner, "pair_key", rec.PairKey)
			continue
		}
		tracks = append(tracks, track)
	}
	if len(tracks) == 0 {
		slog.Warn("dingtalk: no pairing card landed, asking by text instead",
			"error", lastErr, "pair_key", rec.PairKey)
		title := pairingTitle(rec.Kind)
		body := title + "\n\n" + pairingDesc(rec)
		for _, owner := range owners {
			if owner == "" {
				continue
			}
			if err := m.SendMarkdownMessage(ctx, owner, title, body); err != nil {
				slog.Warn("dingtalk: pairing text ask failed", "error", err, "owner", owner)
			}
		}
		return
	}
	// The applicant id rides on the registration, not the card: the approval
	// notice goes to whoever asked, whoever happens to have clicked.
	pairing.registerCard(rec, params, tracks, rec.StaffID)
}

// pairingTitle names the ask the way Qoder titles its pairing events: a direct
// chat request and a group request are different decisions, so the heading says
// which one the owner is looking at.
func pairingTitle(kind string) string {
	if kind == pairingKindGroup {
		return common.T("PushPairingTitleGroup")
	}
	return common.T("PushPairingTitlePerson")
}

// pairingCardParams renders the owner-facing ask on the shared interaction
// template — the same formCard contract the approval card uses, with the two
// decisions as a SELECT. A self-built template has no pairing variables, so an
// configured custom template gets the text shape inside the card instead of an
// empty render.
func (m *Manager) pairingCardParams(rec PairingRecord) map[string]string {
	title := pairingTitle(rec.Kind)
	if m.config().ApprovalCardTemplateID != "" {
		return map[string]string{
			"lastMessage": title + "\n\n" + pairingDesc(rec),
			"title":       title,
			"question_id": pairingFormActionID,
			"card_status": "pending",
			"form":        publicEmptyFormJSON(),
		}
	}
	params := publicFormParams(pairingFormActionID, title,
		pairingDesc(rec)+"\n\n"+common.T("PushPairingHint"),
		"pending", common.T("PushPairingSubmit"), pairingFormJSON())
	params["lastMessage"] = title
	return params
}

// pairingFormJSON is the allow/ignore SELECT, in the same field shape the
// approval card's options use.
func pairingFormJSON() string {
	return jsonFields([]map[string]any{{
		"name":     "decision",
		"type":     "SELECT",
		"required": true,
		"label":    common.T("PushPairingChoose"),
		"options": []map[string]string{
			{"value": pairingDecisionAllow, "text": common.T("PushPairingAllow")},
			{"value": pairingDecisionIgnore, "text": common.T("PushPairingIgnore")},
		},
	}})
}

// pairingDecision reads the owner's choice out of one callback, accepting both
// the {index,value} select shape and a bare value string.
func pairingDecision(actionIDs []string, params map[string]any) (string, bool) {
	if len(actionIDs) != 1 || actionIDs[0] != pairingFormActionID || params == nil {
		return "", false
	}
	raw := params["decision"]
	value := ""
	switch v := raw.(type) {
	case string:
		value = v
	case map[string]any:
		value, _ = v["value"].(string)
	}
	if value != pairingDecisionAllow && value != pairingDecisionIgnore {
		return "", false
	}
	return value, true
}

// pairingDesc names who is asking, in the words an owner needs to decide: the
// group's title or the person's nick, plus the id they can verify in the org.
func pairingDesc(rec PairingRecord) string {
	if rec.Kind == "group" {
		name := strings.TrimSpace(rec.GroupName)
		if name == "" {
			name = rec.ConversationID
		}
		return common.T("PushPairingLabelGroup", map[string]any{common.TemplateName: name}) + "\n" +
			common.T("PushPairingLabelAsker", map[string]any{
				common.TemplateName: pairingOrUnknown(rec.RequesterName),
				common.TemplateID:   rec.StaffID,
			})
	}
	return common.T("PushPairingLabelPerson", map[string]any{
		common.TemplateName: pairingOrUnknown(rec.RequesterName),
		common.TemplateID:   rec.StaffID,
	})
}

func pairingOrUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return common.T("PushPairingUnknownName")
	}
	return s
}

// onPairingCallback handles one owner click. A callback is consumed only after
// it is known to be a real decision by a configured owner: a stray click or a
// malformed submission must not bury the ask the owner still has to answer.
// The decision is written first and the held message is taken (not peeked), so
// a retried callback cannot replay the applicant's message a second time.
func (m *Manager) onPairingCallback(ctx context.Context, req *card.CardRequest) *card.CardResponse {
	track := req.OutTrackId
	if final, ok := pairing.handledParams(track); ok {
		// Redelivery (or a second owner's card): replay the locked terminal
		// state. Never re-apply the decision or re-run the held message.
		return cardParamsResponse(final)
	}

	p := pairing.peekCard(track)
	if p == nil {
		// Stale, expired or never tracked. Qoder locks such an interaction with
		// a resolved state instead of leaving a form that still looks usable.
		slog.Warn("dingtalk: pairing callback for unknown/expired card", "out_track_id", track)
		stale := pairingStaleParams()
		pairing.resolve([]string{track}, stale)
		return cardParamsResponse(stale)
	}

	decision, ok := pairingDecision(req.CardActionData.CardPrivateData.ActionIdList,
		req.CardActionData.CardPrivateData.Params)
	if !ok || !m.isPairingOwner(req.UserId) {
		// Only a configured owner may admit anyone. A non-owner click or a bad
		// form is not a decision: the card stays live for the real owner, and
		// only its visible message changes. This mirrors Qoder's pending event
		// keeping `available` on invalid input.
		reason := common.T("PushPairingDenied")
		if !ok {
			reason = common.T("PushAskAnswerRequired")
		}
		slog.Warn("dingtalk: pairing callback is not a decision",
			"out_track_id", track, "user_id", req.UserId, "valid", ok)
		kept := cloneParams(p.params)
		kept["lastMessage"] = reason
		return cardParamsResponse(kept)
	}

	// Known owner + valid decision: consume now. A concurrent callback racing
	// this one loses here and falls into the handled/stale replay path above.
	if p = pairing.takeCard(track); p == nil {
		if final, ok := pairing.handledParams(track); ok {
			return cardParamsResponse(final)
		}
		return cardParamsResponse(pairingStaleParams())
	}

	status := "rejected"
	if decision == pairingDecisionAllow {
		status = "approved"
	}
	if store := pairing.getStore(); store != nil {
		if err := store.SetPairingStatus(p.pairKey, status); err != nil {
			slog.Warn("dingtalk: pairing decision not saved", "error", err, "pair_key", p.pairKey)
		}
	}

	terminal := pairingTerminalParams(p.params, status)
	pairing.resolve(p.trackIDs, terminal)

	if decision != pairingDecisionAllow {
		// A rejection is final for this ask: drop the held message so a later
		// approval through another path can never replay it, and tell the
		// applicant why nothing happened (Qoder's pairingRejected text).
		pairing.dropHold(p.pairKey)
		m.notifyPairingRejected(ctx, p)
		slog.Info("dingtalk: pairing ignored", "pair_key", p.pairKey, "owner", req.UserId)
		return cardParamsResponse(terminal)
	}

	m.notifyPairingApproved(ctx, p)
	if replay := pairing.takeHold(p.pairKey); replay != nil {
		slog.Info("dingtalk: pairing approved, replaying the held message", "pair_key", p.pairKey)
		go replay()
	}
	return cardParamsResponse(terminal)
}

// pairingStaleParams locks a card whose request is gone or already handled.
func pairingStaleParams() map[string]string {
	text := common.T("PushPairingStale")
	params := publicFormParams("readonly", text, text, "expired", text, publicEmptyFormJSON())
	params["lastMessage"] = text
	return params
}

// notifyPairingApproved tells the applicant they are in.
func (m *Manager) notifyPairingApproved(ctx context.Context, p *pendingPairing) {
	m.notifyPairingDecision(ctx, p, common.T("PushPairingApproved"))
}

// notifyPairingRejected tells the applicant their request was ignored — Qoder's
// pairingRejected result, delivered to the same target the request came from.
func (m *Manager) notifyPairingRejected(ctx context.Context, p *pendingPairing) {
	m.notifyPairingDecision(ctx, p, common.T("PushPairingRejected"))
}

// notifyPairingDecision posts one decision notice back to the original scope:
// the group conversation for a group ask, the requester's single chat for a
// person ask. The group title is only context, never the address.
func (m *Manager) notifyPairingDecision(ctx context.Context, p *pendingPairing, text string) {
	title := pairingTitle(p.kind)
	if p.kind == pairingKindGroup {
		// The group's conversation id is the only addressable target for a
		// group ask; send through the robot API, never to a member's DM.
		if err := m.SendGroupMarkdownMessage(ctx, strings.TrimPrefix(p.pairKey, "group:"), title, text); err != nil {
			slog.Warn("dingtalk: pairing group notice failed", "error", err, "pair_key", p.pairKey)
		}
		return
	}
	if p.requester == "" {
		return
	}
	if err := m.SendMarkdownMessage(ctx, p.requester, title, text); err != nil {
		slog.Warn("dingtalk: pairing notice failed", "error", err, "pair_key", p.pairKey)
	}
}

func pairingTerminalParams(params map[string]string, status string) map[string]string {
	out := cloneParams(params)
	text := common.T("PushPairingIgnoredResult")
	if status == "approved" {
		text = common.T("PushPairingAllowedResult")
	}
	out["card_status"] = "submitted"
	out["form_btn_text"] = text
	out["question_desc"] = out["question_desc"] + "\n\n" + text
	out["lastMessage"] = text
	out["form"] = publicEmptyFormJSON()
	return out
}
