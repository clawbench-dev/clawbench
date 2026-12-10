package workflow

import (
	"time"

	"clawbench/internal/model"
)

// settings.go 把引擎的上限接到服务端配置（model.ConfigInstance.Workflow）。
//
// 三个值都是「引擎怎么跑」，不是某个设备的显示偏好，所以只在服务端。每次建
// 引擎 / 调度一次时现读：PATCH /api/config 之后不需要重启就生效。0 值（配置
// 段不存在、或老板本没写这段）回退到默认值。

const (
	// DefaultRunTimeout 是单次运行的总时长上限（只算非等待时间）。
	DefaultRunTimeout = 2 * time.Hour
	// DefaultCronWaitTimeout 是定时运行停在提问/确认上的最长时间。
	DefaultCronWaitTimeout = 30 * time.Minute
)

// Settings 是工作流引擎当前的生效设置。
type Settings struct {
	// Concurrency 是同时运行的节点数上限（规格 9.7 默认 3）。
	Concurrency int
	// RunTimeout 是单次运行的总时长上限（规格 9.7 默认 2 小时，只算非等待）。
	RunTimeout time.Duration
	// CronWaitTimeout 是定时触发时等待用户回答/确认的上限。
	CronWaitTimeout time.Duration
}

// loadSettings 读当前配置；缺省或非法值回退默认。
func loadSettings() Settings {
	s := Settings{
		Concurrency:     DefaultConcurrency,
		RunTimeout:      DefaultRunTimeout,
		CronWaitTimeout: DefaultCronWaitTimeout,
	}
	cfg := model.ConfigInstance.Workflow
	if cfg.Concurrency > 0 {
		s.Concurrency = cfg.Concurrency
	}
	if cfg.RunTimeoutMin > 0 {
		s.RunTimeout = time.Duration(cfg.RunTimeoutMin) * time.Minute
	}
	if cfg.CronWaitTimeoutMin > 0 {
		s.CronWaitTimeout = time.Duration(cfg.CronWaitTimeoutMin) * time.Minute
	}
	return s
}

// testSettings 覆盖 loadSettings 的返回值（测试用；nil 表示恢复读配置）。
var testSettings *Settings

// SetSettingsForTest 覆盖设置（测试用），返回恢复函数。
func SetSettingsForTest(s Settings) (restore func()) {
	old := testSettings
	testSettings = &s
	return func() { testSettings = old }
}

// settings 返回生效设置：测试覆盖优先，否则读配置。
func settings() Settings {
	if testSettings != nil {
		return *testSettings
	}
	return loadSettings()
}
