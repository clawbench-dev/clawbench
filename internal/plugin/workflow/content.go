package workflow

import (
	"encoding/json"

	"clawbench/internal/model"
)

// contentEnvelope 是 chat_history.content 的标准形状：
// {"blocks":[…],"metadata":{…}}。旧数据也有裸数组，解析两种都要认。
type contentEnvelope struct {
	Blocks []model.ContentBlock `json:"blocks"`
}

// parseContentBlocks 解析一条消息的块列表。兼容两种落库形状：
// 对象信封（现在）与裸数组（早期）。解析失败返回 nil, false。
func parseContentBlocks(content string) ([]model.ContentBlock, bool) {
	var env contentEnvelope
	if err := json.Unmarshal([]byte(content), &env); err == nil && env.Blocks != nil {
		return env.Blocks, true
	}
	var blocks []model.ContentBlock
	if err := json.Unmarshal([]byte(content), &blocks); err == nil && blocks != nil {
		return blocks, true
	}
	return nil, false
}

// plainTextFromContent 把一条 chat_history.content 里的文本块拼成纯文本。
//
// 节点产出（{{step:id}} / {{prev}} / 运行详情）只关心正文：工具调用块、
// 思考块都不是「这一步的结论」。解析失败时退回原文——宁可带上一点标记，
// 也不能把整段产出吞掉。
func plainTextFromContent(content string) string {
	blocks, ok := parseContentBlocks(content)
	if !ok {
		return content
	}
	var out []string
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			out = append(out, b.Text)
		}
	}
	if len(out) == 0 {
		return ""
	}
	res := out[0]
	for _, s := range out[1:] {
		res += "\n\n" + s
	}
	return res
}
