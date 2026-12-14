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
// (suggestions, progress, memories, snapshots) lives in the store.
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
	pendingMemory, pendingSkill := 0, 0
	for _, sg := range mustListSuggestions(projectID, StatusPending) {
		if sg.Type == SuggestionMemory {
			pendingMemory++
		} else {
			pendingSkill++
		}
	}
	global, project := ListLiveMemory(projectID)
	out := Summary{
		PendingMemory:   pendingMemory,
		PendingSkill:    pendingSkill,
		Memories:        len(global) + len(project),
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

// AnalyzeSummary is what one on-demand pass over a single session produced.
type AnalyzeSummary struct {
	// Suggestions is how many records entered the review queue (skills +
	// memories). 0 is a real answer: "this conversation taught nothing new".
	Suggestions int `json:"suggestions"`
	Skills      int `json:"skills"`
	Memory      int `json:"memory"`
	// Confirmed counts memories whose metadata was bumped. It is metadata only
	// and deliberately does not consume the per-session budget.
	Confirmed int `json:"confirmed"`
	// Messages is how much the pass had to read. 0 means the session held
	// nothing the model could use (or the model was never called) — the UI must
	// not read that as "this conversation taught nothing new".
	Messages int `json:"-"`
}

// AnalyzeOne turns one session the user picked into queue records, right now.
//
// This is the "总结经验" button on the chat Action Bar, not a pass over the
// archive: it reads exactly one session (running or archived, the stored
// messages are the snapshot — a reply still streaming is not part of it) and
// leaves no progress file behind, so the nightly pass has not "seen" it.
//
// It shares the nightly path on purpose — AnalyzeSession owns validation,
// dedupe, the budget and the evidence rules, and a second entry point with its
// own rules is how the queue would start disagreeing with itself.
//
// The pass lock is the same m.running flag: two analysis calls at once would
// race on the queue's dedupe state (both would miss the other's new record and
// queue the same rule twice).
func (m *Manager) AnalyzeOne(ctx context.Context, src SessionSource, session SourceSession) (AnalyzeSummary, error) {
	if !model.ConfigInstance.SelfImprove.Enabled {
		return AnalyzeSummary{}, ErrDisabled
	}
	if src == nil {
		return AnalyzeSummary{}, ErrNoSource
	}
	if s, _ := summarizerFactory(); s == nil {
		return AnalyzeSummary{}, errNoModel
	}
	m.stateMu.Lock()
	if m.running {
		m.stateMu.Unlock()
		return AnalyzeSummary{}, ErrBusy
	}
	m.running = true
	m.stateMu.Unlock()
	defer func() {
		m.stateMu.Lock()
		m.running = false
		m.stateMu.Unlock()
	}()

	// The manual path is bounded by the same max_duration as the nightly pass;
	// one session is a single model call, far inside that.
	timeout := 30 * time.Minute
	if d, err := time.ParseDuration(model.ConfigInstance.SelfImprove.MaxDuration); err == nil && d > 0 {
		timeout = d
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	res, err := AnalyzeSession(ctx, src, session)
	if err != nil {
		return AnalyzeSummary{}, err
	}
	slog.Info("self-improve: session summarized on demand",
		slog.String("session", session.ID),
		slog.Int("suggestions", res.Skills+res.Memory),
		slog.Int("skills", res.Skills),
		slog.Int("memory", res.Memory),
		slog.Int("confirmed", res.Confirmed))
	return AnalyzeSummary{
		Suggestions: res.Skills + res.Memory,
		Skills:      res.Skills,
		Memory:      res.Memory,
		Confirmed:   res.Confirmed,
		Messages:    res.Messages,
	}, nil
}

// RunNow starts one pass in the background: apply the old backlog first (if
// configured), then walk this run's pending sessions.
//
// projectID <= 0 means every project. Order is fixed — old debt first — because
// mixing this pass's new suggestions with last pass's backlog makes the list
// impossible to reason about (design 9.4).
func (m *Manager) RunNow(projectID int64) error {
	return m.run(projectID, false)
}

// run is the shared body. scheduled marks the pass that the wall clock
// triggered: only that one advances the next slot (see Start).
func (m *Manager) run(projectID int64, scheduled bool) error {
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
		if cfg.ApplyOnTimer {
			applied, _ = m.Apply(ctx, projectID)
		}
		state := m.runPass(ctx, projectID, started)
		state.Applied = applied
		if scheduled {
			state.ScheduledAt = &started
		}
		_ = SaveRunState(state)
	}()
	return nil
}

// runStatus values saved in state.json and shown in the panel.
const (
	runStatusOK      = "ok"
	runStatusFailed  = "failed"
	runStatusRunning = "running"
	runStatusNever   = "never"
)

// runPass walks the pending sessions one by one. One session failing is
// recorded in its progress file and skipped: a single bad conversation must not
// cost the whole night's pass (design 6.7).
func (m *Manager) runPass(ctx context.Context, projectID int64, started time.Time) RunState {
	state := RunState{At: &started, Status: runStatusOK}
	src := DefaultSource()
	if src == nil {
		state.Status = runStatusFailed
		state.Error = "没有可用的会话来源（数据库未就绪）"
		return state
	}
	cfg := model.ConfigInstance.SelfImprove
	todo, err := pendingWork(src, projectID, cfg.MaxSessionsPerRun)
	if err != nil {
		state.Status = runStatusFailed
		state.Error = err.Error()
		slog.Warn("self-improve: list sessions failed", slog.String("err", err.Error()))
		return state
	}
	for _, s := range todo {
		if ctx.Err() != nil {
			state.Status = runStatusFailed
			state.Error = "整理超时，剩下的留到下次"
			break
		}
		state.Sessions++
		prog := processSession(ctx, src, s, &state)
		if saveErr := SaveProgress(prog); saveErr != nil {
			slog.Warn("self-improve: save progress failed",
				slog.String("session", s.ID), slog.String("err", saveErr.Error()))
		}
	}
	if state.Sessions > 0 && state.FailedSessions == state.Sessions {
		state.Status = runStatusFailed
		if state.Error == "" {
			state.Error = "这一批会话全部处理失败"
		}
	}
	state.DurationMs = time.Since(started).Milliseconds()

	// Weekly checkup rides on the same pass (design 8.8): at most once per
	// MemoryCheckupDays, even when tonight had no sessions. RunAndSaveCheckup
	// stamps the time, which is what makes CheckupDue false tomorrow; it never
	// fails the pass.
	now := time.Now()
	if CheckupDue(now) {
		if rep, err := RunAndSaveCheckup(projectID, now); err == nil && rep != nil {
			slog.Info("self-improve: memory checkup",
				slog.Int("stale", len(rep.Stale)),
				slog.Int("mergeHints", len(rep.MergeHints)),
				slog.Int("promoteHints", len(rep.PromoteHints)))
		}
	}
	return state
}

// pendingWork lists the sessions this pass should read: never processed, failed
// last time (retry), or with messages past the recorded cursor. The cap is
// applied here, after filtering.
//
// The source orders by retention deadline (oldest first) and cannot filter by
// "already processed": that fact lives in our own progress files, not in the
// database, so ListPending always returns the same oldest rows. A small
// overscan would starve every later session forever once the oldest ones are
// done (the first 100 are all processed -> nothing left to do). So ask for a
// window big enough to reach past the processed backlog — a few thousand small
// json reads a night is cheap next to one model call.
func pendingWork(src SessionSource, projectID int64, limit int) ([]SourceSession, error) {
	if limit <= 0 {
		limit = 20
	}
	overscan := limit * 20
	if overscan < 2000 {
		overscan = 2000
	}
	if overscan > maxPendingScan {
		overscan = maxPendingScan
	}
	sessions, err := src.ListPending(projectID, overscan)
	if err != nil {
		return nil, err
	}
	if len(sessions) >= overscan {
		// The backlog is larger than one scan: processed sessions at the head
		// of the list may still hide unprocessed ones past the window.
		slog.Info("self-improve: pending window is full, older sessions may be skipped this pass",
			slog.Int("scanned", len(sessions)), slog.Int("window", overscan))
	}
	var todo []SourceSession
	for _, s := range sessions {
		if hasNewWork(src, s.ID) {
			todo = append(todo, s)
		}
	}
	if len(todo) > limit {
		todo = todo[:limit]
	}
	return todo, nil
}

// maxPendingScan bounds the per-pass scan. It is far above any plausible
// archived-session backlog on a single install; past it the pass would spend
// more time reading progress files than analyzing.
const maxPendingScan = 5000

// hasNewWork reports whether a session is unprocessed, failed before, or got
// messages after its cursor.
func hasNewWork(src SessionSource, sessionID string) bool {
	prog, ok, _ := LoadProgress(sessionID)
	if !ok || !prog.OK {
		return true
	}
	msgs, err := src.ReadMessages(sessionID)
	if err != nil || len(msgs) == 0 {
		return false
	}
	return msgs[len(msgs)-1].ID > prog.LastMessageID
}

// processSession reads and analyzes one session, records its progress and adds
// to the pass totals. The returned progress is always saved by the caller, so a
// failure is never retried forever without a trace.
func processSession(ctx context.Context, src SessionSource, s SourceSession, state *RunState) SessionProgress {
	prog := SessionProgress{SessionID: s.ID, ProjectID: s.ProjectID, Processed: time.Now()}
	msgs, err := src.ReadMessages(s.ID)
	if len(msgs) > 0 {
		prog.LastMessageID = msgs[len(msgs)-1].ID
	}
	prog.Messages = len(msgs)
	if err == nil {
		var res SessionResult
		res, err = AnalyzeSession(ctx, src, s)
		prog.Proposed = res.Memory + res.Skills
		prog.Memory = res.Memory
		prog.Skills = res.Skills
		prog.Confirmed = res.Confirmed
		prog.Dropped = res.Dropped
		// Suggestions is the TOTAL the user has to review; Memories is the
		// memory subset, shown separately. Counting only skills here made the
		// panel say "3 suggestions" while six cards sat in the queue.
		state.Suggestions += res.Skills + res.Memory
		state.Memories += res.Memory
	}
	prog.OK = err == nil
	if err != nil {
		prog.Error = err.Error()
		state.FailedSessions++
		slog.Info("self-improve: session skipped",
			slog.String("session", s.ID), slog.String("err", err.Error()))
	}
	return prog
}

// RunAllProjects is the scheduled entry point.
func (m *Manager) RunAllProjects() {
	if err := m.run(0, true); err != nil {
		slog.Info("self-improve: scheduled pass skipped", slog.String("err", err.Error()))
		return
	}
	// RunNow is async; wait for it so the scheduler computes the next slot only
	// after this pass really finished.
	for m.isRunning() {
		time.Sleep(500 * time.Millisecond)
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
	anchor := last.ScheduledAt
	if anchor == nil {
		// Installs from before ScheduledAt existed only have At; using it once is
		// better than skipping a day after the upgrade.
		anchor = last.At
	}
	now := time.Now()
	next := nextRunTime(cfg, anchor, now)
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

// isRunning reports whether a pass is in flight (RunAllProjects waits on it).
func (m *Manager) isRunning() bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.running
}

func mustListSuggestions(projectID int64, status Status) []Suggestion {
	list, _ := ListSuggestions(projectID, status)
	return list
}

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
