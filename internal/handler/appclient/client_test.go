package appclient

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestScriptMatchesSDK 保证平台发出的脚本和 npm 包里的那份逐字节相同。
//
// 两份文件是同一个东西的两个位置：一份给 go:embed，一份给 npm 发布。只改一边
// 的话，外部项目拿到的行为和平台内置的行为会悄悄分叉——这类漂移在运行时几乎
// 看不出来（协议字段名一致时仍能工作），所以必须在这里钉死。
func TestScriptMatchesSDK(t *testing.T) {
	path := filepath.Join("..", "..", "..", "sdk", "js", "client.js")
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read sdk/js/client.js: %v", err)
	}
	got := Script()
	if !bytes.Equal(got, want) {
		t.Fatalf("internal/handler/appclient/client.js drifted from sdk/js/client.js: copy the SDK file over (cp sdk/js/client.js internal/handler/appclient/client.js)")
	}
}
