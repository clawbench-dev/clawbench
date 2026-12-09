package confirm

import (
	"crypto/rand"
	"encoding/hex"
)

// newID 生成确认请求 id。用随机数而不是自增：id 会被前端展示与回传，
// 不可预测能避免别人拿到一个相邻 id 去乱点。
func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// 系统熵源不可用是根本性故障，系统里别处也是同样处理。
		panic("confirm: 生成 id 失败: " + err.Error())
	}
	return hex.EncodeToString(b)
}
