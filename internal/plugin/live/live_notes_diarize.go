// Offline speaker diarization for a finished meeting.
//
// A meeting records one file per participant, so the speaker is normally the
// channel itself. When one microphone carries several people (a room mic, a
// phone passed around), the owner can turn the per-meeting switch on; after the
// meeting ends we split each channel and rewrite the transcript labels.
//
// The model works on a whole recording, so this can only run after the fact.
package live

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"clawbench/internal/httpx"
	"clawbench/internal/livenotes"
	"clawbench/internal/platform"
	"clawbench/internal/sharecore"
	"clawbench/internal/voiceprint"
)

// Diarize job state, per meeting. In memory only: a restart loses the progress
// line, and the stored per-channel result is what a re-run reuses.
type diarizeState struct {
	Running bool   `json:"running"`
	Phase   string `json:"phase"`
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	// Speakers is the most voices found in any one channel, and Changed how many
	// transcript lines were rewritten. They are what the reader is told
	// afterwards: "done" alone left them staring at an unchanged transcript.
	Speakers int    `json:"speakers"`
	Changed  int    `json:"changed"`
	Error    string `json:"error,omitempty"`
}

var diarizeJobs = struct {
	sync.Mutex
	m map[string]*diarizeState
}{m: map[string]*diarizeState{}}

func diarizeJob(token string) diarizeState {
	diarizeJobs.Lock()
	defer diarizeJobs.Unlock()
	if st, ok := diarizeJobs.m[token]; ok {
		return *st
	}
	return diarizeState{}
}

func setDiarizeJob(token string, fn func(*diarizeState)) {
	diarizeJobs.Lock()
	defer diarizeJobs.Unlock()
	st, ok := diarizeJobs.m[token]
	if !ok {
		st = &diarizeState{}
		diarizeJobs.m[token] = st
	}
	fn(st)
}

// ServeLiveNotesDiarize reads or flips the per-meeting switch.
//
//	GET   /api/live-share/notes/sessions/diarize?token=...
//	PATCH /api/live-share/notes/sessions/diarize?token=... {"enabled":true}
func ServeLiveNotesDiarize(w http.ResponseWriter, r *http.Request) {
	projectPath, projectID, ok := liveNotesProject(w, r)
	if !ok {
		return
	}
	token := r.URL.Query().Get("token")
	if !liveNoteOwned(token, projectPath, projectID) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		enabled, err := livenotes.MeetingDiarizeEnabled(token)
		if err != nil {
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		// The labels from before any split, so the reader can put the transcript
		// back the way it was. Keyed by channel because that is what the cue id
		// carries (a display name can be renamed; the channel cannot).
		channels, err := livenotes.LiveNoteChannelLabels(token)
		if err != nil {
			slog.Warn("live notes: channel labels failed", "err", err)
			channels = map[string]string{}
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"enabled":  enabled,
			"job":      diarizeJob(token),
			"ready":    voiceprint.CurrentStatus().DiarizeReady(),
			"channels": channels,
			// Whether a split actually landed. `enabled` cannot answer that: it
			// is the "run this after the meeting ends" switch, which is read once
			// when the recording is merged and means nothing afterwards.
			"split": livenotes.HasLiveNoteDiarization(token),
		})
	case http.MethodPatch:
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if !httpx.DecodeJSON(w, r, &body) {
			return
		}
		if body.Enabled && !voiceprint.CurrentStatus().DiarizeReady() {
			httpx.WriteLocalizedErrorf(w, r, http.StatusServiceUnavailable, "VoiceprintModelMissing")
			return
		}
		if err := livenotes.SetMeetingDiarizeEnabled(projectID, token, body.Enabled); err != nil {
			if errors.Is(err, livenotes.ErrMeetingNotFound) {
				http.NotFound(w, r)
				return
			}
			httpx.WriteLocalizedErrorf(w, r, http.StatusInternalServerError, "InternalError")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"enabled": body.Enabled})
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeLiveNotesDiarizeRun starts a split by hand (retry, or after turning the
// switch on for a meeting that already ended).
func ServeLiveNotesDiarizeRun(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	projectPath, projectID, ok := liveNotesProject(w, r)
	if !ok {
		return
	}
	token := r.URL.Query().Get("token")
	if !liveNoteOwned(token, projectPath, projectID) {
		return
	}
	if !voiceprint.CurrentStatus().DiarizeReady() {
		httpx.WriteLocalizedErrorf(w, r, http.StatusServiceUnavailable, "VoiceprintModelMissing")
		return
	}
	if diarizeJob(token).Running {
		httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"ok": true})
		return
	}
	startDiarize(token)
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

// diarizeAfterEndDelay is how long the transcription tail gets to land before
// the split starts. A variable so the test suite can keep the delayed pass from
// firing after its fixture database has been closed.
var diarizeAfterEndDelay = 20 * time.Second

// maybeDiarizeAfterEnd starts the job when the meeting asked for it.
func maybeDiarizeAfterEnd(token string) {
	enabled, err := livenotes.MeetingDiarizeEnabled(token)
	if err != nil || !enabled {
		return
	}
	if !voiceprint.CurrentStatus().DiarizeReady() {
		slog.Warn("live notes: diarization requested but the model is missing", "token", token)
		return
	}
	// The last chunks of the meeting may still be in the transcription queue
	// when the record closes. Give that pipeline a moment to land its segments,
	// otherwise the tail of the meeting keeps the old labels.
	go func() {
		time.Sleep(diarizeAfterEndDelay)
		startDiarize(token)
	}()
}

func startDiarize(token string) {
	// Only the call that actually flips the state starts a pass. Spawning the
	// goroutine unconditionally gave a second, concurrent run every time a
	// caller raced the first one — two passes rewriting the same rows.
	started := false
	setDiarizeJob(token, func(st *diarizeState) {
		if st.Running {
			return
		}
		*st = diarizeState{Running: true, Phase: "prepare"}
		started = true
	})
	if !started {
		return
	}
	go func() {
		err := runDiarize(token)
		setDiarizeJob(token, func(st *diarizeState) {
			st.Running = false
			if err != nil {
				st.Phase = "error"
				st.Error = err.Error()
				slog.Error("live notes: diarization failed", "token", token, "err", err)
				return
			}
			st.Phase = "done"
			st.Error = ""
		})
	}()
}

func runDiarize(token string) error {
	_, dirPath, ok, err := livenotes.MeetingDiarizeTarget(token)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("meeting has no folder")
	}
	channels, err := livenotes.LiveNoteAudioFiles(token, dirPath)
	if err != nil {
		return err
	}
	if len(channels) == 0 {
		// Either nothing was recorded or the transcript names no channel the
		// recordings belong to; both mean there is nobody to split.
		return errors.New("no channel with a recording and a transcript to split")
	}
	setDiarizeJob(token, func(st *diarizeState) { st.Total = len(channels) })

	changed, speakers, analyzed := 0, 0, false
	for i, ch := range channels {
		setDiarizeJob(token, func(st *diarizeState) {
			st.Phase = "channel"
			st.Done = i
		})
		out, chErr := diarizeChannel(token, dirPath, ch)
		if chErr != nil {
			// One bad channel must not discard the others.
			slog.Warn("live notes: channel diarization failed", "token", token, "channel", ch.Channel, "err", chErr)
			continue
		}
		changed += out.Changed
		analyzed = analyzed || out.Analyzed
		if out.Speakers > speakers {
			speakers = out.Speakers
		}
	}
	setDiarizeJob(token, func(st *diarizeState) {
		st.Done = len(channels)
		st.Changed = changed
		st.Speakers = speakers
	})
	if !analyzed && changed == 0 {
		// Every channel carried one voice: the transcript cannot have moved.
		return nil
	}
	// The rows are relabelled but nobody can see it yet: the 转写 tab reads
	// transcript.vtt, which still holds the pre-split names. A re-run has to
	// render too — it changes no rows (they already carry the new names) but the
	// file may never have been written after the first pass.
	setDiarizeJob(token, func(st *diarizeState) { st.Phase = "render" })
	return rerenderTranscriptAfterSplit(token, dirPath)
}

// diarizeOutcome is what one channel's split produced.
type diarizeOutcome struct {
	// Changed is how many transcript lines were relabelled.
	Changed int
	// Speakers is how many voices the split found after the similar-voice merge
	// (1 for a channel that carried one person). 0 means "not known".
	Speakers int
	// Analyzed is true when the model actually ran, i.e. this channel is known
	// to carry more than one voice.
	Analyzed bool
}

// diarizeChannel splits one channel and rewrites its lines.
func diarizeChannel(token, dirPath string, ch livenotes.LiveNoteChannelFile) (diarizeOutcome, error) {
	// The merged file starts at the channel's first segment, not at the meeting
	// start; spans are only comparable to transcript lines once that is known.
	// The file list already resolved it from the merge's own origin, which is
	// more exact than the first transcript row.
	if ch.BaseAt <= 0 {
		ch.BaseAt = livenotes.LiveNoteChannelBaseAt(token, ch.Channel)
	}
	src := filepath.Join(dirPath, "audio", ch.File)
	if _, err := os.Stat(src); err != nil {
		return diarizeOutcome{}, err
	}
	// One budget for the whole channel: conversion, precheck and the model pass
	// all run under it, so nothing here can outlive it — including the ffmpeg
	// subprocess, which used to be uncancellable because it started before the
	// deadline did.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()

	wav, cleanup, err := convertChannelToWav(ctx, src)
	if err != nil {
		return diarizeOutcome{}, err
	}
	defer cleanup()

	pcm, err := readWavPCM(wav)
	if err != nil {
		return diarizeOutcome{}, err
	}
	multi, err := likelyMultipleSpeakers(pcm)
	if err != nil {
		return diarizeOutcome{}, err
	}
	if !multi {
		// One voice: nothing to split, and the transcript already names them.
		slog.Info("live notes: channel looks like one speaker, skipped", "token", token, "channel", ch.Channel)
		return diarizeOutcome{Speakers: 1}, nil
	}

	res, err := voiceprint.Diarize(ctx, wav, -1, 0.5)
	if err != nil {
		return diarizeOutcome{}, err
	}
	if len(res.Segments) == 0 {
		return diarizeOutcome{}, nil
	}
	// Re-runs derive names from the pre-split label, never from the previous
	// run's output: otherwise "张三 2" becomes "张三 2 2".
	base := ""
	if _, oldBase, ok, loadErr := livenotes.LoadLiveNoteDiarization(token, ch.Channel); loadErr == nil && ok {
		base = oldBase
	}
	if base == "" {
		base, _ = livenotes.LiveNoteChannelSpeaker(token, ch.Channel)
	}
	if saveErr := livenotes.SaveLiveNoteDiarization(token, ch.Channel, base, res); saveErr != nil {
		return diarizeOutcome{}, saveErr
	}
	// Same PCM the precheck used: reading the file again can only disagree
	// with the bytes the segments were measured against. One analysis feeds
	// both decisions: who is the user, and which clusters are the same person
	// split apart. Neither changes the stored diarization result.
	names, groups := analyzeClusters(pcm, diarizeSampleRate, res)
	changed, speakers, relabelErr := livenotes.RelabelLiveNoteChannel(
		token, ch.Channel, base, ch.BaseAt, res, names, groups)
	if relabelErr != nil {
		return diarizeOutcome{}, relabelErr
	}
	return diarizeOutcome{Changed: changed, Speakers: speakers, Analyzed: true}, nil
}

// rerenderTranscriptAfterSplit rewrites transcript.vtt from the relabelled rows.
//
// Without it the split is invisible: the tab, the public share page and the VTT
// file all read the rendered file, and only the database rows changed. The
// rendering is the artifact chain's own `render` step (same builder, so the
// timeline and the file/screen event cues are identical) — only the speaker
// labels differ.
func rerenderTranscriptAfterSplit(token, dirPath string) error {
	// The post-meeting chain renders this same file from the rows it read at
	// start, and the split usually begins while that chain is still proofreading.
	// Writing now would be overwritten a moment later.
	if !waitForNoArtifactJob(token, 30*time.Minute) {
		return errors.New("another generation is still running; run the split again when it finishes")
	}
	segments, err := livenotes.ListLiveNoteSegments(token, 0)
	if err != nil {
		return err
	}
	files, filesErr := livenotes.ListLiveNoteFiles(token, 0)
	if filesErr != nil {
		slog.Warn("live notes: list files failed after split", "err", filesErr)
	}
	screens, screenErr := livenotes.ListLiveNoteScreenShares(token)
	if screenErr != nil {
		slog.Warn("live notes: list screen shares failed after split", "err", screenErr)
	}
	body := livenotes.BuildLiveNotesVTT(segments, files, screens)
	if strings.TrimSpace(body) == "" {
		return livenotes.ErrLiveNotesEmpty
	}
	paths := livenotes.LiveNotesPathsIn(dirPath)
	if old, readErr := os.ReadFile(paths.Transcript); readErr == nil && string(old) == body {
		return nil
	}
	if _, err := livenotes.WriteLiveNotesRawTranscript(paths, segments, files, screens); err != nil {
		return err
	}
	// content_at is what tells an open 转写 tab that the file moved: without the
	// bump it keeps the copy it already read. Bumping it also marks the proofread
	// transcript and the minutes stale, which is exactly right — they were
	// generated from the old names.
	return livenotes.SetArtifactSucceeded(token, livenotes.ArtifactTranscript, time.Now().UnixMilli(), 0)
}

// waitForNoArtifactJob blocks until no artifact job holds the meeting. A false
// result means the wait gave up; the caller reports why rather than writing
// underneath a running job.
func waitForNoArtifactJob(token string, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for {
		running, err := livenotes.MeetingArtifactJobRunning(token)
		if err != nil {
			slog.Warn("live notes: artifact job state lookup failed", "err", err)
			return false
		}
		if !running {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(5 * time.Second)
	}
}

// Seams for the cluster match, so the decision can be tested without the
// helper binary.
var (
	clusterSamples = voiceprint.SelfSamples
	clusterEmbed   = voiceprint.EmbedPCM
)

// voiceprintClusterNames labels the cluster that sounds like the enrolled user.
//
// Diarization only answers "how many voices, and who spoke when". The enrolled
// sample answers "which one is me", which is what turns a numbered cluster into
// a readable name. Everyone else keeps the numbered label: this never drops a
// line.
func voiceprintClusterNames(pcm []byte, rate int, res voiceprint.DiarizeResult) map[int]string { //nolint:unparam // kept as a seam so tests can vary the sample rate
	names, _ := analyzeClusters(pcm, rate, res)
	return names
}

// clusterMergeThreshold is how similar two clusters' voices must be before they
// share a name. Chosen from real meeting data: same-person splits sit around
// 0.7-0.8, different people rarely pass 0.7. It only merges the label.
const clusterMergeThreshold = 0.7

// analyzeClusters returns the name for the enrolled voice and the cluster
// groups that should share a label.
//
// The group map is deliberately conservative: the cluster named after the
// enrolled user (service.LiveNotesSelfSpeaker, localized) is never merged with
// anything, so a wrong merge can only hide a suffix, never put someone else's
// words under the user's name.
func analyzeClusters(pcm []byte, rate int, res voiceprint.DiarizeResult) (map[int]string, map[int]int) { //nolint:gocognit,gocyclo // one pass with several independent guards; splitting it would hide the shared state
	if rate <= 0 {
		return nil, nil
	}
	bytesPerSecond := rate * 2
	centroids := map[int][]float32{}
	for _, seg := range res.Segments {
		if _, ok := centroids[seg.Speaker]; ok {
			continue
		}
		clip := clusterClip(pcm, bytesPerSecond, res, seg.Speaker, 10*bytesPerSecond)
		if len(clip) < bytesPerSecond*2 {
			continue
		}
		vector, err := clusterEmbed(clip, rate)
		if err != nil {
			continue
		}
		centroids[seg.Speaker] = vector
	}
	if len(centroids) == 0 {
		return nil, nil
	}

	// Cluster ids in a fixed order, used by both the naming pass below and the
	// union-find after it. Sorted, not map order: the union keeps the FIRST
	// cluster of a merged pair as the shared label, so map order made the label —
	// and the transcript rows that store it — differ between two runs over the
	// same audio.
	ids := make([]int, 0, len(centroids))
	for cluster := range centroids {
		ids = append(ids, cluster)
	}
	sort.Ints(ids)

	names := map[int]string{}
	protected := -1
	if samples, err := clusterSamples(); err == nil && len(samples) > 0 {
		best, bestScore := -1, 0.0
		// Iterating ids rather than centroids settles a score tie the same way:
		// the strict > keeps the first cluster seen, so map order let the named
		// speaker (and every line relabelled from it) change between two runs
		// over identical audio. Sorted ids mean the smallest id wins, always.
		for _, cluster := range ids {
			if score := voiceprint.Score(centroids[cluster], samples); score > bestScore {
				best, bestScore = cluster, score
			}
		}
		if best >= 0 && bestScore >= voiceprint.Threshold(voiceprint.Sensitivity()) {
			names[best] = livenotes.LiveNotesSelfSpeaker()
			protected = best
		}
	}

	// Union-find over the clusters that got a centroid.
	parent := map[int]int{}
	for cluster := range centroids {
		parent[cluster] = cluster
	}
	var find func(int) int
	find = func(x int) int {
		if parent[x] != x {
			parent[x] = find(parent[x])
		}
		return parent[x]
	}
	for i := range ids {
		for j := i + 1; j < len(ids); j++ {
			a, b := ids[i], ids[j]
			if a == protected || b == protected {
				continue
			}
			if cosine(centroids[a], centroids[b]) >= clusterMergeThreshold {
				ra, rb := find(a), find(b)
				if ra != rb {
					parent[rb] = ra
				}
			}
		}
	}
	groups := map[int]int{}
	for cluster := range centroids {
		groups[cluster] = find(cluster)
	}
	return names, groups
}

func cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

// clusterClip concatenates up to limit bytes of the cluster's own speech.
func clusterClip(pcm []byte, bytesPerSecond int, res voiceprint.DiarizeResult, cluster, limit int) []byte {
	out := make([]byte, 0, limit)
	for _, seg := range res.Segments {
		if seg.Speaker != cluster {
			continue
		}
		start := int(seg.Start * float64(bytesPerSecond))
		end := int(seg.End * float64(bytesPerSecond))
		if start < 0 {
			start = 0
		}
		if end > len(pcm) {
			end = len(pcm)
		}
		if start >= end {
			continue
		}
		out = append(out, pcm[start:end]...)
		if len(out) >= limit {
			return out[:limit]
		}
	}
	return out
}

// convertChannelToWav normalizes a recorded channel to 16 kHz mono before the
// model sees it. A variable so tests can pass an already-normalized fixture
// through the whole pass without requiring ffmpeg on the build machine.
var convertChannelToWav = convertToWav

// convertToWav normalizes to 16 kHz mono PCM. `aresample=async` pads the gaps
// between recorded chunks with silence so the timestamps still line up with the
// transcript; without it a channel that was quiet for two minutes would shift
// every later line earlier.
func convertToWav(ctx context.Context, src string) (string, func(), error) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return "", func() {}, errors.New("ffmpeg is not installed")
	}
	dir, err := os.MkdirTemp("", "clawbench-diarize-*")
	if err != nil {
		return "", func() {}, err
	}
	dst := filepath.Join(dir, "channel.wav")
	//nolint:gosec // exec.Command never goes through a shell; src/dst are server-generated paths
	cmd := exec.CommandContext(ctx, "ffmpeg", "-y", "-loglevel", "error",
		"-i", src,
		"-af", "aresample=async=1:first_pts=0",
		"-ar", "16000", "-ac", "1", "-c:a", "pcm_s16le", dst)
	platform.HideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(dir)
		return "", func() {}, fmt.Errorf("ffmpeg: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return dst, func() { _ = os.RemoveAll(dir) }, nil
}

// diarizeSampleRate is the rate convertToWav normalizes every channel to.
const diarizeSampleRate = 16000

// streamingChunkSize is the RIFF size field a writer leaves behind when it does
// not know the length yet. It is honored on the data chunk only.
const streamingChunkSize = 0xFFFFFFFF

// readWavPCM returns the raw 16-bit samples of a wav file.
//
// It walks the RIFF chunk chain rather than assuming a 44-byte header: ffmpeg
// writes a LIST/ISFT chunk between fmt and data, so the samples do not always
// start at 44. Every chunk before data shifts them by its own length.
func readWavPCM(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// 12 bytes: "RIFF" + total size + "WAVE".
	if len(raw) < 12 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return nil, errors.New("not a wav file")
	}
	for off := 12; off+8 <= len(raw); {
		id := string(raw[off : off+4])
		declared := binary.LittleEndian.Uint32(raw[off+4 : off+8])
		body := off + 8
		// 0xFFFFFFFF is the streaming sentinel: a recorder that has not finalized
		// its header yet writes it to mean "length unknown, read to the end of
		// the file". Only the data chunk is read that way, and only for this
		// exact value — a chunk declaring it cannot be a real length, so any
		// other chunk carrying it, and any other size that overruns the file, is
		// still corruption. Reporting that beats returning half a sample stream
		// the diarizer would happily analyze. The `< 0` half of the check below
		// is the same corruption seen from a 32-bit int.
		if id == "data" && declared == streamingChunkSize {
			return raw[body:], nil
		}
		size := int(declared)
		if size < 0 || size > len(raw)-body {
			return nil, fmt.Errorf("wav chunk %q is truncated", id)
		}
		if id == "data" {
			return raw[body : body+size], nil
		}
		// Odd-sized chunks are followed by one padding byte to keep the next
		// chunk on an even boundary.
		off = body + size + size%2
	}
	// No data chunk: e.g. a fmt-only file. Returning an empty slice here would
	// read as "silent recording" instead of "wrong file".
	return nil, errors.New("wav has no data chunk")
}

// likelyMultipleSpeakers samples up to eight 3-second windows and compares
// their embeddings. All-similar means one person, so the expensive whole-file
// pass is skipped.
func likelyMultipleSpeakers(pcm []byte) (bool, error) {
	const (
		rate   = 16000
		window = 3 * rate * 2
	)
	if len(pcm) < 6*rate*2 {
		return false, nil
	}
	windows := make([][]byte, 0, 8)
	step := (len(pcm) - window) / 7
	if step <= 0 {
		return false, nil
	}
	for i := range 8 {
		start := i * step
		windows = append(windows, pcm[start:start+window])
	}
	vectors := make([][]float32, 0, len(windows))
	for _, w := range windows {
		v, err := voiceprint.EmbedPCM(w, rate)
		if err != nil {
			// Cannot judge. Reporting it is better than running the expensive
			// full pass on every channel when the helper itself is broken.
			return false, fmt.Errorf("voiceprint precheck: %w", err)
		}
		vectors = append(vectors, v)
	}
	for i := 1; i < len(vectors); i++ {
		if voiceprint.Cosine(vectors[0], vectors[i]) < 0.5 {
			return true, nil
		}
	}
	return false, nil
}

// liveNoteOwned is the shared ownership check; it answers the request itself on
// failure, matching the other note endpoints.
func liveNoteOwned(token, projectPath string, projectID int64) bool {
	return sharecore.ValidToken(token) && liveNotesOwnedByProject(token, projectPath, projectID)
}
