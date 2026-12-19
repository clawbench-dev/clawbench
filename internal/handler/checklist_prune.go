package handler

import (
	"log/slog"
	"sync"
	"time"

	"clawbench/internal/agentstore"
	"clawbench/internal/kb"
	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// 名单兜底清理：打开智能体列表时，把「指向已经不存在的东西」的条目从三类
// 清单里摘掉。
//
// 删除时的清理（agentstore.PruneKBCollections / PruneMCPServers /
// PruneSkillNames）覆盖了走接口的删除路径，但总有漏的入口：直接改
// config.yaml 删掉一个 MCP 服务、手动删一个技能目录、从另一个进程里删库。
// 这一层兜住那些。
//
// 为什么重要：不清理的后果是「同名复活」——删掉服务 A、名单里留着 "A"，
// 以后新建一个也叫 "A" 的服务，所有当初取消过 A 的智能体直接变成「取消新
// A」。
//
// 节流而不是只做一次：清理是幂等的，但「只做一次」意味着进程起来之后用户手工
// 删掉一个技能目录，之后打开设置页不会清，得重启。GET /api/agents 是热路径
// （每次打开设置页都调），所以两次清理之间至少隔 pruneInterval。

// pruneInterval 是两次兜底清理之间的最小间隔。
const pruneInterval = 5 * time.Minute

var (
	pruneMu       sync.Mutex
	pruneLastRun  time.Time
	pruneInFlight bool
)

// pruneStaleChecklists 在距上次清理超过 pruneInterval 时跑一轮。
//
// 失败不报错：清理是 best-effort，一次磁盘 / 库问题不该让智能体列表打不开。
func pruneStaleChecklists() {
	pruneMu.Lock()
	if pruneInFlight || time.Since(pruneLastRun) < pruneInterval {
		pruneMu.Unlock()
		return
	}
	pruneInFlight = true
	pruneMu.Unlock()

	// 在锁外跑：清理要读全表 + 逐条写，持锁会挡住并发的 GET。
	defer func() {
		pruneMu.Lock()
		pruneLastRun = time.Now()
		pruneInFlight = false
		pruneMu.Unlock()
	}()

	pruneAllChecklists()
}

// pruneAllChecklists 依次清三类清单。
//
// 顺序无关。每一项都单独兜住自己的错误：一类清理失败不该让另外两类跳过。
func pruneAllChecklists() {
	if _, err := agentstore.PruneKBCollections(kb.CollectionExists); err != nil {
		slog.Warn("prune: knowledge-base checklists", "err", err)
	}
	if _, err := agentstore.PruneMCPServers(model.MCPServerExists); err != nil {
		slog.Warn("prune: MCP checklists", "err", err)
	}
	// 技能的存在判据要扫描结果（全局 + 各项目），并且要求注册表已经扫过。
	// 判据拿不到就跳过这一轮，绝不拿空集合去清。
	if exists := skillExistsInAnySource(); exists != nil {
		if _, err := agentstore.PruneSkillNames(exists); err != nil {
			slog.Warn("prune: skill checklists", "err", err)
		}
	}
}

// skillExistsInAnySource 报告一个技能名现在还在不在任何来源里。
//
// 判据是「存在」不是「能被这个智能体勾上」：该智能体原生的技能不在候选里但
// 确实存在。项目技能也要算进去（它们在别处存着，不在全局表里）。
//
// 返回 nil 表示现在没法判断（注册表还没扫过）——调用方据此跳过清理，绝不拿
// 一个空集合把所有智能体的技能清单清空。
func skillExistsInAnySource() func(string) bool {
	return skill.Global().SkillNameExists()
}
