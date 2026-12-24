package summarize

import (
	"encoding/json"
)

// 引擎私有块（cb-schedule 围栏 + 一个 JSON 对象）的测试构造器。
func cbBlock(payload string) string { return "\n```cb-schedule\n" + payload + "\n```\n" }

func q(s string) string { b, _ := json.Marshal(s); return string(b) }

func gmLiteral(targets []string, private bool, text string) string {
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
	if text != "" {
		data += `,"text":` + q(text)
	}
	return cbBlock(`{"schedule":"group-mention","data":{` + data + `}}`)
}

func gm(text string, targets ...string) string     { return gmLiteral(targets, false, text) }
func gmPriv(text string, targets ...string) string { return gmLiteral(targets, true, text) }

var gGoal = cbBlock(`{"schedule":"goal-satisfied"}`)
