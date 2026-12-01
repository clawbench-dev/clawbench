// Package appclient 保存应用页面用的客户端脚本。
//
// 脚本的**源头**在 `sdk/js/client.js`（npm 包 `clawbench-app-sdk` 的浏览器入口）。
// 平台要把它发出去，而 `go:embed` 不能引用包目录之外的文件，所以这里放一份副本；
// `client_test.go` 会逐字节比对两份，谁改了没同步都会让测试失败。
package appclient

import (
	_ "embed"
)

//go:embed client.js
var script []byte

//go:embed voice.js
var voiceScript []byte

// Script 返回客户端脚本的内容。
//
// 返回副本而不是内部切片：调用方若就地修改，会污染后续所有响应。
func Script() []byte {
	out := make([]byte, len(script))
	copy(out, script)
	return out
}

// VoiceScript 返回应用页面用的语音桥脚本。
func VoiceScript() []byte {
	out := make([]byte, len(voiceScript))
	copy(out, voiceScript)
	return out
}
