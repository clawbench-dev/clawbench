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
)

// Manager owns the transient state of the loop: whether a pass is running, the
// serial apply lock, and the scheduler's stop channel. The durable state
// (progress, memories, managed skills) lives in the store.
type Manager struct {
	stateMu sync.Mutex
	running bool
	// passTotal / passDone are the pass in flight: how many sessions it took
	// on and how many it has finished. Read by StatusOf for the panel's
	// progress line; only meaningful while running.
	passTotal     int
	passDone      int
	passStartedAt time.Time
	// passProjectID is which project the pass in flight belongs to (0 = the
	// scheduled all-projects pass). The 停止 button is global, but the panel
	// showing it is per project: with this, a panel for another project can
	// say "a pass for project X is running" instead of offering to stop
	// something it does not own.
	passProjectID int64
	// passCancel stops the pass in flight (the panel's 停止 button). Nil when
	// nothing is running; installed together with `running` so a stop that
	// arrives right after the click still lands on the pass it meant.
	passCancel context.CancelFunc
	// userStopped records that the last cancellation was the user pressing
	// 停止 rather than the timeout running out. The two are reported
	// differently: a stop is a normal outcome ("processed so far stays"),
	// a timeout is a failure.
	userStopped bool
	stopCh      chan struct{}
	doneCh      chan struct{}
	nextRun     time.Time
}

var defaultManager = &Manager{}

// Default returns the process-wide manager.
func Default() *Manager { return defaultManager }

// StatusOf is the aggregate the dock badge and the panel header read.
func (m *Manager) StatusOf(projectID int64) Summary {
	state, _ := LoadRunState()
	managed, _ := ListManagedSkills(projectID)
	global, project := ListLiveMemory(projectID)
	out := Summary{
		Memories:      len(global) + len(project),
		Enabled:       model.ConfigInstance.SelfImprove.Enabled,
		LastRun:       state,
		ManagedSkills: len(managed),
		MaxSessions:   model.ConfigInstance.SelfImprove.MaxSessionsPerRun,
	}
	// The badge shows whether a model is available to run a pass at all: the
	// learning agent (the built-in one) is what the loop needs now.
	out.ModelConfigured = DefaultLearner() != nil
	if m := strings.TrimSpace(model.HelperModelModelFor(model.SummaryTaskSelfImprove)); m != "" {
		out.Model = m
	}
	m.stateMu.Lock()
	out.Running = m.running
	next := m.nextRun
	// The pass in flight is process-wide; only the project it belongs to (or
	// the scheduled all-projects pass) may stop it.
	if m.running {
		out.CanStop = m.passProjectID <= 0 || m.passProjectID == projectID
	}
	if m.running && m.passTotal > 0 {
		p := &RunProgress{Total: m.passTotal, Done: m.passDone}
		if !m.passStartedAt.IsZero() {
			t := m.passStartedAt
			p.StartedAt = &t
		}
		out.Progress = p
	}
	m.stateMu.Unlock()
	if !next.IsZero() {
		t := next
		out.NextRunAt = &t
	}
	// How much work is left and how much is done. A read failure is reported
	// as "unknown" rather than 0 — the panel drops the progress line instead
	// of claiming the backlog is empty.
	if src := DefaultSource(); src != nil {
		if c, err := src.Counts(projectID); err == nil {
			out.Pending = c.Pending
			out.Improved = c.Improved
			out.CountsKnown = true
		} else {
			slog.Debug("self-improve: count work failed", slog.String("err", err.Error()))
		}
	}
	return out
}

// AnalyzeSummary is what one on-demand pass over a single session produced.
type AnalyzeSummary struct {
	// Skills / Memory are how many changes the learning agent left behind. 0 is
	// a real answer: "this conversation taught nothing new".
	Skills int `json:"skills"`
	Memory int `json:"memory"`
	// Messages is how much the pass had to read. 0 means the session held
	// nothing the model could use — the UI must not read that as "this
	// conversation taught nothing new".
	Messages int `json:"-"`
	// Report is the agent's own closing words (what it changed, or "nothing to
	// save"), shown to the person who pressed the button.
	Report string `json:"report,omitempty"`
}

// AnalyzeOne runs one session through the learning agent, right now.
//
// This is the "总结经验" button on the chat Action Bar, not a pass over the
// archive: it reads exactly one session (running or archived, the stored
// messages are the snapshot — a reply still streaming is not part of it). It
// leaves no progress file behind, but on success it writes the ledger row so
// the nightly pass skips the session it has already summarized.
//
// It is the same agent the nightly pass uses (learnOne) on purpose: two entry
// points with their own rules is how the library would start disagreeing with
// itself.
//
// The pass lock is the same m.running flag: two learning runs at once would race
// on the same skill files.
func (m *Manager) AnalyzeOne(ctx context.Context, src SessionSource, session SourceSession) (AnalyzeSummary, error) {
	if !model.ConfigInstance.SelfImprove.Enabled {
		return AnalyzeSummary{}, ErrDisabled
	}
	if src == nil {
		return AnalyzeSummary{}, ErrNoSource
	}
	if DefaultLearner() == nil {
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

	// The manual path is bounded by the same max_duration as the nightly pass.
	timeout := 30 * time.Minute
	if d, err := time.ParseDuration(model.ConfigInstance.SelfImprove.MaxDuration); err == nil && d > 0 {
		timeout = d
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	out, err := learnOne(ctx, src, session, model.ConfigInstance.SelfImprove)
	if err != nil {
		return AnalyzeSummary{}, err
	}
	// Record the ledger row too: the nightly pass reads it to decide what is
	// still pending, and without it the same conversation would be handed to
	// the agent a second time tonight.
	if recErr := recordImprovementWithRetry(src, SessionImprovement{
		SessionID:     session.ID,
		ProjectID:     session.ProjectID,
		Proposed:      out.SkillsWritten + out.MemoryWritten,
		LastMessageID: out.LastMessageID,
		OK:            true,
		At:            time.Now(),
	}); recErr != nil {
		slog.Error("self-improve: record on-demand summary failed after retry",
			slog.String("session", session.ID), slog.String("err", recErr.Error()))
	}
	slog.Info("self-improve: session summarized on demand",
		slog.String("session", session.ID),
		slog.Int("skills", out.SkillsWritten),
		slog.Int("memory", out.MemoryWritten))
	return AnalyzeSummary{
		Skills:   out.SkillsWritten,
		Memory:   out.MemoryWritten,
		Messages: out.Messages,
		Report:   out.Report,
	}, nil
}

// recordImprovementWithRetry writes one ledger row, trying once more on failure.
func recordImprovementWithRetry(src SessionSource, rec SessionImprovement) error {
	err := src.RecordImprovement(rec)
	if err == nil {
		return nil
	}
	slog.Warn("self-improve: record improvement failed, retrying once",
		slog.String("session", rec.SessionID), slog.String("err", err.Error()))
	return src.RecordImprovement(rec)
}

// RunNow starts one pass in the background: apply the old backlog first (if
// configured), then walk this run's pending sessions.
//
// projectID <= 0 means every project. Order is fixed — old debt first — because
// mixing this pass's new suggestions with last pass's backlog makes the list
// impossible to reason about (design 9.4).
//
// limit is how many sessions THIS pass takes on (the run dialog's number);
// 0 or negative falls back to self_improve.max_sessions_per_run.
func (m *Manager) RunNow(projectID int64, limit int) error {
	return m.run(projectID, limit, false)
}

// StopPass cancels the pass in flight (the panel's 停止 button). What has
// already been processed keeps its ledger rows; the rest stays pending for the
// next pass. A stop is a normal outcome, not a failure.
//
// projectID scopes the stop to the pass it names: the running flag is
// process-wide, so a panel for project B must not silently kill a pass that
// belongs to project A. 0 means "whatever is running" (the scheduled
// all-projects pass). False when nothing was running, or when the pass in
// flight belongs to a different project — the caller reports "already
// finished" rather than pretending it stopped something.
func (m *Manager) StopPass(projectID int64) bool {
	m.stateMu.Lock()
	cancel := m.passCancel
	owner := m.passProjectID
	if cancel != nil && (projectID <= 0 || owner <= 0 || owner == projectID) {
		m.userStopped = true
	} else {
		cancel = nil
	}
	m.stateMu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

// run is the shared body. scheduled marks the pass that the wall clock
// triggered: only that one advances the next slot (see Start).
func (m *Manager) run(projectID int64, limit int, scheduled bool) error {
	m.stateMu.Lock()
	if m.running {
		m.stateMu.Unlock()
		return errors.New("整理正在进行中")
	}
	m.running = true
	m.userStopped = false
	ctx, cancel := context.WithCancel(context.Background())
	m.passCancel = cancel
	m.passProjectID = projectID
	m.stateMu.Unlock()

	go func() {
		defer cancel()
		defer func() {
			m.stateMu.Lock()
			m.running = false
			m.passCancel = nil
			m.passProjectID = 0
			m.stateMu.Unlock()
		}()
		cfg := model.ConfigInstance.SelfImprove
		timeout := 30 * time.Minute
		if d, err := time.ParseDuration(cfg.MaxDuration); err == nil && d > 0 {
			timeout = d
		}
		// Named passCtx/passCancel: the outer cancel() stops the pass on a user
		// 停止, this one only bounds it by max_duration. Reusing the names would
		// shadow the pair that StopPass holds.
		passCtx, passCancel := context.WithTimeout(ctx, timeout)
		defer passCancel()

		started := time.Now()
		// No "apply the backlog first" step any more: there is no backlog. Each
		// session the agent reads is written as it goes, so a pass is just the
		// pass (design §6).
		state := m.runPass(passCtx, projectID, limit, started)
		if scheduled {
			state.ScheduledAt = &started
		}
		_ = SaveRunState(state)
	}()
	return nil
}

// runStatus values saved in state.json and shown in the panel.
const (
	runStatusOK     = "ok"
	runStatusFailed = "failed"
)

// runPass walks the pending sessions one by one. One session failing is
// recorded in its progress file and skipped: a single bad conversation must not
// cost the whole night's pass (design 6.7).
//
// limit is how many sessions this pass takes on; <= 0 falls back to the
// configured max_sessions_per_run.
func (m *Manager) runPass(ctx context.Context, projectID int64, limit int, started time.Time) RunState {
	state := RunState{At: &started, Status: runStatusOK}
	// Remove whatever an earlier pass left behind: a pass that died between
	// exporting a transcript and deleting it leaves the session's full text
	// (secrets included) on disk. Cheap enough to do every time, and the only
	// place that can know those files are orphans (design §5.1).
	cleanupTranscripts()
	src := DefaultSource()
	if src == nil {
		state.Status = runStatusFailed
		state.Error = "没有可用的会话来源（数据库未就绪）"
		return state
	}
	if limit <= 0 {
		limit = model.ConfigInstance.SelfImprove.MaxSessionsPerRun
	}
	todo, err := pendingWork(src, projectID, limit)
	if err != nil {
		state.Status = runStatusFailed
		state.Error = err.Error()
		slog.Warn("self-improve: list sessions failed", slog.String("err", err.Error()))
		return state
	}
	// The pass in flight: how many sessions this one took on, and how many it
	// has finished. StatusOf reads these for 「正在整理 3 / 12」; cleared when
	// the pass ends so an idle panel never shows a stale bar.
	m.setPassProgressAt(len(todo), 0, started)
	defer m.setPassProgress(0, 0)
	for _, s := range todo {
		if ctx.Err() != nil {
			// Cancelled while idle between sessions. A user stop is NOT a
			// failure: what ran stands, the rest stays pending. A timeout
			// (WithTimeout on the same ctx) stays a failure.
			if m.wasUserStopped() {
				state.Stopped = true
			} else {
				state.Status = runStatusFailed
				state.Error = "整理超时，剩下的留到下次"
			}
			break
		}
		state.Sessions++
		prog := processSession(ctx, src, s, &state)
		// The ledger row is what makes the next pass skip this session: it
		// records "improved, and produced N items". Losing it means the agent
		// walks the same conversation again tomorrow, so a failure is retried
		// once and, if it still fails, logged loudly rather than whispered.
		recErr := recordImprovementWithRetry(src, SessionImprovement{
			SessionID:     prog.SessionID,
			ProjectID:     prog.ProjectID,
			Proposed:      prog.Proposed,
			LastMessageID: prog.LastMessageID,
			OK:            prog.OK,
			Error:         prog.Error,
			At:            prog.Processed,
		})
		if recErr != nil {
			slog.Error("self-improve: record improvement failed after retry; session will be reprocessed",
				slog.String("session", s.ID), slog.String("err", recErr.Error()))
		}
		m.bumpPassDone()
	}
	state.DurationMs = time.Since(started).Milliseconds()
	m.finalizePassState(ctx, &state)

	// Purge what was deleted long enough ago. One pass covers both halves:
	// a deleted memory and a deleted skill share the same retention window.
	if removed, err := PurgeExpiredDeletions(time.Now()); err != nil {
		slog.Warn("self-improve: purge deleted failed", slog.String("err", err.Error()))
	} else if removed > 0 {
		slog.Info("self-improve: purged deleted entries", slog.Int("count", removed))
	}

	return state
}

// finalizePassState settles the pass's outcome after the session loop.
//
// It exists as its own function for two reasons: the loop only notices a
// cancellation at the TOP of the next iteration, so a 停止 pressed during the
// LAST session would otherwise leave the pass looking like an ordinary
// ok/failed one; and keeping that check plus the two branches inside runPass
// pushed its cyclomatic complexity over the lint budget.
func (m *Manager) finalizePassState(ctx context.Context, state *RunState) {
	if !state.Stopped && ctx.Err() != nil && m.wasUserStopped() {
		state.Stopped = true
	}
	if state.Stopped {
		// A stop never reads as a failure, even when the sessions processed
		// before the stop all failed — the user ended it on purpose.
		state.Status = runStatusOK
		return
	}
	if state.Sessions > 0 && state.FailedSessions == state.Sessions {
		state.Status = runStatusFailed
		if state.Error == "" {
			state.Error = "这一批会话全部处理失败"
		}
	}
}

// pendingWork asks the source for the sessions that still have work: never
// improved, the last pass over them failed, or they got new messages after the
// last one recorded. The source returns them NEWEST first, so the conversation
// archived most recently is the one picked up first.
//
// The "already improved?" fact now lives in the database (the ledger table),
// which is what lets this be one query instead of a scan over per-session
// files: the source filters, and only the sessions with work come back.
func pendingWork(src SessionSource, projectID int64, limit int) ([]SourceSession, error) {
	if limit <= 0 {
		limit = 20
	}
	todo, err := src.ListPending(projectID, limit)
	if err != nil {
		return nil, err
	}
	if len(todo) > limit {
		todo = todo[:limit]
	}
	return todo, nil
}

// processSession reads one session, hands it to the learning agent, records
// its progress and adds to the pass totals. The returned progress is always
// saved by the caller, so a failure is never retried forever without a trace.
func processSession(ctx context.Context, src SessionSource, s SourceSession, state *RunState) SessionProgress {
	prog := SessionProgress{SessionID: s.ID, ProjectID: s.ProjectID, Processed: time.Now()}
	msgs, err := src.ReadMessages(s.ID)
	if len(msgs) > 0 {
		prog.LastMessageID = msgs[len(msgs)-1].ID
	}
	if err == nil {
		var out LearnOutcome
		out, err = learnOne(ctx, src, s, model.ConfigInstance.SelfImprove)
		prog.Proposed = out.SkillsWritten + out.MemoryWritten
		// The pass totals: what the agent actually wrote (the one-line summary
		// the panel shows).
		state.Suggestions += out.SkillsWritten + out.MemoryWritten
		state.Memories += out.MemoryWritten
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
	if err := m.run(0, 0, true); err != nil {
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
	m.nextRun = nextSlot(cfg, last, time.Now())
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

func timePtr(t time.Time) *time.Time { return &t }

// isRunning reports whether a pass is in flight (RunAllProjects waits on it).
func (m *Manager) isRunning() bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.running
}

// wasUserStopped reports whether the pass in flight was cancelled by the user's
// 停止 click (as opposed to the max_duration timeout). Read by runPass to
// decide whether an early exit is a normal outcome or a failure.
func (m *Manager) wasUserStopped() bool {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return m.userStopped
}

// setPassProgress records the size of the pass in flight and resets its
// counter. Called once when the pass knows how many sessions it took on, and
// again with zeros when it ends.
func (m *Manager) setPassProgress(total, done int) {
	m.setPassProgressAt(total, done, time.Time{})
}

// setPassProgressAt is setPassProgress with the pass's start time, so a panel
// that reloaded mid-pass can resume the stopwatch truthfully.
func (m *Manager) setPassProgressAt(total, done int, startedAt time.Time) {
	m.stateMu.Lock()
	m.passTotal = total
	m.passDone = done
	m.passStartedAt = startedAt
	m.stateMu.Unlock()
}

// bumpPassDone marks one more session finished. StatusOf reads it for the
// 「正在整理 3 / 12」 line.
func (m *Manager) bumpPassDone() {
	m.stateMu.Lock()
	m.passDone++
	m.stateMu.Unlock()
}

// nextSlot returns when the scheduler should next fire, given the persisted
// run state and the current time.
//
// Only a SCHEDULED pass may move the slot. A manual pass ("现在处理一遍") writes
// At but leaves ScheduledAt alone, so it can never push tonight's pass a day
// out; when no scheduled pass is on record the slot is the next occurrence of
// the configured wall-clock time from now. Falling back to At there would let
// exactly the manual run that ScheduledAt exists to ignore move the slot — a
// manual pass at 19:51 on the 15th put the 16th 03:00 slot a day out.
func nextSlot(cfg model.SelfImproveConfig, last RunState, now time.Time) time.Time {
	next := nextRunTime(cfg, last.ScheduledAt, now)
	if next.Before(now) {
		if cfg.CatchUp {
			return now
		}
		// Catch-up off means "missed runs are skipped", not "run as soon as
		// the process starts". Walk forward to the first future slot.
		for next.Before(now) {
			prev := next
			next = nextRunTime(cfg, &prev, now)
		}
	}
	return next
}

// nextRunTime computes the next scheduled pass.
//
// With a previous scheduled run it is "last run + interval", snapped to the
// configured wall-clock time on that day. Without one it is the next occurrence
// of that time. Kept pure so it can be tested without waiting for a ticker.
//
// A day-or-longer interval is a wall-clock cadence ("每天 03:00"), so the slot
// is anchored on the HH:MM that the previous run consumed, not on the exact
// instant it started: the ticker fires up to 30s late, and a pass that started
// at 03:00:15 used to make "tomorrow 03:00" look already past and skip a whole
// day. A catch-up run at 09:00 consumed today's 03:00 slot too, so the next one
// is tomorrow 03:00 rather than the day after.
func nextRunTime(cfg model.SelfImproveConfig, lastAt *time.Time, now time.Time) time.Time {
	hour, minute := 3, 0
	if h, m, ok := parseClock(cfg.At); ok {
		hour, minute = h, m
	}
	interval := 24 * time.Hour
	if d, err := time.ParseDuration(cfg.Interval); err == nil && d >= time.Hour {
		interval = d
	}
	// A sub-day interval is "every N hours", not "once a day at HH:MM": snapping
	// it to the wall clock would silently turn 12h into 24h.
	if interval < 24*time.Hour {
		if lastAt == nil {
			return now
		}
		return lastAt.Add(interval)
	}
	// Not a whole number of days (36h, say): keep the old "add the interval,
	// then snap forward to the wall clock" reading.
	if interval%(24*time.Hour) != 0 {
		base := now
		if lastAt != nil {
			base = lastAt.Add(interval)
		}
		candidate := time.Date(base.Year(), base.Month(), base.Day(), hour, minute, 0, 0, base.Location())
		if candidate.Before(base) {
			candidate = candidate.AddDate(0, 0, 1)
		}
		return candidate
	}
	days := int(interval / (24 * time.Hour))
	anchor := now
	if lastAt != nil {
		anchor = *lastAt
	}
	// The slot this anchor consumed: the most recent HH:MM at or before it.
	slot := time.Date(anchor.Year(), anchor.Month(), anchor.Day(), hour, minute, 0, 0, anchor.Location())
	if slot.After(anchor) {
		slot = slot.AddDate(0, 0, -1)
	}
	next := slot.AddDate(0, 0, days)
	return next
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
