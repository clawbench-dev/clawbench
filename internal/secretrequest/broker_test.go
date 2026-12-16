package secretrequest

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/model"
	"clawbench/internal/secretstore"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func setup(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(dbschema.SecretsDDL)
	require.NoError(t, err)
	restore := store.SetDBForTest(db, db)
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() {
		model.DataDir = origDataDir
		restore()
		_ = db.Close()
	})
}

type eventLog struct {
	mu     sync.Mutex
	events []Event
}

func (l *eventLog) add(ev Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, ev)
}

func (l *eventLog) snapshot() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Event, len(l.events))
	copy(out, l.events)
	return out
}

func newTestBroker(online bool) (*Broker, *eventLog) {
	log := &eventLog{}
	b := NewBrokerWithHooks(
		func() bool { return online },
		func(ev Event) bool {
			log.add(ev)
			return true
		},
	)
	return b, log
}

func waitPendingEvent(t *testing.T, b *Broker, events *eventLog) Event {
	t.Helper()
	var ev Event
	require.Eventually(t, func() bool {
		b.mu.Lock()
		n := len(b.pending)
		b.mu.Unlock()
		snap := events.snapshot()
		if n == 0 || len(snap) == 0 {
			return false
		}
		ev = snap[0]
		return true
	}, time.Second, time.Millisecond)
	return ev
}

func TestRequestSaved(t *testing.T) {
	setup(t)
	b, events := newTestBroker(true)
	outCh := make(chan Outcome, 1)
	errCh := make(chan error, 1)
	go func() {
		out, err := b.Request(context.Background(), "API_KEY", "Call API", "Need it for the request")
		outCh <- out
		errCh <- err
	}()
	ev := waitPendingEvent(t, b, events)
	assert.Equal(t, "API_KEY", ev.Name)
	assert.Equal(t, "Call API", ev.Description)
	assert.Equal(t, "Need it for the request", ev.Reason)
	assert.Greater(t, ev.ExpiresAt, time.Now().UnixMilli())

	require.NoError(t, b.Respond(ev.ID, true, "sk-saved-value-123"))
	assert.Equal(t, OutcomeSaved, <-outCh)
	require.NoError(t, <-errCh)

	vals, err := secretstore.ResolveAll()
	require.NoError(t, err)
	assert.Equal(t, "sk-saved-value-123", vals["API_KEY"])
	meta, err := secretstore.GetMeta("API_KEY")
	require.NoError(t, err)
	assert.Equal(t, "Call API", meta.Description)
	assert.Zero(t, b.Pending())
}

func TestRequestDeclined(t *testing.T) {
	setup(t)
	b, events := newTestBroker(true)
	outCh := make(chan Outcome, 1)
	errCh := make(chan error, 1)
	go func() {
		out, err := b.Request(context.Background(), "API_KEY", "desc", "why")
		outCh <- out
		errCh <- err
	}()
	ev := waitPendingEvent(t, b, events)
	require.NoError(t, b.Respond(ev.ID, false, ""))
	assert.Equal(t, OutcomeDeclined, <-outCh)
	require.NoError(t, <-errCh)
	list, err := secretstore.List()
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestRespondInvalidValueKeepsPending(t *testing.T) {
	setup(t)
	b, events := newTestBroker(true)
	outCh := make(chan Outcome, 1)
	go func() {
		out, _ := b.Request(context.Background(), "API_KEY", "desc", "why")
		outCh <- out
	}()
	ev := waitPendingEvent(t, b, events)

	err := b.Respond(ev.ID, true, "")
	require.ErrorIs(t, err, secretstore.ErrInvalidValue)
	assert.Equal(t, 1, b.Pending(), "invalid input must keep the card open for a retry")

	require.NoError(t, b.Respond(ev.ID, true, "sk-valid-value-123"))
	assert.Equal(t, OutcomeSaved, <-outCh)
}

func TestRequestAlreadyExists(t *testing.T) {
	setup(t)
	require.NoError(t, secretstore.Create("API_KEY", "x", "value-123456"))
	b, events := newTestBroker(true)
	out, err := b.Request(context.Background(), "API_KEY", "desc", "why")
	require.ErrorIs(t, err, ErrAlreadyExists)
	assert.Equal(t, OutcomeDeclined, out)
	assert.Empty(t, events.snapshot())
}

func TestRequestInvalidName(t *testing.T) {
	setup(t)
	b, events := newTestBroker(true)
	_, err := b.Request(context.Background(), "bad-name", "desc", "why")
	require.ErrorIs(t, err, secretstore.ErrInvalidName)
	assert.Empty(t, events.snapshot())
}

func TestRequestOffline(t *testing.T) {
	setup(t)
	b, events := newTestBroker(false)
	out, err := b.Request(context.Background(), "API_KEY", "desc", "why")
	require.ErrorIs(t, err, ErrNoClient)
	assert.Equal(t, OutcomeUnavailable, out)
	assert.Empty(t, events.snapshot())
	assert.Zero(t, b.Pending())
}

func TestRequestTimeoutPublishesClosed(t *testing.T) {
	setup(t)
	b, events := newTestBroker(true)
	b.now = func() time.Time { return time.Now().Add(-Timeout) }
	out, err := b.Request(context.Background(), "API_KEY", "desc", "why")
	require.ErrorIs(t, err, ErrTimeout)
	assert.Equal(t, OutcomeTimeout, out)
	assert.Zero(t, b.Pending())
	snap := events.snapshot()
	require.NotEmpty(t, snap)
	last := snap[len(snap)-1]
	assert.True(t, last.Expired)
}

func TestRequestContextCancelledPublishesClosed(t *testing.T) {
	setup(t)
	b, events := newTestBroker(true)
	ctx, cancel := context.WithCancel(context.Background())
	outCh := make(chan Outcome, 1)
	errCh := make(chan error, 1)
	go func() {
		out, err := b.Request(ctx, "API_KEY", "desc", "why")
		outCh <- out
		errCh <- err
	}()
	ev := waitPendingEvent(t, b, events)
	cancel()
	assert.Equal(t, OutcomeDeclined, <-outCh)
	require.ErrorIs(t, <-errCh, context.Canceled)
	assert.Zero(t, b.Pending())
	snap := events.snapshot()
	require.Len(t, snap, 2)
	assert.True(t, snap[1].Expired)
	assert.Equal(t, ev.ID, snap[1].ID)
}

func TestRespondUnknownOrTwice(t *testing.T) {
	setup(t)
	b, events := newTestBroker(true)
	require.ErrorIs(t, b.Respond("nope", true, "v"), ErrUnknownID)

	outCh := make(chan Outcome, 1)
	go func() {
		out, _ := b.Request(context.Background(), "API_KEY", "desc", "why")
		outCh <- out
	}()
	ev := waitPendingEvent(t, b, events)
	require.NoError(t, b.Respond(ev.ID, true, "value-123456"))
	assert.Equal(t, OutcomeSaved, <-outCh)
	assert.ErrorIs(t, b.Respond(ev.ID, true, "value-654321"), ErrUnknownID)
}

func TestCloseUnblocksWaiter(t *testing.T) {
	setup(t)
	b, events := newTestBroker(true)
	outCh := make(chan Outcome, 1)
	go func() {
		out, _ := b.Request(context.Background(), "API_KEY", "desc", "why")
		outCh <- out
	}()
	_ = waitPendingEvent(t, b, events)
	b.Close()
	assert.Equal(t, OutcomeDeclined, <-outCh)
	assert.Zero(t, b.Pending())
	// Close also tells the UI to close the card, and a late save is rejected.
	snap := events.snapshot()
	require.Len(t, snap, 2)
	assert.True(t, snap[1].Expired)
	require.ErrorIs(t, b.Respond(snap[0].ID, true, "late-secret-123456"), ErrUnknownID)
	list, err := secretstore.List()
	require.NoError(t, err)
	assert.Empty(t, list)
	_, err = b.Request(context.Background(), "OTHER_KEY", "desc", "why")
	require.ErrorIs(t, err, ErrShuttingDown)
	assert.False(t, errors.Is(err, ErrNoClient))
}

func TestSettleExpiredAfterRespondWins(t *testing.T) {
	b, _ := newTestBroker(true)
	p := &pending{event: Event{ID: "x"}, decided: make(chan Outcome, 1)}
	p.decided <- OutcomeSaved
	p.done = true
	out, err := b.settleExpired(p, OutcomeTimeout, ErrTimeout)
	require.NoError(t, err)
	assert.Equal(t, OutcomeSaved, out)
}

func TestRequestPublishFailure(t *testing.T) {
	setup(t)
	b := NewBrokerWithHooks(func() bool { return true }, func(Event) bool { return false })
	out, err := b.Request(context.Background(), "API_KEY", "desc", "why")
	require.ErrorIs(t, err, ErrNoClient)
	assert.Equal(t, OutcomeUnavailable, out)
	assert.Zero(t, b.Pending())
}
