package stt

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
)

// Doubao streaming (bidirectional WebSocket) protocol constants.
//
// Every frame is a 4-byte header followed by an optional 4-byte sequence
// number, a 4-byte payload length and the payload itself:
//
//	byte 0: (protocol version << 4) | header size in 4-byte units
//	byte 1: (message type << 4)    | message-type-specific flags
//	byte 2: (serialization << 4)   | compression
//	byte 3: reserved
//
// A sequence number is present only when bit 0x1 is set. On a *client* frame bit
// 0x2 means "negative sequence" (which does carry one); on a *server* frame the
// same bit means "this is the last result packet" and no sequence follows. Using
// the client meaning on the receive path strips four bytes that are not there
// and silently drops the frame carrying the final revision — the last sentence
// then ends up one or two characters short.
const (
	doubaoStreamPath = "/api/v3/sauc/bigmodel_async"

	volcHeaderBytes = 4

	volcMsgFullClientRequest   = 0x1
	volcMsgAudioOnlyRequest    = 0x2
	volcMsgFullServerResponse  = 0x9
	volcMsgAudioServerResponse = 0xB
	volcMsgError               = 0xF

	volcFlagNoSequence  = 0x0
	volcFlagPosSequence = 0x1
	volcFlagNegSequence = 0x2

	// volcFlagServerLast is the server-side meaning of bit 0x2: the engine has
	// nothing left to revise, and this packet carries the final text.
	volcFlagServerLast = 0x2

	volcSerializationJSON = 0x1
	volcSerializationNone = 0x0

	volcCompressionGzip = 0x1
	volcCompressionNone = 0x0

	// doubaoFirstAudioSequence is where audio packets start counting. The
	// server assigns sequence 1 to the initial (full client request) frame and
	// rejects a stream whose first audio packet claims 1.
	doubaoFirstAudioSequence = 2

	// doubaoContextRuneLimit keeps the injected context inside the API's
	// 100-token budget for context + hotwords; longer input is truncated by the
	// server anyway, and cutting it ourselves keeps the request small.
	doubaoContextRuneLimit = 200
)

// doubaoStreamRequest is the initial (full client request) payload.
type doubaoStreamRequest struct {
	User    doubaoUser          `json:"user"`
	Audio   doubaoStreamAudio   `json:"audio"`
	Request doubaoStreamOptions `json:"request"`
}

type doubaoStreamAudio struct {
	Format  string `json:"format"`
	Rate    int    `json:"rate"`
	Bits    int    `json:"bits"`
	Channel int    `json:"channel"`
}

type doubaoStreamOptions struct {
	ModelName       string        `json:"model_name"`
	EnableITN       bool          `json:"enable_itn"`
	EnablePunc      bool          `json:"enable_punc"`
	EnableDDC       bool          `json:"enable_ddc"`
	OutputZHVariant string        `json:"output_zh_variant,omitempty"`
	ResultType      string        `json:"result_type"`
	EndWindowSize   int           `json:"end_window_size,omitempty"`
	EnableNonstream bool          `json:"enable_nonstream"`
	Corpus          *doubaoCorpus `json:"corpus,omitempty"`
}

// doubaoCorpus carries context. The API takes `context` as a JSON *string*
// (nested JSON), not as an object — sending an object is rejected.
type doubaoCorpus struct {
	Context string `json:"context,omitempty"`
}

// doubaoStreamResponse is the decoded server frame.
type doubaoStreamResponse struct {
	Result struct {
		Text string `json:"text"`
	} `json:"result"`
	Error string `json:"error"`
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
	channels := opts.Channels
	if channels <= 0 {
		channels = 1
	}
	bits := opts.Bits
	if bits <= 0 {
		bits = 16
	}

	base := p.BaseURL
	if base == "" {
		base = DoubaoBaseURL
	}
	wsURL := strings.TrimRight(base, "/")
	wsURL = strings.Replace(wsURL, "https://", "wss://", 1)
	wsURL = strings.Replace(wsURL, "http://", "ws://", 1)
	wsURL += doubaoStreamPath

	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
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
		return nil, fmt.Errorf("stt: doubao stream dial: %w", err)
	}
	// Recognition results can be large; the default 32 KiB read limit truncates
	// them once the transcript grows past a few sentences.
	conn.SetReadLimit(1 << 20)

	req := doubaoStreamRequest{
		User:  doubaoUser{UID: "clawbench"},
		Audio: doubaoStreamAudio{Format: "pcm", Rate: rate, Bits: bits, Channel: channels},
		Request: doubaoStreamOptions{
			ModelName:       doubaoModelName,
			EnableITN:       p.EnableITN,
			EnablePunc:      p.EnablePunc,
			EnableDDC:       p.EnableDDC,
			OutputZHVariant: p.OutputZHVariant,
			ResultType:      "full",
			EndWindowSize:   p.EndWindowSize,
			EnableNonstream: p.EnableNonstream,
		},
	}
	if ctxText := doubaoContextPayload(opts.Context); ctxText != "" {
		req.Request.Corpus = &doubaoCorpus{Context: ctxText}
	}

	payload, err := json.Marshal(req)
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, "encode request")
		return nil, fmt.Errorf("stt: encode stream request: %w", err)
	}
	if err := writeVolcFrame(ctx, conn, volcMsgFullClientRequest, volcFlagNoSequence,
		volcSerializationJSON, volcCompressionGzip, nil, payload); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "send request")
		return nil, fmt.Errorf("stt: send stream request: %w", err)
	}

	sessionCtx, cancel := context.WithCancel(ctx)
	s := &doubaoStreamSession{
		conn:    conn,
		results: make(chan StreamResult, 8),
		done:    make(chan struct{}),
		ctx:     sessionCtx,
		cancel:  cancel,
		seq:     doubaoFirstAudioSequence,
	}
	go s.readLoop(sessionCtx)
	return s, nil
}

// doubaoContextPayload wraps free-form text into the dialog-context JSON string
// the API expects, truncating to the documented token budget.
func doubaoContextPayload(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) > doubaoContextRuneLimit {
		runes = runes[len(runes)-doubaoContextRuneLimit:]
	}
	payload, err := json.Marshal(map[string]any{
		"context_type": "dialog_ctx",
		"context_data": []map[string]string{{"speaker": "user", "text": string(runes)}},
	})
	if err != nil {
		return ""
	}
	return string(payload)
}

// writeVolcFrame encodes and sends one protocol frame.
func writeVolcFrame(ctx context.Context, conn volcConn, msgType, flags, serialization, compression byte, seq *int32, payload []byte) error {
	frame, err := volcEncodeFrame(msgType, flags, serialization, compression, seq, payload)
	if err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return conn.Write(writeCtx, websocket.MessageBinary, frame)
}

// volcEncodeFrame builds one protocol frame.
func volcEncodeFrame(msgType, flags, serialization, compression byte, seq *int32, payload []byte) ([]byte, error) {
	if compression == volcCompressionGzip {
		compressed, err := gzipPayload(payload)
		if err != nil {
			return nil, err
		}
		payload = compressed
	}

	buf := make([]byte, 0, volcHeaderBytes+8+len(payload))
	buf = append(
		buf,
		(0x1<<4)|0x1, // protocol version 1, header size 1 (4 bytes)
		(msgType<<4)|flags,
		(serialization<<4)|compression,
		0x0,
	)
	if seq != nil {
		//nolint:gosec // the wire format is a 32-bit field; negative values are the protocol's end-of-stream marker
		buf = binary.BigEndian.AppendUint32(buf, uint32(*seq))
	}
	//nolint:gosec // frame payloads are far below 4 GiB (capped by the caller)
	buf = binary.BigEndian.AppendUint32(buf, uint32(len(payload)))
	return append(buf, payload...), nil
}

// volcDecodeFrame splits a server frame into its message type, flags and
// payload.
func volcDecodeFrame(data []byte) (msgType, flags byte, payload []byte, err error) {
	if len(data) < volcHeaderBytes {
		return 0, 0, nil, fmt.Errorf("stt: short frame (%d bytes)", len(data))
	}
	headerSize := int(data[0]&0x0F) * 4
	if headerSize < volcHeaderBytes || len(data) < headerSize {
		return 0, 0, nil, fmt.Errorf("stt: bad header size (%d)", headerSize)
	}
	msgType = data[1] >> 4
	flags = data[1] & 0x0F
	compression := data[2] & 0x0F

	rest := data[headerSize:]
	// On a server frame only bit 0x1 announces a sequence number; bit 0x2 is the
	// "last packet" marker and carries none (see the constants at the top).
	if flags&volcFlagPosSequence != 0 {
		if len(rest) < 4 {
			return 0, 0, nil, errors.New("stt: truncated sequence number")
		}
		rest = rest[4:]
	}
	if len(rest) < 4 {
		return 0, 0, nil, errors.New("stt: truncated payload length")
	}
	size := int(binary.BigEndian.Uint32(rest[:4]))
	rest = rest[4:]
	if size > len(rest) {
		return 0, 0, nil, fmt.Errorf("stt: payload size %d exceeds frame (%d)", size, len(rest))
	}
	payload = rest[:size]
	if compression == volcCompressionGzip && len(payload) > 0 {
		payload, err = gzipReader(payload)
		if err != nil {
			return 0, 0, nil, fmt.Errorf("stt: gunzip payload: %w", err)
		}
	}
	return msgType, flags, payload, nil
}

func gzipPayload(p []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(p); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gzipReader(p []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(p))
	if err != nil {
		return nil, err
	}
	defer func() { _ = zr.Close() }()
	return io.ReadAll(zr)
}

// volcConn is the part of *websocket.Conn the session drives. It is an
// interface so a test can substitute a connection whose writes block, which is
// the only way to prove Close does not wait for a stalled upstream.
type volcConn interface {
	Read(ctx context.Context) (websocket.MessageType, []byte, error)
	Write(ctx context.Context, typ websocket.MessageType, p []byte) error
	Close(code websocket.StatusCode, reason string) error
}

// doubaoStreamSession is one live recognition session.
type doubaoStreamSession struct {
	conn    volcConn
	results chan StreamResult
	done    chan struct{}

	// ctx is derived from the caller's context and cancelled by Close, so an
	// in-flight write is abandoned instead of running to its 15s timeout.
	ctx    context.Context
	cancel context.CancelFunc

	// writeMu serializes frames on the wire (order matters: audio packets and
	// the end marker share one sequence space) without holding the state lock
	// across the network write.
	writeMu sync.Mutex

	mu       sync.Mutex
	seq      int32
	finished bool
	closed   bool
}

// Write sends one chunk of PCM audio.
func (s *doubaoStreamSession) Write(pcm []byte) error {
	if len(pcm) == 0 {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	if s.closed || s.finished {
		s.mu.Unlock()
		return errors.New("stt: stream already finished")
	}
	seq := s.seq
	s.seq++
	s.mu.Unlock()
	return writeVolcFrame(s.ctx, s.conn, volcMsgAudioOnlyRequest, volcFlagPosSequence,
		volcSerializationNone, volcCompressionGzip, &seq, pcm)
}

// Finish tells the engine that no more audio will arrive.
func (s *doubaoStreamSession) Finish() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.mu.Lock()
	if s.finished || s.closed {
		s.mu.Unlock()
		return nil
	}
	s.finished = true
	seq := -s.seq
	s.mu.Unlock()
	return writeVolcFrame(s.ctx, s.conn, volcMsgAudioOnlyRequest, volcFlagNegSequence,
		volcSerializationNone, volcCompressionGzip, &seq, nil)
}

// Results streams recognition updates until the session ends.
func (s *doubaoStreamSession) Results() <-chan StreamResult { return s.results }

// Close releases the connection. Safe to call more than once.
//
// It deliberately does not take writeMu: cancelling the session context aborts
// a write that is stuck on an unresponsive upstream, and closing the socket
// unblocks it as well. Waiting for the writer lock would hold the caller for
// the full write timeout.
func (s *doubaoStreamSession) Close() {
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

// readLoop decodes server frames and republishes cumulative transcripts.
//
// The engine marks its last packet with volcFlagServerLast; that packet carries
// the final revision, so the loop ends there instead of waiting for the socket
// to close. Ending on the close instead is what loses the last character or
// two: the revision that completes the sentence arrives in that packet, and a
// close-triggered exit publishes whatever the previous partial said.
func (s *doubaoStreamSession) readLoop(ctx context.Context) {
	defer close(s.results)

	var last string
	for {
		_, data, err := s.conn.Read(ctx)
		if err != nil {
			break
		}
		msgType, flags, payload, err := volcDecodeFrame(data)
		if err != nil {
			continue
		}
		if msgType == volcMsgError {
			// A 0xF frame carries the reason (bad key, missing authorization,
			// exhausted quota). Dropping it would end the session as a
			// successful empty transcript, so surface it and stop.
			s.emit(StreamResult{Err: doubaoErrorFromPayload(payload)})
			return
		}
		if msgType != volcMsgFullServerResponse && msgType != volcMsgAudioServerResponse {
			continue
		}
		var resp doubaoStreamResponse
		if err := json.Unmarshal(payload, &resp); err != nil {
			continue
		}
		if resp.Error != "" {
			s.emit(StreamResult{Err: fmt.Errorf("stt: doubao stream error: %s", resp.Error)})
			return
		}
		changed := resp.Result.Text != "" && resp.Result.Text != last
		if changed {
			last = resp.Result.Text
		}
		// The last packet carries the final revision, so it goes out as `done`
		// directly: publishing it as a partial first would make the client
		// rewrite the text and then replace it again in the same breath.
		//
		// Deliberately NOT ending on "every sentence is definite": the engine
		// marks a sentence definite whenever a pause closed it, and its frames
		// lag the audio it has been sent. Pause, say two more words, release —
		// and the frame that arrives after `end` can still be the old
		// all-definite one, which would finalize the transcript without those
		// two words. Only the last-packet flag says "nothing left to revise".
		if flags&volcFlagServerLast != 0 {
			s.emit(StreamResult{Text: last, Final: true})
			return
		}
		if changed && !s.emit(StreamResult{Text: last}) {
			return
		}
	}

	s.emit(StreamResult{Text: last, Final: true})
}

// doubaoStreamError is the body of a 0xF error frame. Volcano reports failures
// as {"error":"...","code":45000001,"message":"..."}, but the value types vary
// between error classes, so error and code are kept raw.
type doubaoStreamError struct {
	Error   json.RawMessage `json:"error"`
	Code    json.RawMessage `json:"code"`
	Message string          `json:"message"`
}

// doubaoErrorFromPayload turns an error frame into a Go error, keeping the code
// and message the engine sent. An undecodable payload is reported verbatim so
// the user sees what the engine actually said.
func doubaoErrorFromPayload(payload []byte) error {
	var e doubaoStreamError
	if err := json.Unmarshal(payload, &e); err != nil {
		return fmt.Errorf("stt: doubao stream error: %s", truncate(payload))
	}
	parts := make([]string, 0, 3)
	if code := rawJSONText(e.Code); code != "" {
		parts = append(parts, "code "+code)
	}
	if e.Message != "" {
		parts = append(parts, e.Message)
	}
	if msg := rawJSONText(e.Error); msg != "" {
		parts = append(parts, msg)
	}
	if len(parts) == 0 {
		return fmt.Errorf("stt: doubao stream error: %s", truncate(payload))
	}
	return fmt.Errorf("stt: doubao stream error: %s", strings.Join(parts, ": "))
}

// rawJSONText renders a raw JSON value as text: strings are unquoted, absent
// and null values render as empty, anything else is kept as its JSON text.
func rawJSONText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	text := strings.TrimSpace(string(raw))
	if text == "null" {
		return ""
	}
	return text
}

// emit delivers a result unless the session has been closed.
func (s *doubaoStreamSession) emit(r StreamResult) bool {
	select {
	case s.results <- r:
		return true
	case <-s.done:
		return false
	}
}
