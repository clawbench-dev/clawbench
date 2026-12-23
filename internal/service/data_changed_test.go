package service_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"clawbench/internal/service"
	"clawbench/internal/store"
	"clawbench/internal/ws"
)

type dataChangedCall struct {
	projectPath string
	scope       string
	appID       string
	sessionID   string
}

// captureDataChanged records every "data may have changed" announcement.
func captureDataChanged(t *testing.T) *[]dataChangedCall {
	t.Helper()
	// 提示是跟着终态广播一起发的，没有 WS 管理器时那一段根本不会执行；
	// 这里装一个空管理器，只为了让"决定要不要发"的逻辑跑起来。
	ws.SetManagerForTest(ws.NewManagerForTest())
	t.Cleanup(func() { ws.SetManagerForTest(nil) })
	var calls []dataChangedCall
	restore := service.SetDataChangedBroadcasterForTest(func(projectPath, scope, appID, sessionID string) {
		calls = append(calls, dataChangedCall{projectPath, scope, appID, sessionID})
	})
	t.Cleanup(restore)
	return &calls
}

// TestTerminalSessionEventAnnouncesDataChanged 确认一轮对话结束会发一条静默的
// "数据可能变了"提示。
//
// 左侧页签（任务、文件、托管应用页面）没有别的途径知道 AI 刚改了什么：托管
// 应用的数据是 AI 直接打应用自己的接口改的，平台全程看不见。没有这条提示，
// 用户只能靠手动切页签或刷新才看到新数据。
func TestTerminalSessionEventAnnouncesDataChanged(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Data changed")
	calls := captureDataChanged(t)

	service.EmitSessionEvent(sid, "completed", true)

	if len(*calls) != 1 {
		t.Fatalf("a finished turn must announce changed data once, got %d", len(*calls))
	}
	hint := (*calls)[0]
	assert.Equal(t, ws.DataScopeProject, hint.scope)
	assert.Equal(t, store.NormalizeProjectPath("/project"), hint.projectPath)
	assert.Equal(t, sid, hint.sessionID)
}

// TestWSOnlyCompletionAnnouncesDataChanged 确认交互式回合结束也会发提示。
//
// 这是最常见的那条路：聊天跑完时推送由 EmitSessionPushNotification 负责，
// 终态广播走 EmitSessionEventWSOnly。如果只在"负责推送"的那一路发提示，
// 用户日常的每一轮对话都不会触发刷新。
func TestWSOnlyCompletionAnnouncesDataChanged(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "WS only")
	calls := captureDataChanged(t)

	service.EmitSessionEventWSOnly(sid, "completed", false)

	if len(*calls) != 1 {
		t.Fatalf("the interactive completion path must announce changed data once, got %d", len(*calls))
	}
}

// TestNonTerminalSessionEventDoesNotAnnounceDataChanged 确认"还在跑"不算结束。
//
// 每个 delta 都触发一次重取会把页面刷成幻灯片，而且多半什么也没变。
func TestNonTerminalSessionEventDoesNotAnnounceDataChanged(t *testing.T) {
	setupDB(t)
	sid := helperCreateSession(t, "/project", "claude", "Still running")
	calls := captureDataChanged(t)

	service.EmitSessionEvent(sid, "running", false)
	service.EmitSessionEvent(sid, ws.StatusCardPending, false, "card-req-1", "删除任务", "任务「每日备份」")

	if len(*calls) != 0 {
		t.Fatalf("a running turn must not ask pages to refetch, got %d calls", len(*calls))
	}
}
