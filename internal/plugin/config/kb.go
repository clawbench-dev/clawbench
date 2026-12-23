package config

import (
	"errors"

	"clawbench/internal/model"
)

// KB 的配置声明。
var KB = &Feature{
	ID: "kb",
	Fields: map[string]bool{
		"kb.enabled":          true,
		"kb.max_file_mb":      true,
		"kb.max_text_mb":      true,
		"kb.poll_interval":    true,
		"kb.embed_batch_size": true,
	},
	Validate: validateKB,
	Defaults: defaultKB,
	Apply:    applyKB,
}

func validateKB(patch map[string]any) error {
	kbVal, ok := section(patch, "kb")
	if !ok {
		return nil
	}
	// 表驱动：每加一个边界只加一行，避免把一个函数堆成 19 条分支。
	bounds := []struct {
		key      string
		min, max float64
		message  string
	}{
		{"max_file_mb", 1, 1024, "kb.max_file_mb must be between 1 and 1024"},
		{"max_text_mb", 1, 512, "kb.max_text_mb must be between 1 and 512"},
		{"embed_batch_size", 1, 128, "kb.embed_batch_size must be between 1 and 128"},
	}
	for _, b := range bounds {
		if v, ok := kbVal[b.key].(float64); ok && (v < b.min || v > b.max) {
			return errors.New(b.message)
		}
	}
	return nil
}

func applyKB(cfg *model.Config, patch map[string]any) {
	kbVal, ok := section(patch, "kb")
	if !ok {
		return
	}
	if v, ok := kbVal["enabled"].(bool); ok {
		cfg.KB.Enabled = v
	}
	if v, ok := kbVal["max_file_mb"].(float64); ok {
		cfg.KB.MaxFileMB = int(v)
	}
	if v, ok := kbVal["max_text_mb"].(float64); ok {
		cfg.KB.MaxTextMB = int(v)
	}
	if v, ok := kbVal["poll_interval"].(string); ok {
		cfg.KB.PollInterval = v
	}
	if v, ok := kbVal["embed_batch_size"].(float64); ok {
		cfg.KB.EmbedBatchSize = int(v)
	}
}

// KB (knowledge base). Bool zero-value trap: the master switch defaults to true
// when absent.
func defaultKB(cfg *model.Config, present func(string) bool) {
	if !present("kb.enabled") {
		cfg.KB.Enabled = true
	}
	if cfg.KB.MaxFileMB <= 0 {
		cfg.KB.MaxFileMB = 50
	}
	if cfg.KB.MaxTextMB <= 0 {
		cfg.KB.MaxTextMB = 20
	}
	if cfg.KB.PollInterval == "" {
		cfg.KB.PollInterval = "2s"
	}
	if cfg.KB.EmbedBatchSize <= 0 {
		cfg.KB.EmbedBatchSize = 16
	}
}
