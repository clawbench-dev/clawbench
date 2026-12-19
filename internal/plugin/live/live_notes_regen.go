package live

import (
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"clawbench/internal/httpx"
	"clawbench/internal/livenotes"
	"clawbench/internal/model"
	"clawbench/internal/sharecore"
)

// ServeLiveShareNotesRegeneratePlan handles
// GET /api/live-share/notes/regenerate/plan?token=&target=&downstream=
// (authenticated, project-scoped).
//
// The confirmation sheet asks this before it shows anything, so the steps the
// user reads are exactly the steps the server will run. Recomputing the plan on
// the POST (rather than trusting the client's copy) is deliberate: the record
// can change between opening the sheet and confirming.
func ServeLiveShareNotesRegeneratePlan(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	token := r.URL.Query().Get("token")
	target := livenotes.ArtifactKind(r.URL.Query().Get("target"))
	projectPath, projectID, ok := regenPreamble(w, r, token, target)
	if !ok {
		return
	}
	downstream := parseQueryBool(r.URL.Query().Get("downstream"))

	state, exists, err := regenStateFor(projectPath, projectID, token)
	if err != nil {
		slog.Error("live notes: regeneration plan state failed", "err", err)
		model.WriteError(w, model.Internal(err))
		return
	}
	if !exists {
		http.NotFound(w, r)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, livenotes.PlanRegeneration(target, downstream, state))
}

// regenPreamble validates what every regeneration request needs: project scope,
// token ownership and a known target. It writes the failure response itself.
func regenPreamble(w http.ResponseWriter, r *http.Request, token string, target livenotes.ArtifactKind) (projectPath string, projectID int64, ok bool) {
	projectPath, projectID, ok = liveNotesProject(w, r)
	if !ok {
		return "", 0, false
	}
	if !sharecore.ValidToken(token) || !liveNotesOwnedByProject(token, projectPath, projectID) {
		http.NotFound(w, r)
		return "", 0, false
	}
	if !target.Valid() {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "BadRequest")
		return "", 0, false
	}
	return projectPath, projectID, true
}

// ServeLiveShareNotesRegenerate handles
// POST /api/live-share/notes/regenerate (authenticated, project-scoped).
//
// Body: {"token":"...","target":"transcript|revised|minutes","includeDownstream":false}.
// Idempotent: if a job is already running for the meeting, the current record is
// returned instead of starting a second one.
func ServeLiveShareNotesRegenerate(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		Token             string                 `json:"token"`
		Target            livenotes.ArtifactKind `json:"target"`
		IncludeDownstream bool                   `json:"includeDownstream"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	projectPath, projectID, ok := regenPreamble(w, r, body.Token, body.Target)
	if !ok {
		return
	}

	record, exists, err := livenotes.GetMeetingRecord(projectPath, projectID, body.Token)
	if err != nil {
		slog.Error("live notes: regenerate record failed", "err", err)
		model.WriteError(w, model.Internal(err))
		return
	}
	if !exists {
		http.NotFound(w, r)
		return
	}
	if record.EndedAt == 0 {
		// The recording is still being written; regenerating it now would
		// produce a transcript that is missing the end of the meeting.
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "LiveNotesMeetingLive")
		return
	}

	state, exists, err := regenStateFor(projectPath, projectID, body.Token)
	if err != nil {
		slog.Error("live notes: regenerate state failed", "err", err)
		model.WriteError(w, model.Internal(err))
		return
	}
	if !exists {
		http.NotFound(w, r)
		return
	}
	plan := livenotes.PlanRegeneration(body.Target, body.IncludeDownstream, state)
	if plan.Blocked != nil {
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{
			strReqError: plan.Blocked.Message,
			"code":      plan.Blocked.Code,
			"plan":      plan,
		})
		return
	}

	claimed, claimErr := livenotes.ClaimArtifactJob(body.Token, artifactPlanKinds(plan.Steps), 0)
	if claimErr != nil {
		slog.Error("live notes: claim regeneration failed", "err", claimErr)
		model.WriteError(w, model.Internal(claimErr))
		return
	}
	if claimed {
		slog.Info("live notes: regeneration accepted",
			"token", body.Token, "plan", livenotes.FormatPlanKinds(plan.Steps))
		go runArtifactChain(body.Token, projectID, projectPath, record.Title, plan.Steps, true)
	}

	writeRegeneratedRecord(w, r, projectPath, projectID, body.Token)
}

// writeRegeneratedRecord answers with the record as it looks right after the
// claim, so the caller can render "generating" without a second request.
func writeRegeneratedRecord(w http.ResponseWriter, r *http.Request, projectPath string, projectID int64, token string) {
	updated, exists, err := livenotes.GetMeetingRecord(projectPath, projectID, token)
	if err != nil {
		slog.Error("live notes: regenerate reload failed", "err", err)
		model.WriteError(w, model.Internal(err))
		return
	}
	if !exists {
		http.NotFound(w, r)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{liveNoteSessionKey: updated})
}

// ServeLiveShareNotesRegenerateCancel handles
// POST /api/live-share/notes/regenerate/cancel (authenticated, project-scoped).
//
// Only the context is cancelled; the chain goroutine is the single writer of
// status, so there is no race between "cancel" and "the step just finished".
func ServeLiveShareNotesRegenerateCancel(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	projectPath, projectID, ok := liveNotesProject(w, r)
	if !ok {
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	if !sharecore.ValidToken(body.Token) || !liveNotesOwnedByProject(body.Token, projectPath, projectID) {
		http.NotFound(w, r)
		return
	}
	if !cancelLiveNoteJob(body.Token) {
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "LiveNotesGenerating")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// regenStateFor assembles the pure PlanRegeneration input from the record, the
// stored text and the artifact states.
func regenStateFor(projectPath string, projectID int64, token string) (livenotes.RegenState, bool, error) {
	record, exists, err := livenotes.GetMeetingRecord(projectPath, projectID, token)
	if err != nil || !exists {
		return livenotes.RegenState{}, exists, err
	}
	note, ok, err := livenotes.GetLiveNote(token)
	if err != nil {
		return livenotes.RegenState{}, false, err
	}
	if !ok {
		return livenotes.RegenState{}, false, nil
	}
	states, err := livenotes.ArtifactStatesForToken(token)
	if err != nil {
		return livenotes.RegenState{}, false, err
	}
	state := livenotes.RegenState{
		HasSegments:          record.HasSegments,
		HasAudio:             record.HasAudio,
		TranscriptHasContent: record.HasTranscript,
		TranscriptPendingASR: states[livenotes.ArtifactTranscript].PendingASRAt > 0,
		RevisedHasContent:    strings.TrimSpace(note.Revised) != "",
		RevisedStale:         record.Artifacts[livenotes.ArtifactRevised].Stale,
		MinutesHasContent:    strings.TrimSpace(note.Minutes) != "",
		MinutesStale:         record.Artifacts[livenotes.ArtifactMinutes].Stale,
	}
	segments, err := livenotes.ListLiveNoteSegments(token, 0)
	if err != nil {
		return livenotes.RegenState{}, false, err
	}
	incomplete, mixedOnly, baseKnown, err := regenAudioState(token, record.DirPath, record.HasAudio, segments)
	if err != nil {
		return livenotes.RegenState{}, false, err
	}
	state.AudioIncomplete = incomplete
	state.MixedOnly = mixedOnly
	state.AudioBaseKnown = baseKnown
	return state, true, nil
}

// regenAudioState answers the three audio questions PlanRegeneration needs:
// is a channel missing, is only the mix left, and do we know the files' origins.
//
// The directory is the source of truth for "is there a file"; the metadata only
// supplies origins. That is what lets an old meeting (merged before the metadata
// existed) still be re-recognized, with an explicit estimate warning.
func regenAudioState(token, dirPath string, hasAudio bool, segments []livenotes.LiveNoteSegment) (incomplete, mixedOnly, baseKnown bool, err error) {
	if !hasAudio {
		return false, false, true, nil
	}
	if dirPath == "" {
		return true, false, false, nil
	}
	channels, err := livenotes.ListLiveNoteAudioChannels(token)
	if err != nil {
		return false, false, false, err
	}
	segmentChannels := liveNoteSegmentChannels(segments)
	files := scanRegenAudio(dirPath, segmentChannels)
	return files.missingChannel(segmentChannels), files.mixedOnly, regenAudioBaseKnown(channels, files.merged), nil
}

// regenAudioFiles is what the meeting's audio folder currently holds.
type regenAudioFiles struct {
	have      map[string]bool // channel → a recording exists
	merged    bool            // at least one merged (non-segment) file
	mixedOnly bool            // the mix is the only recording
}

func scanRegenAudio(dirPath string, segmentChannels []string) regenAudioFiles {
	out := regenAudioFiles{have: make(map[string]bool, 4)}
	entries, err := os.ReadDir(filepath.Join(dirPath, "audio"))
	if err != nil {
		return out
	}
	nonMix := false
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".webm") {
			continue
		}
		if !livenotes.LiveNoteAudioFileIsSegment(entry.Name()) {
			out.merged = true
		}
		slug, ok := livenotes.LiveNoteAudioFileChannelSlug(entry.Name())
		if !ok {
			continue
		}
		channel := livenotes.LiveNoteAudioChannelForSlug(slug, segmentChannels)
		if channel == "" {
			channel = slug
		}
		out.have[channel] = true
		if channel != livenotes.LiveNoteMixChannel {
			nonMix = true
		}
	}
	out.mixedOnly = !nonMix && out.have[livenotes.LiveNoteMixChannel]
	return out
}

// missingChannel reports whether a channel that produced transcript text has no
// recording. Only a per-channel setup can have a hole: the mix covers every
// speaker, so a channel folded into it (a solo meeting) is not missing.
func (f regenAudioFiles) missingChannel(segmentChannels []string) bool {
	nonMix := false
	for channel := range f.have {
		if channel != livenotes.LiveNoteMixChannel {
			nonMix = true
			break
		}
	}
	if !nonMix {
		return false
	}
	for _, channel := range segmentChannels {
		if channel != "system" && !f.have[channel] {
			return true
		}
	}
	return false
}

// regenAudioBaseKnown reports whether every file's absolute origin is recorded.
func regenAudioBaseKnown(channels []livenotes.LiveNoteAudioChannel, mergedFile bool) bool {
	if len(channels) == 0 {
		// No metadata: merged files have lost their origin; unmerged segment
		// files still carry it in their names and the next merge will record it.
		return !mergedFile
	}
	for _, channel := range channels {
		if channel.BaseAt <= 0 {
			return false
		}
	}
	return true
}

// parseQueryBool accepts the forms a browser or curl is likely to send.
func parseQueryBool(raw string) bool {
	if raw == "" {
		return false
	}
	if raw == "1" || raw == "on" {
		return true
	}
	value, err := strconv.ParseBool(raw)
	return err == nil && value
}
