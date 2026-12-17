package common

import (
	"context"
	"errors"
	"strings"
	"testing"

	"clawbench/internal/model"
)

type recordTargetStore struct {
	targets map[string]string
}

func (s *recordTargetStore) GetLastSessionID(userID string) (string, error) {
	return s.targets[userID], nil
}

func (s *recordTargetStore) SetLastSessionID(userID, sessionID string) error {
	if s.targets == nil {
		s.targets = map[string]string{}
	}
	s.targets[userID] = sessionID
	return nil
}

type replies []Delivery

func runDeliver(t *testing.T, messenger SessionMessenger, sticky string, route Route) (replies, []string, *recordTargetStore) {
	t.Helper()
	store := &recordTargetStore{}
	var got replies
	var gones []string
	DeliverToSession(context.Background(), "sometoken", messenger, store, "u1", sticky, route,
		func(_ context.Context, note string) { gones = append(gones, note) },
		func(_ context.Context, d Delivery) { got = append(got, d) })
	return got, gones, store
}

func TestDeliverToSession_ResolveErrorRepliesWithErrorTitle(t *testing.T) {
	// No sticky target and no @N pick: "no target session" is an ordinary
	// resolve error, not a deleted session.
	got, gones, store := runDeliver(t, &mockMessenger{}, "", Route{Kind: RouteToSession, Message: "hi"})
	if len(gones) != 0 || len(got) != 1 {
		t.Fatalf("gones=%v replies=%v", gones, got)
	}
	if got[0].ErrorTitle != T("PushErrorTitle") || got[0].Body != "no target session" {
		t.Errorf("reply = %+v, want resolve error under the error title", got[0])
	}
	if len(store.targets) != 0 {
		t.Errorf("a failed resolve must not move the sticky target: %v", store.targets)
	}
}

type failingSendMessenger struct {
	*mockMessenger
	sendErr error
}

func (f *failingSendMessenger) SendMessageToSession(string, string, []model.FileEntry) error {
	return f.sendErr
}

func TestDeliverToSession_DeletedBeforeSendListsFreshSessions(t *testing.T) {
	m := &failingSendMessenger{mockMessenger: &mockMessenger{}, sendErr: errors.New("unknown session")}
	got, gones, store := runDeliver(t, m, "", Route{Kind: RouteToSession, SessionID: "gone", Message: "hi"})
	if len(got) != 0 || len(gones) != 1 || gones[0] != T("PushPickSessionGone") {
		t.Fatalf("want a fresh list, got gones=%v replies=%v", gones, got)
	}
	if len(store.targets) != 0 {
		t.Errorf("a failed send must not move the sticky target: %v", store.targets)
	}
}

func TestDeliverToSession_SendFailureRepliesWithReason(t *testing.T) {
	m := &failingSendMessenger{
		mockMessenger: &mockMessenger{sessions: []SessionInfo{{ID: "s1"}}},
		sendErr:       errors.New("boom"),
	}
	got, gones, store := runDeliver(t, m, "", Route{Kind: RouteToSession, SessionID: "s1", Message: "hi"})
	if len(gones) != 0 || len(got) != 1 {
		t.Fatalf("gones=%v replies=%v", gones, got)
	}
	if got[0].ErrorTitle != T("PushErrorTitle") || !strings.Contains(got[0].Body, T("PushSendMessageFailed")) {
		t.Errorf("reply = %+v, want send-failure text", got[0])
	}
	if len(store.targets) != 0 {
		t.Errorf("a failed send must not move the sticky target: %v", store.targets)
	}
}

func TestDeliverToSession_SuccessRecordsTargetAndProjectsReceipt(t *testing.T) {
	m := &mockMessenger{sessions: []SessionInfo{{ID: "s1", Title: "Work", ProjectPath: "/p/proj"}}}
	got, gones, store := runDeliver(t, m, "s1", Route{Kind: RouteToSession, Message: "hello"})
	if len(gones) != 0 || len(got) != 1 {
		t.Fatalf("gones=%v replies=%v", gones, got)
	}
	if got[0].ErrorTitle != "" || got[0].Title != T(SentTitleKey) {
		t.Errorf("receipt = %+v, want the success receipt", got[0])
	}
	if !strings.Contains(got[0].Body, "proj") {
		t.Errorf("receipt must name the project: %q", got[0].Body)
	}
	if store.targets["u1"] != "s1" {
		t.Errorf("successful send must record the sticky target, got %v", store.targets)
	}
}

func TestDeliverToSession_StickySessionGoneListsFreshSessions(t *testing.T) {
	got, gones, _ := runDeliver(t, &mockMessenger{}, "s-deleted", Route{Kind: RouteToSession, Message: "hi"})
	if len(got) != 0 || len(gones) != 1 || gones[0] != T("PushPickSessionGone") {
		t.Fatalf("want a fresh list, got gones=%v replies=%v", gones, got)
	}
}

func TestAttachmentSentReply_Notes(t *testing.T) {
	const sid = "abcdef12-0000-0000-0000-000000000000"
	if got := AttachmentSentReply(sid, "S", "/p/p", 1, BatchOutcome{Sent: 1}); strings.Contains(got.Body, "共") {
		t.Errorf("single file must not print a count: %q", got.Body)
	}
	if got := AttachmentSentReply(sid, "S", "/p/p", 3, BatchOutcome{Sent: 3}); !strings.Contains(got.Body, "（共 3 个文件）") {
		t.Errorf("missing count note: %q", got.Body)
	}
	if got := AttachmentSentReply(sid, "S", "/p/p", 2, BatchOutcome{Sent: 2, Failed: 1}); !strings.Contains(got.Body, "有 1 个文件下载失败") {
		t.Errorf("missing failure note: %q", got.Body)
	}
	if got := AttachmentSentReply(sid, "S", "/p/p", 5, BatchOutcome{Sent: 5, Truncated: true}); !strings.Contains(got.Body, "仅发送前 5 个") {
		t.Errorf("missing truncation note: %q", got.Body)
	}
}

// FilePaths feeds the "attachment sent to session" log line: one path per
// successfully downloaded entry, in order. An empty batch must answer an empty
// slice (never nil) so the caller can range over it and the log line stays
// consistent.
func TestFilePaths(t *testing.T) {
	got := FilePaths([]model.FileEntry{{Path: "/p/a.png"}, {Path: "/p/b.png"}})
	if len(got) != 2 || got[0] != "/p/a.png" || got[1] != "/p/b.png" {
		t.Fatalf("FilePaths = %v, want the entry paths in order", got)
	}
	if empty := FilePaths(nil); empty == nil || len(empty) != 0 {
		t.Errorf("FilePaths(nil) = %v, want an empty non-nil slice", empty)
	}
}
