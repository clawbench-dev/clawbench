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

// VoiceScript is served to a sandboxed page on a hot path, so it must hand out a
// COPY: the caller writes straight into the returned slice, and sharing the
// embedded bytes would corrupt every later response in the process.
func TestVoiceScript_ReturnsACopy(t *testing.T) {
	first := VoiceScript()
	if len(first) == 0 {
		t.Fatal("voice script is empty")
	}
	if !bytes.Contains(first, []byte("__clawbenchVoice")) {
		t.Fatal("voice script does not define the bridge the page looks for")
	}

	first[0] = 'X'
	if again := VoiceScript(); again[0] == 'X' {
		t.Fatal("VoiceScript handed out its internal slice")
	}

	// Same contract for the client script.
	client := Script()
	client[0] = 'X'
	if again := Script(); again[0] == 'X' {
		t.Fatal("Script handed out its internal slice")
	}
}
