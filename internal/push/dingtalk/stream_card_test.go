package dingtalk

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/push/common"
)

// cardStub records card API calls (create / streaming update) and lets tests
// fail specific endpoints.
type cardStub struct {
	mu        sync.Mutex
	creates   []map[string]any
	streams   []map[string]any
	updates   []map[string]any
	failOn    string        // "create" | "stream" | "update"
	failCount int           // remaining failures on that endpoint
	streamDur time.Duration // artificial latency on streaming frames
	// refuseStream answers streaming frames with HTTP 200 and
	// success:true/result:false — the platform quietly refusing a frame,
	// which the strict update receipt must catch.
	refuseStream bool
}

func (s *cardStub) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(body, &payload)
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/streaming"):
			if s.shouldFailLocked("stream") {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"code":"boom","message":"stream fail"}`))
				return
			}
			if s.refuseStream {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"success":true,"result":false}`))
				return
			}
			// The handler holds s.mu for its whole body (deferred unlock),
			// so this stall also serializes concurrent frames — exactly the
			// "finalize frame still in flight" window the test needs.
			if s.streamDur > 0 {
				time.Sleep(s.streamDur)
			}
			s.streams = append(s.streams, payload)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"result":true}`))
			return
		case strings.Contains(r.URL.Path, "createAndDeliver"):
			if s.shouldFailLocked("create") {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"code":"boom","message":"create fail"}`))
				return
			}
			s.creates = append(s.creates, payload)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(createReceipt(payload))
			return
		case strings.Contains(r.URL.Path, "/card/instances"):
			if s.shouldFailLocked("update") {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"code":"boom","message":"update fail"}`))
				return
			}
			s.updates = append(s.updates, payload)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"result":true}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true,"result":true}`))
	}
}

// cardReceipt answers a raw card stub request with the receipts the strict
// checks demand: create answers echo the requested space and track id, every
// update/stream answer confirms success + result.
func cardReceipt(body []byte) []byte {
	var payload map[string]any
	_ = json.Unmarshal(body, &payload)
	if _, isCreate := payload["cardTemplateId"]; isCreate {
		return createReceipt(payload)
	}
	return []byte(`{"success":true,"result":true}`)
}

// createReceipt echoes the delivery report the strict checkCreateReceipt
// demands: the requested outTrackId, exactly one successful deliver result
// into the requested space, and a carrier id.
func createReceipt(payload map[string]any) []byte {
	spaceType, spaceID := "", ""
	if v, _ := payload["openSpaceId"].(string); v != "" {
		if i := strings.Index(v, "//"); i >= 0 {
			if j := strings.Index(v[i+2:], "."); j >= 0 {
				spaceType, spaceID = v[i+2:i+2+j], v[i+2+j+1:]
			}
		}
	}
	track, _ := payload["outTrackId"].(string)
	b, _ := json.Marshal(map[string]any{
		"success": true,
		"result": map[string]any{
			"outTrackId": track,
			"deliverResults": []map[string]any{{
				"spaceType": spaceType,
				"spaceId":   spaceID,
				"success":   true,
				"carrierId": "stub-carrier",
			}},
		},
	})
	return b
}

func (s *cardStub) shouldFailLocked(kind string) bool {
	if s.failOn == kind && s.failCount > 0 {
		s.failCount--
		return true
	}
	return false
}

func (s *cardStub) snapshotStreams() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, len(s.streams))
	copy(out, s.streams)
	return out
}

func (s *cardStub) snapshotCreates() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, len(s.creates))
	copy(out, s.creates)
	return out
}

func (s *cardStub) snapshotUpdates() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, len(s.updates))
	copy(out, s.updates)
	return out
}

// withCardStub points the card APIs at a stub server and returns it.
func withCardStub(t *testing.T) *cardStub {
	t.Helper()
	stub := &cardStub{}
	srv := httptest.NewServer(stub.handler(t))
	t.Cleanup(srv.Close)
	origCreate := dingtalkCardCreateURL
	origUpdate := dingtalkCardUpdateURL
	origStream := dingtalkCardStreamURL
	dingtalkCardCreateURL = srv.URL + "/v1.0/card/instances/createAndDeliver"
	dingtalkCardUpdateURL = srv.URL + "/v1.0/card/instances"
	dingtalkCardStreamURL = srv.URL + "/v1.0/card/streaming"
	t.Cleanup(func() {
		askCardWork.Wait()
		waitStreamFrames(t)
		dingtalkCardCreateURL = origCreate
		dingtalkCardUpdateURL = origUpdate
		dingtalkCardStreamURL = origStream
	})
	return stub
}

// startTestManager registers a started dingtalk manager with the given config
// and offline client checker, restoring all globals on cleanup.
func startTestManager(t *testing.T, cfg *model.DingTalkConfig) *Manager {
	t.Helper()
	mgr := NewManager(cfg)
	mgr.started = true
	mgr.cachedToken = "tok"
	mgr.cachedExp = time.Now().Add(time.Hour)
	origMgr := GetManager()
	SetManager(mgr)
	origDB := db
	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u1"}}}
	origChecker := clientChecker
	RegisterClientChecker(&mockClientChecker{hasConnected: false})
	origMode := setupPushMode("dingtalk")
	t.Cleanup(func() {
		waitStreamFrames(t)
		SetManager(origMgr)
		db = origDB
		clientChecker = origChecker
		resetTokenCache(mgr)
		origMode()
	})
	return mgr
}

func waitFor(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout: %s", msg)
}

// waitStreamFrames blocks until every streaming HTTP goroutine has finished.
// The stub helpers call it before restoring their package-level URLs: a frame
// that outlived its test would otherwise race the next test's setup (and could
// write into the next test's stub) — exactly what `go test -race` flags.
func waitStreamFrames(t *testing.T) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		streamCards.frames.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Error("stream card frames did not finish within 20s")
	}
}

// waitInboundWork is the same drain for the async inbound handlers (media
// downloads and frame handling). Tests restore db/sessionMessenger/URL globals
// in their cleanups; without this, a handler still running races that restore.
func waitInboundWork(t *testing.T) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		inboundWork.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Error("inbound handlers did not finish within 20s")
	}
}

func streamContents(frames []map[string]any) []string {
	var out []string
	for _, f := range frames {
		c, _ := f["content"].(string)
		out = append(out, c)
	}
	return out
}

func TestStreamCard_HappyPathCreateUpdateFinalize(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	stub := withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	t.Cleanup(func() { streamCards.drop("s1", streamCards.get("s1")) })

	WatchStreamCard("s1", userTarget("u1"), "ClawBench | T")
	StreamDelta("s1", "hello ")
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 1 }, "card create")
	waitFor(t, func() bool { return len(stub.snapshotStreams()) >= 1 }, "first frame")
	StreamDelta("s1", "world")
	waitFor(t, func() bool {
		fs := stub.snapshotStreams()
		return len(fs) >= 2 && fs[len(fs)-1]["content"] == "hello world"
	}, "cumulative frame")

	StreamFinal("s1", common.TurnCompleted)
	waitFor(t, func() bool {
		fs := stub.snapshotStreams()
		return len(fs) >= 3 && fs[len(fs)-1]["isFinalize"] == true
	}, "finalize frame")
	if st := streamCards.get("s1"); st != nil {
		t.Error("expected state removed after finalize")
	}
	final := stub.snapshotStreams()
	last := final[len(final)-1]
	if last["isFull"] != true {
		t.Errorf("frames must be isFull, got %#v", last["isFull"])
	}
	if last["key"] != streamCardKey {
		t.Errorf("stream key = %v, want %q", last["key"], streamCardKey)
	}
	if last["content"] != "hello world" {
		t.Errorf("final content = %q", last["content"])
	}
}

func TestStreamCard_NoWatchIsNoop(t *testing.T) {
	stub := withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})

	StreamDelta("nope", "text")
	StreamFinal("nope", common.TurnCompleted)
	if len(stub.snapshotCreates()) != 0 || len(stub.snapshotStreams()) != 0 {
		t.Error("unarmed sessions must not touch the card API")
	}
}

func TestStreamCard_TemplateUnsetFallsBackToOfficial(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	stub := withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s"})
	t.Cleanup(func() { streamCards.drop("s1", streamCards.get("s1")) })

	WatchStreamCard("s1", userTarget("u1"), "h")
	StreamDelta("s1", "text")
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 1 }, "card create")
	if got := stub.snapshotCreates()[0]["cardTemplateId"]; got != officialReplyTemplateID {
		t.Errorf("cardTemplateId = %v, want official template %q", got, officialReplyTemplateID)
	}
}

func TestStreamCard_NotStartedNeverWatches(t *testing.T) {
	stub := withCardStub(t)
	mgr := NewManager(&model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	origMgr := GetManager()
	SetManager(mgr) // started=false
	origChecker := clientChecker
	RegisterClientChecker(&mockClientChecker{hasConnected: false})
	origMode := setupPushMode("dingtalk")
	t.Cleanup(func() {
		SetManager(origMgr)
		clientChecker = origChecker
		origMode()
	})

	WatchStreamCard("s1", userTarget("u1"), "h")
	StreamDelta("s1", "text")
	if st := streamCards.get("s1"); st != nil {
		t.Error("watcher must not arm while the manager is stopped")
	}
	if len(stub.snapshotCreates()) != 0 {
		t.Error("no card calls expected")
	}
}

func TestStreamCard_CreateFailureDropsState(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	stub := withCardStub(t)
	stub.failOn = "create"
	stub.failCount = 10
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})

	WatchStreamCard("s1", userTarget("u1"), "h")
	StreamDelta("s1", "text")
	waitFor(t, func() bool { return streamCards.get("s1") == nil }, "state dropped after create failure")
	if len(stub.snapshotStreams()) != 0 {
		t.Error("no stream frames after create failure")
	}
	// Further deltas are no-ops: the state is gone, so nothing is even scheduled.
	StreamDelta("s1", "more")
	waitStreamFrames(t)
	if len(stub.snapshotStreams()) != 0 {
		t.Error("streaming stayed dead")
	}
}

// A card whose frame failed still belongs to the turn: streaming stops, but the
// box that landed is closed with what it actually shows and claims nothing, so
// the terminal push carries the whole answer. Only a turn that never got a card
// is dropped outright.
func TestStreamCard_StreamFailureClosesCardAndHaltsStreaming(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	stub := withCardStub(t)
	stub.failOn = "stream"
	stub.failCount = 1
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})

	WatchStreamCard("s-halt", userTarget("u1"), "h")
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 1 }, "create")
	StreamDelta("s-halt", "text")
	waitFor(t, func() bool {
		st := streamCards.get("s-halt")
		if st == nil {
			return false
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.halted
	}, "streaming halted after the frame failed")
	// halted is checked before any frame goroutine starts, so draining the
	// frames that were already in flight is the exact barrier here — a sleep
	// only looked deterministic on an idle machine.
	StreamDelta("s-halt", "more")
	waitStreamFrames(t)
	if n := len(stub.snapshotStreams()); n != 0 {
		t.Errorf("no frame may land after the failure, got %d", n)
	}

	StreamFinal("s-halt", common.TurnCompleted)
	waitFor(t, func() bool { return len(stub.snapshotUpdates()) == 1 }, "the landed card is closed")
	// The finalize frame is a separate attempt: with the one injected failure
	// already spent on the incremental frame, it accepts the full segment. That
	// is the point of retrying at finalize — the card ends up with the text and
	// may claim the terminal push instead of leaving the user with a duplicate.
	d, ok := takeCardDelivery("s-halt", "u1")
	if !ok {
		t.Fatal("the finalize frame carried the text; the card must claim the terminal push")
	}
	if d.deliveredRunes < runeLen("textmore") {
		t.Errorf("claim covers %d runes, want the whole segment", d.deliveredRunes)
	}
	if streamCards.get("s-halt") != nil {
		t.Error("state removed after the closing pass")
	}
}

// A frame answered HTTP 200 with success:true but result:false is the platform
// refusing it, not delivering it. The strict update receipt must read it as a
// failure: streaming halts and the half-filled card claims nothing, so the
// terminal push still carries the whole answer. Booking it as landed is how a
// card freezes on 处理中… while nobody sees the text.
func TestStreamCard_RefusedFrameHaltsStreaming(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	stub := withCardStub(t)
	stub.refuseStream = true
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})

	WatchStreamCard("s-refused", userTarget("u1"), "h")
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 1 }, "create")
	StreamDelta("s-refused", "text")
	waitFor(t, func() bool {
		st := streamCards.get("s-refused")
		if st == nil {
			return false
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.halted
	}, "refused frame halts streaming")
	if n := len(stub.snapshotStreams()); n != 0 {
		t.Errorf("a refused frame must not be booked as delivered, got %d", n)
	}

	StreamFinal("s-refused", common.TurnCompleted)
	waitStreamFrames(t)
	if d, ok := takeCardDelivery("s-refused", "u1"); ok {
		t.Errorf("a card holding no accepted text must not claim the terminal push: %+v", d)
	}
}

// The answer is cut into per-card segments the way Qoder cuts deliveries: at
// the last newline inside the budget (never before 60% of it), with the cut's
// newline dropped, and with exact source offsets so coverage stays honest.
func TestSplitStreamSegments(t *testing.T) {
	if got := splitStreamSegments("", 10); got != nil {
		t.Errorf("empty text has no cards: %#v", got)
	}
	if got := splitStreamSegments("abc", 10); len(got) != 1 || got[0].text != "abc" || got[0].end != 3 {
		t.Errorf("text within one budget stays whole: %#v", got)
	}

	text := "aaaa\nbbbb\nccccdddd"
	got := splitStreamSegments(text, 10)
	if len(got) != 2 {
		t.Fatalf("want 2 segments, got %#v", got)
	}
	if got[0].text != "aaaa\nbbbb" || got[0].end != 10 {
		t.Errorf("cut at the last newline, offset past the dropped one: %#v", got[0])
	}
	if got[1].text != "ccccdddd" || got[1].end != runeLen(text) {
		t.Errorf("tail segment: %#v", got[1])
	}

	hard := strings.Repeat("字", 25)
	got = splitStreamSegments(hard, 10)
	if len(got) != 3 || runeLen(got[0].text) != 10 || runeLen(got[1].text) != 10 || runeLen(got[2].text) != 5 {
		t.Fatalf("rune-exact cuts: %#v", got)
	}
	if got[2].end != 25 {
		t.Errorf("end offsets must reach the source end: %#v", got[2])
	}

	front := "\n" + strings.Repeat("x", 20)
	got = splitStreamSegments(front, 10)
	if len(got) < 1 || runeLen(got[0].text) != 10 {
		t.Errorf("a newline at the window head must not carve a 1-rune card: %#v", got)
	}
}

// Qoder puts a long answer into more cards, never into a truncated preview: each
// card streams its own segment, the card set holds the whole reply, and the
// terminal push stays silent.
func TestStreamCard_LongReplySplitsIntoCards(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	stub := withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})

	full := strings.Repeat("字", streamSegmentRunes+50)
	WatchStreamCard("s-split", userTarget("u1"), "h")
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 1 }, "card at arm time")
	StreamDelta("s-split", full)
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 2 }, "second card carries the overflow")
	StreamFinal("s-split", common.TurnCompleted)
	// updates: the placeholder's statusLine flip, then one closing update per card.
	waitFor(t, func() bool { return len(stub.snapshotUpdates()) >= 3 }, "both cards closed")

	pm := stub.snapshotCreates()[1]["cardData"].(map[string]any)["cardParamMap"].(map[string]any)
	if got, _ := pm[streamCardKey].(string); runeLen(got) != 50 {
		t.Errorf("the second card carries only the overflow, got %d runes", runeLen(got))
	}
	for _, f := range stub.snapshotStreams() {
		body, _ := f["content"].(string)
		if strings.Contains(body, "…") {
			t.Error("a streamed frame must never clip the answer with an ellipsis")
		}
	}

	var d *cardDelivery
	waitFor(t, func() bool {
		var ok bool
		d, ok = takeCardDelivery("s-split", "u1")
		return ok
	}, "delivery ledger recorded")
	if d.deliveredRunes != runeLen(full) {
		t.Errorf("delivered = %d runes, want the whole %d", d.deliveredRunes, runeLen(full))
	}
}

// The streamed frames already carry the text: if the finished-state instance
// update fails, the cards still showed everything, so the ledger keeps full
// coverage rather than duplicating the reply as a Markdown bubble.
func TestStreamCard_FinalUpdateFailureKeepsDeliveredText(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	stub := withCardStub(t)
	stub.failOn = "update"
	stub.failCount = 10
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	var cap sentCapture
	_, restoreSrv := stubRobotServer(t, &cap)
	t.Cleanup(restoreSrv)

	full := strings.Repeat("文", streamSegmentRunes+50)
	WatchStreamCard("s-upd", userTarget("u1"), "h")
	StreamDelta("s-upd", full)
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 2 }, "both cards")
	StreamFinal("s-upd", common.TurnCompleted)

	PushSessionEvent("s-upd", "completed", "T", full, "/p", "", "")
	if got := markdownTexts(cap.snapshot()); len(got) != 0 {
		t.Errorf("the cards carried the answer, no bubble expected: %d messages", len(got))
	}
}

func TestStreamCard_ResetClearsText(t *testing.T) {
	stub := withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	t.Cleanup(func() { streamCards.drop("s1", streamCards.get("s1")) })

	WatchStreamCard("s1", userTarget("u1"), "h")
	st := streamCards.get("s1")
	if st == nil {
		t.Fatal("watcher not armed")
	}
	st.mu.Lock()
	st.text.WriteString("gone")
	st.mu.Unlock()
	StreamReset("s1")
	st.mu.Lock()
	got := st.text.String()
	st.mu.Unlock()
	if got != "" {
		t.Errorf("text after reset = %q", got)
	}
	if len(stub.snapshotStreams()) != 0 {
		t.Error("reset must not send a frame")
	}
}

// The executor calls push.ImStreamFinal and immediately after it the
// completed-status push, which consults the delivery ledger. The ledger is
// recorded by the finalize frame's goroutine, so StreamFinal must not return
// before that lands — otherwise the user gets the reply twice: once in the
// card, once as a full Markdown bubble.
func TestStreamCard_SlowFinalFrameDoesNotRaceTerminalPush(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	stub := withCardStub(t)
	stub.streamDur = 250 * time.Millisecond
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	var cap sentCapture
	_, restoreSrv := stubRobotServer(t, &cap)
	t.Cleanup(restoreSrv)

	WatchStreamCard("s-race", userTarget("u1"), "H")
	StreamDelta("s-race", "hello")
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 1 }, "card create")
	StreamDelta("s-race", " world")
	StreamFinal("s-race", common.TurnCompleted)

	PushSessionEvent("s-race", "completed", "T", "hello world", "/p", "", "")
	if got := markdownTexts(cap.snapshot()); len(got) != 0 {
		t.Errorf("terminal push must wait for the ledger, got full-reply duplicates %v", got)
	}
}

// Qoder shows the box the moment the message is accepted: a turn that spends
// minutes in tool calls must not leave the chat blank until text arrives.
func TestStreamCard_WatchCreatesCardImmediately(t *testing.T) {
	stub := withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	t.Cleanup(func() { streamCards.drop("s-now", streamCards.get("s-now")) })

	WatchStreamCard("s-now", userTarget("u1"), "ClawBench | T")
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 1 }, "card create at arm time")
	cd := stub.snapshotCreates()[0]["cardData"].(map[string]any)["cardParamMap"].(map[string]any)
	if cd["statusLine"] != common.T("PushCardStatusProcessing") {
		t.Errorf("fresh card must show the processing status, got %v", cd["statusLine"])
	}
	if cd[streamCardKey] != common.T("PushCardStatusProcessing") {
		t.Errorf("fresh card body must be the receipt placeholder, got %v", cd[streamCardKey])
	}
	// The placeholder is display-only: it must never become assistant text.
	st := streamCards.get("s-now")
	if st == nil {
		t.Fatal("watcher not armed")
	}
	st.mu.Lock()
	real := st.text.String()
	st.mu.Unlock()
	if real != "" {
		t.Errorf("placeholder booked as assistant text: %q", real)
	}
}

// The first real delta replaces the receipt body instead of appending to it,
// and the frames carry only assistant text — never the placeholder itself.
func TestStreamCard_FirstDeltaOverwritesPlaceholder(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	stub := withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	t.Cleanup(func() { streamCards.drop("s-over", streamCards.get("s-over")) })

	WatchStreamCard("s-over", userTarget("u1"), "H")
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 1 }, "placeholder create")
	StreamDelta("s-over", "real answer")
	waitFor(t, func() bool {
		fs := stub.snapshotStreams()
		return len(fs) >= 1 && fs[0]["content"] == "real answer"
	}, "first delta overwrites the placeholder")
	for _, f := range stub.snapshotStreams() {
		if c, _ := f["content"].(string); c == common.T("PushCardStatusProcessing") {
			t.Error("the receipt placeholder must never be streamed as answer text")
		}
	}
	if d, ok := takeCardDelivery("s-over", "u1"); ok {
		t.Errorf("arming a placeholder must not claim the terminal push: %+v", d)
	}
}

// The placeholder is neither part of the finished answer nor delivered text:
// the ledger books exactly the real runes, so the terminal push cannot repeat
// or double-count the receipt notice.
func TestStreamCard_PlaceholderExcludedFromFinalAnswerAndLedger(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	stub := withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})

	WatchStreamCard("s-final", userTarget("u1"), "H")
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 1 }, "placeholder create")
	answer := strings.Repeat("答", 123)
	StreamDelta("s-final", answer)
	StreamFinal("s-final", common.TurnCompleted)

	got, _ := finalCardParams(t, stub)[streamCardKey].(string)
	if got != answer {
		t.Errorf("final answer = %q, want only the real delta %q", got, answer)
	}
	var d *cardDelivery
	waitFor(t, func() bool {
		var ok bool
		d, ok = takeCardDelivery("s-final", "u1")
		return ok
	}, "delivery ledger recorded")
	if d.deliveredRunes != runeLen(answer) || d.fullText != answer {
		t.Errorf("ledger booked %d runes of %q, want exactly the %d real runes",
			d.deliveredRunes, d.fullText, runeLen(answer))
	}
}

// A turn whose text never streams (backend emits it only at finalize) must
// still get the full Markdown terminal push: an empty card carries nothing and
// must not claim the reply.
func TestStreamCard_EmptyCardDoesNotClaimTerminalPush(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	var cap sentCapture
	_, restoreSrv := stubRobotServer(t, &cap)
	t.Cleanup(restoreSrv)

	WatchStreamCard("s-empty", userTarget("u1"), "H")
	waitFor(t, func() bool { return streamCards.get("s-empty") != nil }, "card armed")
	StreamFinal("s-empty", common.TurnCompleted)

	PushSessionEvent("s-empty", "completed", "T", "完整回复", "/p", "", "")
	if got := markdownTexts(cap.snapshot()); len(got) == 0 {
		t.Error("an empty card must not swallow the terminal push")
	}
}

// finalCardParams waits for the finalize frame's card update and returns its
// variable map. The LAST update, not the first: a card that streamed text
// first received the one-key statusLine flip ("received" → "in progress"),
// and the closing pass rewrites the whole variable set after it.
func finalCardParams(t *testing.T, stub *cardStub) map[string]any {
	t.Helper()
	waitFor(t, func() bool { return len(stub.snapshotUpdates()) >= 1 }, "final card update")
	upds := stub.snapshotUpdates()
	upd := upds[len(upds)-1]
	cd, _ := upd["cardData"].(map[string]any)
	pm, _ := cd["cardParamMap"].(map[string]any)
	if pm == nil {
		t.Fatalf("final update carries no cardParamMap: %v", upd)
	}
	return pm
}

// A turn the user stopped, or one that failed, states so in the card it closes
// with: a truncated answer alone reads as a finished reply.
func TestStreamCard_NonCompletedTurnClosesWithOutcomeLine(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	cases := []struct {
		name     string
		session  string
		outcome  common.TurnOutcome
		want     string
		wantLine string
	}{
		{"interrupted", "s-stop", common.TurnInterrupted, common.T("PushTurnInterrupted"), common.T("PushCardStatusLineStopped")},
		{"failed", "s-fail", common.TurnFailed, common.T("PushTurnFailed"), common.T("PushCardStatusLineFailed")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stub := withCardStub(t)
			startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})

			WatchStreamCard(tc.session, userTarget("u1"), "H")
			StreamDelta(tc.session, "已经写出来的一部分")
			// Let the incremental frame (and its status flip) land before the
			// closing pass: finalizing mid-flight would hand the text to the
			// finalize frame itself and no flip is owed for that.
			waitFor(t, func() bool { return len(stub.snapshotStreams()) >= 1 }, "first streamed frame")
			StreamFinal(tc.session, tc.outcome)

			pm := finalCardParams(t, stub)
			got, _ := pm[streamCardKey].(string)
			if !strings.Contains(got, "已经写出来的一部分") {
				t.Errorf("the streamed answer must stay in the card, got %q", got)
			}
			if !strings.HasSuffix(got, tc.want) {
				t.Errorf("card must close with %q, got %q", tc.want, got)
			}
			// The status line names the outcome, not just "ended": a stopped
			// turn must not read as a finished one.
			if sl, _ := pm["statusLine"].(string); sl != tc.wantLine {
				t.Errorf("closing status line = %q, want %q", sl, tc.wantLine)
			}
			// The paginated read view carries the same closing line.
			if blocks, ok := pm["blockList"].(string); !ok || !strings.Contains(blocks, tc.want) {
				t.Errorf("blockList missing the outcome line: %v", pm["blockList"])
			}
			// The first streamed text flipped the placeholder from "received"
			// to "in progress" while the answer was still flowing.
			upds := stub.snapshotUpdates()
			if len(upds) < 2 {
				t.Fatalf("the running flip must precede the closing update, got %d updates", len(upds))
			}
			flipCD, _ := upds[0]["cardData"].(map[string]any)
			flipPM, _ := flipCD["cardParamMap"].(map[string]any)
			if flipPM["statusLine"] != common.T("PushCardStatusLineRunning") {
				t.Errorf("first text must flip the placeholder to running, got %v", flipPM["statusLine"])
			}
			if _, ok := flipPM["flowStatus"]; ok {
				t.Errorf("the flip is a single-key update, not the closing rewrite: %v", flipPM)
			}
			// isError is reserved for a failed turn; a stopped one ends cleanly.
			fs := stub.snapshotStreams()
			last := fs[len(fs)-1]
			if wantErr := tc.outcome == common.TurnFailed; last["isError"] != wantErr {
				t.Errorf("finalize frame isError = %v, want %v", last["isError"], wantErr)
			}
		})
	}
}

// A card that streamed nothing is not left blank. Qoder closes the placeholder
// with its finished line; a stopped or failed turn instead closes with its own
// outcome line, which says more.
func TestStreamCard_EmptyCardClosesWithStatusLine(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	stub := withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	WatchStreamCard("s-blank", userTarget("u1"), "H")
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 1 }, "placeholder create")
	cd := stub.snapshotCreates()[0]["cardData"].(map[string]any)["cardParamMap"].(map[string]any)
	if cd[streamCardKey] != common.T("PushCardStatusProcessing") {
		t.Errorf("arm-time body = %v, want the receipt placeholder", cd[streamCardKey])
	}
	StreamFinal("s-blank", common.TurnCompleted)

	if got, _ := finalCardParams(t, stub)[streamCardKey].(string); got != common.T("PushCardStatusFinished") {
		t.Errorf("an empty completed card should close with the finished line, got %q", got)
	}
	for _, f := range stub.snapshotStreams() {
		if c, _ := f["content"].(string); c == common.T("PushCardStatusProcessing") {
			t.Error("the receipt placeholder must never be finalized as the answer")
		}
	}
	if d, ok := takeCardDelivery("s-blank", "u1"); ok {
		t.Errorf("a placeholder-only card must not claim the terminal push: %+v", d)
	}
}

// With the switch OFF the gate is global: one connected workbench tab stops
// every session's card from streaming. Switching it ON only exempts the
// session explicitly @-addressed from DingTalk, not every session.
func TestStreamEnabled_GlobalSuppressionWhenClientOnline(t *testing.T) {
	defer setupPushMode("dingtalk")()
	origChecker := clientChecker
	t.Cleanup(func() { clientChecker = origChecker })
	origSwitch := model.ConfigInstance.PushWhenClientOnline
	t.Cleanup(func() { model.ConfigInstance.PushWhenClientOnline = origSwitch })
	model.ConfigInstance.PushWhenClientOnline = false

	RegisterClientChecker(&mockClientChecker{hasConnected: true, viewingSession: "s1"})
	mgr := stubManager()
	mgr.started = true
	origMgr := GetManager()
	t.Cleanup(func() { SetManager(origMgr) })
	SetManager(mgr)
	if streamEnabled(mgr, "s1") {
		t.Error("the session being viewed in the UI must not open an IM card")
	}
	if streamEnabled(mgr, "s2") {
		t.Error("an unrelated session must also stay silent while the switch is off")
	}
}

// The switch's ON position lets exactly the @-addressed session keep
// streaming; an unrelated session still has no card.
func TestStreamEnabled_SwitchOnOnlyExemptsAddressedSession(t *testing.T) {
	defer setupPushMode("dingtalk")()
	origChecker := clientChecker
	t.Cleanup(func() { clientChecker = origChecker })
	origSwitch := model.ConfigInstance.PushWhenClientOnline
	t.Cleanup(func() { model.ConfigInstance.PushWhenClientOnline = origSwitch })
	origDB := db
	t.Cleanup(func() { db = origDB })
	model.ConfigInstance.PushWhenClientOnline = true

	RegisterClientChecker(&mockClientChecker{hasConnected: true, viewingSession: "s-other"})
	mgr := stubManager()
	mgr.started = true
	origMgr := GetManager()
	t.Cleanup(func() { SetManager(origMgr) })
	SetManager(mgr)

	db = &mockDB{subscribers: []common.SubscriberInfo{{UserID: "u1"}}}
	if !streamEnabled(mgr, "s-sync") {
		t.Error("the @-addressed session must keep its IM card while the switch is on")
	}
	db = &mockDB{}
	if streamEnabled(mgr, "s-plain") {
		t.Error("an un-@-addressed session must stay silent while the switch is on")
	}
}

// A content_reset can make the text a card last accepted (the failed attempt)
// no longer a prefix of the new segment. The finalize frame must carry the NEW
// text, not the stale one: otherwise the card shows the abandoned attempt and
// the delivery claim suppresses the real answer.
func TestStreamCard_ResetThenFailedFrameFinalizesNewText(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	stub := withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})

	WatchStreamCard("s-reset-fail", userTarget("u1"), "h")
	StreamDelta("s-reset-fail", "AAAA")
	waitFor(t, func() bool { return len(stub.snapshotStreams()) >= 1 }, "first frame")

	// Fail only the frame after the reset.
	stub.mu.Lock()
	stub.failOn = "stream"
	stub.failCount = 1
	stub.mu.Unlock()

	StreamReset("s-reset-fail")
	StreamDelta("s-reset-fail", "BB")
	waitFor(t, func() bool {
		st := streamCards.get("s-reset-fail")
		if st == nil {
			return false
		}
		st.mu.Lock()
		defer st.mu.Unlock()
		return st.halted
	}, "frame after reset fails")

	StreamFinal("s-reset-fail", common.TurnCompleted)
	waitStreamFrames(t)

	var finalized map[string]any
	for _, frame := range stub.snapshotStreams() {
		if isFinalize, _ := frame["isFinalize"].(bool); isFinalize {
			finalized = frame
		}
	}
	if finalized == nil {
		t.Fatal("no finalize frame")
	}
	if got, _ := finalized["content"].(string); got != "BB" {
		t.Errorf("finalize content = %q, want the new text %q (stale text must not win)", got, "BB")
	}
}

// A message that arrives while a turn is still running is queued. It must not
// steal the running turn's card: the new arm is deferred until the old card set
// closes, then the queued turn gets a fresh card of its own.
func TestStreamCard_QueuedMessageDefersArm(t *testing.T) {
	defer func(orig time.Duration) { streamUpdateInterval = orig }(streamUpdateInterval)
	streamUpdateInterval = 0

	stub := withCardStub(t)
	startTestManager(t, &model.DingTalkConfig{AppKey: "k", AppSecret: "s", AiCardTemplateID: "ai-tpl"})
	origMessenger := sessionMessenger
	sessionMessenger = &mockSessionMessenger{runningSessions: []common.SessionInfo{{ID: "s-queue"}}}
	t.Cleanup(func() {
		sessionMessenger = origMessenger
		streamCards.drop("s-queue", streamCards.get("s-queue"))
		purgeCardDeliveries("s-queue")
	})

	WatchStreamCard("s-queue", userTarget("u1"), "h")
	StreamDelta("s-queue", "first")
	waitFor(t, func() bool { return len(stub.snapshotStreams()) >= 1 }, "first turn streams into its card")

	// Queued message: the running turn's card must stay, with a deferred arm.
	WatchStreamCard("s-queue", userTarget("u1"), "h")
	first := streamCards.get("s-queue")
	if first == nil {
		t.Fatal("the running turn's card state must stay")
	}
	first.mu.Lock()
	deferred := first.next
	first.mu.Unlock()
	if deferred == nil {
		t.Fatal("the queued message must be deferred, not armed over the running card")
	}
	if n := len(stub.snapshotCreates()); n != 1 {
		t.Fatalf("no second card before the running turn closes, got %d creates", n)
	}

	StreamDelta("s-queue", " tail")
	StreamFinal("s-queue", common.TurnCompleted)
	waitFor(t, func() bool { return len(stub.snapshotCreates()) == 2 }, "the deferred card is armed after close")
}
