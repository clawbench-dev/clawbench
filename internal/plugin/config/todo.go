package config

import "clawbench/internal/model"

// Todo 的配置声明。
var Todo = &Feature{
	ID: "todo",
	Fields: map[string]bool{
		"todo.enabled": true,
	},
	Validate: validateTodo,
	Defaults: defaultTodo,
	Apply:    applyTodo,
}

func validateTodo(_ map[string]any) error {
	// 只有一个布尔开关，类型已在解析阶段保证，没有额外校验。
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
}

// Todo (待办). The master switch defaults to ON: a bool zero value would
// silently hide the tab for an install that never wrote the key.
func defaultTodo(cfg *model.Config, present func(string) bool) {
	if !present("todo.enabled") {
		cfg.Todo.Enabled = true
	}
}
