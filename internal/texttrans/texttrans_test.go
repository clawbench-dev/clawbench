package texttrans

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/store"
	"clawbench/internal/summarize"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func setupDB(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(dbschema.TextTranslationsDDL)
	require.NoError(t, err)
	restore := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		restore()
		_ = db.Close()
	})
}

// stubAsk replaces the model call and records the prompt it received.
func stubAsk(t *testing.T, answer string, err error, calls *int, capture *[2]string) {
	t.Helper()
	origNew, origAsk := newSummarizer, askLossless
	newSummarizer = func() summarize.Summarizer { return fakeSummarizer{} }
	askLossless = func(_ context.Context, _ summarize.Summarizer, systemPrompt, contextBlock, question string, _ int) (string, error) {
		if calls != nil {
			*calls++
		}
		if capture != nil {
			*capture = [2]string{systemPrompt, question}
		}
		return answer, err
	}
	t.Cleanup(func() { newSummarizer, askLossless = origNew, origAsk })
}

type fakeSummarizer struct{}

func (fakeSummarizer) Summarize(context.Context, string, string) (string, error) { return "", nil }

func TestTranslateUsesPromptAndCaches(t *testing.T) {
	setupDB(t)
	calls := 0
	var capture [2]string
	stubAsk(t, "  译文  ", nil, &calls, &capture)

	got, err := Translate(context.Background(), "## Title\n\nBody", "zh", false)
	require.NoError(t, err)
	assert.Equal(t, "译文", got.Text)
	assert.Equal(t, "zh", got.TargetLang)
	assert.Equal(t, 1, calls)
	assert.Contains(t, capture[0], "technical translator")
	assert.Equal(t, "Translate the text above into Simplified Chinese.", capture[1])

	// Same text, same language: answered from the cache.
	cached, err := Translate(context.Background(), "## Title\n\nBody", "zh", false)
	require.NoError(t, err)
	assert.Equal(t, got.Text, cached.Text)
	assert.Equal(t, 1, calls)

	// An edited text is a different cache entry.
	_, err = Translate(context.Background(), "## Title\n\nBody!", "zh", false)
	require.NoError(t, err)
	assert.Equal(t, 2, calls)
}

func TestTranslateRefreshBypassesCache(t *testing.T) {
	setupDB(t)
	calls := 0
	stubAsk(t, "第一版", nil, &calls, nil)
	_, err := Translate(context.Background(), "text", "zh", false)
	require.NoError(t, err)

	stubAsk(t, "第二版", nil, &calls, nil)
	got, err := Translate(context.Background(), "text", "zh", true)
	require.NoError(t, err)
	assert.Equal(t, "第二版", got.Text)
	assert.Equal(t, 2, calls)
}

func TestTranslateRejectsUnsupportedLanguage(t *testing.T) {
	setupDB(t)
	_, err := Translate(context.Background(), "text", "xx", false)
	assert.ErrorIs(t, err, ErrUnsupportedLang)
}

func TestTranslateRejectsEmptyText(t *testing.T) {
	setupDB(t)
	_, err := Translate(context.Background(), "   \n ", "zh", false)
	assert.ErrorIs(t, err, ErrEmptyText)
}

func TestTranslateWithoutModel(t *testing.T) {
	setupDB(t)
	origNew := newSummarizer
	newSummarizer = func() summarize.Summarizer { return nil }
	t.Cleanup(func() { newSummarizer = origNew })

	_, err := Translate(context.Background(), "text", "zh", false)
	assert.ErrorIs(t, err, ErrNoModel)
}

func TestTranslateRejectsOverlongText(t *testing.T) {
	setupDB(t)
	line := strings.Repeat("x", ChunkRunes-1) + "\n"
	calls := 0
	stubAsk(t, "ok", nil, &calls, nil)

	_, err := Translate(context.Background(), strings.Repeat(line, MaxChunks+1), "zh", false)
	assert.ErrorIs(t, err, ErrTooLong)
	assert.Equal(t, 0, calls, "an overlong text must fail before spending model calls")
}

func TestTranslateProviderFailure(t *testing.T) {
	setupDB(t)
	stubAsk(t, "", errors.New("connection reset"), nil, nil)
	_, err := Translate(context.Background(), "text", "zh", false)
	assert.ErrorIs(t, err, ErrModelFailed)

	stubAsk(t, "   ", nil, nil, nil)
	_, err = Translate(context.Background(), "text", "zh", false)
	assert.ErrorIs(t, err, ErrModelFailed)
}

func TestTranslateTruncatedOutput(t *testing.T) {
	setupDB(t)
	stubAsk(t, "", summarize.ErrOutputTruncated, nil, nil)
	_, err := Translate(context.Background(), "text", "zh", false)
	assert.ErrorIs(t, err, ErrTooLong)
}

func TestSplitChunksKeepsEverything(t *testing.T) {
	first := strings.Repeat("A", ChunkRunes)
	second := strings.Repeat("B", ChunkRunes)
	chunks := SplitChunks(first + "\n" + second)
	require.Len(t, chunks, 2)
	assert.Equal(t, first, chunks[0])
	assert.Equal(t, second, chunks[1])

	// A single paragraph longer than the budget is cut, not dropped.
	long := SplitChunks(strings.Repeat("c", ChunkRunes*2))
	require.Len(t, long, 2)
	assert.Equal(t, ChunkRunes*2, len([]rune(strings.Join(long, ""))))
}
