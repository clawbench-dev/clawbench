package dingtalk

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"clawbench/internal/push/common"

	"github.com/google/uuid"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/card"
)

const (
	// approvalTrackPrefix marks approval-card outTrackIds so the single card
	// callback router can tell them apart from ask cards.
	approvalTrackPrefix = "clawbench-appr-"
	// approvalCardMaxOptions bounds the template's button slots. ACP agents
	// offer 2–3 options today; extras beyond the cap are dropped from the
	// card (the web UI still offers them).
	approvalCardMaxOptions = 4
	// approvalPendingTTL bounds how long a clickable approval card is tracked.
	// The permission itself can outlive this (the agent blocks on it), but an
	// older card is answered through the web UI instead.
	approvalPendingTTL = 2 * time.Hour
	// approvalHandledTTL is the callback-retry replay window.
	approvalHandledTTL = 10 * time.Minute
)

// pendingApproval is one live approval card for one recipient.
type pendingApproval struct {
	OutTrackID   string
	SessionID    string
	SessionTitle string
	PermissionID string // "perm_<acp toolCallId>", what RespondPermission accepts
	ToolName     string
	UserID       string
	Options      []common.PermissionOption
	Params       map[string]string // last known card variables
	Public       bool              // shared public interaction template (vs legacy b1..b4)
	Created      time.Time
}

type approvalRegistry struct {
	mu      sync.Mutex
	byTrack map[string]*pendingApproval
	byPerm  map[string]string // sessionID+"\x00"+permissionID -> outTrackID
	handled map[string]map[string]string
}

var approvals = &approvalRegistry{
	byTrack: map[string]*pendingApproval{},
	byPerm:  map[string]string{},
	handled: map[string]map[string]string{},
}

func permKey(sessionID, permissionID string) string {
	return sessionID + "\x00" + permissionID
}

func (r *approvalRegistry) cleanupLocked(now time.Time) {
	for track, p := range r.byTrack {
		if now.Sub(p.Created) > approvalPendingTTL {
			delete(r.byTrack, track)
			if r.byPerm[permKey(p.SessionID, p.PermissionID)] == track {
				delete(r.byPerm, permKey(p.SessionID, p.PermissionID))
			}
		}
	}
	for track, pm := range r.handled {
		if t, ok := pm["__at__"]; ok {
			if at, err := time.Parse(time.RFC3339Nano, t); err == nil && now.Sub(at) > approvalHandledTTL {
				delete(r.handled, track)
			}
		}
	}
}

func (r *approvalRegistry) register(p *pendingApproval) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleanupLocked(time.Now())
	r.byTrack[p.OutTrackID] = p
	r.byPerm[permKey(p.SessionID, p.PermissionID)] = p.OutTrackID
}

func (r *approvalRegistry) byTrackLocked(track string) *pendingApproval {
	if p := r.byTrack[track]; p != nil {
		cp := *p
		return &cp
	}
	return nil
}

func (r *approvalRegistry) lookupTrack(track string) *pendingApproval {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleanupLocked(time.Now())
	return r.byTrackLocked(track)
}

func (r *approvalRegistry) resolve(track string, params map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p := r.byTrack[track]; p != nil {
		delete(r.byTrack, track)
		delete(r.byPerm, permKey(p.SessionID, p.PermissionID))
	}
	if params != nil {
		cp := make(map[string]string, len(params)+1)
		for k, v := range params {
			cp[k] = v
		}
		cp["__at__"] = time.Now().Format(time.RFC3339Nano)
		r.handled[track] = cp
	}
}

// markDelivered points the permission lookup at a card that actually landed,
// so a later external resolution updates a visible card rather than a failed
// registration.
func (r *approvalRegistry) markDelivered(track string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p := r.byTrack[track]; p != nil {
		r.byPerm[permKey(p.SessionID, p.PermissionID)] = track
	}
}

// remove drops a registration whose card never landed. If it had taken over
// the permission lookup, another live card for the same permission (another
// recipient's) is promoted so an external resolution still finds one.
func (r *approvalRegistry) remove(track string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.byTrack[track]
	if p == nil {
		return
	}
	delete(r.byTrack, track)
	key := permKey(p.SessionID, p.PermissionID)
	if r.byPerm[key] != track {
		return
	}
	delete(r.byPerm, key)
	for otherTrack, other := range r.byTrack {
		if other.SessionID == p.SessionID && other.PermissionID == p.PermissionID {
			r.byPerm[key] = otherTrack
			break
		}
	}
}

func (r *approvalRegistry) handledParams(track string) (map[string]string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleanupLocked(time.Now())
	params, ok := r.handled[track]
	if !ok {
		return nil, false
	}
	cp := make(map[string]string, len(params))
	for k, v := range params {
		if k == "__at__" {
			continue
		}
		cp[k] = v
	}
	return cp, true
}

// find tracks the pending card for a permission resolved elsewhere. Returns
// (pending, outTrackID); the caller decides whether to push an update.
func (r *approvalRegistry) findPermission(sessionID, permissionID string) *pendingApproval {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cleanupLocked(time.Now())
	track := r.byPerm[permKey(sessionID, permissionID)]
	if track == "" {
		return nil
	}
	if p := r.byTrack[track]; p != nil {
		cp := *p
		return &cp
	}
	return nil
}

// permissionBridge is the optional RespondPermission surface of the session
// messenger. Kept off the shared interface so backends without approvals (and
// existing test doubles) do not need no-op methods.
type permissionBridge interface {
	RespondPermission(sessionID, toolCallID, optionID string, cancelled bool) error
}

func permissionBridgeStore() permissionBridge {
	if sessionMessenger == nil {
		return nil
	}
	b, _ := sessionMessenger.(permissionBridge)
	return b
}

// approvalTargets returns the users tied to a session WITHOUT the broadcast
// fallback. It uses the push lookup (sync ∪ bound ∪ last + the turn's own DM
// origin) so a person who started the turn from a plain/sticky message still
// gets the approval card; an approval must only reach chats the session
// actually belongs to, never every subscriber in the org.
func approvalTargets(sessionID string) ([]common.SubscriberInfo, error) {
	return sessionPushSubscribers(sessionID)
}

// cardNoticeWindow is how long a delivered approval card suppresses the plain
// permission_pending text push for the same session. The card and the text
// notify the same request seconds apart; the window comfortably covers their
// ordering jitter but never silences a later, genuinely new request — every new
// request clears the claim before it tries to send its own card.
const cardNoticeWindow = 2 * time.Minute

var recentApprovalCards sync.Map // sessionID -> time.Time

func approvalCardRecentlySent(sessionID string) bool {
	v, ok := recentApprovalCards.Load(sessionID)
	if !ok {
		return false
	}
	at, _ := v.(time.Time)
	if time.Since(at) > cardNoticeWindow {
		recentApprovalCards.Delete(sessionID)
		return false
	}
	return true
}

// PushPermissionRequest delivers an interactive approval card for one pending
// ACP permission to the users related to the session. Returns true when at
// least one card landed; false (no client gate, no targeted subscriber, send
// failure) leaves the caller's text notification as the only notice.
// ApprovalCardTemplateID selects a self-built template (legacy b1..b4
// contract); empty uses the shared public interaction template by default.
func PushPermissionRequest(sessionID, sessionTitle string, req common.PermissionRequest) bool {
	// A new request resets the claim first: the previous request's card must not
	// silence THIS request's text fallback when this one cannot be delivered.
	// Only a card that actually lands for this request suppresses its text.
	if sessionID != "" {
		recentApprovalCards.Delete(sessionID)
	}
	if sessionID == "" || req.PermissionID == "" {
		return false
	}
	if !IsStarted() {
		pushBlocked("approval", sessionID, "manager_not_started")
		return false
	}
	if db == nil {
		pushBlocked("approval", sessionID, "no_db_adapter")
		return false
	}
	if mode := GetPushMode(); mode != "dingtalk" {
		pushBlocked("approval", sessionID, "push_mode="+mode)
		return false
	}
	if clientOnline(sessionID) {
		pushBlocked("approval", sessionID, "ui_client_online")
		return false
	}
	mgr := GetManager()
	if mgr == nil {
		return false
	}
	options := normalizeApprovalOptions(req.Options)
	if len(options) == 0 {
		return false
	}

	subs, err := approvalTargets(sessionID)
	if err != nil {
		slog.Warn("dingtalk: approval card subscribers failed", "error", err, "session_id", sessionID)
		return false
	}
	// A group turn's approval is the asking member's alone: the card goes to
	// their own robot single-chat and to nobody else — not the group (a shared
	// "approve rm -rf" would let any member act on it), not the other members'
	// DMs. Their own subscription rows are dropped outright for the same reason.
	// With no requester (an external member with no staffId, or a turn whose
	// origin is gone), no card is sent and the text notification stands.
	if groupConv, requester := groupTurnOf(sessionID); groupConv != "" {
		if requester == "" {
			slog.Info("dingtalk: group turn has no identifiable requester, approval card skipped",
				"session_id", sessionID, "conversation_id", groupConv)
			return false
		}
		subs = []common.SubscriberInfo{{UserID: requester}}
	}
	if len(subs) == 0 {
		slog.Warn("dingtalk: no approval card recipient", "session_id", sessionID)
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	heading := mgr.sessionDisplayLabel(sessionID, sessionTitle)
	public := mgr.config().ApprovalCardTemplateID == ""
	sent := 0
	for _, sub := range subs {
		params := approvalCardParams(heading, req, options, "pending", "")
		if public {
			params = publicApprovalPendingParams(heading, req, options)
		}
		trackID := approvalTrackPrefix + uuid.NewString()
		// Register BEFORE the send: the card send is off the event loop now, so
		// a web-side answer (PermissionResolved) can land while the HTTP call is
		// still in flight. A missing registration would leave that card live.
		approvals.register(&pendingApproval{
			OutTrackID:   trackID,
			SessionID:    sessionID,
			SessionTitle: sessionTitle,
			PermissionID: req.PermissionID,
			ToolName:     req.ToolName,
			UserID:       sub.UserID,
			Options:      options,
			Params:       params,
			Public:       public,
			Created:      time.Now(),
		})
		// An approval never goes to the group space, even for a group turn, so the
		// target is always the recipient's single chat.
		if err := mgr.createAndDeliverTemplate(ctx, mgr.approvalTemplateID(),
			userTarget(sub.UserID), trackID, params); err != nil {
			slog.Warn("dingtalk: approval card send failed",
				"error", err, "user_id", sub.UserID, "session_id", sessionID)
			approvals.remove(trackID)
			continue
		}
		approvals.markDelivered(trackID)
		sent++
	}
	if sent > 0 {
		recentApprovalCards.Store(sessionID, time.Now())
		slog.Info("dingtalk: approval cards delivered",
			"session_id", sessionID, "sent", sent, "permission_id", req.PermissionID)
	}
	return sent > 0
}

// normalizeApprovalOptions drops nameless options and clips to the template's
// button slots.
func normalizeApprovalOptions(in []common.PermissionOption) []common.PermissionOption {
	out := make([]common.PermissionOption, 0, len(in))
	for _, o := range in {
		if strings.TrimSpace(o.OptionID) == "" || len(out) >= approvalCardMaxOptions {
			continue
		}
		if o.Name == "" {
			o.Name = o.OptionID
		}
		out = append(out, o)
	}
	return out
}

// approvalCardParams renders the self-built (legacy contract) approval card
// variable map. status: pending / approved / rejected / handled (resolved
// elsewhere or expired).
func approvalCardParams(heading string, req common.PermissionRequest, options []common.PermissionOption, status, result string) map[string]string {
	command, filePath := permissionCommandFile(req.ToolInput)
	params := map[string]string{
		"title":       heading,
		"intro":       common.T("PushApprovalIntro"),
		"tool":        req.ToolName,
		"command":     command,
		"file_path":   filePath,
		"risk":        common.T("PushApprovalRisk"),
		"status":      status,
		"result":      result,
		"lastMessage": common.T("PushApprovalTitle") + " · " + req.ToolName,
	}
	for i := 0; i < approvalCardMaxOptions; i++ {
		key := "b" + strconv.Itoa(i+1)
		if i < len(options) {
			params[key] = options[i].Name
		} else {
			params[key] = ""
		}
	}
	return params
}

// permissionCommandFile extracts the actionable detail from the permission's
// tool-input JSON (same fields the web PermissionApproval card shows).
func permissionCommandFile(toolInput string) (command, filePath string) {
	if toolInput == "" {
		return "", ""
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(toolInput), &parsed); err != nil {
		return "", ""
	}
	command, _ = parsed["command"].(string)
	filePath, _ = parsed["file_path"].(string)
	if filePath == "" {
		filePath, _ = parsed["path"].(string)
	}
	return command, filePath
}

// onApprovalCallback handles the Stream callback of an approval card button.
func (m *Manager) onApprovalCallback(ctx context.Context, req *card.CardRequest) *card.CardResponse {
	track := req.OutTrackId
	params := req.CardActionData.CardPrivateData.Params

	if handled, ok := approvals.handledParams(track); ok {
		// Already resolved (callback retry, double click, or resolved in the
		// web UI). Replay the final state; never re-submit the answer.
		return cardParamsResponse(handled)
	}

	p := approvals.lookupTrack(track)
	if p == nil {
		// Stale / expired / never-tracked card. Qoder locks it with
		// `interactionResolved` instead of leaving a form that still looks
		// answerable: from the phone an empty response reads as a broken card.
		// A request resolved in the web UI is caught by handledParams above and
		// keeps its approval-specific wording, so this path stays distinct.
		slog.Warn("dingtalk: approval callback for unknown/expired card", "out_track_id", track)
		resolved := common.T("PushAskCardResolved")
		stale := publicFormParams("readonly", common.T("PushApprovalTitle"),
			resolved, "expired", common.T("PushApprovalEnded"), publicEmptyFormJSON())
		stale["status"] = "handled"
		stale["result"] = resolved
		stale["lastMessage"] = resolved
		// Lock it so a replayed click returns the identical terminal card.
		approvals.resolve(track, stale)
		return cardParamsResponse(stale)
	}

	if req.UserId != "" && p.UserID != "" && req.UserId != p.UserID {
		slog.Warn("dingtalk: approval callback from a different user",
			"out_track_id", track, "clicker", req.UserId, "owner", p.UserID)
		// Qoder interactionOwner: the card stays actionable for its owner.
		denied := cloneParams(p.Params)
		denied["lastMessage"] = common.T("PushInteractionOwner")
		return cardParamsResponse(denied)
	}

	if isUserCancel(params) {
		return m.onApprovalCancel(track, p)
	}

	var opt common.PermissionOption
	var feedback string
	if p.Public {
		id, form, ok := publicCallbackAction(req.CardActionData.CardPrivateData.ActionIdList, params)
		if ok && id == approvalFormActionID {
			opt, ok = approvalOptionFromForm(p.Options, form["approval"])
			if ok {
				feedback = publicFormString(form, "feedback")
			}
		} else {
			ok = false
		}
		if !ok {
			// Keep the card pending and say why — never silently accept a
			// tampered choice nor silently drop the click.
			slog.Warn("dingtalk: approval callback form invalid",
				"out_track_id", track, "params", params)
			return cardParamsResponse(approvalErrorParams(p, common.T("PushAskAnswerRequired")))
		}
	} else {
		idx, err := strconv.Atoi(approvalParamString(params, "option_index"))
		if err != nil || idx < 0 || idx >= len(p.Options) {
			slog.Warn("dingtalk: approval callback option_index invalid",
				"out_track_id", track, "raw", params["option_index"], "options", len(p.Options))
			return cardParamsResponse(approvalErrorParams(p, common.T("PushAskAnswerRequired")))
		}
		opt = p.Options[idx]
	}

	bridge := permissionBridgeStore()
	if bridge == nil {
		slog.Warn("dingtalk: no permission responder for approval card", "session_id", p.SessionID)
		return cardParamsResponse(approvalErrorParams(p, common.T("PushInteractionNotReady")))
	}
	if err := bridge.RespondPermission(p.SessionID, p.PermissionID, opt.OptionID, false); err != nil {
		// The permission is no longer pending — someone answered it in the
		// web UI (or the turn was cancelled). Lock the card to its handled
		// state instead of pretending the click took effect.
		slog.Info("dingtalk: approval respond failed (likely handled elsewhere)",
			"error", err, "session_id", p.SessionID, "permission_id", p.PermissionID)
		handled := m.approvalTerminalParams(p, "handled",
			common.T("PushApprovalHandledElsewhere"), common.T("PushApprovalHandledElsewhere"), "")
		approvals.resolve(track, handled)
		return cardParamsResponse(handled)
	}

	approved := approvalOptionApproved(opt)
	status := "rejected"
	if approved {
		status = "approved"
	}
	result := common.T("PushApprovalRejected", map[string]any{"Name": optionDisplayName(opt)})
	if approved {
		result = common.T("PushApprovalApproved", map[string]any{"Name": optionDisplayName(opt)})
	}
	statusText := common.T("PushApprovalDeniedDone")
	if approved {
		statusText = common.T("PushApprovalAllowed")
	}
	// Qoder carries the optional 补充说明 into the result, not only a separate
	// chat message. Surface it in the submitted card params (legacy `result`
	// and the public card's note) so it survives on re-render and on callback
	// replay, while still posting the note to the session as before.
	if feedback != "" {
		feedbackNote := common.T("PushApprovalFeedbackNote", map[string]any{"Text": feedback})
		result += "\n\n" + feedbackNote
		if sessionMessenger != nil {
			if err := sessionMessenger.SendMessageToSession(p.SessionID, feedbackNote, nil); err != nil {
				// The permission itself is resolved; a lost note must not undo that.
				slog.Warn("dingtalk: approval feedback send failed", "error", err, "session_id", p.SessionID)
			}
		}
	}
	final := m.approvalTerminalParams(p, status, result, statusText, result)
	approvals.resolve(track, final)
	slog.Info("dingtalk: approval card resolved",
		"session_id", p.SessionID, "permission_id", p.PermissionID,
		"option_id", opt.OptionID, "status", status, "user_id", req.UserId)
	return cardParamsResponse(final)
}

// approvalTerminalParams renders the resolved approval card under whichever
// template contract it was created with. legacyStatus/legacyResult carry the
// old contract's variables; publicStatusText/note render the public card
// (legacyStatus "handled" maps to the expired state).
func (m *Manager) approvalTerminalParams(p *pendingApproval, legacyStatus, legacyResult, publicStatusText, note string) map[string]string {
	heading := m.sessionDisplayLabel(p.SessionID, p.SessionTitle)
	if p.Public {
		publicStatus := "submitted"
		if legacyStatus == "handled" {
			publicStatus = "expired"
		}
		return publicApprovalTerminalParams(heading,
			common.PermissionRequest{PermissionID: p.PermissionID, ToolName: p.ToolName},
			publicStatus, publicStatusText, note)
	}
	return approvalCardParams(heading,
		common.PermissionRequest{PermissionID: p.PermissionID, ToolName: p.ToolName},
		p.Options, legacyStatus, legacyResult)
}

// onApprovalCancel handles the public template's cancel button on an approval
// card: end the execution and lock the card.
func (m *Manager) onApprovalCancel(track string, p *pendingApproval) *card.CardResponse {
	statusText := common.T("PushAskCardCancelling")
	if sessionMessenger != nil {
		if _, _, err := sessionMessenger.StopAndClearSession(p.SessionID); err != nil {
			slog.Warn("dingtalk: approval cancel stop failed", "error", err, "session_id", p.SessionID)
		}
	}
	heading := m.sessionDisplayLabel(p.SessionID, p.SessionTitle)
	req := common.PermissionRequest{PermissionID: p.PermissionID, ToolName: p.ToolName}
	var final map[string]string
	if p.Public {
		// Cancel is the user's own terminal action: the card reads submitted.
		final = publicApprovalTerminalParams(heading, req, "submitted", statusText, "")
	} else {
		final = approvalCardParams(heading, req, p.Options, "handled", statusText)
	}
	approvals.resolve(track, final)
	slog.Info("dingtalk: approval card cancelled", "session_id", p.SessionID, "permission_id", p.PermissionID)
	return cardParamsResponse(final)
}

// optionDisplayName is the responder attribution for the card's result line.
// ACP option names are the agent's own wording ("Allow once"), which is more
// meaningful to the approver than a bare id.
func optionDisplayName(opt common.PermissionOption) string {
	if opt.Name != "" {
		return opt.Name
	}
	return opt.OptionID
}

// approvalOptionApproved maps an option to its outcome semantics: kind wins,
// then id/name keywords for agents that omit the kind.
func approvalOptionApproved(opt common.PermissionOption) bool {
	k := strings.ToLower(opt.Kind)
	switch {
	case strings.HasPrefix(k, "allow"):
		return true
	case strings.HasPrefix(k, "reject"):
		return false
	case k != "":
		return false
	}
	hay := strings.ToLower(opt.OptionID + " " + opt.Name)
	if strings.Contains(hay, "reject") || strings.Contains(hay, "deny") {
		return false
	}
	return true
}

// PushPermissionResolved locks approval cards for a permission that ended by
// other means (web UI answer, cancel, timeout). The executor emits the
// PermissionApproval tool_result exactly once, whichever path responded.
func PushPermissionResolved(sessionID, permissionBlockID string) {
	if !IsStarted() || sessionID == "" || permissionBlockID == "" {
		return
	}
	p := approvals.findPermission(sessionID, permissionBlockID)
	if p == nil {
		return
	}
	mgr := GetManager()
	if mgr == nil {
		return
	}
	handled := mgr.approvalTerminalParams(p, "handled",
		common.T("PushApprovalHandledElsewhere"), common.T("PushApprovalHandledElsewhere"), "")
	approvals.resolve(p.OutTrackID, handled)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := mgr.updateCardParams(ctx, p.OutTrackID, handled); err != nil {
		slog.Warn("dingtalk: approval card handled-update failed",
			"error", err, "out_track_id", p.OutTrackID)
	}
}

func cardParamsResponse(params map[string]string) *card.CardResponse {
	return &card.CardResponse{
		CardUpdateOptions: &card.CardUpdateOptions{UpdateCardDataByKey: true},
		CardData:          &card.CardDataDto{CardParamMap: params},
	}
}

// approvalParamString coerces one card callback param to text. Templates send
// button values as strings; some renderers deliver numbers as JSON floats.
func approvalParamString(params map[string]any, key string) string {
	switch v := params[key].(type) {
	case string:
		return v
	case float64:
		return strconv.Itoa(int(v))
	default:
		return ""
	}
}

// approvalErrorParams keeps a rejected approval card answerable and makes the
// reason visible. The public form template renders question_desc, not
// lastMessage — writing only the latter looks like the button is dead.
func approvalErrorParams(p *pendingApproval, message string) map[string]string {
	kept := cloneParams(p.Params)
	if desc, ok := kept["question_desc"]; ok {
		kept["question_desc"] = message + "\n\n" + desc
	}
	kept["lastMessage"] = message
	return kept
}

func cloneParams(src map[string]string) map[string]string {
	out := make(map[string]string, len(src)+1)
	for k, v := range src {
		out[k] = v
	}
	return out
}

// approvalChoiceIndex reads the SELECT callback's `index`, which JSON
// decoding delivers as float64 and hand-built Go callbacks as int.
func approvalChoiceIndex(raw any) (int, bool) {
	switch v := raw.(type) {
	case float64:
		i := int(v)
		return i, v == float64(i)
	case int:
		return v, true
	}
	return 0, false
}

// approvalOptionFromForm maps the public SELECT callback back to a known ACP
// option with Qoder's permissionAnswer defense: when the callback supplies an
// object {index, value}, the index must be in range and name exactly that
// option. A tampered index/value pair therefore cannot redirect the click to
// a different choice. Bare option-id strings stay accepted for renderers that
// omit the index (and the plugin's own JSON-string form).
func approvalOptionFromForm(options []common.PermissionOption, raw any) (common.PermissionOption, bool) {
	if choice, ok := raw.(map[string]any); ok {
		idx, valid := approvalChoiceIndex(choice["index"])
		if !valid || idx < 0 || idx >= len(options) {
			return common.PermissionOption{}, false
		}
		value, _ := choice["value"].(string)
		if value == "" || value != options[idx].OptionID {
			return common.PermissionOption{}, false
		}
		return options[idx], true
	}
	return findApprovalOption(options, raw)
}
