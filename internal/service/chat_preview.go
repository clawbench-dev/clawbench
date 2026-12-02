package service

import (
	"log/slog"
	"time"

	"clawbench/internal/store"
)

// ChatMessagePreview derives the one-line preview shown by the conversation
// index (the left rail / drawer). It is stored on chat_history.preview at write
// time so reading the index never has to parse every assistant reply's JSON.
//
// The preview is the assistant's conclusion, capped at indexSummaryMaxRunes.
// Group sessions apply the same protocol policy as the chat renderer, so a
// private mention never leaks into the index.
func ChatMessagePreview(content string, isGroup bool) string {
	if content == "" {
		return ""
	}
	if blocks, err := parseMessageBlocks(content); err == nil && len(blocks) > 0 {
		return truncateIndexText(assistantConclusionWithPolicy(isGroup, blocks), indexSummaryMaxRunes)
	}
	// Plain-text assistant content (no block JSON) — use it as-is.
	return truncateIndexText(ExtractPlainText(content), indexSummaryMaxRunes)
}

// chatMessagePreviewForSession resolves the group policy from the session row.
// Used by finalize paths, which have a session id but no session type at hand.
func chatMessagePreviewForSession(sessionID, content string) string {
	return ChatMessagePreview(content, IsGroupSession(sessionID))
}

// MigrateChatMessagePreviews backfills chat_history.preview for assistant rows
// written before the column existed. Idempotent and ledger-gated: every row it
// fills leaves the candidate set.
//
// Batched by id so a long history is never loaded into memory at once; each
// batch is written in one transaction.
func MigrateChatMessagePreviews() bool {
	started := time.Now()

	// Resolve each session's group policy once instead of querying per message.
	groupBySession := make(map[string]bool)
	srows, err := store.ReadDB().Query("SELECT id, COALESCE(session_type, '') FROM chat_sessions")
	if err != nil {
		slog.Error("chat preview migration: session query failed", "err", err)
		return false
	}
	for srows.Next() {
		var id, sessionType string
		if err := srows.Scan(&id, &sessionType); err != nil {
			srows.Close()
			slog.Error("chat preview migration: session scan failed", "err", err)
			return false
		}
		groupBySession[id] = IsGroupSessionType(sessionType)
	}
	if err := srows.Err(); err != nil {
		srows.Close()
		slog.Error("chat preview migration: session iterate failed", "err", err)
		return false
	}
	srows.Close()

	const batchSize = 500
	lastID := int64(0)
	converted := 0
	for {
		type candidate struct {
			id        int64
			sessionID string
			content   string
		}
		var batch []candidate
		rows, err := store.ReadDB().Query(
			`SELECT id, COALESCE(session_id, ''), content
			   FROM chat_history
			  WHERE role = 'assistant'
			    AND COALESCE(preview, '') = ''
			    AND id > ?
			  ORDER BY id
			  LIMIT ?`,
			lastID, batchSize,
		)
		if err != nil {
			slog.Error("chat preview migration: query failed", "err", err)
			return false
		}
		for rows.Next() {
			var c candidate
			if err := rows.Scan(&c.id, &c.sessionID, &c.content); err != nil {
				rows.Close()
				slog.Error("chat preview migration: scan failed", "err", err)
				return false
			}
			batch = append(batch, c)
			lastID = c.id
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			slog.Error("chat preview migration: iterate failed", "err", err)
			return false
		}
		rows.Close()
		if len(batch) == 0 {
			break
		}

		store.WriteLock()
		tx, txErr := store.WriteDBRaw().Begin()
		if txErr != nil {
			store.WriteUnlock()
			slog.Error("chat preview migration: begin failed", "err", txErr)
			return false
		}
		ok := true
		for _, c := range batch {
			group, known := groupBySession[c.sessionID]
			if !known {
				// The session row is gone. Caching a preview under a guessed
				// policy could later leak a group-private mention if the row is
				// re-associated; leave it empty and let the index fall back to
				// parsing with the same policy it would use today.
				continue
			}
			preview := ChatMessagePreview(c.content, group)
			if preview == "" {
				continue
			}
			if _, err := tx.Exec(
				"UPDATE chat_history SET preview = ? WHERE id = ? AND COALESCE(preview, '') = ''",
				preview, c.id,
			); err != nil {
				slog.Error("chat preview migration: update failed", "message_id", c.id, "err", err)
				ok = false
				break
			}
			converted++
		}
		if ok {
			if err := tx.Commit(); err != nil {
				slog.Error("chat preview migration: commit failed", "err", err)
				ok = false
			}
		}
		if !ok {
			_ = tx.Rollback()
			store.WriteUnlock()
			return false
		}
		store.WriteUnlock()
	}

	slog.Info("chat preview backfill finished",
		"converted", converted,
		"duration_ms", time.Since(started).Milliseconds())
	return true
}
