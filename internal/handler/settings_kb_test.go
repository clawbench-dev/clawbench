package handler

import (
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/require"
)

func TestKBConfigPatch(t *testing.T) {
	orig := model.ConfigInstance
	t.Cleanup(func() { model.ConfigInstance = orig })

	patch := map[string]any{
		"kb": map[string]any{
			"enabled":          false,
			"max_file_mb":      float64(100),
			"max_text_mb":      float64(30),
			"poll_interval":    "3s",
			"embed_batch_size": float64(8),
		},
	}

	fields, err := validatePatchFields(patch, "")
	require.NoError(t, err)
	require.Contains(t, fields, "kb.max_file_mb")
	require.Contains(t, fields, "kb.embed_batch_size")

	require.NoError(t, validatePatchValues(patch))
	applyConfigPatch(patch)

	kb := model.ConfigInstance.KB
	require.False(t, kb.Enabled)
	require.Equal(t, 100, kb.MaxFileMB)
	require.Equal(t, 30, kb.MaxTextMB)
	require.Equal(t, "3s", kb.PollInterval)
	require.Equal(t, 8, kb.EmbedBatchSize)
}

func TestKBConfigValidationRejectsOutOfRange(t *testing.T) {
	cases := []map[string]any{
		{"kb": map[string]any{"max_file_mb": float64(0)}},
		{"kb": map[string]any{"max_text_mb": float64(1000)}},
		{"kb": map[string]any{"embed_batch_size": float64(0)}},
	}
	for _, patch := range cases {
		require.Error(t, validatePatchValues(patch), "patch should be rejected: %v", patch)
	}
}
