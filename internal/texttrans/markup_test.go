package texttrans

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubFragments answers fragment requests with "译:" + the fragment and counts
// the calls; `sent` collects every fragment batch the model saw.
func stubFragments(t *testing.T, calls *int, sent *[][]string) {
	t.Helper()
	stubModel(t, func(_, contextBlock, _ string) (string, error) {
		if calls != nil {
			*calls++
		}
		const marker = "Fragments (JSON array):\n"
		i := strings.Index(contextBlock, marker)
		if i < 0 {
			return "", fmt.Errorf("not a fragment request: %q", contextBlock)
		}
		var items []string
		if err := json.Unmarshal([]byte(contextBlock[i+len(marker):]), &items); err != nil {
			return "", err
		}
		if sent != nil {
			*sent = append(*sent, items)
		}
		out := make([]string, len(items))
		for k, s := range items {
			out[k] = "译:" + s
		}
		b, err := json.Marshal(out)
		return string(b), err
	})
}

func TestTranslateMarkupKeepsTagsAndCaches(t *testing.T) {
	setupDB(t)
	calls := 0
	stubFragments(t, &calls, nil)

	html := `<p>Hello <b>world</b>!</p><a href="https://example.com">Link</a>`
	out, err := TranslateMarkup(context.Background(), html, "zh", false)
	require.NoError(t, err)
	assert.Contains(t, out, "<p>")
	assert.Contains(t, out, "<b>")
	assert.Contains(t, out, `href="https://example.com"`)
	assert.Contains(t, out, "译:Hello")
	assert.Contains(t, out, "译:world")
	assert.Equal(t, 1, calls)

	// Same document again: answered from the cache.
	cached, err := TranslateMarkup(context.Background(), html, "zh", false)
	require.NoError(t, err)
	assert.Equal(t, out, cached)
	assert.Equal(t, 1, calls)
}

func TestTranslateMarkupRejectsMisalignedAnswer(t *testing.T) {
	setupDB(t)
	stubModel(t, func(_, _, _ string) (string, error) { return `["only one"]`, nil })

	_, err := TranslateMarkup(context.Background(), `<p>Hello <b>world</b></p>`, "zh", false)
	assert.ErrorIs(t, err, ErrHTMLMismatch)
}

func TestTranslateMarkupRejectsOverlongDocument(t *testing.T) {
	setupDB(t)
	var b strings.Builder
	for i := range (fragmentBatchCount * maxFragmentBatches) + 10 {
		fmt.Fprintf(&b, "<p>para %d</p>", i)
	}
	calls := 0
	stubFragments(t, &calls, nil)

	_, err := TranslateMarkup(context.Background(), b.String(), "zh", false)
	assert.ErrorIs(t, err, ErrTooLong)
	assert.Equal(t, 0, calls, "an overlong document must fail before spending model calls")
}

func TestTranslateMarkupRejectsUnsupportedLanguage(t *testing.T) {
	setupDB(t)
	_, err := TranslateMarkup(context.Background(), "<p>x</p>", "xx", false)
	assert.ErrorIs(t, err, ErrUnsupportedLang)
}

func TestTranslateFragmentsCachesPerCell(t *testing.T) {
	setupDB(t)
	calls := 0
	var sent [][]string
	stubFragments(t, &calls, &sent)

	got, err := TranslateFragments(context.Background(), []string{"Name", "Age"}, "zh", false)
	require.NoError(t, err)
	assert.Equal(t, []string{"译:Name", "译:Age"}, got)
	require.Len(t, sent, 1)
	assert.Equal(t, []string{"Name", "Age"}, sent[0])

	// Editing one cell only pays for that cell.
	sent = nil
	got, err = TranslateFragments(context.Background(), []string{"Name", "Ages"}, "zh", false)
	require.NoError(t, err)
	assert.Equal(t, []string{"译:Name", "译:Ages"}, got)
	require.Len(t, sent, 1)
	assert.Equal(t, []string{"Ages"}, sent[0], "only the changed cell is sent to the model")
}

func TestTranslateFragmentsSkipsNonTextCells(t *testing.T) {
	setupDB(t)
	calls := 0
	var sent [][]string
	stubFragments(t, &calls, &sent)

	got, err := TranslateFragments(context.Background(), []string{"", "2024", "Total"}, "zh", false)
	require.NoError(t, err)
	// Empty and number-only cells stay as they are.
	assert.Equal(t, []string{"", "2024", "译:Total"}, got)
	require.Len(t, sent, 1)
	assert.Equal(t, []string{"Total"}, sent[0])
}

func TestTranslateFragmentsEmptyInput(t *testing.T) {
	setupDB(t)
	_, err := TranslateFragments(context.Background(), nil, "zh", false)
	assert.ErrorIs(t, err, ErrEmptyText)
}

func TestTranslateFragmentsRefreshBypassesCache(t *testing.T) {
	setupDB(t)
	calls := 0
	stubFragments(t, &calls, nil)

	_, err := TranslateFragments(context.Background(), []string{"Cell"}, "zh", false)
	require.NoError(t, err)
	_, err = TranslateFragments(context.Background(), []string{"Cell"}, "zh", true)
	require.NoError(t, err)
	assert.Equal(t, 2, calls)
}

// A long HTML page is split into as many batches as it needs; the old ceiling
// was 20.
func TestTranslateMarkupHandlesManyBatches(t *testing.T) {
	setupDB(t)
	var b strings.Builder
	for i := range fragmentBatchCount * 25 {
		fmt.Fprintf(&b, "<p>para %d</p>", i)
	}
	calls := 0
	stubFragments(t, &calls, nil)

	_, err := TranslateMarkup(context.Background(), b.String(), "zh", false)
	require.NoError(t, err)
	assert.Equal(t, 25, calls)
}

// A full HTML file must keep its <head>: charset, stylesheets and inline styles
// are what make the page look like itself. Fragment parsing (right for an email
// body) drops all of it.
func TestTranslateMarkupKeepsDocumentHead(t *testing.T) {
	setupDB(t)
	stubFragments(t, nil, nil)

	doc := `<!doctype html><html><head><meta charset="utf-8"><title>T</title>` +
		`<link rel="stylesheet" href="a.css"><style>.x{color:red}</style></head>` +
		`<body><p>Hello</p><script src="app.js"></script></body></html>`
	out, err := TranslateMarkup(context.Background(), doc, "zh", false)
	require.NoError(t, err)

	assert.Contains(t, out, "<head>")
	assert.Contains(t, out, `charset="utf-8"`)
	assert.Contains(t, out, `rel="stylesheet"`)
	assert.Contains(t, out, "<style>")
	assert.Contains(t, out, `src="app.js"`)
	assert.Contains(t, out, "译:Hello")
}
