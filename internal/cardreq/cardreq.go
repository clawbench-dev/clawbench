// Package cardreq is the process-wide registry of answerable cards that are
// blocked on a user answer (channel "waiter"): a tool confirmation, an ACP
// permission request, a blocking ACP form elicitation.
//
// The registry owns the pending state and the first-write-wins claim: Open
// registers a card with an outcome channel (and an optional deadline), Settle
// answers it once, and a timer or a session cancellation closes it as expired /
// cancelled. Every state transition fires the registry's event handler (the
// service layer persists the settlement and broadcasts card_update) and sends
// exactly one Outcome to the waiting caller.
//
// It deliberately depends on model + ws only; the producers (confirm, the ACP
// client) and the HTTP handler all import it, never the other way round.
package cardreq

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"sync"
	"time"

	"clawbench/internal/model"
)

// Card states recorded in card_settlements.
const (
	StateSettled   = "settled"
	StateExpired   = "expired"
	StateCancelled = "cancelled"
)

var (
	// ErrUnknownCard means the card is not pending: it was already settled,
	// expired, cancelled, or never opened.
	ErrUnknownCard = errors.New("card is not pending")
	// ErrDuplicateCard means a pending card with this id already exists.
	ErrDuplicateCard = errors.New("a pending card with this id already exists")
	// ErrClosed means the registry is shutting down.
	ErrClosed = errors.New("card registry is closed")
)

// Event is one state transition of a pending card.
type Event struct {
	SessionID string
	CardID    string
	Tag       string
	Title     string
	Detail    string
	State     string // settled | expired | cancelled
	Answers   []model.CardAnswer
}

// Outcome is what a waiter receives exactly once.
type Outcome struct {
	State   string
	Answers []model.CardAnswer
}

// PendingCard is the read-only view of one registered card.
type PendingCard struct {
	SessionID string
	CardID    string
	Tag       string
	Title     string
	// Detail is the one-line description shown under Title (a confirm card's
	// "what exactly"), carried here so notifications do not have to dig it out
	// of Data.
	Detail    string
	Data      map[string]any
	Channel   string
	ExpiresAt time.Time
}

// OpenRequest describes the card to register.
type OpenRequest struct {
	SessionID string
	// CardID is the card block's id; empty mints one ("card-req-<hex>").
	CardID string
	Tag    string
	Title  string
	Detail string
	// Data is the card's validated payload (used by the handler to check the
	// answer batch against the declaration).
	Data    map[string]any
	Channel string
	// ExpiresAt is the deadline; zero means no timer (the card lives until it
	// is answered or its session is cancelled).
	ExpiresAt time.Time
}

type entry struct {
	card  PendingCard
	out   chan Outcome
	timer *time.Timer
	// seq is the registration order, handed out under the registry lock. The
	// card id cannot serve as an order (it is random hex or a tool call id),
	// and the UI shows the oldest waiting card first.
	seq uint64
}

// Registry tracks pending answerable cards.
type Registry struct {
	mu      sync.Mutex
	entries map[string]*entry
	now     func() time.Time
	onEvent []func(Event)
	onOpen  []func(PendingCard)
	// nextSeq is the number the next opened card receives. Monotonic, never
	// reused, and only ever read/written under mu.
	nextSeq uint64
	closed  bool
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry {
	return &Registry{
		entries: map[string]*entry{},
		now:     time.Now,
	}
}

var defaultRegistry = NewRegistry()

// Default returns the process-wide registry.
func Default() *Registry { return defaultRegistry }

// AddEventHandler installs one state-transition callback (the settlement store
// at init, the notification emitter at startup). Callbacks run in the order
// they were added, each outside the lock, so a slow one cannot block another.
func (r *Registry) AddEventHandler(fn func(Event)) {
	if fn == nil {
		return
	}
	r.mu.Lock()
	r.onEvent = append(r.onEvent, fn)
	r.mu.Unlock()
}

// AddOpenHandler installs a callback fired when a card starts waiting (the
// notification emitter: the session row's shield and the popover both need to
// know a card appeared). It runs after registration succeeds, so the card is
// already answerable when the callback fires.
func (r *Registry) AddOpenHandler(fn func(PendingCard)) {
	if fn == nil {
		return
	}
	r.mu.Lock()
	r.onOpen = append(r.onOpen, fn)
	r.mu.Unlock()
}

func key(sessionID, cardID string) string { return sessionID + "\x00" + cardID }

func newCardID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "card-req-" + hex.EncodeToString([]byte(time.Now().Format("150405.000000")))
	}
	return "card-req-" + hex.EncodeToString(buf)
}

// Open registers a pending card. The returned channel receives exactly one
// Outcome when the card is settled, expires, or is cancelled.
func (r *Registry) Open(req OpenRequest) (string, <-chan Outcome, error) {
	if req.SessionID == "" {
		return "", nil, errors.New("session id is required")
	}
	cardID := req.CardID
	if cardID == "" {
		cardID = newCardID()
	}
	k := key(req.SessionID, cardID)
	e := &entry{
		card: PendingCard{
			SessionID: req.SessionID,
			CardID:    cardID,
			Tag:       req.Tag,
			Title:     req.Title,
			Detail:    req.Detail,
			Data:      req.Data,
			Channel:   req.Channel,
			ExpiresAt: req.ExpiresAt,
		},
		out: make(chan Outcome, 1),
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return "", nil, ErrClosed
	}
	if _, exists := r.entries[k]; exists {
		r.mu.Unlock()
		return "", nil, ErrDuplicateCard
	}
	e.seq = r.nextSeq
	r.nextSeq++
	r.entries[k] = e
	if !req.ExpiresAt.IsZero() {
		delay := req.ExpiresAt.Sub(r.now())
		if delay < 0 {
			delay = 0
		}
		e.timer = time.AfterFunc(delay, func() {
			r.settleKey(k, StateExpired, nil)
		})
	}
	card := e.card
	var fns []func(PendingCard)
	fns = append(fns, r.onOpen...)
	r.mu.Unlock()

	for _, fn := range fns {
		fn(card)
	}
	return cardID, e.out, nil
}

// settleKey removes the pending card and fires the transition. It reports
// whether this call claimed the card (first write wins).
func (r *Registry) settleKey(k, state string, answers []model.CardAnswer) bool {
	r.mu.Lock()
	e, ok := r.entries[k]
	if !ok {
		r.mu.Unlock()
		return false
	}
	delete(r.entries, k)
	if e.timer != nil {
		e.timer.Stop()
	}
	var fns []func(Event)
	fns = append(fns, r.onEvent...)
	r.mu.Unlock()

	ev := Event{
		SessionID: e.card.SessionID,
		CardID:    e.card.CardID,
		Tag:       e.card.Tag,
		Title:     e.card.Title,
		Detail:    e.card.Detail,
		State:     state,
		Answers:   answers,
	}
	for _, fn := range fns {
		fn(ev)
	}
	select {
	case e.out <- Outcome{State: state, Answers: answers}:
	default:
	}
	return true
}

// Settle answers a pending card. Only the first call succeeds; a card that is
// no longer pending (settled, expired, cancelled, or never opened) returns
// ErrUnknownCard.
func (r *Registry) Settle(sessionID, cardID string, answers []model.CardAnswer) error {
	if !r.settleKey(key(sessionID, cardID), StateSettled, answers) {
		return ErrUnknownCard
	}
	return nil
}

// Cancel closes one pending card as cancelled (the turn that owned it ended, or
// the caller gave up). It reports whether this call claimed the card.
func (r *Registry) Cancel(sessionID, cardID string) bool {
	return r.settleKey(key(sessionID, cardID), StateCancelled, nil)
}

// CancelBySession cancels every pending card of a session (the turn ended or
// was cancelled). It returns how many cards were closed.
func (r *Registry) CancelBySession(sessionID string) int {
	return r.CancelBySessionSince(sessionID, 0)
}

// CancelBySessionSince cancels the session's pending cards that were registered
// at or after sequence number seq, returning how many were closed. seq 0 means
// "every card of this session", which is what CancelBySession asks for.
//
// The lower bound is what lets one piece of work clean up only after itself.
// Take the number with Seq() when the work starts and hand it back when the
// work ends: one group chat runs several members' turns in parallel on the SAME
// timeline session, and a card a sibling member opened before this turn began
// belongs to that sibling, not to us.
func (r *Registry) CancelBySessionSince(sessionID string, seq uint64) int {
	r.mu.Lock()
	keys := make([]string, 0)
	for k, e := range r.entries {
		if e.card.SessionID == sessionID && e.seq >= seq {
			keys = append(keys, k)
		}
	}
	r.mu.Unlock()
	n := 0
	for _, k := range keys {
		if r.settleKey(k, StateCancelled, nil) {
			n++
		}
	}
	return n
}

// Seq returns the registry's current sequence number: the value the next opened
// card will be given. Callers that own a bounded piece of work (one turn) read
// it when the work starts and pass it to CancelBySessionSince when the work
// ends, so the cleanup closes only the cards that work could have opened.
func (r *Registry) Seq() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.nextSeq
}

// Close cancels every pending card and refuses new opens (server shutdown).
func (r *Registry) Close() {
	r.mu.Lock()
	r.closed = true
	keys := make([]string, 0, len(r.entries))
	for k := range r.entries {
		keys = append(keys, k)
	}
	r.mu.Unlock()
	for _, k := range keys {
		r.settleKey(k, StateCancelled, nil)
	}
}

// Pending returns one pending card, if it is still open.
func (r *Registry) Pending(sessionID, cardID string) (PendingCard, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[key(sessionID, cardID)]
	if !ok {
		return PendingCard{}, false
	}
	return e.card, true
}

// PendingBySession lists a session's pending cards, oldest waiting first.
//
// The order is registration order, not card id. The id is a random hex string
// ("card-req-…") or a tool call id ("perm_…"), so sorting by it is effectively
// a random order — and the chat panel's dialog overlay shows cards[0] as "the
// card waiting now", which made the shown card jump around and could hide the
// one that had been waiting longest.
func (r *Registry) PendingBySession(sessionID string) []PendingCard {
	r.mu.Lock()
	defer r.mu.Unlock()
	entries := make([]*entry, 0)
	for _, e := range r.entries {
		if e.card.SessionID == sessionID {
			entries = append(entries, e)
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].seq < entries[j].seq })
	out := make([]PendingCard, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.card)
	}
	return out
}

// HasPending reports whether a session has any pending answerable card.
func (r *Registry) HasPending(sessionID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.entries {
		if e.card.SessionID == sessionID {
			return true
		}
	}
	return false
}

// PendingSessionIDs returns the set of sessions with a pending card (the
// session list's pending marker reads this).
func (r *Registry) PendingSessionIDs() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]bool, len(r.entries))
	for _, e := range r.entries {
		out[e.card.SessionID] = true
	}
	return out
}

// Count reports how many cards are pending (diagnostics and tests).
func (r *Registry) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}

// ExpireForTest closes a pending card as expired, the way its own timer does.
// Test-only: the real backstop (2 minutes for a confirmation, 30 for a form
// question) is not something a test can wait for.
func (r *Registry) ExpireForTest(sessionID, cardID string) bool {
	return r.settleKey(key(sessionID, cardID), StateExpired, nil)
}

// ResetForTest drops every pending entry without firing events. Test-only.
func (r *Registry) ResetForTest() {
	r.mu.Lock()
	for _, e := range r.entries {
		if e.timer != nil {
			e.timer.Stop()
		}
	}
	r.entries = map[string]*entry{}
	r.closed = false
	r.mu.Unlock()
}
