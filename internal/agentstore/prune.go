package agentstore

import (
	"encoding/json"
	"fmt"
	"log/slog"

	"clawbench/internal/model"
	"clawbench/internal/policylist"
	"clawbench/internal/store"
)

// 名单清理：删掉一个 MCP 服务 / 技能 / 知识库之后，把它从所有智能体的清单里
// 摘掉。
//
// 为什么必须做：清单只做了去重与规范化，没有任何一步检查「这个名字现在还
// 存不存在」。删掉之后那一项会永久留着，平时看不出来（判定是按候选列表逐条
// 查名单，查不到的项永远不会被问到），但**同名复活**会咬人：删掉服务 A、名
// 单里留着 "A"，以后新建一个也叫 "A" 的服务，所有当初取消过 A 的智能体直接
// 变成「取消新 A」。
//
// 这里的 exists 由调用方给：agentstore 不能 import kb / skill（会成环，且
// 依赖方向不对），所以谁删的谁把「现在还剩什么」告诉它。

// PruneKBCollections 从所有智能体的知识库清单里去掉已不存在的库编号。
//
// 返回被改动的智能体数量。调用方在删库之后调它（HTTP 删除分支、删项目连带
// 删库两处）。
func PruneKBCollections(exists func(int64) bool) (int, error) {
	return pruneAgentPolicies("kb_collections", func(agent *model.Agent) (bool, error) {
		policy := agent.KBCollections
		picked := policylist.PruneIDs(policy.Picked, exists)
		unpicked := policylist.PruneIDs(policy.Unpicked, exists)
		if len(picked) == len(policy.Picked) && len(unpicked) == len(policy.Unpicked) {
			return false, nil
		}
		next := model.KBCollectionPolicy{Picked: picked, Unpicked: unpicked}.Normalized()
		encoded, err := json.Marshal(next)
		if err != nil {
			return false, fmt.Errorf("marshal kb_collections: %w", err)
		}
		agent.KBCollections = next
		// 只写这一列：别的清单字段归别的清理函数管，连带写回会把并发 PATCH
		// 刚改的值盖成旧快照。
		if err := writePolicyColumn(agent.ID, "kb_collections", string(encoded)); err != nil {
			return false, err
		}
		publishKBCollections(agent.ID, next)
		return true, nil
	})
}

// PruneMCPServers 从所有智能体的 MCP 清单里去掉已不存在的服务名。
func PruneMCPServers(exists func(string) bool) (int, error) {
	return pruneAgentPolicies("mcp_servers", func(agent *model.Agent) (bool, error) {
		policy := agent.MCPServers
		picked := policylist.Prune(policy.Picked, exists)
		unpicked := policylist.Prune(policy.Unpicked, exists)
		if len(picked) == len(policy.Picked) && len(unpicked) == len(policy.Unpicked) {
			return false, nil
		}
		next := model.MCPServerPolicy{Picked: picked, Unpicked: unpicked}.Normalized()
		encoded, err := json.Marshal(next)
		if err != nil {
			return false, fmt.Errorf("marshal mcp_servers: %w", err)
		}
		agent.MCPServers = next
		if err := writePolicyColumn(agent.ID, "mcp_servers", string(encoded)); err != nil {
			return false, err
		}
		publishMCPServers(agent.ID, next)
		return true, nil
	})
}

// PruneSkillNames 从所有智能体的技能清单里去掉已不存在的技能名。
func PruneSkillNames(exists func(string) bool) (int, error) {
	return pruneAgentPolicies("skill_checklist", func(agent *model.Agent) (bool, error) {
		allow := policylist.Prune(agent.SkillAllow, exists)
		unpicked := policylist.Prune(agent.SkillUnpicked, exists)
		if len(allow) == len(agent.SkillAllow) && len(unpicked) == len(agent.SkillUnpicked) {
			return false, nil
		}
		nextAllow := model.NormalizeSkillNames(allow)
		nextUnpicked := model.NormalizeSkillNames(unpicked)
		encodedAllow, err := json.Marshal(nextAllow)
		if err != nil {
			return false, fmt.Errorf("marshal skill_allow: %w", err)
		}
		encodedUnpicked, err := json.Marshal(nextUnpicked)
		if err != nil {
			return false, fmt.Errorf("marshal skill_unpicked: %w", err)
		}
		agent.SkillAllow = nextAllow
		agent.SkillUnpicked = nextUnpicked
		if _, err := store.WriteExec(
			"UPDATE agents SET skill_allow = ?, skill_unpicked = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
			string(encodedAllow), string(encodedUnpicked), agent.ID,
		); err != nil {
			return false, err
		}
		publishSkillNames(agent.ID, nextAllow, nextUnpicked)
		return true, nil
	})
}

// pruneAgentPolicies 是三个清理函数的公共骨架：读全部智能体 → 逐条试删。
//
// 内存的同步交给各自的 try 里的 publish*（**只写本次清的那一份**）：model.Agents
// 是读者真正看的那份（权限判断读的就是它），只改数据库要等到下次重启 / 重载
// 才生效——在那之前「已经删掉的库还在清单里」。
//
// 为什么不在这个骨架里统一 publish：那样得把整份快照（四份清单）一起写回，
// 而清理是「读全表 → 逐条写」的长流程。这期间任何并发 PATCH（DB 与内存都写
// 了新值）都会被这份旧快照盖掉。只写本次那一列，丢的顶多是那一列的并发改动，
// 而那一列正是我们正在清理的那一份。
func pruneAgentPolicies(column string, try func(agent *model.Agent) (bool, error)) (int, error) {
	agents, err := LoadAgentsFromDB()
	if err != nil {
		return 0, fmt.Errorf("prune %s: %w", column, err)
	}
	changed := 0
	for _, agent := range agents {
		dirty, err := try(agent)
		if err != nil {
			return changed, fmt.Errorf("prune %s for agent %s: %w", column, agent.ID, err)
		}
		if dirty {
			changed++
		}
	}
	if changed > 0 {
		slog.Info("agentstore: pruned stale entries from agent checklists", "column", column, "agents", changed)
	}
	return changed, nil
}

// publishKBCollections 把清理后的知识库清单同步进内存里那一份。
func publishKBCollections(agentID string, next model.KBCollectionPolicy) {
	model.UpdateAgent(agentID, func(a *model.Agent) {
		a.KBCollections = model.KBCollectionPolicy{
			Picked:   append([]int64(nil), next.Picked...),
			Unpicked: append([]int64(nil), next.Unpicked...),
		}
	})
}

// publishMCPServers 把清理后的 MCP 清单同步进内存里那一份。
func publishMCPServers(agentID string, next model.MCPServerPolicy) {
	model.UpdateAgent(agentID, func(a *model.Agent) {
		a.MCPServers = model.MCPServerPolicy{
			Picked:   append([]string(nil), next.Picked...),
			Unpicked: append([]string(nil), next.Unpicked...),
		}
	})
}

// publishSkillNames 把清理后的技能清单同步进内存里那一份。
func publishSkillNames(agentID string, allow, unpicked []string) {
	model.UpdateAgent(agentID, func(a *model.Agent) {
		a.SkillAllow = append([]string(nil), allow...)
		a.SkillUnpicked = append([]string(nil), unpicked...)
	})
}

// writePolicyColumn 写一列 JSON 清单。列名来自本文件内的固定字符串，不是外
// 部输入，所以不需要参数化列名之外的处理。
func writePolicyColumn(agentID, column, value string) error {
	if _, err := store.WriteExec(
		"UPDATE agents SET "+column+" = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		value, agentID,
	); err != nil {
		return err
	}
	return nil
}
