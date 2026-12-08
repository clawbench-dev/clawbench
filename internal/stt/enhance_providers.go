package stt

// The capability matrix, in one place: it is the only thing the settings UI and
// the handler consult, so a new engine declares its support here instead of
// growing an `if provider == ...` at each call site.

// Enhancement: keywords travel with the session and the dialog context is
// accepted (verified against the live endpoint: keywords under
// transcription.keywords, context at the event's top-level extension).
func (p *DoubaoProvider) Enhancement() EnhancementSupport {
	return EnhancementSupport{Hotwords: HotwordsInline, Context: true, MaxHotwords: 5000, MaxContextRunes: 600}
}

// Enhancement: Whisper has no word list, but its `prompt` biases decoding, so
// both the context and the preferred spellings travel in that one field.
func (p *VLLMProvider) Enhancement() EnhancementSupport {
	// Whisper's prompt is ~224 tokens for the whole hint, so both the word list
	// and the context have to be short.
	return EnhancementSupport{Hotwords: HotwordsInline, Context: true, MaxHotwords: 30, MaxContextRunes: 200}
}

// Enhancement: Paraformer takes hotwords only through a vocabulary_id created
// in the console, and has no free-text context.
func (p *AlibabaProvider) Enhancement() EnhancementSupport {
	return EnhancementSupport{Hotwords: HotwordsTable}
}

// Enhancement: the realtime API takes hotwords only through a hotword_id
// created in the console, and has no free-text context.
func (p *TencentProvider) Enhancement() EnhancementSupport {
	return EnhancementSupport{Hotwords: HotwordsTable}
}
