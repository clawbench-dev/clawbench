package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"clawbench/internal/cardkit"
	"clawbench/internal/cardreq"
	"clawbench/internal/i18n"
	"clawbench/internal/model"
)

// ACP form elicitation (agent → client).
//
// OpenCode asks the user questions through `elicitation/create` with a JSON
// Schema form instead of a permission request. The agent BLOCKS on that RPC
// until the client answers, so the form becomes the platform's ask card — the
// same card the model writes, presented as a dialog in the session that asked —
// and the selection travels back as the RPC result. When the capability is not
// advertised at all the agent short-circuits to its own "the question couldn't
// be shown" fallback and the model invents an answer — that is the reported
// issue #633.
//
// Scope: only the `form` mode is advertised (see buildInitializeRequest); URL
// elicitations are declined. Fields the card cannot express (numbers, booleans,
// free text in a multi-question form) are left out of the answer, which the
// agent reports back to the model as "unanswered" — a graceful degradation, not
// an error.

// elicitationAnswerTimeout bounds how long an unanswered question may block a
// turn. The card is a request for a human, and some turns have no human behind
// them (a scheduled task, a session the user walked away from). Without a
// backstop those turns would hang forever — the stall watchdog deliberately
// ignores a pending card, since waiting on a person is legitimate.
const elicitationAnswerTimeout = 30 * time.Minute

// elicitationSeq keeps ids unique within a process. The timestamp is part of
// the id so two connections created in the same nanosecond still differ.
var elicitationSeq atomic.Int64

// elicitationQuestion is one question the agent's form asks.
//
// Key is the schema property name — it is the ask card's question id and what
// the answer must be keyed by. Value is the property value an option stands
// for (the schema `const`), which differs from the label the user reads;
// CustomKey is the agent's companion "<key>_custom" free-text field, folded into
// this question rather than becoming a question of its own.
type elicitationQuestion struct {
	Key         string
	Header      string
	Question    string
	MultiSelect bool
	Options     []elicitationOption
	CustomKey   string
}

type elicitationOption struct {
	Label       string
	Value       string
	Description string
}

// pendingElicitation is one blocking `elicitation/create` waiting on the user.
//
// The wait itself lives in cardreq (the ask card registered under ID). This
// record only keeps what is needed to close the card when its session goes away
// and to turn the card's answer batch back into the agent's form content.
type pendingElicitation struct {
	ID           string // the ask card id ("elic_…")
	ACPSessionID string // the ACP session whose connection owns the request
	SessionID    string // the ClawBench session the card was registered on (timeline)
	Questions    []elicitationQuestion
	// Labels[questionID][label] = the property value that option stands for.
	Labels map[string]map[string]string
}

// CreateElicitation implements the ACP client side of `elicitation/create`
// (form mode only). It registers a dialog ask card for the session that asked
// and blocks until the user answers, the card expires, or the turn ends.
func (c *ClawBenchACPClient) CreateElicitation(
	ctx context.Context,
	p acp.CreateElicitationRequest,
) (acp.CreateElicitationResponse, error) {
	if p.Form == nil {
		// Only form elicitation is advertised; a URL request means the agent
		// ignored the capability. Declining lets it fall back on its own.
		return elicitationDecline(), nil
	}

	questions := buildElicitationQuestions(p.Form.RequestedSchema)
	if len(questions) == 0 {
		// Nothing the card can express. Accept with empty content: the agent
		// then reports "unanswered" to the model and continues. Declining or
		// cancelling would end the whole turn instead.
		return elicitationAccept(nil), nil
	}

	c.mu.Lock()
	acpSessionID := c.activeSessionID
	ch, hasRoute := c.sessionRoutes[acpSessionID]
	c.mu.Unlock()
	if !hasRoute || ch == nil {
		// No live stream to show the card on (turn already finished, or a
		// session that is not being watched). Degrade the same way.
		slog.Warn("acp: elicitation with no active stream, answering unanswered",
			"session_id", acpSessionID, "questions", len(questions))
		return elicitationAccept(nil), nil
	}
	// The card has to land in a session (the dialog only pops in the session
	// that asked). Without a ClawBench session there is nowhere to show it, so
	// treat it like an unrenderable form instead of guessing.
	if c.connRef == nil || c.connRef.clawbenchSID == "" {
		slog.Warn("acp: elicitation with no ClawBench session, answering unanswered",
			"session_id", acpSessionID, "questions", len(questions))
		return elicitationAccept(nil), nil
	}
	cardSession := resolveTimelineSession(c.connRef.clawbenchSID)

	// Tell the stall watchdog this turn is legitimately waiting on a human.
	// Paired with the function's return (answered, cancelled or expired).
	c.connRef.pendingElicitations.Add(1)
	defer c.connRef.pendingElicitations.Add(-1)

	id := fmt.Sprintf("elic_%d_%d", time.Now().UnixNano(), elicitationSeq.Add(1))
	payload, labels := elicitationAskPayload(questions)
	pp := &pendingElicitation{
		ID:           id,
		ACPSessionID: acpSessionID,
		SessionID:    cardSession,
		Questions:    questions,
		Labels:       labels,
	}
	c.mu.Lock()
	c.pendingElicitations[id] = pp
	c.mu.Unlock()

	// The whole wait lives in cardreq: the card is answerable through
	// POST /api/cards/answer like every other answerable card, and its
	// outcome comes back on the waiter channel.
	_, outcome, err := cardreq.Default().Open(cardreq.OpenRequest{
		SessionID:      cardSession,
		CardID:         id,
		Tag:            "ask",
		Title:          elicitationCardTitle(p.Form.Message, questions),
		Detail:         strings.TrimSpace(p.Form.Message),
		Data:           payload,
		Channel:        cardkit.ChannelWaiter,
		ExpiresAt:      time.Now().Add(elicitationAnswerTimeout),
		OwnerSessionID: c.connRef.clawbenchSID,
	})
	if err != nil {
		c.forgetElicitation(id)
		slog.Warn("acp: could not open the ask card for the elicitation",
			"session_id", cardSession, "card_id", id, "err", err)
		return elicitationAccept(nil), nil
	}

	// The card block joins the running turn: it is persisted with the turn (so
	// the question and its answer stay in the transcript) and, until it is
	// settled, the dialog overlay renders it in the session that asked.
	forwardACPEvent(ch, StreamEvent{Type: "card", Card: elicitationCardBlock(id, payload)})

	select {
	case res := <-outcome:
		c.forgetElicitation(id)
		switch res.State {
		case cardreq.StateSettled:
			return elicitationAccept(elicitationContentFromAnswers(pp, res.Answers)), nil
		case cardreq.StateExpired:
			// Nobody answered. Accept with empty content: the agent reports
			// "unanswered" to the model and the turn continues. Cancelling would
			// end the whole turn, which is worse than a model assumption.
			slog.Warn("acp: elicitation timed out with no answer",
				"session_id", cardSession, "card_id", id, "timeout", elicitationAnswerTimeout)
			return elicitationAccept(nil), nil
		default:
			// The turn ended (or the card was cancelled) while it was up; the
			// answer is worthless now, so tell the agent to stop waiting.
			return acp.CreateElicitationResponse{
				Cancel: &acp.CreateElicitationCancel{Action: "cancel"},
			}, nil
		}
	case <-ctx.Done():
		c.forgetElicitation(id)
		// The connection is going away — close the card so no panel keeps
		// showing a question nobody can answer, and tell the agent to stop
		// waiting rather than leaving it blocked on a request that is gone.
		cardreq.Default().Cancel(cardSession, id)
		return acp.CreateElicitationResponse{
			Cancel: &acp.CreateElicitationCancel{Action: "cancel"},
		}, nil
	}
}

// elicitationAskPayload turns the form's questions into an ask card payload
// plus the table that maps a chosen option label back to its property value.
//
// The card names every question by its schema property (the card's question
// id IS the property name), so the answer batch can be turned back into the
// agent's {property: value} content without a second lookup table in the
// payload (which the ask card's strict validator would refuse anyway).
func elicitationAskPayload(questions []elicitationQuestion) (map[string]any, map[string]map[string]string) { //nolint:gocognit,gocyclo // many independent branches; splitting would scatter the shared validation flow
	out := make([]any, 0, len(questions))
	labels := make(map[string]map[string]string, len(questions))
	for _, q := range questions {
		// The ask card requires question text; a form property may carry only a
		// title, which then IS the question.
		text := strings.TrimSpace(q.Question)
		if text == "" {
			text = strings.TrimSpace(q.Header)
		}
		if text == "" {
			continue
		}
		item := map[string]any{"id": q.Key, "question": text, "multiSelect": q.MultiSelect}
		if h := strings.TrimSpace(q.Header); h != "" && h != text {
			item["header"] = h
		}
		if len(q.Options) > 0 {
			opts := make([]any, 0, len(q.Options))
			seen := make(map[string]bool, len(q.Options))
			valueOf := make(map[string]string, len(q.Options))
			for _, o := range q.Options {
				label := strings.TrimSpace(o.Label)
				if label == "" {
					label = strings.TrimSpace(o.Value)
				}
				if label == "" {
					continue
				}
				value := o.Value
				if value == "" {
					value = label
				}
				// Labels must be unique within a question (the ask card declares
				// it, and the answer comes back as the label): disambiguate with
				// the value, which is unique, before falling back to a counter.
				if seen[label] && value != label && !seen[value] {
					label = value
				}
				for n := 2; seen[label]; n++ {
					label = fmt.Sprintf("%s (%d)", value, n)
				}
				seen[label] = true
				valueOf[label] = value
				opt := map[string]any{"label": label}
				if d := strings.TrimSpace(o.Description); d != "" {
					opt["description"] = d
				}
				opts = append(opts, opt)
			}
			if len(opts) > 0 {
				item["options"] = opts
				labels[q.Key] = valueOf
			}
		}
		out = append(out, item)
	}
	return map[string]any{"questions": out}, labels
}

// elicitationCardBlock is the ask card block the turn carries: the platform's
// ask card, presented as a dialog (answered in the overlay, not inline) on the
// waiter channel (its answer wakes the blocked ACP request).
func elicitationCardBlock(id string, payload map[string]any) *model.ContentBlock {
	loc := i18n.LocalizerForLocale(model.Language)
	return &model.ContentBlock{
		Type:             "card",
		ID:               id,
		Name:             "ask",
		Input:            payload,
		Text:             i18n.T(loc, "CardAskFallback"),
		Done:             true,
		CardPresentation: "dialog",
		CardChannel:      cardkit.ChannelWaiter,
		CardExpiresAt:    time.Now().Add(elicitationAnswerTimeout).UnixMilli(),
	}
}

// elicitationCardTitle is the one line that names the question (the dialog title,
// the notification body): the first question's heading, else the agent's own
// message — "Please answer" says nothing about what is being asked.
func elicitationCardTitle(message string, questions []elicitationQuestion) string {
	if len(questions) > 0 {
		q := questions[0]
		if h := strings.TrimSpace(q.Header); h != "" {
			return truncateRunes(h, 80)
		}
		if t := strings.TrimSpace(q.Question); t != "" {
			return truncateRunes(t, 80)
		}
	}
	if m := strings.TrimSpace(message); m != "" {
		return truncateRunes(m, 80)
	}
	return i18n.BackgroundText("CardAskDialogTitle")
}

// elicitationContentFromAnswers turns the ask card's answer batch back into the
// agent's {property: value} form content.
//
// Selected labels are mapped to the option's value (the schema const) rather
// than sent verbatim: the two only coincide by convention. A free-text question
// (a property with no options) takes its answer from the card's note field; a
// question with a companion "<key>_custom" field routes the note there. A note
// typed against a multiple-choice property that has no companion field is
// dropped — the agent rejects free text for such a field, and sending it would
// turn the whole answer into an error.
func elicitationContentFromAnswers(pp *pendingElicitation, answers []model.CardAnswer) map[string]any {
	byID := make(map[string]model.CardAnswer, len(answers))
	for _, a := range answers {
		byID[a.ID] = a
	}
	content := make(map[string]any, len(pp.Questions))
	for _, q := range pp.Questions {
		a, ok := byID[q.Key]
		if !ok {
			continue
		}
		values := make([]string, 0, len(a.Selected))
		for _, label := range a.Selected {
			value := label
			if mapped, found := pp.Labels[q.Key][label]; found {
				value = mapped
			}
			values = append(values, value)
		}
		switch {
		case q.MultiSelect && len(values) > 0:
			content[q.Key] = values
		case len(values) > 0:
			content[q.Key] = values[0]
		}
		note := strings.TrimSpace(a.Custom)
		if note == "" {
			continue
		}
		if q.CustomKey != "" {
			content[q.CustomKey] = note
			continue
		}
		if len(q.Options) == 0 && content[q.Key] == nil {
			content[q.Key] = note
		}
	}
	return content
}

// CompleteElicitation receives the agent's notice that a URL-based elicitation
// finished. Only form elicitation is advertised, so a URL request is declined
// before the user ever sees it; the notice is accepted and ignored rather than
// surfaced as an error.
func (c *ClawBenchACPClient) CompleteElicitation(ctx context.Context, p acp.CompleteElicitationNotification) error {
	slog.Debug("acp: elicitation completion notice", "elicitation_id", string(p.ElicitationId))
	return nil
}

func (c *ClawBenchACPClient) forgetElicitation(id string) {
	c.mu.Lock()
	delete(c.pendingElicitations, id)
	c.mu.Unlock()
}

// elicitationCardRef identifies one ask card to close after the connection lock
// is released (the card registry writes a settlement and broadcasts, which must
// not happen under c.mu).
type elicitationCardRef struct {
	sessionID string
	cardID    string
}

// cancelElicitationsLocked collects every question of one ACP session, so a turn
// that ended without an answer does not leave the blocking request (and the
// stall-watchdog exemption) alive for the connection's lifetime.
//
// The cards are returned rather than closed here: cancelling writes the
// settlement and fans out a WS event, and doing that under c.mu risks stalling
// every other callback. Caller holds c.mu.
func (c *ClawBenchACPClient) cancelElicitationsLocked(acpSessionID string) []elicitationCardRef {
	var out []elicitationCardRef
	for id, pp := range c.pendingElicitations {
		if pp.ACPSessionID != acpSessionID {
			continue
		}
		delete(c.pendingElicitations, id)
		out = append(out, elicitationCardRef{sessionID: pp.SessionID, cardID: id})
	}
	return out
}

func elicitationAccept(content map[string]any) acp.CreateElicitationResponse {
	return acp.CreateElicitationResponse{
		Accept: &acp.CreateElicitationAccept{Action: "accept", Content: elicitationContent(content)},
	}
}

// elicitationContent turns the card's untyped answers into the typed map the
// protocol requires. Values the schema cannot express are dropped rather than
// sent as an empty value (a zero ElicitationContentValue fails to encode).
func elicitationContent(content map[string]any) map[string]acp.ElicitationContentValue {
	if len(content) == 0 {
		return nil
	}
	out := make(map[string]acp.ElicitationContentValue, len(content))
	for k, v := range content {
		switch t := v.(type) {
		case string:
			out[k] = acp.NewElicitationContentValueString(t)
		case []string:
			out[k] = acp.NewElicitationContentValueStringArray(t...)
		case bool:
			out[k] = acp.NewElicitationContentValueBoolean(t)
		case int:
			out[k] = acp.NewElicitationContentValueInteger(int64(t))
		case int64:
			out[k] = acp.NewElicitationContentValueInteger(t)
		case float64:
			out[k] = acp.NewElicitationContentValueNumber(t)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func elicitationDecline() acp.CreateElicitationResponse {
	return acp.CreateElicitationResponse{
		Decline: &acp.CreateElicitationDecline{Action: "decline"},
	}
}

// buildElicitationQuestions turns a form schema into card questions.
//
// Property order matters: the schema arrives as a JSON object (map), and the
// agent expects answers keyed by property name, so the card must keep a stable
// q0, q1, q2 … order rather than Go's randomized map order.
func buildElicitationQuestions(schema acp.ElicitationSchema) []elicitationQuestion {
	if len(schema.Properties) == 0 {
		return nil
	}

	keys := make([]string, 0, len(schema.Properties))
	for k := range schema.Properties {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return naturalLess(keys[i], keys[j]) })

	present := make(map[string]bool, len(keys))
	for _, k := range keys {
		present[k] = true
	}

	out := make([]elicitationQuestion, 0, len(keys))
	for _, key := range keys {
		prop, ok := elicitationPropertyMap(schema.Properties[key])
		if !ok {
			continue
		}
		if q, ok := elicitationQuestionFor(key, prop, present); ok {
			out = append(out, q)
		}
	}

	// A question with no options is a free-text field. The card has exactly one
	// note box, and it can only be attributed to the answer when that field is
	// the ONLY question (see submitElicitation). Keeping optionless questions in
	// a multi-question form would render a box the user cannot fill, and if that
	// were the only content the card could never produce an answer at all — the
	// submit would silently do nothing while the agent stayed blocked.
	if len(out) > 1 {
		withOptions := out[:0]
		for _, q := range out {
			if len(q.Options) > 0 {
				withOptions = append(withOptions, q)
			}
		}
		out = withOptions
	}
	return out
}

// elicitationPropertyMap re-encodes a typed property schema into the raw JSON
// object agents actually send. The card builder reads enum/oneOf/items from
// that shape; the typed union only models the fields the schema names, so the
// round trip is how the two stay in step without duplicating the parser.
func elicitationPropertyMap(p acp.ElicitationPropertySchema) (map[string]any, bool) {
	b, err := json.Marshal(p)
	if err != nil {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, false
	}
	return m, true
}

// elicitationQuestionFor builds the card question for one schema property.
// ok is false when the property should not appear as a card at all.
func elicitationQuestionFor(key string, raw any, present map[string]bool) (elicitationQuestion, bool) {
	// "<q>_custom" is the agent's "type your own answer" companion field for
	// question <q>. It is folded into that question instead of becoming a card
	// of its own (see customKeyFor).
	if base, isCustom := strings.CutSuffix(key, "_custom"); isCustom && present[base] {
		return elicitationQuestion{}, false
	}
	prop, isObj := raw.(map[string]any)
	if !isObj {
		return elicitationQuestion{}, false
	}
	q := elicitationQuestion{
		Key:      key,
		Header:   stringField(prop, "title"),
		Question: stringField(prop, "description"),
		CustomKey: func() string {
			if present[key+"_custom"] {
				return key + "_custom"
			}
			return ""
		}(),
	}
	switch typ := stringField(prop, "type"); typ {
	case "array":
		q.MultiSelect = true
		if items, isMap := prop["items"].(map[string]any); isMap {
			q.Options = elicitationOptions(items)
		}
	case "string":
		q.Options = elicitationOptions(prop)
	default:
		// number / integer / boolean: the card has no control for these.
		// Skipping leaves the field unanswered instead of mis-answering it.
		return elicitationQuestion{}, false
	}
	// A question with neither text nor options cannot be rendered (and an empty
	// card would show the "invalid format" notice).
	if q.Question == "" && q.Header == "" && len(q.Options) == 0 {
		return elicitationQuestion{}, false
	}
	return q, true
}

// elicitationOptions reads the enum carried by a property: `oneOf`/`anyOf`
// entries of {const,title,description} (OpenCode's shape) or a plain `enum`.
func elicitationOptions(prop map[string]any) []elicitationOption {
	var out []elicitationOption
	for _, field := range []string{"oneOf", "anyOf"} {
		entries, ok := prop[field].([]any)
		if !ok {
			continue
		}
		for _, e := range entries {
			obj, ok := e.(map[string]any)
			if !ok {
				continue
			}
			value := stringField(obj, "const")
			label := stringField(obj, "title")
			if label == "" {
				label = value
			}
			if value == "" && label == "" {
				continue
			}
			if value == "" {
				value = label
			}
			out = append(out, elicitationOption{
				Label:       label,
				Value:       value,
				Description: stringField(obj, "description"),
			})
		}
	}
	if len(out) > 0 {
		return out
	}
	if enum, ok := prop["enum"].([]any); ok {
		for _, e := range enum {
			s, ok := e.(string)
			if !ok {
				continue
			}
			out = append(out, elicitationOption{Label: s, Value: s})
		}
	}
	return out
}

func stringField(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

// naturalLess orders q0, q1, q2, … q10 the way a human reads them. A plain
// string compare would put q10 between q1 and q2.
func naturalLess(a, b string) bool {
	ai, aRest, aNum := splitTrailingNumber(a)
	bi, bRest, bNum := splitTrailingNumber(b)
	if aRest != bRest {
		return aRest < bRest
	}
	if aNum && bNum && ai != bi {
		return ai < bi
	}
	return a < b
}

func splitTrailingNumber(s string) (int, string, bool) {
	i := len(s)
	for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
		i--
	}
	if i == len(s) {
		return 0, s, false
	}
	n, err := strconv.Atoi(s[i:])
	if err != nil {
		return 0, s, false
	}
	return n, s[:i], true
}
