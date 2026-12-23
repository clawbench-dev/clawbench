package pdftrans

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/handlertest"
	"clawbench/internal/kb"
	"clawbench/internal/model"
	"clawbench/internal/plugins"

	"github.com/stretchr/testify/require"
)

// tinyPNG is just enough bytes for http.DetectContentType to recognize a PNG;
// the fake vision endpoint never decodes it.
var tinyPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde")

func multipartPageRequest(t *testing.T, field string, data []byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if field != "" {
		part, err := mw.CreateFormFile(field, "page-1.png")
		require.NoError(t, err)
		_, err = part.Write(data)
		require.NoError(t, err)
	}
	require.NoError(t, mw.Close())
	req := httptest.NewRequest(http.MethodPost, "/api/fs/pdf-page-text", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

// withVisionSetup installs a clean helper-model/provider/catalog state for the
// test and restores all three globals on teardown.
func withVisionSetup(t *testing.T, helperURL, helperModel string, vision bool) {
	t.Helper()
	prevCfg := model.ConfigInstance
	prevProviders := model.ListProviders()
	prevCatalog := model.CatalogSnapshot()
	t.Cleanup(func() {
		model.ConfigInstance = prevCfg
		model.ReplaceProviders(prevProviders)
		model.ReplaceCatalog(prevCatalog)
	})

	model.ConfigInstance = model.Config{}
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolOpenAI,
		// Every fake endpoint in this file speaks chat completions; a provider
		// that names no wire API is called on the Responses endpoint instead.
		WireAPI: model.ProviderWireChat,
		BaseURL: helperURL, APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ConfigInstance.HelperModel.Model = helperModel
	if helperModel != "" {
		model.ReplaceCatalog(&model.Catalog{Providers: map[string]model.CatalogProvider{
			"test": {
				ID:       "test",
				Protocol: "openai",
				Models:   []model.CatalogModel{{ID: helperModel, Vision: vision}},
			},
		}})
	} else {
		model.ReplaceCatalog(nil)
	}
}

func openAISSE(t *testing.T, text string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		frame, err := json.Marshal(map[string]any{
			"choices": []map[string]any{{"delta": map[string]any{"content": text}}},
		})
		require.NoError(t, err)
		_, _ = io.WriteString(w, "data: "+string(frame)+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestServePDFPageText_TranscribesWithVisionHelperModel(t *testing.T) {
	var sawImage bool
	var system string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sawImage = strings.Contains(string(raw), "data:image/png;base64,")
		// 系统提示词随请求发出：抓下来断言它要求了 Markdown 排版。
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		if json.Unmarshal(raw, &body) == nil && len(body.Messages) > 0 {
			if s, ok := body.Messages[0].Content.(string); ok {
				system = s
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Attention Is All You Need\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	withVisionSetup(t, srv.URL, "vision-model", true)

	w := handlertestCall(ServePDFPageText, multipartPageRequest(t, "image", tinyPNG))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp struct {
		Text string `json:"text"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, "Attention Is All You Need", resp.Text)
	require.True(t, sawImage, "the model call must carry the page image")
	// 提示词必须让模型用 Markdown 排版（标题/列表/表格），否则认出来的页面
	// 是一坨平铺的文字，译文栏也没法渲染结构。断言的是一整句要求，不是
	// 单独的 "Markdown" 一词——同一段里还有「只在页面确实有结构时才用」的
	// 那句限制，只查单词会让删掉要求的改动照样通过。
	require.Contains(t, system, "Use Markdown so the page keeps its structure",
		"the transcription prompt must ask for Markdown")
	require.Contains(t, system, `"##" for a heading`)
	require.Contains(t, system, "pipe tables")
}

func TestServePDFPageText_HelperTextOnlyFallsBackToProviderVisionModel(t *testing.T) {
	helper := openAISSE(t, "should not be called")
	vision := openAISSE(t, "provider ocr text")
	withVisionSetup(t, helper.URL, "text-only-model", false)

	pid := int64(7)
	model.ReplaceProviders([]*model.Provider{{
		ID:           pid,
		Name:         "Vision Provider",
		Protocol:     model.ProviderProtocolOpenAI,
		WireAPI:      model.ProviderWireChat,
		BaseURL:      vision.URL,
		APIKey:       "k",
		AuthMode:     model.ProviderAuthAuto,
		Models:       []string{"text-only-model", "provider-vision"},
		DefaultModel: "text-only-model",
	}})
	model.ReplaceCatalog(&model.Catalog{Providers: map[string]model.CatalogProvider{
		"test": {
			ID:       "test",
			Protocol: "openai",
			Models: []model.CatalogModel{
				{ID: "text-only-model"},
				{ID: "provider-vision", Vision: true},
			},
		},
	}})

	w := handlertestCall(ServePDFPageText, multipartPageRequest(t, "image", tinyPNG))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "provider ocr text")
}

func TestServePDFPageText_NoModelConfigured(t *testing.T) {
	withVisionSetup(t, "", "", false)

	w := handlertestCall(ServePDFPageText, multipartPageRequest(t, "image", tinyPNG))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "TranslateNoModel")
}

func TestServePDFPageText_NoVisionModelConfigured(t *testing.T) {
	withVisionSetup(t, "https://example.invalid/v1", "text-only-model", false)

	w := handlertestCall(ServePDFPageText, multipartPageRequest(t, "image", tinyPNG))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "PdfTransNeedVisionModel")
}

func TestServePDFPageText_RejectsMissingImage(t *testing.T) {
	withVisionSetup(t, "", "", false)
	w := handlertestCall(ServePDFPageText, multipartPageRequest(t, "", nil))
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestServePDFPageText_RejectsNonImage(t *testing.T) {
	withVisionSetup(t, "", "", false)
	w := handlertestCall(ServePDFPageText, multipartPageRequest(t, "image", []byte("not an image")))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "KBUnsupportedFile")
}

func TestServePDFPageText_RejectsGet(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/fs/pdf-page-text", http.NoBody)
	w := handlertestCall(ServePDFPageText, req)
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func handlertestCall(handler http.HandlerFunc, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	handler(w, req)
	return w
}

// TestServePDFPageText_CleansUpTempFiles pins that the multipart parts
// ParseMultipartForm spilled to disk are removed when the handler returns:
// net/http never deletes them, so without RemoveAll every scanned page would
// leave a file in os.TempDir() for the life of the process.
func TestServePDFPageText_CleansUpTempFiles(t *testing.T) {
	// A file part at the 16MB limit is larger than ParseMultipartForm's
	// in-memory budget, so it spills to a temp file; the upload is then
	// rejected (the multipart envelope pushes the body past MaxBytesReader or
	// the read limit trips) — cleanup must run on that path too.
	big := append(append([]byte{}, tinyPNG...), bytes.Repeat([]byte("A"), maxPageImageBytes+1024)...)
	req := multipartPageRequest(t, "image", big)
	withVisionSetup(t, "", "", false)

	w := handlertestCall(ServePDFPageText, req)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	// The handler must have removed the spilled temp files and dropped the
	// form (RemoveAll clears the file maps in place); net/http would otherwise
	// leave them in os.TempDir() until process exit.
	if req.MultipartForm != nil {
		require.Empty(t, req.MultipartForm.File, "spilled temp files must be removed before the handler returns")
	}
}

func TestServePDFPageText_RejectsBadMultipart(t *testing.T) {
	withVisionSetup(t, "", "", false)
	req := httptest.NewRequest(http.MethodPost, "/api/fs/pdf-page-text", strings.NewReader("not multipart"))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=xyz")
	w := handlertestCall(ServePDFPageText, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "InvalidRequestBody")
}

func TestServePDFPageText_RejectsEmptyImage(t *testing.T) {
	withVisionSetup(t, "", "", false)
	w := handlertestCall(ServePDFPageText, multipartPageRequest(t, "image", nil))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "InvalidRequestBody")
}

func TestServePDFPageText_VisionFailureIsBadGateway(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"upstream exploded"}`, http.StatusInternalServerError)
	}))
	defer srv.Close()
	withVisionSetup(t, srv.URL, "vision-model", true)

	w := handlertestCall(ServePDFPageText, multipartPageRequest(t, "image", tinyPNG))
	require.Equal(t, http.StatusBadGateway, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "TranslateFailed")
}

func TestResolveVisionTarget_PrefersHelperThenProvider(t *testing.T) {
	helper := openAISSE(t, "helper")
	withVisionSetup(t, helper.URL, "helper-vision", true)
	// A second provider row exists too, but the helper model's provider wins.
	model.ReplaceProviders([]*model.Provider{
		{
			ID: 1, Name: "Helper", Protocol: model.ProviderProtocolOpenAI,
			BaseURL: helper.URL, APIKey: "k", Models: []string{"helper-vision"},
		},
		{
			ID: 2, Name: "P", Protocol: model.ProviderProtocolOpenAI,
			BaseURL: "https://provider.invalid/v1", APIKey: "k",
			Models: []string{"provider-vision"},
		},
	})
	pid := int64(1)
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ReplaceCatalog(&model.Catalog{Providers: map[string]model.CatalogProvider{
		"test": {ID: "test", Protocol: "openai", Models: []model.CatalogModel{
			{ID: "helper-vision", Vision: true},
			{ID: "provider-vision", Vision: true},
		}},
	}})
	target, err := resolveVisionTarget()
	require.NoError(t, err)
	require.Equal(t, helper.URL, target.baseURL)
	require.Equal(t, "helper-vision", target.modelID)
}

func TestResolveVisionTarget_AnthropicHelperWins(t *testing.T) {
	// Helper on an Anthropic endpoint is a valid vision target too.
	withVisionSetup(t, "https://anthropic.invalid/v1", "claude-vision", true)
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolAnthropic,
		BaseURL: "https://anthropic.example/v1", APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	model.ReplaceCatalog(&model.Catalog{Providers: map[string]model.CatalogProvider{
		"test": {ID: "test", Protocol: "anthropic", Models: []model.CatalogModel{
			{ID: "claude-vision", Vision: true},
		}},
	}})
	target, err := resolveVisionTarget()
	require.NoError(t, err)
	require.Equal(t, "anthropic", target.protocol)
	require.Equal(t, "claude-vision", target.modelID)
}

func TestResolveVisionTarget_ProviderFallbackSkipsNonVisionAndUnsupported(t *testing.T) {
	withVisionSetup(t, "", "", false)
	model.ReplaceProviders([]*model.Provider{
		{ID: 1, Name: "A Gemini", Protocol: "gemini", BaseURL: "https://gemini.invalid", Models: []string{"gemini-pro"}},
		{ID: 2, Name: "B Text", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://text.invalid", Models: []string{"text-1"}},
		{ID: 3, Name: "C Vision", Protocol: model.ProviderProtocolAnthropic, BaseURL: "https://vision.invalid", DefaultModel: "claude-vision", Models: []string{"claude-vision"}},
	})
	// The catalog keys by protocol: a provider only matches models published
	// under its own wire format.
	model.ReplaceCatalog(&model.Catalog{Providers: map[string]model.CatalogProvider{
		"gemini":    {ID: "gemini", Protocol: "gemini", Models: []model.CatalogModel{{ID: "gemini-pro", Vision: true}}},
		"openai":    {ID: "openai", Protocol: "openai", Models: []model.CatalogModel{{ID: "text-1"}}},
		"anthropic": {ID: "anthropic", Protocol: "anthropic", Models: []model.CatalogModel{{ID: "claude-vision", Vision: true}}},
	}})
	target, err := resolveVisionTarget()
	require.NoError(t, err)
	require.Equal(t, "https://vision.invalid", target.baseURL)
	require.Equal(t, "claude-vision", target.modelID)
	require.Equal(t, "anthropic", target.protocol)
}

func TestResolveVisionTarget_NoModelWhenNothingConfigured(t *testing.T) {
	withVisionSetup(t, "", "", false)
	_, err := resolveVisionTarget()
	require.ErrorIs(t, err, ErrNoModel)
}

func TestResolveVisionTarget_NoVisionWhenOnlyTextModels(t *testing.T) {
	withVisionSetup(t, "https://helper.invalid", "text-only", false)
	model.ReplaceProviders([]*model.Provider{{
		ID: 2, Name: "B Text", Protocol: model.ProviderProtocolOpenAI, BaseURL: "https://text.invalid", Models: []string{"text-1"},
	}})
	model.ReplaceCatalog(&model.Catalog{Providers: map[string]model.CatalogProvider{
		"test": {ID: "test", Protocol: "openai", Models: []model.CatalogModel{{ID: "text-1"}}},
	}})
	_, err := resolveVisionTarget()
	require.ErrorIs(t, err, ErrNoVisionModel)
}

func TestWritePDFPageTextError_MapsEveryReason(t *testing.T) {
	cases := []struct {
		err  error
		code int
		key  string
	}{
		{ErrNoModel, http.StatusBadRequest, "TranslateNoModel"},
		{ErrNoVisionModel, http.StatusBadRequest, "PdfTransNeedVisionModel"},
		{ErrVisionFailed, http.StatusBadGateway, "TranslateFailed"},
		{errors.New("other"), http.StatusBadGateway, "TranslateFailed"},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/fs/pdf-page-text", http.NoBody)
		writePDFPageTextError(w, r, c.err)
		require.Equal(t, c.code, w.Code, c.err.Error())
		require.Contains(t, w.Body.String(), c.key, c.err.Error())
	}
}

func TestRecognizePageText_NoTargetIsReported(t *testing.T) {
	withVisionSetup(t, "", "", false)
	_, err := recognizePageText(context.Background(), tinyPNG, "image/png")
	require.ErrorIs(t, err, ErrNoModel)
}

func TestRecognizePageText_UnsupportedProtocolIsNoVisionModel(t *testing.T) {
	// A provider speaking a protocol the vision client cannot use is skipped
	// while resolving the target, so the answer is "no vision model" rather
	// than a failed call.
	withVisionSetup(t, "https://helper.invalid", "vision-model", true)
	pid := int64(1)
	model.ReplaceProviders([]*model.Provider{{
		ID: pid, Name: "Test", Protocol: model.ProviderProtocolGemini,
		BaseURL: "https://helper.invalid", APIKey: "k", AuthMode: model.ProviderAuthAuto,
	}})
	model.ConfigInstance.HelperModel.ProviderID = &pid
	_, err := recognizePageText(context.Background(), tinyPNG, "image/png")
	require.ErrorIs(t, err, ErrNoVisionModel)
}

func TestRecognizePageText_TruncatedIsFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"length\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	withVisionSetup(t, srv.URL, "vision-model", true)

	_, err := recognizePageText(context.Background(), tinyPNG, "image/png")
	require.ErrorIs(t, err, ErrVisionFailed)
}

func TestRecognizePageText_EmptyAnswerIsEmptyString(t *testing.T) {
	srv := openAISSE(t, "   ")
	withVisionSetup(t, srv.URL, "vision-model", true)

	text, err := recognizePageText(context.Background(), tinyPNG, "image/png")
	require.NoError(t, err)
	require.Equal(t, "", text)
}

func TestServePDFText_WriteErrorMapping(t *testing.T) {
	cases := []struct {
		err  error
		code int
		key  string
	}{
		{&kb.FileError{Reason: kb.ReasonPDFEncrypted}, http.StatusBadRequest, "PDFEncrypted"},
		{&kb.FileError{Reason: kb.ReasonPDFMalformed}, http.StatusBadRequest, "PDFNoText"},
		{&kb.FileError{Reason: kb.ReasonPDFNoText}, http.StatusBadRequest, "PDFNoText"},
		{&kb.FileError{Reason: kb.ReasonNoText}, http.StatusBadRequest, "PDFNoText"},
		{errors.New("unexpected"), http.StatusInternalServerError, "InternalError"},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/fs/pdf-text", http.NoBody)
		writePDFTextError(w, r, c.err)
		require.Equal(t, c.code, w.Code)
		require.Contains(t, w.Body.String(), c.key)
	}
}

func TestServePDFText_RejectsTooLarge(t *testing.T) {
	projectDir := t.TempDir()
	// 64MB+1 of zeros: the size check fires before any parse.
	path := filepath.Join(projectDir, "huge.pdf")
	f, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, f.Truncate(64<<20+1))
	require.NoError(t, f.Close())

	req := withProject(t, handlertest.NewRequest(t, http.MethodPost, "/api/fs/pdf-text",
		map[string]any{"path": "huge.pdf"}), projectDir)
	w := handlertest.Call(ServePDFText, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "FileTooLarge")
}

func TestRegister_DeclaresFeatureAndRoutes(t *testing.T) {
	Register()
	p := plugins.Lookup(PluginID)
	require.NotNil(t, p)
	require.True(t, p.DefaultOn)
	require.Equal(t, "PdfTransDisabled", p.DisabledMsgKey)
	require.Contains(t, p.APIPrefixes, "/api/fs/pdf-text")
	require.Contains(t, p.APIPrefixes, "/api/fs/pdf-page-text")

	var paths []string
	p.MountRoutes(plugins.Mount{Auth: func(path string, _ http.HandlerFunc) { paths = append(paths, path) }})
	require.Equal(t, []string{"/api/fs/pdf-text", "/api/fs/pdf-page-text"}, paths)

	prev := model.ConfigInstance
	t.Cleanup(func() { model.ConfigInstance = prev })
	model.ConfigInstance.PdfTrans.Enabled = true
	require.True(t, p.Enabled())
	model.ConfigInstance.PdfTrans.Enabled = false
	require.False(t, p.Enabled())
}

func TestCachedBlockTranslations_SkipsUnsupportedLang(t *testing.T) {
	require.Nil(t, cachedBlockTranslations([]kb.PDFPage{{
		Page: 1, Kind: "text", Blocks: []kb.PDFTextBlock{{ID: "p1-0", Text: "hello world"}},
	}}, "xx"))
	require.Nil(t, cachedBlockTranslations([]kb.PDFPage{{
		Page: 1, Kind: "text", Blocks: []kb.PDFTextBlock{{ID: "p1-0", Text: "hello world"}},
	}}, ""))
}
