package confirm

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

// 删除记忆的确认卡要写清删的是哪条（「记忆「主题」（id）」），查不到时退回 id。
func TestMemorySubjectLookupInDescribe(t *testing.T) {
	orig := memorySubjectLookup
	t.Cleanup(func() { memorySubjectLookup = orig })

	SetMemorySubjectLookup(func(id string) (string, bool) {
		if id == "mem-1" {
			return "产物目录", true
		}
		return "", false
	})
	rule, ok := Match(http.MethodDelete, "/api/self-improve/memory/mem-1")
	assert.True(t, ok)
	assert.Equal(t, "记忆「产物目录」（mem-1）",
		Describe(rule, jsonReq(http.MethodDelete, "/api/self-improve/memory/mem-1", "")))

	// 查不到标题时退回 id，绝不挡住弹窗。
	assert.Equal(t, "记忆 mem-2",
		Describe(rule, jsonReq(http.MethodDelete, "/api/self-improve/memory/mem-2", "")))

	// 没有注入查询时同样退回 id。
	memorySubjectLookup = nil
	assert.Equal(t, "记忆 mem-1",
		describeMemoryWrite(jsonReq(http.MethodDelete, "/api/self-improve/memory/mem-1", "")))
}
