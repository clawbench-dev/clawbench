package stt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestParseHotwords(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"", nil},
		{"  ", nil},
		{"ClawBench, ACP", []string{"ClawBench", "ACP"}},
		{"ClawBench，火山引擎；ACP\nAGENTS.md", []string{"ClawBench", "火山引擎", "ACP", "AGENTS.md"}},
		{" a ,, b ", []string{"a", "b"}},
	}
	for _, tc := range cases {
		got := ParseHotwords(tc.in)
		if len(got) != len(tc.want) {
			t.Fatalf("ParseHotwords(%q) = %v, want %v", tc.in, got, tc.want)
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Fatalf("ParseHotwords(%q) = %v, want %v", tc.in, got, tc.want)
			}
		}
	}
}

// TestEnhancementMatrix pins what each engine accepts. The handler sizes the
// hint from these budgets, so a wrong entry means a truncated prompt or a
// silently ignored list.
func TestEnhancementMatrix(t *testing.T) {
	doubao := NewDoubaoProvider("k", "").Enhancement()
	if doubao.Hotwords != HotwordsInline || !doubao.Context {
		t.Fatalf("doubao = %+v, want inline words and context", doubao)
	}
	if doubao.MaxHotwords < 1000 || doubao.MaxContextRunes < 400 {
		t.Errorf("doubao budgets = %+v, too small for the engine's limits", doubao)
	}

	whisper := NewVLLMProvider("http://localhost", "m", "", "zh").Enhancement()
	if whisper.Hotwords != HotwordsInline || !whisper.Context {
		t.Fatalf("whisper = %+v, want inline words and context", whisper)
	}
	if whisper.MaxContextRunes > 400 || whisper.MaxHotwords > 100 {
		t.Errorf("whisper budgets = %+v, larger than its 224-token prompt", whisper)
	}

	for name, sup := range map[string]EnhancementSupport{
		"alibaba": NewAlibabaProvider("k").Enhancement(),
		"tencent": NewTencentProvider("id", "key", "125").Enhancement(),
	} {
		if sup.Hotwords != HotwordsTable || sup.Context {
			t.Errorf("%s = %+v, want a table id and no context", name, sup)
		}
	}

	// An engine without the interface supports nothing.
	if sup := EnhancementOf(nil); sup.Hotwords != HotwordsUnsupported || sup.Context {
		t.Errorf("nil provider = %+v", sup)
	}
}

func TestWhisperPrompt(t *testing.T) {
	if got := whisperPrompt("", nil); got != "" {
		t.Fatalf("empty hint = %q", got)
	}
	got := whisperPrompt("我们在聊语音识别。", []string{"ClawBench", "ACP"})
	if !strings.Contains(got, "语音识别") || !strings.Contains(got, "ClawBench、ACP") {
		t.Fatalf("prompt = %q, want context then the words", got)
	}
	long := strings.Repeat("字", whisperPromptLimit+50)
	if n := len([]rune(whisperPrompt(long, nil))); n != whisperPromptLimit {
		t.Fatalf("long prompt kept %d runes, want %d", n, whisperPromptLimit)
	}
}

// TestVLLMTranscribeContextSendsPrompt covers the whole-file path: the hint has
// to reach the request, or "Whisper supports context" is a lie.
func TestVLLMTranscribeContextSendsPrompt(t *testing.T) {
	var prompt, model string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("parse multipart: %v", err)
		}
		prompt = r.FormValue("prompt")
		model = r.FormValue("model")
		_, _ = w.Write([]byte(`{"text":"你好"}`))
	}))
	defer srv.Close()

	p := NewVLLMProvider(srv.URL, "whisper-1", "", "zh")
	p.HTTPClient = srv.Client()

	text, err := p.TranscribeContext(context.Background(), strings.NewReader("audio"), "zh", StreamOptions{
		Context:  "项目背景",
		Hotwords: []string{"ClawBench"},
	})
	if err != nil {
		t.Fatalf("TranscribeContext: %v", err)
	}
	if text != "你好" || model != "whisper-1" {
		t.Fatalf("text = %q, model = %q", text, model)
	}
	if !strings.Contains(prompt, "项目背景") || !strings.Contains(prompt, "ClawBench") {
		t.Fatalf("prompt = %q, want context and words", prompt)
	}

	// Without a hint no prompt field is sent at all.
	prompt = "unset"
	if _, err := p.Transcribe(context.Background(), strings.NewReader("audio"), "zh"); err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if prompt != "" {
		t.Fatalf("plain Transcribe sent prompt %q", prompt)
	}
}

// TestAlibabaStreamSendsVocabularyID covers the table-based engine: the only
// hotword mechanism it has is the vocabulary id.
func TestAlibabaStreamSendsVocabularyID(t *testing.T) {
	runCh := make(chan alibabaTaskRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		ctx := context.Background()
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var run alibabaTaskRequest
		if err := json.Unmarshal(data, &run); err != nil {
			t.Errorf("decode run-task: %v", err)
			return
		}
		runCh <- run
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"header":{"event":"task-started"},"payload":{}}`))
		// Keep the socket open long enough for OpenStream to return.
		time.Sleep(200 * time.Millisecond)
	}))
	defer srv.Close()

	p := NewAlibabaProvider("sk-test")
	p.BaseURL = srv.URL
	p.HTTPClient = srv.Client()
	p.VocabularyID = "vocab-123"

	session, err := p.OpenStream(context.Background(), StreamOptions{SampleRate: 16000, Channels: 1, Bits: 16})
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	defer session.Close()

	select {
	case run := <-runCh:
		if run.Payload.Parameters.VocabularyID != "vocab-123" {
			t.Fatalf("vocabulary_id = %q, want vocab-123", run.Payload.Parameters.VocabularyID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("run-task was never sent")
	}
}

func TestTencentStreamURLSendsHotwordID(t *testing.T) {
	p := &TencentProvider{SecretID: "id", SecretKey: "key", HotwordID: "hw-1"}
	raw, err := p.streamURL("16k_zh", "1250000000")
	if err != nil {
		t.Fatalf("streamURL: %v", err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	if got := u.Query().Get("hotword_id"); got != "hw-1" {
		t.Fatalf("hotword_id = %q, want hw-1", got)
	}

	p.HotwordID = "  "
	raw, err = p.streamURL("16k_zh", "1250000000")
	if err != nil {
		t.Fatalf("streamURL: %v", err)
	}
	u, _ = url.Parse(raw)
	if _, ok := u.Query()["hotword_id"]; ok {
		t.Fatal("a blank hotword id must not be sent")
	}
}
