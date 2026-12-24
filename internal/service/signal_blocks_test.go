package service

import (
	"encoding/json"
)

// 引擎私有块的测试构造器（cb-schedule 围栏 + 一个 JSON 对象）。键顺序与提示词
// 里的示例逐字节一致：targets, [private], [mode], [text]。见 internal/blockfence。

// cbBlock 渲染一个引擎私有块；前后各带一个换行，使它单独成行（块必须自己
// 占一行，行内文字紧贴围栏就不算块了）。
func cbBlock(payload string) string { return "\n```cb-schedule\n" + payload + "\n```\n" }

func q(s string) string { b, _ := json.Marshal(s); return string(b) }

func gmLiteral(targets []string, private, parallel bool, text string) string {
	ts := "["
	for i, t := range targets {
		if i > 0 {
			ts += ","
		}
		ts += q(t)
	}
	ts += "]"
	data := `"targets":` + ts
	if private {
		data += `,"private":true`
	}
	if parallel {
		data += `,"mode":"parallel"`
	}
	if text != "" {
		data += `,"text":` + q(text)
	}
	return cbBlock(`{"schedule":"group-mention","data":{` + data + `}}`)
}

func gm(text string, targets ...string) string {
	return gmLiteral(targets, false, false, text)
}

func gmPriv(text string, targets ...string) string {
	return gmLiteral(targets, true, false, text)
}

func gmPar(text string, targets ...string) string {
	return gmLiteral(targets, false, true, text)
}

const (
	gEnd  = "\n```cb-schedule\n{\"schedule\":\"group-end\"}\n```\n"
	gGoal = "\n```cb-schedule\n{\"schedule\":\"goal-satisfied\"}\n```\n"
)

// jsonContent 是「一条文本块消息」的真实落库 JSON（正确转义的 JSON 字符串）。
func jsonContent(t interface{ Helper() }, text string) string {
	_ = t
	raw, _ := json.Marshal(map[string]any{"blocks": []map[string]any{{"type": "text", "text": text}}})
	return string(raw)
}
