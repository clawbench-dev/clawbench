package model

// Per-engine STT configuration: shared accessors.
//
// Credentials and engine-specific knobs live in `stt.vllm`, `stt.doubao`,
// `stt.alibaba` and `stt.tencent` — each engine keeps its own, so switching the
// engine no longer overwrites the previous one's key, endpoint and options.

// ActiveLanguage is the language code the selected engine should be told.
//
// Doubao auto-detects and has no language setting, and Tencent encodes the
// language in the engine model name, so both return "".
func (c STTConfig) ActiveLanguage() string {
	switch c.Provider {
	case "", "doubao", "tencent":
		return ""
	case "alibaba":
		return c.Alibaba.Language
	default:
		return c.VLLM.Language
	}
}

// ActiveStreaming reports whether the selected engine uses live streaming.
//
// The vLLM/OpenAI-compatible engine has no switch: it cannot decode live PCM,
// so its dictation path always uploads one finished recording.
func (c STTConfig) ActiveStreaming() bool {
	switch c.Provider {
	case "doubao":
		return c.Doubao.Streaming
	case "alibaba":
		return c.Alibaba.Streaming
	case "tencent":
		return c.Tencent.Streaming
	default:
		return false
	}
}

// ActiveEndWindowMs is the trailing silence the selected engine needs before it
// closes a sentence, in milliseconds. 0 for engines that have no such window.
//
// The relay hands the engine this much silence before telling it the audio is
// over. A stream that ends inside the window loses that sentence whole — not
// just its last character — and no intermediate result ever carries it.
func (c STTConfig) ActiveEndWindowMs() int {
	switch c.Provider {
	case "doubao":
		return c.Doubao.EndWindowSize
	case "alibaba":
		return c.Alibaba.EndWindowSize
	case "tencent":
		return c.Tencent.EndWindowSize
	default:
		return 0
	}
}
