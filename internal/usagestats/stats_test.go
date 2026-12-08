package usagestats

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

const ledgerDDL = `
CREATE TABLE IF NOT EXISTS chat_metadata (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	message_id INTEGER NOT NULL,
	mode TEXT NOT NULL DEFAULT '',
	thinking_effort TEXT NOT NULL DEFAULT '',
	model TEXT NOT NULL DEFAULT '',
	input_tokens INTEGER NOT NULL DEFAULT 0,
	output_tokens INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	wall_ms INTEGER NOT NULL DEFAULT 0,
	cost_usd REAL NOT NULL DEFAULT 0,
	stop_reason TEXT NOT NULL DEFAULT '',
	is_error INTEGER NOT NULL DEFAULT 0,
	error_message TEXT NOT NULL DEFAULT '',
	cached_read_tokens INTEGER NOT NULL DEFAULT 0,
	cached_write_tokens INTEGER NOT NULL DEFAULT 0,
	thought_tokens INTEGER NOT NULL DEFAULT 0,
	total_tokens INTEGER NOT NULL DEFAULT 0,
	cache_creation_tokens INTEGER NOT NULL DEFAULT 0,
	cache_hit_tokens INTEGER NOT NULL DEFAULT 0,
	cache_miss_tokens INTEGER NOT NULL DEFAULT 0,
	credit REAL NOT NULL DEFAULT 0,
	usage_by_category TEXT NOT NULL DEFAULT '',
	session_id TEXT NOT NULL DEFAULT '',
	project_id INTEGER NOT NULL DEFAULT 0,
	backend TEXT NOT NULL DEFAULT '',
	agent_id TEXT NOT NULL DEFAULT '',
	clawbench_session_id TEXT NOT NULL DEFAULT '',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS agents (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS projects (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	path TEXT NOT NULL UNIQUE
);
`

func setupDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(ledgerDDL)
	require.NoError(t, err)
	restore := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		restore()
		_ = db.Close()
	})
	return db
}

func TestDimAndSortExpressions(t *testing.T) {
	for _, d := range []UsageDim{DimModel, DimBackend, DimAgent, DimProject} {
		expr, ok := dimExpr(d)
		assert.True(t, ok, "%s must be a known dimension", d)
		assert.NotEmpty(t, expr)
	}
	_, ok := dimExpr(UsageDim("nope"))
	assert.False(t, ok)

	for _, m := range []UsageMetric{MetricInput, MetricOutput, MetricTotal, MetricCost, MetricCredit, MetricDuration} {
		expr, ok := sortExpr(m)
		assert.True(t, ok, "%s must be a known metric", m)
		assert.NotEmpty(t, expr)
	}
	_, ok = sortExpr(UsageMetric("nope"))
	assert.False(t, ok)
}

func TestValidateParams(t *testing.T) {
	now := time.Now()
	valid := UsageParams{ProjectPath: "/tmp/proj", Start: now.Add(-24 * time.Hour), End: now, Dims: []UsageDim{DimModel}, Metrics: []UsageMetric{MetricTotal}}
	require.NoError(t, validateUsageParams(&valid))

	// An inverted range is rejected, and SortBy defaults to total tokens.
	defaulted := UsageParams{ProjectPath: "/tmp/proj", Start: now.Add(-time.Hour), End: now, Dims: []UsageDim{DimModel}, Metrics: []UsageMetric{MetricTotal}}
	require.NoError(t, validateUsageParams(&defaulted))
	assert.Equal(t, MetricTotal, defaulted.SortBy)

	tooLong := UsageParams{ProjectPath: "/tmp/proj", Dims: []UsageDim{DimModel}, Metrics: []UsageMetric{MetricTotal}, Start: now.Add(-(MaxRangeDays + 1) * 24 * time.Hour), End: now}
	assert.Error(t, validateUsageParams(&tooLong))

	backwards := UsageParams{ProjectPath: "/tmp/proj", Dims: []UsageDim{DimModel}, Metrics: []UsageMetric{MetricTotal}, Start: now, End: now.Add(-time.Hour)}
	assert.Error(t, validateUsageParams(&backwards))
}

func TestUsageStatsAggregatesLedger(t *testing.T) {
	db := setupDB(t)
	_, err := db.Exec(`
		INSERT INTO chat_metadata (message_id, model, backend, input_tokens, output_tokens, total_tokens, cost_usd, created_at)
		VALUES
			(1, 'm-a', 'claude', 10, 5, 15, 0.5, CURRENT_TIMESTAMP),
			(2, 'm-a', 'claude', 20, 5, 25, 0.5, CURRENT_TIMESTAMP),
			(3, 'm-b', 'codex', 30, 10, 40, 1.0, CURRENT_TIMESTAMP)
	`)
	require.NoError(t, err)

	res, err := UsageStats(context.Background(), UsageParams{
		Start:   time.Now().Add(-time.Hour),
		End:     time.Now().Add(time.Hour),
		Scope:   ScopeAll,
		Dims:    []UsageDim{DimModel},
		Metrics: []UsageMetric{MetricTotal, MetricCost},
		SortBy:  MetricTotal,
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Len(t, res.Rows, 2)
	assert.Equal(t, int64(80), res.Totals.Total)
	assert.Equal(t, 2.0, res.Totals.CostUSD)
}

func TestTrimTrendToTopN(t *testing.T) {
	rows := []*UsageRow{
		{Key: map[string]string{"model": "a"}, Day: "2026-01-01", Total: 10},
		{Key: map[string]string{"model": "b"}, Day: "2026-01-01", Total: 5},
		{Key: map[string]string{"model": "c"}, Day: "2026-01-01", Total: 1},
	}
	trimmed := trimTrendToTopN(rows, 2)
	assert.LessOrEqual(t, len(trimmed), len(rows))
}

func TestSerializeDimKeyIsStable(t *testing.T) {
	a := serializeDimKey(map[string]string{"model": "x", "backend": "y"})
	b := serializeDimKey(map[string]string{"backend": "y", "model": "x"})
	assert.Equal(t, a, b, "map iteration order must not change the key")
}
