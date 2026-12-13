package selfimprove

import (
	"testing"
	"time"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecordTurn_WritesOneDraftPerTurn(t *testing.T) {
	useTempDataDir(t)
	model.ConfigInstance.SelfImprove.Enabled = true
	t.Cleanup(func() { model.ConfigInstance.SelfImprove.Enabled = false })

	blocks := []model.ContentBlock{
		{Type: "thinking", Text: "scratchpad that must not be recorded"},
		{Type: "text", Text: "修好了"},
		{Type: "tool_use", Name: "bash", Status: "error"},
		{Type: "tool_use", Name: "read", Status: "success"},
	}
	RecordTurn(7, "sess-1", "builtin", "把那个按钮修一下", blocks, "ok")

	drafts, err := ReadDrafts(7, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, drafts, 1)
	d := drafts[0]
	assert.Equal(t, "把那个按钮修一下", d.User)
	assert.Equal(t, "修好了", d.Assistant)
	assert.NotContains(t, d.Assistant, "scratchpad")
	assert.Equal(t, []string{"bash:error", "read"}, d.Tools)

	// A different project keeps its own notes: a rule learned here must not
	// leak into another project's nightly pass.
	other, err := ReadDrafts(8, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Empty(t, other)
}

func TestRecordTurn_SkipsWhenDisabledOrNoUserText(t *testing.T) {
	useTempDataDir(t)
	model.ConfigInstance.SelfImprove.Enabled = false
	RecordTurn(7, "s", "a", "hi", nil, "ok")
	drafts, err := ReadDrafts(7, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Empty(t, drafts)

	model.ConfigInstance.SelfImprove.Enabled = true
	RecordTurn(7, "s", "a", "   ", nil, "ok")
	drafts, err = ReadDrafts(7, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Empty(t, drafts)
}

func TestDraftProjectIDs(t *testing.T) {
	useTempDataDir(t)
	model.ConfigInstance.SelfImprove.Enabled = true
	RecordTurn(4, "s", "a", "x", nil, "ok")
	RecordTurn(9, "s", "a", "y", nil, "ok")

	got := draftProjectIDs()
	assert.Equal(t, []int64{4, 9}, got)
}
