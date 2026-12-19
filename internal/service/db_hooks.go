package service

import (
	"encoding/json"

	"clawbench/internal/db"
	"clawbench/internal/mailwork"
)

// The schema layer (internal/db) applies every data migration itself; the two
// hooks left below are write helpers (the metadata ledger writer and the
// tool-call upsert) the migrations call back into, not migrations of their own.
func installDBHooks() {
	db.SetStartupRecovery(runStartupRecovery)
	// The mail sync worker lives in internal/mailwork and must not import
	// service, so the two things it has to call back into are injected here:
	// announcing new inbox mail (notifications + IM push) and evaluating
	// email-triggered tasks (the scheduler).
	mailwork.SetInboxNotifyHook(notifyNewInboxMail)
	mailwork.SetMailTriggerHook(FireMailTaskTriggers)
	db.SetMigrationHooks(db.MigrationHooks{
		SaveMetadata: SaveMetadata,
		UpsertToolCall: func(messageID int64, sessionID, toolID, name string, input []byte, output, status, summary string, done bool, durationMs int) error {
			return UpsertToolCall(messageID, sessionID, toolID, name, json.RawMessage(input), output, status, summary, done, durationMs)
		},
	})
}

func init() { installDBHooks() }
