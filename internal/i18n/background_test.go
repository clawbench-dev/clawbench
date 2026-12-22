package i18n

import (
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
)

func TestBackgroundTextUsesPersistedLanguage(t *testing.T) {
	old := model.Language
	t.Cleanup(func() { model.Language = old })

	model.Language = "zh"
	assert.Equal(t, "会话未在运行", BackgroundText("SessionNotRunning"))
	model.Language = "en"
	assert.Equal(t, "Session is not running", BackgroundText("SessionNotRunning"))
}
