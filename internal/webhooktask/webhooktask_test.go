package webhooktask

import (
	"strings"
	"testing"
	"time"

	"clawbench/internal/model"
)

// GenerateToken 是公开端点的唯一凭据：必须够长、是十六进制、每次都不同。
func TestGenerateToken_UniqueAndHex(t *testing.T) {
	a, err := GenerateToken()
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	b, err := GenerateToken()
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if len(a) != 64 {
		t.Fatalf("token length = %d, want 64 hex chars (32 bytes)", len(a))
	}
	if a == b {
		t.Fatal("two generated tokens are identical")
	}
	for _, r := range a {
		if !strings.ContainsRune("0123456789abcdef", r) {
			t.Fatalf("token contains non-hex rune %q", r)
		}
	}
}

// 没有 token 的 webhook 任务要拒绝：token 就是它的地址。
func TestValidateTask_RequiresToken(t *testing.T) {
	if err := ValidateTask(&model.ScheduledTask{}); err == nil {
		t.Fatal("empty token must be rejected")
	}
	if err := ValidateTask(&model.ScheduledTask{WebhookToken: "abc"}); err != nil {
		t.Fatalf("non-empty token must pass, got %v", err)
	}
}

// 渲染出来的只读块要带请求元数据，正文按行缩进成引用。
func TestRenderEventContext_RendersMetadataAndBody(t *testing.T) {
	wc := EventContext{
		ContentType: "application/json",
		ReceivedAt:  "2026-12-26 10:00:00",
		Body:        "{\"a\":1}\nsecond line",
	}
	out := RenderEventContext(wc)
	for _, want := range []string{"application/json", "2026-12-26 10:00:00", "> {\"a\":1}", "> second line"} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered context missing %q:\n%s", want, out)
		}
	}
	// 空字段不渲染成孤零零的标签。
	if strings.Contains(RenderEventContext(EventContext{}), "Content-Type") {
		t.Fatal("empty Content-Type must not render a line")
	}
}

// 提示词占位符要替换；不认识的占位符原样留着。
func TestApplyTemplateVars(t *testing.T) {
	wc := EventContext{ContentType: "text/plain", ReceivedAt: "t0", Body: "hello"}
	got := ApplyTemplateVars("{{webhookBody}} / {{webhookContentType}} / {{webhookReceivedAt}} / {{other}}", wc)
	if got != "hello / text/plain / t0 / {{other}}" {
		t.Fatalf("got %q", got)
	}
}

// 超大请求体在进入提示词之前就被截断。
func TestNewBodyContext_TruncatesBody(t *testing.T) {
	huge := strings.Repeat("x", BodyMaxRunes+500)
	wc := NewBodyContext("text/plain", []byte(huge), time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC))
	if n := len([]rune(wc.Body)); n > BodyMaxRunes+80 {
		t.Fatalf("body rune length = %d, want capped near %d", n, BodyMaxRunes)
	}
	if !strings.Contains(wc.Body, "…") {
		t.Fatal("truncated body must carry a marker")
	}
}
