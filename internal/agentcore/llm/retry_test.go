package llm

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

// fakeClient is a Client whose Stream behavior is scripted per attempt. Each
// call to Stream pops the next scripted reply; the last one repeats.
type fakeClient struct {
	// replies is consumed in order: attempt 1 gets replies[0], and so on.
	replies []fakeReply
	calls   int
}

type fakeReply struct {
	// err is returned directly from Stream when set.
	err error
	// events are sent on the channel, then it closes.
	events []Event
}

func (f *fakeClient) Stream(ctx context.Context, _ Request) (<-chan Event, error) {
	f.calls++
	r := f.replies[min(f.calls, len(f.replies))-1]
	if r.err != nil {
		return nil, r.err
	}
	ch := make(chan Event, len(r.events))
	for _, ev := range r.events {
		ch <- ev
	}
	close(ch)
	return ch, nil
}

func (f *fakeClient) Model() string        { return "fake" }
func (f *fakeClient) SupportsVision() bool { return false }

func collect(t *testing.T, ch <-chan Event) []Event {
	t.Helper()
	var got []Event
	for ev := range ch {
		got = append(got, ev)
	}
	return got
}

func okReply(text string) fakeReply {
	return fakeReply{events: []Event{{Kind: KindText, Text: text}, {Kind: KindDone}}}
}

func errReply(err error) fakeReply {
	return fakeReply{err: err}
}

func newTestRetry(inner Client, attempts int) *retryClient {
	c := newRetryClient(inner, Config{RetryAttempts: attempts, RetryBaseDelay: time.Millisecond})
	// Backoff is irrelevant to correctness here; skip the real waits.
	c.sleep = func(context.Context, time.Duration) error { return nil }
	return c
}

func TestRetry_RecoversBeforeAnyContent(t *testing.T) {
	inner := &fakeClient{replies: []fakeReply{
		errReply(&HTTPError{Status: 429}),
		errReply(&HTTPError{Status: 503}),
		okReply("hello"),
	}}
	c := newTestRetry(inner, 3)

	ch, err := c.Stream(context.Background(), Request{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := collect(t, ch)
	if inner.calls != 3 {
		t.Fatalf("Stream calls = %d, want 3", inner.calls)
	}
	var texts int
	for _, ev := range got {
		if ev.Kind == KindText {
			texts++
			if ev.Text != "hello" {
				t.Fatalf("text = %q", ev.Text)
			}
		}
	}
	if texts != 1 {
		t.Fatalf("caller saw %d text events, want exactly 1 (no duplicated content)", texts)
	}
}

func TestRetry_RetryableFirstEventError(t *testing.T) {
	inner := &fakeClient{replies: []fakeReply{
		{events: []Event{{Kind: KindError, Err: &HTTPError{Status: 500}}}},
		okReply("fine"),
	}}
	c := newTestRetry(inner, 3)
	ch, err := c.Stream(context.Background(), Request{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := collect(t, ch)
	if inner.calls != 2 {
		t.Fatalf("Stream calls = %d, want 2", inner.calls)
	}
	if len(got) == 0 || got[len(got)-1].Kind != KindDone {
		t.Fatalf("expected a done terminal, got %+v", got)
	}
}

func TestRetry_NoRetryOnAuthError(t *testing.T) {
	inner := &fakeClient{replies: []fakeReply{
		errReply(&HTTPError{Status: 401}),
		okReply("should never run"),
	}}
	c := newTestRetry(inner, 3)
	_, err := c.Stream(context.Background(), Request{})
	if err == nil {
		t.Fatal("expected the 401 to surface")
	}
	if inner.calls != 1 {
		t.Fatalf("Stream calls = %d, want 1", inner.calls)
	}
}

func TestRetry_NoRetryAfterContentStarted(t *testing.T) {
	boom := &HTTPError{Status: 503}
	inner := &fakeClient{replies: []fakeReply{
		{events: []Event{{Kind: KindText, Text: "partial"}, {Kind: KindError, Err: boom}}},
		okReply("second reply"),
	}}
	c := newTestRetry(inner, 3)
	ch, err := c.Stream(context.Background(), Request{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := collect(t, ch)
	if inner.calls != 1 {
		t.Fatalf("Stream calls = %d, want 1 (content already sent)", inner.calls)
	}
	if len(got) != 2 || got[0].Text != "partial" {
		t.Fatalf("events = %+v", got)
	}
	if got[1].Kind != KindError || !errors.Is(got[1].Err, boom) {
		t.Fatalf("expected the original error to pass through, got %+v", got[1])
	}
}

func TestRetry_CtxCancelledDuringBackoff(t *testing.T) {
	inner := &fakeClient{replies: []fakeReply{
		errReply(&HTTPError{Status: 429}),
		okReply("unreachable"),
	}}
	c := newRetryClient(inner, Config{RetryAttempts: 3, RetryBaseDelay: 5 * time.Second})
	// Use the real timer: a 5s backoff would be the wait, so cancellation must
	// win immediately for the test to finish fast.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := c.Stream(ctx, Request{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if inner.calls != 1 {
		t.Fatalf("Stream calls = %d, want 1 (no new request after cancel)", inner.calls)
	}
}

func TestRetry_HonoursRetryAfter(t *testing.T) {
	inner := &fakeClient{replies: []fakeReply{
		errReply(&HTTPError{Status: 429, RetryAfter: 2 * time.Second}),
		okReply("done"),
	}}
	c := newTestRetry(inner, 3)
	var waits []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	ch, err := c.Stream(context.Background(), Request{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	collect(t, ch)
	if len(waits) != 1 {
		t.Fatalf("waits = %v, want exactly 1", waits)
	}
	// Retry-After wins over the 1ms base; jitter may add up to 20%.
	if waits[0] < 2*time.Second || waits[0] > 2400*time.Millisecond {
		t.Fatalf("wait = %v, want ~2s", waits[0])
	}
}

func TestRetry_ExhaustedReturnsLastError(t *testing.T) {
	first := &HTTPError{Status: 500, Body: "first"}
	last := &HTTPError{Status: 502, Body: "last"}
	inner := &fakeClient{replies: []fakeReply{errReply(first), errReply(first), errReply(last)}}
	c := newTestRetry(inner, 3)
	_, err := c.Stream(context.Background(), Request{})
	if !errors.Is(err, last) {
		t.Fatalf("err = %v, want the last error", err)
	}
	if inner.calls != 3 {
		t.Fatalf("Stream calls = %d, want 3", inner.calls)
	}
}

func TestRetry_DisabledWithOneAttempt(t *testing.T) {
	inner := &fakeClient{replies: []fakeReply{
		errReply(&HTTPError{Status: 503}),
		okReply("unreachable"),
	}}
	c := newTestRetry(inner, 1)
	if _, err := c.Stream(context.Background(), Request{}); err == nil {
		t.Fatal("expected error")
	}
	if inner.calls != 1 {
		t.Fatalf("Stream calls = %d, want 1", inner.calls)
	}
}

func TestRetryAfterFromHeader(t *testing.T) {
	got := retryAfterFromHeader(http.Header{"Retry-After": []string{"7"}})
	if got != 7*time.Second {
		t.Fatalf("got %v", got)
	}
	if d := retryAfterFromHeader(http.Header{"Retry-After": []string{"soon"}}); d != 0 {
		t.Fatalf("non-integer Retry-After should parse to 0, got %v", d)
	}
	if d := retryAfterFromHeader(http.Header{}); d != 0 {
		t.Fatalf("missing header should be 0, got %v", d)
	}
}

func TestNew_WrapsWithRetry(t *testing.T) {
	c, err := New(Config{Protocol: ProtocolOpenAI, BaseURL: "http://example.invalid"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rc, ok := c.(*retryClient)
	if !ok {
		t.Fatalf("New returned %T, want *retryClient", c)
	}
	if rc.attempts != defaultAttempts {
		t.Fatalf("attempts = %d, want %d", rc.attempts, defaultAttempts)
	}
}

// A negative attempt count is a configuration mistake; it must clamp to one
// attempt instead of looping forever (attempt >= attempts is never true).
func TestNewRetryClient_AttemptsFloor(t *testing.T) {
	rc := newRetryClient(&fakeClient{replies: []fakeReply{okReply("x")}}, Config{RetryAttempts: -5})
	if rc.attempts != 1 {
		t.Fatalf("attempts = %d, want 1", rc.attempts)
	}
}

// The decorator must forward the wrapped client's identity and vision flag —
// the backend reads them to pick models and to decide whether to send images.
func TestRetryClient_DelegatesIdentity(t *testing.T) {
	rc := newRetryClient(&fakeClient{replies: []fakeReply{okReply("x")}}, Config{})
	if rc.Model() != "fake" {
		t.Fatalf("Model() = %q, want the inner client's", rc.Model())
	}
	if rc.SupportsVision() {
		t.Fatal("SupportsVision() must mirror the inner client (false)")
	}
}

// A stream that closes before any event violates the Client contract; the
// caller must still get a terminal event instead of a silent empty channel.
func TestRetry_EmptyStreamIsReported(t *testing.T) {
	inner := &fakeClient{replies: []fakeReply{{}}}
	c := newTestRetry(inner, 1)
	ch, err := c.Stream(context.Background(), Request{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := collect(t, ch)
	if len(got) != 1 || got[0].Kind != KindError || !errors.Is(got[0].Err, errEmptyStream) {
		t.Fatalf("events = %+v, want a single errEmptyStream terminal", got)
	}
}

// silentClient accepts the request and never streams. That is the case the
// cancellable first read exists for: a cancelled turn must not wedge here.
type silentClient struct{}

func (silentClient) Stream(context.Context, Request) (<-chan Event, error) {
	return make(chan Event), nil
}
func (silentClient) Model() string        { return "silent" }
func (silentClient) SupportsVision() bool { return false }

func TestRetry_CtxCancelledBeforeFirstEvent(t *testing.T) {
	c := newTestRetry(silentClient{}, 3)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := c.Stream(ctx, Request{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestSleepCtx_ReturnsWhenTimerFires(t *testing.T) {
	if err := sleepCtx(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("sleepCtx = %v, want nil", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepCtx(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("sleepCtx on a cancelled ctx = %v, want context.Canceled", err)
	}
}

func TestRetryAfter_NonHTTPErrorHasNoDelay(t *testing.T) {
	if d := retryAfter(errors.New("plain")); d != 0 {
		t.Fatalf("retryAfter(plain error) = %v, want 0", d)
	}
}
