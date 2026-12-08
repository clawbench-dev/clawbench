package service_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"clawbench/internal/service"
)

func TestParseSTTEnrichmentAcceptsTheDocumentedShape(t *testing.T) {
	ctx, terms, err := service.ParseSTTEnrichmentForTest(
		"这里是答案：\n" + `{"context":"  本项目讨论语音识别  ","terms":["ClawBench","clawbench",""," 热词 "]}` + "\n以上。",
	)
	require.NoError(t, err)
	assert.Equal(t, "本项目讨论语音识别", ctx)
	// Blanks are dropped; dedupe is exact, so a different spelling is kept (the
	// recogniser may need both forms).
	assert.Equal(t, []string{"ClawBench", "clawbench", "热词"}, terms)
}

func TestParseSTTEnrichmentRejectsUnusableAnswers(t *testing.T) {
	// Prose instead of JSON.
	if _, _, err := service.ParseSTTEnrichmentForTest("这个项目主要讲语音识别"); err == nil {
		t.Fatal("prose must be refused")
	}
	// Malformed JSON.
	if _, _, err := service.ParseSTTEnrichmentForTest(`{"context":`); err == nil {
		t.Fatal("broken JSON must be refused")
	}
	// Valid JSON with nothing usable in it: replacing a good extract with an
	// empty answer would silently drop the recogniser's hints.
	if _, _, err := service.ParseSTTEnrichmentForTest(`{"context":"","terms":[]}`); err == nil {
		t.Fatal("an empty answer must be refused")
	}
}
