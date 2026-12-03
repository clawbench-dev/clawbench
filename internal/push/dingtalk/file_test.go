package dingtalk

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

// stubFileServer points the robot send and the media upload at one server.
// Uploads record their ?type= query; sends whose msgParam names failFile get a
// 500 so a test can watch the degradation path.
func stubFileServer(t *testing.T, capture *sentCapture, failFile string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/media/upload") {
			kind := r.URL.Query().Get("type")
			capture.add(map[string]any{"uploadType": kind})
			_, _ = fmt.Fprintf(w, `{"errcode":0,"media_id":"@media-%s","type":"%s"}`, kind, kind)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("bad payload: %v (%s)", err, body)
		}
		capture.add(payload)
		if failFile != "" && strings.Contains(fmt.Sprint(payload["msgParam"]), failFile) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":"boom","message":"send fail"}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	origSend, origToken := dingtalkRobotSendURL, dingtalkTokenURL
	origUpload := dingtalkMediaUploadURL
	dingtalkRobotSendURL = srv.URL
	dingtalkTokenURL = srv.URL
	dingtalkMediaUploadURL = srv.URL + "/media/upload"
	t.Cleanup(func() {
		waitStreamFrames(t)
		dingtalkRobotSendURL = origSend
		dingtalkTokenURL = origToken
		dingtalkMediaUploadURL = origUpload
		srv.Close()
	})
}

func writeFile(t *testing.T, dir, name string, size int) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if size <= 0 {
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		return path
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	defer func() { _ = f.Close() }()
	if err := f.Truncate(int64(size)); err != nil {
		t.Fatalf("truncate %s: %v", name, err)
	}
	return path
}

func msgParamOf(t *testing.T, payload map[string]any) map[string]string {
	t.Helper()
	param, _ := payload["msgParam"].(string)
	var out map[string]string
	if err := json.Unmarshal([]byte(param), &out); err != nil {
		t.Fatalf("msgParam is not an object: %v (%s)", payload["msgParam"], param)
	}
	return out
}

func TestAttachmentKind(t *testing.T) {
	for _, name := range []string{"shot.png", "a.JPG", "b.jpeg", "c.gif", "d.webp"} {
		if got := attachmentKind(name); got != "image" {
			t.Errorf("%s classified as %q, want image", name, got)
		}
	}
	for _, name := range []string{"doc.pdf", "pack.zip", "notes.txt", "noext"} {
		if got := attachmentKind(name); got != "file" {
			t.Errorf("%s classified as %q, want file", name, got)
		}
	}
}

// Qoder sends a picture so DingTalk renders it in the chat, not as a document
// the user has to tap and download.
func TestSendFileMessage_PictureIsInlineImage(t *testing.T) {
	dir := t.TempDir()
	png := writeFile(t, dir, "shot.png", 0)
	zip := writeFile(t, dir, "pack.zip", 0)

	capture := &sentCapture{}
	stubFileServer(t, capture, "")
	m := stubManager()
	ctx := context.Background()

	if err := m.SendFileMessage(ctx, "u1", png); err != nil {
		t.Fatalf("send picture: %v", err)
	}
	if err := m.SendFileMessage(ctx, "u1", zip); err != nil {
		t.Fatalf("send archive: %v", err)
	}

	bodies := capture.snapshot()
	var uploads []string
	var sends []map[string]any
	for _, b := range bodies {
		if kind, ok := b["uploadType"].(string); ok {
			uploads = append(uploads, kind)
			continue
		}
		sends = append(sends, b)
	}
	if len(uploads) != 2 || uploads[0] != "image" || uploads[1] != "file" {
		t.Errorf("upload types = %v, want [image file]", uploads)
	}
	if len(sends) != 2 {
		t.Fatalf("expected 2 robot messages, got %d", len(sends))
	}
	if sends[0]["msgKey"] != msgKeyImage {
		t.Errorf("picture msgKey = %v, want %s", sends[0]["msgKey"], msgKeyImage)
	}
	if got := msgParamOf(t, sends[0])["photoURL"]; got != "@media-image" {
		t.Errorf("photoURL = %q, want the uploaded media id", got)
	}
	if sends[1]["msgKey"] != msgKeyFile {
		t.Errorf("archive msgKey = %v, want %s", sends[1]["msgKey"], msgKeyFile)
	}
	fileParam := msgParamOf(t, sends[1])
	if fileParam["fileName"] != "pack.zip" || fileParam["fileType"] != "zip" {
		t.Errorf("file card params = %v", fileParam)
	}
}

// An attachment that could not be delivered is stated once per chat instead of
// leaving the user counting files that never arrived.
func TestPushSessionFiles_ReportsUndeliveredAttachment(t *testing.T) {
	dir := t.TempDir()
	png := writeFile(t, dir, "shot.png", 0)
	bad := writeFile(t, dir, "bad.txt", 0)

	capture := &sentCapture{}
	stubFileServer(t, capture, "bad.txt")
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", SendCreatedFiles: true})

	if !PushSessionFiles("s-files", "T", []string{png, bad, bad}) {
		t.Fatal("expected the picture reply to count as sent")
	}

	bodies := capture.snapshot()
	sent := 0
	noted := 0
	for _, b := range bodies {
		switch b["msgKey"] {
		case msgKeyImage:
			sent++
		case msgKeyMarkdown:
			texts := markdownTexts([]map[string]any{b})
			if len(texts) == 1 && strings.Contains(texts[0], common.T("PushAttachmentDeliveryFailed")) {
				noted++
			}
		}
	}
	if sent != 1 {
		t.Errorf("the picture must still land, got %d image messages", sent)
	}
	if noted != 1 {
		t.Errorf("expected one delivery-failure note, got %d", noted)
	}
}

// Qoder's budget: ten files, 10 MiB per picture, 16 MiB per file, 32 MiB in
// total for the turn. Oversized entries are dropped, not truncated.
func TestSelectSessionFiles_AppliesBudgets(t *testing.T) {
	dir := t.TempDir()
	keep := writeFile(t, dir, "shot.png", 0)
	bigImage := writeFile(t, dir, "huge.png", dingtalkImageMaxBytes+1)
	bigFile := writeFile(t, dir, "huge.txt", dingtalkFileMaxBytes+1)
	missing := filepath.Join(dir, "gone.png")

	got, rejected := selectSessionFiles([]string{keep, "", missing, bigImage, bigFile, keep})
	if len(got) != 1 || got[0] != keep {
		t.Fatalf("selection = %v, want only %s", got, keep)
	}
	if rejected != 2 {
		t.Errorf("rejected = %d, want 2 (the two over-budget files; a missing path is not a rejection)", rejected)
	}

	a := writeFile(t, dir, "a.bin", 15*1024*1024)
	b := writeFile(t, dir, "b.bin", 15*1024*1024)
	c := writeFile(t, dir, "c.bin", 5*1024*1024)
	got, rejected = selectSessionFiles([]string{a, b, c})
	if len(got) != 2 || got[0] != a || got[1] != b {
		t.Errorf("turn total budget: %v, want the first two files", got)
	}
	if rejected != 1 {
		t.Errorf("rejected = %d, want 1 (the file past 32 MiB)", rejected)
	}

	many := make([]string, 0, maxAutoFiles+2)
	for i := 0; i < maxAutoFiles+2; i++ {
		many = append(many, writeFile(t, dir, fmt.Sprintf("f%d.png", i), 0))
	}
	got, rejected = selectSessionFiles(many)
	if len(got) != maxAutoFiles || rejected != 2 {
		t.Errorf("file count cap: kept %d rejected %d, want %d/%d", len(got), rejected, maxAutoFiles, 2)
	}
}
