package config

import (
	"fmt"
	"math"

	"clawbench/internal/model"
)

// Todo 的配置声明。
var Todo = &Feature{
	ID: "todo",
	Fields: map[string]bool{
		"todo.enabled":           true,
		"todo.retention_enabled": true,
		"todo.retention_days":    true,
	},
	Validate: validateTodo,
	Defaults: defaultTodo,
	Apply:    applyTodo,
}

func validateTodo(patch map[string]any) error {
	todoMap, ok := section(patch, "todo")
	if !ok {
		return nil
	}
	// 类型必须对：字符串 "30" / "true" 会通过白名单、在 applyTodo 里断言不中、
	// 却被 writeConfigYAML 原样写进 config.yaml，下次启动反序列化失败起不来。
	if raw, present := todoMap["enabled"]; present {
		if _, ok := raw.(bool); !ok {
			return fmt.Errorf("todo.enabled must be a boolean")
		}
	}
	if raw, present := todoMap["retention_enabled"]; present {
		if _, ok := raw.(bool); !ok {
			return fmt.Errorf("todo.retention_enabled must be a boolean")
		}
	}
	if raw, present := todoMap["retention_days"]; present {
		v, ok := raw.(float64)
		if !ok {
			return fmt.Errorf("todo.retention_days must be a number")
		}
		// 0 would mean "delete everything today"; a retention window needs at
		// least one day. The cap mirrors the tasks retention window. A
		// fractional day is rejected rather than silently truncated.
		if v != math.Trunc(v) {
			return fmt.Errorf("todo.retention_days must be an integer")
		}
		if v < 1 || v > model.MaxTodoRetentionDays {
			return fmt.Errorf("todo.retention_days must be between 1 and %d", model.MaxTodoRetentionDays)
		}
	}
	return nil
}

func applyTodo(cfg *model.Config, patch map[string]any) {
	todoMap, ok := section(patch, "todo")
	if !ok {
		return
	}
	if v, ok := todoMap["enabled"].(bool); ok {
		cfg.Todo.Enabled = v
	}
	if v, ok := todoMap["retention_enabled"].(bool); ok {
		cfg.Todo.RetentionEnabled = v
	}
	if v, ok := todoMap["retention_days"].(float64); ok {
		cfg.Todo.RetentionDays = int(v)
	}
}

// Todo (待办). The master switch defaults to ON: a bool zero value would
// silently hide the tab for an install that never wrote the key.
//
// Retention defaults to OFF (deleting todos is irreversible), but the day
// count defaults to 30 anyway so flipping the switch has an immediate effect.
func defaultTodo(cfg *model.Config, present func(string) bool) {
	if !present("todo.enabled") {
		cfg.Todo.Enabled = true
	}
	if cfg.Todo.RetentionDays <= 0 {
		cfg.Todo.RetentionDays = 30
	}
	if cfg.Todo.RetentionDays > model.MaxTodoRetentionDays {
		cfg.Todo.RetentionDays = model.MaxTodoRetentionDays
	}
}
