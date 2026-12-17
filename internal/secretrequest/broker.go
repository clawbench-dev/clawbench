// Package secretrequest coordinates the "ask the user for a missing credential"
// flow. The model calls secret_request; the request blocks while the UI shows a
// masked input card; the value goes straight into the credential vault and the
// model only learns whether the user saved it.
package secretrequest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"
	"time"

	"clawbench/internal/secretstore"
	"clawbench/internal/ws"
)

// Timeout is how long a request waits for the user. Kept under the MCP
// gateway's 2m30s callback timeout so a third-party CLI call does not time out
// at the transport before this expires.
const Timeout = 2 * time.Minute

// Event is the WebSocket payload that opens the credential input card.
// Field names are a frontend contract; keep them stable.
type Event struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Reason      string `json:"reason"`
	ExpiresAt   int64  `json:"expires_at"`
	// Expired marks a follow-up event that closes a card whose request is no
	// longer waiting (timeout, turn cancelled, shutdown). Reuses the same event
	// name so the frontend needs only one listener.
	Expired bool `json:"expired,omitempty"`
}

// Outcome is what happened to a secret request.
type Outcome int

const (
	OutcomeSaved Outcome = iota
	OutcomeDeclined
	OutcomeTimeout
	OutcomeUnavailable
)

var (
	// ErrNoClient means no UI is connected to ask.
	ErrNoClient = errors.New("no active client is available to ask the user")
	// ErrTimeout means the user did not answer in time.
	ErrTimeout = errors.New("timed out waiting for the user")
	// ErrUnknownID means the request does not exist, expired, or was answered.
	ErrUnknownID = errors.New("secret request does not exist or has expired")
	// ErrAlreadyExists means the credential name is already in the vault.
	ErrAlreadyExists = errors.New("credential already exists")
	// ErrShuttingDown means the server is exiting.
	ErrShuttingDown = errors.New("server is shutting down")
)

type pending struct {
	event   Event
	decided chan Outcome
	// done is guarded by Broker.mu: the request has already been settled (by
	// Respond, timeout, context cancel, or Close) and its outcome is in decided.
	done bool
}

// Broker tracks pending requests. One process-wide instance serves both the
// built-in agent tool and the built-in MCP server's tool.
type Broker struct {
	mu        sync.Mutex
	pending   map[string]*pending
	closing   bool
	now       func() time.Time
	publish   func(Event) bool
	hasClient func() bool
}

// NewBroker creates a broker wired to the real WebSocket manager.
func NewBroker() *Broker {
	return &Broker{
		pending: map[string]*pending{},
		now:     time.Now,
		hasClient: func() bool {
			mgr := ws.GetManager()
			return mgr != nil && mgr.HasConnectedClients()
		},
		publish: func(ev Event) bool {
			mgr := ws.GetManager()
			if mgr == nil {
				return false
			}
			mgr.BroadcastEvent(ws.ServerMessage{
				ID:    ws.GenerateEventID(),
				Type:  "event",
				Event: "secret_request",
				Data:  ev,
			})
			return true
		},
	}
}

// NewBrokerWithHooks builds a broker with injected online-check and event-sink
// functions. Production uses NewBroker; tests use this to answer requests
// without a WebSocket connection.
func NewBrokerWithHooks(hasClient func() bool, publish func(Event) bool) *Broker {
	b := NewBroker()
	if hasClient != nil {
		b.hasClient = hasClient
	}
	if publish != nil {
		b.publish = publish
	}
	return b
}

var defaultBroker = NewBroker()

// Default returns the process-wide broker.
func Default() *Broker { return defaultBroker }

// SetDefaultForTest replaces the process-wide broker and returns a restore
// function. Test-only.
func SetDefaultForTest(b *Broker) func() {
	orig := defaultBroker
	defaultBroker = b
	return func() { defaultBroker = orig }
}

// Request asks the user for a credential. It blocks until the user saves or
// cancels, the timeout elapses, the context is cancelled, or the broker closes.
func (b *Broker) Request(ctx context.Context, name, description, reason string) (Outcome, error) {
	if err := secretstore.ValidateName(name); err != nil {
		return OutcomeDeclined, err
	}
	if _, err := secretstore.GetMeta(name); err == nil {
		return OutcomeDeclined, ErrAlreadyExists
	} else if !errors.Is(err, secretstore.ErrNotFound) {
		return OutcomeDeclined, err
	}

	if !b.hasClient() {
		return OutcomeUnavailable, ErrNoClient
	}
	expiresAt := b.now().Add(Timeout)
	p := &pending{
		event: Event{
			ID:          newID(),
			Name:        name,
			Description: description,
			Reason:      reason,
			ExpiresAt:   expiresAt.UnixMilli(),
		},
		decided: make(chan Outcome, 1),
	}

	b.mu.Lock()
	if b.closing {
		b.mu.Unlock()
		return OutcomeUnavailable, ErrShuttingDown
	}
	b.pending[p.event.ID] = p
	b.mu.Unlock()

	if !b.publish(p.event) {
		b.take(p.event.ID)
		return OutcomeUnavailable, ErrNoClient
	}
	slog.Info("secret request: waiting for user", "id", p.event.ID, "name", name)

	timer := time.NewTimer(time.Until(expiresAt))
	defer timer.Stop()

	select {
	case outcome := <-p.decided:
		return outcome, nil
	case <-timer.C:
		return b.settleExpired(p, OutcomeTimeout, ErrTimeout)
	case <-ctx.Done():
		return b.settleExpired(p, OutcomeDeclined, ctx.Err())
	}
}

// settleExpired claims the timeout/cancel outcome unless Respond already
// settled the request while we were waiting for the lock. In that case the
// user's answer wins: a credential that was actually saved must not be
// reported as timed out.
func (b *Broker) settleExpired(p *pending, fallback Outcome, fallbackErr error) (Outcome, error) {
	b.mu.Lock()
	if p.done {
		outcome := <-p.decided
		b.mu.Unlock()
		return outcome, nil
	}
	p.done = true
	delete(b.pending, p.event.ID)
	b.mu.Unlock()
	b.publishClosed(p.event.ID)
	return fallback, fallbackErr
}

// Respond answers a pending request from the UI. On save the value is written
// directly to the vault; it never travels back to the model. If validation or
// storage fails the pending request stays open so the user can correct it.
func (b *Broker) Respond(id string, save bool, value string) error {
	// Hold the broker lock across validation/storage and settling so a timeout
	// or shutdown cannot race in between: either the value is stored and the
	// waiter receives OutcomeSaved, or nothing is stored and the request is
	// already gone.
	b.mu.Lock()
	defer b.mu.Unlock()
	p, ok := b.pending[id]
	if !ok || p.done {
		return ErrUnknownID
	}
	if save {
		if err := secretstore.Create(p.event.Name, p.event.Description, value); err != nil {
			return err
		}
	}
	p.done = true
	delete(b.pending, id)
	if save {
		p.decided <- OutcomeSaved
	} else {
		p.decided <- OutcomeDeclined
	}
	return nil
}

func (b *Broker) take(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.pending, id)
}

// Pending reports the number of requests waiting for an answer.
func (b *Broker) Pending() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pending)
}

// Close unblocks every waiter with a declined outcome (server shutdown).
func (b *Broker) Close() {
	b.mu.Lock()
	b.closing = true
	ids := make([]string, 0, len(b.pending))
	for id, p := range b.pending {
		if p.done {
			continue
		}
		p.done = true
		p.decided <- OutcomeDeclined
		delete(b.pending, id)
		ids = append(ids, id)
	}
	b.mu.Unlock()
	for _, id := range ids {
		b.publishClosed(id)
	}
}

func (b *Broker) publishClosed(id string) {
	b.publish(Event{ID: id, Expired: true})
}

func newID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "sreq_" + hex.EncodeToString([]byte(time.Now().Format("150405.000000")))
	}
	return "sreq_" + hex.EncodeToString(buf)
}
