package live

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"clawbench/internal/textutil"

	"clawbench/internal/httpx"
	"clawbench/internal/livenotes"
	"clawbench/internal/sharecore"
	"clawbench/internal/stt"
	"clawbench/internal/ws"

	"github.com/coder/websocket"
)

// Live-note streaming transcription.
//
// The publisher sends raw PCM for one channel over a WebSocket and receives
// transcript lines as they are recognized, instead of cutting the audio into
// files and posting each one. Two things fall out of that:
//
//   - Text appears while the person is still talking (the segment path could
//     only speak after a pause plus an upload plus a transcription round trip).
//   - The client stops caring which engine is configured. Doubao streams, and
//     Whisper cannot — so the SERVER picks: a streaming engine gets the frames
//     as they arrive, a buffered one gets them accumulated into a WAV every few
//     seconds. One client path, one endpoint, no capability flag to keep in
//     sync.
//
// The endpoint never decides what a "line" is by itself: both paths run the
// same commit rule below, so a meeting recorded on either engine produces the
// same shape of transcript.

const (
	// notesStreamCommitAfterMS ends a line once the engine has stopped revising
	// it for this long.
	//
	// A streaming engine has no "this utterance is finished" signal — it just
	// keeps returning the whole text of what it has heard so far. Stability is
	// the available substitute: when no new revision arrives for a moment, the
	// speaker has stopped, and what we hold is the line.
	notesStreamCommitAfterMS = 1200
	// notesStreamMaxLineMS force-commits a line that never goes quiet (someone
	// reading aloud without pausing), so the transcript does not become one
	// enormous row.
	notesStreamMaxLineMS = 15_000
	// notesStreamSilenceMS is how much quiet ends a buffered engine's chunk.
	notesStreamSilenceMS = 800
	// notesStreamBufferedMaxMS caps one buffered chunk regardless of silence.
	notesStreamBufferedMaxMS = 10_000
	// notesStreamTickMS is how often the commit rule is evaluated.
	notesStreamTickMS = 200
	// notesStreamMaxAudioBytes bounds one connection, matching the segment cap's
	// intent: a runaway client must not fill memory.
	notesStreamMaxAudioBytes = 64 << 20
)

// pendingDiarize carries the create-time "区分说话人" choice from the audio
// stream to the segment upload that creates the meeting row. Deleted on first
// use.
var pendingDiarize sync.Map

// pendingShareSecurityValue is the create-time access password/expiry for a
// meeting link, handed from the create request to the row created when the
// publisher attaches.
type pendingShareSecurityValue struct {
	passwordHash string
	expiresSet   bool
	expiresAt    any
}

// pendingShareSecurity carries the create-time link security for a meeting.
// Deleted on first use.
var pendingShareSecurity sync.Map

// notesStreamSampleRate is the PCM rate the client is told to send and the
// rate the buffered path labels its WAV with.
const notesStreamSampleRate = 16000

// notesStreamRelay is the per-connection state.
type notesStreamRelay struct {
	conn      *websocket.Conn
	token     string
	projectID int64
	channel   string
	speaker   string

	streaming stt.StreamingSTTProvider
	session   stt.StreamSession
	// utterances is the session's capability bit. When the engine closes one
	// sentence at a time, that boundary IS the line; when it does not, the line
	// has to be guessed from silence and length below.
	utterances bool

	mu sync.Mutex
	// commitMu serializes the writes. Two goroutines can commit now — the
	// results reader on a sentence boundary and the ticker on the length cap —
	// and an interleaved pair would store the lines out of order.
	commitMu sync.Mutex
	// current is the engine's latest full text for the line being spoken.
	current string
	// committed is how much of `current` already went to the database. A
	// streaming engine returns the whole utterance each time, so a line is
	// `current` minus this prefix.
	committed string
	// lineStart is when the current line's first audio arrived.
	lineStart time.Time
	// lastResultAt is when the engine last revised the text.
	lastResultAt time.Time
	// lastVoiceAt is when the channel last carried audio above the floor.
	lastVoiceAt time.Time

	// Buffered path: PCM waiting to be transcribed, and how long it spans.
	pending     []byte
	pendingFrom time.Time

	closed bool
}

// LiveNotesStreamWS handles WS /api/live-share/notes/stream.
//
// Query: token, channel, speaker.
// Client → server: binary PCM (16 kHz mono s16le), and {"type":"end"} to finish.
// Server → client: {"type":"partial","text":...} while a line is being revised,
//
//	{"type":"line","text":...,"startedAt":...,"durationMs":...} once it is stored,
//	{"type":"error","message":...} on failure.
func LiveNotesStreamWS(w http.ResponseWriter, r *http.Request) {
	projectPath, projectID, ok := liveNotesProject(w, r)
	if !ok {
		return
	}
	token := r.URL.Query().Get("token")
	if !sharecore.ValidToken(token) || !liveNotesOwnedByProject(token, projectPath, projectID) {
		http.NotFound(w, r)
		return
	}
	channel := r.URL.Query().Get("channel")
	if !validLiveNoteChannel(channel) {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "BadRequest")
		return
	}
	provider := stt.Current()
	if provider == nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusServiceUnavailable, "BadRequest")
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: ws.OriginPatterns(r)})
	if err != nil {
		slog.Error("live notes stream: accept failed", slog.String("error", err.Error()))
		return
	}
	defer func() { _ = conn.CloseNow() }()

	relay := &notesStreamRelay{
		conn:      conn,
		token:     token,
		projectID: projectID,
		channel:   channel,
		speaker:   textutil.TruncateRunes(strings.TrimSpace(r.URL.Query().Get("speaker")), liveNoteSpeakerMaxRunes, "…"),
	}
	// The meeting row is created before this socket attaches and already carries
	// the "区分说话人" choice, so nothing is seeded here. A `diarize=1` query
	// parameter is ignored on purpose.
	defer pendingDiarize.Delete(token)
	if s, isStreaming := provider.(stt.StreamingSTTProvider); isStreaming {
		relay.streaming = s
	}
	if err := relay.run(r.Context()); err != nil && !errors.Is(err, context.Canceled) {
		_ = sendNotesStreamMsg(conn, map[string]any{sttWSType: strReqError, messageKey: err.Error()})
	}
}

// run reads audio until the client stops, then flushes whatever is pending.
func (n *notesStreamRelay) run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	if n.streaming != nil {
		session, err := n.streaming.OpenStream(ctx, stt.StreamOptions{
			SampleRate: notesStreamSampleRate,
			Channels:   1,
			Bits:       16,
		})
		if err != nil {
			return err
		}
		n.session = session
		n.utterances = session.Utterances()
		defer session.Close()
		go n.forwardResults(ctx)
	}

	go n.tick(ctx)

	var total int
	for {
		mt, msg, err := n.conn.Read(ctx)
		if err != nil {
			break
		}
		switch mt {
		case websocket.MessageBinary:
			total += len(msg)
			if total > notesStreamMaxAudioBytes {
				return errors.New("audio exceeds limit")
			}
			if err := n.writeAudio(msg); err != nil {
				return err
			}
		case websocket.MessageText:
			var ctl struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(msg, &ctl) == nil && ctl.Type == "end" {
				n.finish(ctx)
				return nil
			}
		}
	}
	// Socket closed without an explicit end (tab closed, network dropped):
	// keep what was already recognized rather than discarding the line.
	n.finish(context.WithoutCancel(ctx))
	return nil
}

// writeAudio feeds one PCM frame to whichever engine path is in use.
func (n *notesStreamRelay) writeAudio(pcm []byte) error {
	if len(pcm) < 2 {
		return nil
	}
	now := time.Now()
	loud := stt.PeakRMS(pcm) >= notesStreamSilenceFloor

	n.mu.Lock()
	if n.lineStart.IsZero() && loud {
		n.lineStart = now
	}
	if loud {
		n.lastVoiceAt = now
	}
	if n.streaming == nil {
		n.pending = append(n.pending, pcm...)
		if n.pendingFrom.IsZero() {
			n.pendingFrom = now
		}
	}
	n.mu.Unlock()

	if n.streaming == nil {
		return nil
	}
	return n.session.Write(pcm)
}

// liveNoteLineDelta returns the part of the engine's text that has not been
// stored yet.
//
// A streaming engine re-sends the WHOLE session's text on every update, so the
// new line is normally `full` minus the prefix already committed. The engine
// also revises text it emitted a while ago ("呃，成龙" later arriving as the
// same sentence with 嗯), and then the committed text is no longer a prefix at
// all. Subtracting nothing in that case stored the entire meeting again as one
// row: a real meeting ended up with 14 such rows, one of them 2001 characters
// of re-emitted speech, which is what made the transcript read as one person
// repeating themselves and what buried the speaker labels.
//
// The line therefore starts where the two texts stop agreeing. Rows already
// written cannot be corrected retroactively, so the text the engine reworded
// after that point appears twice — a sentence's worth at most, instead of the
// whole meeting. Runes, not bytes: slicing mid-rune would store invalid UTF-8.
func liveNoteLineDelta(committed, full string) string {
	if committed == "" {
		return full
	}
	if rest, ok := strings.CutPrefix(full, committed); ok {
		return rest
	}
	a, b := []rune(committed), []rune(full)
	agree := 0
	for agree < len(a) && agree < len(b) && a[agree] == b[agree] {
		agree++
	}
	return string(b[agree:])
}

// forwardResults mirrors the engine's revisions to the client, and stores a line
// the moment the engine closes a sentence.
func (n *notesStreamRelay) forwardResults(ctx context.Context) {
	for res := range n.session.Results() {
		if res.Err != nil {
			_ = sendNotesStreamMsg(n.conn, map[string]any{sttWSType: strReqError, messageKey: res.Err.Error()})
			continue
		}
		if res.Text == "" {
			continue
		}
		n.mu.Lock()
		n.current = res.Text
		n.lastResultAt = time.Now()
		// The engine returns the WHOLE session's text every time, so what is new
		// is the part after what has already been stored.
		partial := liveNoteLineDelta(n.committed, res.Text)
		startedAt := n.lineStart
		n.mu.Unlock()
		if res.Utterance != "" {
			// The engine closed a sentence. Commit on that, not on a silence
			// guess: a line that waits for 1.2s of quiet runs past the end of the
			// sentence and swallows the next speaker's first words, which is what
			// made every row look like the same person talking.
			n.commit(ctx, res.Text, startedAt)
			continue
		}
		if partial != "" {
			_ = sendNotesStreamMsg(n.conn, map[string]any{sttWSType: "partial", liveNoteTextKey: partial})
		}
	}
}

// tick applies the commit rule on a fixed cadence.
func (n *notesStreamRelay) tick(ctx context.Context) {
	t := time.NewTicker(notesStreamTickMS * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n.commitIfDue(ctx)
		}
	}
}

// commitIfDue stores the current line when the engine has settled, or when the
// line has run long enough that waiting for silence would never end it.
//
// The settle rule only applies to engines that do NOT close sentences: there the
// end of a line can only be inferred from the engine going quiet. An engine that
// reports utterances has already said where the sentence ended, so settling on
// top of it would cut one sentence into two.
func (n *notesStreamRelay) commitIfDue(ctx context.Context) {
	if n.streaming == nil {
		n.commitBufferedIfDue(ctx)
		return
	}
	now := time.Now()
	n.mu.Lock()
	full := n.current
	text := strings.TrimSpace(liveNoteLineDelta(n.committed, full))
	settled := !n.utterances && !n.lastResultAt.IsZero() &&
		now.Sub(n.lastResultAt) >= notesStreamCommitAfterMS*time.Millisecond
	// The length cap stays either way: an engine that never closes a sentence
	// (someone reading aloud) must not leave the transcript empty until the
	// meeting ends.
	tooLong := !n.lineStart.IsZero() && now.Sub(n.lineStart) >= notesStreamMaxLineMS*time.Millisecond
	var startedAt time.Time
	if settled || tooLong {
		startedAt = n.lineStart
	}
	n.mu.Unlock()

	if text == "" || (!settled && !tooLong) {
		return
	}
	n.commit(ctx, full, startedAt)
}

// commitBufferedIfDue transcribes the accumulated chunk once it ends.
func (n *notesStreamRelay) commitBufferedIfDue(ctx context.Context) {
	now := time.Now()
	n.mu.Lock()
	if len(n.pending) < notesStreamSampleRate/2 { // under ~250 ms of audio
		n.mu.Unlock()
		return
	}
	quiet := now.Sub(n.lastVoiceAt) >= notesStreamSilenceMS*time.Millisecond
	tooLong := now.Sub(n.pendingFrom) >= notesStreamBufferedMaxMS*time.Millisecond
	if !quiet && !tooLong {
		n.mu.Unlock()
		return
	}
	pcm := n.pending
	from := n.pendingFrom
	n.pending = nil
	n.pendingFrom = time.Time{}
	n.mu.Unlock()

	text, err := transcribeLiveNoteSegment(ctx, stt.WAVFromPCM(pcm, notesStreamSampleRate))
	if err != nil {
		slog.Warn("live notes stream: transcribe failed", "channel", n.channel, "err", err)
		return
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	_ = sendNotesStreamMsg(n.conn, map[string]any{sttWSType: "partial", liveNoteTextKey: text})
	n.commitChunk(ctx, text, from)
}

// commit stores the part of the engine's session text that has not been stored
// yet.
//
// `full` is the engine's whole-session text. Remembering it is what keeps the
// next line from repeating this one.
func (n *notesStreamRelay) commit(ctx context.Context, full string, startedAt time.Time) {
	n.commitMu.Lock()
	defer n.commitMu.Unlock()
	n.mu.Lock()
	text := strings.TrimSpace(liveNoteLineDelta(n.committed, full))
	// Remember the session text before the write: a slow database must not make
	// the next line inherit this one's text.
	n.committed = full
	n.mu.Unlock()
	n.storeLine(ctx, text, startedAt)
}

// commitChunk stores one chunk a buffered engine transcribed on its own.
//
// There is no session text to subtract: each chunk was recognized in isolation.
// Running it through the delta dropped a chunk whose transcription happened to
// begin with the previous one ("谢谢大家" said twice).
func (n *notesStreamRelay) commitChunk(ctx context.Context, text string, startedAt time.Time) {
	n.commitMu.Lock()
	defer n.commitMu.Unlock()
	n.storeLine(ctx, strings.TrimSpace(text), startedAt)
}

// storeLine writes one line and tells the client it is final. The caller holds
// commitMu.
func (n *notesStreamRelay) storeLine(ctx context.Context, text string, startedAt time.Time) {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	if startedAt.IsZero() {
		startedAt = n.lineStart
	}
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	duration := time.Since(startedAt).Milliseconds()
	// Reset before the write: a slow database must not make the next line
	// inherit this one's text. An empty line resets too — a sentence boundary
	// whose text was already stored as a prefix still ends the line.
	n.current = ""
	n.lastResultAt = time.Time{}
	n.lineStart = time.Time{}
	n.mu.Unlock()

	if text == "" {
		return
	}

	seg := livenotes.LiveNoteSegment{
		Channel:    n.channel,
		Speaker:    n.speaker,
		StartedAt:  startedAt.UnixMilli(),
		DurationMS: capInt64(duration, liveNoteSegmentMaxDurationMS),
		Text:       textutil.TruncateRunes(text, liveNoteTextMaxRunes, "…"),
	}
	id, err := livenotes.AppendLiveNoteSegment(ctx, n.token, n.projectID, seg)
	if err != nil {
		slog.Error("live notes stream: append failed", "err", err)
		return
	}
	// The row id is not decoration: the client merges transcript rows by id and
	// drops anything without one, so omitting it left the panel empty for the
	// whole meeting while the database was filling up correctly.
	_ = sendNotesStreamMsg(n.conn, map[string]any{
		sttWSType:       "line",
		"id":            id,
		liveNoteTextKey: seg.Text,
		"channel":       seg.Channel,
		"speaker":       seg.Speaker,
		"startedAt":     seg.StartedAt,
		"durationMs":    seg.DurationMS,
	})
}

// finish flushes the last line and closes the engine session.
func (n *notesStreamRelay) finish(ctx context.Context) {
	if n.streaming != nil && n.session != nil {
		_ = n.session.Finish()
		// The engine answers the finish with its final text; wait briefly so the
		// last sentence is not dropped.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			n.mu.Lock()
			done := n.current != "" && n.lastResultAt.After(time.Now().Add(-500*time.Millisecond))
			n.mu.Unlock()
			if done {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	// Flush whatever is pending regardless of the quiet/age gate: the meeting
	// is over, so there will never be more audio to satisfy it.
	n.flushBuffered(ctx)
	n.mu.Lock()
	full := n.current
	startedAt := n.lineStart
	n.mu.Unlock()
	// Commit BEFORE marking closed: commit() refuses to run on a closed relay,
	// so the other order silently dropped the last sentence of every meeting.
	n.commit(ctx, full, startedAt)
	n.mu.Lock()
	n.closed = true
	n.mu.Unlock()
}

// flushBuffered transcribes everything still buffered, ignoring the gate.
func (n *notesStreamRelay) flushBuffered(ctx context.Context) {
	n.mu.Lock()
	if len(n.pending) < notesStreamSampleRate/2 {
		n.mu.Unlock()
		return
	}
	pcm := n.pending
	from := n.pendingFrom
	n.pending = nil
	n.pendingFrom = time.Time{}
	n.mu.Unlock()

	text, err := transcribeLiveNoteSegment(ctx, stt.WAVFromPCM(pcm, notesStreamSampleRate))
	if err != nil {
		slog.Warn("live notes stream: final transcribe failed", "channel", n.channel, "err", err)
		return
	}
	if text = strings.TrimSpace(text); text == "" {
		return
	}
	_ = sendNotesStreamMsg(n.conn, map[string]any{sttWSType: "partial", liveNoteTextKey: text})
	n.commitChunk(ctx, text, from)
}

// notesStreamSilenceFloor is the peak level below which a frame carries no
// speech. Same scale as the client's gate (0..1), set low on purpose: this only
// decides when a buffered chunk ends, and ending early loses words.
const notesStreamSilenceFloor = 0.004

// sendNotesStreamMsg writes one JSON message.
func sendNotesStreamMsg(conn *websocket.Conn, msg map[string]any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, data)
}
