// Package cardreq is the process-wide registry of answerable cards that are
// blocked on a user answer (channel "waiter"): a tool confirmation, an ACP
// permission request, a blocking ACP form elicitation.
//
// The registry owns the pending state and the first-write-wins claim: Open
// registers a card with an outcome channel (and an optional deadline), Settle
// answers it once, and a timer or the owning turn's end closes it as expired /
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
	// SessionID is the timeline session the card belongs to — the one the user
	// is looking at (a workflow node's card lands on the run session, a group
	// member's on the group). Resolved through TimelineSession at Open time.
	SessionID string
	// SourceSessionID is the session the producer passed to Open before that
	// mapping (a workflow node row, a group member row). The registry keys and
	// every lookup use SessionID; this is only for callers that must know which
	// hidden row opened the card (the notification emitter names the workflow
	// node so a click lands on that node's view).
	SourceSessionID string
	CardID          string
	Tag             string
	Title           string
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
	// is answered, its owning turn ends, or its caller gives up).
	ExpiresAt time.Time
	// OwnerSessionID is the session whose running turn owns this card; empty
	// means SessionID. They differ when the card is shown on a TIMELINE that is
	// not where the turn is registered: a workflow node's turn runs on its
	// hidden node session, while the card belongs to the run session the user
	// is looking at. Without this the owner lookup (CurrentTurnOwner) asks the
	// run session, finds no turn, and the card is never closed when the node
	// turn ends.
	OwnerSessionID string
	// NoOwner opens the card outside every turn, even when one is running: the
	// producer knows the request belongs to work that outlives it (a background
	// subagent asking while the user's next turn streams).
	NoOwner bool
}

type entry struct {
	card  PendingCard
	out   chan Outcome
	timer *time.Timer
	// seq is the registration order, handed out under the registry lock. The
	// card id cannot serve as an order (it is random hex or a tool call id),
	// and the UI shows the oldest waiting card first.
	seq uint64
	// owner identifies the turn that opened this card, resolved at Open time by
	// the injected lookup (see SetOwnerLookup). A card opened while no turn is
	// running has no owner and is never closed by a turn's cleanup — a
	// permission request that arrives AFTER its turn ended belongs to a
	// background task the agent is still running, so the user must still be
	// able to answer it.
	owner string
	// claimed marks a card whose outcome has been decided and whose event
	// handlers are still running (they persist the settlement row). The entry
	// stays in the table until they finish so a concurrent answer is told the
	// card already ended (ClosedState → 409) instead of "no such card" (404):
	// removing the entry first left a window where Pending() was already false
	// while card_settlements had no row yet.
	claimed     bool
	closedState string
}

// ownerLookupMu guards ownerLookup. It is a package-level hook rather than a
// Registry field because every producer opens on Default(), and the lookup is
// installed once at startup by the service layer (this package must not import
// internal/service — the dependency runs the other way).
var (
	ownerLookupMu sync.RWMutex
	ownerLookup   func(sessionID string) string

	timelineMu      sync.RWMutex
	timelineResolve func(sessionID string) string
)

// SetTimelineSessionResolver installs the mapping from a hidden
// connection-binding row (a group member, a workflow NODE row) to the timeline
// session the user actually looks at. Installed once at startup by the service
// layer; nil means identity (tests, single chats).
//
// Every card a turn opens is shown in the session the user sees, so producers
// resolve the card's session through TimelineSession before registering it:
// a card left on a hidden row is invisible in the conversation the user is
// watching and unanswerable (the dialog only pops in the session that opened
// it), and the card_pending notification would deep-link to a session the
// session list does not even show.
func SetTimelineSessionResolver(fn func(sessionID string) string) {
	timelineMu.Lock()
	timelineResolve = fn
	timelineMu.Unlock()
}

// TimelineSession maps sessionID to the user-visible timeline session (the
// identity when no resolver is installed).
func TimelineSession(sessionID string) string {
	timelineMu.RLock()
	fn := timelineResolve
	timelineMu.RUnlock()
	if fn == nil {
		return sessionID
	}
	if mapped := fn(sessionID); mapped != "" {
		return mapped
	}
	return sessionID
}

// SetOwnerLookup installs the query that tells the registry which turn (if any)
// is running on a session right now: the returned string is an opaque owner
// token, compared only for equality by CancelByOwner. Returning "" means "no
// turn owns a card opened now". Passing nil clears the hook (tests).
func SetOwnerLookup(fn func(sessionID string) string) {
	ownerLookupMu.Lock()
	ownerLookup = fn
	ownerLookupMu.Unlock()
}

// resolveOwner reads the injected hook under its own lock, so a test can swap
// it without racing a concurrent Open. A missing hook means "nobody owns it".
func resolveOwner(sessionID string) string {
	ownerLookupMu.RLock()
	fn := ownerLookup
	ownerLookupMu.RUnlock()
	if fn == nil {
		return ""
	}
	return fn(sessionID)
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
	// The card is shown on the timeline session the user actually sees: a
	// producer may pass a hidden connection-binding row (a workflow node row,
	// a group member row) and must not leak it into the registry, because the
	// dialog only pops in the session it was opened in and the card_pending
	// notification deep-links to it. An ACP permission card already passes the
	// mapped session and carries the connection's own row on OwnerSessionID;
	// that row is the source, and the mapping of an already-mapped session is
	// the identity.
	sourceSession := req.OwnerSessionID
	if sourceSession == "" {
		sourceSession = req.SessionID
	}
	timelineSession := TimelineSession(req.SessionID)
	k := key(timelineSession, cardID)
	e := &entry{
		card: PendingCard{
			SessionID:       timelineSession,
			SourceSessionID: sourceSession,
			CardID:          cardID,
			Tag:             req.Tag,
			Title:           req.Title,
			Detail:          req.Detail,
			Data:            req.Data,
			Channel:         req.Channel,
			ExpiresAt:       req.ExpiresAt,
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
	// Resolved under the registry lock together with the insert, so the owner
	// is the turn that was running when the card was actually registered —
	// not one that started or ended around the call.
	ownerSession := req.OwnerSessionID
	if ownerSession == "" {
		ownerSession = req.SessionID
	}
	if !req.NoOwner {
		e.owner = resolveOwner(ownerSession)
	}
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
	fns := make([]func(PendingCard), 0, len(r.onOpen))
	fns = append(fns, r.onOpen...)
	r.mu.Unlock()

	for _, fn := range fns {
		fn(card)
	}
	return cardID, e.out, nil
}

// settleKey claims the pending card and fires the transition. It reports
// whether this call claimed the card (first write wins).
//
// The entry is claimed under the lock but removed only AFTER the event
// handlers return. Those handlers persist the settlement row
// (card_settlements) and broadcast card_update; a concurrent answer arriving
// in between has to be told the card already ended (409, via ClosedState) —
// deleting first made it fall through to "card not found" (404), because
// Pending() was already false and the row was not committed yet.
func (r *Registry) settleKey(k, state string, answers []model.CardAnswer) bool {
	r.mu.Lock()
	e, ok := r.entries[k]
	if !ok || e.claimed {
		r.mu.Unlock()
		return false
	}
	e.claimed = true
	e.closedState = state
	if e.timer != nil {
		e.timer.Stop()
	}
	fns := make([]func(Event), 0, len(r.onEvent))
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

	r.mu.Lock()
	if r.entries[k] == e {
		delete(r.entries, k)
	}
	r.mu.Unlock()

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
	if !r.settleKey(key(TimelineSession(sessionID), cardID), StateSettled, answers) {
		return ErrUnknownCard
	}
	return nil
}

// Cancel closes one pending card as cancelled (the turn that owned it ended, or
// the caller gave up). It reports whether this call claimed the card.
func (r *Registry) Cancel(sessionID, cardID string) bool {
	return r.settleKey(key(TimelineSession(sessionID), cardID), StateCancelled, nil)
}

// CancelByOwner closes every pending card opened by the given turn owner
// (that turn just ended) and returns how many were closed.
//
// Cleanup is by ownership, not by session: a group chat runs several members'
// turns in parallel on one timeline session, so killing "every card of the
// session registered after my start" also killed a sibling's card (its requester
// still alive, waiting for the user). Only the turn that opened a card closes
// it.
//
// An empty owner means "no turn was running when this card was registered" and
// does NOTHING: a permission request that arrives after its turn ended belongs
// to a background task the agent is still running (see internal/service
// run_turn.go cancelTurnCards), and the user must still be able to answer it.
// Those cards end the ordinary ways: answered, expired, or cancelled when the
// connection (and with it the waiting caller) goes away.
func (r *Registry) CancelByOwner(owner string) int {
	if owner == "" {
		return 0
	}
	r.mu.Lock()
	keys := make([]string, 0)
	for k, e := range r.entries {
		if e.owner == owner {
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
	e, ok := r.entries[key(TimelineSession(sessionID), cardID)]
	if !ok || e.claimed {
		return PendingCard{}, false
	}
	return e.card, true
}

// ClosedState reports the terminal state of a card that Settle / Cancel /
// expiry has just claimed: its event handlers are still running, so Pending()
// is already false while the settlement row may not be committed yet.
//
// A caller that classifies "not pending" as "never existed" (404) must ask
// this first: an answer that loses the race against the card's own close is a
// conflict (409), not a missing card. Once the handlers finish the entry is
// removed and the row in card_settlements is the record.
func (r *Registry) ClosedState(sessionID, cardID string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[key(TimelineSession(sessionID), cardID)]
	if !ok || !e.claimed {
		return "", false
	}
	return e.closedState, true
}

// PendingBySession lists a session's pending cards, oldest waiting first.
//
// The order is registration order, not card id. The id is a random hex string
// ("card-req-…") or a tool call id ("perm_…"), so sorting by it is effectively
// a random order — and the chat panel's dialog overlay shows cards[0] as "the
// card waiting now", which made the shown card jump around and could hide the
// one that had been waiting longest.
func (r *Registry) PendingBySession(sessionID string) []PendingCard {
	sessionID = TimelineSession(sessionID)
	r.mu.Lock()
	defer r.mu.Unlock()
	entries := make([]*entry, 0)
	for _, e := range r.entries {
		if e.card.SessionID == sessionID && !e.claimed {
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

// PendingSessionIDs returns the set of sessions with a pending card (the
// session list's pending marker reads this).
func (r *Registry) PendingSessionIDs() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]bool, len(r.entries))
	for _, e := range r.entries {
		if !e.claimed {
			out[e.card.SessionID] = true
		}
	}
	return out
}

// Count reports how many cards are pending (diagnostics and tests). A card
// whose close is being delivered is no longer pending.
func (r *Registry) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, e := range r.entries {
		if !e.claimed {
			n++
		}
	}
	return n
}

// ExpireForTest closes a pending card as expired, the way its own timer does.
// Test-only: the real backstop (2 minutes for a confirmation, 30 for a form
// question) is not something a test can wait for.
func (r *Registry) ExpireForTest(sessionID, cardID string) bool {
	return r.settleKey(key(TimelineSession(sessionID), cardID), StateExpired, nil)
}

// SetEventHandlersForTest replaces the state-transition handlers and returns a
// restore function. Test-only: the settlement store installs its handler at
// package init, so a test that needs to hold a card in the "claimed but not
// yet persisted" window has to run before it.
func (r *Registry) SetEventHandlersForTest(fns []func(Event)) func() {
	r.mu.Lock()
	prev := r.onEvent
	r.onEvent = append([]func(Event){}, fns...)
	r.mu.Unlock()
	return func() {
		r.mu.Lock()
		r.onEvent = prev
		r.mu.Unlock()
	}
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
