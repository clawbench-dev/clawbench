package service

import (
	"encoding/json"

	"clawbench/internal/db"
	"clawbench/internal/mailwork"
	"clawbench/internal/sharestore"
)

// The schema layer (internal/db) applies the data migrations that only touch
// SQL. The ones below need helpers the service package owns — thinking block
// slimming, the tool-call upsert, the metadata ledger writer — so db calls them
// through hooks instead of importing service (which would be a cycle).
func installDBHooks() {
	db.SetStartupRecovery(runStartupRecovery)
	// The mail sync worker lives in internal/mailwork and must not import
	// service, so the two things it has to call back into are injected here:
	// announcing new inbox mail (notifications + IM push) and evaluating
	// email-triggered tasks (the scheduler).
	mailwork.SetInboxNotifyHook(notifyNewInboxMail)
	mailwork.SetMailTriggerHook(FireMailTaskTriggers)
	db.SetMigrationHooks(db.MigrationHooks{
		SessionShares:       sharestore.MigrateSessionSharesToIDOnly,
		NotificationSubjs:   migrateNotificationSubjects,
		BlankThinking:       MigrateBlankThinkingBlocks,
		ChatPreviews:        MigrateChatMessagePreviews,
		ThinkingFromContent: MigrateThinkingFromContent,
		SaveMetadata:        SaveMetadata,
		UpsertToolCall: func(messageID int64, sessionID, toolID, name string, input []byte, output, status, summary string, done bool, durationMs int) error {
			return UpsertToolCall(messageID, sessionID, toolID, name, json.RawMessage(input), output, status, summary, done, durationMs)
		},
	})
}

func init() { installDBHooks() }
