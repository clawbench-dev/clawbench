// Package policylist 清理智能体能力清单里「指向已经不存在的东西」的条目。
//
// 三份清单（MCP 服务、技能、知识库）结构完全一样：两份名单，显式勾上的和
// 显式取消的。它们都只做了去重 / 规范化，没有任何一步检查「这个名字现在还
// 存不存在」，所以删掉一个服务 / 技能 / 知识库之后，名单里那一项会永久留着。
//
// 这件事平时看不出来：判定是按候选列表逐条查名单的，查不到的项永远不会被问
// 到，所以没有任何错误表现——纯垃圾数据。唯一的真实后果是**同名复活**：删
// 掉服务 A，名单里留着 "A"，以后新建一个也叫 "A" 的服务，所有当初取消过 A
// 的智能体直接变成「取消新 A」。
//
// 清理的判据是**存在**而不是**可选**，两者不一样：技能有一类「该智能体原生」
// 的技能不在候选列表里（它自己会读、平台不注入），但它是存在的——按候选列表
// 判会把这类名字当垃圾清掉。
package policylist

// Prune 去掉 names 里 exists 判定为不存在的条目，保持原有顺序。
//
// 顺序很重要：先判存在、再规范化。反过来（先规范化再查集合）会因为规范化
// 改写了名字而查不到。
func Prune(names []string, exists func(string) bool) []string {
	if len(names) == 0 {
		return names
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if exists(n) {
			out = append(out, n)
		}
	}
	return out
}

// PruneIDs 是 Prune 的整数版（知识库清单存的是编号）。
func PruneIDs(ids []int64, exists func(int64) bool) []int64 {
	if len(ids) == 0 {
		return ids
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if exists(id) {
			out = append(out, id)
		}
	}
	return out
}
