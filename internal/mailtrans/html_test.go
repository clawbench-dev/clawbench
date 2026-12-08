package mailtrans

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"clawbench/internal/store"
	"clawbench/internal/summarize"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// insertHTMLMessage stores one cached message whose body has both a text and an
// HTML part, the shape a real multipart/alternative mail has.
func insertHTMLMessage(t *testing.T, id int64, text, htmlBody string) error {
	t.Helper()
	_, err := store.WriteExec(
		`INSERT INTO mail_messages (id, account_id, folder_id, uid, subject, body_text, body_html, body_fetched)
		 VALUES (?, 1, 1, ?, 'Subject', ?, ?, 1)`,
		id, id, text, htmlBody,
	)
	return err
}

// stubFragments answers fragment requests with translate() applied to each
// fragment; anything that is not a fragment request gets the plain answer.
func stubFragments(t *testing.T, translate func(string) string, plain string, calls *int) {
	t.Helper()
	origNew, origAsk := newSummarizer, askLossless
	newSummarizer = func() summarize.Summarizer { return fakeSummarizer{} }
	askLossless = func(_ context.Context, _ summarize.Summarizer, _, contextBlock, _ string, _ int) (string, error) {
		if calls != nil {
			*calls++
		}
		const marker = "Fragments (JSON array):\n"
		i := strings.Index(contextBlock, marker)
		if i < 0 {
			return plain, nil
		}
		var items []string
		if err := json.Unmarshal([]byte(contextBlock[i+len(marker):]), &items); err != nil {
			return "", err
		}
		out := make([]string, len(items))
		for k, s := range items {
			out[k] = translate(s)
		}
		b, err := json.Marshal(out)
		return string(b), err
	}
	t.Cleanup(func() { newSummarizer, askLossless = origNew, origAsk })
}

func TestTranslateKeepsMarkup(t *testing.T) {
	setupDB(t)
	err := insertHTMLMessage(t, 20, "Hello world",
		`<p>Hello <b>world</b>!</p><a href="https://example.com/x">Link</a>`)
	require.NoError(t, err)

	calls := 0
	stubFragments(t, func(s string) string { return "译:" + s }, "", &calls)

	got, err := Translate(context.Background(), 20, "zh", false)
	require.NoError(t, err)

	// Tags, attributes and punctuation stay; only the text changed.
	assert.Contains(t, got.BodyHTML, "<p>")
	assert.Contains(t, got.BodyHTML, "<b>")
	assert.Contains(t, got.BodyHTML, `href="https://example.com/x"`)
	assert.Contains(t, got.BodyHTML, "译:Hello")
	assert.Contains(t, got.BodyHTML, "译:world")
	assert.Contains(t, got.BodyHTML, "译:Link")
	assert.Contains(t, got.BodyHTML, "</p>")

	// The plain rendering is kept for callers that cannot render markup.
	assert.Contains(t, got.Body, "译:Hello")
	assert.Contains(t, got.Body, "译:Link")
	assert.Equal(t, 1, calls)
}

func TestTranslateKeepsWhitespaceAroundInlineTags(t *testing.T) {
	setupDB(t)
	err := insertHTMLMessage(t, 21, "", `<p>Hello <b>world</b></p>`)
	require.NoError(t, err)

	stubFragments(t, func(s string) string { return "译:" + s }, "", nil)
	got, err := Translate(context.Background(), 21, "zh", false)
	require.NoError(t, err)

	// "Hello " keeps its trailing space, so the words do not run together.
	assert.Contains(t, got.BodyHTML, "译:Hello <b>译:world</b>")
}

func TestTranslateSkipsStyleAndScriptText(t *testing.T) {
	setupDB(t)
	err := insertHTMLMessage(t, 22, "",
		`<style>.a{color:red}</style><script>var x=1</script><p>Read me</p>`)
	require.NoError(t, err)

	var seen []string
	origNew, origAsk := newSummarizer, askLossless
	newSummarizer = func() summarize.Summarizer { return fakeSummarizer{} }
	askLossless = func(_ context.Context, _ summarize.Summarizer, _, contextBlock, _ string, _ int) (string, error) {
		const marker = "Fragments (JSON array):\n"
		i := strings.Index(contextBlock, marker)
		var items []string
		_ = json.Unmarshal([]byte(contextBlock[i+len(marker):]), &items)
		seen = append(seen, items...)
		out := make([]string, len(items))
		for k := range items {
			out[k] = "译"
		}
		b, _ := json.Marshal(out)
		return string(b), nil
	}
	t.Cleanup(func() { newSummarizer, askLossless = origNew, origAsk })

	_, err = Translate(context.Background(), 22, "zh", false)
	require.NoError(t, err)
	assert.Equal(t, []string{"Read me"}, seen, "css and js must never be sent to the model")
}

func TestTranslateFallsBackWhenFragmentsDoNotAlign(t *testing.T) {
	setupDB(t)
	err := insertHTMLMessage(t, 23, "Hello world", `<p>Hello <b>world</b></p>`)
	require.NoError(t, err)

	// One answer for two fragments: rebuilding the markup would shift text, so
	// the whole mail falls back to the plain-text translation.
	origNew, origAsk := newSummarizer, askLossless
	newSummarizer = func() summarize.Summarizer { return fakeSummarizer{} }
	askLossless = func(_ context.Context, _ summarize.Summarizer, _, contextBlock, _ string, _ int) (string, error) {
		if strings.Contains(contextBlock, "Fragments (JSON array)") {
			return `["only one"]`, nil
		}
		return "纯文本译文", nil
	}
	t.Cleanup(func() { newSummarizer, askLossless = origNew, origAsk })

	got, err := Translate(context.Background(), 23, "zh", false)
	require.NoError(t, err)
	assert.Empty(t, got.BodyHTML)
	assert.Equal(t, "纯文本译文", got.Body)
}

func TestTranslateFallsBackWhenAnswerIsNotJSON(t *testing.T) {
	setupDB(t)
	err := insertHTMLMessage(t, 24, "Hello", `<p>Hello</p>`)
	require.NoError(t, err)

	origNew, origAsk := newSummarizer, askLossless
	newSummarizer = func() summarize.Summarizer { return fakeSummarizer{} }
	askLossless = func(_ context.Context, _ summarize.Summarizer, _, contextBlock, _ string, _ int) (string, error) {
		if strings.Contains(contextBlock, "Fragments (JSON array)") {
			return "这里不是 JSON", nil
		}
		return "纯文本译文", nil
	}
	t.Cleanup(func() { newSummarizer, askLossless = origNew, origAsk })

	got, err := Translate(context.Background(), 24, "zh", false)
	require.NoError(t, err)
	assert.Empty(t, got.BodyHTML)
	assert.Equal(t, "纯文本译文", got.Body)
}

func TestTranslateRejectsOverlongMarkup(t *testing.T) {
	setupDB(t)
	// One paragraph per fragment; more than maxFragmentBatches batches.
	var b strings.Builder
	for i := range (fragmentBatchCount * maxFragmentBatches) + 10 {
		fmt.Fprintf(&b, "<p>para %d</p>", i)
	}
	err := insertHTMLMessage(t, 25, "many", b.String())
	require.NoError(t, err)

	calls := 0
	stubFragments(t, func(s string) string { return s }, "", &calls)
	_, err = Translate(context.Background(), 25, "zh", false)
	assert.ErrorIs(t, err, ErrTooLong)
	assert.Equal(t, 0, calls, "an overlong mail must fail before spending model calls")
}

func TestBatchFragmentsSplitsOnRunesAndCount(t *testing.T) {
	many := make([]fragment, 0, fragmentBatchCount+1)
	for range fragmentBatchCount + 1 {
		many = append(many, fragment{text: "a"})
	}
	assert.Len(t, batchFragments(many), 2)

	long := []fragment{{text: strings.Repeat("x", fragmentBatchRunes)}, {text: "tail"}}
	assert.Len(t, batchFragments(long), 2, "a batch never exceeds the rune budget")
}
