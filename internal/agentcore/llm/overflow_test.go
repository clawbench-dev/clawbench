package llm

import (
	"errors"
	"fmt"
	"testing"
)

// TestIsContextOverflow_RecognizesEveryProviderWording pins the table's whole
// point: providers do not agree on how to say "the prompt does not fit", and a
// table written from one vendor's message stops working the moment the user
// switches model.
//
// Each case is a real wording from a provider this project talks to (the list
// is pi's, which was built by hitting them).
func TestIsContextOverflow_RecognizesEveryProviderWording(t *testing.T) {
	texts := []string{
		// Anthropic / Claude
		"endpoint returned status 400: prompt is too long: 1049910 tokens > 1048576 maximum",
		// OpenAI
		"maximum context length is 128000 tokens",
		"this model's maximum context length is 4097 tokens",
		"Request exceeds the context window",
		// Google / Gemini
		"input token count (1200000) exceeds the maximum",
		// gateways and proxies
		"please reduce the length of the messages",
		"too many tokens",
		"token limit exceeded",
		"exceeds the available context size",
		// error-code style
		"context_length_exceeded",
		"model_context_window_exceeded",
		// a gateway that answers with no body at all
		"endpoint returned status 400 (no body)",
		"413 status code (no body)",
	}
	for _, text := range texts {
		t.Run(text, func(t *testing.T) {
			if !IsContextOverflowText(text) {
				t.Fatalf("%q must be recognized as an overflow", text)
			}
		})
	}
}

// TestIsContextOverflow_RejectsLookalikes pins the exclusion list.
//
// These phrases share wording with the overflow patterns while describing
// something else entirely. Compacting on one of them would lose context for
// nothing and then retry into the same limit.
func TestIsContextOverflow_RejectsLookalikes(t *testing.T) {
	texts := []string{
		"rate limit exceeded",
		"Too many requests, please slow down",
		"Throttling error: too many tokens per minute",
		"Service unavailable: token limit exceeded for this minute",
		// unrelated failures
		"endpoint returned status 401: invalid api key",
		"dial tcp: connection refused",
		"context deadline exceeded",
		"",
	}
	for _, text := range texts {
		t.Run(text, func(t *testing.T) {
			if IsContextOverflowText(text) {
				t.Fatalf("%q must NOT be treated as an overflow", text)
			}
		})
	}
}

// TestIsContextOverflow_WrappedError pins the error form: the client wraps the
// provider's body in an *HTTPError, so the match has to work on the whole
// rendered message rather than a bare string.
func TestIsContextOverflow_WrappedError(t *testing.T) {
	err := &HTTPError{
		Status: 400,
		Body:   `{"error":{"message":"prompt is too long: 1049910 tokens > 1048576 maximum"}}`,
	}
	if !IsContextOverflow(err) {
		t.Fatalf("a wrapped provider refusal must be recognized: %v", err)
	}
	if IsContextOverflow(nil) {
		t.Fatal("nil is not an overflow")
	}
	if IsContextOverflow(errors.New("connection reset")) {
		t.Fatal("an unrelated error is not an overflow")
	}
}

// TestIsContextOverflow_WrappedInAnotherError pins the fmt.Errorf wrapping the
// engine does between the client and the loop.
func TestIsContextOverflow_WrappedInAnotherError(t *testing.T) {
	inner := &HTTPError{Status: 400, Body: "context_length_exceeded"}
	err := fmt.Errorf("model round failed: %w", inner)
	if !IsContextOverflow(err) {
		t.Fatalf("an overflow inside another error must still be recognized: %v", err)
	}
}
