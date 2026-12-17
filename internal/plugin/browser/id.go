package browser

import (
	"crypto/rand"
	"encoding/hex"
)

// newID 生成一条命令的 id。
//
// 随机而不是自增：超时之后客户端可能还会把结果交回来，那个 id 必须再也
// 对不上任何等待中的条目（自增 id 在重启后会撞上）。16 字节随机数足够。
func newID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// 熵源坏掉时宁可返回一个固定前缀的短 id 也不要 panic：最坏情况是
		// 两条命令撞 id，表现是其中一条的结果丢失（会超时），不是安全问题。
		return "browser-0"
	}
	return hex.EncodeToString(b)
}
