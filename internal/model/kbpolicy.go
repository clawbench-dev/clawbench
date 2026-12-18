package model

import "sort"

// KBCollectionPolicy 是一个智能体的知识库勾选清单：它能访问哪些知识库。
//
// 形状与 MCPServerPolicy 完全一样（两份名单：显式勾上 / 显式取消），判断
// 规则也一样（见 CollectionPicked）。区别只在存的是**知识库的编号**而不是
// 名字：知识库可以改名（PATCH /api/kb/collections 支持），存名字改一次名
// 绑定就断了。
//
// 零值（两份名单都空）按默认表读作「全勾」——与 MCP / 技能一致：新建一个
// 知识库不用写任何智能体记录就自动对所有智能体生效。
type KBCollectionPolicy struct {
	// Picked / Unpicked 是用户显式勾上 / 显式取消的知识库编号。
	Picked   []int64 `json:"picked,omitempty"`
	Unpicked []int64 `json:"unpicked,omitempty"`
}

// Normalized returns the policy with duplicates, non-positive ids and ordering
// noise removed. Sorting is load-bearing: the stored value must be stable so a
// round-trip does not look like a change (same reason as NormalizeSkillNames).
func (p KBCollectionPolicy) Normalized() KBCollectionPolicy {
	return KBCollectionPolicy{
		Picked:   normalizeIDs(p.Picked),
		Unpicked: normalizeIDs(p.Unpicked),
	}
}

// normalizeIDs drops non-positive ids and duplicates, and sorts.
func normalizeIDs(in []int64) []int64 {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[int64]bool, len(in))
	out := make([]int64, 0, len(in))
	for _, id := range in {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// CollectionPicked reports whether this agent's checklist has the named
// knowledge base on.
//
// 规则与 ServerPicked 同构：
//  1. 显式勾上 → 勾；
//  2. 显式取消 → 不勾；
//  3. 两边都没写 → 勾（默认表：新建的知识库自动给所有智能体）。
//
// 第 3 条是产品决定（见 docs/plans/2026-12-18-agent-kb-binding-and-list-cleanup-design.md）：
// 新加的东西不用写任何智能体记录就自动生效，不想要的逐个取消。代价是一个
// 当初只被允许看某几个库的智能体也会自动获得以后新建的库——界面上有提示。
func CollectionPicked(policy KBCollectionPolicy, id int64) bool {
	if containsInt64(policy.Picked, id) {
		return true
	}
	if containsInt64(policy.Unpicked, id) {
		return false
	}
	return true
}

func containsInt64(list []int64, id int64) bool {
	for _, v := range list {
		if v == id {
			return true
		}
	}
	return false
}
