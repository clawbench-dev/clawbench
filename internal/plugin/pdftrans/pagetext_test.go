package pdftrans

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"clawbench/internal/model"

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
	model.ConfigInstance.HelperModel.API.BaseURL = helperURL
	model.ConfigInstance.HelperModel.Format = "openai"
	model.ConfigInstance.HelperModel.Model = helperModel
	model.ReplaceProviders(nil)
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
	req := httptest.NewRequest(http.MethodGet, "/api/fs/pdf-page-text", nil)
	w := handlertestCall(ServePDFPageText, req)
	require.Equal(t, http.StatusMethodNotAllowed, w.Code)
}

func handlertestCall(handler http.HandlerFunc, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	handler(w, req)
	return w
}
