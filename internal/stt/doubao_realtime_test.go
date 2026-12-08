package stt

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// mustCompileTimeAssert ensures DoubaoProvider can stream.
var _ StreamingSTTProvider = (*DoubaoProvider)(nil)

// readClientEvent decodes one event the client sent.
//
// It returns an error instead of failing the test itself: it runs on the fake
// server's goroutine, where t.Fatalf only calls runtime.Goexit on THAT goroutine
// — the test is marked failed, the handler disappears, and the client then
// reports an unrelated "websocket: close 1006" (or hangs until the deadline).
func readClientEvent(ctx context.Context, conn *websocket.Conn) (map[string]any, error) {
	typ, data, err := conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	if typ != websocket.MessageText {
		return nil, fmt.Errorf("client sent frame type %v, want text", typ)
	}
	var ev map[string]any
	if err := json.Unmarshal(data, &ev); err != nil {
		return nil, fmt.Errorf("decode client event: %w", err)
	}
	return ev, nil
}

// writeServerEvent sends one event from the fake server. Failures are only
// logged: a client that has already gone away is not a protocol bug.
func writeServerEvent(ctx context.Context, t *testing.T, conn *websocket.Conn, ev string) {
	t.Helper()
	if err := conn.Write(ctx, websocket.MessageText, []byte(ev)); err != nil {
		t.Logf("write server event: %v", err)
	}
}

// collectResults drains the session's results until the channel closes.
func collectResults(t *testing.T, session StreamSession) []StreamResult {
	t.Helper()
	var out []StreamResult
	for res := range session.Results() {
		out = append(out, res)
	}
	return out
}

// TestDoubaoOpenStream covers the wire protocol end to end: auth headers, the
// session.create body, audio append, session.close, and the accumulated
// transcript with its final revision.
func TestDoubaoOpenStream(t *testing.T) {
	var gotPath, gotKey, gotResource string
	createCh := make(chan map[string]any, 1)
	audioCh := make(chan []byte, 1)
	closedCh := make(chan struct{})
	serverErr := make(chan error, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("X-Api-Key")
		gotResource = r.Header.Get("X-Api-Resource-Id")
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		ctx := context.Background()

		create, err := readClientEvent(ctx, conn)
		if err != nil {
			serverErr <- fmt.Errorf("read session.create: %w", err)
			return
		}
		createCh <- create
		writeServerEvent(ctx, t, conn, `{"type":"session.created","event_id":"e1","session":{"id":"s1"}}`)

		appendEv, err := readClientEvent(ctx, conn)
		if err != nil {
			serverErr <- fmt.Errorf("read append: %w", err)
			return
		}
		audio, err := base64.StdEncoding.DecodeString(fmt.Sprint(appendEv["audio"]))
		if err != nil {
			serverErr <- fmt.Errorf("decode audio: %w", err)
			return
		}
		audioCh <- audio

		closeEv, err := readClientEvent(ctx, conn)
		if err != nil {
			serverErr <- fmt.Errorf("read session.close: %w", err)
			return
		}
		if closeEv["type"] != "session.close" {
			serverErr <- fmt.Errorf("third event type = %v, want session.close", closeEv["type"])
			return
		}
		close(closedCh)

		writeServerEvent(ctx, t, conn, `{"type":"input_audio_buffer.speech_started","item_id":"i1","audio_start_ms":0}`)
		writeServerEvent(ctx, t, conn, `{"type":"conversation.item.input_audio_transcription.partial","item_id":"i1","partial_transcript":"你"}`)
		writeServerEvent(ctx, t, conn, `{"type":"conversation.item.input_audio_transcription.completed","item_id":"i1","transcript":"你好。"}`)
		writeServerEvent(ctx, t, conn, `{"type":"session.closed","event_id":"e9"}`)

		// Keep the socket open until the client tears it down: a hard close
		// right after the writes can drop the last events before they are read.
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	p := NewDoubaoProvider("test-key", "")
	p.BaseURL = srv.URL

	session, err := p.OpenStream(context.Background(), StreamOptions{SampleRate: 16000})
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	defer session.Close()

	if gotPath != doubaoRealtimePath {
		t.Errorf("path = %q, want %q", gotPath, doubaoRealtimePath)
	}
	if gotKey != "test-key" {
		t.Errorf("X-Api-Key = %q", gotKey)
	}
	if gotResource != DoubaoDefaultResourceID {
		t.Errorf("X-Api-Resource-Id = %q, want %q", gotResource, DoubaoDefaultResourceID)
	}

	select {
	case create := <-createCh:
		if create["type"] != "session.create" {
			t.Errorf("first event type = %v", create["type"])
		}
		if create["event_id"] == nil || create["event_id"] == "" {
			t.Error("session.create must carry an event_id")
		}
		sessionBody := create["session"].(map[string]any)
		if sessionBody["type"] != "transcription" {
			t.Errorf("session.type = %v", sessionBody["type"])
		}
		input := sessionBody["audio"].(map[string]any)["input"].(map[string]any)
		format := input["format"].(map[string]any)
		if format["type"] != "pcm" || format["rate"] != float64(16000) {
			t.Errorf("format = %v, want pcm/16000", format)
		}
		transcription := input["transcription"].(map[string]any)
		if transcription["model"] != doubaoRealtimeModel {
			t.Errorf("model = %v, want %q", transcription["model"], doubaoRealtimeModel)
		}
		if transcription["delay"] != doubaoRealtimeDelay {
			t.Errorf("delay = %v, want %q", transcription["delay"], doubaoRealtimeDelay)
		}
		turn := input["turn_detection"].(map[string]any)
		if turn["type"] != "server_vad" {
			t.Errorf("turn_detection.type = %v", turn["type"])
		}
		if turn["silence_duration_ms"] != float64(800) {
			t.Errorf("silence_duration_ms = %v, want the default 800", turn["silence_duration_ms"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("session.create was never sent")
	}

	pcm := []byte{1, 2, 3, 4, 5, 6}
	if err := session.Write(pcm); err != nil {
		t.Fatalf("Write: %v", err)
	}
	select {
	case got := <-audioCh:
		if !bytes.Equal(got, pcm) {
			t.Errorf("appended audio = %v, want %v", got, pcm)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the audio append never arrived")
	}

	if err := session.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	select {
	case <-closedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("session.close never arrived")
	}

	results := collectResults(t, session)
	if len(results) != 3 {
		t.Fatalf("got %d results, want 3: %+v", len(results), results)
	}
	if results[0].Text != "你" || results[0].Final {
		t.Errorf("result 0 = %+v, want the partial 你", results[0])
	}
	if results[1].Text != "你好。" || results[1].Final {
		t.Errorf("result 1 = %+v, want the completed 你好。", results[1])
	}
	if results[2].Text != "你好。" || !results[2].Final {
		t.Errorf("result 2 = %+v, want the final 你好。", results[2])
	}

	select {
	case err := <-serverErr:
		t.Fatal(err)
	default:
	}
}

// TestDoubaoOpenStream_RequiresAPIKey rejects a provider with no key before it
// touches the network.
func TestDoubaoOpenStream_RequiresAPIKey(t *testing.T) {
	p := NewDoubaoProvider("  ", "")
	if _, err := p.OpenStream(context.Background(), StreamOptions{}); err == nil {
		t.Fatal("an empty API key must be rejected")
	}
}

// TestDoubaoOpenStream_SessionFailed surfaces the engine's reason instead of
// hanging until the ack timeout.
func TestDoubaoOpenStream_SessionFailed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		ctx := context.Background()
		if _, err := readClientEvent(ctx, conn); err != nil {
			return
		}
		writeServerEvent(ctx, t, conn,
			`{"type":"session.failed","error":{"type":"invalid_request_error","code":"invalid_value","message":"rate must be positive","param":"session.audio.input.format.rate"}}`)
	}))
	defer srv.Close()

	p := NewDoubaoProvider("k", "")
	p.BaseURL = srv.URL
	_, err := p.OpenStream(context.Background(), StreamOptions{SampleRate: 16000})
	if err == nil {
		t.Fatal("session.failed must fail OpenStream")
	}
	for _, want := range []string{"invalid_value", "rate must be positive", "format.rate"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention %q", err, want)
		}
	}
}

// TestDoubaoOpenStream_DialFailure reports an unreachable endpoint as a dial
// error rather than a session that never produces text.
func TestDoubaoOpenStream_DialFailure(t *testing.T) {
	p := NewDoubaoProvider("k", "")
	p.BaseURL = "http://127.0.0.1:1"
	if _, err := p.OpenStream(context.Background(), StreamOptions{}); err == nil {
		t.Fatal("a refused dial must be an error")
	}
}

// TestDoubaoReadLoop_AccumulatesSegments covers the per-segment model: each
// `completed` closes one sentence and the running text is their concatenation
// plus the current partial.
func TestDoubaoReadLoop_AccumulatesSegments(t *testing.T) {
	session, srv, conn := newSessionWithServer(t)
	defer srv.Close()

	go session.readLoop(session.ctx)

	writeServerEvent(session.ctx, t, conn,
		`{"type":"conversation.item.input_audio_transcription.partial","item_id":"i1","partial_transcript":"你"}`)
	writeServerEvent(session.ctx, t, conn,
		`{"type":"conversation.item.input_audio_transcription.completed","item_id":"i1","transcript":"你好。"}`)
	writeServerEvent(session.ctx, t, conn,
		`{"type":"conversation.item.input_audio_transcription.partial","item_id":"i2","partial_transcript":"世"}`)
	writeServerEvent(session.ctx, t, conn,
		`{"type":"conversation.item.input_audio_transcription.completed","item_id":"i2","transcript":"世界。"}`)
	writeServerEvent(session.ctx, t, conn, `{"type":"session.closed"}`)

	results := collectResults(t, session)
	want := []string{"你", "你好。", "你好。世", "你好。世界。", "你好。世界。"}
	if len(results) != len(want) {
		t.Fatalf("got %d results %+v, want %d", len(results), results, len(want))
	}
	for i, w := range want {
		if results[i].Text != w {
			t.Errorf("result %d = %q, want %q", i, results[i].Text, w)
		}
		if results[i].Final != (i == len(want)-1) {
			t.Errorf("result %d Final = %v", i, results[i].Final)
		}
	}
}

// TestDoubaoReadLoop_RepeatedCompletedReplacesSegment keeps a retried final
// from appending the same sentence twice.
func TestDoubaoReadLoop_RepeatedCompletedReplacesSegment(t *testing.T) {
	session, srv, conn := newSessionWithServer(t)
	defer srv.Close()

	go session.readLoop(session.ctx)

	writeServerEvent(session.ctx, t, conn,
		`{"type":"conversation.item.input_audio_transcription.completed","item_id":"i1","transcript":"你好。"}`)
	writeServerEvent(session.ctx, t, conn,
		`{"type":"conversation.item.input_audio_transcription.completed","item_id":"i1","transcript":"你好！"}`)
	writeServerEvent(session.ctx, t, conn, `{"type":"session.closed"}`)

	results := collectResults(t, session)
	last := results[len(results)-1]
	if last.Text != "你好！" {
		t.Fatalf("final text = %q, want the revised segment only", last.Text)
	}
}

// TestDoubaoReadLoop_IgnoresUnrelatedEvents skips VAD bookkeeping, binary
// frames and malformed JSON instead of ending the session on them.
func TestDoubaoReadLoop_IgnoresUnrelatedEvents(t *testing.T) {
	session, srv, conn := newSessionWithServer(t)
	defer srv.Close()

	go session.readLoop(session.ctx)

	writeServerEvent(session.ctx, t, conn, `{"type":"input_audio_buffer.speech_started","item_id":"i1"}`)
	writeServerEvent(session.ctx, t, conn, `{"type":"conversation.item.added","item":{"id":"i1"}}`)
	if err := conn.Write(session.ctx, websocket.MessageBinary, []byte{0x00, 0x01}); err != nil {
		t.Logf("write binary frame: %v", err)
	}
	writeServerEvent(session.ctx, t, conn, `not json at all`)
	writeServerEvent(session.ctx, t, conn,
		`{"type":"conversation.item.input_audio_transcription.completed","item_id":"i1","transcript":"好。"}`)
	writeServerEvent(session.ctx, t, conn, `{"type":"session.closed"}`)

	results := collectResults(t, session)
	if len(results) != 2 {
		t.Fatalf("got %d results %+v, want the completed text and its final", len(results), results)
	}
	if results[1].Text != "好。" || !results[1].Final {
		t.Fatalf("final = %+v", results[1])
	}
}

// TestDoubaoReadLoop_IgnoresPartialAfterCompleted keeps the transcript from
// going backwards: the server can emit a late partial for a segment it has
// already closed (observed with a trailing full stop the completed text did
// not carry).
func TestDoubaoReadLoop_IgnoresPartialAfterCompleted(t *testing.T) {
	session, srv, conn := newSessionWithServer(t)
	defer srv.Close()

	go session.readLoop(session.ctx)

	writeServerEvent(session.ctx, t, conn,
		`{"type":"conversation.item.input_audio_transcription.partial","item_id":"i1","partial_transcript":"你好。"}`)
	writeServerEvent(session.ctx, t, conn,
		`{"type":"conversation.item.input_audio_transcription.completed","item_id":"i1","transcript":"你好"}`)
	writeServerEvent(session.ctx, t, conn,
		`{"type":"conversation.item.input_audio_transcription.partial","item_id":"i1","partial_transcript":"你好"}`)
	writeServerEvent(session.ctx, t, conn, `{"type":"session.closed"}`)

	results := collectResults(t, session)
	last := results[len(results)-1]
	if last.Text != "你好" {
		t.Fatalf("final text = %q, want the completed text unchanged", last.Text)
	}
}

// TestDoubaoReadLoop_ErrorEvent surfaces a failure that arrives as a plain
// event carrying an `error` object.
func TestDoubaoReadLoop_ErrorEvent(t *testing.T) {
	session, srv, conn := newSessionWithServer(t)
	defer srv.Close()

	go session.readLoop(session.ctx)

	writeServerEvent(session.ctx, t, conn, `{"type":"session.failed","error":{"code":"quota_exceeded","message":"no quota"}}`)

	results := collectResults(t, session)
	if len(results) != 1 || results[0].Err == nil {
		t.Fatalf("got %+v, want a single error result", results)
	}
	if !strings.Contains(results[0].Err.Error(), "quota_exceeded") {
		t.Errorf("error %q should carry the engine code", results[0].Err)
	}
}

// TestDoubaoReadLoop_SocketCloseWithoutSessionClosed still publishes the text
// it accumulated: a dropped socket must not look like an empty transcript.
func TestDoubaoReadLoop_SocketCloseWithoutSessionClosed(t *testing.T) {
	session, srv, conn := newSessionWithServer(t)
	defer srv.Close()

	go session.readLoop(session.ctx)

	writeServerEvent(session.ctx, t, conn,
		`{"type":"conversation.item.input_audio_transcription.completed","item_id":"i1","transcript":"你好。"}`)
	_ = conn.Close(websocket.StatusNormalClosure, "")

	results := collectResults(t, session)
	last := results[len(results)-1]
	if last.Text != "你好。" || !last.Final {
		t.Fatalf("final = %+v, want the accumulated text", last)
	}
}

// TestDoubaoSession_WriteGuards stops accepting audio once the stream is
// finished or closed.
func TestDoubaoSession_WriteGuards(t *testing.T) {
	session, srv, _ := newSessionWithServer(t)
	defer srv.Close()

	go session.readLoop(session.ctx)

	if err := session.Finish(); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if err := session.Write([]byte{1, 2}); err == nil {
		t.Fatal("Write after Finish must fail")
	}
	if err := session.Finish(); err != nil {
		t.Fatalf("Finish must be idempotent, got %v", err)
	}
	session.Close()
	session.Close()
	if err := session.Write([]byte{1, 2}); err == nil {
		t.Fatal("Write after Close must fail")
	}
}

// TestDoubaoSession_CloseDoesNotWaitForStalledWrite covers shutdown: when the
// upstream never accepts a frame, Close (and therefore the handler tearing the
// WebSocket down) must not sit on the write for the full 15s timeout.
func TestDoubaoSession_CloseDoesNotWaitForStalledWrite(t *testing.T) {
	conn := newBlockingConn()
	session := newTestSession()
	session.conn = conn

	writeErr := make(chan error, 1)
	go func() { writeErr <- session.Write([]byte{1, 2, 3, 4}) }()

	select {
	case <-conn.writeStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("Write never reached the connection")
	}

	closed := make(chan struct{})
	go func() {
		session.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Close blocked on an in-flight write")
	}

	select {
	case err := <-writeErr:
		if err == nil {
			t.Fatal("the aborted write should report an error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Write did not return after Close")
	}
	<-conn.closed
}

// TestSessionCreateEvent_Options locks the mapping from the settings fields to
// the session.create body.
func TestSessionCreateEvent_Options(t *testing.T) {
	p := NewDoubaoProvider("k", "")
	p.EnableITN = false
	p.EnablePunc = false
	p.EnableDDC = true
	p.OutputZHVariant = "traditional"
	p.EndWindowSize = 1500

	ev := sessionCreateEvent(p, 8000, StreamOptions{})
	input := ev["session"].(map[string]any)["audio"].(map[string]any)["input"].(map[string]any)

	format := input["format"].(map[string]any)
	if format["rate"] != 8000 {
		t.Errorf("rate = %v, want the caller's 8000", format["rate"])
	}
	transcription := input["transcription"].(map[string]any)
	if transcription["enable_itn"] != false || transcription["enable_punc"] != false {
		t.Errorf("ITN/punctuation should follow the provider: %v", transcription)
	}
	if transcription["enable_ddc"] != true {
		t.Errorf("enable_ddc = %v, want true", transcription["enable_ddc"])
	}
	if transcription["output_zh_variant"] != "traditional" {
		t.Errorf("output_zh_variant = %v", transcription["output_zh_variant"])
	}
	turn := input["turn_detection"].(map[string]any)
	if turn["silence_duration_ms"] != 1500 {
		t.Errorf("silence_duration_ms = %v, want the configured 1500", turn["silence_duration_ms"])
	}
	if _, ok := transcription["keywords"]; ok {
		t.Error("no hotwords were passed, so no keywords field should be sent")
	}
	if _, ok := ev["extension"]; ok {
		t.Error("no context was passed, so no extension should be sent")
	}
}

// TestSessionCreateEvent_Hint locks where the hint goes: keywords inside
// transcription, context at the TOP LEVEL of the event. The server ignores
// session.extension silently, so putting it there would look like it worked.
func TestSessionCreateEvent_Hint(t *testing.T) {
	p := NewDoubaoProvider("k", "")
	ev := sessionCreateEvent(p, 16000, StreamOptions{
		Hotwords: []string{"ClawBench", "火山引擎"},
		Context:  "我们在聊 ClawBench 的语音识别。",
	})

	input := ev["session"].(map[string]any)["audio"].(map[string]any)["input"].(map[string]any)
	keywords, ok := input["transcription"].(map[string]any)["keywords"].([]string)
	if !ok || len(keywords) != 2 || keywords[0] != "ClawBench" {
		t.Fatalf("keywords = %v, want the two words in order", keywords)
	}

	ext, ok := ev["extension"].(map[string]any)
	if !ok {
		t.Fatal("context must be sent at the event top level (session.extension is ignored)")
	}
	req := ext["request"].(map[string]any)
	ctxList := req["context"].([]map[string]any)
	if len(ctxList) != 1 || ctxList[0]["role"] != "user" {
		t.Fatalf("context = %v", ctxList)
	}
	content := ctxList[0]["content"].([]map[string]any)
	if content[0]["text"] != "我们在聊 ClawBench 的语音识别。" {
		t.Errorf("context text = %v", content[0]["text"])
	}
	if _, ok := ev["session"].(map[string]any)["extension"]; ok {
		t.Error("extension must not be nested in session")
	}
}

// newTestSession builds a session whose lifecycle is driven by a test.
func newTestSession() *doubaoRealtimeSession {
	ctx, cancel := context.WithCancel(context.Background())
	return &doubaoRealtimeSession{
		results: make(chan StreamResult, 8),
		done:    make(chan struct{}),
		ctx:     ctx,
		cancel:  cancel,
	}
}

// newSessionWithServer starts a fake engine and attaches its connection to a
// fresh session. The server side only drains what the client sends, so the
// caller may write events from the test goroutine without racing a reader.
func newSessionWithServer(t *testing.T) (*doubaoRealtimeSession, *httptest.Server, *websocket.Conn) {
	t.Helper()
	connCh := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		connCh <- conn
		for {
			if _, _, err := conn.Read(context.Background()); err != nil {
				return
			}
		}
	}))
	client, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		srv.Close()
		t.Fatalf("dial fake server: %v", err)
	}
	var serverConn *websocket.Conn
	select {
	case serverConn = <-connCh:
	case <-time.After(2 * time.Second):
		srv.Close()
		t.Fatal("fake server never accepted the connection")
	}
	session := newTestSession()
	session.conn = client
	return session, srv, serverConn
}

// blockingConn is a connection whose writes never complete, used to prove
// Close does not wait for an unresponsive upstream.
type blockingConn struct {
	writeStarted chan struct{}
	closed       chan struct{}
	closeOnce    sync.Once
}

func newBlockingConn() *blockingConn {
	return &blockingConn{
		writeStarted: make(chan struct{}),
		closed:       make(chan struct{}),
	}
}

func (c *blockingConn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	<-ctx.Done()
	return 0, nil, ctx.Err()
}

func (c *blockingConn) Write(ctx context.Context, _ websocket.MessageType, _ []byte) error {
	select {
	case <-c.writeStarted:
	default:
		close(c.writeStarted)
	}
	<-ctx.Done()
	return ctx.Err()
}

func (c *blockingConn) Close(websocket.StatusCode, string) error {
	c.closeOnce.Do(func() { close(c.closed) })
	return nil
}
