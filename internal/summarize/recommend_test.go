package summarize

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewAISummarizer_EmptyBaseURL(t *testing.T) {
	s := NewAISummarizer(model.HelperModelConfig{})
	if s != nil {
		t.Fatalf("expected nil summarizer for empty base_url, got %T", s)
	}
}

func TestNewAISummarizer_FormatOpenAI(t *testing.T) {
	s := NewAISummarizer(model.HelperModelConfig{
		Format: "openai",
		Model:  "gpt-4o-mini",
		API:    model.APIConfig{BaseURL: "https://api.openai.com/v1/chat/completions", Key: "k"},
	})
	if _, ok := s.(*OpenAISummarizer); !ok {
		t.Fatalf("expected OpenAISummarizer for format=openai, got %T", s)
	}
}

func TestNewAISummarizer_FormatAnthropic(t *testing.T) {
	s := NewAISummarizer(model.HelperModelConfig{
		Format: "anthropic",
		Model:  "claude-3-haiku",
		API:    model.APIConfig{BaseURL: "https://api.anthropic.com/v1/messages", Key: "k"},
	})
	if _, ok := s.(*AnthropicSummarizer); !ok {
		t.Fatalf("expected AnthropicSummarizer for format=anthropic, got %T", s)
	}
}

// Regression for #786: with a provider bound and no model configured, the
// request must carry the provider's own default model instead of the
// summarizer's hardcoded last-resort name.
func TestNewAISummarizer_UsesProviderDefaultModel(t *testing.T) {
	var receivedReq anthropicRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&receivedReq))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(anthropicResponse{
			Content: []anthropicContentBlock{{Type: "text", Text: "总结。"}},
		})
	}))
	defer server.Close()

	pid := int64(46)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "GW", Protocol: model.ProviderProtocolAnthropic,
		BaseURL: server.URL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
		Models: []string{"claude-haiku-4-5", "claude-sonnet-4-5"}, DefaultModel: "claude-sonnet-4-5",
	}})
	t.Cleanup(func() { model.ReplaceProviders(nil) })

	s := NewAISummarizer(model.HelperModelConfig{ProviderID: &pid})
	require.NotNil(t, s)
	_, err := s.Summarize(context.Background(), "短文本", "zh")
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-4-5", receivedReq.Model)
}

func TestNewAISummarizer_AutoDetectFromURL(t *testing.T) {
	// Empty format + anthropic URL → AnthropicSummarizer
	s := NewAISummarizer(model.HelperModelConfig{
		API: model.APIConfig{BaseURL: "https://api.anthropic.com/v1/messages"},
	})
	if _, ok := s.(*AnthropicSummarizer); !ok {
		t.Fatalf("expected AnthropicSummarizer from URL auto-detect, got %T", s)
	}
	// Empty format + openai URL → OpenAISummarizer
	s2 := NewAISummarizer(model.HelperModelConfig{
		API: model.APIConfig{BaseURL: "https://api.openai.com/v1/chat/completions"},
	})
	if _, ok := s2.(*OpenAISummarizer); !ok {
		t.Fatalf("expected OpenAISummarizer from URL auto-detect, got %T", s2)
	}
}

func TestRecommendNextStep_UnsupportedBackend(t *testing.T) {
	// The "simple" summarizer does not expose DoRecommendPass → error.
	_, err := RecommendNextStep(context.Background(), NewSimple(), nil, nil, nil, "conclusion", "zh")
	if err == nil {
		t.Fatal("expected error for simple summarizer, got nil")
	}
	if !strings.Contains(err.Error(), "does not support") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestAskAboutContext_UnsupportedBackend(t *testing.T) {
	// The "simple" summarizer cannot answer one-shot questions.
	_, err := AskAboutContext(context.Background(), NewSimple(), "sys", "ctx", "q", 8192)
	if !errors.Is(err, ErrOneShotUnsupported) {
		t.Fatalf("expected ErrOneShotUnsupported, got: %v", err)
	}
}

// A caller's own cap is kept as given: it is neither replaced by a smaller
// default nor raised to the model's budget (see the below-budget case).
func TestAskAboutContext_OpenAIUsesGivenMaxTokens(t *testing.T) {
	var received openaiChatRequest
	sentinel := OutputBudgetForModel("", 0) + 1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"side answer"}}]}`))
	}))
	defer srv.Close()

	s := NewOpenAI(srv.URL, "key", "gpt-4o-mini")
	out, err := AskAboutContext(context.Background(), s, "sys", "compressed history", "why?", sentinel)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "side answer" {
		t.Fatalf("unexpected output: %q", out)
	}
	if received.MaxTokens != sentinel {
		t.Fatalf("expected the caller's max_tokens %d to be kept, got %d", sentinel, received.MaxTokens)
	}
	// system + stable context + question
	if len(received.Messages) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(received.Messages))
	}
	if received.Messages[1].Content != "compressed history" {
		t.Fatalf("stable context not sent as its own message: %+v", received.Messages)
	}
	if received.Messages[2].Content != "why?" {
		t.Fatalf("question not sent as the rolling tail: %+v", received.Messages)
	}
}

// A cap BELOW the model's budget must survive: /btw asks for 8192 and a
// user-configured minutes cap may be 1500, and the reasoning-model fix used to
// raise every request to the model's full budget — silently ignoring both, and
// turning a deliberately bounded request into a long one.
func TestAskAboutContext_ExplicitCapBelowModelBudgetIsKept(t *testing.T) {
	var received openaiChatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"side answer"}}]}`))
	}))
	defer srv.Close()

	s := NewOpenAI(srv.URL, "key", "gpt-4o-mini")
	require.Greater(t, OutputBudgetForModel("gpt-4o-mini", 0), 1500,
		"the test needs a model budget above the cap it asserts")
	_, err := AskAboutContext(context.Background(), s, "sys", "ctx", "why?", 1500)
	require.NoError(t, err)
	assert.Equal(t, 1500, received.MaxTokens)
}

// TestAskAboutContext_ZeroMaxTokensFallsBack guards that callers which do not
// care about the cap still get the recommendation default rather than 0 (which
// OpenAI-compatible endpoints reject).
func TestAskAboutContext_ZeroMaxTokensFallsBack(t *testing.T) {
	var received openaiChatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()

	s := NewOpenAI(srv.URL, "key", "gpt-4o-mini")
	if _, err := AskAboutContext(context.Background(), s, "sys", "", "q", 0); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Not 0: OpenAI-compatible endpoints reject max_tokens=0.
	if received.MaxTokens < recommendMaxTokens {
		t.Fatalf("expected at least %d, got %d", recommendMaxTokens, received.MaxTokens)
	}
}

// TestDoRecommendPass_KeepsRecommendTokens guards that routing the
// recommendation pass through the shared ask implementation did not change its
// output cap.
func TestDoRecommendPass_KeepsRecommendTokens(t *testing.T) {
	var received openaiChatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"next"}}]}`))
	}))
	defer srv.Close()

	s := NewOpenAI(srv.URL, "key", "gpt-4o-mini")
	if _, err := s.DoRecommendPass(context.Background(), "sys", "", "rolling"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// The recommendation pass must never go back to a thinking-sized budget.
	if received.MaxTokens < recommendMaxTokens {
		t.Fatalf("expected at least %d, got %d", recommendMaxTokens, received.MaxTokens)
	}
	if received.ReasoningEffort != reasoningEffortNone {
		t.Fatalf("expected reasoning_effort %q, got %q", reasoningEffortNone, received.ReasoningEffort)
	}
}

func TestBuildStableContext_ProjectAndCommands(t *testing.T) {
	out := buildStableContext(
		[]string{"run tests", "write doc"},
		[]string{"--- AGENTS.md ---\nBuild with ./build.sh"},
	)
	if !strings.Contains(out, "Project context") {
		t.Fatalf("expected project context section, got: %q", out)
	}
	if !strings.Contains(out, "AGENTS.md") || !strings.Contains(out, "./build.sh") {
		t.Fatalf("expected project context content, got: %q", out)
	}
	if !strings.Contains(out, "以下是我的常用指令") {
		t.Fatalf("expected quick commands section, got: %q", out)
	}
	if !strings.Contains(out, "run tests") {
		t.Fatalf("expected quick command, got: %q", out)
	}
}

func TestBuildStableContext_Empty(t *testing.T) {
	if out := buildStableContext(nil, nil); out != "" {
		t.Fatalf("expected empty stable context when nothing provided, got: %q", out)
	}
}

func TestBuildRollingContext_ConversationAndConclusion(t *testing.T) {
	out := buildRollingContext([]string{"user msg 1", "user msg 2"}, "the conclusion")
	if !strings.Contains(out, "Recent conversation") {
		t.Fatalf("expected conversation section, got: %q", out)
	}
	if !strings.Contains(out, "1. user msg 1") || !strings.Contains(out, "2. user msg 2") {
		t.Fatalf("expected chronological conversation, got: %q", out)
	}
	if !strings.Contains(out, "Assistant's latest conclusion:") || !strings.Contains(out, "the conclusion") {
		t.Fatalf("expected conclusion section, got: %q", out)
	}
}

func TestBuildRollingContext_NoConversation(t *testing.T) {
	out := buildRollingContext(nil, "conclusion only")
	if strings.Contains(out, "Recent conversation") {
		t.Fatalf("empty conversation should be omitted, got: %q", out)
	}
	if !strings.Contains(out, "conclusion only") {
		t.Fatalf("conclusion missing, got: %q", out)
	}
}

// TestRecommendNextStepPrompt_NoClarifyFallback guards the removal of the old
// "no reasonable next step" fallback requirement. The recommendation must always
// propose a concrete next step and never defer to a clarifying question.
func TestRecommendNextStepPrompt_NoClarifyFallback(t *testing.T) {
	if strings.Contains(recommendNextStepPrompt, "no reasonable next step") {
		t.Fatalf("prompt must not contain the clarify-fallback requirement, got: %q", recommendNextStepPrompt)
	}
	if strings.Contains(recommendNextStepPrompt, "inviting the user to clarify") {
		t.Fatalf("prompt must not contain the clarify-fallback requirement, got: %q", recommendNextStepPrompt)
	}
	if !strings.Contains(recommendNextStepPrompt, "exactly ONE concise next step") {
		t.Fatalf("prompt must still require exactly one next step, got: %q", recommendNextStepPrompt)
	}
}

// TestRecommendNextStepPrompt_NoUserQuestion guards that the recommendation is
// phrased as the user's next message to the AI, not a question back to the user.
func TestRecommendNextStepPrompt_NoUserQuestion(t *testing.T) {
	if !strings.Contains(recommendNextStepPrompt, "never ask the user a question") {
		t.Fatalf("prompt must instruct not to ask the user a question, got: %q", recommendNextStepPrompt)
	}
}

// TestRecommendNextStepPrompt_KeepCommandOriginal guards that a recommended
// quick command preserves its original command text so the user can use it as-is.
func TestRecommendNextStepPrompt_KeepCommandOriginal(t *testing.T) {
	if !strings.Contains(recommendNextStepPrompt, "keeping its original command text") {
		t.Fatalf("prompt must instruct keeping the quick command's original text, got: %q", recommendNextStepPrompt)
	}
}

func TestRecommendNextStep_OpenAI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"Continue by running the tests."}}]}`))
	}))
	defer srv.Close()

	s := NewOpenAI(srv.URL, "key", "gpt-4o-mini")
	out, err := RecommendNextStep(context.Background(), s, []string{"please fix tests"}, nil, nil, "The build passed.", "zh")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "Continue by running the tests." {
		t.Fatalf("unexpected output: %q", out)
	}
}

func TestRecommendNextStep_Anthropic(t *testing.T) {
	var capturedBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "key" {
			t.Errorf("unexpected auth header: %q", r.Header.Get("x-api-key"))
		}
		body, _ := io.ReadAll(r.Body)
		capturedBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"Ask a clarifying question."}]}`))
	}))
	defer srv.Close()

	s := NewAnthropic(srv.URL, "key", "claude-3-haiku")
	// Stable prefix above the cache threshold so cache_control is attached.
	stable := strings.Repeat("project context rule\n", 200)
	out, err := RecommendNextStep(context.Background(), s, []string{"summarize this"}, nil, []string{stable}, "Done.", "en")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "Ask a clarifying question." {
		t.Fatalf("unexpected output: %q", out)
	}
	if !strings.Contains(capturedBody, `"cache_control":{"type":"ephemeral"}`) {
		t.Fatalf("expected cache_control on stable prefix, got body: %s", capturedBody)
	}
	if !strings.Contains(capturedBody, "project context rule") {
		t.Fatalf("expected stable prefix in request body, got: %s", capturedBody)
	}
	if !strings.Contains(capturedBody, "summarize this") {
		t.Fatalf("expected rolling conversation in request body, got: %s", capturedBody)
	}
}

func TestRecommendNextStep_AnthropicSmallStableNoCache(t *testing.T) {
	var capturedBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		capturedBody = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"ok"}]}`))
	}))
	defer srv.Close()

	s := NewAnthropic(srv.URL, "key", "claude-3-haiku")
	_, err := RecommendNextStep(context.Background(), s, []string{"x"}, nil, []string{"tiny"}, "Done.", "en")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(capturedBody, "cache_control") {
		t.Fatalf("small stable prefix must not enable caching, got body: %s", capturedBody)
	}
}

func TestRecommendNextStep_APIFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	s := NewOpenAI(srv.URL, "bad", "gpt-4o-mini")
	_, err := RecommendNextStep(context.Background(), s, nil, nil, nil, "text", "zh")
	if err == nil {
		t.Fatal("expected error on API failure, got nil")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unexpected deadline error: %v", err)
	}
}

// stubSummarizer answers AskAboutContext and, optionally, the detailed call.
type stubSummarizer struct {
	text      string
	truncated bool
	err       error
	detailed  bool
	gotMax    int
}

func (s *stubSummarizer) Summarize(context.Context, string, string) (string, error) {
	return s.text, s.err
}

func (s *stubSummarizer) AskAboutContext(_ context.Context, _, _, _, _ string, _ int) (string, error) {
	return s.text, s.err
}

func (s *stubSummarizer) DoAskPassDetailed(_ context.Context, _, _, _ string, maxTokens int) (string, bool, error) {
	s.gotMax = maxTokens
	return s.text, s.truncated, s.err
}

// plainSummarizer implements only AskAboutContext (no detailed variant), which
// is what every non-OpenAI/Anthropic backend looks like.
type plainSummarizer struct{ text string }

func (s *plainSummarizer) Summarize(context.Context, string, string) (string, error) {
	return s.text, nil
}

func (s *plainSummarizer) DoAskPass(context.Context, string, string, string, int) (string, error) {
	return s.text, nil
}

// A backend that cannot report the finish reason keeps the old behavior: the
// text comes back even though truncation cannot be detected.
func TestAskAboutContextLossless_FallsBackForPlainSummarizer(t *testing.T) {
	s := &plainSummarizer{text: "answer"}
	got, err := AskAboutContextLossless(context.Background(), s, "sys", "ctx", "q", 100)
	require.NoError(t, err)
	assert.Equal(t, "answer", got)
}

// A truncated reply is an error: the caller asked for lossless output.
func TestAskAboutContextLossless_TruncatedIsError(t *testing.T) {
	s := &stubSummarizer{text: "half", truncated: true, detailed: true}
	_, err := AskAboutContextLossless(context.Background(), s, "sys", "ctx", "q", 8000)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrOutputTruncated)
	assert.Contains(t, err.Error(), "8000")
}

// A zero budget means the default, not "unlimited".
func TestAskAboutContextLossless_DefaultBudget(t *testing.T) {
	s := &stubSummarizer{text: "ok", detailed: true}
	got, err := AskAboutContextLossless(context.Background(), s, "sys", "ctx", "q", 0)
	require.NoError(t, err)
	assert.Equal(t, "ok", got)
	assert.Equal(t, recommendMaxTokens, s.gotMax)
}

// Errors from the backend pass through unchanged.
func TestAskAboutContextLossless_PropagatesError(t *testing.T) {
	boom := errors.New("boom")
	s := &stubSummarizer{err: boom, detailed: true}
	_, err := AskAboutContextLossless(context.Background(), s, "sys", "ctx", "q", 10)
	require.ErrorIs(t, err, boom)
}
