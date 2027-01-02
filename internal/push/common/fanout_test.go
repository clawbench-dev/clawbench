package common

import (
	"context"
	"errors"
	"testing"

	"clawbench/internal/model"
)

type fakeSubs struct {
	subs []SubscriberInfo
	err  error
}

func (f fakeSubs) GetSubscribers() ([]SubscriberInfo, error) { return f.subs, f.err }

type fakeClients struct{ connected bool }

func (f fakeClients) HasConnectedClients() bool { return f.connected }

func withPushMode(t *testing.T, mode string) {
	t.Helper()
	orig := model.ConfigInstance.PushMode
	model.ConfigInstance.PushMode = mode
	t.Cleanup(func() { model.ConfigInstance.PushMode = orig })
}

func TestPushMode_DefaultWhenUnset(t *testing.T) {
	withPushMode(t, "")
	if got := PushMode(); got != DefaultPushMode {
		t.Fatalf("PushMode() = %q, want %q", got, DefaultPushMode)
	}
	withPushMode(t, "feishu")
	if got := PushMode(); got != "feishu" {
		t.Fatalf("PushMode() = %q, want feishu", got)
	}
}

func TestFanOut_SuppressedByMode(t *testing.T) {
	withPushMode(t, "feishu")
	sent := 0
	ok := FanOut(context.Background(), FanOutArgs{
		Channel:     "dingtalk",
		Mode:        "dingtalk",
		Clients:     fakeClients{},
		Subscribers: fakeSubs{subs: []SubscriberInfo{{UserID: "u1"}}},
		Send:        func(context.Context, SubscriberInfo) error { sent++; return nil },
	})
	if ok || sent != 0 {
		t.Fatalf("a non-matching push mode must send nothing (ok=%v sent=%d)", ok, sent)
	}
}

func TestFanOut_SuppressedWhileClientConnected(t *testing.T) {
	withPushMode(t, "dingtalk")
	sent := 0
	ok := FanOut(context.Background(), FanOutArgs{
		Channel:     "dingtalk",
		Mode:        "dingtalk",
		Clients:     fakeClients{connected: true},
		Subscribers: fakeSubs{subs: []SubscriberInfo{{UserID: "u1"}}},
		Send:        func(context.Context, SubscriberInfo) error { sent++; return nil },
	})
	if ok || sent != 0 {
		t.Fatalf("an open UI must suppress the push (ok=%v sent=%d)", ok, sent)
	}
}

func TestFanOut_PushAlwaysOverridesClientOnline(t *testing.T) {
	withPushMode(t, "dingtalk")
	orig := model.ConfigInstance.PushAlways
	model.ConfigInstance.PushAlways = true
	t.Cleanup(func() { model.ConfigInstance.PushAlways = orig })

	sent := 0
	ok := FanOut(context.Background(), FanOutArgs{
		Channel:     "dingtalk",
		Mode:        "dingtalk",
		Clients:     fakeClients{connected: true},
		Subscribers: fakeSubs{subs: []SubscriberInfo{{UserID: "u1"}}},
		Send:        func(context.Context, SubscriberInfo) error { sent++; return nil },
	})
	if !ok || sent != 1 {
		t.Fatalf("push_always must push even with an open UI (ok=%v sent=%d)", ok, sent)
	}
}

func TestFanOut_PartialFailureStillCountsAsSent(t *testing.T) {
	withPushMode(t, "dingtalk")
	var tried []string
	ok := FanOut(context.Background(), FanOutArgs{
		Channel: "dingtalk",
		Mode:    "dingtalk",
		Subscribers: fakeSubs{subs: []SubscriberInfo{
			{UserID: "u1"}, {UserID: "u2"}, {UserID: "skipped"},
		}},
		SkipUser: func(s SubscriberInfo) bool { return s.UserID == "skipped" },
		Send: func(_ context.Context, sub SubscriberInfo) error {
			tried = append(tried, sub.UserID)
			if sub.UserID == "u2" {
				return errors.New("boom")
			}
			return nil
		},
	})
	if !ok {
		t.Fatal("one delivered subscriber must make the broadcast count as sent")
	}
	if len(tried) != 2 || tried[0] != "u1" || tried[1] != "u2" {
		t.Fatalf("tried = %v, want only the two non-skipped subscribers", tried)
	}
}

func TestFanOut_NothingSent(t *testing.T) {
	withPushMode(t, "dingtalk")
	ok := FanOut(context.Background(), FanOutArgs{
		Channel:     "dingtalk",
		Mode:        "dingtalk",
		Subscribers: fakeSubs{err: errors.New("db down")},
		Send:        func(context.Context, SubscriberInfo) error { return nil },
	})
	if ok {
		t.Fatal("a subscriber-list failure must report nothing sent")
	}
	if ok := FanOut(context.Background(), FanOutArgs{
		Channel: "dingtalk", Mode: "dingtalk",
		Subscribers: fakeSubs{},
		Send:        func(context.Context, SubscriberInfo) error { return nil },
	}); ok {
		t.Fatal("an empty subscriber list must report nothing sent")
	}
}
