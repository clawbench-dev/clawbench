package db

import (
	"fmt"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// ── Migration from the per-kind subject columns ─────────────────────────────

// legacyNotificationSubjectColumns lists the per-kind identity columns the
// notifications table used to carry, with the kind they belong to and how to
// read a value.
//
// Each entry is handled only while the column still exists, so a run
// interrupted after a drop resumes at the next one. The backfill is guarded by
// subject_id = ” so re-running cannot overwrite a value a later writer stored.
// legacySessionIDColumn is the old per-kind session column. Named once so the
// migration entry and its SQL expression cannot drift.
const legacySessionIDColumn = "session_id"

var legacyNotificationSubjectColumns = []struct {
	column    string
	kind      string
	expr      string
	condition string
}{
	{legacySessionIDColumn, model.NotificationKindSession, legacySessionIDColumn, "session_id <> ''"},
	{"task_id", model.NotificationKindTask, "task_id", "task_id <> ''"},
	{"forge_item_key", model.NotificationKindForge, "forge_item_key", "forge_item_key <> ''"},
	{"meeting_token", model.NotificationKindMeeting, "meeting_token", "meeting_token <> ''"},
	{"mail_message_id", model.NotificationKindMail, "CAST(mail_message_id AS TEXT)", "mail_message_id > 0"},
}

// MigrateNotificationSubjects moves every per-kind subject column into the one
// subject_id column and drops the old column.
//
// Called from InitDB after NotificationsDDL. The CREATE TABLE there is a no-op
// on an existing database, which is why both the column addition and the
// backfill live here.
func MigrateNotificationSubjects() error {
	hasSubject, err := notificationHasColumn("subject_id")
	if err != nil {
		return err
	}
	if !hasSubject {
		if _, err := store.WriteExec(
			"ALTER TABLE notifications ADD COLUMN subject_id TEXT NOT NULL DEFAULT ''",
		); err != nil {
			return fmt.Errorf("failed to add notifications.subject_id: %w", err)
		}
	}

	for _, legacy := range legacyNotificationSubjectColumns {
		hasColumn, err := notificationHasColumn(legacy.column)
		if err != nil {
			return err
		}
		if !hasColumn {
			continue
		}
		if _, err := store.WriteExec(
			"UPDATE notifications SET subject_id = "+legacy.expr+
				" WHERE kind = ? AND subject_id = '' AND "+legacy.condition,
			legacy.kind,
		); err != nil {
			return fmt.Errorf("failed to backfill notifications.subject_id from %s: %w", legacy.column, err)
		}
		if _, err := store.WriteExec("ALTER TABLE notifications DROP COLUMN " + legacy.column); err != nil {
			return fmt.Errorf("failed to drop notifications.%s: %w", legacy.column, err)
		}
	}
	return nil
}

// notificationHasColumn reports whether the notifications table has column.
func notificationHasColumn(column string) (bool, error) {
	var n int
	if err := store.ReadDB().QueryRow(
		"SELECT COUNT(*) FROM pragma_table_info('notifications') WHERE name = ?", column,
	).Scan(&n); err != nil {
		return false, fmt.Errorf("failed to inspect notifications.%s: %w", column, err)
	}
	return n > 0, nil
}
