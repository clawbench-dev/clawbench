package deviceaccess

import (
	"log/slog"
	"sync/atomic"
	"time"
)

// auditCleanupInterval is how often the audit-table sweep actually runs. The
// server's 60-second housekeeping tick calls MaybePruneConnectionEvents on
// every tick; the sweep itself only needs to happen a few times a day.
const auditCleanupInterval = 6 * time.Hour

// lastAuditCleanup is the unix second of the last sweep. Zero means "never run
// in this process".
var lastAuditCleanup atomic.Int64

// MaybePruneConnectionEvents prunes audit rows past ConnectionEventRetentionDays,
// at most once per auditCleanupInterval. Returns how many rows went.
//
// Throttled here (rather than in the caller) so the server's existing
// housekeeping loop can call it unconditionally and tests can call the real
// PruneConnectionEvents directly without touching the timer.
func MaybePruneConnectionEvents() (int64, error) {
	now := time.Now()
	last := lastAuditCleanup.Load()
	if last != 0 && now.Sub(time.Unix(last, 0)) < auditCleanupInterval {
		return 0, nil
	}
	// Claim the slot before doing the work so two ticks cannot both sweep.
	if !lastAuditCleanup.CompareAndSwap(last, now.Unix()) {
		return 0, nil
	}
	removed, err := PruneConnectionEvents(ConnectionEventRetentionDays)
	if err != nil {
		// Release the claim so the next tick retries instead of waiting six
		// hours after a transient DB error.
		lastAuditCleanup.Store(0)
		return 0, err
	}
	if removed > 0 {
		slog.Info("connection audit retention: purged old events", "removed", removed)
	}
	return removed, nil
}

// ResetAuditCleanupTimerForTest clears the throttle so a test can run the
// sweep again in the same process.
func ResetAuditCleanupTimerForTest() {
	lastAuditCleanup.Store(0)
}
