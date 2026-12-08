package stt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// VLLMProvider calls an OpenAI-compatible /v1/audio/transcriptions endpoint
// (vLLM Whisper server). Supports streaming and non-streaming at the handler
// layer; this provider only transcribes a single audio segment.
type VLLMProvider struct {
	BaseURL  string // e.g. "http://localhost:8000" or ".../v1"
	Model    string // recognition model, e.g. "openai/whisper-large-v3"
	APIKey   string // bearer token (may be empty for local servers)
	Language string // language code (e.g. "zh")
	// Filename is the multipart filename sent to the server; empty means
	// "recording.webm". Some gateways pick the decoder from the extension, so a
	// caller uploading a different container must say so.
	Filename   string
	HTTPClient *http.Client // injectable for tests
}

// APIError is a non-2xx answer from the transcription endpoint. It is exported
// so callers can tell an auth failure from a missing model without matching on
// the message text.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("stt: API returned status %d: %s", e.Status, e.Body)
}

// NewVLLMProvider creates a VLLM STT provider.
// baseURL is the OpenAI-compatible API root (with or without trailing "/v1").
func NewVLLMProvider(baseURL, model, apiKey, language string) *VLLMProvider {
	return &VLLMProvider{
		BaseURL:  strings.TrimRight(baseURL, "/"),
		Model:    model,
		APIKey:   apiKey,
		Language: language,
		HTTPClient: &http.Client{
			Timeout: 60 * time.Second,
		},
	}
}

// whisperPromptLimit bounds the hint. Whisper keeps about 224 tokens of
// prompt; a Chinese character is roughly one token, so this is deliberately
// conservative — the beginning of the list is the part that survives.
const whisperPromptLimit = 400

// whisperPrompt joins the dialog context and the preferred spellings into one
// prompt. The words go last: a truncated prompt keeps the context, and the
// list is ordered by importance already.
func whisperPrompt(contextText string, hotwords []string) string {
	parts := make([]string, 0, 2)
	if c := strings.TrimSpace(contextText); c != "" {
		parts = append(parts, c)
	}
	if len(hotwords) > 0 {
		parts = append(parts, strings.Join(hotwords, "、"))
	}
	prompt := strings.Join(parts, "\n")
	runes := []rune(prompt)
	if len(runes) > whisperPromptLimit {
		prompt = string(runes[:whisperPromptLimit])
	}
	return strings.TrimSpace(prompt)
}

// openaiTranscribeResponse is the OpenAI-compatible transcription response.
type openaiTranscribeResponse struct {
	Text string `json:"text"`
}

// transcriptionEndpointPath is the OpenAI-compatible transcription path.
const transcriptionEndpointPath = "/v1/audio/transcriptions"

// transcriptionsURL builds the full endpoint URL from BaseURL.
func (p *VLLMProvider) transcriptionsURL() string {
	return buildSTTEndpointURL(p.BaseURL, transcriptionEndpointPath)
}

// buildSTTEndpointURL appends defaultPath to baseURL, avoiding duplication
// when baseURL already contains the "/v1" prefix.
func buildSTTEndpointURL(baseURL, defaultPath string) string {
	u := strings.TrimRight(baseURL, "/")
	segments := strings.Split(strings.TrimLeft(defaultPath, "/"), "/")
	if strings.HasSuffix(u, "/"+segments[0]) {
		return u + "/" + strings.Join(segments[1:], "/")
	}
	return u + defaultPath
}

// Transcribe recognizes speech from audioReader and returns the text.
func (p *VLLMProvider) Transcribe(ctx context.Context, audioReader io.Reader, language string) (string, error) {
	return p.TranscribeContext(ctx, audioReader, language, StreamOptions{})
}

// TranscribeContext is Transcribe plus the recognition hint.
//
// Whisper has no hotword list; it has a free-text prompt that biases decoding.
// Context and the project's own spellings therefore travel together in one
// `prompt` field. It is a hint, not a constraint: a long prompt is truncated by
// the model, so the list is capped here.
func (p *VLLMProvider) TranscribeContext(ctx context.Context, audioReader io.Reader, language string, opts StreamOptions) (string, error) {
	lang := p.Language
	if language != "" {
		lang = language
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	filename := p.Filename
	if filename == "" {
		filename = "recording.webm"
	}
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return "", fmt.Errorf("stt: create form file: %w", err)
	}
	if _, err = io.Copy(part, audioReader); err != nil {
		return "", fmt.Errorf("stt: write audio: %w", err)
	}
	if err = writer.WriteField("model", p.Model); err != nil {
		return "", fmt.Errorf("stt: write model field: %w", err)
	}
	if lang != "" {
		_ = writer.WriteField("language", lang)
	}
	if prompt := whisperPrompt(opts.Context, opts.Hotwords); prompt != "" {
		_ = writer.WriteField("prompt", prompt)
	}
	if err = writer.Close(); err != nil {
		return "", fmt.Errorf("stt: close multipart: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.transcriptionsURL(), &body)
	if err != nil {
		return "", fmt.Errorf("stt: create request: %w", err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if p.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.APIKey)
	}

	client := p.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("stt: request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return "", &APIError{Status: resp.StatusCode, Body: string(respBody)}
	}

	var transResp openaiTranscribeResponse
	if err := json.NewDecoder(resp.Body).Decode(&transResp); err != nil {
		return "", fmt.Errorf("stt: decode response: %w", err)
	}

	return transResp.Text, nil
}
