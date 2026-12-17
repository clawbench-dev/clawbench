package model

import "testing"

// TestActiveAccessors covers the shared helpers that read "the selected
// engine's" language and streaming flag.
func TestActiveAccessors(t *testing.T) {
	cfg := STTConfig{
		Provider: "doubao",
		VLLM:     STTEngineConfig{Language: "en"},
		Doubao:   STTDoubaoConfig{Streaming: false},
		Alibaba:  STTAlibabaConfig{Language: "ja", Streaming: true},
	}
	if got := cfg.ActiveLanguage(); got != "" {
		t.Errorf("doubao ActiveLanguage = %q, want empty (auto-detect)", got)
	}
	if cfg.ActiveStreaming() {
		t.Error("doubao ActiveStreaming = true, want false")
	}

	cfg.Provider = "alibaba"
	if got := cfg.ActiveLanguage(); got != "ja" {
		t.Errorf("alibaba ActiveLanguage = %q, want ja", got)
	}
	if !cfg.ActiveStreaming() {
		t.Error("alibaba ActiveStreaming = false, want true")
	}

	cfg.Tencent = STTTencentConfig{Streaming: true}
	cfg.Provider = "tencent"
	if got := cfg.ActiveLanguage(); got != "" {
		t.Errorf("tencent ActiveLanguage = %q, want empty (the model name carries the language)", got)
	}
	if !cfg.ActiveStreaming() {
		t.Error("tencent ActiveStreaming = false, want true")
	}

	cfg.Provider = "vllm"
	if got := cfg.ActiveLanguage(); got != "en" {
		t.Errorf("vllm ActiveLanguage = %q, want en", got)
	}
	// The OpenAI-compatible engine cannot decode live PCM, so it has no
	// streaming switch and never reports streaming.
	if cfg.ActiveStreaming() {
		t.Error("vllm ActiveStreaming = true, want false")
	}

	// An unset provider means "not configured": there is no engine to tell a
	// language to, and no vLLM endpoint hiding behind an empty value.
	cfg.Provider = ""
	if got := cfg.ActiveLanguage(); got != "" {
		t.Errorf("unconfigured ActiveLanguage = %q, want empty", got)
	}
	if cfg.ActiveStreaming() {
		t.Error("unconfigured ActiveStreaming = true, want false")
	}
}

// TestActiveEndWindowMs pins which engine's window the relay pads. A wrong
// answer here means the wrong amount of silence — or none at all — before the
// engine is told the audio is over, which drops the last sentence.
func TestActiveEndWindowMs(t *testing.T) {
	var c STTConfig
	c.Doubao.EndWindowSize = 800
	c.Alibaba.EndWindowSize = 700
	c.Tencent.EndWindowSize = 1000

	for _, tc := range []struct {
		provider string
		want     int
	}{
		{"doubao", 800},
		{"alibaba", 700},
		{"tencent", 1000},
		{"vllm", 0},
		{"", 0},
	} {
		c.Provider = tc.provider
		if got := c.ActiveEndWindowMs(); got != tc.want {
			t.Errorf("ActiveEndWindowMs(%q) = %d, want %d", tc.provider, got, tc.want)
		}
	}
}
