package todo

import (
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/store"
)

// doneCleanupInterval bounds how often the retention sweep may run. The
// 60-second reminder tick calls MaybeCleanupDoneTodos; the sweep itself only
// needs to happen a few times a day.
const doneCleanupInterval = 6 * time.Hour

// lastDoneCleanup is the unix second of the last sweep. Zero means "never run
// in this process", so enabling retention takes effect on the next tick.
var lastDoneCleanup atomic.Int64

// MaybeCleanupDoneTodos purges completed todos older than the configured
// retention window, at most once per doneCleanupInterval.
//
// It reads the config on every call (rather than capturing it at startup) so a
// PATCH takes effect without a restart. Disabled retention also resets the
// timer, so turning it back on later does not wait out a stale interval.
// Changing only retention_days takes effect on the next sweep (within the
// throttle window), not instantly.
func MaybeCleanupDoneTodos() (int64, error) {
	return maybeCleanupDoneTodosAt(time.Now())
}

// maybeCleanupDoneTodosAt is MaybeCleanupDoneTodos with an injectable clock
// (tests).
func maybeCleanupDoneTodosAt(now time.Time) (int64, error) {
	cfg := model.ConfigInstance.Todo
	if !cfg.RetentionEnabled || cfg.RetentionDays <= 0 {
		lastDoneCleanup.Store(0)
		return 0, nil
	}
	last := lastDoneCleanup.Load()
	if last != 0 && now.Sub(time.Unix(last, 0)) < doneCleanupInterval {
		return 0, nil
	}
	// Claim the slot before doing the work so two ticks cannot both sweep.
	if !lastDoneCleanup.CompareAndSwap(last, now.Unix()) {
		return 0, nil
	}

	removed, err := deleteExpiredDoneTodos(cfg.RetentionDays, now)
	if err != nil {
		// Release the claim so the next tick retries instead of waiting six
		// hours after a transient DB error.
		lastDoneCleanup.Store(0)
		return 0, err
	}
	if removed > 0 {
		slog.Info("todo retention: purged completed todos",
			slog.Int64("removed", removed), slog.Int("days", cfg.RetentionDays))
	}
	return removed, nil
}

// deleteExpiredDoneTodos removes todos marked done before now-days. Rows with
// an empty done_at (completed before the column was recorded) are kept: their
// completion time is unknown, so treating them as expired would delete data on
// a guess. Global todos (project_id = 0) are kept as well: they belong to every
// project, so one project's retention window must not silently wipe them —
// the same rule as the manual "clear completed" action.
func deleteExpiredDoneTodos(days int, now time.Time) (int64, error) {
	if days <= 0 {
		return 0, nil
	}
	cutoff := todoTimestamp(now.AddDate(0, 0, -days))
	res, err := store.WriteExec(
		`DELETE FROM todos WHERE status = ? AND done_at != '' AND done_at < ? AND project_id != 0`,
		statusDone, cutoff)
	if err != nil {
		return 0, fmt.Errorf("purge completed todos: %w", err)
	}
	removed, _ := res.RowsAffected()
	return removed, nil
}

// clearDoneTodos deletes every completed todo of one project (projectID > 0).
// Global todos (project_id = 0) are deliberately NOT touched: they are shared
// with every other project, so a button in one project must not wipe them.
func clearDoneTodos(projectID int64) (int64, error) {
	if projectID <= 0 {
		return 0, fmt.Errorf("%w: clear-done needs a project", errTodoInvalid)
	}
	res, err := store.WriteExec(
		`DELETE FROM todos WHERE status = ? AND project_id = ?`, statusDone, projectID)
	if err != nil {
		return 0, fmt.Errorf("clear completed todos: %w", err)
	}
	removed, _ := res.RowsAffected()
	return removed, nil
}
