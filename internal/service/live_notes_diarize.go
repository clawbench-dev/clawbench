package service

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"clawbench/internal/store"
	"clawbench/internal/voiceprint"
)

// LiveNoteDiarizationDDL stores one channel's speaker split. Keeping the raw
// result means a re-label can be redone without re-running the model.
const LiveNoteDiarizationDDL = `
CREATE TABLE IF NOT EXISTS live_notes_diarization (
	token        TEXT NOT NULL,
	channel      TEXT NOT NULL,
	result       TEXT NOT NULL,
	speakers     INTEGER NOT NULL DEFAULT 0,
	-- base_speaker is the label the channel had BEFORE the first split. Re-runs
	-- must derive names from it, otherwise "张三 2" would become "张三 2 2".
	base_speaker TEXT NOT NULL DEFAULT '',
	created_at   DATETIME DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (token, channel)
);`

// SetMeetingDiarizeEnabled flips the per-meeting switch.
func SetMeetingDiarizeEnabled(projectID int64, token string, enabled bool) error {
	flag := 0
	if enabled {
		flag = 1
	}
	res, err := store.WriteExec(
		`UPDATE live_notes SET diarize_enabled = ?, updated_at = CURRENT_TIMESTAMP
		  WHERE token = ? AND project_id = ?`, flag, token, projectID,
	)
	if err != nil {
		return fmt.Errorf("live notes: set diarize flag: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrMeetingNotFound
	}
	return nil
}

// MeetingDiarizeEnabled reads the switch.
func MeetingDiarizeEnabled(token string) (bool, error) {
	on, _, err := MeetingDiarizeOn(token)
	return on, err
}

// MeetingDiarizeOn reports the switch and whether the row exists. At connect
// time the caller needs both: a row that already exists is authoritative (a
// later "off" must win), while no row means the choice is still coming from the
// create form.
func MeetingDiarizeOn(token string) (bool, bool, error) {
	if !store.ReadDBReady() {
		return false, false, nil
	}
	var flag int
	err := store.ReadDB().QueryRow(
		`SELECT diarize_enabled FROM live_notes WHERE token = ?`, token,
	).Scan(&flag)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return flag != 0, true, nil
}

// SaveLiveNoteDiarization replaces one channel's stored result. baseSpeaker is
// the pre-split label; it is kept so a re-run can rebuild names from the
// original instead of stacking suffixes.
func SaveLiveNoteDiarization(token, channel, baseSpeaker string, res voiceprint.DiarizeResult) error {
	body, err := json.Marshal(res)
	if err != nil {
		return err
	}
	_, err = store.WriteExec(
		`INSERT INTO live_notes_diarization (token, channel, result, speakers, base_speaker)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(token, channel) DO UPDATE SET
		   result = excluded.result, speakers = excluded.speakers,
		   base_speaker = COALESCE(NULLIF(excluded.base_speaker, ''),
		                           live_notes_diarization.base_speaker),
		   created_at = CURRENT_TIMESTAMP`,
		token, channel, string(body), res.Speakers, baseSpeaker,
	)
	return err
}

// LoadLiveNoteDiarization reads one channel's stored result and the label it
// was derived from.
func LoadLiveNoteDiarization(token, channel string) (voiceprint.DiarizeResult, string, bool, error) {
	var body, base string
	err := store.ReadDB().QueryRow(
		`SELECT result, base_speaker FROM live_notes_diarization WHERE token = ? AND channel = ?`,
		token, channel,
	).Scan(&body, &base)
	if errors.Is(err, sql.ErrNoRows) {
		return voiceprint.DiarizeResult{}, "", false, nil
	}
	if err != nil {
		return voiceprint.DiarizeResult{}, "", false, err
	}
	var res voiceprint.DiarizeResult
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		return voiceprint.DiarizeResult{}, "", false, err
	}
	return res, base, true, nil
}

// LiveNoteChannelSpeaker returns the label the channel's first line carries.
// Only used before the first split, when the transcript still holds the
// participant's name.
func LiveNoteChannelSpeaker(token, channel string) (string, error) {
	var speaker string
	err := store.ReadDB().QueryRow(
		`SELECT speaker FROM live_notes_segments
		  WHERE token = ? AND channel = ? ORDER BY started_at LIMIT 1`,
		token, channel,
	).Scan(&speaker)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return speaker, err
}

// HasLiveNoteDiarization reports whether any channel was split.
func HasLiveNoteDiarization(token string) bool {
	var n int
	_ = store.ReadDB().QueryRow(
		`SELECT COUNT(*) FROM live_notes_diarization WHERE token = ?`, token,
	).Scan(&n)
	return n > 0
}

type diarizeSegment struct {
	id         int64
	startedAt  int64
	durationMS int64
	speaker    string
}

// LiveNotesSelfSpeaker is the label the enrolled voice gets in a transcript.
//
// The label is stored in live_notes_segments.speaker and rendered verbatim as
// the speaker name (the meeting transcript and the public share page both print
// the stored string), so it cannot be a Chinese literal: an English meeting
// would show a Chinese pronoun as somebody's name. The diarization job runs
// without an HTTP request, which is why it reads the configured UI language
// through liveNoteT rather than a request localizer.
//
// Transcripts already in the database do NOT follow a later language change:
// the label was resolved once, when the channel was split. Deliberately no
// migration and no re-label on language switch — neither rewrites the stored
// rows nor guesses when a label was written. Re-running the speaker split fixes
// a transcript, and it is safe to re-run: the split always derives names from
// live_notes_diarization.base_speaker (the pre-split label), never from the
// previous run's output, so a name can never stack ("我 2" turning into "我 2 2").
func LiveNotesSelfSpeaker() string {
	return liveNoteT("MeetingSpeakerSelf")
}

// RelabelLiveNoteChannel rewrites the channel's transcript lines with the
// split. The dominant cluster keeps the participant's name; the rest get a
// numeric suffix. Lines that do not overlap a cluster are left alone.
//
// baseAt is the channel's first audio timestamp (live_notes_audio.base_at): the
// merged file's clock starts at that instant, NOT at the meeting start, because
// mergeLiveNoteAudioGroup shifts the first segment to zero. A meeting that
// started with two minutes of silence would otherwise label every line two
// minutes early. baseAt <= 0 falls back to the meeting start for rows written
// before the column was populated.
// groups maps a cluster to the cluster whose label it shares (0.7-merge of
// similar voices). It only changes the displayed name: the stored diarization
// result keeps its own clusters.
func RelabelLiveNoteChannel(token, channel, baseSpeaker string, baseAt int64, res voiceprint.DiarizeResult, names map[int]string, groups map[int]int) (int, error) {
	if len(res.Segments) == 0 {
		return 0, nil
	}
	var meetingStart int64
	if err := store.ReadDB().QueryRow(
		`SELECT started_at FROM live_notes WHERE token = ?`, token,
	).Scan(&meetingStart); err != nil {
		return 0, err
	}
	if meetingStart <= 0 {
		return 0, errors.New("meeting has no start time")
	}
	if baseAt <= 0 {
		baseAt = meetingStart
	}
	rows, err := store.ReadDB().Query(
		`SELECT id, started_at, duration_ms, speaker
		   FROM live_notes_segments WHERE token = ? AND channel = ?`,
		token, channel,
	)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var lines []diarizeSegment
	for rows.Next() {
		var s diarizeSegment
		if err := rows.Scan(&s.id, &s.startedAt, &s.durationMS, &s.speaker); err != nil {
			return 0, err
		}
		lines = append(lines, s)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(lines) == 0 {
		return 0, nil
	}

	canonical := func(cluster int) int {
		if rep, ok := groups[cluster]; ok {
			return rep
		}
		return cluster
	}
	dominant := canonical(dominantSpeaker(res.Segments))
	base := baseSpeaker
	if base == "" {
		base = lines[0].speaker
	}
	labels := map[int]string{dominant: base}
	for _, seg := range res.Segments {
		key := canonical(seg.Speaker)
		if _, ok := labels[key]; ok {
			continue
		}
		labels[key] = speakerSuffix(base, len(labels))
	}
	// The enrolled voice wins over the generic suffix: the cluster that sounds
	// like the user is labelled as them, everyone else keeps a numbered name.
	for cluster, name := range names {
		if name != "" {
			labels[canonical(cluster)] = name
		}
	}

	changed := 0
	for _, line := range lines {
		relStart := line.startedAt - baseAt
		if relStart < 0 {
			continue
		}
		relEnd := relStart + line.durationMS
		best, bestOverlap := -1, int64(0)
		for _, seg := range res.Segments {
			start := int64(seg.Start * 1000)
			end := int64(seg.End * 1000)
			overlap := minInt64(relEnd, end) - maxInt64(relStart, start)
			if overlap > bestOverlap {
				best, bestOverlap = seg.Speaker, overlap
			}
		}
		// Half the line must be covered: a line that merely grazes a cluster
		// keeps its old label rather than being assigned at random.
		if best < 0 || bestOverlap*2 < line.durationMS {
			continue
		}
		label := labels[canonical(best)]
		if label == "" || label == line.speaker {
			continue
		}
		if _, err := store.WriteExec(
			`UPDATE live_notes_segments SET speaker = ? WHERE id = ?`, label, line.id,
		); err != nil {
			return changed, err
		}
		changed++
	}
	return changed, nil
}

// dominantSpeaker is the cluster with the most speaking time.
func dominantSpeaker(segs []voiceprint.Segment) int {
	total := map[int]float64{}
	for _, s := range segs {
		total[s.Speaker] += s.End - s.Start
	}
	best, bestSeconds := 0, -1.0
	ids := make([]int, 0, len(total))
	for id := range total {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	for _, id := range ids {
		if total[id] > bestSeconds {
			best, bestSeconds = id, total[id]
		}
	}
	return best
}

// speakerSuffix numbers an extra speaker found in one channel. The label is
// stored, not rendered on the fly, so it has to be language-neutral: the web
// UI already has a neutral word for an unnamed speaker, and a Chinese word
// baked into the database would read wrongly in an English UI.
func speakerSuffix(base string, index int) string {
	if base == "" {
		return fmt.Sprintf("Speaker %d", index+1)
	}
	return fmt.Sprintf("%s %d", base, index+1)
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// LiveNoteChannelFile is one channel's merged recording.
//
// BaseAt is the channel's first segment timestamp, NOT the meeting start: the
// merged file's clock starts at whatever the segment named, and diarization
// spans are relative to that file.
type LiveNoteChannelFile struct {
	Channel    string
	File       string
	BaseAt     int64
	DurationMS int64
}

// LiveNoteAudioFiles lists one merged file per channel.
//
// The table it used to read (live_notes_audio) is written by the recording
// pipeline that no longer exists in this tree, so an empty table is the normal
// case. The files themselves are authoritative: the merge names them
// "<slug>.webm" and the transcript's channel slug is the same string, so one
// directory listing answers "what can be split".
func LiveNoteAudioFiles(dirPath string) ([]LiveNoteChannelFile, error) {
	audioDir := filepath.Join(dirPath, "audio")
	entries, err := os.ReadDir(audioDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []LiveNoteChannelFile
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".webm") {
			continue
		}
		if _, known := parseLiveNoteAudioSegmentName(name); known {
			// Still split into segments: the merge has not run yet, so there is
			// no whole-channel file to diarize.
			continue
		}
		out = append(out, LiveNoteChannelFile{
			Channel: strings.TrimSuffix(name, ".webm"),
			File:    name,
		})
	}
	if len(out) == 0 {
		// A solo meeting folds its one channel into meeting.webm.
		if fileExistsIn(audioDir, LiveNoteMeetingAudioFile) {
			out = append(out, LiveNoteChannelFile{Channel: LiveNoteMixChannel, File: LiveNoteMeetingAudioFile})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out, nil
}

// LiveNoteChannelBaseAt is when the channel's first recorded segment started,
// which is the zero point of its merged file. 0 means unknown (older meetings
// without segment timestamps), and the caller falls back to the meeting start.
func LiveNoteChannelBaseAt(token, channel string) int64 {
	var t int64
	_ = store.ReadDB().QueryRow(
		`SELECT MIN(started_at) FROM live_notes_segments
		  WHERE token = ? AND channel = ? AND started_at > 0`, token, channel,
	).Scan(&t)
	return t
}

func fileExistsIn(dir, name string) bool {
	st, err := os.Stat(filepath.Join(dir, name))
	return err == nil && st.Mode().IsRegular()
}

// MeetingDiarizeTarget returns the folder the offline job reads: the absolute
// path and the owning project.
//
// dir_path is only present on a few old/test rows: the meeting recorder writes
// dir_name, not dir_path. Resolving dir_name against the project path is what
// makes the job work for every real meeting; without it the task reports
// "meeting has no folder" and never splits anyone.
func MeetingDiarizeTarget(token string) (projectID int64, dirPath string, ok bool, err error) {
	var dirName, projectPath string
	err = store.ReadDB().QueryRow(
		`SELECT l.project_id, l.dir_path, l.dir_name, COALESCE(p.path, '')
		   FROM live_notes l
		   LEFT JOIN projects p ON p.id = l.project_id
		  WHERE l.token = ?`, token,
	).Scan(&projectID, &dirPath, &dirName, &projectPath)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, err
	}
	if dirPath == "" && dirName != "" && projectPath != "" {
		dirPath = MeetingDirPath(projectPath, dirName)
	}
	return projectID, dirPath, dirPath != "", nil
}
