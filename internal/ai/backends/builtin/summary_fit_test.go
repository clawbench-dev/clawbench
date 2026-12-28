package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"clawbench/internal/agentcore"
	"clawbench/internal/agentcore/llm"
)

// conversationRequest builds the request summarizer assembles, so the test
// exercises the real <conversation> layout instead of a guess at it.
func conversationRequest(t *testing.T, conversation string) string {
	t.Helper()
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = string(raw)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"summary\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	client, err := llm.New(llm.Config{Protocol: llm.ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := summarizer(client, 65536)(context.Background(), agentcore.SummaryRequest{Conversation: conversation, PreviousSummary: "OLD SUMMARY", Kind: agentcore.SummarizeUpdate}); err != nil {
		t.Fatalf("summarizer: %v", err)
	}
	return got
}

// TestHalveSummaryConversation_KeepsTheTailAndTheInstruction pins WHAT is cut:
// the conversation body loses its earliest half, and the previous summary and
// the instruction survive — cutting those would produce a reply instead of a
// summary.
func TestHalveSummaryConversation_KeepsTheTailAndTheInstruction(t *testing.T) {
	request := "<conversation>\n" + strings.Repeat("early ", 40) + strings.Repeat("late ", 120) +
		"\n</conversation>\n\n<previous-summary>\nOLD SUMMARY\n</previous-summary>\n\n" + "INSTRUCTION"

	dropped, smaller := halveSummaryConversation(request)

	if dropped == "" || !strings.Contains(dropped, "early ") {
		t.Fatalf("the earliest conversation text must be what was dropped, got %q", dropped)
	}
	if strings.Contains(smaller, strings.Repeat("early ", 20)) {
		t.Fatalf("the dropped text must be gone, got %q", smaller)
	}
	if !strings.HasSuffix(smaller, strings.Repeat("late ", 60)+"\n</conversation>\n\n<previous-summary>\nOLD SUMMARY\n</previous-summary>\n\nINSTRUCTION") {
		t.Fatal("the most recent conversation text must be kept")
	}
	if !strings.HasSuffix(smaller, "INSTRUCTION") {
		t.Fatalf("the instruction must stay last, got %q", smaller[len(smaller)-40:])
	}
	if !strings.Contains(smaller, "<previous-summary>\nOLD SUMMARY\n</previous-summary>") {
		t.Fatal("the previous summary must be kept whole")
	}
	if !strings.Contains(smaller, "left out because it is too large") {
		t.Fatal("the shrunk input must say how much was left out")
	}
}

// TestHalveSummaryConversation_RefusesAnUnexpectedShape pins the loop guard: a
// request without the <conversation> body reports nothing dropped, so the
// caller stops instead of resending the identical input.
func TestHalveSummaryConversation_RefusesAnUnexpectedShape(t *testing.T) {
	for _, req := range []string{"", "no tags at all", "<conversation>\nonly one rune\n"} {
		if dropped, out := halveSummaryConversation(req); dropped != "" || out != req {
			t.Fatalf("req %q: got dropped=%q out=%q", req, dropped, out)
		}
	}
}

// TestIsPromptTooLong pins the classification: only an oversized prompt is
// worth shrinking the input for.
func TestIsPromptTooLong(t *testing.T) {
	tooLong := []error{
		&llm.HTTPError{Status: 400, Body: `{"error":{"message":"prompt is too long: 1293839 tokens > 1048576 maximum"}}`},
		&llm.HTTPError{Status: 400, Body: `{"error":{"message":"This model's maximum context length is 128000 tokens"}}`},
		&llm.HTTPError{Status: 413, Body: "request too large"},
	}
	for _, err := range tooLong {
		if !isPromptTooLong(err) {
			t.Fatalf("must be treated as too long: %v", err)
		}
	}
	notTooLong := []error{
		nil,
		// A stream that dropped mid-way is retried by streamSummary, NOT shrunk:
		// its length had nothing to do with the failure, and halving it would
		// multiply the retries (3 stream attempts × 4 halving rounds).
		fmt.Errorf("openai: stream ended before [DONE]; %w", llm.ErrIncomplete),
		&llm.HTTPError{Status: 400, Body: "temperature must be between 0 and 2"},
		&llm.HTTPError{Status: 401, Body: "invalid api key"},
		&llm.HTTPError{Status: 500, Body: "internal error"},
		errors.New("endpoint returned status 502"),
	}
	for _, err := range notTooLong {
		if isPromptTooLong(err) {
			t.Fatalf("must NOT be treated as too long: %v", err)
		}
	}
}

// TestSummarizeWithFittingInput_ShrinksWhenTheEndpointSaysTooLong pins the
// behavior behind the field failure: the summary request itself is over the
// window, and the first attempt is retried with less conversation instead of
// failing the whole compaction.
func TestSummarizeWithFittingInput_ShrinksWhenTheEndpointSaysTooLong(t *testing.T) {
	var calls atomic.Int32
	var sizes []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sizes = append(sizes, len(raw))
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"prompt is too long: 1293839 tokens > 1048576 maximum"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"- goal kept\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	client, err := llm.New(llm.Config{Protocol: llm.ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	request := "<conversation>\n" + strings.Repeat("x", 4000) + "\n</conversation>\n\n" + "INSTRUCTION"

	res, err := summarizeWithFittingInput(context.Background(), client, 4096, request)
	if err != nil {
		t.Fatalf("must recover by shrinking, got %v", err)
	}
	if res.Text != "- goal kept" {
		t.Fatalf("the retried summary must be returned, got %q", res.Text)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected one retry, got %d calls", calls.Load())
	}
	if len(sizes) == 2 && sizes[1] >= sizes[0] {
		t.Fatalf("the retry must send less, got %d then %d bytes", sizes[0], sizes[1])
	}
}

// TestSummarizeWithFittingInput_DoesNotRetryOtherErrors pins that a 400 about
// request PARAMETERS is returned as-is: shrinking the input would never fix it
// and would spend the user's quota on identical failures.
func TestSummarizeWithFittingInput_DoesNotRetryOtherErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"max_tokens must be positive"}}`)
	}))
	defer srv.Close()

	client, _ := llm.New(llm.Config{Protocol: llm.ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
	request := "<conversation>\nbody\n</conversation>\n\nINSTRUCTION"

	if _, err := summarizeWithFittingInput(context.Background(), client, 4096, request); err == nil {
		t.Fatal("a parameter error must surface")
	}
	if calls.Load() != 1 {
		t.Fatalf("a parameter error must not be retried, got %d calls", calls.Load())
	}
}

// TestConversationRequest_HasTheShapeTheShrinkerAssumes pins the coupling: the
// request summarizer builds must be the shape halveSummaryConversation edits.
// Bypassing the fake client is not possible here, so the request is captured
// from a live summarizer call.
func TestConversationRequest_HasTheShapeTheShrinkerAssumes(t *testing.T) {
	raw := conversationRequest(t, "USER: hello\nAssistant: hi")
	var body struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatalf("request body: %v (raw %q)", err, raw)
	}
	if len(body.Messages) < 2 {
		t.Fatalf("expected system + user messages, got %q", raw)
	}
	text := body.Messages[1].Content
	if !strings.HasPrefix(text, "<conversation>\n") || !strings.Contains(text, "\n</conversation>") {
		t.Fatalf("the conversation must be the leading tagged block, got %q", text)
	}
	if dropped, _ := halveSummaryConversation(text); dropped == "" {
		t.Fatal("the summarizer request must be shrinkable by halveSummaryConversation")
	}
}

// TestHalveSummaryConversation_ShrinksTheTurnPrefixShape pins the second
// request layout: a split turn's earlier half is wrapped in "# Conversation"
// … "# Instructions", and it MUST be shrinkable — a split turn is by
// definition the oversized one, so failing to shrink it made its summary fail
// outright when the endpoint refused the size.
func TestHalveSummaryConversation_ShrinksTheTurnPrefixShape(t *testing.T) {
	request := turnPrefixOpenTag + strings.Repeat("early ", 40) + strings.Repeat("late ", 120) +
		turnPrefixInstructionsTag + "TURN PREFIX INSTRUCTION"

	dropped, smaller := halveSummaryConversation(request)
	if dropped == "" || !strings.Contains(dropped, "early ") {
		t.Fatalf("the earliest conversation text must be what was dropped, got %q", dropped)
	}
	if !strings.Contains(smaller, "late ") {
		t.Fatal("the tail must be kept")
	}
	if !strings.HasSuffix(smaller, turnPrefixInstructionsTag+"TURN PREFIX INSTRUCTION") {
		t.Fatalf("the instruction must be kept whole, got %q", smaller)
	}
	if len(smaller) >= len(request) {
		t.Fatalf("the shrunk request must be smaller, got %d vs %d", len(smaller), len(request))
	}
}
