package providerusage

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"sync"
	"time"

	"clawbench/internal/store"
	"clawbench/internal/ws"
)

// NotifyFunc is called when a monitor window crosses the warning threshold or
// becomes exhausted. Wired by the stats plugin to the notification center.
type NotifyFunc func(monitor *Monitor, stage, title, body string, snap *Snapshot)

var (
	notifyMu   sync.RWMutex
	notifyFunc NotifyFunc
)

// SetNotifyFunc installs the notification hook. Passing nil disables it.
func SetNotifyFunc(fn NotifyFunc) {
	notifyMu.Lock()
	notifyFunc = fn
	notifyMu.Unlock()
}

func emitNotify(m *Monitor, stage, title, body string, snap *Snapshot) {
	notifyMu.RLock()
	fn := notifyFunc
	notifyMu.RUnlock()
	if fn != nil {
		fn(m, stage, title, body, snap)
	}
}

type manager struct {
	mu        sync.Mutex
	snapshots map[int64]*Snapshot
	lastFetch map[int64]time.Time
	running   map[int64]bool
	cancel    context.CancelFunc
	started   bool
}

var defaultManager = &manager{
	snapshots: map[int64]*Snapshot{},
	lastFetch: map[int64]time.Time{},
	running:   map[int64]bool{},
}

// Start begins the background refresh loop. Idempotent.
func Start() {
	defaultManager.start()
}

// Stop stops the background refresh loop. Idempotent.
func Stop() {
	defaultManager.stop()
}

func (m *manager) start() {
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.started = true
	m.mu.Unlock()

	go m.loop(ctx)
}

func (m *manager) stop() {
	m.mu.Lock()
	if !m.started {
		m.mu.Unlock()
		return
	}
	cancel := m.cancel
	m.cancel = nil
	m.started = false
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (m *manager) loop(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	m.tick(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.tick(ctx)
		}
	}
}

func (m *manager) tick(ctx context.Context) {
	if !store.DBReady() {
		return
	}
	monitors, err := ListMonitors()
	if err != nil {
		slog.Warn("providerusage: list monitors failed", "err", err)
		return
	}
	now := time.Now()
	alive := map[int64]bool{}
	for _, mon := range monitors {
		alive[mon.ID] = true
		if !mon.Enabled {
			continue
		}
		m.mu.Lock()
		running := m.running[mon.ID]
		last := m.lastFetch[mon.ID]
		m.mu.Unlock()
		if running {
			continue
		}
		interval := time.Duration(mon.IntervalSeconds) * time.Second
		if interval <= 0 {
			interval = DefaultIntervalSeconds * time.Second
		}
		if !last.IsZero() && now.Sub(last) < interval {
			continue
		}
		m.launchRefresh(ctx, *mon)
	}
	// Drop cached snapshots of monitors that no longer exist.
	m.mu.Lock()
	for id := range m.snapshots {
		if !alive[id] {
			delete(m.snapshots, id)
			delete(m.lastFetch, id)
		}
	}
	m.mu.Unlock()
}

func (m *manager) launchRefresh(ctx context.Context, mon Monitor) {
	m.mu.Lock()
	if m.running[mon.ID] {
		m.mu.Unlock()
		return
	}
	m.running[mon.ID] = true
	m.mu.Unlock()
	go func() {
		defer func() {
			m.mu.Lock()
			delete(m.running, mon.ID)
			m.mu.Unlock()
		}()
		_, _ = m.refresh(ctx, mon)
	}()
}

func (m *manager) refresh(ctx context.Context, mon Monitor) (*Snapshot, error) {
	m.mu.Lock()
	m.lastFetch[mon.ID] = time.Now()
	prev := m.snapshots[mon.ID]
	m.mu.Unlock()

	snap, err := runOne(ctx, mon)
	now := time.Now().UTC().Format(time.RFC3339)
	if err != nil {
		if prev != nil {
			cp := cloneSnapshot(prev)
			cp.Stale = true
			cp.Error = err.Error()
			snap = cp
		} else {
			snap = &Snapshot{
				MonitorID: mon.ID,
				FetchedAt: now,
				Error:     err.Error(),
				Windows:   NewEmptyWindows(),
			}
		}
	} else {
		snap.MonitorID = mon.ID
		if snap.FetchedAt == "" {
			snap.FetchedAt = now
		}
		snap.Stale = false
		snap.Error = ""
	}

	m.mu.Lock()
	m.snapshots[mon.ID] = cloneSnapshot(snap)
	m.mu.Unlock()

	broadcastSnapshot(snap)
	if err == nil {
		checkNotifications(&mon, snap)
	}
	return snap, err
}

// RefreshMonitor runs one monitor immediately and returns its view.
func RefreshMonitor(ctx context.Context, id int64) (*MonitorView, error) {
	mon, err := GetMonitor(id)
	if err != nil {
		return nil, err
	}
	m := defaultManager
	m.mu.Lock()
	m.running[id] = true
	m.mu.Unlock()
	snap, runErr := m.refresh(ctx, *mon)
	m.mu.Lock()
	delete(m.running, id)
	m.mu.Unlock()
	view := &MonitorView{Monitor: *mon, Snapshot: cloneSnapshot(snap)}
	if runErr != nil && snap == nil {
		return view, runErr
	}
	return view, nil
}

// RequestRefresh triggers an asynchronous refresh (used after create/update).
func RequestRefresh(id int64) {
	if !store.DBReady() {
		return
	}
	mon, err := GetMonitor(id)
	if err != nil || !mon.Enabled {
		return
	}
	defaultManager.launchRefresh(context.Background(), *mon)
}

// RemoveSnapshot drops cached state for a deleted/disabled monitor.
func RemoveSnapshot(id int64) {
	defaultManager.mu.Lock()
	delete(defaultManager.snapshots, id)
	delete(defaultManager.lastFetch, id)
	defaultManager.mu.Unlock()
}

// Invalidate forces the next tick to refresh this monitor.
func Invalidate(id int64) {
	defaultManager.mu.Lock()
	delete(defaultManager.lastFetch, id)
	defaultManager.mu.Unlock()
}

// ListViews returns every monitor with its latest cached snapshot.
func ListViews() ([]*MonitorView, error) {
	monitors, err := ListMonitors()
	if err != nil {
		return nil, err
	}
	defaultManager.mu.Lock()
	defer defaultManager.mu.Unlock()
	out := make([]*MonitorView, 0, len(monitors))
	for _, mon := range monitors {
		var snap *Snapshot
		if s := defaultManager.snapshots[mon.ID]; s != nil {
			snap = cloneSnapshot(s)
		}
		out = append(out, &MonitorView{Monitor: *mon, Snapshot: snap})
	}
	return out, nil
}

// GetView returns one monitor with its cached snapshot.
func GetView(id int64) (*MonitorView, error) {
	mon, err := GetMonitor(id)
	if err != nil {
		return nil, err
	}
	defaultManager.mu.Lock()
	var snap *Snapshot
	if s := defaultManager.snapshots[id]; s != nil {
		snap = cloneSnapshot(s)
	}
	defaultManager.mu.Unlock()
	return &MonitorView{Monitor: *mon, Snapshot: snap}, nil
}

func cloneSnapshot(s *Snapshot) *Snapshot {
	if s == nil {
		return nil
	}
	cp := *s
	if s.Windows != nil {
		cp.Windows = make(map[string]*Window, len(s.Windows))
		for k, v := range s.Windows {
			cp.Windows[k] = cloneWindow(v)
		}
	}
	if s.Extras != nil {
		cp.Extras = make([]*Window, len(s.Extras))
		for i, v := range s.Extras {
			cp.Extras[i] = cloneWindow(v)
		}
	}
	if s.Balances != nil {
		cp.Balances = make([]*Window, len(s.Balances))
		for i, v := range s.Balances {
			cp.Balances[i] = cloneWindow(v)
		}
	}
	return &cp
}

func cloneWindow(w *Window) *Window {
	if w == nil {
		return nil
	}
	cp := *w
	if w.UsedPercent != nil {
		v := *w.UsedPercent
		cp.UsedPercent = &v
	}
	if w.Used != nil {
		v := *w.Used
		cp.Used = &v
	}
	if w.Limit != nil {
		v := *w.Limit
		cp.Limit = &v
	}
	if w.Remaining != nil {
		v := *w.Remaining
		cp.Remaining = &v
	}
	return &cp
}

func broadcastSnapshot(snap *Snapshot) {
	mgr := ws.GetManager()
	if mgr == nil || snap == nil {
		return
	}
	mgr.BroadcastEvent(ws.ServerMessage{
		Type:  ws.MessageTypeEvent,
		Event: "usage_monitor_update",
		Data: map[string]any{
			"monitorId": snap.MonitorID,
			"snapshot":  cloneSnapshot(snap),
		},
	})
}

// ── notifications ──────────────────────────────────────────────────────────

func checkNotifications(mon *Monitor, snap *Snapshot) {
	if mon == nil || snap == nil {
		return
	}
	state := map[string]string{}
	if mon.NotifyState != "" {
		_ = json.Unmarshal([]byte(mon.NotifyState), &state)
	}
	next := map[string]string{}
	changed := false
	check := func(kind string, w *Window) {
		if w == nil || w.UsedPercent == nil {
			return
		}
		label := notificationLabel(kind, w.Label)
		key := notificationKey(kind, w.ResetsAt)
		stage := notificationStage(mon, *w.UsedPercent)
		if stage == "" {
			return
		}
		if state[key] == statusExhausted || state[key] == stage {
			next[key] = state[key]
			return
		}
		next[key] = stage
		changed = true
		title, body := notificationText(mon.Name, label, stage, *w.UsedPercent, w.ResetsAt)
		emitNotify(mon, stage, title, body, snap)
	}
	for _, kind := range []string{Window5h, WindowWeek, WindowMonth} {
		check(kind, snap.Windows[kind])
	}
	for _, extra := range snap.Extras {
		label := extra.Label
		if label == "" {
			label = tr("UsageMonitorLabelExtraQuota")
		}
		check("extra:"+label, extra)
	}
	if changed {
		raw, _ := json.Marshal(next)
		mon.NotifyState = string(raw)
		if err := SaveNotifyState(mon.ID, mon.NotifyState); err != nil {
			slog.Warn("providerusage: save notify state failed", "id", mon.ID, "err", err)
		}
	}
}

// notificationLabel resolves the display label for a window kind.
func notificationLabel(kind, custom string) string {
	if custom != "" {
		return custom
	}
	switch kind {
	case Window5h:
		return tr("UsageMonitorWindow5h")
	case WindowWeek:
		return tr("UsageMonitorWindowWeek")
	case WindowMonth:
		return tr("UsageMonitorWindowMonth")
	}
	return kind
}

// notificationKey identifies a window across resets: a new reset period is a
// new notification key.
func notificationKey(kind, resetsAt string) string {
	if resetsAt == "" {
		return kind
	}
	return kind + "|" + resetsAt
}

// notificationStage returns the stage to notify for a percentage, or "" when
// it is below both the exhausted and warning thresholds.
func notificationStage(mon *Monitor, pct float64) string {
	if pct >= 100 {
		return statusExhausted
	}
	if mon.NotifyThreshold > 0 && pct >= float64(mon.NotifyThreshold) {
		return "warning"
	}
	return ""
}

func notificationText(name, window, stage string, pct float64, resetsAt string) (string, string) {
	resetSuffix := ""
	if resetsAt != "" {
		resetSuffix = tr("UsageMonitorNotifyResetSuffix", map[string]any{"Reset": resetsAt})
	}
	if stage == statusExhausted {
		return tr("UsageMonitorNotifyExhaustedTitle", map[string]any{keyName: name, keyWindow: window}),
			tr("UsageMonitorNotifyExhaustedBody", map[string]any{"Pct": int(math.Round(pct)), "Reset": resetSuffix})
	}
	return tr("UsageMonitorNotifyWarningTitle", map[string]any{keyName: name, keyWindow: window}),
		tr("UsageMonitorNotifyWarningBody", map[string]any{"Pct": int(math.Round(pct)), "Reset": resetSuffix})
}
