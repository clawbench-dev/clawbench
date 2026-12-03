package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"clawbench/internal/ai"
	"clawbench/internal/model"
	"clawbench/internal/push/dingtalk"
	"clawbench/internal/store"
)

// Explicit task-result delivery to DingTalk.
//
// The agent opts in with a <clawbench-deliver-result> tag in its answer (parsed
// by ai.ExtractDeliverResult, the same block_helpers.go path as
// <clawbench-ask-question>). Nothing is forwarded unless that tag is present —
// the existing automatic send_created_files path is deliberately NOT reused as
// the trigger.
//
// WHY NO MCP TOOL / NEW CONFIG: Qoder 0.0.3's send_message and deliver_result
// are backed by a bundled MCP server with staged directories, recipient drafts
// and receipts (im/channel.mjs:85581 / :95303). That needs a new external
// process and new settings; the text tag is parsed in-process and is testable
// without a server. The target is never supplied by the agent: it is resolved
// from the CURRENT session's bound/subscribed DingTalk rows, and a session with
// zero or several distinct chats fails closed. Scheduled tasks run through the
// same runTurnFinalize hook (scheduler_task_turns.go:settleTaskAttempt), so they
// get delivery for free.

const (
	// Same Qoder budget as internal/push/dingtalk/file.go: 10 files per turn,
	// 10 MiB image / 16 MiB other, 32 MiB in total. Kept here (rather than
	// exported from the push package) because the explicit send intentionally
	// bypasses the send_created_files config gate that PushSessionFiles has.
	deliveryImageMaxBytes = 10 * 1024 * 1024
	deliveryFileMaxBytes  = 16 * 1024 * 1024
	deliveryTurnMaxBytes  = 32 * 1024 * 1024
	maxDeliveryFiles      = 10
)

// DeliveryTarget is the single DingTalk chat a turn may deliver into. Exactly
// one of the two ids is set; a group gets one shared copy, never one per member.
type DeliveryTarget struct {
	UserID         string
	ConversationID string
}

func (t DeliveryTarget) key() string {
	if t.ConversationID != "" {
		return "group:" + t.ConversationID
	}
	return "user:" + t.UserID
}

// DeliveryResult is the concrete, testable outcome of one delivery attempt.
// Status is one of delivered / no_target / ambiguous_target / no_content /
// disabled / send_failed.
type DeliveryResult struct {
	Status        string
	Target        string
	TextSent      bool
	FilesSent     []string
	FilesRejected int // real files dropped by a budget
	Err           string
}

var deliveryInlineImageExts = map[string]bool{
	"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true,
}

func deliveryFileKind(path string) string {
	if deliveryInlineImageExts[strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")] {
		return "image"
	}
	return "file"
}

func deliveryMaxBytes(kind string) int64 {
	if kind == "image" {
		return deliveryImageMaxBytes
	}
	return deliveryFileMaxBytes
}

// selectDeliveryFiles applies the Qoder budget in the agent's order. Missing
// paths and duplicates are dropped without being counted as rejections (a
// budget drop is news, a typo is not); rejected counts only real files that
// were dropped because of a cap.
func selectDeliveryFiles(paths []string) (files []string, rejected int) {
	seen := map[string]bool{}
	var total int64
	files = make([]string, 0, maxDeliveryFiles)
	for _, p := range paths {
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() {
			slog.Debug("dingtalk delivery: skip unusable file", "path", p, "error", err)
			continue
		}
		if len(files) >= maxDeliveryFiles ||
			info.Size() > deliveryMaxBytes(deliveryFileKind(p)) ||
			total+info.Size() > deliveryTurnMaxBytes {
			rejected++
			continue
		}
		total += info.Size()
		files = append(files, p)
	}
	return files, rejected
}

// resolveDeliveryTarget is the whole targeting rule: the session's bound or
// sticky DingTalk subscribers and groups, and nothing else. The agent cannot
// name a recipient. More than one distinct chat is ambiguous — Qoder asks the
// user to choose in that case; here we fail closed rather than pick one.
func resolveDeliveryTarget(sessionID string) (DeliveryTarget, string) {
	if sessionID == "" {
		return DeliveryTarget{}, "no_target"
	}
	subs, err := GetDingTalkSubscribersForSession(sessionID)
	if err != nil {
		slog.Warn("dingtalk delivery: subscriber lookup failed", "error", err, "session_id", sessionID)
		return DeliveryTarget{}, "no_target"
	}
	groups, err := GetDingTalkGroupsForSession(sessionID)
	if err != nil {
		slog.Warn("dingtalk delivery: group lookup failed", "error", err, "session_id", sessionID)
		return DeliveryTarget{}, "no_target"
	}

	var targets []DeliveryTarget
	seen := map[string]bool{}
	for _, s := range subs {
		if s.UserID == "" {
			continue
		}
		t := DeliveryTarget{UserID: s.UserID}
		if !seen[t.key()] {
			seen[t.key()] = true
			targets = append(targets, t)
		}
	}
	for _, g := range groups {
		if g.ConversationID == "" {
			continue
		}
		t := DeliveryTarget{ConversationID: g.ConversationID}
		if !seen[t.key()] {
			seen[t.key()] = true
			targets = append(targets, t)
		}
	}

	switch len(targets) {
	case 0:
		return DeliveryTarget{}, "no_target"
	case 1:
		return targets[0], ""
	default:
		return DeliveryTarget{}, "ambiguous_target"
	}
}

// deliverySender is the network seam. The default sends to exactly one
// resolved chat via the DingTalk Manager's targeted APIs; tests replace it.
type deliverySender func(ctx context.Context, target DeliveryTarget, title, text string, files []string) error

var sendTaskDelivery = defaultTaskDeliverySender

// SetTaskDeliverySenderForTest swaps the send seam and returns the previous
// one. Pass nil to restore the default. Only tests use this.
func SetTaskDeliverySenderForTest(fn func(context.Context, DeliveryTarget, string, string, []string) error) func(context.Context, DeliveryTarget, string, string, []string) error {
	prev := sendTaskDelivery
	if fn == nil {
		sendTaskDelivery = defaultTaskDeliverySender
	} else {
		sendTaskDelivery = fn
	}
	return prev
}

func defaultTaskDeliverySender(ctx context.Context, target DeliveryTarget, title, text string, files []string) error {
	if !dingtalk.IsStarted() || dingtalk.GetPushMode() != "dingtalk" {
		return fmt.Errorf("dingtalk channel not active")
	}
	mgr := dingtalk.GetManager()
	if mgr == nil {
		return fmt.Errorf("no dingtalk manager")
	}
	if text != "" {
		var err error
		if target.ConversationID != "" {
			err = mgr.SendGroupMarkdownMessage(ctx, target.ConversationID, title, text)
		} else {
			err = mgr.SendMarkdownMessage(ctx, target.UserID, title, text)
		}
		if err != nil {
			return err
		}
	}
	for _, path := range files {
		var err error
		if target.ConversationID != "" {
			err = mgr.SendGroupFileMessage(ctx, target.ConversationID, path)
		} else {
			err = mgr.SendFileMessage(ctx, target.UserID, path)
		}
		if err != nil {
			return fmt.Errorf("send file %s: %w", path, err)
		}
	}
	return nil
}

func deliveryTitle(sessionID, sessionTitle string) string {
	if sessionTitle != "" {
		return sessionTitle
	}
	if info := GetSessionFullInfo(sessionID); info != nil && info.Title != "" {
		return info.Title
	}
	return "ClawBench"
}

// DeliverTaskResult performs one explicit delivery for a turn. Text and files
// are sent only after a unique bound chat has been resolved; a failure at any
// gate returns a status the caller can log (and tests can assert) without a
// partial send.
func DeliverTaskResult(ctx context.Context, sessionID, sessionTitle string, req ai.DeliverResultRequest) DeliveryResult {
	if strings.TrimSpace(req.Text) == "" && len(req.Files) == 0 {
		return DeliveryResult{Status: "no_content"}
	}
	target, status := resolveDeliveryTarget(sessionID)
	if status != "" {
		slog.Info("dingtalk delivery: no unique target", "session_id", sessionID, "status", status)
		return DeliveryResult{Status: status}
	}

	files, rejected := selectDeliveryFiles(req.Files)
	if len(files) == 0 && strings.TrimSpace(req.Text) == "" {
		return DeliveryResult{Status: "no_content", FilesRejected: rejected, Target: target.key()}
	}

	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	err := sendTaskDelivery(ctx, target, deliveryTitle(sessionID, sessionTitle), strings.TrimSpace(req.Text), files)
	result := DeliveryResult{
		Status:        "delivered",
		Target:        target.key(),
		TextSent:      strings.TrimSpace(req.Text) != "",
		FilesSent:     files,
		FilesRejected: rejected,
	}
	if err != nil {
		result.Status = "send_failed"
		result.Err = err.Error()
		slog.Warn("dingtalk delivery: send failed", "session_id", sessionID, "target", target.key(), "error", err)
		return result
	}
	slog.Info("dingtalk delivery: sent", "session_id", sessionID, "target", target.key(),
		"files", len(files), "rejected", rejected)
	return result
}

// stripDeliveredTagsFromRow removes delivery wrappers from the FINALIZED
// assistant row's content JSON. Finalize has already built the content string
// and emitted the terminal event by the time the run_turn hook runs, so this is
// a read-modify-write that preserves metadata/status fields owned by
// buildContentJSON; only text fields inside the blocks array are touched.
func stripDeliveredTagsFromRow(msgID int64, sessionID string) {
	if msgID <= 0 || sessionID == "" || !store.ReadDBReady() {
		return
	}
	// GetMessageContent would return ExtractPlainText (blocks already flattened)
	// — we need the raw JSON to preserve metadata, so read the column directly.
	var raw string
	err := store.ReadDB().QueryRow(
		"SELECT content FROM chat_history WHERE id = ? AND session_id = ?", msgID, sessionID,
	).Scan(&raw)
	if err != nil {
		return
	}
	// Do NOT pre-filter on the raw string: encoding/json escapes '<' as
	// \u003c, so the literal tag never appears in the stored JSON. Decode
	// first, then inspect each text field.
	var doc map[string]any
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return
	}
	arr, ok := doc["blocks"].([]any)
	if !ok {
		return
	}
	changed := false
	for _, v := range arr {
		block, ok := v.(map[string]any)
		if !ok || block["type"] != "text" {
			continue
		}
		text, _ := block["text"].(string)
		if !strings.Contains(text, ai.DeliverResultTagOpen) {
			continue
		}
		_, cleaned := ai.ExtractDeliverResult([]model.ContentBlock{{Type: "text", Text: text}})
		if len(cleaned) > 0 && cleaned[0].Text != text {
			block["text"] = cleaned[0].Text
			changed = true
		}
	}
	if !changed {
		return
	}
	updated, err := json.Marshal(doc)
	if err != nil {
		return
	}
	if err := UpdateMessageContent(int(msgID), string(updated)); err != nil {
		slog.Warn("dingtalk delivery: failed to strip tag from answer",
			"msg_id", msgID, "session_id", sessionID, "error", err)
	}
}

// deliverTurnResult is the runTurnFinalize hook. It parses the agent's
// instruction, cleans the answer blocks (so no raw tag reaches the UI or the
// push preview) and performs the send when the turn ended cleanly. A cancelled
// or failed turn never delivers: its half-written files are not a result.
func deliverTurnResult(spec TurnSpec, blocks []model.ContentBlock, msgID int64, cancelReason, errText string) []model.ContentBlock {
	reqs, cleaned := ai.ExtractDeliverResult(blocks)
	if len(reqs) == 0 {
		return blocks
	}
	stripDeliveredTagsFromRow(msgID, spec.effectiveTimelineSessionID())
	if cancelReason != "" || errText != "" {
		return cleaned
	}

	sessionTitle := ""
	if info := GetSessionFullInfo(spec.SessionID); info != nil {
		sessionTitle = info.Title
	}
	for _, req := range reqs {
		DeliverTaskResult(context.Background(), spec.SessionID, sessionTitle, req)
	}
	return cleaned
}
