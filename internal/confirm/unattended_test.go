package confirm

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSessionUnattendedLookup(t *testing.T) {
	orig := sessionUnattended
	t.Cleanup(func() { sessionUnattended = orig })

	// nil 不覆盖已有查询。
	SetSessionUnattendedLookup(nil)
	assert.False(t, SessionUnattended("s1"))

	SetSessionUnattendedLookup(func(id string) bool { return id == "unattended-1" })
	assert.True(t, SessionUnattended("unattended-1"))
	assert.False(t, SessionUnattended("other"))
	// 空会话 ID 一律不算无人值守，且不去问注入的查询。
	assert.False(t, SessionUnattended(""))
}

func TestTodoTitleLookupInDescribe(t *testing.T) {
	orig := todoTitleLookup
	t.Cleanup(func() { todoTitleLookup = orig })

	SetTodoTitleLookup(func(id int64) (string, error) {
		if id == 7 {
			return "买牛奶", nil
		}
		return "", assert.AnError
	})
	assert.Equal(t, "待办「买牛奶」", Describe(Rule{}, jsonReq(http.MethodPatch, "/api/todos/7", "")))
	assert.Equal(t, "待办 #8", Describe(Rule{}, jsonReq(http.MethodPatch, "/api/todos/8", "")))
	// 路径最后一段不是数字 id 时不拼描述。
	assert.Equal(t, "", Describe(Rule{}, jsonReq(http.MethodPatch, "/api/todos/abc", "")))
	assert.Equal(t, "待办 #abc", describeTodo(0, "abc"))
	// 路径缺 id 时不拼描述。
	assert.Equal(t, "", Describe(Rule{}, jsonReq(http.MethodPatch, "/api/todos/", "")))

	// 查不到标题（nil 查询）时退回 id。
	todoTitleLookup = nil
	assert.Equal(t, "待办 #7", describeTodo(7, "7"))
}

func TestDeviceLookupInConnectionScan(t *testing.T) {
	orig := deviceLookup
	t.Cleanup(func() { deviceLookup = orig })

	SetDeviceLookup(func(id string) (string, bool) { return "书房桥接器", id == "dev-1" })
	desc := describeConnectionScan(jsonReq(http.MethodPost, "/api/connections/scan", `{"device_id":"dev-1","cidr":"10.0.0.0/24"}`))
	assert.Contains(t, desc, "桥接器「书房桥接器」")
	assert.Contains(t, desc, "10.0.0.0/24")

	// 查不到名字时退回设备 ID。
	desc = describeConnectionScan(jsonReq(http.MethodPost, "/api/connections/scan", `{"device_id":"dev-2"}`))
	assert.Contains(t, desc, "桥接器「dev-2」")
	assert.Contains(t, desc, "它所有网卡所在网段")

	// 读体失败返回空串。
	assert.Equal(t, "", describeConnectionScan(bodyErrorReq(http.MethodPost, "/api/connections/scan")))
	assert.Equal(t, "dev-3", deviceNameLabel("dev-3"))
}
