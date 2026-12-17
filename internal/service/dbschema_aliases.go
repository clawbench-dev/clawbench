package service

import (
	"clawbench/internal/db"
	"clawbench/internal/dbschema"
)

// The DDL strings live in internal/dbschema so the startup migration package
// and the test fixtures share one copy. These aliases keep the historical
// service.XxxDDL names working for the handlers, plugin packages and tests that
// create their own subsets of the schema.
const (
	AgentDDL                         = dbschema.AgentDDL
	BtwQuestionsDDL                  = dbschema.BtwQuestionsDDL
	chatHistoryRoleCheckMigrationDDL = dbschema.ChatHistoryRoleCheckMigrationDDL
	FileSharesDDL                    = dbschema.FileSharesDDL
	ForgeItemsDDL                    = dbschema.ForgeItemsDDL
	ForgeSyncStateDDL                = dbschema.ForgeSyncStateDDL
	ForgePipelineRunsDDL             = dbschema.ForgePipelineRunsDDL
	ForgeEventDDL                    = dbschema.ForgeEventDDL
	ForgeEventItemIndexDDL           = dbschema.ForgeEventItemIndexDDL
	LiveNoteDiarizationDDL           = dbschema.LiveNoteDiarizationDDL
	LiveNotesTablesDDL               = dbschema.LiveNotesTablesDDL
	LiveNotesIndexesDDL              = dbschema.LiveNotesIndexesDDL
	LiveNotesDDL                     = dbschema.LiveNotesDDL
	LiveSFUDDL                       = dbschema.LiveSFUDDL
	MailDDL                          = dbschema.MailDDL
	MailTaskTriggerDDL               = dbschema.MailTaskTriggerDDL
	NotificationsDDL                 = dbschema.NotificationsDDL
	ProjectForgesDDL                 = dbschema.ProjectForgesDDL
	ProvidersDDL                     = dbschema.ProvidersDDL
	SessionSharesDDL                 = dbschema.SessionSharesDDL
	ShareViewsDDL                    = dbschema.ShareViewsDDL
	TerminalHistoryDDL               = dbschema.TerminalHistoryDDL
)

// The one-time data migrations moved to internal/db with InitDB. These
// forwarders keep the exported names the external tests call; production only
// reaches the migrations through db.InitDB.
func MigrateLegacyAgentPrompts() error {
	return db.MigrateLegacyAgentPrompts()
}

func MigrateLegacyAgentCapabilityColumns() error {
	return db.MigrateLegacyAgentCapabilityColumns()
}

func MigrateMetadataFromContent() bool       { return db.MigrateMetadataFromContent() }
func MigrateToolCallsFromContent() bool      { return db.MigrateToolCallsFromContent() }
func MigrateGroupMemberDisabled() bool       { return db.MigrateGroupMemberDisabled() }
func MigrateTaskExecutionMessageIDs() bool   { return db.MigrateTaskExecutionMessageIDs() }
func MigrateLegacyThinkingEffortPicks() bool { return db.MigrateLegacyThinkingEffortPicks() }
func MigrateUsageLedger() bool               { return db.MigrateUsageLedger() }
func MigrateLedgerWallClock() bool           { return db.MigrateLedgerWallClock() }
