package db

import (
	"log/slog"

	"clawbench/internal/dbschema"
	"clawbench/internal/store"
)

// migWorkflowRunShellSessions 是「清掉工作流运行会话（主会话）自己的聊天记录」的账本名。
const migWorkflowRunShellSessions = "migWorkflowRunShellSessions"

// MigrateWorkflowRunShellSessions 删掉所有工作流运行会话（session_type =
// workflow / workflow_cron）名下挂着的聊天记录与派生数据。
//
// 主会话现在只是壳：它关联一次运行的所有节点会话，自己一条聊天记录都不写
// （写入口有守卫）。老版本会往主会话写「运行开始 / 第 N 步 / 走哪条边 / 运行完成」
// 这些系统行和用户填的初始输入那一行——初始输入本来就存在 workflow_runs.input，
// 其余是展示用的流水，界面改成从运行详情算，所以这些行全部删掉。
//
// 只删主会话名下的行；节点会话的对话一条不动。派生表（工具明细 / 思考 / 卡片
// 结算 / btw / 推荐 / TTS / 排队消息 / RAG 索引块）按 session_id 挂在主会话上的
// 也一并清掉，否则会留下指向已删消息的孤儿。chat_metadata（用量账本）刻意不删。
//
// 幂等：跑过一次之后主会话名下没有行可删。RAG 的表可能还没建（未开过索引的库），
// 存在才删。
func MigrateWorkflowRunShellSessions() bool {
	runSessions := `(SELECT id FROM chat_sessions WHERE session_type IN ('workflow', 'workflow_cron'))`

	// 按 message_id 挂的：必须在删 chat_history 之前取 id 再删。
	if tableExists("tts_summaries") {
		if _, err := store.WriteExec(
			`DELETE FROM tts_summaries WHERE message_id IN (SELECT id FROM chat_history WHERE session_id IN ` + runSessions + `)`,
		); err != nil {
			slog.Error("workflow run shell: delete tts summaries failed", "err", err)
			return false
		}
	}

	// RAG 索引块：先删 FTS 与向量（它们按 chunk 的 rowid 关联），再删主表。
	if tableExists("rag_chunks") {
		if tableExists("rag_chunks_fts") {
			if _, err := store.WriteExec(
				`DELETE FROM rag_chunks_fts WHERE rowid IN (SELECT id FROM rag_chunks WHERE session_id IN ` + runSessions + `)`,
			); err != nil {
				slog.Error("workflow run shell: delete rag fts failed", "err", err)
				return false
			}
		}
		if tableExists("rag_vec") {
			if _, err := store.WriteExec(
				`DELETE FROM rag_vec WHERE rowid IN (SELECT id FROM rag_chunks WHERE session_id IN ` + runSessions + `)`,
			); err != nil {
				slog.Error("workflow run shell: delete rag vec failed", "err", err)
				return false
			}
		}
		if _, err := store.WriteExec(
			`DELETE FROM rag_chunks WHERE session_id IN ` + runSessions,
		); err != nil {
			slog.Error("workflow run shell: delete rag chunks failed", "err", err)
			return false
		}
	}

	// 其余按 session_id 挂的派生表（存在才删：测试用的精简 schema 未必都有）。
	for _, table := range []string{"chat_tool_calls", "chat_thinking", "card_settlements", dbschema.TableBtwQuestions, dbschema.TableChatRecommendations, dbschema.TableQueuedMessages} {
		if !tableExists(table) {
			continue
		}
		if _, err := store.WriteExec(`DELETE FROM ` + table + ` WHERE session_id IN ` + runSessions); err != nil {
			slog.Error("workflow run shell: delete derived rows failed", "table", table, "err", err)
			return false
		}
	}

	res, err := store.WriteExec(`DELETE FROM chat_history WHERE session_id IN ` + runSessions)
	if err != nil {
		slog.Error("workflow run shell: delete chat history failed", "err", err)
		return false
	}
	if n, nErr := res.RowsAffected(); nErr == nil && n > 0 {
		slog.Info("cleared workflow run sessions' own chat history", "rows", n)
	}
	return true
}

// tableExists 报告主库里有没有这张表（迁移里那些派生表有的库还没建）。
func tableExists(name string) bool {
	var n int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name,
	).Scan(&n); err != nil {
		return false
	}
	return n > 0
}
