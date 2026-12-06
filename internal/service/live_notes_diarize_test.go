package service

import (
	"os"
	"path/filepath"
	"testing"

	"clawbench/internal/model"
	"clawbench/internal/store"
	"clawbench/internal/voiceprint"
)

// The self label is UI copy stored verbatim as a speaker name, so it has to
// follow the configured language; an unset language (config not loaded yet,
// unit tests) must fall back to the product default rather than to English.
// Same three states the diarization job sees, asserted at the service layer.
func TestLiveNotesSelfSpeaker_FollowsConfiguredLanguage(t *testing.T) {
	prev := model.Language
	t.Cleanup(func() { model.Language = prev })

	for _, tc := range []struct {
		language, want, why string
	}{
		{language: "en", want: "Me", why: "an English meeting must not read 我"},
		{language: "zh", want: "我", why: "the same label in Chinese"},
		{language: "", want: "我", why: "unset means the product default"},
	} {
		model.Language = tc.language
		if got := LiveNotesSelfSpeaker(); got != tc.want {
			t.Fatalf("language %q: LiveNotesSelfSpeaker() = %q, want %q (%s)",
				tc.language, got, tc.want, tc.why)
		}
	}
}

func TestDominantSpeaker(t *testing.T) {
	segs := []voiceprint.Segment{
		{Start: 0, End: 1, Speaker: 0},
		{Start: 1, End: 5, Speaker: 1},
		{Start: 5, End: 6, Speaker: 0},
	}
	if got := dominantSpeaker(segs); got != 1 {
		t.Fatalf("dominant = %d, want 1", got)
	}
}

func TestSpeakerSuffix(t *testing.T) {
	if got := speakerSuffix("张三", 1); got != "张三 2" {
		t.Fatalf("suffix = %q", got)
	}
	if got := speakerSuffix("", 0); got != "Speaker 1" {
		t.Fatalf("unnamed = %q", got)
	}
}

func TestRelabelLiveNoteChannel(t *testing.T) {
	setupGroupDB(t)
	const token = "tok-diarize"
	if _, err := store.WriteExec(
		`INSERT INTO live_notes (token, project_id, started_at) VALUES (?, 1, 1000)`,
		token,
	); err != nil {
		t.Fatal(err)
	}
	for i, line := range []struct {
		start, dur int64
	}{
		{1000, 4000},
		{5000, 4000},
	} {
		if _, err := store.WriteExec(
			`INSERT INTO live_notes_segments (token, project_id, channel, speaker, started_at, duration_ms, text)
			 VALUES (?, 1, 'ch1', '张三', ?, ?, ?)`,
			token, line.start, line.dur, "line"+string(rune('A'+i)),
		); err != nil {
			t.Fatal(err)
		}
	}

	res := voiceprint.DiarizeResult{Segments: []voiceprint.Segment{
		{Start: 0, End: 4, Speaker: 0},
		{Start: 4, End: 8, Speaker: 1},
	}}
	changed, err := RelabelLiveNoteChannel(token, "ch1", "", 0, res, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 {
		t.Fatalf("changed = %d, want 1", changed)
	}

	rows, err := store.ReadDB().Query(
		`SELECT speaker FROM live_notes_segments WHERE token = ? ORDER BY started_at`, token,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	if len(got) != 2 || got[0] != "张三" || got[1] != "张三 2" {
		t.Fatalf("labels = %v, want [张三 张三 2]", got)
	}
}

func TestRelabelLeavesUncoveredLinesAlone(t *testing.T) {
	setupGroupDB(t)
	const token = "tok-diarize-gap"
	if _, err := store.WriteExec(
		`INSERT INTO live_notes (token, project_id, started_at) VALUES (?, 1, 0)`, token,
	); err != nil {
		t.Fatal(err)
	}
	// started_at = 0 on the meeting means the timeline is unknown; the function
	// must refuse rather than relabel against a bogus origin.
	if _, err := RelabelLiveNoteChannel(token, "ch1", "", 0, voiceprint.DiarizeResult{
		Segments: []voiceprint.Segment{{Start: 0, End: 1, Speaker: 0}},
	}, nil, nil); err == nil {
		t.Fatal("expected an error for a meeting without a start time")
	}
}

// The merged channel file starts at the channel's first audio, not at the
// meeting start. A channel that joined two seconds late must still map its
// diarization spans onto the right transcript lines.
func TestRelabelUsesChannelBaseAt(t *testing.T) {
	setupGroupDB(t)
	const token = "tok-diarize-base"
	if _, err := store.WriteExec(
		`INSERT INTO live_notes (token, project_id, started_at) VALUES (?, 1, 1000)`, token,
	); err != nil {
		t.Fatal(err)
	}
	for _, line := range []struct {
		start, dur int64
	}{{3000, 4000}, {7000, 4000}} {
		if _, err := store.WriteExec(
			`INSERT INTO live_notes_segments (token, project_id, channel, speaker, started_at, duration_ms, text)
			 VALUES (?, 1, 'ch1', '张三', ?, ?, 'x')`,
			token, line.start, line.dur,
		); err != nil {
			t.Fatal(err)
		}
	}
	res := voiceprint.DiarizeResult{Segments: []voiceprint.Segment{
		{Start: 0, End: 4, Speaker: 0},
		{Start: 4, End: 8, Speaker: 1},
	}}
	if _, err := RelabelLiveNoteChannel(token, "ch1", "", 3000, res, nil, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ReadDB().Query(
		`SELECT speaker FROM live_notes_segments WHERE token = ? ORDER BY started_at`, token,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	if len(got) != 2 || got[0] != "张三" || got[1] != "张三 2" {
		t.Fatalf("labels = %v, want [张三 张三 2]", got)
	}
}

// A re-run must derive names from the original label. Without the stored base,
// the second pass would turn "张三 2" into "张三 2 2".
func TestRelabelReRunKeepsOriginalBase(t *testing.T) {
	setupGroupDB(t)
	const token = "tok-diarize-rerun"
	if _, err := store.WriteExec(
		`INSERT INTO live_notes (token, project_id, started_at) VALUES (?, 1, 1000)`, token,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteExec(
		`INSERT INTO live_notes_segments (token, project_id, channel, speaker, started_at, duration_ms, text)
		 VALUES (?, 1, 'ch1', '张三 2', 1000, 4000, 'x')`, token,
	); err != nil {
		t.Fatal(err)
	}
	res := voiceprint.DiarizeResult{Segments: []voiceprint.Segment{
		{Start: 0, End: 4, Speaker: 0},
		{Start: 4, End: 8, Speaker: 1},
	}}
	if _, err := RelabelLiveNoteChannel(token, "ch1", "张三", 1000, res, nil, nil); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := store.ReadDB().QueryRow(
		`SELECT speaker FROM live_notes_segments WHERE token = ?`, token,
	).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "张三" {
		t.Fatalf("label = %q, want 张三", got)
	}
}

func TestSaveDiarizationKeepsFirstBaseSpeaker(t *testing.T) {
	setupGroupDB(t)
	const token = "tok-diarize-base-save"
	res := voiceprint.DiarizeResult{Segments: []voiceprint.Segment{{Start: 0, End: 1, Speaker: 0}}, Speakers: 1}
	if err := SaveLiveNoteDiarization(token, "ch1", "张三", res); err != nil {
		t.Fatal(err)
	}
	// A later save without a base must not wipe the original label.
	if err := SaveLiveNoteDiarization(token, "ch1", "", res); err != nil {
		t.Fatal(err)
	}
	_, base, ok, err := LoadLiveNoteDiarization(token, "ch1")
	if err != nil || !ok {
		t.Fatalf("load: ok=%v err=%v", ok, err)
	}
	if base != "张三" {
		t.Fatalf("base = %q, want 张三", base)
	}
}

// The merged channel files are what the diarizer reads. They are found on disk
// ("<slug>.webm"), not in a table: an unmerged segment must be ignored, and a
// solo meeting's meeting.webm is the one channel.
func TestLiveNoteAudioFilesFromDisk(t *testing.T) {
	dir := t.TempDir()
	audioDir := filepath.Join(dir, "audio")
	if err := os.MkdirAll(audioDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"mic.webm", "guest.webm", "1750000000500-mic.webm"} {
		if err := os.WriteFile(filepath.Join(audioDir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := LiveNoteAudioFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Channel != "guest" || got[1].Channel != "mic" {
		t.Fatalf("files = %+v, want guest + mic (merged only)", got)
	}

	solo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(solo, "audio"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(solo, "audio", "meeting.webm"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err = LiveNoteAudioFiles(solo)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].File != "meeting.webm" {
		t.Fatalf("solo files = %+v, want meeting.webm", got)
	}
}

// An empty directory is "not merged yet", not an error.
func TestLiveNoteAudioFilesMissingDir(t *testing.T) {
	got, err := LiveNoteAudioFiles(t.TempDir())
	if err != nil || len(got) != 0 {
		t.Fatalf("files=%v err=%v", got, err)
	}
}

// The merged file starts at the channel's first segment, so that is its zero
// point. No segments means "unknown", and the relabel falls back to the
// meeting start.
func TestLiveNoteChannelBaseAt(t *testing.T) {
	setupGroupDB(t)
	const token = "tok-base-at"
	for _, line := range []struct{ startedAt int64 }{{1750000000500}, {1750000007200}} {
		if _, err := store.WriteExec(
			`INSERT INTO live_notes_segments (token, project_id, channel, speaker, started_at, duration_ms, text)
			 VALUES (?, 1, 'mic', '张三', ?, 1000, 'x')`, token, line.startedAt,
		); err != nil {
			t.Fatal(err)
		}
	}
	if got := LiveNoteChannelBaseAt(token, "mic"); got != 1750000000500 {
		t.Fatalf("base at = %d", got)
	}
	if got := LiveNoteChannelBaseAt(token, "nobody"); got != 0 {
		t.Fatalf("unknown channel = %d, want 0", got)
	}
}

func TestMeetingDiarizeTarget(t *testing.T) {
	setupGroupDB(t)
	const token = "tok-target"
	if _, err := store.WriteExec(
		`INSERT INTO live_notes (token, project_id, dir_path) VALUES (?, 7, '/data/meetings/x')`, token,
	); err != nil {
		t.Fatal(err)
	}
	id, dir, ok, err := MeetingDiarizeTarget(token)
	if err != nil || !ok || id != 7 || dir != "/data/meetings/x" {
		t.Fatalf("target = %d %q %v %v", id, dir, ok, err)
	}

	// Real meetings only have dir_name: the recorder never writes dir_path.
	// The target must resolve it against the project path, otherwise every
	// after-meeting split reports "meeting has no folder".
	project := t.TempDir()
	pid, err := store.ProjectIDForPath(project)
	if err != nil {
		t.Fatalf("ProjectIDForPath: %v", err)
	}
	paths, err := EnsureMeetingDir("tok-real", pid, project, "周会", 1000)
	if err != nil {
		t.Fatalf("EnsureMeetingDir: %v", err)
	}
	id, dir, ok, err = MeetingDiarizeTarget("tok-real")
	if err != nil || !ok || id != pid || dir != paths.Dir {
		t.Fatalf("real target = %d %q %v %v, want %d %q", id, dir, ok, err, pid, paths.Dir)
	}
	if _, _, ok, err := MeetingDiarizeTarget("missing"); err != nil || ok {
		t.Fatalf("missing: ok=%v err=%v", ok, err)
	}
}

// Two clusters in the same group share one label; the stored diarization result
// keeps its own clusters, only the displayed name is merged.
func TestRelabelMergedGroupsShareOneLabel(t *testing.T) {
	setupGroupDB(t)
	const token = "tok-diarize-merge"
	if _, err := store.WriteExec(
		`INSERT INTO live_notes (token, project_id, started_at) VALUES (?, 1, 1000)`, token,
	); err != nil {
		t.Fatal(err)
	}
	for _, line := range []struct {
		at   int
		text string
	}{{1000, "first"}, {3000, "second"}} {
		if _, err := store.WriteExec(
			`INSERT INTO live_notes_segments (token, project_id, channel, speaker, started_at, duration_ms, text)
			 VALUES (?, 1, 'ch1', '张三', ?, 2000, ?)`, token, line.at, line.text,
		); err != nil {
			t.Fatal(err)
		}
	}
	res := voiceprint.DiarizeResult{Segments: []voiceprint.Segment{
		{Start: 0, End: 2, Speaker: 0},
		{Start: 2, End: 4, Speaker: 1},
	}}
	groups := map[int]int{0: 0, 1: 0}
	if _, err := RelabelLiveNoteChannel(token, "ch1", "张三", 1000, res, nil, groups); err != nil {
		t.Fatal(err)
	}
	rows, err := store.ReadDB().Query(
		`SELECT speaker FROM live_notes_segments WHERE token = ? ORDER BY started_at`, token,
	)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	if len(got) != 2 || got[0] != "张三" || got[1] != "张三" {
		t.Fatalf("labels = %v, want both 张三", got)
	}
}
