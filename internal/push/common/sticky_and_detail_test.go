package common

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// stubTargetStore records what the sticky-target helpers did with the store.
type stubTargetStore struct {
	id      string
	getErr  error
	setErr  error
	setArgs []string
}

func (s *stubTargetStore) GetLastSessionID(string) (string, error) {
	return s.id, s.getErr
}

func (s *stubTargetStore) SetLastSessionID(userID, sessionID string) error {
	s.setArgs = append(s.setArgs, userID+"="+sessionID)
	return s.setErr
}

func TestReadStickyTarget(t *testing.T) {
	t.Run("returns the recorded session", func(t *testing.T) {
		db := &stubTargetStore{id: "s1"}
		if got := ReadStickyTarget("dingtalk", db, "u1"); got != "s1" {
			t.Fatalf("got %q, want the recorded session", got)
		}
	})

	// A nil store means the channel runs without one (a test double, or a
	// backend whose wiring does not persist), which is "none recorded", not a
	// panic on the reply path.
	t.Run("nil store reads as none recorded", func(t *testing.T) {
		if got := ReadStickyTarget("dingtalk", nil, "u1"); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})

	// A read failure degrades to the same answer the user needs anyway ("pick a
	// session with /ls"), so a database hiccup cannot break the reply.
	t.Run("read failure degrades to none recorded", func(t *testing.T) {
		db := &stubTargetStore{getErr: errors.New("db down")}
		if got := ReadStickyTarget("feishu", db, "u1"); got != "" {
			t.Fatalf("got %q, want empty on a read failure", got)
		}
	})
}

func TestWriteStickyTarget(t *testing.T) {
	t.Run("records the session under the user", func(t *testing.T) {
		db := &stubTargetStore{}
		WriteStickyTarget("wechat", db, "u1", "s9")
		if len(db.setArgs) != 1 || db.setArgs[0] != "u1=s9" {
			t.Fatalf("writes = %v, want one write of u1=s9", db.setArgs)
		}
	})

	t.Run("nil store writes nothing", func(t *testing.T) {
		WriteStickyTarget("wechat", nil, "u1", "s9")
	})

	// The message was already delivered; a failed write must not surface as an
	// error the caller would have to handle mid-reply.
	t.Run("write failure is swallowed", func(t *testing.T) {
		db := &stubTargetStore{setErr: errors.New("db down")}
		WriteStickyTarget("wechat", db, "u1", "s9")
		if len(db.setArgs) != 1 {
			t.Fatalf("writes = %v, want the attempt recorded", db.setArgs)
		}
	})
}

// The Markdown and plain-text forms must agree on content and differ only in
// markup: DingTalk and Feishu render the first, WeChat shows the second raw, and
// one shared renderer is why the same waiting card reads the same everywhere.
func TestCardPendingDetail_MarkdownAndPlainAgreeOnContent(t *testing.T) {
	const title = "删除任务"
	const detail = "任务「每日备份」每天 18:00"

	md := CardPendingDetailMarkdown(title, detail)
	plain := CardPendingDetailText(title, detail)

	for _, want := range []string{title, detail} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown missing %q:\n%s", want, md)
		}
		if !strings.Contains(plain, want) {
			t.Errorf("plain text missing %q:\n%s", want, plain)
		}
	}
	if !strings.Contains(md, "**") {
		t.Errorf("markdown must carry its labels in bold:\n%s", md)
	}
	if strings.Contains(plain, "**") || strings.Contains(plain, "`") {
		t.Errorf("plain text must carry no markup:\n%s", plain)
	}
	if !strings.Contains(md, "\n\n") {
		t.Errorf("markdown lines must be blank-line separated:\n%s", md)
	}
	if !strings.Contains(plain, "\n") {
		t.Errorf("plain text must keep one line per field:\n%s", plain)
	}
}

// Degenerate inputs must not produce a half-sentence: empty stays empty, and a
// title alone still renders.
func TestCardPendingDetail_DegenerateInputs(t *testing.T) {
	if got := CardPendingDetailMarkdown("", ""); got != "" {
		t.Errorf("empty everything = %q, want empty", got)
	}
	if got := CardPendingDetailText("", ""); got != "" {
		t.Errorf("empty everything = %q, want empty", got)
	}
	if got := CardPendingDetailText("删除任务", ""); !strings.Contains(got, "删除任务") {
		t.Errorf("got %q, want the title kept", got)
	}
}

// A card body is now the full Markdown (up to 8000 runes): the IM push only
// points at the waiting card, so it repeats a clipped preview instead of the
// whole document.
func TestCardPendingDetail_ClipsLongDetailForPush(t *testing.T) {
	long := strings.Repeat("很长的正文。", 200)
	if got := len([]rune(clipCardDetail(long))); got != cardDetailPushMaxRunes+1 {
		t.Errorf("clipCardDetail length = %d, want %d (cap + ellipsis)", got, cardDetailPushMaxRunes+1)
	}
	if !strings.HasSuffix(clipCardDetail(long), "…") {
		t.Error("clipped detail must end with an ellipsis")
	}
	md := CardPendingDetailMarkdown("新建技能", long)
	plain := CardPendingDetailText("新建技能", long)
	if len([]rune(md)) > cardDetailPushMaxRunes+40 {
		t.Errorf("markdown push body is too long: %d runes", len([]rune(md)))
	}
	if len([]rune(plain)) > cardDetailPushMaxRunes+40 {
		t.Errorf("plain push body is too long: %d runes", len([]rune(plain)))
	}
	// Short details pass through untouched (no ellipsis added).
	if got := clipCardDetail("任务「每日备份」"); got != "任务「每日备份」" {
		t.Errorf("short detail changed: %q", got)
	}
}

// HandleIncomingText must answer a message that has nowhere to go, without
// delivering it anywhere.
func TestHandleIncomingText_NoTargetIsAnswered(t *testing.T) {
	resetPickCacheForTest()

	m := &mockMessenger{running: map[string]bool{}}
	h := &recordingHost{scope: "chat"}

	HandleIncomingText(context.Background(), h, m, "你好", "你好")

	if len(h.delivered) != 0 {
		t.Fatalf("delivered = %+v, want nothing without a target", h.delivered)
	}
	if h.noTarget != 1 {
		t.Fatalf("noTarget = %d, want exactly one hint", h.noTarget)
	}
}

// PickPayload keeps whatever the channel added on top of the routing text. On
// WeChat the routing text is a suffix of what gets delivered (the quoted block
// is appended), so the payload has to be rebuilt from the prefix rather than
// returned as bare "rest" — that would drop the quote block.
func TestPickPayload(t *testing.T) {
	if got := PickPayload("@2 hi", "@2 hi", "hi"); got != "hi" {
		t.Errorf("plain = %q, want the payload", got)
	}
	// The delivered text carries extra content after the routing text.
	if got := PickPayload("@2 hi", "hi", "hi"); got != "@2 hi" {
		t.Errorf("prefixed = %q, want the prefix kept", got)
	}
	// When the routing text is not a suffix at all, only the payload survives.
	if got := PickPayload("something else", "@2 hi", "hi"); got != "hi" {
		t.Errorf("unrelated = %q, want the payload alone", got)
	}
}

// The reply hint names the row for a list the user actually holds, and falls
// back to a sentence when the session is not in that list.
func TestReplyHint(t *testing.T) {
	resetPickCacheForTest()
	rememberList("userA", []SessionInfo{
		{ID: "s1", Title: "First", ProjectPath: "/p/a"},
		{ID: "s2", Title: "Second", ProjectPath: "/p/a"},
	})

	wantRow := T("PushReplyHintSend", map[string]any{"Row": 2})
	if got := ReplyHint("userA", "s2", "PushReplyHintSend"); got != wantRow {
		t.Errorf("ReplyHint = %q, want the row named", got)
	}

	wantPlain := T("PushReplyHintSendPlain", map[string]any{"Row": 2})
	if got := ReplyHintPlain("userA", "s2", "PushReplyHintSend"); got != wantPlain {
		t.Errorf("ReplyHintPlain = %q, want the plain form", got)
	}

	wantNoRow := T("PushReplyHintSendNoRow")
	if got := ReplyHint("userA", "never-listed", "PushReplyHintSend"); got != wantNoRow {
		t.Errorf("ReplyHint for an unlisted session = %q, want the /ls sentence", got)
	}
}

// The exported test hooks must really touch the same cache the production code
// reads; the channel packages build their fixtures through them.
func TestRememberListForTest_FeedsTheRealCache(t *testing.T) {
	ForgetListsForTest()

	RememberListForTest("chat", []SessionInfo{{ID: "s1", Title: "First"}})

	if got := PickStateFor("chat"); got != PickFresh {
		t.Fatalf("after RememberListForTest state = %v, want PickFresh", got)
	}
	if got := RowForSession("chat", "s1"); got != 1 {
		t.Fatalf("row = %d, want 1", got)
	}

	ForgetListsForTest()
	if got := PickStateFor("chat"); got != PickUnavailable {
		t.Fatalf("after ForgetListsForTest state = %v, want PickUnavailable", got)
	}
}

// A cache entry of the wrong type is dropped rather than panicking: the cache is
// process-wide and outlives any single caller, so a stale entry must not take
// the reply path down with it.
func TestRecallList_DropsAMalformedEntry(t *testing.T) {
	ForgetListsForTest()
	sharedListCache.Store("chat", "not a list")

	if _, ok := RecallList("chat"); ok {
		t.Fatal("a malformed entry must not be returned as a list")
	}
	if _, ok := sharedListCache.Load("chat"); ok {
		t.Fatal("a malformed entry must be dropped")
	}
}

// A command runner built with no messenger is the "nothing is wired yet" state.
// Reading a session's project must answer "" rather than panicking, and a
// command that needs a target must report the failure instead.
func TestRunner_NilMessengerDegrades(t *testing.T) {
	resetPickCacheForTest()

	h := &recordingHost{scope: "chat", target: "s1"}
	r := &Runner{Host: h}

	if got := r.sessionProject("s1"); got != "" {
		t.Fatalf("sessionProject = %q, want empty without a messenger", got)
	}

	// /status with a session that cannot be resolved answers instead of
	// crashing, and the answer says no session is selected.
	r.Status(context.Background(), "")
	if len(h.texts)+len(h.sent) == 0 {
		t.Fatal("a status that cannot resolve a session must answer")
	}
}

// An error reply uses the channel's error title when it declares one, and a
// plain text reply when it does not. Two channels render error cards and one
// renders none, so both shapes have to work.
func TestRunner_FailUsesTheChannelErrorTitle(t *testing.T) {
	t.Run("with an error title", func(t *testing.T) {
		h := &recordingHost{scope: "chat"}
		r := &Runner{Host: h, Style: CommandStyle{ErrorTitleKey: "PushErrorTitle"}}
		r.fail(context.Background(), "boom")
		if len(h.sent) != 1 {
			t.Fatalf("sent = %+v, want one titled reply", h.sent)
		}
		if len(h.texts) != 0 {
			t.Errorf("texts = %v, want none when a title exists", h.texts)
		}
	})

	t.Run("without an error title", func(t *testing.T) {
		h := &recordingHost{scope: "chat"}
		r := &Runner{Host: h}
		r.fail(context.Background(), "boom")
		if len(h.texts) != 1 || h.texts[0] != "boom" {
			t.Fatalf("texts = %v, want the message verbatim", h.texts)
		}
		if len(h.sent) != 0 {
			t.Errorf("sent = %+v, want none without a title", h.sent)
		}
	})
}
