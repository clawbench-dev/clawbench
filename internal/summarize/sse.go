package summarize

import (
	"bufio"
	"bytes"
	"io"
	"strings"
)

// scanSSE 逐帧读取 Server-Sent Events 的 data 字段。
//
// 只关心 data：event 名对这两个协议没有额外信息（OpenAI 根本没有 event 行，
// Anthropic 的 event 名与 data 里的 type 重复），id/retry 用不上，注释行
// （心跳）直接跳过。
//
// 一个 data 帧可以跨多个 `data:` 行，按 SSE 规范用换行拼接。读取器按行切，
// 不假设网络 chunk 与帧边界有任何关系——中文长答案里这两者经常对不齐。
func scanSSE(r io.Reader, fn func(data []byte) error) error {
	sc := bufio.NewScanner(r)
	// 单帧可能带很长的 JSON（工具参数、base64），默认 64KB 不够。
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)

	var data []byte
	flush := func() error {
		if len(data) == 0 {
			return nil
		}
		payload := append([]byte(nil), data...)
		data = data[:0]
		return fn(payload)
	}

	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			if err := flush(); err != nil {
				return err
			}
			continue
		}
		if line[0] == ':' {
			continue
		}
		if bytes.HasPrefix(line, []byte("data:")) {
			payload := bytes.TrimSpace(line[len("data:"):])
			if len(data) > 0 {
				data = append(data, '\n')
			}
			data = append(data, payload...)
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return flush()
}

// isEventStream 判断上游是否真的按 SSE 返回。
//
// 有些 OpenAI 兼容网关会忽略 `stream:true`，回一整个 JSON。那是合法的响应，
// 不是错误：调用方按普通响应解析，把整段当成一个增量发出去。
func isEventStream(contentType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "text/event-stream")
}
