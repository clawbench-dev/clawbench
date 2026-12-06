package handler

import (
	"io"
	"net/http"
	"strings"

	"clawbench/internal/httpx"
	"clawbench/internal/voiceprint"
)

// ServeVoiceprint is the voiceprint settings resource:
//
//	GET    /api/voiceprint          status + enrolled passages + settings
//	DELETE /api/voiceprint          remove every enrolled passage
func ServeVoiceprint(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		serveVoiceprintGet(w)
	case http.MethodDelete:
		if err := voiceprint.Clear(); err != nil {
			writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeVoiceprintSub handles /api/voiceprint/... .
func ServeVoiceprintSub(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/voiceprint/"), "/")
	switch {
	case path == "samples" && r.Method == http.MethodPost:
		serveVoiceprintUpload(w, r)
	case strings.HasPrefix(path, "samples/") && r.Method == http.MethodDelete:
		serveVoiceprintDeleteSlot(w, r, strings.TrimPrefix(path, "samples/"))
	case path == "config" && r.Method == http.MethodPatch:
		serveVoiceprintConfig(w, r)
	case path == "download" && r.Method == http.MethodPost:
		voiceprint.StartDownload(r.URL.Query().Get("force") == "1")
		writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
	default:
		writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
	}
}

func serveVoiceprintGet(w http.ResponseWriter) {
	st := voiceprint.CurrentStatus()
	samples, err := voiceprint.SelfSamples()
	if err != nil {
		samples = nil
	}
	type sampleView struct {
		Slot       int `json:"slot"`
		DurationMS int `json:"durationMs"`
	}
	views := make([]sampleView, 0, len(samples))
	total := 0
	for _, s := range samples {
		views = append(views, sampleView{Slot: s.Slot, DurationMS: s.DurationMS})
		total += s.DurationMS
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":   st,
		"settings": voiceprint.LoadSettings(),
		"samples":  views,
		"seconds":  total / 1000,
	})
}

func serveVoiceprintUpload(w http.ResponseWriter, r *http.Request) {
	slot := 0
	switch r.URL.Query().Get("slot") {
	case "1":
		slot = 1
	case "2":
		slot = 2
	case "3":
		slot = 3
	default:
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}
	if !voiceprint.CurrentStatus().Ready() {
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "VoiceprintModelMissing")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}
	pcm, rate, err := voiceprint.ParseWAV(raw)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
		return
	}
	// Five seconds is the shortest passage that yields a stable embedding; the
	// UI asks for 8-10 seconds and this only catches a truncated upload.
	if len(pcm) < rate*2*5 {
		writeLocalizedErrorf(w, r, http.StatusBadRequest, "VoiceprintTooShort")
		return
	}
	vector, err := voiceprint.EmbedPCM(pcm, rate)
	if err != nil {
		writeLocalizedErrorf(w, r, http.StatusBadGateway, "VoiceprintEmbedFailed")
		return
	}
	durationMS := len(pcm) / (rate * 2) * 1000
	if err := voiceprint.SaveSelf(slot, vector, durationMS); err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "slot": slot, "durationMs": durationMS})
}

func serveVoiceprintDeleteSlot(w http.ResponseWriter, r *http.Request, raw string) {
	slot := 0
	switch raw {
	case "1":
		slot = 1
	case "2":
		slot = 2
	case "3":
		slot = 3
	default:
		writeLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	if err := voiceprint.DeleteSelfSlot(slot); err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func serveVoiceprintConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled     *bool   `json:"enabled"`
		Sensitivity *string `json:"sensitivity"`
	}
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	cur := voiceprint.LoadSettings()
	next := cur
	if req.Enabled != nil {
		next.Enabled = *req.Enabled
	}
	if req.Sensitivity != nil {
		switch *req.Sensitivity {
		case "strict", "standard", "loose":
			next.Sensitivity = *req.Sensitivity
		default:
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequest")
			return
		}
	}
	// Refuse to turn the filter on with nothing enrolled: it would silently drop
	// every sentence until the user records a passage.
	if next.Enabled {
		samples, err := voiceprint.SelfSamples()
		if err != nil || len(samples) == 0 {
			writeLocalizedErrorf(w, r, http.StatusBadRequest, "VoiceprintNotEnrolled")
			return
		}
		if !voiceprint.CurrentStatus().Ready() {
			writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "VoiceprintModelMissing")
			return
		}
	}
	if err := voiceprint.SaveSettings(next); err != nil {
		writeLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "settings": next})
}
