package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// collectEvents drains a stream into a slice.
func collectEvents(t *testing.T, ch <-chan Event) []Event {
	t.Helper()
	var out []Event
	for ev := range ch {
		out = append(out, ev)
	}
	return out
}

// TestOpenAI_StreamsTextAndToolCalls pins the SSE parsing, which is the part
// that silently produces an empty answer when it is wrong.
func TestOpenAI_StreamsTextAndToolCalls(t *testing.T) {
	var gotBody oaRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		frames := []string{
			`{"choices":[{"delta":{"content":"Hel"}}]}`,
			`{"choices":[{"delta":{"content":"lo"}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"read","arguments":"{\"path\":"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.txt\"}"}}]}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7}}`,
			`[DONE]`,
		}
		for _, f := range frames {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, err := New(Config{
		Protocol: ProtocolOpenAI, BaseURL: srv.URL, APIKey: "k", Model: "m1",
	})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := c.Stream(context.Background(), Request{
		System:   "be brief",
		Messages: []Message{TextMessage(RoleUser, "hi")},
		Tools: []ToolSpec{{
			Name: "read", Description: "read a file",
			Parameters: map[string]any{"type": "object"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	events := collectEvents(t, ch)

	var text strings.Builder
	var args strings.Builder
	var usage *Usage
	var terminal EventKind
	for _, ev := range events {
		switch ev.Kind {
		case KindText:
			text.WriteString(ev.Text)
		case KindToolCallStart:
			if ev.ToolCall.Name != "read" {
				t.Fatalf("expected the tool name, got %q", ev.ToolCall.Name)
			}
		case KindToolCallDelta:
			args.WriteString(ev.ToolCall.Arguments)
		case KindUsage:
			usage = ev.Usage
		case KindDone, KindError:
			terminal = ev.Kind
		}
	}
	if text.String() != "Hello" {
		t.Fatalf("expected the streamed text, got %q", text.String())
	}
	if args.String() != `{"path":"a.txt"}` {
		t.Fatalf("tool arguments must be reassembled across deltas, got %q", args.String())
	}
	if usage == nil || usage.InputTokens != 11 || usage.OutputTokens != 7 {
		t.Fatalf("usage must be parsed, got %+v", usage)
	}
	if terminal != KindDone {
		t.Fatalf("expected a done terminal, got %v", terminal)
	}

	// The request must carry the system prompt, the tools and stream_options.
	if gotBody.Model != "m1" {
		t.Fatalf("model must be sent, got %q", gotBody.Model)
	}
	if len(gotBody.Tools) != 1 || gotBody.Tools[0].Function.Name != "read" {
		t.Fatalf("tools must be declared, got %+v", gotBody.Tools)
	}
	if gotBody.StreamOpts == nil || !gotBody.StreamOpts.IncludeUsage {
		t.Fatal("stream_options.include_usage must be set or usage is never reported")
	}
	if gotBody.Messages[0].Role != "system" || gotBody.Messages[0].Content != "be brief" {
		t.Fatalf("the system prompt must be the first message, got %+v", gotBody.Messages[0])
	}
}

// TestOpenAI_HTTPErrorIsTyped pins that a non-2xx response carries its status
// so the caller can distinguish retryable from terminal.
func TestOpenAI_HTTPErrorIsTyped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"bad key"}`)
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
	_, err := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	if err == nil {
		t.Fatal("a 401 must be an error")
	}
	var he *HTTPError
	if !errors.As(err, &he) {
		t.Fatalf("expected an HTTPError, got %T", err)
	}
	if he.Status != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", he.Status)
	}
	if he.Retryable() {
		t.Fatal("401 must not be retryable")
	}
	if !(&HTTPError{Status: 429}).Retryable() || !(&HTTPError{Status: 503}).Retryable() {
		t.Fatal("429 and 5xx must be retryable")
	}
}

// TestOpenAI_EmptyStreamIsAnError pins that a well-formed but empty response is
// reported as such instead of rendering an empty bubble.
func TestOpenAI_EmptyStreamIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	events := collectEvents(t, ch)
	last := events[len(events)-1]
	if last.Kind != KindError || !errors.Is(last.Err, ErrNoOutput) {
		t.Fatalf("an empty stream must be reported, got %v / %v", last.Kind, last.Err)
	}
}

// TestOpenAI_ToolResultWithImageBecomesTrailingUserMessage pins the workaround
// this protocol needs: role="tool" content is a string, so images must ride a
// following user message.
func TestOpenAI_ToolResultWithImageBecomesTrailingUserMessage(t *testing.T) {
	var gotBody oaRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	c, _ := New(Config{
		Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m", SupportsVision: true,
	})
	ch, err := c.Stream(context.Background(), Request{
		Messages: []Message{
			TextMessage(RoleUser, "look"),
			{Role: RoleTool, Parts: []Part{{ToolResult: &ToolResult{
				CallID: "c1",
				Parts: []Part{
					{Text: "here is the picture"},
					{Image: &Image{MediaType: "image/png", Data: []byte{1, 2, 3}}},
				},
			}}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	collectEvents(t, ch)

	var sawTool, sawUserImage bool
	for _, m := range gotBody.Messages {
		if m.Role == "tool" {
			if m.ToolCallID != "c1" {
				t.Fatalf("the tool message must reference the call id, got %q", m.ToolCallID)
			}
			if _, isString := m.Content.(string); !isString {
				t.Fatalf("role=tool content must be a string, got %T", m.Content)
			}
			sawTool = true
		}
		if m.Role == "user" {
			if parts, ok := m.Content.([]any); ok {
				for _, p := range parts {
					pm, _ := p.(map[string]any)
					if pm["type"] == "image_url" {
						sawUserImage = true
					}
				}
			}
		}
	}
	if !sawTool {
		t.Fatal("the tool result text must be sent as a tool message")
	}
	if !sawUserImage {
		t.Fatal("the image must be sent as a trailing user message")
	}
}

// TestOpenAI_ParallelToolResultsStayContiguous pins the ordering that a round
// of parallel calls with images depends on: every tool message must follow the
// assistant turn back-to-back, with the images in one user message after them.
// A user message wedged between two results is what a gateway rejects with
// "tool calls and tool results do not match".
func TestOpenAI_ParallelToolResultsStayContiguous(t *testing.T) {
	var gotBody oaRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	c, _ := New(Config{
		Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m", SupportsVision: true,
	})
	ch, err := c.Stream(context.Background(), Request{
		Messages: []Message{
			TextMessage(RoleUser, "look at both"),
			{Role: RoleAssistant, Parts: []Part{
				{ToolCall: &ToolCall{ID: "c1", Name: "read", Arguments: "{}"}},
				{ToolCall: &ToolCall{ID: "c2", Name: "read", Arguments: "{}"}},
			}},
			{Role: RoleTool, Parts: []Part{
				{ToolResult: &ToolResult{CallID: "c1", Parts: []Part{
					{Text: "first"},
					{Image: &Image{MediaType: "image/png", Data: []byte{1}}},
				}}},
				{ToolResult: &ToolResult{CallID: "c2", Parts: []Part{
					{Text: "second"},
					{Image: &Image{MediaType: "image/png", Data: []byte{2}}},
				}}},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	collectEvents(t, ch)

	roles := make([]string, 0, len(gotBody.Messages))
	var toolIDs []string
	for _, m := range gotBody.Messages {
		roles = append(roles, m.Role)
		if m.Role == "tool" {
			toolIDs = append(toolIDs, m.ToolCallID)
		}
	} // assistant, then the two results with nothing between them, then images.
	wantRoles := []string{"user", "assistant", "tool", "tool", "user"}
	if strings.Join(roles, ",") != strings.Join(wantRoles, ",") {
		t.Fatalf("tool results must stay contiguous: roles = %v, want %v", roles, wantRoles)
	}
	if strings.Join(toolIDs, ",") != "c1,c2" {
		t.Fatalf("tool messages must keep call order, got %v", toolIDs)
	}
	if parts, ok := gotBody.Messages[len(gotBody.Messages)-1].Content.([]any); !ok || len(parts) != 3 {
		t.Fatalf("both images must ride the one trailing user message, got %T %v", gotBody.Messages[len(gotBody.Messages)-1].Content, parts)
	}
}

// TestOpenAI_RefusesImageWithoutVisionSupport pins the fail-fast behavior: an
// opaque 400 from the endpoint is worse than a clear local error.
func TestOpenAI_RefusesImageWithoutVisionSupport(t *testing.T) {
	c, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: "http://127.0.0.1:1", Model: "m"})
	_, err := c.Stream(context.Background(), Request{
		Messages: []Message{{Role: RoleUser, Parts: []Part{
			{Text: "look"},
			{Image: &Image{MediaType: "image/png", Data: []byte{1}}},
		}}},
	})
	if err == nil {
		t.Fatal("an image sent to a text-only model must fail locally")
	}
}

// TestAnthropic_PutsToolResultsInUserMessage pins the structural difference
// from OpenAI: tool results are USER content blocks and consecutive ones merge
// into one message (the API requires alternating roles).
func TestAnthropic_PutsToolResultsInUserMessage(t *testing.T) {
	var gotBody anRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"type":"message_start","message":{"usage":{"input_tokens":9}}}`,
			`{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}`,
			`{"type":"message_delta","usage":{"output_tokens":3}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, APIKey: "k", Model: "claude-x"})
	ch, err := c.Stream(context.Background(), Request{
		System: "be brief",
		Messages: []Message{
			TextMessage(RoleUser, "read two files"),
			{Role: RoleTool, Parts: []Part{
				{ToolResult: &ToolResult{CallID: "c1", Parts: []Part{{Text: "one"}}}},
				{ToolResult: &ToolResult{CallID: "c2", Parts: []Part{{Text: "two"}}}},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	collectEvents(t, ch)

	if len(gotBody.System) != 1 || gotBody.System[0].Text != "be brief" {
		t.Fatalf("the system prompt must be a top-level text block, got %+v", gotBody.System)
	}
	// The last system block carries a cache breakpoint: without one this
	// protocol bills the whole prefix as fresh input on every turn.
	if gotBody.System[0].CacheControl == nil || gotBody.System[0].CacheControl.Type != "ephemeral" {
		t.Fatalf("the system prompt must be marked cacheable, got %+v", gotBody.System[0].CacheControl)
	}
	if gotBody.MaxTokens == 0 {
		t.Fatal("max_tokens is required by this API and must be set")
	}
	// The tool results must be in a user message, and they must come BEFORE
	// any text in that message: this API rejects a tool_result that is not the
	// first block of the turn answering it.
	last := gotBody.Messages[len(gotBody.Messages)-1]
	if last.Role != "user" {
		t.Fatalf("tool results must be a user message, got %q", last.Role)
	}
	if len(last.Content) < 2 {
		t.Fatalf("both tool results must be present, got %d blocks", len(last.Content))
	}
	for i := range 2 {
		if last.Content[i].Type != "tool_result" {
			t.Fatalf("block %d must be tool_result (they must lead the message), got %q", i, last.Content[i].Type)
		}
	}
	if last.Content[0].ToolUseID != "c1" || last.Content[1].ToolUseID != "c2" {
		t.Fatal("each tool_result must reference its call id")
	}
	// The preceding user text must survive, merged into the same turn rather
	// than sent as a second consecutive user message (which the API rejects).
	var sawText bool
	for _, b := range last.Content {
		if b.Type == "text" && b.Text == "read two files" {
			sawText = true
		}
	}
	if !sawText {
		t.Fatal("the user's own text must be preserved in the same turn")
	}
	if len(gotBody.Messages) != 1 {
		t.Fatalf("consecutive user-side turns must merge into one message, got %d", len(gotBody.Messages))
	}
}

// TestAnthropic_ImageRidesInsideToolResult pins the one place this protocol is
// easier than OpenAI's.
func TestAnthropic_ImageRidesInsideToolResult(t *testing.T) {
	var gotBody anRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	c, _ := New(Config{
		Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "claude-x", SupportsVision: true,
	})
	ch, _ := c.Stream(context.Background(), Request{
		Messages: []Message{
			{Role: RoleTool, Parts: []Part{{ToolResult: &ToolResult{
				CallID: "c1",
				Parts: []Part{
					{Text: "picture"},
					{Image: &Image{MediaType: "image/png", Data: []byte{9, 9}}},
				},
			}}}},
		},
	})
	collectEvents(t, ch)

	last := gotBody.Messages[len(gotBody.Messages)-1]
	block := last.Content[0]
	if block.Type != "tool_result" {
		t.Fatalf("expected a tool_result block, got %q", block.Type)
	}
	var sawImage bool
	for _, b := range block.Content {
		if b.Type == "image" {
			sawImage = true
			if b.Source == nil || b.Source.Type != "base64" {
				t.Fatal("the image source must be base64")
			}
			if b.Source.MediaType != "image/png" {
				t.Fatalf("the media type must be carried, got %q", b.Source.MediaType)
			}
		}
	}
	if !sawImage {
		t.Fatal("the image must ride inside the tool_result content")
	}
}

// TestAnthropic_StreamsToolUseArguments pins that partial_json fragments are
// concatenated, and that a tool_use block start announces the call.
func TestAnthropic_StreamsToolUseArguments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"type":"message_start","message":{"usage":{"input_tokens":5}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tu1","name":"bash"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"command\":"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\"ls\"}"}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "m"})
	ch, _ := c.Stream(context.Background(), Request{
		Messages: []Message{TextMessage(RoleUser, "list")},
		Tools:    []ToolSpec{{Name: "bash", Parameters: map[string]any{"type": "object"}}},
	})
	events := collectEvents(t, ch)

	var name, args string
	for _, ev := range events {
		switch ev.Kind {
		case KindToolCallStart:
			name = ev.ToolCall.Name
		case KindToolCallDelta:
			args += ev.ToolCall.Arguments
		}
	}
	if name != "bash" {
		t.Fatalf("the tool name must be announced, got %q", name)
	}
	if args != `{"command":"ls"}` {
		t.Fatalf("arguments must be reassembled, got %q", args)
	}
}

// TestAnthropic_ErrorEventIsTerminal pins that an in-stream error ends the run
// instead of hanging on a channel that never closes.
func TestAnthropic_ErrorEventIsTerminal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"error\",\"error\":{\"type\":\"overloaded_error\",\"message\":\"try later\"}}\n\n")
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "m"})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	events := collectEvents(t, ch)
	last := events[len(events)-1]
	if last.Kind != KindError || !strings.Contains(last.Err.Error(), "try later") {
		t.Fatalf("the in-stream error must be terminal and carry the message, got %v / %v", last.Kind, last.Err)
	}
}

// TestOpenAI_FinishReasonLengthIsTruncated pins the signal behind "the answer
// stopped mid-sentence and looked finished": the endpoint reports the cap with
// finish_reason=length, which must reach the caller instead of being parsed and
// ignored.
func TestOpenAI_FinishReasonLengthIsTruncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"choices":[{"delta":{"content":"The config lives in"}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"length"}]}`,
			`[DONE]`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "go")}})
	events := collectEvents(t, ch)

	last := events[len(events)-1]
	if last.Kind != KindDone {
		t.Fatalf("truncation is not a failure, expected done, got %v (%v)", last.Kind, last.Err)
	}
	if !last.Truncated {
		t.Fatal("finish_reason=length must be reported as truncated")
	}
}

// TestOpenAI_TruncatedBeforeEmptyStream pins the ordering: a reply cut off
// during reasoning has no content at all, and "incomplete" is the useful
// diagnosis — reporting ErrNoOutput would send the caller into a retry that hits
// the same cap.
func TestOpenAI_TruncatedBeforeEmptyStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"choices":[{"delta":{"reasoning_content":"thinking..."},"finish_reason":"length"}]}`,
			`[DONE]`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "go")}})
	events := collectEvents(t, ch)

	last := events[len(events)-1]
	if last.Kind != KindDone || !last.Truncated {
		t.Fatalf("expected a truncated done, got %v (truncated=%v, err=%v)", last.Kind, last.Truncated, last.Err)
	}
}

// TestAnthropic_MaxTokensIsTruncated pins the Anthropic spelling of the same
// signal: stop_reason=max_tokens arrives on message_delta, one event before
// message_stop.
func TestAnthropic_MaxTokensIsTruncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"type":"message_start","message":{"usage":{"input_tokens":5}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":99}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "m"})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "go")}})
	events := collectEvents(t, ch)

	last := events[len(events)-1]
	if last.Kind != KindDone || !last.Truncated {
		t.Fatalf("expected a truncated done, got %v (truncated=%v, err=%v)", last.Kind, last.Truncated, last.Err)
	}
}

// TestAnthropic_EndTurnIsNotTruncated pins the negative: a normal stop must not
// be reported as truncated, or every answer would be continued.
func TestAnthropic_EndTurnIsNotTruncated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"done"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "m"})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "go")}})
	events := collectEvents(t, ch)

	last := events[len(events)-1]
	if last.Kind != KindDone || last.Truncated {
		t.Fatalf("a normal end_turn must not be truncated, got %v (truncated=%v)", last.Kind, last.Truncated)
	}
}

func TestNew_RejectsUnsupportedProtocol(t *testing.T) {
	if _, err := New(Config{Protocol: "gemini"}); err == nil {
		t.Fatal("an unsupported protocol must fail loudly rather than silently doing nothing")
	}
	if _, err := New(Config{Protocol: ""}); err == nil {
		t.Fatal("an empty protocol must fail")
	}
}

// TestResolveEndpoint pins the base-URL shapes the settings page accepts.
//
// This mirrors summarize.BuildEndpointURL for the cases that matter; getting it
// wrong is the bug that once made "test connection" pass while the real call
// 404'd.
func TestResolveEndpoint(t *testing.T) {
	tests := []struct {
		base, path, want string
	}{
		{"https://api.openai.com", "/v1/chat/completions", "https://api.openai.com/v1/chat/completions"},
		{"https://api.openai.com/v1", "/v1/chat/completions", "https://api.openai.com/v1/chat/completions"},
		{"https://api.openai.com/v1/", "/v1/chat/completions", "https://api.openai.com/v1/chat/completions"},
		{"https://api.openai.com/v1/chat/completions", "/v1/chat/completions", "https://api.openai.com/v1/chat/completions"},
		{"https://gw.example.com/api/v1", "/v1/chat/completions", "https://gw.example.com/api/v1/chat/completions"},
		{"https://api.anthropic.com", "/v1/messages", "https://api.anthropic.com/v1/messages"},
		// A provider base mounted under a versionless namespace is a base, not
		// an endpoint. MiniMax publishes "/anthropic" and serves
		// "/anthropic/v1/messages"; posting to the namespace 404'd every turn
		// of a builtin-agent session.
		{"https://api.minimax.cn/anthropic", "/v1/messages", "https://api.minimax.cn/anthropic/v1/messages"},
		// A provider-specific endpoint is used verbatim: appending would 404.
		{"https://api.minimax.cn/v1/text/chatcompletion_v2", "/v1/chat/completions", "https://api.minimax.cn/v1/text/chatcompletion_v2"},
	}
	for _, tc := range tests {
		if got := resolveEndpoint(tc.base, tc.path); got != tc.want {
			t.Errorf("resolveEndpoint(%q, %q) = %q, want %q", tc.base, tc.path, got, tc.want)
		}
	}
}

// TestNew_CompletesNamespaceBaseURL pins the URL each client actually posts to.
// The table above covers the resolver in isolation; this is the consumer that
// regressed: a MiniMax provider ("/anthropic") passed "test connection" and
// then every builtin-agent turn 404'd.
func TestNew_CompletesNamespaceBaseURL(t *testing.T) {
	a, err := New(Config{Protocol: ProtocolAnthropic, BaseURL: "https://api.minimax.cn/anthropic", APIKey: "k", Model: "MiniMax-M3.1-Flash"})
	if err != nil {
		t.Fatal(err)
	}
	if got := a.(*retryClient).inner.(*anthropicClient).url; got != "https://api.minimax.cn/anthropic/v1/messages" {
		t.Fatalf("anthropic client posts to %q", got)
	}

	o, err := New(Config{Protocol: ProtocolOpenAI, BaseURL: "https://gateway.example.com/openai", APIKey: "k", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	if got := o.(*retryClient).inner.(*openAIClient).url; got != "https://gateway.example.com/openai/v1/chat/completions" {
		t.Fatalf("openai client posts to %q", got)
	}
}

// TestOpenAI_ToolDeclarationsUseWireKeys pins the JSON keys of a declared tool.
//
// The request-side tool shape used to be a cast of the internal ToolSpec, which
// carries no JSON tags: the body went out as
// {"Name":…,"Description":…,"Parameters":…}. Strict gateways reject it with
// "tools[0].function: missing field name" — a 422 the user cannot fix from the
// UI, which is exactly what DeepSeek returned for a builtin-agent turn.
func TestOpenAI_ToolDeclarationsUseWireKeys(t *testing.T) {
	c, err := New(Config{Protocol: ProtocolOpenAI, BaseURL: "http://127.0.0.1:1", Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := c.(*retryClient).inner.(*openAIClient).buildBody(Request{
		Messages: []Message{TextMessage(RoleUser, "hi")},
		Tools: []ToolSpec{{
			Name:        "read",
			Description: "read a file",
			Parameters:  map[string]any{"type": "object"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	var parsed struct {
		Tools []struct {
			Function map[string]any `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Tools) != 1 {
		t.Fatalf("want one tool, got %d", len(parsed.Tools))
	}
	fn := parsed.Tools[0].Function
	for _, key := range []string{"name", "description", "parameters"} {
		if _, ok := fn[key]; !ok {
			t.Fatalf("tool function is missing the %q key: %v", key, fn)
		}
	}
	for _, wrong := range []string{"Name", "Description", "Parameters"} {
		if _, ok := fn[wrong]; ok {
			t.Fatalf("tool function must not carry the Go field name %q: %v", wrong, fn)
		}
	}
	if fn["name"] != "read" {
		t.Fatalf("name = %v", fn["name"])
	}
}

// TestOpenAI_ReasoningEffort pins the one field that carries the user's
// thinking level on this protocol. "auto" must send NOTHING: a plain chat model
// given reasoning_effort is a 400 the user cannot act on.
func TestOpenAI_ReasoningEffort(t *testing.T) {
	cases := []struct {
		name   string
		effort string
		want   string
	}{
		{"high", "high", "high"},
		{"auto", "auto", ""},
		{"empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotBody oaRequest
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(raw, &gotBody)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
			}))
			defer srv.Close()

			c, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
			ch, err := c.Stream(context.Background(), Request{
				Messages:        []Message{TextMessage(RoleUser, "hi")},
				ReasoningEffort: tc.effort,
			})
			if err != nil {
				t.Fatal(err)
			}
			collectEvents(t, ch)
			if gotBody.ReasoningEffort != tc.want {
				t.Fatalf("reasoning_effort = %q, want %q", gotBody.ReasoningEffort, tc.want)
			}
			// A reasoning request must NOT carry a temperature: o-series and
			// GPT-5 reject any explicit value, so the level would fail on a
			// parameter the user never set.
			if tc.want != "" && gotBody.Temperature != 0 {
				t.Fatalf("temperature = %v, want omitted while reasoning is on", gotBody.Temperature)
			}
			if tc.want == "" && gotBody.Temperature != DefaultTemperature {
				t.Fatalf("temperature = %v, want the default %v", gotBody.Temperature, DefaultTemperature)
			}
		})
	}
}

// TestAnthropic_ThinkingBudget pins the translation of a level into the
// extended-thinking request, including the two constraints the API enforces:
// max_tokens must exceed the budget, and temperature must be 1.
func TestAnthropic_ThinkingBudget(t *testing.T) {
	var gotBody anRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "claude-x"})
	ch, err := c.Stream(context.Background(), Request{
		Messages:        []Message{TextMessage(RoleUser, "hi")},
		ReasoningEffort: EffortHigh,
	})
	if err != nil {
		t.Fatal(err)
	}
	collectEvents(t, ch)

	if gotBody.Thinking == nil {
		t.Fatal("high effort must enable extended thinking")
	}
	if gotBody.Thinking.Type != "enabled" || gotBody.Thinking.BudgetTokens != 8192 {
		t.Fatalf("thinking = %+v, want enabled/8192", *gotBody.Thinking)
	}
	if gotBody.MaxTokens <= gotBody.Thinking.BudgetTokens {
		t.Fatalf("max_tokens (%d) must exceed budget_tokens (%d)", gotBody.MaxTokens, gotBody.Thinking.BudgetTokens)
	}
	if gotBody.Temperature != 1 {
		t.Fatalf("temperature = %v, want 1 while thinking is enabled", gotBody.Temperature)
	}
}

// TestAnthropic_AutoEffortSendsNoThinking pins the absence direction: "auto"
// must not turn reasoning on behind the user's back.
func TestAnthropic_AutoEffortSendsNoThinking(t *testing.T) {
	var gotBody anRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "claude-x"})
	ch, _ := c.Stream(context.Background(), Request{
		Messages:        []Message{TextMessage(RoleUser, "hi")},
		ReasoningEffort: EffortAuto,
	})
	collectEvents(t, ch)

	if gotBody.Thinking != nil {
		t.Fatalf("auto must not enable thinking, got %+v", *gotBody.Thinking)
	}
	if gotBody.Temperature != DefaultTemperature {
		t.Fatalf("temperature = %v, want the default %v", gotBody.Temperature, DefaultTemperature)
	}
}

// TestOpenAI_ReasoningContentBecomesThinking pins the vendor reasoning field.
//
// A reasoning level on a DeepSeek/GLM/Qwen gateway produces the thinking stream
// in `reasoning_content` (OpenRouter: `reasoning`). Ignoring it made the level
// look like it did nothing: the turn took longer and showed no thinking block.
func TestOpenAI_ReasoningContentBecomesThinking(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"choices":[{"delta":{"reasoning_content":"think "}}]}`,
			`{"choices":[{"delta":{"content":"answer"}}]}`,
			`[DONE]`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
	ch, err := c.Stream(context.Background(), Request{
		Messages:        []Message{TextMessage(RoleUser, "hi")},
		ReasoningEffort: EffortHigh,
	})
	if err != nil {
		t.Fatal(err)
	}
	events := collectEvents(t, ch)

	kinds := make([]EventKind, 0, len(events))
	for _, ev := range events {
		kinds = append(kinds, ev.Kind)
	}
	if len(kinds) < 3 || kinds[0] != KindReasoning || kinds[1] != KindText {
		t.Fatalf("events = %v, want reasoning then text", kinds)
	}
	if events[0].Reasoning != "think " {
		t.Fatalf("reasoning = %q", events[0].Reasoning)
	}
}

// TestAnthropic_ReplaysThinkingBlock pins the wire shape required when an
// extended-thinking turn also calls a tool: the assistant message must carry
// the thinking block (with signature) before the tool_use block.
func TestAnthropic_ReplaysThinkingBlock(t *testing.T) {
	var gotBody anRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "claude-x"})
	ch, err := c.Stream(context.Background(), Request{
		Messages: []Message{
			TextMessage(RoleUser, "read it"),
			{Role: RoleAssistant, Parts: []Part{
				{Thinking: &Thinking{Text: "I should read it", Signature: "sig-1"}},
				{ToolCall: &ToolCall{ID: "c1", Name: "read", Arguments: `{"path":"a.txt"}`}},
			}},
			{Role: RoleTool, Parts: []Part{{ToolResult: &ToolResult{CallID: "c1", Parts: []Part{{Text: "body"}}}}}},
		},
		ReasoningEffort: EffortHigh,
	})
	if err != nil {
		t.Fatal(err)
	}
	collectEvents(t, ch)

	var assistant *anMessage
	for i := range gotBody.Messages {
		if gotBody.Messages[i].Role == "assistant" {
			assistant = &gotBody.Messages[i]
		}
	}
	if assistant == nil || len(assistant.Content) < 2 {
		t.Fatalf("assistant message = %+v, want thinking + tool_use", assistant)
	}
	first := assistant.Content[0]
	if first.Type != "thinking" || first.Thinking != "I should read it" || first.Signature != "sig-1" {
		t.Fatalf("first block = %+v, want the thinking block with its signature", first)
	}
	if assistant.Content[1].Type != "tool_use" {
		t.Fatalf("second block = %+v, want tool_use", assistant.Content[1])
	}
}

// TestAnthropic_SignatureDeltaBecomesAnEvent pins the capture half: the client
// must surface the signature so the loop can replay it.
func TestAnthropic_SignatureDeltaBecomesAnEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"hm"}}`,
			`{"type":"content_block_delta","delta":{"type":"signature_delta","signature":"sig-9"}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "claude-x"})
	ch, _ := c.Stream(context.Background(), Request{
		Messages:        []Message{TextMessage(RoleUser, "hi")},
		ReasoningEffort: EffortHigh,
	})
	events := collectEvents(t, ch)

	var signature string
	for _, ev := range events {
		if ev.Kind == KindReasoningSignature {
			signature = ev.Signature
		}
	}
	if signature != "sig-9" {
		t.Fatalf("signature = %q, want sig-9", signature)
	}
}

// TestAnthropic_MarksTheStablePrefixCacheable pins the three cache breakpoints.
// This protocol does not cache anything unless a block says so, so without
// them every turn re-bills the entire history as fresh input.
func TestAnthropic_MarksTheStablePrefixCacheable(t *testing.T) {
	var gotBody anRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"type":"message_start","message":{"usage":{"input_tokens":3}}}`,
			`{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "claude-x"})
	ch, err := c.Stream(context.Background(), Request{
		System:   "be brief",
		Messages: []Message{TextMessage(RoleUser, "hi")},
		Tools: []ToolSpec{
			{Name: "read", Description: "read", Parameters: map[string]any{"type": "object"}},
			{Name: "bash", Description: "run", Parameters: map[string]any{"type": "object"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	collectEvents(t, ch)

	if gotBody.System[0].CacheControl == nil {
		t.Fatal("the system block must be cacheable")
	}
	if n := len(gotBody.Tools); n != 2 || gotBody.Tools[n-1].CacheControl == nil {
		t.Fatalf("only the LAST tool may carry the breakpoint, got %+v", gotBody.Tools)
	}
	lastMsg := gotBody.Messages[len(gotBody.Messages)-1]
	if lastMsg.Content[len(lastMsg.Content)-1].CacheControl == nil {
		t.Fatal("the last message block must be cacheable")
	}
}

// TestAnthropic_UsageCarriesTheCacheSplit pins that the cache counters survive
// parsing. Dropping them made every built-in turn look like a total miss.
func TestAnthropic_UsageCarriesTheCacheSplit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"type":"message_start","message":{"usage":{"input_tokens":9,"cache_read_input_tokens":1200,"cache_creation_input_tokens":34}}}`,
			`{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}`,
			`{"type":"message_delta","usage":{"output_tokens":3}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "claude-x"})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	var usage *Usage
	for _, ev := range collectEvents(t, ch) {
		if ev.Kind == KindUsage {
			usage = ev.Usage
		}
	}
	if usage == nil {
		t.Fatal("expected a usage event")
	}
	if usage.CacheReadTokens != 1200 || usage.CacheWriteTokens != 34 {
		t.Fatalf("cache split lost: %+v", usage)
	}
}

// TestAnthropic_UsageFromMessageDelta covers the gateways that report the
// prompt counters only on the closing message_delta: they open with a
// message_start whose usage is all zeroes (opencode's /zen/go gateway measured
// here: start {input_tokens:0, cache_read_input_tokens:0} → delta
// {input_tokens:192, cache_read_input_tokens:3840}). Reading message_start
// alone left every such turn with input_tokens 0 — no context measurement and
// no cache-hit row.
func TestAnthropic_UsageFromMessageDelta(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"type":"message_start","message":{"id":"msg-1","model":"deepseek-v4.1-flash","usage":{"input_tokens":0,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}}`,
			`{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":192,"output_tokens":30,"cache_read_input_tokens":3840,"cache_creation_input_tokens":16,"opencode":{"tokens":{"input":192,"output":30,"reasoning":24,"cache_read":3840}}}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "deepseek-v4.1-flash"})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	var usage *Usage
	for _, ev := range collectEvents(t, ch) {
		if ev.Kind == KindUsage {
			usage = ev.Usage
		}
	}
	if usage == nil {
		t.Fatal("expected a usage event")
	}
	if usage.InputTokens != 192 || usage.CacheReadTokens != 3840 || usage.CacheWriteTokens != 16 {
		t.Fatalf("prompt counters lost: %+v", usage)
	}
	// Anthropic excludes the cache split from input_tokens, so the prompt is
	// all three added up — this is what sizes the context bar.
	if usage.PromptTotal != 192+3840+16 {
		t.Fatalf("prompt total = %d, want input+cacheRead+cacheWrite", usage.PromptTotal)
	}
	// Reasoning is a breakdown of output_tokens, never an addition to it.
	if usage.ThoughtTokens != 24 || usage.OutputTokens != 30 {
		t.Fatalf("thought split wrong: %+v", usage)
	}
}

// TestAnthropic_UsageStandardShapeSurvivesMessageDelta is the other half of the
// rule: the standard shape reports the counters on message_start and repeats
// only output_tokens on message_delta. A naive "message_delta overwrites"
// assignment would erase the prompt counters here.
func TestAnthropic_UsageStandardShapeSurvivesMessageDelta(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"type":"message_start","message":{"id":"msg-2","model":"claude-x","usage":{"input_tokens":9,"cache_read_input_tokens":1200,"cache_creation_input_tokens":34}}}`,
			`{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "claude-x"})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	var usage *Usage
	for _, ev := range collectEvents(t, ch) {
		if ev.Kind == KindUsage {
			usage = ev.Usage
		}
	}
	if usage == nil {
		t.Fatal("expected a usage event")
	}
	if usage.InputTokens != 9 || usage.CacheReadTokens != 1200 || usage.CacheWriteTokens != 34 {
		t.Fatalf("message_delta without prompt counters must not erase message_start's: %+v", usage)
	}
	if usage.PromptTotal != 9+1200+34 || usage.OutputTokens != 3 {
		t.Fatalf("usage = %+v", usage)
	}
}

// TestOpenAI_UsageCarriesTheCacheHit covers the three field names providers use
// for the same fact.
func TestOpenAI_UsageCarriesTheCacheHit(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want int
	}{
		{"openai details", `{"prompt_tokens":100,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":64}}`, 64},
		{"deepseek top level", `{"prompt_tokens":100,"completion_tokens":5,"prompt_cache_hit_tokens":48}`, 48},
		{"kimi top level", `{"prompt_tokens":100,"completion_tokens":5,"cached_tokens":32}`, 32},
		{"none", `{"prompt_tokens":100,"completion_tokens":5}`, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				for _, f := range []string{
					`{"choices":[{"delta":{"content":"ok"}}]}`,
					`{"choices":[],"usage":` + tc.raw + `}`,
					`[DONE]`,
				} {
					_, _ = io.WriteString(w, "data: "+f+"\n\n")
				}
			}))
			defer srv.Close()

			c, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
			ch, _ := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
			var usage *Usage
			for _, ev := range collectEvents(t, ch) {
				if ev.Kind == KindUsage {
					usage = ev.Usage
				}
			}
			if usage == nil {
				t.Fatal("expected a usage event")
			}
			if usage.CacheReadTokens != tc.want {
				t.Fatalf("cache read = %d, want %d", usage.CacheReadTokens, tc.want)
			}
		})
	}
}

// TestOpenAI_UsageCarriesThoughtTokensAndResponseIdentity pins the rest of what
// the provider returns and the message detail modal shows: the thinking-token
// breakdown and the response's own id/model/finish reason. All of it was
// parsed-and-dropped before, so the built-in agent's modal had no such rows.
func TestOpenAI_UsageCarriesThoughtTokensAndResponseIdentity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"id":"resp-1","model":"gpt-x-2025","choices":[{"delta":{"content":"ok"}}]}`,
			`{"id":"resp-1","model":"gpt-x-2025","choices":[{"delta":{},"finish_reason":"stop"}]}`,
			`{"id":"resp-1","model":"gpt-x-2025","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":40,"prompt_cache_miss_tokens":20,"completion_tokens_details":{"reasoning_tokens":12}}}`,
			`[DONE]`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m"})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	var usage *Usage
	for _, ev := range collectEvents(t, ch) {
		if ev.Kind == KindUsage {
			usage = ev.Usage
		}
	}
	if usage == nil {
		t.Fatal("expected a usage event")
	}
	if usage.ThoughtTokens != 12 {
		t.Fatalf("thinking tokens = %d, want 12", usage.ThoughtTokens)
	}
	if usage.CacheMissTokens != 20 {
		t.Fatalf("the provider's own miss counter must be read, got %d", usage.CacheMissTokens)
	}
	if usage.OutputTokens != 40 {
		t.Fatalf("thinking tokens are a breakdown of output, not an addition to it: output = %d, want 40", usage.OutputTokens)
	}
	if usage.ResponseModelID != "gpt-x-2025" || usage.RequestID != "resp-1" || usage.FinishReason != "stop" {
		t.Fatalf("response identity lost: %+v", usage)
	}
}

// TestAnthropic_UsageCarriesResponseIdentity pins the same three fields on the
// Anthropic protocol, where they arrive on message_start / message_delta.
func TestAnthropic_UsageCarriesResponseIdentity(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range []string{
			`{"type":"message_start","message":{"id":"msg-1","model":"claude-x-2025","usage":{"input_tokens":10}}}`,
			`{"type":"content_block_delta","delta":{"type":"text_delta","text":"ok"}}`,
			`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":7}}`,
			`{"type":"message_stop"}`,
		} {
			_, _ = io.WriteString(w, "data: "+f+"\n\n")
		}
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "m"})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{TextMessage(RoleUser, "hi")}})
	var usage *Usage
	for _, ev := range collectEvents(t, ch) {
		if ev.Kind == KindUsage {
			usage = ev.Usage
		}
	}
	if usage == nil {
		t.Fatal("expected a usage event")
	}
	if usage.ResponseModelID != "claude-x-2025" || usage.RequestID != "msg-1" || usage.FinishReason != "end_turn" {
		t.Fatalf("response identity lost: %+v", usage)
	}
}

// TestOpenAI_PromptCacheKeyIsScopedToOpenAI pins the compatibility guard: an
// unknown field on a strict gateway is a 400, which would break every turn.
func TestOpenAI_PromptCacheKeyIsScopedToOpenAI(t *testing.T) {
	if got := openAIPromptCacheKey("https://api.openai.com/v1", "sess-1"); got != "sess-1" {
		t.Fatalf("the official endpoint must receive the key, got %q", got)
	}
	if got := openAIPromptCacheKey("https://api.deepseek.com/v1", "sess-1"); got != "" {
		t.Fatalf("other gateways must not receive the key, got %q", got)
	}
	if got := openAIPromptCacheKey("https://api.openai.com/v1", ""); got != "" {
		t.Fatalf("an empty session must send no key, got %q", got)
	}
}

// A picture the user attached as a LINK is passed as the address itself: the
// endpoint fetches it, so no bytes pass through us. Both protocols accept the
// remote form natively, so neither has to download anything.
func TestOpenAI_RemoteImageIsPassedAsURL(t *testing.T) {
	var gotBody oaRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m", SupportsVision: true})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{
		{Role: RoleUser, Parts: []Part{
			{Text: "look"},
			{Image: &Image{URL: "https://example.com/shot.png"}},
		}},
	}})
	collectEvents(t, ch)

	parts, ok := gotBody.Messages[0].Content.([]any)
	if !ok {
		t.Fatalf("expected a part array, got %T", gotBody.Messages[0].Content)
	}
	var url string
	for _, p := range parts {
		pm, _ := p.(map[string]any)
		if pm["type"] == "image_url" {
			img, _ := pm["image_url"].(map[string]any)
			url, _ = img["url"].(string)
		}
	}
	if url != "https://example.com/shot.png" {
		t.Fatalf("the address must be passed through, got %q", url)
	}
}

// The Anthropic half: a remote picture becomes a source of type "url", not an
// inline base64 blob.
func TestAnthropic_RemoteImageIsPassedAsURL(t *testing.T) {
	var gotBody anRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "claude-x", SupportsVision: true})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{
		{Role: RoleUser, Parts: []Part{
			{Text: "look"},
			{Image: &Image{URL: "https://example.com/shot.png"}},
		}},
	}})
	collectEvents(t, ch)

	block := gotBody.Messages[0].Content[1]
	if block.Type != "image" || block.Source == nil {
		t.Fatalf("expected an image block, got %+v", block)
	}
	if block.Source.Type != "url" || block.Source.URL != "https://example.com/shot.png" {
		t.Fatalf("a remote picture must be a url source, got %+v", block.Source)
	}
	if block.Source.Data != "" {
		t.Fatal("a remote picture must not be inlined")
	}
}

// A request whose content is ONE PICTURE and no words must not carry an empty
// text item. The PDF page transcriber sends exactly that shape (one image,
// nothing else), and a gateway rejected it with `missing text field in text
// item at index 0` — the empty `text` key was omitted from the JSON, so the
// item had no text at all.
func TestOpenAI_ImageOnlyRequestHasNoEmptyTextPart(t *testing.T) {
	var gotBody oaRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m", SupportsVision: true})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{
		{Role: RoleUser, Parts: []Part{
			{Image: &Image{MediaType: "image/png", Data: []byte{1, 2, 3}}},
		}},
	}})
	collectEvents(t, ch)

	parts, ok := gotBody.Messages[0].Content.([]any)
	if !ok {
		t.Fatalf("expected a part array, got %T", gotBody.Messages[0].Content)
	}
	if len(parts) != 1 {
		t.Fatalf("an image-only request must carry one part, got %d: %#v", len(parts), parts)
	}
	pm, _ := parts[0].(map[string]any)
	if pm["type"] != "image_url" {
		t.Fatalf("the only part must be the image, got %#v", pm)
	}
	if _, hasText := pm["text"]; hasText {
		t.Fatalf("an image part must not carry a text key: %#v", pm)
	}
}

// The words-plus-picture case must still keep its text item — the fix only
// drops the item when there is nothing to say.
func TestOpenAI_TextAndImageKeepsTheTextPart(t *testing.T) {
	var gotBody oaRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolOpenAI, BaseURL: srv.URL, Model: "m", SupportsVision: true})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{
		{Role: RoleUser, Parts: []Part{
			{Text: "look"},
			{Image: &Image{MediaType: "image/png", Data: []byte{1, 2, 3}}},
		}},
	}})
	collectEvents(t, ch)

	parts, ok := gotBody.Messages[0].Content.([]any)
	if !ok {
		t.Fatalf("expected a part array, got %T", gotBody.Messages[0].Content)
	}
	if len(parts) != 2 {
		t.Fatalf("expected text + image, got %d: %#v", len(parts), parts)
	}
	first, _ := parts[0].(map[string]any)
	if first["type"] != "text" || first["text"] != "look" {
		t.Fatalf("the text item must stay first and keep its words, got %#v", first)
	}
}

// The Anthropic side of the same shape: an image-only message must be one
// image block, not an image block plus an empty text block.
func TestAnthropic_ImageOnlyRequestHasNoEmptyTextBlock(t *testing.T) {
	var gotBody anRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer srv.Close()

	c, _ := New(Config{Protocol: ProtocolAnthropic, BaseURL: srv.URL, Model: "claude-x", SupportsVision: true})
	ch, _ := c.Stream(context.Background(), Request{Messages: []Message{
		{Role: RoleUser, Parts: []Part{
			{Image: &Image{MediaType: "image/png", Data: []byte{1, 2, 3}}},
		}},
	}})
	collectEvents(t, ch)

	blocks := gotBody.Messages[0].Content
	if len(blocks) != 1 {
		t.Fatalf("an image-only request must carry one block, got %d: %#v", len(blocks), blocks)
	}
	if blocks[0].Type != "image" {
		t.Fatalf("the only block must be the image, got %+v", blocks[0])
	}
}

// TestUsagePromptSize 钉住「上下文占用用的是提供方真实计费的 prompt 总量」。
//
// PromptTotal 是权威值；缺失时按两套协议的约定兜底——OpenAI 风格 input 已含
// 缓存部分，Anthropic 的 input 不含（要比缓存计数大才判成 OpenAI 风格）。
func TestUsagePromptSize(t *testing.T) {
	cases := []struct {
		name string
		u    Usage
		want int
	}{
		{"PromptTotal 优先", Usage{InputTokens: 10, CacheReadTokens: 5, PromptTotal: 42}, 42},
		{"OpenAI 风格：input 已含缓存", Usage{InputTokens: 100, CacheReadTokens: 60}, 100},
		{"Anthropic 风格：input 不含缓存", Usage{InputTokens: 10, CacheReadTokens: 60, CacheWriteTokens: 30}, 100},
		{"没有任何数据", Usage{}, 0},
		{"只有 input", Usage{InputTokens: 7}, 7},
		{"只有缓存", Usage{CacheReadTokens: 9}, 9},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.u.PromptSize(); got != tc.want {
				t.Fatalf("PromptSize() = %d, want %d", got, tc.want)
			}
		})
	}
}
