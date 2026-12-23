package chatcontent

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtractPlainText_EdgeShapes(t *testing.T) {
	assert.Equal(t, "", ExtractPlainText(""))
	assert.Equal(t, "   ", ExtractPlainText("   "))
	assert.Equal(t, "{bad", ExtractPlainText("{bad"))
	assert.Equal(t, `{"foo":1}`, ExtractPlainText(`{"foo":1}`))
	assert.Equal(t, "hi", ExtractPlainText(`[{"type":"text","text":"hi"}]`))
	assert.Equal(t, "", ExtractPlainText("[]"))
	assert.Equal(t, "deep", ExtractPlainText(`{"blocks":[{"type":"text","text":"{\"content\":{\"text\":\"deep\"},\"sessionUpdate\":\"x\"}"}]}`))
	assert.Equal(t, "plain", ExtractPlainText(`["plain"]`))
	assert.Equal(t, "hi", ExtractPlainText(`[["hi"]]`))
	assert.Equal(t, "", ExtractPlainText(`{"blocks":[123]}`))
	assert.Equal(t, "", ExtractPlainText(`[123]`))
}

func TestSlimThinking_EdgeShapes(t *testing.T) {
	_, _, err := SlimThinking("not json")
	require.Error(t, err)

	out, texts, err := SlimThinking(`{"blocks":"not-an-array"}`)
	require.NoError(t, err)
	assert.Equal(t, `{"blocks":"not-an-array"}`, out)
	assert.Empty(t, texts)

	out, texts, err = SlimThinking(`{"blocks":[{"type":"thinking","text":"r","think_id":"tid","in_progress":true}]}`)
	require.NoError(t, err)
	require.Len(t, texts, 1)
	assert.Equal(t, "tid", texts[0].ThinkID)
	assert.NotContains(t, out, `"in_progress"`)
	assert.Contains(t, out, `"done":true`)
}
