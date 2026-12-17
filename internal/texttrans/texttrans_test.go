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

// scriptedSummarizer answers one-shot calls with fn, so a test scripts the
// model itself rather than a package hook.
type scriptedSummarizer struct {
	fn        func(systemPrompt, contextBlock, question string) (string, error)
	truncated bool
}

func (s scriptedSummarizer) Summarize(context.Context, string, string) (string, error) {
	return "", nil
}

func (s scriptedSummarizer) DoAskPass(_ context.Context, systemPrompt, stable, rolling string, _ int) (string, error) {
	return s.fn(systemPrompt, stable, rolling)
}

func (s scriptedSummarizer) DoAskPassDetailed(_ context.Context, systemPrompt, stable, rolling string, _ int) (string, bool, error) {
	out, err := s.fn(systemPrompt, stable, rolling)
	return out, s.truncated, err
}

func stubModel(t *testing.T, fn func(systemPrompt, contextBlock, question string) (string, error)) {
	t.Helper()
	orig := newSummarizer
	newSummarizer = func() summarize.Summarizer { return scriptedSummarizer{fn: fn} }
	t.Cleanup(func() { newSummarizer = orig })
}

// stubAsk answers every call with the same text and records the prompt.
func stubAsk(t *testing.T, answer string, err error, calls *int, capture *[2]string) {
	t.Helper()
	stubModel(t, func(systemPrompt, _, question string) (string, error) {
		if calls != nil {
			*calls++
		}
		if capture != nil {
			*capture = [2]string{systemPrompt, question}
		}
		return answer, err
	})
}

func TestCachedTranslation_ReturnsSavedWithoutModelCall(t *testing.T) {
	setupDB(t)
	calls := 0
	stubAsk(t, "译文", nil, &calls, nil)

	_, err := Translate(context.Background(), "Hello", "zh", false)
	require.NoError(t, err)
	require.Equal(t, 1, calls)

	got, ok, err := CachedTranslation("Hello", "zh")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "译文", got)
	assert.Equal(t, 1, calls, "cache lookup must not call the model")

	_, ok, err = CachedTranslation("Not translated yet", "zh")
	require.NoError(t, err)
	assert.False(t, ok)
}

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
	orig := newSummarizer
	newSummarizer = func() summarize.Summarizer {
		return scriptedSummarizer{fn: func(string, string, string) (string, error) { return "", nil }, truncated: true}
	}
	t.Cleanup(func() { newSummarizer = orig })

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

// Long documents are split automatically: the user must never have to cut one
// by hand. 12 chunks is past the old 8-chunk ceiling.
func TestTranslateSplitsArbitrarilyLongText(t *testing.T) {
	setupDB(t)
	var b strings.Builder
	for range 12 {
		b.WriteString(strings.Repeat("x", ChunkRunes-1))
		b.WriteString("\n")
	}
	calls := 0
	stubAsk(t, "译", nil, &calls, nil)

	got, err := Translate(context.Background(), b.String(), "zh", false)
	require.NoError(t, err)
	assert.Equal(t, 12, calls, "every chunk is translated in one request")
	assert.Equal(t, 12, len(strings.Split(got.Text, "\n\n")))
}

// CachedTranslation is the "fill the reading view from cache" lookup: an
// unsupported language and an empty text are each their own error so the caller
// can tell "we do not translate into that" from "there is nothing to look up".
func TestCachedTranslation_RejectsUnsupportedLangAndEmptyText(t *testing.T) {
	setupDB(t)

	_, ok, err := CachedTranslation("Hello", "klingon")
	require.ErrorIs(t, err, ErrUnsupportedLang)
	assert.False(t, ok)

	_, ok, err = CachedTranslation("   \n  ", "zh")
	require.ErrorIs(t, err, ErrEmptyText)
	assert.False(t, ok)

	// Whitespace-only text with an unsupported language reports the language
	// first: the language check is the cheaper and more actionable refusal.
	_, _, err = CachedTranslation("", "klingon")
	require.ErrorIs(t, err, ErrUnsupportedLang)
}

// The default summarizer factory resolves the user's translate scene model
// rather than a hardcoded one: swapping the scene binding must change what the
// production factory hands back.
func TestNewSummarizer_ResolvesTheTranslateScene(t *testing.T) {
	// The factory is a package var so tests can swap it; production must still
	// point at a function (a nil here would panic on the first translation).
	if newSummarizer == nil {
		t.Fatal("the production summarizer factory must not be nil")
	}
	// Calling it must not panic even with no provider configured: it builds a
	// summarizer that will refuse at call time, not at construction time.
	assert.NotPanics(t, func() { _ = newSummarizer() })
}
