package app

import (
	"bufio"
	"bytes"
	"io"
)

// scanSSE 逐帧读取 Server-Sent Events 的 event/data 字段。
//
// 与平台侧的解析器同一条规则：按行切、空行分帧、注释行（心跳）跳过。
// 不假设网络 chunk 与帧边界对齐——中文长答案里这两者经常对不齐。
func scanSSE(r io.Reader, fn func(event string, data []byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)

	var event, data string
	flush := func() error {
		if event == "" && data == "" {
			return nil
		}
		ev, payload := event, []byte(data)
		event, data = "", ""
		return fn(ev, payload)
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
		if bytes.HasPrefix(line, []byte("event:")) {
			event = string(bytes.TrimSpace(line[len("event:"):]))
		} else if bytes.HasPrefix(line, []byte("data:")) {
			chunk := string(bytes.TrimSpace(line[len("data:"):]))
			if data != "" {
				data += "\n"
			}
			data += chunk
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return flush()
}
