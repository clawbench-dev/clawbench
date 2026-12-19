package db

import (
	"database/sql"
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestRewriteForgeEventTypes(t *testing.T) {
	cases := map[string]string{
		"opened":              "issue.opened,pr.opened",
		"opened,commented":    "issue.opened,pr.opened,issue.commented,pr.commented",
		"merged":              "pr.merged",
		"pr.pipeline_done":    "pipeline_done",
		"pipeline_done":       "pipeline_done",
		"issue.opened":        "issue.opened",
		"issue.opened,opened": "issue.opened,pr.opened",
		"":                    "",
	}
	for in, want := range cases {
		assert.Equal(t, want, rewriteForgeEventTypes(in), "input %q", in)
	}
}

// 记账式迁移：把库里存着裸写法的任务改成带种类的键，且跑过一次再跑不再改。
func TestMigrateForgeEventKeys(t *testing.T) {
	d, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	d.SetMaxOpenConns(1)
	restore := store.SetDBForTest(d, d)
	t.Cleanup(func() {
		restore()
		_ = d.Close()
	})
	_, err = d.Exec(`CREATE TABLE scheduled_tasks (id INTEGER PRIMARY KEY, event_types TEXT NOT NULL DEFAULT '')`)
	require.NoError(t, err)
	_, err = d.Exec(`INSERT INTO scheduled_tasks (id, event_types) VALUES (1, 'opened'), (2, 'pr.pipeline_done'), (3, 'issue.opened')`)
	require.NoError(t, err)

	require.True(t, MigrateForgeEventKeys())

	var got string
	require.NoError(t, d.QueryRow(`SELECT event_types FROM scheduled_tasks WHERE id = 1`).Scan(&got))
	assert.Equal(t, "issue.opened,pr.opened", got)
	require.NoError(t, d.QueryRow(`SELECT event_types FROM scheduled_tasks WHERE id = 2`).Scan(&got))
	assert.Equal(t, "pipeline_done", got)
	require.NoError(t, d.QueryRow(`SELECT event_types FROM scheduled_tasks WHERE id = 3`).Scan(&got))
	assert.Equal(t, "issue.opened", got, "an already-scoped subscription is untouched")

	assert.True(t, MigrateForgeEventKeys(), "a second pass is a no-op and still succeeds")
}
