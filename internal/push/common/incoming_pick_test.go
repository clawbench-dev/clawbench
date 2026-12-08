package common

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// An "@N" with no list shown in this chat AND no way to read one back has to be
// refused out loud. Quietly re-reading it as ordinary text would deliver "3"
// as a message to whatever session the chat last addressed.
func TestResolveAtPick_NoListAtAllIsRefused(t *testing.T) {
	resetPickCacheForTest()

	got := ResolveAtPick("@1 你好", "chat", nil)
	if got.Kind != AtMiss {
		t.Fatalf("@1 without a list = %+v, want AtMiss", got)
	}
	if got.Notice != T("PushPickNoList") {
		t.Errorf("notice = %q, want the no-list hint", got.Notice)
	}

	// A messenger whose list read fails is the same situation: nothing to pick
	// from, so the user is told to ask for a list rather than having the text
	// sent somewhere they did not name.
	broken := &failingMessenger{mockMessenger: &mockMessenger{}, listErr: errors.New("db down")}
	if got := ResolveAtPick("@1 你好", "chat", broken); got.Kind != AtMiss || got.Notice != T("PushPickNoList") {
		t.Errorf("unreadable list = %+v, want the no-list refusal", got)
	}
}

// "@N" is an explicit address, so with no list shown the rows are read on the
// spot instead of refusing: the user named a session, they should reach it.
func TestResolveAtPick_BuildsListOnDemand(t *testing.T) {
	resetPickCacheForTest()

	// Nothing is remembered for this scope, so the rows have to be read. The
	// limit is honoured: ListRecentSessions caps the slice it returns.
	m := &mockMessenger{sessions: []SessionInfo{
		{ID: "first", Title: "First"},
		{ID: "second", Title: "Second"},
	}}
	got := ResolveAtPick("@2 在吗", "chat", m)
	if got.Kind != AtHit {
		t.Fatalf("on-demand @2 = %+v, want AtHit", got)
	}
	if got.Route.SessionID != "second" || got.Route.Message != "在吗" || got.Row != 2 {
		t.Errorf("on-demand @2 = %+v, want row 2 carrying the message", got)
	}
}

// "0" is not a row: numbering starts at 1, and a "@0" is a typo the user has to
// be told about rather than having it resolve to nothing.
func TestResolveAtPick_ZeroRowIsRefused(t *testing.T) {
	resetPickCacheForTest()
	sessions := []SessionInfo{{ID: "only", Title: "Only"}}
	rememberList("chat", sessions)

	got := ResolveAtPick("@0 hi", "chat", &mockMessenger{sessions: sessions})
	if got.Kind != AtMiss {
		t.Fatalf("@0 = %+v, want AtMiss", got)
	}
	if !strings.Contains(got.Notice, "0") {
		t.Errorf("notice = %q, want the offending value echoed back", got.Notice)
	}
}

// A row number past the end of the list must say how many rows there are, so
// the user can pick again without asking for a fresh list.
func TestResolveAtPick_OutOfRangeNamesTheRowCount(t *testing.T) {
	resetPickCacheForTest()
	sessions := []SessionInfo{
		{ID: "a", Title: "A"},
		{ID: "b", Title: "B"},
		{ID: "c", Title: "C"},
	}
	rememberList("chat", sessions)

	got := ResolveAtPick("@7 hi", "chat", &mockMessenger{sessions: sessions})
	if got.Kind != AtMiss {
		t.Fatalf("@7 = %+v, want AtMiss", got)
	}
	if !strings.Contains(got.Notice, "3") {
		t.Errorf("notice = %q, want the row count (3)", got.Notice)
	}
}

// A stored list is used as-is however long ago it was shown; only a list that
// was never shown here triggers the read.
func TestResolveAtPick_PrefersTheRememberedList(t *testing.T) {
	resetPickCacheForTest()

	// The messenger would answer differently; the list the user actually read
	// is what the numbers refer to.
	m := &failingMessenger{mockMessenger: &mockMessenger{sessions: []SessionInfo{{ID: "from-db", Title: "From DB"}}}}
	rememberList("chat", []SessionInfo{{ID: "as-shown", Title: "As shown"}})

	got := ResolveAtPick("@1 hi", "chat", m)
	if got.Kind != AtHit || got.Route.SessionID != "as-shown" {
		t.Fatalf("@1 = %+v, want the row the user read", got)
	}
}

// Selecting a row with no list behind it any more refreshes rather than
// guessing: numbers that no longer line up must be replaced, not applied.
func TestSelectRow_ListVanishedRefreshes(t *testing.T) {
	resetPickCacheForTest()

	m := &mockMessenger{
		sessions: []SessionInfo{{ID: "s1", Title: "First", ProjectPath: "/p/a"}},
		running:  map[string]bool{},
	}
	h := &recordingHost{scope: "chat", target: "s1"}

	selectRow(context.Background(), h, m, "chat", 1)

	if len(h.remembered) != 0 {
		t.Fatalf("remembered = %v, want no target picked from a vanished list", h.remembered)
	}
	if len(h.sent) != 1 {
		t.Fatalf("replies = %+v, want a fresh list", h.sent)
	}
	if !strings.Contains(h.sent[0].body, T("PushPickNoList")) {
		t.Errorf("refreshed list must say why it appeared:\n%s", h.sent[0].body)
	}
}

// With no messenger able to read a list, the note itself is the only answer.
func TestRefreshList_NoMessengerRepliesWithTheNote(t *testing.T) {
	h := &recordingHost{scope: "chat"}

	refreshList(context.Background(), h, nil, "请先 /ls")

	if len(h.sent) != 0 {
		t.Fatalf("sent = %+v, want no list without a messenger", h.sent)
	}
	if len(h.texts) != 1 || h.texts[0] != "请先 /ls" {
		t.Fatalf("texts = %v, want the note verbatim", h.texts)
	}
}

// An out-of-range bare number is answered, not delivered: the chat has a list,
// so the number is a pick, and a pick that names no row must say so.
func TestHandleIncomingText_NumberOutOfRangeIsAnswered(t *testing.T) {
	resetPickCacheForTest()

	sessions := []SessionInfo{{ID: "s1", Title: "First", ProjectPath: "/p/a"}}
	rememberList("chat", sessions)
	m := &mockMessenger{sessions: sessions, running: map[string]bool{}}
	h := &recordingHost{scope: "chat"}

	HandleIncomingText(context.Background(), h, m, "5", "5")

	if len(h.delivered) != 0 {
		t.Fatalf("delivered = %+v, a name-less row must not be sent", h.delivered)
	}
	if len(h.texts) != 1 || !strings.Contains(h.texts[0], "1") {
		t.Fatalf("texts = %v, want a refusal naming the row count", h.texts)
	}
}

// A bare number before any list was shown is ordinary text: it must reach the
// session like any other message, not be swallowed as a pick.
func TestHandleIncomingText_NumberWithoutListGoesToTheModel(t *testing.T) {
	resetPickCacheForTest()

	m := &mockMessenger{
		sessions: []SessionInfo{{ID: "s1", Title: "First", ProjectPath: "/p/a"}},
		running:  map[string]bool{},
	}
	h := &recordingHost{scope: "chat", target: "s1"}

	HandleIncomingText(context.Background(), h, m, "42", "42")

	if len(h.delivered) != 1 || h.delivered[0].Message != "42" {
		t.Fatalf("delivered = %+v, want the number delivered as a message", h.delivered)
	}
}

// "@N 正文" with a body delivers to row N, and the pick token is stripped from
// what the session receives.
func TestHandleIncomingText_AtPickDeliversWithoutTheToken(t *testing.T) {
	resetPickCacheForTest()

	sessions := []SessionInfo{
		{ID: "s1", Title: "First", ProjectPath: "/p/a"},
		{ID: "s2", Title: "Second", ProjectPath: "/p/a"},
	}
	rememberList("chat", sessions)
	m := &mockMessenger{sessions: sessions, running: map[string]bool{}}
	h := &recordingHost{scope: "chat", target: "s1"}

	HandleIncomingText(context.Background(), h, m, "@2 跑一下测试", "@2 跑一下测试")

	if len(h.delivered) != 1 {
		t.Fatalf("delivered = %+v, want one message", h.delivered)
	}
	got := h.delivered[0]
	if got.SessionID != "s2" {
		t.Errorf("session = %q, want row 2", got.SessionID)
	}
	if got.Message != "跑一下测试" {
		t.Errorf("message = %q, want the text without the pick token", got.Message)
	}
	// An "@N 正文" address is a one-off: the sticky target is only moved by a
	// bare "@N" (or a bare number), so the next unprefixed message keeps going
	// where it already went. Changing it here would silently re-route the user
	// after a single addressed message.
	if len(h.remembered) != 0 {
		t.Errorf("remembered = %v, want the sticky target untouched", h.remembered)
	}
}

// A refused address is answered and nothing is delivered: falling through would
// send the text to a session the user did not name.
func TestHandleIncomingText_AtMissIsAnsweredNotDelivered(t *testing.T) {
	resetPickCacheForTest()

	// A list WAS shown, and it is too short: the address is refused on that
	// basis, which is the shape a user hits right after a session is deleted.
	sessions := []SessionInfo{{ID: "s1", Title: "First", ProjectPath: "/p/a"}}
	rememberList("chat", sessions)
	m := &mockMessenger{sessions: sessions, running: map[string]bool{}}
	h := &recordingHost{scope: "chat", target: "s1"}

	HandleIncomingText(context.Background(), h, m, "@3 hi", "@3 hi")

	if len(h.delivered) != 0 {
		t.Fatalf("delivered = %+v, want nothing delivered for a refused address", h.delivered)
	}
	want := T("PushPickOutOfRange", map[string]any{TemplateCount: 1})
	if len(h.texts) != 1 || h.texts[0] != want {
		t.Fatalf("texts = %v, want the out-of-range refusal", h.texts)
	}
}

// /status naming a session that cannot be read reports the failure rather than
// printing a status for a session that does not exist.
func TestStatus_UnresolvableTargetFails(t *testing.T) {
	resetPickCacheForTest()

	// No sessions at all, and an explicit target that does not resolve.
	m := &mockMessenger{running: map[string]bool{}}
	h := &recordingHost{scope: "chat", target: "gone"}

	newRunnerForTest(h, m).Status(context.Background(), "deadbeef00000000")

	if len(h.texts) != 1 {
		t.Fatalf("texts = %v, want one failure reply", h.texts)
	}
	if len(h.sent) != 0 {
		t.Fatalf("sent = %+v, a failed status must not print a status block", h.sent)
	}
}
