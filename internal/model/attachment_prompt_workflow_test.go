package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// 工作流的 locator 要渲染成 (workflow: wf-9)，与任务/待办同一组括号。
func TestApplyAttachmentPrefixes_QuoteRendersWorkflowID(t *testing.T) {
	entries := []FileEntry{{
		Path: "发布流程", Kind: "quote", ID: "q1", Language: "workflow",
		Text: "", SourceKind: "selection",
		Locators: map[string]string{"workflow": "wf-9"},
	}}
	parts := ClassifyAttachments(entries, nil)
	assert.Len(t, parts.Quotes, 1)
	assert.Equal(t, "wf-9", parts.Quotes[0].Locators["workflow"])
	got := ApplyAttachmentPrefixes("看看这个流程", nil, nil, parts)
	assert.Contains(t, got, "(workflow: wf-9)")
}
