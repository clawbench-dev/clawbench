package apphost

import (
	"testing"
	"time"
)

func TestTokens_RoundTrip(t *testing.T) {
	tk, err := NewTokens()
	if err != nil {
		t.Fatalf("new tokens: %v", err)
	}
	token := tk.Issue("demo-app", "/tmp/proj")

	appID, project, err := tk.Verify(token)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if appID != "demo-app" {
		t.Fatalf("app id = %q", appID)
	}
	// 项目跟着令牌走：应用回调平台时没有 cookie，项目只能来自签发那一刻。
	if project != "/tmp/proj" {
		t.Fatalf("project = %q", project)
	}
}

func TestTokens_ProjectWithSeparatorsSurvives(t *testing.T) {
	tk, _ := NewTokens()
	// 路径里可能有分隔符与中文；签名载荷用 "|" 分段，所以项目必须先编码。
	const project = "/tmp/a|b/中文 目录"
	token := tk.Issue("demo-app", project)

	_, got, err := tk.Verify(token)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if got != project {
		t.Fatalf("project = %q, want %q", got, project)
	}
}

func TestTokens_EmptyProjectIsAllowed(t *testing.T) {
	// 用户没打开任何项目时也会签发令牌；它只能做不需要项目的事。
	tk, _ := NewTokens()
	appID, project, err := tk.Verify(tk.Issue("demo-app", ""))
	if err != nil || appID != "demo-app" || project != "" {
		t.Fatalf("verify = (%q, %q, %v)", appID, project, err)
	}
}

func TestTokens_TamperedRejected(t *testing.T) {
	tk, _ := NewTokens()
	token := tk.Issue("demo-app", "/tmp/proj")

	// 改应用 id：签名对不上。
	forged := token
	forged = "other-app" + forged[len("demo-app"):]
	if _, _, err := tk.Verify(forged); err == nil {
		t.Fatal("tampered token accepted")
	}

	// 只改签名。签名是十六进制串，硬编码一个替换值有可能恰好等于原值
	// （末两位本来就是 "ff" 的概率 1/256），那样令牌根本没被改动，Verify
	// 正常通过会让测试随机误报失败。把末位按十六进制取反，保证一定不同。
	last := token[len(token)-1]
	replacement := byte('f')
	if last == 'f' {
		replacement = '0'
	}
	forgedSig := token[:len(token)-1] + string(replacement)
	if _, _, err := tk.Verify(forgedSig); err == nil {
		t.Fatal("tampered signature accepted")
	}

	// 完全瞎写。
	for _, bad := range []string{"", "abc", "a.b", ".x", "x."} {
		if _, _, err := tk.Verify(bad); err == nil {
			t.Fatalf("malformed token %q accepted", bad)
		}
	}
}

func TestTokens_ExpiredRejected(t *testing.T) {
	tk, _ := NewTokens()
	token := tk.Issue("demo-app", "/tmp/proj")

	// 把时钟拨到过期之后。
	tk.mu.Lock()
	tk.now = func() time.Time { return time.Now().Add(TokenTTL + time.Minute) }
	tk.mu.Unlock()

	if _, _, err := tk.Verify(token); err == nil {
		t.Fatal("expired token accepted")
	}
}

func TestTokens_RestartInvalidates(t *testing.T) {
	// 签名密钥每次启动都换：新签发器不认识旧令牌。
	tk1, _ := NewTokens()
	token := tk1.Issue("demo-app", "/tmp/proj")

	tk2, _ := NewTokens()
	if _, _, err := tk2.Verify(token); err == nil {
		t.Fatal("token from a previous issuer was accepted")
	}
}
