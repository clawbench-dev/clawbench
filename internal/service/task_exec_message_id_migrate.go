package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"clawbench/internal/store"
)

// MigrateTaskExecutionMessageIDs pins legacy executions to the reply they
// produced, so the execution history can stop guessing.
//
// task_executions.message_id used to be written only for in-chat runs, and the
// history query filled the gap by joining "the session's newest assistant
// message". That guess is wrong whenever the session holds more than one reply
// (several runs in one conversation, a retry, or a message the user typed into
// the run's own ⏰ session), and it can resolve to an EMPTY row — which is what
// rendered "no text output" on a run that had answered. The guess is gone
// (every run pins its own reply now), so rows written before that must be
// resolved here or they show nothing.
//
// Only the unambiguous case is converted: the session holds exactly one
// assistant message AND exactly one execution, and that message has content. A
// session with several replies cannot be resolved without guessing, and a wrong
// pin is worse than an empty one — it would show another message's answer as
// this run's.
//
// Idempotent and ledger-gated: every converted row leaves the candidate set.
func MigrateTaskExecutionMessageIDs() bool {
	started := time.Now()
	rows, err := store.ReadDB().QueryContext(context.Background(), `
		SELECT te.id, h.id, h.content
		  FROM task_executions te
		  JOIN chat_history h
		    ON h.session_id = te.session_id
		   AND h.role = 'assistant'
		   -- COALESCE, not "streaming = 0": a row written before the column
		   -- existed carries NULL, and counting only the literal 0s would let a
		   -- session with one NULL reply look like it has a single reply.
		   AND COALESCE(h.streaming, 0) = 0
		 WHERE te.message_id = 0
		   AND te.session_id != ''
		   AND (SELECT COUNT(*) FROM chat_history h2
		         WHERE h2.session_id = te.session_id
		           AND h2.role = 'assistant'
		           AND COALESCE(h2.streaming, 0) = 0) = 1
		   AND (SELECT COUNT(*) FROM task_executions t2
		         WHERE t2.session_id = te.session_id) = 1
	`)
	if err != nil {
		slog.Error("task execution message id migration: query failed", "err", err)
		return false
	}
	defer func() { _ = rows.Close() }()

	type candidate struct {
		execID    int64
		messageID int64
		content   string
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.execID, &c.messageID, &c.content); err != nil {
			slog.Error("task execution message id migration: scan failed", "err", err)
			return false
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		slog.Error("task execution message id migration: iterate failed", "err", err)
		return false
	}

	converted := 0
	for _, c := range candidates {
		// An empty reply is not a reply: pinning it would recreate the very
		// "no text output" row this migration exists to fix.
		if !messageContentHasBlocks(c.content) {
			continue
		}
		// Re-check message_id = 0 so a run that pinned its own reply between the
		// scan and this write is not overwritten.
		res, uErr := store.WriteExec(
			"UPDATE task_executions SET message_id = ? WHERE id = ? AND message_id = 0",
			c.messageID, c.execID,
		)
		if uErr != nil {
			slog.Error("task execution message id migration: update failed",
				"execution_id", c.execID, "err", uErr)
			return false
		}
		if n, nErr := res.RowsAffected(); nErr == nil && n > 0 {
			converted++
		}
	}
	if len(candidates) > 0 {
		// The candidate query is a per-execution count over chat_history; it is
		// index-backed, but a long-lived in-chat session makes it worth knowing
		// how long startup spent here.
		slog.Info("task execution message id backfill finished",
			"candidates", len(candidates),
			"converted", converted,
			"duration_ms", time.Since(started).Milliseconds())
	}
	return true
}

// messageContentHasBlocks reports whether a stored assistant message carries at
// least one content block. Unparseable content counts as content: it is a reply
// the user can see, and leaving the row unpinned would hide it.
func messageContentHasBlocks(content string) bool {
	var stored struct {
		Blocks []json.RawMessage `json:"blocks"`
	}
	if err := json.Unmarshal([]byte(content), &stored); err != nil {
		return content != ""
	}
	return len(stored.Blocks) > 0
}
