package appclient

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestScriptIsGeneratedFromSDK 保证平台发出的脚本就是 npm 包那份的生成副本。
//
// 两份文件是同一个东西的两个位置：一份给 go:embed，一份给 npm 发布。生成规则
// 只有一条：scripts/sync-app-sdk.sh 在源文件前面加一行生成标记。这里按同一条
// 规则重算一遍并逐字节比较——改了 SDK 却没跑脚本，测试会红并指出怎么修。
func TestScriptIsGeneratedFromSDK(t *testing.T) {
	path := filepath.Join("..", "..", "..", "sdk", "js", "client.js")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read sdk/js/client.js: %v", err)
	}
	// Compare content, not checkout line endings: on Windows both files are
	// written with CRLF, and the generated stamp stays LF.
	lf := func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")) }
	want := append([]byte(sdkGeneratedStamp+"\n"), lf(src)...)
	got := lf(Script())
	if !bytes.Equal(got, want) {
		t.Fatalf("internal/handler/appclient/client.js is stale: run ./scripts/sync-app-sdk.sh")
	}
}

// sdkGeneratedStamp 与 scripts/sync-app-sdk.sh 里写的标记逐字相同。
const sdkGeneratedStamp = "// Code generated from sdk/js/client.js by scripts/sync-app-sdk.sh; DO NOT EDIT."

// Script 是热路径上的资源，必须交出一份 COPY：调用方直接往返回的切片里写，
// 共享内嵌字节会污染这个进程之后所有的响应。
func TestScript_ReturnsACopy(t *testing.T) {
	first := Script()
	if len(first) == 0 {
		t.Fatal("client script is empty")
	}
	if !bytes.Contains(first, []byte("clawbench")) {
		t.Fatal("client script does not look like the app SDK")
	}

	first[0] = 'X'
	if again := Script(); again[0] == 'X' {
		t.Fatal("Script handed out its internal slice")
	}
}
