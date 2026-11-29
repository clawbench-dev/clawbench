package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// newTestRun 造一个处于指定状态的运行记录（不启动进程）。
func newTestRun(backend, state string) *agentQRLoginRun {
	return &agentQRLoginRun{
		backend:  backend,
		state:    state,
		finished: make(chan struct{}),
	}
}

// TestAgentQRLoginRun_AppendOutputKeepsTail 确认输出只保留尾部：
// 报错时有用的是最后一行，不是启动横幅。
func TestAgentQRLoginRun_AppendOutputKeepsTail(t *testing.T) {
	r := newTestRun("doubao", AgentQRLoginWaiting)
	r.appendOutput(strings.Repeat("a", qrLoginOutputCap))
	r.appendOutput("last line")

	if len(r.output) > qrLoginOutputCap+len("last line\n") {
		t.Fatalf("output not capped: %d bytes", len(r.output))
	}
	if !strings.Contains(r.output, "last line") {
		t.Fatal("the tail must be kept")
	}
}

// TestAgentQRLoginRun_SetImageOnlyWhileActive 确认进入终态后不再接受新图片：
// 图片是"待扫描的凭据"，登录结束后不该继续跟着每次轮询返回。
func TestAgentQRLoginRun_SetImageOnlyWhileActive(t *testing.T) {
	r := newTestRun("doubao", AgentQRLoginWaiting)
	r.setImage("data:image/png;base64,AAA")
	if r.image == "" || r.state != AgentQRLoginWaiting {
		t.Fatalf("image should be accepted while waiting: %q %q", r.image, r.state)
	}

	done := newTestRun("doubao", AgentQRLoginSuccess)
	done.setImage("data:image/png;base64,BBB")
	if done.image != "" {
		t.Fatal("a finished run must not accept an image")
	}
}

// TestAgentQRLoginRun_FinishClearsImageOnTerminal 确认取消/过期时清掉图片。
func TestAgentQRLoginRun_FinishClearsImageOnTerminal(t *testing.T) {
	r := newTestRun("doubao", AgentQRLoginWaiting)
	r.image = "data:image/png;base64,AAA"

	assert.True(t, r.finish(AgentQRLoginCancelled, "user closed the dialog"))
	assert.Empty(t, r.image)

	// 第一个终态胜出：后续的 finish 不能把 cancelled 改成 failed。
	assert.False(t, r.finish(AgentQRLoginFailed, "late failure"))
	assert.Equal(t, AgentQRLoginCancelled, r.state)
}

// TestAgentQRLoginRun_HandleLineFallsBackToOutput 确认读不到二维码文件时
// 那行内容仍然进输出，而不是被静默吞掉。
func TestAgentQRLoginRun_HandleLineFallsBackToOutput(t *testing.T) {
	r := newTestRun("doubao", AgentQRLoginStarting)
	r.handleLine("QR_IMAGE=/definitely/not/here.png")
	assert.Contains(t, r.output, "QR_IMAGE=/definitely/not/here.png")

	r.handleLine("")
	assert.Equal(t, 1, strings.Count(r.output, "\n"), "blank lines must be ignored")
}

// TestReadQRImage_Errors 确认空文件与不存在的文件都报错。
func TestReadQRImage_Errors(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.png")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readQRImage(empty); err == nil {
		t.Fatal("an empty file is not a QR image")
	}
	if _, err := readQRImage(filepath.Join(dir, "missing.png")); err == nil {
		t.Fatal("a missing file must fail")
	}
}

// TestCancelAndShutdownQRLogins 确认取消与关停只作用于活跃的运行。
func TestCancelAndShutdownQRLogins(t *testing.T) {
	qrLoginMu.Lock()
	prev := qrLoginRuns
	qrLoginRuns = map[string]*agentQRLoginRun{}
	qrLoginMu.Unlock()
	t.Cleanup(func() {
		qrLoginMu.Lock()
		qrLoginRuns = prev
		qrLoginMu.Unlock()
	})

	// 没有记录：取消返回 false。
	assert.False(t, CancelAgentQRLogin("doubao"))

	// 终态记录也不算"可取消"。
	qrLoginMu.Lock()
	qrLoginRuns["doubao"] = newTestRun("doubao", AgentQRLoginSuccess)
	qrLoginMu.Unlock()
	assert.False(t, CancelAgentQRLogin("doubao"))

	// 关停把活跃的置为取消（没有进程可杀，terminate 直接返回）。
	active := newTestRun("kimi", AgentQRLoginWaiting)
	qrLoginMu.Lock()
	qrLoginRuns["kimi"] = active
	qrLoginMu.Unlock()

	ShutdownAgentQRLogins()
	assert.Equal(t, AgentQRLoginCancelled, active.state)
}
