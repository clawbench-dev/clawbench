package pdftrans

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"clawbench/internal/agentcore/llm"
	"clawbench/internal/httpx"
	"clawbench/internal/model"
	"clawbench/internal/summarize"
)

// maxPageImageBytes bounds one uploaded page screenshot. A rendered A4 page at
// the resolution the client uses is a couple of megabytes; this only stops a
// hostile body from exhausting memory.
const maxPageImageBytes = 16 << 20

// pageTextTimeout is how long one page may take to transcribe. A vision call
// is slower than a text translation, but a page is small enough that a minute
// is plenty; the request context still cancels earlier if the user leaves.
const pageTextTimeout = 2 * time.Minute

// Errors the HTTP layer maps to user-facing messages.
var (
	ErrNoModel       = errors.New("pdf page text: no model configured")
	ErrNoVisionModel = errors.New("pdf page text: no vision-capable model configured")
	ErrVisionFailed  = errors.New("pdf page text: vision model call failed")
)

// pageTextSystemPrompt asks the model to transcribe a rendered page.
//
// Markdown is allowed (and asked for) because a scanned page is not a wall of
// prose: headings, lists, tables and code blocks all appear in it, and a
// transcription flattened to plain lines loses the structure the reader needs
// to make sense of the page. The prompt says what to mark up and, just as
// importantly, what not to: a model told "use Markdown" will happily invent
// headings and tables that are not in the picture.
const pageTextSystemPrompt = `You transcribe text from images of document pages.

Rules:
1. Output only the text visible in the image, in reading order — no explanation, preface, notes, or summary.
2. Use Markdown so the page keeps its structure: "##" for a heading, "-" or "1." for list items, pipe tables for tabular data, fenced code blocks for code, and **bold** where the page itself is bold. Use Markdown ONLY where the page shows that structure — never invent a heading or a table that is not in the image.
3. Preserve paragraph breaks. Do not add line breaks inside a sentence.
4. Keep numbers, formulas, code, proper nouns and punctuation exactly as they appear. Write formulas in plain text or LaTeX as the page shows them.
5. If the image contains no readable text, return an empty string.`

// ServePDFPageText handles POST /api/fs/pdf-page-text: transcribe one rendered
// PDF page image with a vision-capable model.
//
// The page has no extractable text layer (a scanned page), so the client
// renders the page to a PNG and uploads it. The returned text becomes that
// page's single block in the reading rail and is translated through the normal
// /api/ai/translate path — the same shape as a text page's paragraph.
func ServePDFPageText(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPageImageBytes+1<<20)
	if err := r.ParseMultipartForm(maxPageImageBytes); err != nil { //nolint:gosec // G120: MaxBytesReader above bounds the body
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLarge")
			return
		}
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	// ParseMultipartForm spills parts above maxMemory to temp files on disk and
	// net/http never removes them; without this a scanned book leaves one page
	// image per request in os.TempDir() until reboot.
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
			r.MultipartForm = nil
		}
	}()
	file, _, err := r.FormFile("image")
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, maxPageImageBytes+1))
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if len(data) == 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if len(data) > maxPageImageBytes {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLarge")
		return
	}
	mediaType := http.DetectContentType(data)
	switch mediaType {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "KBUnsupportedFile")
		return
	}

	text, err := recognizePageText(r.Context(), data, mediaType)
	if err != nil {
		writePDFPageTextError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"text": text})
}

func writePDFPageTextError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNoModel):
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TranslateNoModel")
	case errors.Is(err, ErrNoVisionModel):
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "PdfTransNeedVisionModel")
	default:
		slog.Warn("pdftrans: page text recognition failed", "err", err)
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadGateway, "TranslateFailed")
	}
}

// visionTarget is one resolved endpoint + model that can read images.
type visionTarget struct {
	protocol string
	// wireAPI is the provider's OpenAI wire setting ("responses" or "chat"),
	// forwarded so a provider that serves only /v1/responses is called there.
	wireAPI  string
	baseURL  string
	apiKey   string
	authMode string
	presetID string
	modelID  string
}

// resolveVisionTarget picks the model used to transcribe a page image.
//
// Priority (the decision in the design doc):
//  1. the helper model configured for the translate scene, when it can see
//     images;
//  2. otherwise the first configured provider model the catalog marks as
//     vision-capable.
//
// Failing to find one is an explicit error, never a silent text-only attempt:
// the panel shows "this page is an image — a model that can see images is
// needed" instead of an empty translation.
func resolveVisionTarget() (visionTarget, error) {
	configured := false

	cfg := model.ResolveHelperModelConfig(model.SummaryTaskTranslate)
	if baseURL, key, format, ok := cfg.SummaryEndpoint(); ok && baseURL != "" {
		configured = true
		protocol := summarize.ResolveFormat(baseURL, format)
		modelID := cfg.SummaryModel()
		helperProvider := cfg.SummaryProvider()
		if modelID != "" && model.ModelSupportsVisionForProvider(helperProvider, protocol, modelID) {
			target := visionTarget{
				protocol: protocol,
				baseURL:  baseURL,
				apiKey:   key,
				modelID:  modelID,
			}
			if helperProvider != nil {
				target.authMode = helperProvider.AuthMode
				target.presetID = helperProvider.PresetID
				target.wireAPI = helperProvider.WireAPI
			}
			return target, nil
		}
	}

	for _, p := range model.ListProviders() {
		if p == nil || p.BaseURL == "" {
			continue
		}
		configured = true
		protocol := strings.ToLower(strings.TrimSpace(p.Protocol))
		if protocol != model.ProviderProtocolOpenAI && protocol != model.ProviderProtocolAnthropic {
			continue
		}
		for _, id := range visionModelCandidates(p) {
			if model.ModelSupportsVisionForProvider(p, protocol, id) {
				return visionTarget{
					protocol: protocol,
					wireAPI:  p.WireAPI,
					baseURL:  p.BaseURL,
					apiKey:   p.APIKey,
					authMode: p.AuthMode,
					presetID: p.PresetID,
					modelID:  id,
				}, nil
			}
		}
	}

	if !configured {
		return visionTarget{}, ErrNoModel
	}
	return visionTarget{}, ErrNoVisionModel
}

// visionModelCandidates lists a provider's default model first, then the rest
// of its curated list without duplicates.
func visionModelCandidates(p *model.Provider) []string {
	var out []string
	seen := map[string]bool{}
	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, id)
	}
	add(p.DefaultModel)
	for _, id := range p.Models {
		add(id)
	}
	return out
}

// recognizePageText sends one page image to the resolved vision model and
// returns its transcription.
func recognizePageText(ctx context.Context, data []byte, mediaType string) (string, error) {
	target, err := resolveVisionTarget()
	if err != nil {
		return "", err
	}
	client, err := llm.New(llm.Config{
		Protocol:       target.protocol,
		WireAPI:        target.wireAPI,
		BaseURL:        target.baseURL,
		APIKey:         target.apiKey,
		AuthMode:       target.authMode,
		Model:          target.modelID,
		SupportsVision: true,
		PresetID:       target.presetID,
	})
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrVisionFailed, err)
	}

	callCtx, cancel := context.WithTimeout(ctx, pageTextTimeout)
	defer cancel()
	ch, err := client.Stream(callCtx, llm.Request{
		System: pageTextSystemPrompt,
		Messages: []llm.Message{{
			Role: llm.RoleUser,
			Parts: []llm.Part{{
				Image: &llm.Image{MediaType: mediaType, Data: data},
			}},
		}},
	})
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrVisionFailed, err)
	}

	var text strings.Builder
	truncated := false
	for ev := range ch {
		switch ev.Kind {
		case llm.KindText:
			text.WriteString(ev.Text)
		case llm.KindDone:
			if ev.Truncated {
				truncated = true
			}
		case llm.KindError:
			return "", fmt.Errorf("%w: %w", ErrVisionFailed, ev.Err)
		}
	}
	if truncated {
		return "", fmt.Errorf("%w: answer truncated", ErrVisionFailed)
	}
	// An empty answer means the page has no readable text; the client shows
	// its "no extractable text" note for that page instead of translating.
	return strings.TrimSpace(text.String()), nil
}
