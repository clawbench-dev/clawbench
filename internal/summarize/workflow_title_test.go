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
