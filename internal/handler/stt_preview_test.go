package handler

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"clawbench/internal/stt"
)

// contextualProvider implements both optional interfaces the enhancement path
// looks for, so the hint is actually forwarded.
type contextualProvider struct {
	got stt.StreamOptions
}

func (p *contextualProvider) Transcribe(context.Context, io.Reader, string) (string, error) {
	return "plain", nil
}

func (p *contextualProvider) TranscribeContext(_ context.Context, _ io.Reader, _ string, opts stt.StreamOptions) (string, error) {
	p.got = opts
	return "with hint", nil
}

func (p *contextualProvider) Enhancement() stt.EnhancementSupport {
	return stt.EnhancementSupport{MaxHotwords: 10, MaxContextRunes: 100}
}

func TestTranscribeWithEnhancementForwardsTheHint(t *testing.T) {
	p := &contextualProvider{}
	text, err := transcribeWithEnhancement(context.Background(), p, strings.NewReader("x"), "zh",
		sttEnhancement{hotwords: []string{"热词"}, context: "上下文"})
	if err != nil || text != "with hint" {
		t.Fatalf("transcribe = %q, %v", text, err)
	}
	if len(p.got.Hotwords) != 1 || p.got.Context != "上下文" {
		t.Fatalf("hint = %+v, want the hotwords and context forwarded", p.got)
	}

	// A provider that only knows the plain path still works.
	plain := &fakeStreamProvider{session: &fakeStreamSession{}}
	if got, err := transcribeWithEnhancement(context.Background(), plain, strings.NewReader("x"), "zh", sttEnhancement{}); err != nil || got != "" {
		t.Fatalf("plain = %q, %v", got, err)
	}
}

func TestSTTEnhancementPreview(t *testing.T) {
	old := GetSTTProvider()
	defer SetSTTProvider(old)

	// No recogniser configured: the page is told so instead of showing an
	// empty list.
	SetSTTProvider(nil)
	if w := callHandler(STTEnhancementPreview, newRequest(t, http.MethodGet, "/api/stt/enhancement", nil)); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no provider = %d", w.Code)
	}

	// Only GET and POST are accepted.
	SetSTTProvider(&contextualProvider{})
	if w := callHandler(STTEnhancementPreview, newRequest(t, http.MethodPut, "/api/stt/enhancement", nil)); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("put = %d", w.Code)
	}
}
