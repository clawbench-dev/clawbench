// Package textutil 放各层都可能用到的最小字符串工具。
//
// 它不能依赖任何上层包（model/store/service/handler 都不行）：调用方从
// market、mcpserver 到 service、plugin/live 都有，只依赖标准库才不会有环。
package textutil

// TruncateRunes 把 s 截到最多 n 个字符（rune），超出时追加 suffix。
//
// n <= 0 或 s 本身不超过 n 个字符时原样返回（不追加 suffix）。按 rune 截断
// 而不是按字节，避免把多字节字符切成乱码。
func TruncateRunes(s string, n int, suffix string) string {
	if n <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + suffix
}
