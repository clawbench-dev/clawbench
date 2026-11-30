package llm

import (
	"context"
	"errors"
	"math/rand"
	"net/http"
	"strconv"
	"time"
)

// Retry policy defaults. A provider that is rate-limiting or briefly down is
// the common case behind a failed turn; the retry decorator turns it into a
// slow answer instead of an error the user has to re-send.
const (
	defaultAttempts  = 3
	defaultBaseDelay = 300 * time.Millisecond
	maxBackoff       = 4 * time.Second
	maxRetryAfter    = 30 * time.Second
	jitterFraction   = 0.2
)

// retryClient retries a Stream call that failed BEFORE any content reached the
// caller.
//
// The "before any content" rule is the whole point: once a text, reasoning,
// tool-call or usage event has been forwarded, re-running the request would
// stream the same answer a second time. Only a failure with nothing sent is
// safe to retry.
type retryClient struct {
	inner    Client
	attempts int
	base     time.Duration
	// sleep waits for d or until ctx is cancelled. Tests replace it to observe
	// the backoff without actually waiting; nil means the real timer.
	sleep func(ctx context.Context, d time.Duration) error
}

func newRetryClient(inner Client, cfg Config) *retryClient {
	attempts := cfg.RetryAttempts
	if attempts == 0 {
		attempts = defaultAttempts
	}
	if attempts < 1 {
		attempts = 1
	}
	base := cfg.RetryBaseDelay
	if base <= 0 {
		base = defaultBaseDelay
	}
	return &retryClient{inner: inner, attempts: attempts, base: base}
}

func (c *retryClient) Model() string        { return c.inner.Model() }
func (c *retryClient) SupportsVision() bool { return c.inner.SupportsVision() }

// Stream starts one call, retrying while nothing has been forwarded yet.
func (c *retryClient) Stream(ctx context.Context, req Request) (<-chan Event, error) {
	for attempt := 1; ; attempt++ {
		ch, err := c.inner.Stream(ctx, req)
		last := attempt >= c.attempts
		if err != nil {
			if last || !isRetryableErr(err) {
				return nil, err
			}
			if waitErr := c.backoff(ctx, attempt, err); waitErr != nil {
				return nil, waitErr
			}
			continue
		}

		out := make(chan Event, 64)
		// Waiting for the first event must stay cancellable: this read used to
		// be the caller's select in runModelRound, and a provider that accepts
		// the request but never streams would otherwise wedge a cancelled turn
		// here forever.
		var (
			first Event
			ok    bool
		)
		select {
		case <-ctx.Done():
			go drain(ch)
			return nil, ctx.Err()
		case first, ok = <-ch:
		}
		if !last && (!ok || (first.Kind == KindError && isRetryableErr(first.Err))) {
			if ok {
				drain(ch)
			}
			if waitErr := c.backoff(ctx, attempt, first.Err); waitErr != nil {
				// A cancelled turn must end as a cancellation, not as the
				// transient error that happened to come before it.
				return nil, waitErr
			}
			continue
		}
		// Forward whatever we read, including the last attempt's failure, so
		// the caller sees the provider's own error rather than a synthesized
		// one. A stream that closed empty without a terminal event is the
		// producer's bug; give the caller a terminal so it cannot hang.
		go c.forward(ctx, ch, first, ok, out, !ok)
		return out, nil
	}
}

// forward relays the remaining events, re-sending the first one already read.
// A channel that closed before any event still counts as an attempt, per the
// Client contract, so forward reports it as an error.
func (c *retryClient) forward(ctx context.Context, in <-chan Event, first Event, ok bool, out chan<- Event, empty bool) {
	defer close(out)
	if empty {
		select {
		case out <- Event{Kind: KindError, Err: errEmptyStream}:
		case <-ctx.Done():
		}
		return
	}
	if ok && !emit(ctx, out, first) {
		// The caller gave up; keep draining so the producer can finish.
		drain(in)
		return
	}
	for ev := range in {
		if !emit(ctx, out, ev) {
			drain(in)
			return
		}
	}
}

// drain consumes a stream we decided to abandon so its producer does not block
// forever on a full channel.
func drain(ch <-chan Event) {
	for range ch {
	}
}

// backoff waits before the next attempt and returns the reason to stop
// without retrying (a cancelled ctx), or nil to go ahead.
func (c *retryClient) backoff(ctx context.Context, attempt int, cause error) error {
	d := c.base << (attempt - 1)
	if d > maxBackoff || d <= 0 {
		d = maxBackoff
	}
	if d < maxRetryAfter {
		if wait := retryAfter(cause); wait > d {
			d = min(wait, maxRetryAfter)
		}
	}
	// Jitter is added on top so a burst of clients does not retry in lockstep.
	//nolint:gosec // G404: jitter only spreads retries out; it is not a secret.
	if j := time.Duration(rand.Int63n(int64(float64(d)*jitterFraction) + 1)); j > 0 {
		d += j
	}
	sleep := c.sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	if err := sleep(ctx, d); err != nil {
		return ctx.Err()
	}
	return nil
}

// errEmptyStream is reported when a Client's channel closes before any event;
// the Client contract promises exactly one terminal event.
var errEmptyStream = errors.New("llm: stream closed without events")

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func retryAfter(err error) time.Duration {
	var he *HTTPError
	if errors.As(err, &he) {
		return he.RetryAfter
	}
	return 0
}

// isRetryableErr reports whether the error is a transient HTTP status. Only a
// typed *HTTPError qualifies: auth failures, bad requests and connection
// errors are the caller's problem, not a hiccup.
func isRetryableErr(err error) bool {
	var he *HTTPError
	return errors.As(err, &he) && he.Retryable()
}

// retryAfterFromHeader parses an integer-seconds Retry-After. The HTTP-date
// form is ignored: no endpoint this client targets sends it, and a wrong
// parse would silently stretch the wait.
func retryAfterFromHeader(h http.Header) time.Duration {
	v := h.Get("Retry-After")
	if v == "" {
		return 0
	}
	secs, err := strconv.Atoi(v)
	if err != nil || secs <= 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}
