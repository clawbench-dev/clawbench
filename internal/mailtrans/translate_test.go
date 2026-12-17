package mailtrans

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/mailstore"
	"clawbench/internal/store"
	"clawbench/internal/summarize"
	"clawbench/internal/texttrans"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

// setupDB gives the package its own in-memory database with the mail schema.
func setupDB(t *testing.T) {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(dbschema.MailDDL)
	require.NoError(t, err)
	restore := store.SetDBForTest(db, db)
	t.Cleanup(func() {
		restore()
		_ = db.Close()
	})
}

// seedMessage inserts one cached message. bodyFetched=false models a message
// whose body has not been downloaded yet.
func seedMessage(t *testing.T, id int64, subject, body string, bodyFetched bool) {
	t.Helper()
	fetched := 0
	if bodyFetched {
		fetched = 1
	}
	_, err := store.WriteExec(
		`INSERT INTO mail_messages (id, account_id, folder_id, uid, subject, body_text, body_fetched)
		 VALUES (?, 1, 1, ?, ?, ?, ?)`,
		id, id, subject, body, fetched,
	)
	require.NoError(t, err)
}

// scriptedSummarizer answers one-shot calls with fn. Tests script the model at
// this level rather than swapping a package hook, because the plain and the
// markup paths both go through summarize.AskAboutContextLossless and must see
// the same answer.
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

// stubAsk answers every call with the same text and records what was sent.
func stubAsk(t *testing.T, answer string, err error, calls *int, capture *[3]string) {
	t.Helper()
	stubModel(t, func(systemPrompt, contextBlock, question string) (string, error) {
		if calls != nil {
			*calls++
		}
		if capture != nil {
			*capture = [3]string{systemPrompt, contextBlock, question}
		}
		return answer, err
	})
}

func TestTranslateUsesPromptAndCaches(t *testing.T) {
	setupDB(t)
	seedMessage(t, 7, "Quarterly report", "Hello team,\n\nThe report is attached.", true)

	calls := 0
	var capture [3]string
	stubAsk(t, "  大家好，\n\n报告见附件。  ", nil, &calls, &capture)

	got, err := Translate(context.Background(), 7, "zh", false)
	require.NoError(t, err)
	assert.Equal(t, "大家好，\n\n报告见附件。", got.Body)
	assert.Equal(t, "zh", got.TargetLang)
	assert.Equal(t, int64(7), got.MessageID)
	assert.Equal(t, 1, calls)

	// The prompt carries the mail's subject and body, and names the target
	// language rather than the bare code.
	assert.Contains(t, capture[0], "professional email translator")
	assert.Contains(t, capture[1], "Subject: Quarterly report")
	assert.Contains(t, capture[1], "The report is attached.")
	assert.Equal(t, "Translate the email body above into Simplified Chinese.", capture[2])

	// Second call is served from the cache: no second model call.
	cached, err := Translate(context.Background(), 7, "zh", false)
	require.NoError(t, err)
	assert.Equal(t, got.Body, cached.Body)
	assert.Equal(t, 1, calls)

	// A different language is a different cache entry.
	_, err = Translate(context.Background(), 7, "ja", false)
	require.NoError(t, err)
	assert.Equal(t, 2, calls)
}

func TestTranslateRefreshBypassesCache(t *testing.T) {
	setupDB(t)
	seedMessage(t, 8, "Hi", "Body", true)

	calls := 0
	stubAsk(t, "第一版", nil, &calls, nil)
	_, err := Translate(context.Background(), 8, "zh", false)
	require.NoError(t, err)

	stubAsk(t, "第二版", nil, &calls, nil)
	got, err := Translate(context.Background(), 8, "zh", true)
	require.NoError(t, err)
	assert.Equal(t, "第二版", got.Body)
	assert.Equal(t, 2, calls)

	// The refresh replaced the cached row instead of adding one.
	cached, found, err := mailstore.GetMailTranslation(8, "zh")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "第二版", cached.Body)
}

func TestTranslateRejectsUnsupportedLanguage(t *testing.T) {
	setupDB(t)
	_, err := Translate(context.Background(), 1, "xx", false)
	assert.ErrorIs(t, err, ErrUnsupportedLang)
}

func TestTranslateWithoutModel(t *testing.T) {
	setupDB(t)
	seedMessage(t, 9, "Hi", "Body", true)

	origNew := newSummarizer
	newSummarizer = func() summarize.Summarizer { return nil }
	t.Cleanup(func() { newSummarizer = origNew })

	_, err := Translate(context.Background(), 9, "en", false)
	assert.ErrorIs(t, err, ErrNoModel)
}

func TestTranslateWithoutBody(t *testing.T) {
	setupDB(t)

	// Never fetched: the reader has not opened it, so there is nothing to read.
	seedMessage(t, 10, "Hi", "", false)
	_, err := Translate(context.Background(), 10, "zh", false)
	assert.ErrorIs(t, err, ErrNoBody)

	// Fetched but empty.
	seedMessage(t, 11, "Empty", "", true)
	_, err = Translate(context.Background(), 11, "zh", false)
	assert.ErrorIs(t, err, ErrNoBody)
}

func TestTranslateTruncatedOutputIsAnError(t *testing.T) {
	setupDB(t)
	seedMessage(t, 12, "Hi", "Body", true)

	orig := newSummarizer
	newSummarizer = func() summarize.Summarizer {
		return scriptedSummarizer{fn: func(string, string, string) (string, error) { return "", nil }, truncated: true}
	}
	t.Cleanup(func() { newSummarizer = orig })

	_, err := Translate(context.Background(), 12, "zh", false)
	assert.ErrorIs(t, err, ErrTooLong)

	// A truncated answer is not cached: the next attempt must call the model.
	_, found, err := mailstore.GetMailTranslation(12, "zh")
	require.NoError(t, err)
	assert.False(t, found)
}

func TestTranslateProviderFailure(t *testing.T) {
	setupDB(t)
	seedMessage(t, 13, "Hi", "Body", true)

	stubAsk(t, "", errors.New("connection reset"), nil, nil)
	_, err := Translate(context.Background(), 13, "zh", false)
	assert.ErrorIs(t, err, ErrModelFailed)

	// An empty answer is a failure too, not an empty translation.
	stubAsk(t, "   ", nil, nil, nil)
	_, err = Translate(context.Background(), 13, "zh", false)
	assert.ErrorIs(t, err, ErrModelFailed)
}

func TestTranslateUsesHTMLWhenTextIsMissing(t *testing.T) {
	setupDB(t)
	_, err := store.WriteExec(
		`INSERT INTO mail_messages (id, account_id, folder_id, uid, subject, body_html, body_fetched)
		 VALUES (14, 1, 1, 14, 'Newsletter', '<p>Hello <b>world</b></p>', 1)`,
	)
	require.NoError(t, err)

	var capture [3]string
	stubAsk(t, "你好世界", nil, nil, &capture)
	_, err = Translate(context.Background(), 14, "zh", false)
	require.NoError(t, err)
	assert.Contains(t, capture[1], "Hello")
	assert.Contains(t, capture[1], "world")
}

func TestTranslateSplitsLongBodyAndJoinsParts(t *testing.T) {
	setupDB(t)
	first := strings.Repeat("A", texttrans.ChunkRunes)
	second := strings.Repeat("B", texttrans.ChunkRunes)
	seedMessage(t, 15, "Long", first+"\n"+second, true)

	var questions []string
	var bodies []string
	stubModel(t, func(_, contextBlock, question string) (string, error) {
		questions = append(questions, question)
		bodies = append(bodies, contextBlock)
		return "译文" + string(rune('0'+len(questions))), nil
	})

	got, err := Translate(context.Background(), 15, "zh", false)
	require.NoError(t, err)

	// Two chunks, each named as part of the same mail, joined in order.
	require.Len(t, questions, 2)
	assert.Equal(t, "Translate part 1 of 2 of the email body above into Simplified Chinese.", questions[0])
	assert.Equal(t, "Translate part 2 of 2 of the email body above into Simplified Chinese.", questions[1])
	assert.Equal(t, "译文1\n\n译文2", got.Body)

	// No content was dropped: the first chunk is the first half, the second
	// chunk the second half.
	assert.Contains(t, bodies[0], strings.Repeat("A", 100))
	assert.NotContains(t, bodies[0], strings.Repeat("B", 100))
	assert.Contains(t, bodies[1], strings.Repeat("B", 100))
}

func TestTranslateRejectsOverlongMail(t *testing.T) {
	setupDB(t)
	// One paragraph per line, enough lines to exceed texttrans.MaxChunks chunks.
	line := strings.Repeat("x", texttrans.ChunkRunes-1) + "\n"
	seedMessage(t, 16, "Huge", strings.Repeat(line, texttrans.MaxChunks+1), true)

	calls := 0
	stubAsk(t, "ok", nil, &calls, nil)
	_, err := Translate(context.Background(), 16, "zh", false)
	assert.ErrorIs(t, err, ErrTooLong)
	assert.Equal(t, 0, calls, "an overlong mail must fail before spending model calls")
}

// The production summarizer factory resolves the user's translate scene model
// instead of a hardcoded one, and must be non-nil so the first translation does
// not panic.
func TestNewSummarizer_IsAProductionFactory(t *testing.T) {
	if newSummarizer == nil {
		t.Fatal("the production summarizer factory must not be nil")
	}
	// Constructing it with no provider configured must not panic: the refusal
	// happens when the model is actually called.
	assert.NotPanics(t, func() { _ = newSummarizer() })
}
