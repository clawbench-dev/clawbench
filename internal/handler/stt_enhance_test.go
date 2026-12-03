package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/stt"
)

// TestSTTEnhancementForReadsProjectCookie covers the join between the request,
// the shared settings and the engine's budget: the hint is built for the
// project named by the cookie, and an engine that takes no list gets nothing.
func TestSTTEnhancementForReadsProjectCookie(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "AGENTS.md"), []byte("# 项目\n\n**ClawBench** 说明\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	old := model.ConfigInstance
	model.ConfigInstance = model.Config{}
	model.ConfigInstance.STT.HotwordMode = "manual"
	model.ConfigInstance.STT.Hotwords = "ClawBench，ACP"
	model.ConfigInstance.STT.ContextMode = "manual"
	model.ConfigInstance.STT.ContextText = "在聊语音识别"
	t.Cleanup(func() { model.ConfigInstance = old })

	req := httptest.NewRequest(http.MethodGet, "/api/stt/transcribe/ws", http.NoBody)
	req.AddCookie(&http.Cookie{
		Name:  model.ScopedCookieName("clawbench_project"),
		Value: url.QueryEscape(project),
	})

	enh := sttEnhancementFor(req, stt.NewDoubaoProvider("k", ""))
	if len(enh.hotwords) != 2 || enh.hotwords[0] != "ClawBench" {
		t.Fatalf("hotwords = %v, want the configured list", enh.hotwords)
	}
	if enh.context != "在聊语音识别" {
		t.Fatalf("context = %q", enh.context)
	}

	// A table-based engine declares no list/context budget, so it gets nothing
	// even though the modes are on.
	enh = sttEnhancementFor(req, stt.NewAlibabaProvider("k"))
	if enh.hotwords != nil || enh.context != "" {
		t.Fatalf("table engine got %v / %q", enh.hotwords, enh.context)
	}

	// No project cookie: no project document to read.
	req = httptest.NewRequest(http.MethodGet, "/api/stt/transcribe/ws", http.NoBody)
	enh = sttEnhancementFor(req, stt.NewDoubaoProvider("k", ""))
	if len(enh.hotwords) != 2 {
		// Manual mode does not depend on a project, so the list still applies.
		t.Fatalf("manual hotwords without a project = %v", enh.hotwords)
	}
}
