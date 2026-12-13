package selfimprove

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/skill"
)

// Manager owns the transient state of the loop: whether a pass is running, the
// serial apply lock, and the scheduler's stop channel. The durable state
// (suggestions, drafts, snapshots) lives in the store.
type Manager struct {
	// applyMu serializes writes. Never hold it while waiting on a model call
	// from another path; only ApplyAgreed takes it.
	applyMu sync.Mutex

	stateMu sync.Mutex
	running bool
	stopCh  chan struct{}
	doneCh  chan struct{}
	nextRun time.Time
}

var defaultManager = &Manager{}

// Default returns the process-wide manager.
func Default() *Manager { return defaultManager }

// StatusOf is the aggregate the dock badge and the panel header read.
func (m *Manager) StatusOf(projectID int64) Summary {
	counts, _ := CountSuggestions(projectID)
	state, _ := LoadRunState()
	_, modelName := summarizerFactory()
	managed, _ := ListManagedSkills(projectID)
	out := Summary{
		Enabled:         model.ConfigInstance.SelfImprove.Enabled,
		Pending:         counts[StatusPending],
		Agreed:          counts[StatusAgreed],
		Rejected:        counts[StatusRejected],
		LastRun:         state,
		ModelConfigured: modelName != "",
		Model:           modelName,
		ManagedSkills:   len(managed),
	}
	m.stateMu.Lock()
	out.Running = m.running
	next := m.nextRun
	m.stateMu.Unlock()
	if !next.IsZero() {
		t := next
		out.NextRunAt = &t
	}
	return out
}

// Decide applies one user decision, enforcing the state machine. Invalid
// transitions are errors, not silent no-ops: a double click on "accept" must
// not create a second agreement.
func (m *Manager) Decide(id, decision string) (Suggestion, error) {
	sg, ok, err := GetSuggestion(id)
	if err != nil {
		return Suggestion{}, err
	}
	if !ok {
		return Suggestion{}, errors.New("这条建议不存在")
	}
	now := time.Now()
	switch decision {
	case "accept":
		if sg.Status != StatusPending {
			return sg, errors.New("只有待审的建议可以采纳")
		}
		sg.Status = StatusAgreed
		sg.DecidedAt = &now
	case "reject":
		if sg.Status != StatusPending {
			return sg, errors.New("只有待审的建议可以拒绝")
		}
		sg.Status = StatusRejected
		sg.DecidedAt = &now
		if sg.Confidence == ConfidenceGuess {
			sg.RejectReason = "没有证据，只是它自己推断的"
		} else {
			sg.RejectReason = "你手动拒绝的"
		}
	case "unreject":
		if sg.Status != StatusRejected {
			return sg, errors.New("只有已拒绝的建议可以撤回")
		}
		sg.Status = StatusAgreed
		sg.RejectReason = ""
		sg.DecidedAt = &now
	case "delete":
		if sg.Status != StatusRejected {
			return sg, errors.New("只有已拒绝的建议可以永久删除")
		}
		return sg, DeleteSuggestion(id)
	case "cancel":
		if sg.Status != StatusAgreed {
			return sg, errors.New("只有已同意的建议可以取消采纳")
		}
		sg.Status = StatusPending
		sg.DecidedAt = nil
		sg.Error = ""
	default:
		return sg, errors.New("未知的操作")
	}
	if err := SaveSuggestion(sg); err != nil {
		return sg, err
	}
	_ = PruneRejected(model.ConfigInstance.SelfImprove.RejectedKeep)
	return sg, nil
}

// Apply writes the agreed backlog for one project. It returns how many landed
// and the per-record failures.
func (m *Manager) Apply(ctx context.Context, projectID int64) (int, []ApplyFailure) {
	return ApplyAgreed(ctx, projectID)
}

// RunNow starts one pass in the background: apply the old backlog first (if
// configured), then analyze this period's drafts. Order is fixed: mixing the
// new suggestions with last pass's backlog makes the list impossible to reason
// about (design 3.5c).
func (m *Manager) RunNow(projectID int64) error {
	m.stateMu.Lock()
	if m.running {
		m.stateMu.Unlock()
		return errors.New("整理正在进行中")
	}
	m.running = true
	m.stateMu.Unlock()

	go func() {
		defer func() {
			m.stateMu.Lock()
			m.running = false
			m.stateMu.Unlock()
		}()
		cfg := model.ConfigInstance.SelfImprove
		timeout := 30 * time.Minute
		if d, err := time.ParseDuration(cfg.MaxDuration); err == nil && d > 0 {
			timeout = d
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		started := time.Now()
		applied := 0
		created := 0
		var runErr error
		if cfg.ApplyOnTimer {
			applied, _ = m.Apply(ctx, projectID)
		}
		created, runErr = AnalyzeProject(ctx, projectID)
		state := RunState{
			At:          &started,
			Status:      "ok",
			Suggestions: created,
			Applied:     applied,
			DurationMs:  time.Since(started).Milliseconds(),
		}
		if runErr != nil {
			state.Status = "failed"
			state.Error = runErr.Error()
			slog.Warn("self-improve: pass failed", slog.String("err", runErr.Error()))
		}
		_ = SaveRunState(state)
	}()
	return nil
}

// RunAllProjects is the scheduled entry point: it walks every project that has
// drafts and runs the same apply-then-analyze pass.
func (m *Manager) RunAllProjects() {
	// Project 0 is always included: a global-scope suggestion can be accepted
	// without any new draft, and the timer is the only thing that would ever
	// write it. Without this, "agreed but never applied" would be permanent for
	// global skills on an idle install.
	projects := append([]int64{0}, draftProjectIDs()...)
	for _, id := range projects {
		if err := m.RunNow(id); err != nil {
			slog.Info("self-improve: skip project", slog.Int64("project", id), slog.String("err", err.Error()))
			continue
		}
		// RunNow is async; wait for it before starting the next project so two
		// projects cannot run two model passes at once.
		for {
			m.stateMu.Lock()
			running := m.running
			m.stateMu.Unlock()
			if !running {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
}

// Start (re)arms the scheduler. Idempotent: a config reload stops the old loop
// before starting a new one.
func (m *Manager) Start() {
	m.Stop()
	cfg := model.ConfigInstance.SelfImprove
	if !cfg.Enabled {
		return
	}
	m.stateMu.Lock()
	m.stopCh = make(chan struct{})
	m.doneCh = make(chan struct{})
	stop := m.stopCh
	done := m.doneCh
	last, _ := LoadRunState()
	now := time.Now()
	next := nextRunTime(cfg, last.At, now)
	if next.Before(now) {
		if cfg.CatchUp {
			next = now
		} else {
			// Catch-up off means "missed runs are skipped", not "run as soon as
			// the process starts". Walk forward to the first future slot.
			for next.Before(now) {
				prev := next
				next = nextRunTime(cfg, &prev, now)
			}
		}
	}
	m.nextRun = next
	m.stateMu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-ticker.C:
				m.stateMu.Lock()
				due := !m.nextRun.IsZero() && !now.Before(m.nextRun)
				m.stateMu.Unlock()
				if !due {
					continue
				}
				m.RunAllProjects()
				m.stateMu.Lock()
				m.nextRun = nextRunTime(model.ConfigInstance.SelfImprove, timePtr(time.Now()), time.Now())
				m.stateMu.Unlock()
			}
		}
	}()
}

// Stop halts the scheduler loop. Safe to call when not running.
func (m *Manager) Stop() {
	m.stateMu.Lock()
	stop := m.stopCh
	m.stopCh = nil
	m.doneCh = nil
	m.nextRun = time.Time{}
	m.stateMu.Unlock()
	if stop == nil {
		return
	}
	// Do NOT wait for the loop to exit: it may be inside a 30-minute pass, and
	// Stop runs on the config-PATCH path. Waiting would hang the settings save
	// (and the disable switch) until the pass finished. The loop exits at its
	// next select; `running` already prevents a second pass from overlapping.
	close(stop)
}

// RecoverWriting repairs records left in "writing" by a crash.
func (m *Manager) RecoverWriting() {
	if err := RecoverWriting(); err != nil {
		slog.Warn("self-improve: failed to recover writing records", slog.String("err", err.Error()))
	}
}

func timePtr(t time.Time) *time.Time { return &t }

// nextRunTime computes the next scheduled pass.
//
// With a previous run it is "last run + interval", snapped to the configured
// wall-clock time on that day. Without one it is the next occurrence of that
// time. Kept pure so it can be tested without waiting for a ticker.
func nextRunTime(cfg model.SelfImproveConfig, lastAt *time.Time, now time.Time) time.Time {
	hour, minute := 3, 0
	if h, m, ok := parseClock(cfg.At); ok {
		hour, minute = h, m
	}
	interval := 24 * time.Hour
	if d, err := time.ParseDuration(cfg.Interval); err == nil && d >= time.Hour {
		interval = d
	}
	base := now
	if lastAt != nil {
		base = lastAt.Add(interval)
	}
	// A sub-day interval is "every N hours", not "once a day at HH:MM": snapping
	// it to the wall clock would silently turn 12h into 24h.
	if interval < 24*time.Hour {
		return base
	}
	candidate := time.Date(base.Year(), base.Month(), base.Day(), hour, minute, 0, 0, base.Location())
	if candidate.Before(base) {
		candidate = candidate.AddDate(0, 0, 1)
	}
	if lastAt == nil && candidate.Before(now) {
		candidate = candidate.AddDate(0, 0, 1)
	}
	return candidate
}

func parseClock(s string) (int, int, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, false
	}
	return h, m, true
}

// History returns the skill-grouped timeline: each managed skill with its
// versions, newest first. Skills with no versions are omitted — the tab is a
// history, not a skill list.
func (m *Manager) History(projectID int64) []HistorySkill {
	skills, err := ListManagedSkills(projectID)
	if err != nil {
		return nil
	}
	out := make([]HistorySkill, 0, len(skills))
	for _, s := range skills {
		versions, _ := ListVersions(s.Scope, s.ProjectID, s.Name)
		if len(versions) == 0 {
			continue
		}
		views := make([]VersionView, 0, len(versions))
		for i, v := range versions {
			views = append(views, VersionView{
				ID:           v.ID,
				At:           v.At,
				Summary:      v.Summary,
				Kind:         v.Kind,
				SuggestionID: v.SuggestionID,
				Current:      i == 0,
			})
		}
		out = append(out, HistorySkill{
			Name:      s.Name,
			Scope:     s.Scope,
			ProjectID: s.ProjectID,
			Path:      s.Path,
			LatestAt:  versions[0].At,
			Versions:  views,
		})
	}
	return out
}

// VersionDetail returns one version, its previous version and the line diff
// between them. The diff direction is "previous -> this version": green means
// "this version added", red means "this version removed".
func (m *Manager) VersionDetail(projectID int64, skillName, versionID string) (VersionDetail, error) {
	scope, pid, err := locateManagedSkill(projectID, skillName)
	if err != nil {
		return VersionDetail{}, err
	}
	v, content, err := ReadVersion(scope, pid, skillName, versionID)
	if err != nil {
		return VersionDetail{}, err
	}
	out := VersionDetail{Version: v, Content: content}
	if prev, ok := PreviousVersion(scope, pid, skillName, versionID); ok {
		_, prevContent, err := ReadVersion(scope, pid, skillName, prev.ID)
		if err == nil {
			out.PreviousVersion = &prev
			out.PreviousContent = prevContent
			out.Diff = DiffLines(prevContent, content)
		}
	}
	return out, nil
}

// RevertSkill restores a whole skill to a past version.
func (m *Manager) RevertSkill(projectID int64, skillName, versionID string) error {
	scope, pid, err := locateManagedSkill(projectID, skillName)
	if err != nil {
		return err
	}
	if _, err := Revert(scope, pid, skillName, versionID); err != nil {
		return err
	}
	skill.Global().Invalidate()
	return nil
}

// locateManagedSkill finds which scope owns a skill name. A project-scoped
// skill wins over a global one with the same name (the project one is the more
// specific record, and the injected table dedupes the same way).
func locateManagedSkill(projectID int64, name string) (Scope, int64, error) {
	if projectID > 0 {
		if _, _, err := ReadManagedSkill(ScopeProject, projectID, name); err == nil {
			return ScopeProject, projectID, nil
		}
	}
	if _, _, err := ReadManagedSkill(ScopeGlobal, 0, name); err == nil {
		return ScopeGlobal, 0, nil
	}
	return "", 0, errors.New("找不到这个技能")
}
