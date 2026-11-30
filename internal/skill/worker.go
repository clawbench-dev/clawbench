package skill

import (
	"log/slog"
	"strconv"
	"sync"
	"time"

	"clawbench/internal/model"
)

// SyncResult reports the outcome of one sync pass.
type SyncResult struct {
	// Errors maps a repo slug to its failure reason. Repos that succeeded are
	// absent.
	Errors map[string]string
	// SkillCount is the number of skills discovered after the sync.
	SkillCount int
}

// persistSyncStateFn records a sync outcome in config. It is injected by
// main.go (handler.PersistSkillSyncState) because this package must not import
// the handler package. nil means "do not persist" (tests, or a build without
// the handler wired).
var persistSyncStateFn func(SyncResult) error

// SetPersistSyncStateFn wires the config persistence callback for the sync
// worker. Called from main.go during startup.
func SetPersistSyncStateFn(fn func(SyncResult) error) {
	persistSyncStateFn = fn
}

var (
	syncMu      sync.Mutex
	syncCancel  chan struct{}
	syncDone    chan struct{}
	syncRunning bool
	syncResult  SyncResult
	// syncScopeKey identifies the scope of the pass currently in flight ("" when
	// none). A caller asking for the SAME scope joins it; a caller asking for a
	// different one waits for it to finish and then runs its own pass, because
	// the in-flight result covers a different set of repositories.
	syncScopeKey string
)

// StartGitSyncWorker starts the background skill sync loop. It performs an
// immediate scan, then a startup pull, then refreshes every
// Skills.RefreshHours. A non-positive interval disables the periodic part (the
// startup pull still runs). Idempotent.
func StartGitSyncWorker() {
	syncMu.Lock()
	if syncRunning {
		syncMu.Unlock()
		return
	}
	syncRunning = true
	cancel := make(chan struct{})
	syncCancel = cancel
	syncMu.Unlock()

	go func() {
		// Initial scan makes the current directories visible immediately,
		// before any network work.
		Global().ScanAll()
		syncNow(syncScope{All: true})
		runSyncLoop(cancel)
	}()
}

// runSyncLoop refreshes on the configured interval until cancel is closed.
//
// A non-positive interval disables the periodic part: the loop parks on cancel
// so the worker can still be stopped. Split out of the goroutine so the two
// exit paths can be tested without waiting on a scheduler race.
//
// CALLER CONTRACT — this function does not return on its own:
//   - With RefreshHours > 0 it returns when cancel is closed.
//   - With RefreshHours <= 0 it blocks on cancel with NO timeout at all. A
//     caller that never closes cancel hangs here forever, and a test that does
//     so hangs until the global test timeout. The only production caller
//     (StartGitSyncWorker's goroutine) satisfies this because StopGitSyncWorker
//     and ResetSyncForTest are the ones that own closing it.
//
// cancel is deliberately a bare channel rather than a context.Context: the
// worker's lifetime is the process's, nothing needs a deadline, and the channel
// makes "exactly one owner closes it" explicit (close is idempotent-unfriendly,
// unlike cancel()).
func runSyncLoop(cancel <-chan struct{}) {
	for {
		hours := model.ConfigInstance.Skills.RefreshHours
		if hours <= 0 {
			// Parked: the ONLY way out is cancel. See the caller contract above.
			<-cancel
			return
		}
		select {
		case <-cancel:
			return
		case <-time.After(time.Duration(hours) * time.Hour):
			syncNow(syncScope{All: true})
		}
	}
}

// StopGitSyncWorker stops the background loop. Safe to call when not running.
func StopGitSyncWorker() {
	syncMu.Lock()
	defer syncMu.Unlock()
	if !syncRunning {
		return
	}
	close(syncCancel)
	syncCancel = nil
	syncRunning = false
}

// GitSyncRunning reports whether the worker is active. For tests.
func GitSyncRunning() bool {
	syncMu.Lock()
	defer syncMu.Unlock()
	return syncRunning
}

// syncScope selects which repositories one pass touches.
//
//   - All: every repository, including ones scoped to any project. Only the
//     background worker runs this.
//   - ProjectID > 0: the global repositories plus that project's.
//   - zero value: the global repositories only.
//
// The distinction matters for the settings page: its global card must not pull
// — or report failures from — remotes that belong to some project.
type syncScope struct {
	ProjectID int64
	All       bool
}

func (s syncScope) key() string {
	switch {
	case s.All:
		return "all"
	case s.ProjectID > 0:
		return "p" + strconv.FormatInt(s.ProjectID, 10)
	default:
		return "global"
	}
}

func (s syncScope) matches(repo model.SkillRepo) bool {
	switch {
	case s.All:
		return true
	case s.ProjectID > 0:
		return repo.ProjectID == 0 || repo.ProjectID == s.ProjectID
	default:
		return repo.ProjectID == 0
	}
}

// TriggerGitSync runs a FULL sync (every repo, every project) immediately and
// blocks until it finishes.
// When a pass of the same scope is already in flight it waits for that one
// rather than starting a second concurrent pass (concurrent clones of the same
// repo would race on the checkout directory).
func TriggerGitSync() SyncResult {
	return syncNow(syncScope{All: true})
}

// TriggerGitSyncScoped syncs the global repositories plus the ones scoped to
// projectID. A non-positive id syncs the global repositories only.
func TriggerGitSyncScoped(projectID int64) SyncResult {
	return syncNow(syncScope{ProjectID: projectID})
}

// RescanFilesystem invalidates the injection cache and rescans every source
// WITHOUT any network IO — no git clone/pull. It is the "rescan now" action:
// a skill the user just dropped into a local directory appears immediately,
// without waiting on (or requiring reachability of) any git remote.
//
// It does not touch sync state (LastSyncAt/LastError) or per-repo errors:
// nothing was fetched, so the previous sync outcome is still the truth.
// Returns the number of skills discovered after the rescan.
func RescanFilesystem() int {
	Global().Invalidate()
	Global().ScanAll()
	return len(Global().All())
}

// syncNow performs one sync pass and returns its result.
func syncNow(scope syncScope) SyncResult {
	for {
		syncMu.Lock()
		if syncDone != nil {
			done := syncDone
			sameScope := syncScopeKey == scope.key()
			syncMu.Unlock()
			<-done
			if sameScope {
				syncMu.Lock()
				res := syncResult
				syncMu.Unlock()
				return res
			}
			// A pass over a different set of repos just finished; run ours so
			// its result actually covers what the caller asked for.
			continue
		}
		done := make(chan struct{})
		syncDone = done
		syncScopeKey = scope.key()
		syncMu.Unlock()

		result := doSync(scope)

		syncMu.Lock()
		syncResult = result
		syncDone = nil
		syncScopeKey = ""
		close(done)
		syncMu.Unlock()

		return result
	}
}

// doSync clones or pulls every repo in scope, then rescans all sources.
func doSync(scope syncScope) SyncResult {
	res := SyncResult{Errors: make(map[string]string)}

	repos := model.ConfigInstance.Skills.Repos
	for i := range repos {
		repo := repos[i]
		if repo.URL == "" || !scope.matches(repo) {
			continue
		}
		if _, err := EnsureRepo(repo); err != nil {
			slog.Warn("skill sync: repo failed", "url", repo.URL, "slug", repo.Slug,
				"project_id", repo.ProjectID, "error", err)
			res.Errors[repoSyncKey(repo)] = err.Error()
		}
	}

	Global().ScanAll()
	res.SkillCount = len(Global().All())
	recordSyncResult(res, scope)
	return res
}

// recordSyncResult persists the sync outcome so the settings page can show
// "last synced" / "last error" across restarts. The in-memory config is the
// source of truth; persistence is best-effort (a read-only config.yaml must not
// break syncing).
func recordSyncResult(res SyncResult, scope syncScope) {
	model.ConfigInstance.Skills.LastSyncAt = time.Now().Unix()
	model.ConfigInstance.Skills.LastError = firstError(res.Errors)
	// Per-repo errors are cleared each pass so a stale message cannot outlive
	// its fix — but only for repos the pass actually touched: a global-only
	// sync must not wipe a project repo's error it never retried.
	for i := range model.ConfigInstance.Skills.Repos {
		repo := &model.ConfigInstance.Skills.Repos[i]
		if !scope.matches(*repo) {
			continue
		}
		repo.LastError = ""
		if msg, ok := res.Errors[repoSyncKey(*repo)]; ok {
			repo.LastError = msg
		}
	}
	if persistSyncStateFn != nil {
		if err := persistSyncStateFn(res); err != nil {
			slog.Warn("skill sync: persisting sync state failed", "error", err)
		}
	}
}

// repoSyncKey identifies a repository in SyncResult.Errors. The same slug can
// exist in two scopes — the same URL added globally and for one project — and
// their checkouts are different directories, so the key must carry the scope.
func repoSyncKey(repo model.SkillRepo) string {
	if repo.ProjectID > 0 {
		return "p" + strconv.FormatInt(repo.ProjectID, 10) + "/" + repo.Slug
	}
	return repo.Slug
}

// firstError returns any one error message, or "" when the map is empty. Map
// iteration is unordered, so the result is only used for a coarse "did anything
// fail" display.
func firstError(errs map[string]string) string {
	for _, msg := range errs {
		return msg
	}
	return ""
}

// ResetSyncForTest clears worker state. For testing only.
func ResetSyncForTest() {
	syncMu.Lock()
	defer syncMu.Unlock()
	if syncCancel != nil {
		close(syncCancel)
	}
	syncCancel = nil
	syncDone = nil
	syncRunning = false
	syncResult = SyncResult{}
	syncScopeKey = ""
}
