package chatcontent

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtractPlainText(t *testing.T) {
	assert.Equal(t, "hello", ExtractPlainText("hello"))
	assert.Equal(t, "a\n\nb", ExtractPlainText(`{"blocks":[{"type":"text","text":"a"},{"type":"thinking","text":"secret"},{"type":"text","text":"b"}]}`))
	assert.Equal(t, "从 ACP 来的", ExtractPlainText(`{"content":{"text":"从 ACP 来的","type":"text"},"sessionUpdate":"user_message_chunk"}`))
	assert.Equal(t, "", ExtractPlainText(`{"blocks":[]}`), "a recognized wrapper with no text reads as empty")
}

func TestTruncateRunes(t *testing.T) {
	assert.Equal(t, "abc", TruncateRunes("abc", 5))
	assert.Equal(t, "ab…", TruncateRunes("abcdef", 2))
	assert.Equal(t, "", TruncateRunes("abc", 0))
}

func TestPreview(t *testing.T) {
	assert.Equal(t, "", Preview("", false))
	assert.Equal(t, "plain answer", Preview("plain answer", false))
	assert.Equal(t, "the conclusion", Preview(`{"blocks":[{"type":"tool_use","name":"Bash"},{"type":"text","text":"the conclusion"}]}`, false))

	tagged := "{\"blocks\":[{\"type\":\"text\",\"text\":\"公开内容\\n```cb-schedule\\n{\\\"schedule\\\":\\\"group-mention\\\",\\\"data\\\":{\\\"targets\\\":[\\\"A\\\"],\\\"private\\\":true,\\\"text\\\":\\\"SECRET\\\"}}\\n```\"}]}"
	assert.NotContains(t, Preview(tagged, true), "SECRET", "a group preview must not leak a private mention")
	assert.Contains(t, Preview(tagged, false), "SECRET")
}

func TestSlimThinking(t *testing.T) {
	slim, texts, err := SlimThinking(`{"blocks":[{"type":"thinking","text":"reason"},{"type":"text","text":"answer"}]}`)
	require.NoError(t, err)
	require.Len(t, texts, 1)
	assert.Equal(t, "reason", texts[0].Text)
	assert.NotEmpty(t, texts[0].ThinkID)
	assert.NotContains(t, slim, `"text":"reason"`, "the text must be removed from the content")
	assert.Contains(t, slim, `"think_id"`)

	// Already slim content is returned untouched.
	unchanged := `{"blocks":[{"type":"thinking","think_id":"th_x","done":true}]}`
	got, records, err := SlimThinking(unchanged)
	require.NoError(t, err)
	assert.Equal(t, unchanged, got)
	assert.Empty(t, records)
}
