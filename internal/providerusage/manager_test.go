package providerusage

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"clawbench/internal/store"
	"clawbench/internal/ws"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// freshManager installs a fresh defaultManager for one test and restores the
// previous one afterward.
func freshManager(t *testing.T) *manager {
	t.Helper()
	orig := defaultManager
	m := &manager{
		snapshots: map[int64]*Snapshot{},
		lastFetch: map[int64]time.Time{},
		running:   map[int64]bool{},
	}
	defaultManager = m
	t.Cleanup(func() { defaultManager = orig })
	return m
}

// waitFor polls cond until it is true or the deadline passes.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("condition not met within timeout")
}

func TestManagerStartStop(t *testing.T) {
	m := freshManager(t)
	// Stop before start is a no-op.
	Stop()

	// Mark the manager as already started so Start() returns early without
	// spawning the background loop goroutine.
	cancelled := false
	m.started = true
	m.cancel = func() { cancelled = true }
	Start()
	assert.True(t, m.started)
	Stop()
	assert.False(t, m.started)
	assert.True(t, cancelled)
	Stop() // idempotent
}

func TestManagerStartTwiceReturnsEarly(t *testing.T) {
	m := freshManager(t)
	m.started = true
	m.cancel = func() {}
	m.start() // already started -> returns early
	assert.True(t, m.started)
	m.stop()
	assert.False(t, m.started)
}

func TestManagerLoopAndTicker(t *testing.T) {
	setupDB(t)
	freshManager(t)

	// Create a monitor that never triggers a refresh so the loop just ticks.
	m := &manager{
		snapshots: map[int64]*Snapshot{},
		lastFetch: map[int64]time.Time{},
		running:   map[int64]bool{},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		m.loop(ctx)
		close(done)
	}()

	// The first monitor is picked up by the initial tick.
	mon, err := CreateMonitor(Monitor{
		Name: "loopmon", Provider: ProviderCommand, Enabled: true,
		Command: `printf '{"windows":{"5h":{"usedPercent":9}}}'`,
	})
	require.NoError(t, err)
	waitFor(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.snapshots[mon.ID] != nil && len(m.running) == 0
	})

	// A second monitor is picked up by the ticker tick.
	mon2, err := CreateMonitor(Monitor{
		Name: "loopmon2", Provider: ProviderCommand, Enabled: true,
		Command: `printf '{"windows":{"5h":{"usedPercent":10}}}'`,
	})
	require.NoError(t, err)
	waitFor(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.snapshots[mon2.ID] != nil && len(m.running) == 0
	})

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not exit on cancel")
	}
}

func TestManagerTick_NoDB(t *testing.T) {
	restore := store.SetDBForTest(nil, nil)
	defer restore()
	m := &manager{
		snapshots: map[int64]*Snapshot{},
		lastFetch: map[int64]time.Time{},
		running:   map[int64]bool{},
	}
	// Should return immediately without panicking.
	m.tick(context.Background())
}

func TestManagerTick_SkipsDisabledRunningAndFresh(t *testing.T) {
	setupDB(t)
	m := freshManager(t)

	// Disabled monitor is skipped.
	disabled := false
	_, err := CreateMonitor(Monitor{
		Name: "disabled", Provider: ProviderCommand, Command: "echo 1", Enabled: disabled,
	})
	require.NoError(t, err)

	// Running monitor is skipped.
	enabled := true
	runningMon, err := CreateMonitor(Monitor{
		Name: "running", Provider: ProviderCommand, Command: "echo 1", Enabled: enabled,
	})
	require.NoError(t, err)
	m.mu.Lock()
	m.running[runningMon.ID] = true
	m.mu.Unlock()

	// Freshly fetched monitor is skipped.
	freshMon, err := CreateMonitor(Monitor{
		Name: "fresh", Provider: ProviderCommand, Command: "echo 1", Enabled: enabled,
	})
	require.NoError(t, err)
	m.mu.Lock()
	m.lastFetch[freshMon.ID] = time.Now()
	m.mu.Unlock()

	// Stale snapshot of a monitor that no longer exists is dropped.
	m.mu.Lock()
	m.snapshots[999] = &Snapshot{MonitorID: 999}
	m.lastFetch[999] = time.Now()
	m.mu.Unlock()

	// Monitor with interval <= 0 gets the default interval.
	zeroInterval := 0
	zeroMon, err := CreateMonitor(Monitor{
		Name: "zeroint", Provider: ProviderCommand, Command: `printf '{"windows":{"5h":{"usedPercent":1}}}'`,
		Enabled: true, IntervalSeconds: zeroInterval,
	})
	require.NoError(t, err)

	m.tick(context.Background())

	m.mu.Lock()
	assert.True(t, m.running[runningMon.ID])
	assert.NotNil(t, m.lastFetch[freshMon.ID])
	_, gone := m.snapshots[999]
	m.mu.Unlock()
	assert.False(t, gone)
	// The zero-interval monitor should have been launched.
	waitFor(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.snapshots[zeroMon.ID] != nil && !m.running[zeroMon.ID]
	})
}

func TestManagerLaunchRefresh_Dedup(t *testing.T) {
	m := freshManager(t)
	mon := Monitor{ID: 1, Provider: ProviderCommand, Command: "echo 1"}
	m.mu.Lock()
	m.running[1] = true
	m.mu.Unlock()
	// Already running -> returns without touching state.
	m.launchRefresh(context.Background(), mon)
	m.mu.Lock()
	assert.True(t, m.running[1])
	m.mu.Unlock()
}

func TestManagerRefresh_SuccessAndError(t *testing.T) {
	setupDB(t)
	m := freshManager(t)

	// Success: snapshot cached, MonitorID set, error cleared.
	snap, err := m.refresh(context.Background(), Monitor{
		ID: 3, Provider: ProviderCommand, TimeoutSeconds: 5,
		Command: `printf '{"windows":{"5h":{"usedPercent":44}}}'`,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(3), snap.MonitorID)
	assert.False(t, snap.Stale)
	assert.Equal(t, 44.0, *snap.Windows[Window5h].UsedPercent)
	m.mu.Lock()
	assert.NotNil(t, m.snapshots[3])
	m.mu.Unlock()

	// Error with no previous snapshot -> error snapshot with empty windows.
	snap, err = m.refresh(context.Background(), Monitor{ID: 4, Provider: "bogus"})
	require.Error(t, err)
	require.NotNil(t, snap)
	assert.NotEmpty(t, snap.Error)
	assert.Contains(t, snap.Windows, Window5h)
	assert.False(t, snap.Stale)

	// Error with a previous snapshot -> stale copy of the previous one.
	m.mu.Lock()
	m.snapshots[5] = &Snapshot{MonitorID: 5, Windows: map[string]*Window{Window5h: {UsedPercent: floatPtr(50)}}}
	m.mu.Unlock()
	snap, err = m.refresh(context.Background(), Monitor{ID: 5, Provider: "bogus"})
	require.Error(t, err)
	require.NotNil(t, snap)
	assert.True(t, snap.Stale)
	assert.NotEmpty(t, snap.Error)
	require.NotNil(t, snap.Windows[Window5h])
	assert.Equal(t, 50.0, *snap.Windows[Window5h].UsedPercent)

	// A success afterward clears stale/error and preserves the given FetchedAt.
	snap, err = m.refresh(context.Background(), Monitor{
		ID: 5, Provider: ProviderCommand, TimeoutSeconds: 5,
		Command: `printf '{"windows":{"5h":{"usedPercent":55}}}'`,
	})
	require.NoError(t, err)
	assert.False(t, snap.Stale)
	assert.Empty(t, snap.Error)
	assert.NotEmpty(t, snap.FetchedAt)
}

func TestRefreshMonitor(t *testing.T) {
	setupDB(t)
	freshManager(t)

	_, err := RefreshMonitor(context.Background(), 777)
	assert.ErrorIs(t, err, ErrNotFound)

	mon, err := CreateMonitor(Monitor{
		Name: "rm", Provider: ProviderCommand, Enabled: true, TimeoutSeconds: 5,
		Command: `printf '{"windows":{"5h":{"usedPercent":33}}}'`,
	})
	require.NoError(t, err)
	view, err := RefreshMonitor(context.Background(), mon.ID)
	require.NoError(t, err)
	require.NotNil(t, view.Snapshot)
	assert.Equal(t, 33.0, *view.Snapshot.Windows[Window5h].UsedPercent)

	// Error run still returns the view (snapshot carries the error), not the error.
	bad, err := CreateMonitor(Monitor{Name: "bad", Provider: ProviderCommand, Command: "exit 1", Enabled: true, TimeoutSeconds: 5})
	require.NoError(t, err)
	view, err = RefreshMonitor(context.Background(), bad.ID)
	require.NoError(t, err)
	require.NotNil(t, view.Snapshot)
	assert.NotEmpty(t, view.Snapshot.Error)

	// The running flag is cleared afterwards.
	defaultManager.mu.Lock()
	assert.Empty(t, defaultManager.running[mon.ID])
	defaultManager.mu.Unlock()
}

func TestRequestRefresh(t *testing.T) {
	// DB not ready -> no-op.
	restore := store.SetDBForTest(nil, nil)
	RequestRefresh(1)
	restore()

	setupDB(t)
	m := freshManager(t)

	// Unknown id -> no-op.
	RequestRefresh(999)

	// Disabled monitor -> no-op.
	_, err := CreateMonitor(Monitor{Name: "dis", Provider: ProviderCommand, Command: "echo 1", Enabled: false})
	require.NoError(t, err)
	// Find its id (only one row).
	dis, err := ListMonitors()
	require.NoError(t, err)
	RequestRefresh(dis[0].ID)
	m.mu.Lock()
	assert.Empty(t, m.snapshots)
	m.mu.Unlock()

	// Enabled monitor -> launches async refresh.
	en, err := CreateMonitor(Monitor{
		Name: "en", Provider: ProviderCommand, Enabled: true, TimeoutSeconds: 5,
		Command: `printf '{"windows":{"5h":{"usedPercent":21}}}'`,
	})
	require.NoError(t, err)
	RequestRefresh(en.ID)
	waitFor(t, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.snapshots[en.ID] != nil && len(m.running) == 0
	})
}

func TestRemoveSnapshotAndInvalidate(t *testing.T) {
	setupDB(t)
	m := freshManager(t)
	mon, err := CreateMonitor(Monitor{Name: "x", Provider: ProviderCommand, Command: "echo 1", Enabled: true})
	require.NoError(t, err)
	m.mu.Lock()
	m.snapshots[mon.ID] = &Snapshot{MonitorID: mon.ID}
	m.lastFetch[mon.ID] = time.Now()
	m.mu.Unlock()

	Invalidate(mon.ID)
	m.mu.Lock()
	_, hasLast := m.lastFetch[mon.ID]
	_, hasSnap := m.snapshots[mon.ID]
	m.mu.Unlock()
	assert.False(t, hasLast)
	assert.True(t, hasSnap)

	RemoveSnapshot(mon.ID)
	m.mu.Lock()
	_, hasSnap = m.snapshots[mon.ID]
	m.mu.Unlock()
	assert.False(t, hasSnap)
}

func TestListViewsAndGetView(t *testing.T) {
	setupDB(t)
	m := freshManager(t)

	mon, err := CreateMonitor(Monitor{Name: "v", Provider: ProviderCommand, Command: "echo 1", Enabled: true})
	require.NoError(t, err)

	// No snapshot yet.
	views, err := ListViews()
	require.NoError(t, err)
	require.Len(t, views, 1)
	assert.Nil(t, views[0].Snapshot)

	view, err := GetView(mon.ID)
	require.NoError(t, err)
	assert.Nil(t, view.Snapshot)

	_, err = GetView(999)
	assert.ErrorIs(t, err, ErrNotFound)

	// Cached snapshot is cloned, not shared.
	m.mu.Lock()
	m.snapshots[mon.ID] = &Snapshot{MonitorID: mon.ID, Windows: map[string]*Window{Window5h: {UsedPercent: floatPtr(50)}}}
	m.mu.Unlock()

	views, err = ListViews()
	require.NoError(t, err)
	require.Len(t, views, 1)
	require.NotNil(t, views[0].Snapshot)
	*views[0].Snapshot.Windows[Window5h].UsedPercent = 99
	assert.Equal(t, 50.0, *m.snapshots[mon.ID].Windows[Window5h].UsedPercent, "mutating the view must not change the cache")

	view, err = GetView(mon.ID)
	require.NoError(t, err)
	require.NotNil(t, view.Snapshot)
	assert.Equal(t, 50.0, *view.Snapshot.Windows[Window5h].UsedPercent)
}

func TestCloneSnapshotAndWindow(t *testing.T) {
	assert.Nil(t, cloneSnapshot(nil))
	assert.Nil(t, cloneWindow(nil))

	w := &Window{
		Label: "x", UsedPercent: floatPtr(1), Used: floatPtr(2), Limit: floatPtr(3), Remaining: floatPtr(4),
	}
	cw := cloneWindow(w)
	require.NotNil(t, cw)
	assert.Equal(t, w, cw)
	*cw.UsedPercent = 10
	assert.Equal(t, 1.0, *w.UsedPercent)
	*cw.Used = 20
	assert.Equal(t, 2.0, *w.Used)
	*cw.Limit = 30
	assert.Equal(t, 3.0, *w.Limit)
	*cw.Remaining = 40
	assert.Equal(t, 4.0, *w.Remaining)

	// Nil pointer fields stay nil in the clone.
	cw2 := cloneWindow(&Window{Label: "only"})
	assert.Nil(t, cw2.UsedPercent)
	assert.Nil(t, cw2.Used)
	assert.Nil(t, cw2.Limit)
	assert.Nil(t, cw2.Remaining)

	snap := &Snapshot{
		MonitorID: 1,
		Windows:   map[string]*Window{Window5h: {UsedPercent: floatPtr(5)}, WindowWeek: nil},
		Extras:    []*Window{{Label: "e"}},
		Balances:  []*Window{{Label: "b"}},
	}
	cs := cloneSnapshot(snap)
	require.NotNil(t, cs)
	assert.NotSame(t, snap, cs)
	*cs.Windows[Window5h].UsedPercent = 88
	assert.Equal(t, 5.0, *snap.Windows[Window5h].UsedPercent)
	assert.Nil(t, cs.Windows[WindowWeek])
	cs.Extras[0].Label = "changed"
	assert.Equal(t, "e", snap.Extras[0].Label)
	cs.Balances[0].Label = "changed"
	assert.Equal(t, "b", snap.Balances[0].Label)

	// Snapshot with nil maps/slices clones cleanly.
	minimal := cloneSnapshot(&Snapshot{MonitorID: 2})
	require.NotNil(t, minimal)
	assert.Nil(t, minimal.Windows)
	assert.Nil(t, minimal.Extras)
	assert.Nil(t, minimal.Balances)
}

func TestBroadcastSnapshot(t *testing.T) {
	// No manager -> no-op.
	orig := ws.GetManager()
	ws.SetManagerForTest(nil)
	t.Cleanup(func() { ws.SetManagerForTest(orig) })
	broadcastSnapshot(&Snapshot{MonitorID: 1})
	broadcastSnapshot(nil)

	// With a manager, the event is broadcast without error.
	mgr := ws.NewManagerForTest()
	ws.SetManagerForTest(mgr)
	broadcastSnapshot(&Snapshot{MonitorID: 1, Windows: NewEmptyWindows()})
	// nil snapshot is still a no-op.
	broadcastSnapshot(nil)
}

func TestCheckNotifications(t *testing.T) {
	setupDB(t)
	mon, err := CreateMonitor(Monitor{
		Name: "notif", Provider: ProviderClaude, Enabled: true,
		NotifyThreshold: 80, NotifyExhausted: true,
	})
	require.NoError(t, err)

	var got []string
	SetNotifyFunc(func(m *Monitor, stage, title, body string, snap *Snapshot) {
		got = append(got, stage+"|"+title+"|"+body)
	})
	t.Cleanup(func() { SetNotifyFunc(nil) })

	// Nil inputs are ignored.
	checkNotifications(nil, nil)
	checkNotifications(mon, nil)

	snap := &Snapshot{
		MonitorID: mon.ID,
		Windows: map[string]*Window{
			Window5h:    {UsedPercent: floatPtr(85), ResetsAt: "2027-01-01T00:00:00Z"},
			WindowWeek:  {UsedPercent: floatPtr(100)},
			WindowMonth: {UsedPercent: floatPtr(10)},
		},
		Extras: []*Window{
			{UsedPercent: floatPtr(90)},
			{Label: "custom", UsedPercent: floatPtr(95)},
			{Label: "nopct"},
		},
	}
	checkNotifications(mon, snap)
	// 5h warning, week exhausted, extra (no label) warning, custom warning.
	assert.Len(t, got, 4)
	assert.Contains(t, got[0], "warning|")
	assert.Contains(t, got[1], statusExhausted+"|")

	// State persisted.
	reloaded, err := GetMonitor(mon.ID)
	require.NoError(t, err)
	var state map[string]string
	require.NoError(t, json.Unmarshal([]byte(reloaded.NotifyState), &state))
	assert.Equal(t, "warning", state["5h|2027-01-01T00:00:00Z"])
	assert.Equal(t, statusExhausted, state["week"])

	// Second call with the same snapshot emits nothing.
	got = nil
	checkNotifications(reloaded, snap)
	assert.Empty(t, got)

	// Exhausted state is never downgraded back to warning.
	reloaded.NotifyState = `{"5h":"exhausted"}`
	snap2 := &Snapshot{
		MonitorID: mon.ID,
		Windows:   map[string]*Window{Window5h: {UsedPercent: floatPtr(82)}},
	}
	got = nil
	checkNotifications(reloaded, snap2)
	assert.Empty(t, got)

	// Invalid stored state JSON is tolerated.
	reloaded.NotifyState = "not json"
	got = nil
	checkNotifications(reloaded, &Snapshot{
		MonitorID: mon.ID,
		Windows:   map[string]*Window{Window5h: {UsedPercent: floatPtr(81)}},
	})
	assert.Len(t, got, 1)

	// Below threshold -> no stage, no notification.
	reloaded.NotifyState = ""
	got = nil
	checkNotifications(reloaded, &Snapshot{
		MonitorID: mon.ID,
		Windows:   map[string]*Window{Window5h: {UsedPercent: floatPtr(20)}},
	})
	assert.Empty(t, got)
}

func TestCheckNotifications_SaveFails(t *testing.T) {
	db := setupDB(t)
	mon, err := CreateMonitor(Monitor{
		Name: "notif2", Provider: ProviderClaude, Enabled: true, NotifyThreshold: 80,
	})
	require.NoError(t, err)
	SetNotifyFunc(func(*Monitor, string, string, string, *Snapshot) {})
	t.Cleanup(func() { SetNotifyFunc(nil) })
	require.NoError(t, db.Close())

	// Should log the save failure but not panic.
	checkNotifications(mon, &Snapshot{
		MonitorID: mon.ID,
		Windows:   map[string]*Window{Window5h: {UsedPercent: floatPtr(90)}},
	})
}

func TestNotificationHelpers(t *testing.T) {
	// notificationLabel: custom label wins, known kinds localize, unknown returns kind.
	assert.Equal(t, "custom", notificationLabel(Window5h, "custom"))
	assert.NotEmpty(t, notificationLabel(Window5h, ""))
	assert.NotEmpty(t, notificationLabel(WindowWeek, ""))
	assert.NotEmpty(t, notificationLabel(WindowMonth, ""))
	assert.Equal(t, "other", notificationLabel("other", ""))

	// notificationKey: empty resetsAt drops the suffix.
	assert.Equal(t, "5h", notificationKey(Window5h, ""))
	assert.Equal(t, "5h|2027-01-01T00:00:00Z", notificationKey(Window5h, "2027-01-01T00:00:00Z"))

	// notificationStage.
	m := &Monitor{NotifyThreshold: 80}
	assert.Equal(t, "", notificationStage(m, 79))
	assert.Equal(t, "warning", notificationStage(m, 80))
	assert.Equal(t, statusExhausted, notificationStage(m, 100))
	m.NotifyThreshold = 0
	assert.Equal(t, "", notificationStage(m, 90))
	assert.Equal(t, statusExhausted, notificationStage(m, 100))

	// notificationText: with and without resetsAt, warning and exhausted.
	title, body := notificationText("mon", "5h", "warning", 85.4, "")
	assert.NotEmpty(t, title)
	assert.NotEmpty(t, body)
	title2, body2 := notificationText("mon", "5h", "warning", 85.4, "2027-01-01T00:00:00Z")
	assert.NotEmpty(t, title2)
	assert.NotEqual(t, body, body2)

	title, body = notificationText("mon", "5h", statusExhausted, 100, "2027-01-01T00:00:00Z")
	assert.NotEmpty(t, title)
	assert.NotEmpty(t, body)
}

func TestEmitNotifyWithoutFunc(t *testing.T) {
	SetNotifyFunc(nil)
	// No panic when no hook is installed.
	emitNotify(&Monitor{ID: 1}, "warning", "t", "b", &Snapshot{})
}
