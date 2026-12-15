package selfimprove

import (
	"os"
	"strconv"
	"strings"
	"time"

	"clawbench/internal/model"
)

// One retention window covers both halves: a deleted memory and a deleted
// skill wait the same number of days before being thrown away, and the label
// only says who deleted them (user / ai).

// deletionRetentionDays is the configured window, with the documented default
// when the config was never filled in (tests, early startup).
func deletionRetentionDays() int {
	if d := model.ConfigInstance.SelfImprove.DeleteRetentionDays; d > 0 {
		return d
	}
	return 7
}

// PurgeExpiredDeletions really removes everything whose retention window ran
// out: deleted memories (both scopes, every project) and deleted skills.
//
// This is the ONLY place a deletion becomes a purge. Everything before it just
// marks the entry and starts the clock, so "已删除" stays visible and
// recoverable for the whole window.
func PurgeExpiredDeletions(now time.Time) (int, error) {
	cutoff := now.AddDate(0, 0, -deletionRetentionDays())
	removed := 0

	// Memories: one JSON file per scope, so walk the directory rather than
	// guessing which project ids exist.
	entries, err := os.ReadDir(memoryDir())
	if err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		scope, pid, ok := parseMemoryScopeFile(e.Name())
		if !ok {
			continue
		}
		n, perr := PurgeDeletedMemory(scope, pid, cutoff)
		if perr != nil {
			return removed, perr
		}
		removed += n
	}

	n, serr := PurgeDeletedSkills(cutoff)
	if serr != nil {
		return removed, serr
	}
	removed += n
	return removed, nil
}

// parseMemoryScopeFile maps a memory JSON file name back to its scope:
// "global.json" is global, "p<id>.json" is that project.
func parseMemoryScopeFile(name string) (Scope, int64, bool) {
	base := strings.TrimSuffix(name, ".json")
	if base == "global" {
		return ScopeGlobal, 0, true
	}
	if !strings.HasPrefix(base, "p") {
		return "", 0, false
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(base, "p"), 10, 64)
	if err != nil || id <= 0 {
		return "", 0, false
	}
	return ScopeProject, id, true
}
