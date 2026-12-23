package live

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/livenotes"
	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/voiceprint"
)

// diarizeEnv creates a meeting record with its folder and returns the token and
// project path.
func diarizeEnv(t *testing.T) (token, project string) {
	t.Helper()
	setupLiveNotesDB(t)
	resetLiveRegistry(t)
	project = t.TempDir()
	pid, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	token = "0123456789abcdef0123456789abcdef"
	require.NoError(t, livenotes.StartLiveNote(token, pid, "周会", 1_700_000_000_000))
	_, err = livenotes.EnsureMeetingDir(token, pid, project, "周会", 1_700_000_000_000)
	require.NoError(t, err)
	t.Cleanup(func() {
		resetDiarizeJobs()
		// StartLiveNote kicks off an artifact job; let it finish before the
		// fixture database is closed underneath it, or a later test panics on a
		// nil handle.
		_ = waitForNoArtifactJob(token, time.Second)
	})
	return token, project
}

func resetDiarizeJobs() {
	diarizeJobs.Lock()
	diarizeJobs.m = map[string]*diarizeState{}
	diarizeJobs.Unlock()
}

func TestDiarizeJobState(t *testing.T) {
	resetDiarizeJobs()
	t.Cleanup(resetDiarizeJobs)

	if got := diarizeJob("missing"); got != (diarizeState{}) {
		t.Fatalf("unknown job = %+v, want the zero state", got)
	}
	setDiarizeJob("tok", func(st *diarizeState) {
		st.Running = true
		st.Phase = "prepare"
		st.Total = 2
	})
	got := diarizeJob("tok")
	assert.True(t, got.Running)
	assert.Equal(t, "prepare", got.Phase)
	assert.Equal(t, 2, got.Total)

	// A second update mutates the same record.
	setDiarizeJob("tok", func(st *diarizeState) { st.Done = 1 })
	assert.Equal(t, 1, diarizeJob("tok").Done)
}

func TestServeLiveNotesDiarizeReadsAndFlipsTheSwitch(t *testing.T) {
	token, project := diarizeEnv(t)
	target := "/api/live-share/notes/sessions/diarize?token=" + token

	w := httptest.NewRecorder()
	ServeLiveNotesDiarize(w, liveNotesProjectRequest(t, target, project))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body := w.Body.String()
	assert.Contains(t, body, `"enabled":false`)
	assert.Contains(t, body, `"ready":false`, "no model is installed in this fixture")
	assert.Contains(t, body, `"split":false`)

	// Turning it off is always allowed (no model needed to stop using one).
	off := httptest.NewRequest(http.MethodPatch, target, strings.NewReader(`{"enabled":false}`))
	off.AddCookie(liveNotesProjectRequest(t, target, project).Cookies()[0])
	w = httptest.NewRecorder()
	ServeLiveNotesDiarize(w, off)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	// Turning it on without the model installed is refused with the reason.
	on := httptest.NewRequest(http.MethodPatch, target, strings.NewReader(`{"enabled":true}`))
	on.AddCookie(liveNotesProjectRequest(t, target, project).Cookies()[0])
	w = httptest.NewRecorder()
	ServeLiveNotesDiarize(w, on)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), "VoiceprintModelMissing")

	// A malformed body is refused.
	bad := httptest.NewRequest(http.MethodPatch, target, strings.NewReader("not json"))
	bad.AddCookie(liveNotesProjectRequest(t, target, project).Cookies()[0])
	w = httptest.NewRecorder()
	ServeLiveNotesDiarize(w, bad)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	// Unsupported verb.
	put := httptest.NewRequest(http.MethodPut, target, http.NoBody)
	put.AddCookie(liveNotesProjectRequest(t, target, project).Cookies()[0])
	w = httptest.NewRecorder()
	ServeLiveNotesDiarize(w, put)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// Ownership is by project id: a token from another project is refused.
	assert.False(t, liveNoteOwned(token, project, 0))
}

func TestServeLiveNotesDiarizeRunNeedsTheModel(t *testing.T) {
	token, project := diarizeEnv(t)
	target := "/api/live-share/notes/sessions/diarize/run?token=" + token

	post := httptest.NewRequest(http.MethodPost, target, http.NoBody)
	post.AddCookie(liveNotesProjectRequest(t, target, project).Cookies()[0])
	w := httptest.NewRecorder()
	ServeLiveNotesDiarizeRun(w, post)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code, "no model is installed")

	get := liveNotesProjectRequest(t, target, project)
	w = httptest.NewRecorder()
	ServeLiveNotesDiarizeRun(w, get)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)

	// An unknown token is refused before anything starts.
	w = httptest.NewRecorder()
	ServeLiveNotesDiarizeRun(w, liveNotesProjectRequest(t, "/api/live-share/notes/sessions/diarize/run?token=nope", project))
	assert.NotEqual(t, http.StatusAccepted, w.Code)
}

// fakeVoiceprintHelper installs a script that answers the embed precheck with
// two alternating vectors, so the precheck sees "more than one voice".
func fakeVoiceprintHelper(t *testing.T, embedBody string) {
	t.Helper()
	// A live helper from an earlier call would keep serving the old script.
	voiceprint.StopHelper()
	dir := t.TempDir()
	counter := filepath.Join(dir, "n")
	script := "#!/bin/sh\ncase \"$1\" in --version) echo v0.110.0; exit 0;; esac\n" + embedBody
	path := filepath.Join(dir, "voiceprint-helper")
	require.NoError(t, os.WriteFile(path, []byte(script), 0o755))
	t.Setenv("CLAWBENCH_VOICEPRINT_HELPER", path)
	t.Cleanup(voiceprint.StopHelper)
	_ = counter
}

func TestLikelyMultipleSpeakers(t *testing.T) {
	requirePosixShell(t)
	orig := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = orig })
	require.NoError(t, os.MkdirAll(voiceprint.Dir(), 0o755))
	require.NoError(t, os.WriteFile(voiceprint.CampplusPath(), []byte("m"), 0o644))

	// Too short to judge: no model call at all.
	if multi, err := likelyMultipleSpeakers(make([]byte, 1000)); err != nil || multi {
		t.Fatalf("short clip = %v, %v", multi, err)
	}

	// Eight windows, alternating between two orthogonal vectors.
	fakeVoiceprintHelper(t, `n=0
while read -r line; do
  n=$((n+1))
  if [ $((n % 2)) -eq 0 ]; then echo '{"ok":true,"vector":[1,0]}'; else echo '{"ok":true,"vector":[0,1]}'; fi
done
`)
	pcm := make([]byte, 16000*2*8)
	multi, err := likelyMultipleSpeakers(pcm)
	if err != nil {
		t.Fatalf("precheck: %v", err)
	}
	if !multi {
		t.Fatal("alternating voices must look like more than one speaker")
	}

	// A broken helper is reported, not guessed at.
	fakeVoiceprintHelper(t, `while read -r line; do echo '{"ok":false,"error":"broken"}'; done
`)
	if _, err := likelyMultipleSpeakers(pcm); err == nil {
		t.Fatal("a failing helper must be reported")
	}
}

func TestLiveNoteOwnedRejectsBadTokens(t *testing.T) {
	_, project := diarizeEnv(t)
	pid, err := store.ProjectIDForPath(project)
	require.NoError(t, err)
	assert.False(t, liveNoteOwned("nope", project, pid))
	// The right token, the wrong project id.
	assert.False(t, liveNoteOwned("0123456789abcdef0123456789abcdef", project, pid+1))
	// The right token and project.
	assert.True(t, liveNoteOwned("0123456789abcdef0123456789abcdef", project, pid))
}

var _ = binary.LittleEndian

// TestRunDiarizeSplitsAChannel drives the whole offline pass: a recorded
// channel, a fake helper that reports two voices, and the relabelled transcript.
func TestRunDiarizeSplitsAChannel(t *testing.T) {
	requirePosixShell(t)
	// The production path normalizes the channel through ffmpeg before the
	// model sees it. The fixture below is already 16 kHz mono, so hand it to
	// the pass directly: requiring the binary would skip the whole test (and
	// the lines it covers) on every CI runner.
	prevConvert := convertChannelToWav
	convertChannelToWav = func(_ context.Context, src string) (string, func(), error) {
		return src, func() {}, nil
	}
	t.Cleanup(func() { convertChannelToWav = prevConvert })
	orig := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = orig })
	require.NoError(t, os.MkdirAll(voiceprint.Dir(), 0o755))
	require.NoError(t, os.WriteFile(voiceprint.CampplusPath(), []byte("m"), 0o644))
	require.NoError(t, os.WriteFile(voiceprint.PyannotePath(), []byte("m"), 0o644))

	token, project := diarizeEnv(t)
	_, dirPath, ok, err := livenotes.MeetingDiarizeTarget(token)
	require.NoError(t, err)
	require.True(t, ok)

	// One recorded channel. The bytes are a real WAV; ffmpeg sniffs the content,
	// so the .webm name is what the file list looks for, not the format.
	audioDir := filepath.Join(dirPath, "audio")
	require.NoError(t, os.MkdirAll(audioDir, 0o755))
	wav := wavFile(fmtChunk(), riffChunk("data", make([]byte, diarizeSampleRate*2*8)))
	require.NoError(t, os.WriteFile(filepath.Join(audioDir, "mic.webm"), wav, 0o644))

	// Two transcript lines that the split should relabel.
	pid := mustProjectID(t, project)
	_, err = livenotes.AppendLiveNoteSegment(context.Background(), token, pid, livenotes.LiveNoteSegment{
		Channel: "mic", Speaker: "张三", StartedAt: 1_700_000_000_000, DurationMS: 4000, Text: "第一句",
	})
	require.NoError(t, err)
	_, err = livenotes.AppendLiveNoteSegment(context.Background(), token, pid, livenotes.LiveNoteSegment{
		Channel: "mic", Speaker: "张三", StartedAt: 1_700_000_004_000, DurationMS: 4000, Text: "第二句",
	})
	require.NoError(t, err)

	// The helper answers the precheck with two alternating voices and the
	// offline pass with two spans.
	helper := filepath.Join(t.TempDir(), "voiceprint-helper")
	script := `#!/bin/sh
case "$1" in
  --version) echo v0.110.0; exit 0;;
  diarize) echo '{"segments":[{"start":0,"end":4,"speaker":0},{"start":4,"end":8,"speaker":1}],"speakers":2}'; exit 0;;
esac
n=0
while read -r line; do
  n=$((n+1))
  if [ $((n % 2)) -eq 0 ]; then echo '{"ok":true,"vector":[1,0]}'; else echo '{"ok":true,"vector":[0,1]}'; fi
done
`
	require.NoError(t, os.WriteFile(helper, []byte(script), 0o755))
	voiceprint.StopHelper()
	t.Setenv("CLAWBENCH_VOICEPRINT_HELPER", helper)
	t.Cleanup(voiceprint.StopHelper)

	require.NoError(t, runDiarize(token))

	labels, err := livenotes.LiveNoteChannelLabels(token)
	require.NoError(t, err)
	assert.Equal(t, "张三", labels["mic"], "the pre-split label is remembered")
	assert.True(t, livenotes.HasLiveNoteDiarization(token), "the split must be recorded")
}

// TestStartDiarizeRunsTheJobInTheBackground covers the job lifecycle: the state
// flips to running, the pass completes, and the final state records the result.
func TestStartDiarizeRunsTheJobInTheBackground(t *testing.T) {
	requirePosixShell(t)
	orig := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = orig })
	require.NoError(t, os.MkdirAll(voiceprint.Dir(), 0o755))
	require.NoError(t, os.WriteFile(voiceprint.CampplusPath(), []byte("m"), 0o644))
	require.NoError(t, os.WriteFile(voiceprint.PyannotePath(), []byte("m"), 0o644))

	token, project := diarizeEnv(t)
	_, dirPath, ok, err := livenotes.MeetingDiarizeTarget(token)
	require.NoError(t, err)
	require.True(t, ok)
	audioDir := filepath.Join(dirPath, "audio")
	require.NoError(t, os.MkdirAll(audioDir, 0o755))
	wav := wavFile(fmtChunk(), riffChunk("data", make([]byte, diarizeSampleRate*2*8)))
	require.NoError(t, os.WriteFile(filepath.Join(audioDir, "mic.webm"), wav, 0o644))

	pid := mustProjectID(t, project)
	_, err = livenotes.AppendLiveNoteSegment(context.Background(), token, pid, livenotes.LiveNoteSegment{
		Channel: "mic", Speaker: "张三", StartedAt: 1_700_000_000_000, DurationMS: 4000, Text: "第一句",
	})
	require.NoError(t, err)

	helper := filepath.Join(t.TempDir(), "voiceprint-helper")
	script := `#!/bin/sh
case "$1" in
  --version) echo v0.110.0; exit 0;;
  diarize) echo '{"segments":[{"start":0,"end":8,"speaker":0}],"speakers":1}'; exit 0;;
esac
n=0
while read -r line; do
  n=$((n+1))
  if [ $((n % 2)) -eq 0 ]; then echo '{"ok":true,"vector":[1,0]}'; else echo '{"ok":true,"vector":[0,1]}'; fi
done
`
	require.NoError(t, os.WriteFile(helper, []byte(script), 0o755))
	voiceprint.StopHelper()
	t.Setenv("CLAWBENCH_VOICEPRINT_HELPER", helper)
	t.Cleanup(voiceprint.StopHelper)

	startDiarize(token)
	// Starting again while it runs is a no-op rather than a second pass.
	startDiarize(token)

	deadline := time.Now().Add(20 * time.Second)
	for {
		st := diarizeJob(token)
		if !st.Running {
			assert.Equal(t, "done", st.Phase, "job error: %s", st.Error)
			assert.Equal(t, 1, st.Total)
			assert.Equal(t, 1, st.Done)
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the background pass never finished")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestMaybeDiarizeAfterEndOnlyStartsWhenAsked keeps the switch honest: a
// meeting that never turned it on must not spawn a pass.
func TestMaybeDiarizeAfterEndOnlyStartsWhenAsked(t *testing.T) {
	// An empty data dir keeps "the model is missing" deterministic: with a real
	// installation the enabled branch would spawn the 20-second delayed pass,
	// which outlives this test and touches a closed database.
	orig := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = orig })

	token, project := diarizeEnv(t)
	resetDiarizeJobs()
	maybeDiarizeAfterEnd(token)
	if st := diarizeJob(token); st.Running {
		t.Fatalf("a meeting with the switch off must not start: %+v", st)
	}

	// Enabled but the model is missing: it logs and does nothing.
	require.NoError(t, livenotes.SetMeetingDiarizeEnabled(mustProjectID(t, project), token, true))
	maybeDiarizeAfterEnd(token)
	if st := diarizeJob(token); st.Running {
		t.Fatalf("no model must not start a pass: %+v", st)
	}
}

// TestLiveShareCreateArmsTheDiarizeSwitch covers the create-time hand-off: the
// choice is made before the meeting row exists, so it is parked until the
// publisher attaches.
func TestLiveShareCreateArmsTheDiarizeSwitch(t *testing.T) {
	setupLiveNotesDB(t)
	resetLiveRegistry(t)
	project := projPath("/proj/diarize-create")

	w := httptest.NewRecorder()
	ServeLiveShareManage(w, liveReq(t, http.MethodPost, "/api/live-share", project, map[string]any{
		"title":   "周会",
		"diarize": true,
	}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp liveShareManageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))

	split, ok := pendingDiarize.Load(resp.Token)
	require.True(t, ok, "the create-time choice must be parked for the meeting row")
	assert.Equal(t, true, split)
	t.Cleanup(func() { pendingDiarize.Delete(resp.Token); LiveRegistry.Delete(resp.Token) })

	// Without the flag nothing is parked.
	w = httptest.NewRecorder()
	ServeLiveShareManage(w, liveReq(t, http.MethodPost, "/api/live-share", projPath("/proj/no-diarize"), nil))
	var plain liveShareManageResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &plain))
	t.Cleanup(func() { LiveRegistry.Delete(plain.Token) })
	_, armed := pendingDiarize.Load(plain.Token)
	assert.False(t, armed)
}

// TestStartLiveMeetingRecordAppliesTheParkedChoice covers the second half of the
// create-time hand-off: when the meeting row is finally created, the parked
// choice is applied and cleared.
func TestStartLiveMeetingRecordAppliesTheParkedChoice(t *testing.T) {
	setupLiveNotesDB(t)
	resetLiveRegistry(t)
	project := projPath("/proj/diarize-apply")

	room, err := LiveRegistry.Create(project, "周会")
	require.NoError(t, err)
	t.Cleanup(func() { LiveRegistry.Delete(room.Token()) })
	pendingDiarize.Store(room.Token(), true)

	pid := startLiveMeetingRecord(room.Token(), project, room)
	t.Cleanup(func() { _ = waitForNoArtifactJob(room.Token(), time.Second) })
	assert.Equal(t, mustProjectID(t, project), pid)

	enabled, err := livenotes.MeetingDiarizeEnabled(room.Token())
	require.NoError(t, err)
	assert.True(t, enabled, "the parked choice must land on the meeting row")
	if _, still := pendingDiarize.Load(room.Token()); still {
		t.Fatal("the parked choice must be consumed")
	}
}

// TestDropRecordingSessionsSurvivesAnUnsealableFile keeps the teardown honest:
// a recording whose file cannot be sealed is logged and dropped, not retried
// forever, and the session table is still cleared.
func TestDropRecordingSessionsSurvivesAnUnsealableFile(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdee"
	liveRecordingMu.Lock()
	liveRecordingSessions[liveRecordingKey(token, "1")] = &liveRecordingSession{
		fileName: "mic.webm",
		path:     filepath.Join(t.TempDir(), "does-not-exist.webm"),
	}
	liveRecordingMu.Unlock()
	t.Cleanup(func() {
		liveRecordingMu.Lock()
		delete(liveRecordingSessions, liveRecordingKey(token, "1"))
		liveRecordingMu.Unlock()
	})

	dropLiveNoteRecordingSessions(token)

	liveRecordingMu.Lock()
	_, still := liveRecordingSessions[liveRecordingKey(token, "1")]
	liveRecordingMu.Unlock()
	assert.False(t, still, "the session must be dropped even when sealing fails")
}
