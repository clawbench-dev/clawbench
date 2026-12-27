package summarize

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeWorkflowNamer struct {
	out     string
	err     error
	payload string
}

func (f *fakeWorkflowNamer) Summarize(context.Context, string, string) (string, error) {
	return "", nil
}

func (f *fakeWorkflowNamer) DoRecommendPass(_ context.Context, _, _, rolling string) (string, error) {
	f.payload = rolling
	return f.out, f.err
}

func TestGenerateWorkflowName(t *testing.T) {
	t.Run("provider missing", func(t *testing.T) {
		_, err := GenerateWorkflowName(context.Background(), &plainSummarizer{text: "x"}, "name: demo", "zh")
		require.Error(t, err)
	})
	t.Run("empty definition", func(t *testing.T) {
		_, err := GenerateWorkflowName(context.Background(), &fakeWorkflowNamer{out: "demo"}, "   ", "zh")
		require.Error(t, err)
	})
	t.Run("long definition is truncated", func(t *testing.T) {
		f := &fakeWorkflowNamer{out: "长流程"}
		def := strings.Repeat("节点定义", maxTitlePayloadRunes)
		got, err := GenerateWorkflowName(context.Background(), f, def, "zh")
		require.NoError(t, err)
		assert.Equal(t, "长流程", got)
		assert.Contains(t, f.payload, "WORKFLOW DEFINITION")
		assert.Less(t, len([]rune(f.payload)), len([]rune(def)))
	})
	t.Run("provider error is returned", func(t *testing.T) {
		want := errors.New("boom")
		_, err := GenerateWorkflowName(context.Background(), &fakeWorkflowNamer{err: want}, "name: demo", "zh")
		assert.ErrorIs(t, err, want)
	})
	t.Run("json envelope is rejected", func(t *testing.T) {
		_, err := GenerateWorkflowName(context.Background(), &fakeWorkflowNamer{out: `{"choices":[{"message":{"content":"demo"}}]}`}, "name: demo", "zh")
		require.Error(t, err)
	})
	t.Run("empty sanitized name is rejected", func(t *testing.T) {
		_, err := GenerateWorkflowName(context.Background(), &fakeWorkflowNamer{out: "   "}, "name: demo", "zh")
		require.Error(t, err)
	})
}

func TestGenerateWorkflowNameFromRequest(t *testing.T) {
	t.Run("payload is framed as user request data", func(t *testing.T) {
		f := &fakeWorkflowNamer{out: "周报整理"}
		got, err := GenerateWorkflowNameFromRequest(context.Background(), f, "帮我把这周的周报整理成三条要点", "zh")
		require.NoError(t, err)
		assert.Equal(t, "周报整理", got)
		assert.Contains(t, f.payload, "BEGIN USER REQUEST")
		assert.Contains(t, f.payload, "帮我把这周的周报整理成三条要点")
		assert.Contains(t, f.payload, "END USER REQUEST")
	})
	t.Run("long request is truncated", func(t *testing.T) {
		f := &fakeWorkflowNamer{out: "长需求"}
		req := strings.Repeat("需求内容", maxTitlePayloadRunes)
		_, err := GenerateWorkflowNameFromRequest(context.Background(), f, req, "zh")
		require.NoError(t, err)
		assert.Less(t, len([]rune(f.payload)), len([]rune(req)))
	})
	t.Run("empty request is rejected", func(t *testing.T) {
		_, err := GenerateWorkflowNameFromRequest(context.Background(), &fakeWorkflowNamer{out: "x"}, "   ", "zh")
		require.Error(t, err)
	})
	t.Run("provider missing", func(t *testing.T) {
		_, err := GenerateWorkflowNameFromRequest(context.Background(), &plainSummarizer{text: "x"}, "需求", "zh")
		require.Error(t, err)
	})
	t.Run("empty sanitized name is rejected", func(t *testing.T) {
		_, err := GenerateWorkflowNameFromRequest(context.Background(), &fakeWorkflowNamer{out: "  "}, "需求", "zh")
		require.Error(t, err)
	})
}
