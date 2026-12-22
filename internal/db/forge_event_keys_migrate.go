package db

import (
	"context"
	"log/slog"
	"strings"

	"clawbench/internal/store"
)

// forgeEventKindScopedBare is the pre-split spelling → the subscriptions it
// meant. A task stored before the kind split carried the bare transition
// ("opened"), which matched EITHER an issue or a PR — so the rewrite expands it
// into both kind-scoped keys, and the matcher later only has to know the
// scoped form.
//
// The vocabulary is frozen here on purpose: a migration describes a point in
// time and must not follow future changes to the event list.
var forgeEventKindScopedBare = map[string][]string{
	"opened":    {"issue.opened", "pr.opened"},
	"closed":    {"issue.closed", "pr.closed"},
	"reopened":  {"issue.reopened", "pr.reopened"},
	"commented": {"issue.commented", "pr.commented"},
	"merged":    {"pr.merged"}, // merged only exists for a PR
}

// MigrateForgeEventKeys rewrites scheduled_tasks.event_types from the pre-split
// spellings (bare transitions, and "pr.pipeline_done" from when the event was
// retired) into the kind-scoped keys the scheduler matches today.
//
// Ledger-gated and idempotent: after one pass every token is either already a
// kind-scoped key or one of the repository-targeted bare keys.
func MigrateForgeEventKeys() bool {
	rows, err := store.ReadDB().QueryContext(context.Background(),
		`SELECT id, event_types FROM scheduled_tasks WHERE event_types <> ''`)
	if err != nil {
		slog.Error("forge event key migration: query failed", slog.String("err", err.Error()))
		return false
	}
	defer func() { _ = rows.Close() }()
	type row struct {
		id    int64
		types string
	}
	var batch []row
	for rows.Next() {
		var r row
		if scanErr := rows.Scan(&r.id, &r.types); scanErr != nil {
			slog.Error("forge event key migration: scan failed", slog.String("err", scanErr.Error()))
			continue
		}
		batch = append(batch, r)
	}
	if err := rows.Err(); err != nil {
		slog.Error("forge event key migration: iterate failed", slog.String("err", err.Error()))
		return false
	}

	changed := 0
	for _, r := range batch {
		next := rewriteForgeEventTypes(r.types)
		if next == r.types {
			continue
		}
		if _, err := store.WriteExec(
			`UPDATE scheduled_tasks SET event_types = ? WHERE id = ?`, next, r.id,
		); err != nil {
			slog.Error("forge event key migration: update failed", slog.Int64("id", r.id), slog.String("err", err.Error()))
			return false
		}
		changed++
	}
	if changed > 0 {
		slog.Info("forge event key migration complete", slog.Int("tasks", changed))
	}
	return true
}

// rewriteForgeEventTypes expands one stored subscription string into the
// kind-scoped vocabulary, de-duplicating while keeping the original order.
func rewriteForgeEventTypes(raw string) string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	add := func(k string) {
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		out = append(out, k)
	}
	for _, p := range parts {
		k := strings.TrimSpace(p)
		if k == "" {
			continue
		}
		if expanded, ok := forgeEventKindScopedBare[k]; ok {
			for _, e := range expanded {
				add(e)
			}
			continue
		}
		// "pr.pipeline_done" was accepted while the event was retired; the
		// event is repository-targeted, so its only valid spelling is bare.
		if k == "pr.pipeline_done" {
			add("pipeline_done")
			continue
		}
		add(k)
	}
	return strings.Join(out, ",")
}
