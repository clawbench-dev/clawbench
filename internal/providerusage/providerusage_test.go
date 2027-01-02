package providerusage

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func setupDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(dbschema.UsageMonitorsDDL)
	require.NoError(t, err)
	restore := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		restore()
		_ = db.Close()
	})
	return db
}

func TestParseCommandOutput_PercentAndCredits(t *testing.T) {
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	raw := `{
		"plan":"Claude Max",
		"account":"个人",
		"windows":{
			"5h":{"usedPercent":38,"used":420,"limit":1000,"remaining":580,"unit":"credits","resetsAt":"2027-01-02T12:00:00Z"},
			"week":{"usedPercent":71,"resetsAt":"2027-01-06T08:00:00Z"},
			"month":null
		},
		"extras":[{"label":"Opus 周窗口","usedPercent":82,"resetsAt":"2027-01-06T08:00:00Z"}],
		"balances":[{"label":"积分包","used":120,"limit":500,"remaining":380,"unit":"credits"}]
	}`
	snap, err := ParseCommandOutput([]byte(raw), 7, now)
	require.NoError(t, err)
	assert.Equal(t, int64(7), snap.MonitorID)
	assert.Equal(t, "Claude Max", snap.Plan)
	require.NotNil(t, snap.Windows[Window5h])
	assert.Equal(t, 38.0, *snap.Windows[Window5h].UsedPercent)
	assert.Equal(t, "credits", snap.Windows[Window5h].Unit)
	assert.Equal(t, 580.0, *snap.Windows[Window5h].Remaining)
	require.NotNil(t, snap.Windows[WindowWeek])
	assert.Nil(t, snap.Windows[WindowMonth])
	require.Len(t, snap.Extras, 1)
	assert.Equal(t, "Opus 周窗口", snap.Extras[0].Label)
	require.Len(t, snap.Balances, 1)
	assert.Equal(t, 380.0, *snap.Balances[0].Remaining)
}

func TestParseCommandOutput_DerivesPercentAndRemaining(t *testing.T) {
	raw := `{"windows":{"5h":{"used":250,"limit":1000,"unit":"credits"}}}`
	snap, err := ParseCommandOutput([]byte(raw), 1, time.Now())
	require.NoError(t, err)
	require.NotNil(t, snap.Windows[Window5h])
	assert.InDelta(t, 25.0, *snap.Windows[Window5h].UsedPercent, 0.001)
	assert.Equal(t, 750.0, *snap.Windows[Window5h].Remaining)
	assert.Equal(t, "ok", snap.Windows[Window5h].Status)
}

func TestParseCommandOutput_AliasesAndUnknownWindow(t *testing.T) {
	raw := `{"windows":{"rolling":{"usedPercent":10},"weekly":{"usedPercent":20},"monthly":{"usedPercent":30},"custom":{"usedPercent":40,"label":"自定义"}}}`
	snap, err := ParseCommandOutput([]byte(raw), 1, time.Now())
	require.NoError(t, err)
	assert.NotNil(t, snap.Windows[Window5h])
	assert.NotNil(t, snap.Windows[WindowWeek])
	assert.NotNil(t, snap.Windows[WindowMonth])
	require.Len(t, snap.Extras, 1)
	assert.Equal(t, "自定义", snap.Extras[0].Label)
}

func TestParseCommandOutput_Errors(t *testing.T) {
	_, err := ParseCommandOutput([]byte("not json"), 1, time.Now())
	assert.Error(t, err)
	_, err = ParseCommandOutput([]byte(`{"windows":{"5h":{}}}`), 1, time.Now())
	assert.Error(t, err, "a window with neither percent nor counts is rejected")
	_, err = ParseCommandOutput([]byte(`{"windows":{"5h":{"usedPercent":1}}} trailing`), 1, time.Now())
	assert.Error(t, err)
}

func TestRunCommand_SuccessAndFailure(t *testing.T) {
	snap, err := RunCommand(context.Background(), Monitor{
		Name: "test", Provider: ProviderCommand, TimeoutSeconds: 5,
		Command: `printf '{"windows":{"5h":{"usedPercent":42}}}'`,
	})
	require.NoError(t, err)
	require.NotNil(t, snap.Windows[Window5h])
	assert.Equal(t, 42.0, *snap.Windows[Window5h].UsedPercent)

	_, err = RunCommand(context.Background(), Monitor{
		Name: "test", Provider: ProviderCommand, TimeoutSeconds: 5,
		Command: `echo "boom" >&2; exit 3`,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")
}

func TestStoreCRUDAndSecret(t *testing.T) {
	setupDB(t)
	mon, err := CreateMonitor(Monitor{
		Name: "Claude 个人", Provider: ProviderClaude, Secret: "sk-secret",
		Enabled: true, NotifyThreshold: 80, NotifyExhausted: true,
	})
	require.NoError(t, err)
	assert.True(t, mon.HasSecret)
	assert.Equal(t, "sk-secret", mon.Secret)
	assert.Equal(t, DefaultIntervalSeconds, mon.IntervalSeconds)

	_, err = CreateMonitor(Monitor{Name: "claude 个人", Provider: ProviderClaude})
	assert.ErrorIs(t, err, ErrNameTaken)

	cmd := "echo '{}'"
	updated, err := UpdateMonitor(mon.ID, MonitorPatch{Command: &cmd, ClearSecret: true})
	require.NoError(t, err)
	assert.Empty(t, updated.Secret)
	assert.False(t, updated.HasSecret)

	list, err := ListMonitors()
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "echo '{}'", list[0].Command)

	require.NoError(t, DeleteMonitor(mon.ID))
	_, err = GetMonitor(mon.ID)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestStoreDefaultMonitorIsExclusive(t *testing.T) {
	setupDB(t)
	a, err := CreateMonitor(Monitor{Name: "A", Provider: ProviderClaude, Enabled: true})
	require.NoError(t, err)
	b, err := CreateMonitor(Monitor{Name: "B", Provider: ProviderClaude, Enabled: true})
	require.NoError(t, err)
	assert.False(t, a.IsDefault)

	yes := true
	got, err := UpdateMonitor(a.ID, MonitorPatch{IsDefault: &yes})
	require.NoError(t, err)
	assert.True(t, got.IsDefault)

	// Marking the second one clears the first: only one default can exist.
	got, err = UpdateMonitor(b.ID, MonitorPatch{IsDefault: &yes})
	require.NoError(t, err)
	assert.True(t, got.IsDefault)
	first, err := GetMonitor(a.ID)
	require.NoError(t, err)
	assert.False(t, first.IsDefault)

	// Clearing the default leaves none.
	no := false
	got, err = UpdateMonitor(b.ID, MonitorPatch{IsDefault: &no})
	require.NoError(t, err)
	assert.False(t, got.IsDefault)
	list, err := ListMonitors()
	require.NoError(t, err)
	for _, m := range list {
		assert.False(t, m.IsDefault)
	}
}

func TestValidateMonitor(t *testing.T) {
	assert.Error(t, ValidateMonitor(Monitor{Name: "", Provider: ProviderClaude}))
	assert.Error(t, ValidateMonitor(Monitor{Name: "x", Provider: "nope"}))
	assert.Error(t, ValidateMonitor(Monitor{Name: "x", Provider: ProviderCommand}))
	assert.NoError(t, ValidateMonitor(Monitor{Name: "x", Provider: ProviderCommand, Command: "echo 1"}))
	assert.NoError(t, ValidateMonitor(Monitor{Name: "x", Provider: ProviderClaude}))
}

func TestFetchKimi_Builtin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/usages", r.URL.Path)
		require.Equal(t, "Bearer k", r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(`{
			"usage":{"limit":"100","used":"27","resetTime":"2026-12-14T00:00:00Z"},
			"limits":[{"window":{"duration":300,"timeUnit":"TIME_UNIT_MINUTE"},"detail":{"limit":"100","remaining":"80","resetTime":"2026-12-08T05:24:21Z"}}]
		}`))
	}))
	defer srv.Close()
	t.Setenv("KIMI_BASE_URL", srv.URL)
	snap, err := FetchBuiltin(context.Background(), Monitor{Provider: ProviderKimi, Secret: "k"})
	require.NoError(t, err)
	require.NotNil(t, snap.Windows[Window5h])
	assert.InDelta(t, 20.0, *snap.Windows[Window5h].UsedPercent, 0.001)
	require.NotNil(t, snap.Windows[WindowWeek])
	assert.InDelta(t, 27.0, *snap.Windows[WindowWeek].UsedPercent, 0.001)
}

func TestFetchGLM_Builtin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/monitor/usage/quota/limit", r.URL.Path)
		_, _ = w.Write([]byte(`{"success":true,"code":200,"data":{"level":"pro","limits":[
			{"type":"TOKENS_LIMIT","unit":3,"number":5,"percentage":30,"nextResetTime":1796707461000},
			{"type":"TOKENS_LIMIT","unit":6,"number":1,"percentage":52,"nextResetTime":1797000000000},
			{"type":"TIME_LIMIT","unit":5,"number":1,"usage":1000,"currentValue":20,"percentage":2,"nextResetTime":1798000000000}
		]}}`))
	}))
	defer srv.Close()
	t.Setenv("GLM_BASE_URL", srv.URL)
	snap, err := FetchBuiltin(context.Background(), Monitor{Provider: ProviderGLM, Secret: "k"})
	require.NoError(t, err)
	assert.Equal(t, "pro", snap.Plan)
	require.NotNil(t, snap.Windows[Window5h])
	assert.Equal(t, 30.0, *snap.Windows[Window5h].UsedPercent)
	require.NotNil(t, snap.Windows[WindowWeek])
	assert.Equal(t, 52.0, *snap.Windows[WindowWeek].UsedPercent)
	require.Len(t, snap.Extras, 1)
	assert.Equal(t, tr("UsageMonitorLabelMCPMonthly"), snap.Extras[0].Label)
}

func TestFetchMiniMax_Builtin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/backend/account/token_plan/remains_percent", r.URL.Path)
		_, _ = w.Write([]byte(`{"model_remains":[{"model_name":"general",
			"current_interval_used_percent":"8%","current_interval_status":1,"end_time":1796731215319,
			"current_weekly_used_percent":"19%","current_weekly_status":1,"weekly_end_time":1797274352477}],
			"base_resp":{"status_code":0,"status_msg":"success"}}`))
	}))
	defer srv.Close()
	t.Setenv("MINIMAX_BASE_URL", srv.URL)
	snap, err := FetchBuiltin(context.Background(), Monitor{Provider: ProviderMiniMax, Secret: "k"})
	require.NoError(t, err)
	require.NotNil(t, snap.Windows[Window5h])
	assert.Equal(t, 8.0, *snap.Windows[Window5h].UsedPercent)
	require.NotNil(t, snap.Windows[WindowWeek])
	assert.Equal(t, 19.0, *snap.Windows[WindowWeek].UsedPercent)
	assert.NotEmpty(t, snap.Windows[Window5h].ResetsAt)
}
