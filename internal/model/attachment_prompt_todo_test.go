package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// 待办的 locator 要渲染成 (todo: 12)，与任务/邮件同一组括号。
func TestApplyAttachmentPrefixes_QuoteRendersTodoID(t *testing.T) {
	entries := []FileEntry{{
		Path: "把构建脚本的旧产物清掉", Kind: "quote", ID: "q1", Language: "todo",
		Text: "", SourceKind: "selection",
		Locators: map[string]string{"todo": "12"},
	}}
	parts := ClassifyAttachments(entries, nil)
	assert.Len(t, parts.Quotes, 1)
	assert.Equal(t, "12", parts.Quotes[0].Locators["todo"])
	got := ApplyAttachmentPrefixes("帮我看看这条待办", nil, nil, parts)
	assert.Contains(t, got, "(todo: 12)")
}
