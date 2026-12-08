package handler

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/voiceprint"
)

// voiceprintEnv installs a fake helper and the two model files, so the handlers
// see a ready installation, and points the data directory at a temp folder.
func voiceprintEnv(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake voiceprint helper is a POSIX shell script")
	}
	origDataDir := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = origDataDir })

	if err := voiceprint.EnsureSchema(); err != nil {
		t.Fatalf("voiceprint schema: %v", err)
	}
	if err := os.MkdirAll(voiceprint.Dir(), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(voiceprint.CampplusPath(), []byte("model"), 0o644); err != nil {
		t.Fatalf("write model: %v", err)
	}
	helper := filepath.Join(t.TempDir(), "voiceprint-helper")
	script := "#!/bin/sh\ncase \"$1\" in --version) echo v0.110.0;; esac\n" +
		"while read -r line; do echo '{\"ok\":true,\"vector\":[1,0,0]}'; done\n"
	if err := os.WriteFile(helper, []byte(script), 0o755); err != nil {
		t.Fatalf("write helper: %v", err)
	}
	origHelper := os.Getenv("CLAWBENCH_VOICEPRINT_HELPER")
	if err := os.Setenv("CLAWBENCH_VOICEPRINT_HELPER", helper); err != nil {
		t.Fatalf("setenv: %v", err)
	}
	t.Cleanup(func() {
		voiceprint.StopHelper()
		if origHelper == "" {
			_ = os.Unsetenv("CLAWBENCH_VOICEPRINT_HELPER")
			return
		}
		_ = os.Setenv("CLAWBENCH_VOICEPRINT_HELPER", origHelper)
	})
}

// wavPayload builds a mono 16 kHz 16-bit WAV with the given number of seconds.
func wavPayload(seconds int) []byte {
	pcm := make([]byte, 16000*2*seconds)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+len(pcm)))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16000))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(32000))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(pcm)))
	buf.Write(pcm)
	return buf.Bytes()
}

func TestServeVoiceprintReportsStatusAndEnrolment(t *testing.T) {
	env, teardown := setupTestEnv(t)
	defer teardown()
	voiceprintEnv(t)

	w := callHandler(ServeVoiceprint, newRequest(t, http.MethodGet, "/api/voiceprint", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("get = %d (%s)", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["status"] == nil || body["settings"] == nil {
		t.Fatalf("body = %v", body)
	}

	// Enroll a passage, then read it back with its duration.
	upload := httptest.NewRequest(http.MethodPost, "/api/voiceprint/samples?slot=1", bytes.NewReader(wavPayload(6)))
	if w := callHandler(ServeVoiceprintSub, upload); w.Code != http.StatusOK {
		t.Fatalf("upload = %d (%s)", w.Code, w.Body.String())
	}
	w = callHandler(ServeVoiceprint, newRequest(t, http.MethodGet, "/api/voiceprint", nil))
	var after struct {
		Samples []map[string]any `json:"samples"`
		Seconds int              `json:"seconds"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &after); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(after.Samples) != 1 || after.Seconds != 6 {
		t.Fatalf("after upload = %+v", after)
	}

	// Clear removes them.
	if w := callHandler(ServeVoiceprint, newRequest(t, http.MethodDelete, "/api/voiceprint", nil)); w.Code != http.StatusOK {
		t.Fatalf("clear = %d", w.Code)
	}
	if got, _ := voiceprint.SelfSamples(); len(got) != 0 {
		t.Fatalf("samples after clear = %+v", got)
	}

	if w := callHandler(ServeVoiceprint, newRequest(t, http.MethodPatch, "/api/voiceprint", nil)); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("bad method = %d", w.Code)
	}
	_ = env
}

func TestServeVoiceprintUploadValidatesThePassage(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	voiceprintEnv(t)

	// Bad slot.
	if w := callHandler(ServeVoiceprintSub, httptest.NewRequest(http.MethodPost, "/api/voiceprint/samples?slot=9", http.NoBody)); w.Code != http.StatusBadRequest {
		t.Fatalf("bad slot = %d", w.Code)
	}
	// Not a WAV.
	if w := callHandler(ServeVoiceprintSub, httptest.NewRequest(http.MethodPost, "/api/voiceprint/samples?slot=1", strings.NewReader("nope"))); w.Code != http.StatusBadRequest {
		t.Fatalf("bad wav = %d", w.Code)
	}
	// Shorter than five seconds.
	short := httptest.NewRequest(http.MethodPost, "/api/voiceprint/samples?slot=1", bytes.NewReader(wavPayload(2)))
	if w := callHandler(ServeVoiceprintSub, short); w.Code != http.StatusBadRequest {
		t.Fatalf("short passage = %d", w.Code)
	}
	// A helper that refuses the audio.
	helper := filepath.Join(t.TempDir(), "refusing")
	script := "#!/bin/sh\ncase \"$1\" in --version) echo v0.110.0;; esac\n" +
		"while read -r line; do echo '{\"ok\":false,\"error\":\"too little audio\"}'; done\n"
	if err := os.WriteFile(helper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	voiceprint.StopHelper()
	t.Setenv("CLAWBENCH_VOICEPRINT_HELPER", helper)
	ok := httptest.NewRequest(http.MethodPost, "/api/voiceprint/samples?slot=1", bytes.NewReader(wavPayload(6)))
	if w := callHandler(ServeVoiceprintSub, ok); w.Code != http.StatusBadGateway {
		t.Fatalf("embed failure = %d", w.Code)
	}
}

func TestServeVoiceprintUploadNeedsTheModels(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	voiceprintEnv(t)
	// Remove the embedding model: the gate is not ready any more.
	if err := os.Remove(voiceprint.CampplusPath()); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/voiceprint/samples?slot=1", bytes.NewReader(wavPayload(6)))
	if w := callHandler(ServeVoiceprintSub, req); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("not ready = %d", w.Code)
	}
}

func TestServeVoiceprintSubRoutes(t *testing.T) {
	_, teardown := setupTestEnv(t)
	defer teardown()
	voiceprintEnv(t)

	// Delete a slot, then an unknown one.
	upload := httptest.NewRequest(http.MethodPost, "/api/voiceprint/samples?slot=2", bytes.NewReader(wavPayload(6)))
	if w := callHandler(ServeVoiceprintSub, upload); w.Code != http.StatusOK {
		t.Fatalf("upload = %d", w.Code)
	}
	if w := callHandler(ServeVoiceprintSub, newRequest(t, http.MethodDelete, "/api/voiceprint/samples/2", nil)); w.Code != http.StatusOK {
		t.Fatalf("delete = %d", w.Code)
	}
	if w := callHandler(ServeVoiceprintSub, newRequest(t, http.MethodDelete, "/api/voiceprint/samples/7", nil)); w.Code != http.StatusNotFound {
		t.Fatalf("delete unknown = %d", w.Code)
	}

	// Config: a known sensitivity saves, an unknown one is refused.
	patch := newRequest(t, http.MethodPatch, "/api/voiceprint/config", map[string]any{"sensitivity": "strict"})
	if w := callHandler(ServeVoiceprintSub, patch); w.Code != http.StatusOK {
		t.Fatalf("config = %d (%s)", w.Code, w.Body.String())
	}
	if got := voiceprint.LoadSettings().Sensitivity; got != "strict" {
		t.Fatalf("sensitivity = %q", got)
	}
	bad := newRequest(t, http.MethodPatch, "/api/voiceprint/config", map[string]any{"sensitivity": "extreme"})
	if w := callHandler(ServeVoiceprintSub, bad); w.Code != http.StatusBadRequest {
		t.Fatalf("bad sensitivity = %d", w.Code)
	}
	broken := httptest.NewRequest(http.MethodPatch, "/api/voiceprint/config", strings.NewReader("not json"))
	if w := callHandler(ServeVoiceprintSub, broken); w.Code != http.StatusBadRequest {
		t.Fatalf("broken body = %d", w.Code)
	}

	// Download is fire-and-forget; it must answer 202 without waiting.
	if w := callHandler(ServeVoiceprintSub, newRequest(t, http.MethodPost, "/api/voiceprint/download?force=1", nil)); w.Code != http.StatusAccepted {
		t.Fatalf("download = %d", w.Code)
	}

	// Unknown sub-resource.
	if w := callHandler(ServeVoiceprintSub, newRequest(t, http.MethodGet, "/api/voiceprint/nope", nil)); w.Code != http.StatusNotFound {
		t.Fatalf("unknown = %d", w.Code)
	}
}
