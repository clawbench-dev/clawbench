package config

import (
	"fmt"

	"clawbench/internal/model"
)

// 工作流引擎上限（设置页「工作流」段的三个数字）。
//
// 都决定引擎怎么跑，所以全是服务端配置。默认值与前端 settings.ts 的 min/max
// 一一对应：保存时就在这里拦，越界值不会进配置。
var Workflow = &Feature{
	ID: "workflow",
	Fields: map[string]bool{
		"workflow.concurrency":           true,
		"workflow.run_timeout_min":       true,
		"workflow.cron_wait_timeout_min": true,
	},
	Validate: validateWorkflow,
	Defaults: defaultWorkflow,
	Apply:    applyWorkflow,
}

// validateWorkflow 与 web/src/plugins/workflow/settings.ts 的取值范围保持一致。
func validateWorkflow(patch map[string]any) error {
	wf, ok := section(patch, "workflow")
	if !ok {
		return nil
	}
	if v, ok := wf["concurrency"].(float64); ok && (v < 1 || v > 10) {
		return fmt.Errorf("workflow.concurrency must be between 1 and 10")
	}
	// 5 分钟以下跑不完一个像样的多步流程；1440 是一天，更大的上限没有意义。
	if v, ok := wf["run_timeout_min"].(float64); ok && (v < 5 || v > 1440) {
		return fmt.Errorf("workflow.run_timeout_min must be between 5 and 1440")
	}
	// 定时运行无人值守，等太久只会攒下一堆卡住的运行；1 分钟足够人工反应。
	if v, ok := wf["cron_wait_timeout_min"].(float64); ok && (v < 1 || v > 1440) {
		return fmt.Errorf("workflow.cron_wait_timeout_min must be between 1 and 1440")
	}
	return nil
}

func applyWorkflow(cfg *model.Config, patch map[string]any) {
	wf, ok := section(patch, "workflow")
	if !ok {
		return
	}
	if v, ok := wf["concurrency"].(float64); ok {
		cfg.Workflow.Concurrency = int(v)
	}
	if v, ok := wf["run_timeout_min"].(float64); ok {
		cfg.Workflow.RunTimeoutMin = int(v)
	}
	if v, ok := wf["cron_wait_timeout_min"].(float64); ok {
		cfg.Workflow.CronWaitTimeoutMin = int(v)
	}
}

// defaultWorkflow 用 presence（而不是零值）判断缺省：0 不是合法取值，所以
// 缺键与「用户填了 0」能分清，但统一按缺键补默认。
func defaultWorkflow(cfg *model.Config, present func(string) bool) {
	if !present("workflow.concurrency") {
		cfg.Workflow.Concurrency = 3
	}
	if !present("workflow.run_timeout_min") {
		cfg.Workflow.RunTimeoutMin = 120
	}
	if !present("workflow.cron_wait_timeout_min") {
		cfg.Workflow.CronWaitTimeoutMin = 30
	}
}
