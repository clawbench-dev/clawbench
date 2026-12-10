package config

import (
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

// 工作流引擎上限：默认值、越界拦截、写入配置。

func TestWorkflowDefaults(t *testing.T) {
	cfg := model.Config{}
	ApplyDefaults(&cfg, nil)
	require.Equal(t, 3, cfg.Workflow.Concurrency)
	require.Equal(t, 120, cfg.Workflow.RunTimeoutMin)
	require.Equal(t, 30, cfg.Workflow.CronWaitTimeoutMin)
}

func TestWorkflowDefaultsKeepExplicitValues(t *testing.T) {
	cfg := model.Config{}
	presence := map[string]bool{"workflow.concurrency": true, "workflow.run_timeout_min": true}
	cfg.Workflow.Concurrency = 8
	cfg.Workflow.RunTimeoutMin = 60
	ApplyDefaults(&cfg, presence)
	require.Equal(t, 8, cfg.Workflow.Concurrency)
	require.Equal(t, 60, cfg.Workflow.RunTimeoutMin)
	require.Equal(t, 30, cfg.Workflow.CronWaitTimeoutMin, "没写的键仍补默认")
}

func TestWorkflowValidate(t *testing.T) {
	cases := []struct {
		name   string
		patch  map[string]any
		hasErr bool
	}{
		{"合法", map[string]any{"workflow": map[string]any{"concurrency": 10.0, "run_timeout_min": 5.0, "cron_wait_timeout_min": 1440.0}}, false},
		{"并发 0", map[string]any{"workflow": map[string]any{"concurrency": 0.0}}, true},
		{"并发 11", map[string]any{"workflow": map[string]any{"concurrency": 11.0}}, true},
		{"运行超时 4", map[string]any{"workflow": map[string]any{"run_timeout_min": 4.0}}, true},
		{"运行超时 1441", map[string]any{"workflow": map[string]any{"run_timeout_min": 1441.0}}, true},
		{"等待超时 0", map[string]any{"workflow": map[string]any{"cron_wait_timeout_min": 0.0}}, true},
		{"没有 workflow 段", map[string]any{"mail": map[string]any{}}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateWorkflow(tc.patch)
			if tc.hasErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestWorkflowApply(t *testing.T) {
	cfg := model.Config{}
	applyWorkflow(&cfg, map[string]any{"workflow": map[string]any{
		"concurrency": 5.0, "run_timeout_min": 90.0, "cron_wait_timeout_min": 15.0,
	}})
	require.Equal(t, 5, cfg.Workflow.Concurrency)
	require.Equal(t, 90, cfg.Workflow.RunTimeoutMin)
	require.Equal(t, 15, cfg.Workflow.CronWaitTimeoutMin)
}

func TestWorkflowOwnsFields(t *testing.T) {
	for _, path := range []string{"workflow.concurrency", "workflow.run_timeout_min", "workflow.cron_wait_timeout_min"} {
		require.True(t, Owns(path), "%s 应可 PATCH", path)
	}
}
