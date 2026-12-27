package model_test

import (
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
)

// PublishCompactionSnapshot installs a copy that lock-free readers pick up, so
// the value handed in must not alias the stored one (a caller mutating its own
// struct afterwards must not change what the built-in backend reads).
func TestCompactionSnapshot_RoundTripAndIsACopy(t *testing.T) {
	t.Cleanup(func() { model.PublishCompactionSnapshot(model.CompactionConfig{}) })

	cfg := model.CompactionConfig{Enabled: true, ReserveTokens: 1234, KeepRecentTokens: -1}
	model.PublishCompactionSnapshot(cfg)

	got := model.CompactionSettingsSnapshot()
	assert.Equal(t, cfg, got)

	// Mutating the caller's struct afterwards must not leak into the snapshot.
	cfg.ReserveTokens = 9999
	assert.Equal(t, 1234, model.CompactionSettingsSnapshot().ReserveTokens)

	// Publishing an explicit zero replaces the previous value.
	model.PublishCompactionSnapshot(model.CompactionConfig{})
	assert.Equal(t, model.CompactionConfig{}, model.CompactionSettingsSnapshot())
}

// Configured reports whether the user ever wrote the block: the zero value
// means "never configured" (keep compaction on), not "turned off".
func TestCompactionConfig_Configured(t *testing.T) {
	assert.False(t, (model.CompactionConfig{}).Configured())
	assert.True(t, model.CompactionConfig{Enabled: true}.Configured())
	assert.True(t, model.CompactionConfig{ReserveTokens: 1}.Configured())
	assert.True(t, model.CompactionConfig{KeepRecentTokens: -1}.Configured())
}
