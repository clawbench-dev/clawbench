package stt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
)

// Doubao realtime (streaming) recognition — protocol 2.0.
//
// This is the JSON "Realtime" event protocol, not the older binary SAUC frames
// (the `/api/v3/sauc/bigmodel_async` endpoint). The differences that matter
// here:
//
//   - Frames are plain JSON text, one event per frame, with no sequence numbers.
//   - The session is created explicitly (`session.create`) and the server
//     acknowledges it (`session.created`) before audio may be appended.
//   - End-of-speech is detected by the server (`turn_detection: server_vad`),
//     which emits `input_audio_buffer.speech_stopped` and a `completed`
//     transcript per segment. The final revision is therefore already in the
//     `completed` event; there is no separate "second pass" switch to turn on.
//   - The session ends only after `session.close` → `session.closed`; closing
//     the socket first drops whatever the server had not finished.
const (
	// doubaoRealtimePath is the 2.0 realtime recognition endpoint.
	doubaoRealtimePath = "/api/v3/speech-to-text/realtime"

	// doubaoRealtimeModel is the model the 2.0 endpoint serves.
	doubaoRealtimeModel = "seed-asr-realtime-2.0"

	// doubaoRealtimeDelay is the latency/accuracy trade-off. `high` is the
	// documented default and the better-recognizing of the two.
	doubaoRealtimeDelay = "high"

	// doubaoRealtimeAckTimeout bounds the wait for `session.created`. Audio
	// appended before it is acknowledged is rejected by the server, so the
	// session is not usable until this lands. It runs while the user is still
	// speaking (the handler opens the session on the `start` control frame),
	// hence the generous bound rather than a snappy one.
	doubaoRealtimeAckTimeout = 8 * time.Second

	// doubaoMaxHotwords bounds the keyword list sent with one session. The
	// `high` delay tier accepts up to 5000 words; the list we build from a
	// project's documents is far shorter, so this only guards against a pasted
	// dictionary.
	doubaoMaxHotwords = 500
)

// keyType is the JSON key naming an event or a nested payload kind.
const keyType = "type"

// Event types, verbatim from the protocol.
const (
	doubaoEvtSessionCreated = "session.created"
	doubaoEvtSessionClosed  = "session.closed"
	doubaoEvtSessionFailed  = "session.failed"
	doubaoEvtPartial        = "conversation.item.input_audio_transcription.partial"
	doubaoEvtCompleted      = "conversation.item.input_audio_transcription.completed"
)

// doubaoRealtimeEvent is one server event. Only the fields the loop uses are
// decoded; the protocol carries many more (VAD marks, item bookkeeping, usage)
// that have no effect on the transcript.
type doubaoRealtimeEvent struct {
	Type              string               `json:"type"`
	ItemID            string               `json:"item_id"`
	PartialTranscript string               `json:"partial_transcript"`
	Transcript        string               `json:"transcript"`
	Error             *doubaoRealtimeError `json:"error"`
}

// doubaoRealtimeError is the body of `session.failed` (and of any other event
// that reports a failure). Codes are strings here, unlike the numeric codes of
// the flash endpoint.
type doubaoRealtimeError struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Param   string `json:"param"`
}

// String keeps the engine's own wording visible: without it every failure reads
// the same and cannot be diagnosed from the screen.
func (e *doubaoRealtimeError) String() string {
	if e == nil {
		return ""
	}
	parts := make([]string, 0, 4)
	if e.Code != "" {
		parts = append(parts, "code "+e.Code)
	}
	if e.Param != "" {
		parts = append(parts, e.Param)
	}
	if e.Message != "" {
		parts = append(parts, e.Message)
	}
	if e.Type != "" && len(parts) == 0 {
		parts = append(parts, e.Type)
	}
	if len(parts) == 0 {
		return "unknown error"
	}
	return strings.Join(parts, ": ")
}

// failure renders the event's error for the user. A `session.failed` without a
// body still has to say something: an empty reason is indistinguishable from a
// successful empty transcript.
func (ev *doubaoRealtimeEvent) failure() string {
	if ev.Error != nil {
		return ev.Error.String()
	}
	return "session failed without a reason"
}

// doubaoRealtimeSession is one live recognition session.
type doubaoRealtimeSession struct {
	conn    volcConn
	results chan StreamResult
	done    chan struct{}

	// ctx is derived from the caller's context and cancelled by Close, so an
	// in-flight write is abandoned instead of running to its 15s timeout.
	ctx    context.Context
	cancel context.CancelFunc

	// writeMu serializes events on the wire: two concurrent writers would
	// interleave JSON frames, and the server reads one event per frame.
	writeMu sync.Mutex

	mu       sync.Mutex
	finished bool
	closed   bool
}

// OpenStream starts a live recognition session.
func (p *DoubaoProvider) OpenStream(ctx context.Context, opts StreamOptions) (StreamSession, error) {
	if strings.TrimSpace(p.APIKey) == "" {
		return nil, errors.New("stt: doubao API key is required")
	}

	rate := opts.SampleRate
	if rate <= 0 {
		rate = 16000
	}

	base := p.BaseURL
	if base == "" {
		base = DoubaoBaseURL
	}
	wsURL := strings.TrimRight(base, "/")
	wsURL = strings.Replace(wsURL, "https://", "wss://", 1)
	wsURL = strings.Replace(wsURL, "http://", "ws://", 1)
	wsURL += doubaoRealtimePath

	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: map[string][]string{
			"X-Api-Key":         {p.APIKey},
			"X-Api-Resource-Id": {p.resourceID()},
			"X-Api-Request-Id":  {uuid.NewString()},
		},
	})
	if err != nil {
		// A successful upgrade hands the connection to Conn and nils the body;
		// only a failed dial leaves a response body to drain.
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return nil, fmt.Errorf("stt: doubao realtime dial: %w", err)
	}
	// Recognition results can be large; the default 32 KiB read limit truncates
	// them once the transcript grows past a few sentences.
	conn.SetReadLimit(1 << 20)

	sessionCtx, cancel := context.WithCancel(ctx)
	s := &doubaoRealtimeSession{
		conn:    conn,
		results: make(chan StreamResult, 8),
		done:    make(chan struct{}),
		ctx:     sessionCtx,
		cancel:  cancel,
	}

	if err := s.send(sessionCreateEvent(p, rate, opts)); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "send session.create")
		cancel()
		return nil, fmt.Errorf("stt: send session.create: %w", err)
	}
	// The server rejects audio that arrives before it acknowledges the session,
	// so the ack is part of opening, not of the first result.
	if err := s.waitCreated(); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "session create failed")
		cancel()
		return nil, err
	}

	go s.readLoop(sessionCtx)
	return s, nil
}

// sessionCreateEvent builds the `session.create` body.
//
// The recognition switches (ITN / punctuation / smoothing / Chinese variant)
// are carried over from the flash endpoint. The 2.0 guide documents only
// model + delay, and unknown fields are ignored by the server, so these are
// harmless if the model does not honor them.
func sessionCreateEvent(p *DoubaoProvider, rate int, opts StreamOptions) map[string]any {
	endWindow := p.EndWindowSize
	if endWindow <= 0 {
		endWindow = 800
	}
	transcription := map[string]any{
		"model":       doubaoRealtimeModel,
		"delay":       doubaoRealtimeDelay,
		"enable_itn":  p.EnableITN,
		"enable_punc": p.EnablePunc,
		"enable_ddc":  p.EnableDDC,
	}
	if p.OutputZHVariant != "" {
		transcription["output_zh_variant"] = p.OutputZHVariant
	}
	if words := clampHotwords(opts.Hotwords, doubaoMaxHotwords); len(words) > 0 {
		transcription["keywords"] = words
	}
	ev := map[string]any{
		keyType:    "session.create",
		"event_id": uuid.NewString(),
		"session": map[string]any{
			keyType: "transcription",
			"audio": map[string]any{
				"input": map[string]any{
					"format":        map[string]any{keyType: "pcm", "rate": rate},
					"transcription": transcription,
					"turn_detection": map[string]any{
						keyType:               "server_vad",
						"silence_duration_ms": endWindow,
					},
				},
			},
		},
	}
	// Context rides at the TOP LEVEL of the event, not inside `session`:
	// `session.extension` is silently ignored by the server, while the event's
	// own `extension` is parsed (verified against the live endpoint).
	if ctxText := strings.TrimSpace(opts.Context); ctxText != "" {
		ev["extension"] = map[string]any{
			"request": map[string]any{
				"context": []map[string]any{{
					"role": "user",
					"content": []map[string]any{{
						keyType: "input_text",
						"text":  ctxText,
					}},
				}},
			},
		}
	}
	return ev
}

// waitCreated blocks until the server acknowledges the session.
func (s *doubaoRealtimeSession) waitCreated() error {
	ctx, cancel := context.WithTimeout(s.ctx, doubaoRealtimeAckTimeout)
	defer cancel()
	for {
		typ, data, err := s.conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("stt: doubao realtime session not created: %w", err)
		}
		if typ != websocket.MessageText {
			continue
		}
		var ev doubaoRealtimeEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			continue
		}
		if ev.Error != nil || ev.Type == doubaoEvtSessionFailed {
			return fmt.Errorf("stt: doubao realtime: %s", ev.failure())
		}
		if ev.Type == doubaoEvtSessionCreated {
			return nil
		}
	}
}

// Write sends one chunk of PCM audio.
func (s *doubaoRealtimeSession) Write(pcm []byte) error {
	if len(pcm) == 0 {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	stopped := s.closed || s.finished
	s.mu.Unlock()
	if stopped {
		return errors.New("stt: stream already finished")
	}
	return s.send(map[string]any{
		keyType:    "input_audio_buffer.append",
		"event_id": uuid.NewString(),
		"audio":    base64.StdEncoding.EncodeToString(pcm),
	})
}

// Finish tells the engine that no more audio will arrive. The final transcript
// arrives after this, when the server closes the session.
func (s *doubaoRealtimeSession) Finish() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	if s.finished || s.closed {
		s.mu.Unlock()
		return nil
	}
	s.finished = true
	s.mu.Unlock()
	return s.send(map[string]any{
		keyType:    "session.close",
		"event_id": uuid.NewString(),
	})
}

// Results streams recognition updates until the session ends.
func (s *doubaoRealtimeSession) Results() <-chan StreamResult { return s.results }

// Utterances reports that the engine closes one sentence at a time: every
// `completed` event is a segment the server has finished with.
func (s *doubaoRealtimeSession) Utterances() bool { return true }

// Close releases the connection. Safe to call more than once.
//
// It deliberately does not take writeMu: cancelling the session context aborts
// a write that is stuck on an unresponsive upstream, and closing the socket
// unblocks it as well. Waiting for the writer lock would hold the caller for
// the full write timeout.
func (s *doubaoRealtimeSession) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	close(s.done)
	_ = s.conn.Close(websocket.StatusNormalClosure, "")
}

// send marshals one event and writes it as a text frame.
func (s *doubaoRealtimeSession) send(ev map[string]any) error {
	payload, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	return s.conn.Write(writeCtx, websocket.MessageText, payload)
}

// segmentLedger keeps the sentences the server has closed, in order, plus the
// text of the sentence it is still revising.
//
// Keyed by item id so a resent `completed` replaces that sentence rather than
// appending it a second time.
type segmentLedger struct {
	order     []string
	texts     map[string]string
	closed    map[string]bool
	announced map[string]bool
	partial   string
}

func newSegmentLedger() *segmentLedger {
	return &segmentLedger{
		texts:     map[string]string{},
		closed:    map[string]bool{},
		announced: map[string]bool{},
	}
}

// full is the whole transcript so far: the closed sentences in order, then the
// sentence still being revised.
func (l *segmentLedger) full() string {
	parts := make([]string, 0, len(l.order)+1)
	for _, id := range l.order {
		parts = append(parts, l.texts[id])
	}
	if l.partial != "" {
		parts = append(parts, l.partial)
	}
	return strings.Join(parts, "")
}

// revise records the in-progress text of the sentence being spoken.
func (l *segmentLedger) revise(text string) { l.partial = text }

// stalePartial reports whether a partial belongs to a sentence already closed.
// The server can still emit one after the `completed` (observed: the partial
// carried a trailing full stop the completed text did not), and taking it would
// make the transcript go backwards on screen.
func (l *segmentLedger) stalePartial(id string) bool {
	return id != "" && l.closed[id]
}

// close records a `completed` segment and returns the sentence to announce as an
// utterance boundary — empty for a repeat, which is the server re-sending a
// sentence the caller has already stored.
func (l *segmentLedger) close(id, text string) string {
	if id == "" {
		id = fmt.Sprintf("#%d", len(l.order))
	}
	if _, seen := l.texts[id]; !seen {
		l.order = append(l.order, id)
	}
	l.texts[id] = text
	l.closed[id] = true
	l.partial = ""
	if l.announced[id] {
		return ""
	}
	l.announced[id] = true
	return text
}

// readLoop republishes the transcript as it grows.
//
// The protocol reports each segment twice: `partial` while it is being revised
// and `completed` once the server has closed it. The contract here is "the whole
// transcript so far", so completed segments are kept in order and the current
// partial is appended to them.
//
// Each `completed` also carries that segment's own text, which is forwarded as
// StreamResult.Utterance: it is the server's end-of-utterance signal, and the
// only reliable line boundary a caller storing rows can use.
func (s *doubaoRealtimeSession) readLoop(ctx context.Context) {
	defer close(s.results)

	ledger := newSegmentLedger()
	var last string
	// emit publishes one update. An unchanged text is skipped unless it closes an
	// utterance: `completed` can carry exactly the text the last `partial` already
	// showed, and dropping it would drop the line boundary with it.
	emit := func(text, utterance string) bool {
		if text == last && utterance == "" {
			return true
		}
		last = text
		return s.emit(StreamResult{Text: text, Utterance: utterance})
	}

	for {
		typ, data, err := s.conn.Read(ctx)
		if err != nil {
			break
		}
		if typ != websocket.MessageText {
			continue
		}
		var ev doubaoRealtimeEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			continue
		}
		if ev.Error != nil || ev.Type == doubaoEvtSessionFailed {
			// Bad key, missing authorization, rejected audio: surface the
			// engine's reason instead of ending as a successful empty transcript.
			s.emit(StreamResult{Err: fmt.Errorf("stt: doubao realtime: %s", ev.failure())})
			return
		}
		switch ev.Type {
		case doubaoEvtPartial:
			if ledger.stalePartial(ev.ItemID) {
				continue
			}
			ledger.revise(ev.PartialTranscript)
			if !emit(ledger.full(), "") {
				return
			}
		case doubaoEvtCompleted:
			// close first: full() must see the segment this event just added.
			utterance := ledger.close(ev.ItemID, ev.Transcript)
			if !emit(ledger.full(), utterance) {
				return
			}
		case doubaoEvtSessionClosed:
			// Everything the server had is already in `completed` events; this
			// is the point where the text is final.
			s.emit(StreamResult{Text: ledger.full(), Final: true})
			return
		}
	}

	// The socket ended without `session.closed`. Publish what was accumulated
	// rather than leaving the caller with nothing.
	s.emit(StreamResult{Text: ledger.full(), Final: true})
}

// emit delivers a result unless the session has been closed.
func (s *doubaoRealtimeSession) emit(r StreamResult) bool {
	select {
	case s.results <- r:
		return true
	case <-s.done:
		return false
	}
}

// volcConn is the part of *websocket.Conn the session drives. It is an
// interface so a test can substitute a connection whose writes block, which is
// the only way to prove Close does not wait for a stalled upstream.
type volcConn interface {
	Read(ctx context.Context) (websocket.MessageType, []byte, error)
	Write(ctx context.Context, typ websocket.MessageType, p []byte) error
	Close(code websocket.StatusCode, reason string) error
}
