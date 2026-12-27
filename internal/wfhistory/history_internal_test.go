package wfhistory

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/model"
)

func TestPlaceholders(t *testing.T) {
	assert.Equal(t, "", placeholders(0))
	assert.Equal(t, "", placeholders(-3))
	assert.Equal(t, "?", placeholders(1))
	assert.Equal(t, "?,?,?", placeholders(3))
}

func TestUnmarshalFilesJSON(t *testing.T) {
	assert.Nil(t, unmarshalFilesJSON("not json"))
	assert.Nil(t, unmarshalFilesJSON(""))
	entries := unmarshalFilesJSON(`[{"path":"/a/b.txt"},{"path":"/c","isDir":true}]`)
	require.Len(t, entries, 2)
	assert.Equal(t, "/a/b.txt", entries[0].Path)
	assert.True(t, entries[1].IsDir)
}

func TestScanChatMessageWithSession(t *testing.T) {
	// 扫描失败时把错误原样返回。
	_, err := scanChatMessageWithSession(func(dest ...any) error {
		return errors.New("boom")
	})
	require.Error(t, err)

	// 正常一行：files 列解出来，布尔列从整数转出来，session_id 盖上。
	var got model.ChatMessage
	var seenDest int
	scan := func(dest ...any) error {
		seenDest = len(dest)
		*dest[0].(*int64) = 42
		*dest[1].(*string) = "assistant"
		*dest[2].(*string) = "你好"
		files := `[{"path":"/x/y.md"}]`
		*dest[3].(**string) = &files
		*dest[4].(*string) = "claude"
		*dest[5].(*int) = 1
		*dest[6].(*time.Time) = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		*dest[7].(*int) = 1
		*dest[8].(*string) = "agent-1"
		*dest[9].(*int) = 1
		*dest[10].(*string) = "scheduled"
		*dest[11].(*string) = "sess-node"
		return nil
	}
	got, err = scanChatMessageWithSession(scan)
	require.NoError(t, err)
	assert.Equal(t, 12, seenDest)
	assert.Equal(t, int64(42), got.ID)
	assert.Equal(t, "assistant", got.Role)
	assert.Equal(t, "你好", got.Content)
	assert.True(t, got.Streaming)
	assert.True(t, got.Indexed)
	assert.True(t, got.Injected)
	assert.Equal(t, "scheduled", got.Source)
	assert.Equal(t, "sess-node", got.SessionID)
	require.Len(t, got.Files, 1)
	assert.Equal(t, "/x/y.md", got.Files[0].Path)

	// files 列为空串时不解码。
	got, err = scanChatMessageWithSession(func(dest ...any) error {
		*dest[0].(*int64) = 1
		*dest[1].(*string) = "user"
		*dest[2].(*string) = "x"
		*dest[3].(**string) = nil
		*dest[4].(*string) = "claude"
		*dest[5].(*int) = 0
		*dest[6].(*time.Time) = time.Time{}
		*dest[7].(*int) = 0
		*dest[8].(*string) = ""
		*dest[9].(*int) = 0
		*dest[10].(*string) = ""
		*dest[11].(*string) = "s"
		return nil
	})
	require.NoError(t, err)
	assert.Nil(t, got.Files)
}
