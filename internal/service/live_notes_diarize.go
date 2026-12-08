package service

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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
//
// The second return value is how many distinct speakers the split found in this
// channel AFTER the merge, which is what the user is told ("3 个说话人"); the
// cluster count would over-report a voice the merge folded back together.
func RelabelLiveNoteChannel(token, channel, baseSpeaker string, baseAt int64, res voiceprint.DiarizeResult, names map[int]string, groups map[int]int) (changed, speakers int, err error) {
	if len(res.Segments) == 0 {
		return 0, 0, nil
	}
	baseAt, err = liveNoteRelabelBaseAt(token, baseAt)
	if err != nil {
		return 0, 0, err
	}
	lines, err := loadDiarizeSegments(token, channel)
	if err != nil {
		return 0, 0, err
	}
	if len(lines) == 0 {
		return 0, 0, nil
	}
	labels := diarizeLabels(res, lines[0].speaker, baseSpeaker, names, groups)
	return applyDiarizeLabels(lines, res, labels, baseAt, groups)
}

// liveNoteRelabelBaseAt resolves the wall-clock zero point of the diarization
// result: the caller's value when it has one, otherwise the meeting start.
func liveNoteRelabelBaseAt(token string, baseAt int64) (int64, error) {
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
		return meetingStart, nil
	}
	return baseAt, nil
}

// loadDiarizeSegments reads the transcript lines of one channel in id order.
func loadDiarizeSegments(token, channel string) ([]diarizeSegment, error) {
	rows, err := store.ReadDB().Query(
		`SELECT id, started_at, duration_ms, speaker
		   FROM live_notes_segments WHERE token = ? AND channel = ?`,
		token, channel,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var lines []diarizeSegment
	for rows.Next() {
		var s diarizeSegment
		if scanErr := rows.Scan(&s.id, &s.startedAt, &s.durationMS, &s.speaker); scanErr != nil {
			return nil, scanErr
		}
		lines = append(lines, s)
	}
	return lines, rows.Err()
}

// canonicalCluster folds a 0.7-merged cluster onto the cluster whose label it
// shares. Clusters without an entry keep their own identity.
func canonicalCluster(groups map[int]int, cluster int) int {
	if rep, ok := groups[cluster]; ok {
		return rep
	}
	return cluster
}

// diarizeLabels names every cluster in the split: the dominant voice keeps the
// channel's existing name, the rest get a numbered suffix, and an enrolled
// voice overrides both.
func diarizeLabels(res voiceprint.DiarizeResult, firstSpeaker, baseSpeaker string, names map[int]string, groups map[int]int) map[int]string {
	dominant := canonicalCluster(groups, dominantSpeaker(res.Segments))
	base := baseSpeaker
	if base == "" {
		base = firstSpeaker
	}
	labels := map[int]string{dominant: base}
	for _, seg := range res.Segments {
		key := canonicalCluster(groups, seg.Speaker)
		if _, ok := labels[key]; ok {
			continue
		}
		labels[key] = speakerSuffix(base, len(labels))
	}
	// The enrolled voice wins over the generic suffix: the cluster that sounds
	// like the user is labeled as them, everyone else keeps a numbered name.
	for cluster, name := range names {
		if name != "" {
			labels[canonicalCluster(groups, cluster)] = name
		}
	}
	return labels
}

// bestOverlappingSpeaker returns the cluster covering the most of
// [relStart, relEnd) and how many milliseconds it covers.
func bestOverlappingSpeaker(res voiceprint.DiarizeResult, relStart, relEnd int64) (int, int64) {
	best, bestOverlap := -1, int64(0)
	for _, seg := range res.Segments {
		start := int64(seg.Start * 1000)
		end := int64(seg.End * 1000)
		overlap := minInt64(relEnd, end) - maxInt64(relStart, start)
		if overlap > bestOverlap {
			best, bestOverlap = seg.Speaker, overlap
		}
	}
	return best, bestOverlap
}

// applyDiarizeLabels rewrites each transcript line with the label of the cluster
// that covers most of it. Half the line must be covered: a line that merely
// grazes a cluster keeps its old label rather than being assigned at random.
func applyDiarizeLabels(lines []diarizeSegment, res voiceprint.DiarizeResult, labels map[int]string, baseAt int64, groups map[int]int) (int, int, error) {
	changed, speakers := 0, len(labels)
	for _, line := range lines {
		relStart := line.startedAt - baseAt
		if relStart < 0 {
			continue
		}
		best, bestOverlap := bestOverlappingSpeaker(res, relStart, relStart+line.durationMS)
		if best < 0 || bestOverlap*2 < line.durationMS {
			continue
		}
		label := labels[canonicalCluster(groups, best)]
		if label == "" || label == line.speaker {
			continue
		}
		if _, err := store.WriteExec(
			`UPDATE live_notes_segments SET speaker = ? WHERE id = ?`, label, line.id,
		); err != nil {
			return changed, speakers, err
		}
		changed++
	}
	return changed, speakers, nil
}

// LiveNoteChannelLabels returns the label each channel carried BEFORE any
// speaker split, keyed by channel.
//
// A split rewrites live_notes_segments.speaker in place, so the original label
// survives in exactly one place: live_notes_diarization.base_speaker. That is
// what the 转写 tab needs to show the transcript "as it was before the split"
// without a second copy of the rows.
//
// A channel that was never split has no diarization row, and its lines still
// carry the original name — the first line's speaker is that name. Reading it
// from the first line rather than from the diarization table is what keeps an
// unsplit channel honest: after a re-run the labels in the rows are already the
// split ones, and base_speaker is the only memory of what they used to be.
func LiveNoteChannelLabels(token string) (map[string]string, error) {
	rows, err := store.ReadDB().Query(
		`SELECT s.channel, s.speaker
		   FROM live_notes_segments s
		  WHERE s.token = ?
		    AND s.id = (SELECT MIN(m.id) FROM live_notes_segments m
		                 WHERE m.token = s.token AND m.channel = s.channel)`,
		token,
	)
	if err != nil {
		return nil, fmt.Errorf("live notes: channel labels: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var channel, speaker string
		if scanErr := rows.Scan(&channel, &speaker); scanErr != nil {
			return nil, fmt.Errorf("live notes: scan channel label: %w", scanErr)
		}
		out[channel] = speaker
	}
	if iterErr := rows.Err(); iterErr != nil {
		return nil, fmt.Errorf("live notes: iterate channel labels: %w", iterErr)
	}

	// The split's own record wins: it holds the name from before the first run,
	// while the rows above now hold whatever the last run wrote.
	splitRows, err := store.ReadDB().Query(
		`SELECT channel, base_speaker FROM live_notes_diarization
		  WHERE token = ? AND base_speaker <> ''`, token,
	)
	if err != nil {
		return nil, fmt.Errorf("live notes: split base labels: %w", err)
	}
	defer func() { _ = splitRows.Close() }()
	for splitRows.Next() {
		var channel, base string
		if err := splitRows.Scan(&channel, &base); err != nil {
			return nil, fmt.Errorf("live notes: scan split base label: %w", err)
		}
		out[channel] = base
	}
	return out, splitRows.Err()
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

// LiveNoteAudioFiles lists one merged file per channel, resolved to the channel
// its transcript lines actually carry.
//
// The file name is NOT the channel and cannot be used as one. Two mappings lose
// information: the merge writes the file-name slug (`viewer:2` becomes
// `viewer-2`, and a colon is not a legal file name on Windows), and a solo
// meeting folds its single channel into meeting.webm, so the only file on disk
// is named after the mix. Relabelling matches transcript rows by channel, so an
// unresolved file splits a channel and then rewrites zero rows — the job used to
// report success while the transcript kept every original name.
//
// A file that no transcript line names is skipped rather than guessed at: a mix
// of several voices carries every speaker at once, so its spans cannot be handed
// to one channel. Its per-channel recordings are split instead.
func LiveNoteAudioFiles(token, dirPath string) ([]LiveNoteChannelFile, error) {
	audioDir := filepath.Join(dirPath, "audio")
	entries, err := os.ReadDir(audioDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	bases, err := liveNoteTranscriptChannelBases(token)
	if err != nil {
		return nil, err
	}
	channels := sortedChannelNames(bases)
	origins := liveNoteAudioOrigins(token)

	var out []LiveNoteChannelFile
	skipped := 0
	for _, e := range entries {
		name := e.Name()
		if !isWholeChannelRecording(e) {
			continue
		}
		raw, ok := liveNoteAudioChannelOfFile(name)
		if !ok {
			continue
		}
		channel, ok := liveNoteAudioChannelFor(raw, channels)
		if !ok {
			skipped++
			continue
		}
		out = append(out, LiveNoteChannelFile{
			Channel: channel,
			File:    name,
			BaseAt:  liveNoteAudioBaseAt(audioDir, name, raw, channel, bases, origins),
		})
	}
	if skipped > 0 {
		slog.Info("live notes: recordings with no channel to label were skipped",
			"token", token, "files", skipped)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Channel < out[j].Channel })
	return out, nil
}

// isWholeChannelRecording reports whether a directory entry is a finished
// whole-channel .webm. Segment files mean the merge has not run yet, so there is
// no whole-channel recording to diarize.
func isWholeChannelRecording(e os.DirEntry) bool {
	if e.IsDir() || !strings.HasSuffix(e.Name(), ".webm") {
		return false
	}
	return !LiveNoteAudioFileIsSegment(e.Name())
}

// sortedChannelNames returns the transcript's channel names in a stable order.
func sortedChannelNames(bases map[string]int64) []string {
	channels := make([]string, 0, len(bases))
	for channel := range bases {
		channels = append(channels, channel)
	}
	sort.Strings(channels)
	return channels
}

// liveNoteAudioChannelFor resolves which transcript channel a recording belongs
// to. The mix file is usable only for a solo meeting: it has exactly one
// channel, and that channel's audio WAS folded into this file, so the two are
// the same recording. Anything unresolvable is skipped rather than guessed at —
// a mix of several voices carries every speaker at once, so its spans cannot be
// handed to one channel.
func liveNoteAudioChannelFor(raw string, channels []string) (string, bool) {
	if raw == LiveNoteMixChannel {
		if len(channels) != 1 {
			return "", false
		}
		return channels[0], true
	}
	channel := LiveNoteAudioChannelForSlug(raw, channels)
	return channel, channel != ""
}

// liveNoteAudioBaseAt picks the wall-clock zero point of a recording: the origin
// recorded when the file was assembled, then the append sidecar, then the
// channel's first transcript row.
func liveNoteAudioBaseAt(audioDir, name, raw, channel string, bases, origins map[string]int64) int64 {
	base := origins[raw]
	if base <= 0 {
		// A file assembled as the meeting went records its zero point in the
		// append sidecar; live_notes_audio only has rows for files a merge pass
		// produced. Without this the fallback is the channel's first transcript
		// row, which starts at the first speech, not at the first recorded
		// sample.
		if state, stateErr := loadLiveNoteAppendState(
			filepath.Join(audioDir, liveNoteAppendSidecarName(raw)),
			filepath.Join(audioDir, name),
		); stateErr == nil && state != nil {
			base = state.Base
		}
	}
	if base <= 0 {
		base = bases[channel]
	}
	return base
}

// liveNoteTranscriptChannelBases maps each channel that carries transcript lines
// to its first segment timestamp — the zero point of that channel's merged file.
func liveNoteTranscriptChannelBases(token string) (map[string]int64, error) {
	rows, err := store.ReadDB().Query(
		`SELECT channel, MIN(started_at) FROM live_notes_segments
		  WHERE token = ? AND started_at > 0 GROUP BY channel`, token,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int64{}
	for rows.Next() {
		var channel string
		var at int64
		if err := rows.Scan(&channel, &at); err != nil {
			return nil, err
		}
		out[channel] = at
	}
	return out, rows.Err()
}

// liveNoteAudioOrigins returns the recorded zero point of each merged file, keyed
// by channel. Best effort: the rows only exist for files a merge pass produced in
// this version, and a missing origin falls back to the first segment timestamp.
func liveNoteAudioOrigins(token string) map[string]int64 {
	channels, err := ListLiveNoteAudioChannels(token)
	if err != nil {
		return nil
	}
	out := make(map[string]int64, len(channels))
	for _, channel := range channels {
		if channel.BaseAt > 0 {
			out[channel.Channel] = channel.BaseAt
		}
	}
	return out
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

// MeetingDiarizeTarget returns the folder the offline job reads: the absolute
// path and the owning project.
//
// The recorder writes dir_name, so the folder is resolved against the project
// path. Without that the task reports "meeting has no folder" and never splits
// anyone.
func MeetingDiarizeTarget(token string) (projectID int64, dirPath string, ok bool, err error) {
	var dirName, projectPath string
	err = store.ReadDB().QueryRow(
		`SELECT l.project_id, l.dir_name, COALESCE(p.path, '')
		   FROM live_notes l
		   LEFT JOIN projects p ON p.id = l.project_id
		  WHERE l.token = ?`, token,
	).Scan(&projectID, &dirName, &projectPath)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", false, nil
	}
	if err != nil {
		return 0, "", false, err
	}
	if dirName != "" && projectPath != "" {
		dirPath = MeetingDirPath(projectPath, dirName)
	}
	return projectID, dirPath, dirPath != "", nil
}
