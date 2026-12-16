package main

import (
	"testing"

	"clawbench/internal/push/common"
	"clawbench/internal/service"
)

// The three channel messengers must expose identical session metadata; the
// conversion lives in one helper so the field mapping cannot drift.
func TestPushSessionInfoMapping(t *testing.T) {
	src := service.DingTalkSessionInfo{
		ID: "s1", Title: "Title", ProjectPath: "/p/x",
		Backend: "codex", AgentID: "a1", Model: "m1",
	}
	want := common.SessionInfo{
		ID: "s1", Title: "Title", ProjectPath: "/p/x",
		Backend: "codex", AgentID: "a1", Model: "m1",
	}
	if got := pushSessionInfo(src); got != want {
		t.Errorf("pushSessionInfo = %+v, want %+v", got, want)
	}
	if got := pushSessionInfos([]service.DingTalkSessionInfo{src, src}); len(got) != 2 || got[1] != want {
		t.Errorf("pushSessionInfos = %+v", got)
	}
	if got := pushSessionInfos(nil); len(got) != 0 {
		t.Errorf("empty input must yield empty output, got %d", len(got))
	}
}

func TestAllSessionMessengersImplementInterface(t *testing.T) {
	var _ common.SessionMessenger = dingtalkSessionMessenger{}
	var _ common.SessionMessenger = feishuSessionMessenger{}
	var _ common.SessionMessenger = wechatSessionMessenger{}
}
