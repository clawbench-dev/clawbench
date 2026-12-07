package live

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"clawbench/internal/model"
	"clawbench/internal/stt"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The live-note streaming endpoint has to behave the same for both kinds of
// engine: Doubao streams while the person talks, Whisper cannot and is fed
// accumulated WAV chunks. These tests drive the socket the publisher uses and
// check that a transcript line lands in the database either way — that is the
// contract the client relies on, and it must not depend on which engine is
// configured.

// stubStreamProvider is a streaming engine that answers every write with the
// same text, the way a real one keeps returning the whole utterance.
type stubStreamProvider struct {
	stubSTT
	results chan stt.StreamResult
	writes  int
	// revisions is what a real engine does: it re-sends the whole utterance,
	// longer each time. The relay has to collapse them into ONE line.
	revisions []string
	next      int
}

func newStubStreamProvider(revisions ...string) *stubStreamProvider {
	return &stubStreamProvider{
		stubSTT:   stubSTT{text: revisions[len(revisions)-1]},
		results:   make(chan stt.StreamResult, 16),
		revisions: revisions,
	}
}

func (s *stubStreamProvider) OpenStream(context.Context, stt.StreamOptions) (stt.StreamSession, error) {
	return &stubStreamSession{p: s}, nil
}

type stubStreamSession struct{ p *stubStreamProvider }

func (s *stubStreamSession) Write([]byte) error {
	s.p.writes++
	text := s.p.revisions[s.p.next]
	if s.p.next < len(s.p.revisions)-1 {
		s.p.next++
	}
	select {
	case s.p.results <- stt.StreamResult{Text: text}:
	default:
	}
	return nil
}

func (s *stubStreamSession) Finish() error                    { return nil }
func (s *stubStreamSession) Results() <-chan stt.StreamResult { return s.p.results }
func (s *stubStreamSession) Close()                           { close(s.p.results) }

// streamDial opens the notes socket the way the publisher does.
func streamDial(t *testing.T, srv *httptest.Server, project, token string) *websocket.Conn {
	const channel = "mic"
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") +
		"/api/live-share/notes/stream?token=" + url.QueryEscape(token) +
		"&channel=" + url.QueryEscape(channel) + "&speaker=" + url.QueryEscape("我")

	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Cookie": {model.ScopedCookieName("clawbench_project") + "=" + url.QueryEscape(project)},
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

// loudPCM is one frame of audio well above the silence floor.
func loudPCM(frames int) []byte {
	out := make([]byte, 0, frames*3200)
	for range frames {
		frame := make([]byte, 3200)
		for j := 0; j < len(frame); j += 2 {
			// A square wave: peak amplitude 0.25 of full scale.
			v := int16(8192)
			frame[j] = byte(uint16(v))
			frame[j+1] = byte(uint16(v) >> 8)
		}
		out = append(out, frame...)
	}
	return out
}

// readUntilLine drains the socket until a committed line arrives.
func readUntilLine(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		_, data, err := conn.Read(ctx)
		require.NoError(t, err)
		var msg map[string]any
		require.NoError(t, json.Unmarshal(data, &msg))
		if msg["type"] == "line" {
			return msg
		}
	}
}

func countNoteSegments(t *testing.T, db *sql.DB, channel string) (int, string) {
	t.Helper()
	var n int
	var text sql.NullString
	err := db.QueryRow(
		`SELECT COUNT(*), MAX(text) FROM live_notes_segments WHERE channel = ?`, channel,
	).Scan(&n, &text)
	require.NoError(t, err)
	return n, text.String
}

func TestLiveNotesStream_BufferedEngineStoresALine(t *testing.T) {
	// The OpenAI-compatible engine cannot stream. It must still produce a line
	// through this endpoint, or every Whisper deployment silently loses its
	// transcript the day the client switches to streaming.
	db := setupLiveNotesDB(t)
	resetLiveRegistry(t)
	project := projPath("/proj/a")
	room, err := LiveRegistry.Create(project, "会议")
	require.NoError(t, err)

	prev := stt.Current()
	stt.SetCurrent(&stubSTT{text: "这是识别结果"})
	t.Cleanup(func() { stt.SetCurrent(prev) })

	srv := httptest.NewServer(http.HandlerFunc(LiveNotesStreamWS))
	t.Cleanup(srv.Close)

	conn := streamDial(t, srv, project, room.Token())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, conn.Write(ctx, websocket.MessageBinary, loudPCM(10)))

	msg := readUntilLine(t, conn)
	assert.Equal(t, "这是识别结果", msg["text"])
	assert.Equal(t, "mic", msg["channel"])

	n, text := countNoteSegments(t, db, "mic")
	assert.Equal(t, 1, n)
	assert.Equal(t, "这是识别结果", text)
}

func TestLiveNotesStream_StreamingEngineStoresALine(t *testing.T) {
	db := setupLiveNotesDB(t)
	resetLiveRegistry(t)
	project := projPath("/proj/a")
	room, err := LiveRegistry.Create(project, "会议")
	require.NoError(t, err)

	provider := newStubStreamProvider("现在", "现在让我检查", "现在让我检查一下这个文件")
	prev := stt.Current()
	stt.SetCurrent(provider)
	t.Cleanup(func() { stt.SetCurrent(prev) })

	srv := httptest.NewServer(http.HandlerFunc(LiveNotesStreamWS))
	t.Cleanup(srv.Close)

	conn := streamDial(t, srv, project, room.Token())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// One frame per revision: the stub answers each Write with the next one, the
	// way a real engine grows the text as it hears more.
	// Spaced out on purpose: revisions that arrive within one tick could not
	// tell "commit when the engine settles" apart from "commit every update".
	for range 3 {
		require.NoError(t, conn.Write(ctx, websocket.MessageBinary, loudPCM(1)))
		time.Sleep(250 * time.Millisecond)
	}

	msg := readUntilLine(t, conn)
	assert.Equal(t, "现在让我检查一下这个文件", msg["text"])
	// The client merges rows by id and drops any without one. A line message
	// without its id looked correct here and left the meeting panel empty.
	id, _ := msg["id"].(float64)
	assert.Positive(t, int64(id), "the stored row id must reach the client")
	assert.Positive(t, provider.writes, "the frames must reach the streaming engine")

	// One line, not one per revision: a streaming engine re-sends the whole
	// utterance on every update, so committing each one would fill the
	// transcript with prefixes of the same sentence.
	n, text := countNoteSegments(t, db, "mic")
	assert.Equal(t, 1, n)
	assert.Equal(t, "现在让我检查一下这个文件", text)
}

// A streaming engine re-sends the whole session's text on every update. Without
// subtracting what was already stored, the second line repeats the first and the
// transcript grows quadratically.
func TestLiveNotesStream_SecondLineDoesNotRepeatTheFirst(t *testing.T) {
	db := setupLiveNotesDB(t)
	resetLiveRegistry(t)
	project := projPath("/proj/a")
	room, err := LiveRegistry.Create(project, "会议")
	require.NoError(t, err)

	provider := newStubStreamProvider("你好今天", "你好今天我们讨论")
	prev := stt.Current()
	stt.SetCurrent(provider)
	t.Cleanup(func() { stt.SetCurrent(prev) })

	srv := httptest.NewServer(http.HandlerFunc(LiveNotesStreamWS))
	t.Cleanup(srv.Close)

	conn := streamDial(t, srv, project, room.Token())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	require.NoError(t, conn.Write(ctx, websocket.MessageBinary, loudPCM(1)))
	first := readUntilLine(t, conn)
	assert.Equal(t, "你好今天", first["text"])

	// The engine keeps growing the same cumulative text.
	require.NoError(t, conn.Write(ctx, websocket.MessageBinary, loudPCM(1)))
	second := readUntilLine(t, conn)
	assert.Equal(t, "我们讨论", second["text"], "only the new part is a line")

	var texts []string
	rows, err := db.Query(`SELECT text FROM live_notes_segments WHERE channel = 'mic' ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var t2 string
		require.NoError(t, rows.Scan(&t2))
		texts = append(texts, t2)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"你好今天", "我们讨论"}, texts)
}

// The sentence being spoken when the publisher stops must still be stored.
func TestLiveNotesStream_FinishStoresTheLastLine(t *testing.T) {
	db := setupLiveNotesDB(t)
	resetLiveRegistry(t)
	project := projPath("/proj/a")
	room, err := LiveRegistry.Create(project, "会议")
	require.NoError(t, err)

	provider := newStubStreamProvider("最后一句话")
	prev := stt.Current()
	stt.SetCurrent(provider)
	t.Cleanup(func() { stt.SetCurrent(prev) })

	srv := httptest.NewServer(http.HandlerFunc(LiveNotesStreamWS))
	t.Cleanup(srv.Close)

	conn := streamDial(t, srv, project, room.Token())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	require.NoError(t, conn.Write(ctx, websocket.MessageBinary, loudPCM(1)))
	// Stop immediately — no 1.2 s of quiet to satisfy the settle rule.
	require.NoError(t, conn.Write(ctx, websocket.MessageText, []byte(`{"type":"end"}`)))

	msg := readUntilLine(t, conn)
	assert.Equal(t, "最后一句话", msg["text"])

	n, text := countNoteSegments(t, db, "mic")
	assert.Equal(t, 1, n)
	assert.Equal(t, "最后一句话", text)
}

func TestLiveNotesStream_RejectsUnknownChannel(t *testing.T) {
	setupLiveNotesDB(t)
	resetLiveRegistry(t)
	project := projPath("/proj/a")
	room, err := LiveRegistry.Create(project, "会议")
	require.NoError(t, err)

	prev := stt.Current()
	stt.SetCurrent(&stubSTT{text: "x"})
	t.Cleanup(func() { stt.SetCurrent(prev) })

	srv := httptest.NewServer(http.HandlerFunc(LiveNotesStreamWS))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, resp, err := websocket.Dial(ctx,
		"ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live-share/notes/stream?token="+
			url.QueryEscape(room.Token())+"&channel=../../etc/passwd",
		&websocket.DialOptions{HTTPHeader: http.Header{
			"Cookie": {model.ScopedCookieName("clawbench_project") + "=" + url.QueryEscape(project)},
		}})
	if err == nil {
		t.Fatal("an unknown channel must not be accepted")
	}
	assert.NotNil(t, resp)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
}

func TestWAVFromPCM_WrapsTheSamplesInAContainer(t *testing.T) {
	// Whisper-style engines take a file, not a byte stream: headerless samples
	// are rejected or transcribed as silence.
	pcm := make([]byte, 320)
	out := stt.WAVFromPCM(pcm, 16000)
	require.Len(t, out, 44+len(pcm))
	assert.Equal(t, "RIFF", string(out[0:4]))
	assert.Equal(t, "WAVE", string(out[8:12]))
	assert.Equal(t, "fmt ", string(out[12:16]))
	assert.Equal(t, "data", string(out[36:40]))
	assert.Equal(t, uint32(len(pcm)), uint32(out[40])|uint32(out[41])<<8|uint32(out[42])<<16|uint32(out[43])<<24)
}

// The stream endpoint is reachable without a session cookie only for a valid
// share token; an unknown token must 404 rather than upgrade the socket.
func TestLiveNotesStream_RejectsUnknownToken(t *testing.T) {
	setupLiveNotesDB(t)
	resetLiveRegistry(t)
	project := projPath("/proj/a")
	_, err := LiveRegistry.Create(project, "会议")
	require.NoError(t, err)

	prev := stt.Current()
	stt.SetCurrent(&stubSTT{text: "x"})
	t.Cleanup(func() { stt.SetCurrent(prev) })

	srv := httptest.NewServer(http.HandlerFunc(LiveNotesStreamWS))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, resp, err := websocket.Dial(ctx,
		"ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live-share/notes/stream?token=not-a-real-token&channel=0",
		&websocket.DialOptions{HTTPHeader: http.Header{
			"Cookie": {model.ScopedCookieName("clawbench_project") + "=" + url.QueryEscape(project)},
		}})
	require.Error(t, err, "an unknown share token must not be accepted")
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

// Without a recognizer there is nothing the endpoint could do with the audio,
// so it refuses before upgrading the socket instead of accepting and dropping.
func TestLiveNotesStream_RefusesWithoutRecognizer(t *testing.T) {
	setupLiveNotesDB(t)
	resetLiveRegistry(t)
	project := projPath("/proj/a")
	room, err := LiveRegistry.Create(project, "会议")
	require.NoError(t, err)

	prev := stt.Current()
	stt.SetCurrent(nil)
	t.Cleanup(func() { stt.SetCurrent(prev) })

	srv := httptest.NewServer(http.HandlerFunc(LiveNotesStreamWS))
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, resp, err := websocket.Dial(ctx,
		"ws"+strings.TrimPrefix(srv.URL, "http")+"/api/live-share/notes/stream?token="+
			url.QueryEscape(room.Token())+"&channel=mic",
		&websocket.DialOptions{HTTPHeader: http.Header{
			"Cookie": {model.ScopedCookieName("clawbench_project") + "=" + url.QueryEscape(project)},
		}})
	require.Error(t, err, "no recognizer means no stream")
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
}

// commitBufferedIfDue must not call the recognizer for a chunk shorter than its
// ~250 ms floor: those are single frames, and transcribing each one would flood
// the engine and the transcript with fragments.
func TestCommitBufferedIfDue_IgnoresAShortChunk(t *testing.T) {
	stub := &stubSTT{text: "x"}
	prev := stt.Current()
	stt.SetCurrent(stub)
	t.Cleanup(func() { stt.SetCurrent(prev) })

	relay := &notesStreamRelay{channel: "mic"}
	relay.pending = make([]byte, notesStreamSampleRate/2-2)
	relay.pendingFrom = time.Now().Add(-time.Hour)
	relay.lastVoiceAt = time.Now().Add(-time.Hour)

	relay.commitBufferedIfDue(context.Background())

	assert.Zero(t, stub.calls, "a sub-250 ms chunk must not reach the recognizer")
	assert.NotEmpty(t, relay.pending, "the audio stays buffered for the next frame")
}

// A chunk that is long enough but still being spoken is not committed either:
// committing mid-sentence would split one utterance into several lines.
func TestCommitBufferedIfDue_WaitsForSilence(t *testing.T) {
	stub := &stubSTT{text: "x"}
	prev := stt.Current()
	stt.SetCurrent(stub)
	t.Cleanup(func() { stt.SetCurrent(prev) })

	relay := &notesStreamRelay{channel: "mic"}
	relay.pending = make([]byte, notesStreamSampleRate) // 500 ms
	relay.pendingFrom = time.Now()
	relay.lastVoiceAt = time.Now() // audio is still arriving

	relay.commitBufferedIfDue(context.Background())

	assert.Zero(t, stub.calls, "a chunk still being spoken must not be committed")
	assert.NotEmpty(t, relay.pending)
}

// A recognizer failure is logged and the audio is dropped rather than retried
// forever: the next chunk starts a new one.
func TestCommitBufferedIfDue_TranscribeFailureDropsTheChunk(t *testing.T) {
	prev := stt.Current()
	stt.SetCurrent(&stubSTT{err: errors.New("boom")})
	t.Cleanup(func() { stt.SetCurrent(prev) })

	relay := &notesStreamRelay{channel: "mic"}
	relay.pending = make([]byte, notesStreamSampleRate)
	relay.pendingFrom = time.Now().Add(-time.Hour)
	relay.lastVoiceAt = time.Now().Add(-time.Hour)

	assert.NotPanics(t, func() { relay.commitBufferedIfDue(context.Background()) })
	assert.Empty(t, relay.pending, "the failed chunk is consumed, not kept forever")
}

// The line is what the engine added, not what it re-sent.
//
// A streaming engine keeps revising text it already emitted. A real meeting
// exposed this: 14 of 34 rows restarted with the same opening paragraph (the
// longest was 2001 characters — the whole meeting again), because the committed
// text was no longer a prefix of the new one and nothing was subtracted.
func TestLiveNoteLineDelta(t *testing.T) {
	for _, tc := range []struct {
		name            string
		committed, full string
		want            string
		why             string
	}{
		{
			name:      "nothing stored yet",
			committed: "",
			full:      "你好",
			want:      "你好",
		},
		{
			name:      "the usual case: the engine appended",
			committed: "你好今天",
			full:      "你好今天我们讨论",
			want:      "我们讨论",
		},
		{
			name:      "the engine rewrote a word it already sent",
			committed: "年都过去了，我们也还是给大家拜个晚年。",
			full:      "年都过去了，我们也依然给大家拜个晚年。距离。",
			want:      "依然给大家拜个晚年。距离。",
			why:       "the line starts where the two texts stop agreeing, not at the beginning",
		},
		{
			name:      "no new speech, only a rewrite",
			committed: "前面说的那句",
			full:      "前面说的那句子",
			want:      "子",
		},
		{
			name:      "the rewrite is at the very first character",
			committed: "甲说的话",
			full:      "乙说的话还有更多",
			want:      "乙说的话还有更多",
			why:       "nothing agrees, so nothing can be subtracted",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, liveNoteLineDelta(tc.committed, tc.full), tc.why)
		})
	}
}

// Slicing on a byte boundary would cut a Chinese character in half and store
// invalid UTF-8 in the transcript.
func TestLiveNoteLineDelta_KeepsRunesWhole(t *testing.T) {
	committed := "第一句话"
	full := "第一句话第二句话"
	delta := liveNoteLineDelta(committed, full)
	assert.Equal(t, "第二句话", delta)
	assert.True(t, utf8.ValidString(delta))
}

// End to end: the engine rewrites a word it sent earlier and then keeps going.
// The stored line must be the new speech, not the whole meeting again.
func TestLiveNotesStream_EngineRewriteDoesNotResendTheWholeMeeting(t *testing.T) {
	db := setupLiveNotesDB(t)
	resetLiveRegistry(t)
	project := projPath("/proj/a")
	room, err := LiveRegistry.Create(project, "会议")
	require.NoError(t, err)

	opening := "年都过去了，我们也还是给大家拜个晚年。年更节目终于来拜年了是吧？"
	first := opening
	second := opening + "你这也确实够晚了。"
	// The engine now goes back and inserts a word inside the paragraph it has
	// already sent, then continues with new speech.
	third := strings.Replace(opening, "拜个晚年", "拜个晚年哈", 1) +
		"你这也确实够晚了。距离，对，我本来我们去年是十周年。"

	provider := newStubStreamProvider(first, second, third)
	prev := stt.Current()
	stt.SetCurrent(provider)
	t.Cleanup(func() { stt.SetCurrent(prev) })

	srv := httptest.NewServer(http.HandlerFunc(LiveNotesStreamWS))
	t.Cleanup(srv.Close)

	conn := streamDial(t, srv, project, room.Token())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	require.NoError(t, conn.Write(ctx, websocket.MessageBinary, loudPCM(1)))
	assert.Equal(t, first, readUntilLine(t, conn)["text"])

	require.NoError(t, conn.Write(ctx, websocket.MessageBinary, loudPCM(1)))
	assert.Equal(t, "你这也确实够晚了。", readUntilLine(t, conn)["text"])

	require.NoError(t, conn.Write(ctx, websocket.MessageBinary, loudPCM(1)))
	line := readUntilLine(t, conn)["text"].(string)
	assert.NotEqual(t, third, line, "the whole text must not be stored again")
	assert.NotContains(t, line, "年都过去了", "the opening paragraph must not be re-stored")
	assert.Less(t, len([]rune(line)), len([]rune(third)))
	assert.Contains(t, line, "十周年", "the new speech is still there")

	var texts []string
	rows, err := db.Query(`SELECT text FROM live_notes_segments WHERE channel = 'mic' ORDER BY id`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var text string
		require.NoError(t, rows.Scan(&text))
		texts = append(texts, text)
	}
	require.NoError(t, rows.Err())
	require.Len(t, texts, 3, "three settles, three lines")
	stored := strings.Join(texts, "")
	assert.Less(t, len([]rune(stored)), 2*len([]rune(third)),
		"the transcript must not grow by the whole text on every revision")
}
