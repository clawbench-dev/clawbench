package mailstore

import (
	"testing"

	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMailTranslationRoundTrip(t *testing.T) {
	setupDB(t)

	_, found, err := GetMailTranslation(1, "zh")
	require.NoError(t, err)
	assert.False(t, found, "an untranslated message is not an error")

	require.NoError(t, SaveMailTranslation(MailTranslation{
		MessageID: 1, TargetLang: "zh", Body: "你好", BodyHTML: "<p>你好</p>", Model: "m1", CreatedAt: 100,
	}))
	got, found, err := GetMailTranslation(1, "zh")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "你好", got.Body)
	assert.Equal(t, "<p>你好</p>", got.BodyHTML)
	assert.Equal(t, "m1", got.Model)
	assert.Equal(t, int64(100), got.CreatedAt)

	// Same language again replaces the row (the explicit retranslate path).
	require.NoError(t, SaveMailTranslation(MailTranslation{
		MessageID: 1, TargetLang: "zh", Body: "您好", Model: "m2", CreatedAt: 200,
	}))
	got, found, err = GetMailTranslation(1, "zh")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "您好", got.Body)
	assert.Equal(t, "m2", got.Model)

	// A different language is its own row.
	require.NoError(t, SaveMailTranslation(MailTranslation{
		MessageID: 1, TargetLang: "en", Body: "Hello", CreatedAt: 300,
	}))
	en, found, err := GetMailTranslation(1, "en")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "Hello", en.Body)
}

func TestLatestMailTranslation(t *testing.T) {
	setupDB(t)

	_, found, err := LatestMailTranslation(1)
	require.NoError(t, err)
	assert.False(t, found)

	require.NoError(t, SaveMailTranslation(MailTranslation{MessageID: 1, TargetLang: "zh", Body: "你好", CreatedAt: 100}))
	require.NoError(t, SaveMailTranslation(MailTranslation{MessageID: 1, TargetLang: "en", Body: "Hello", CreatedAt: 200}))

	// The reader restores what it showed last time, whichever language that was.
	got, found, err := LatestMailTranslation(1)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "en", got.TargetLang)
	assert.Equal(t, "Hello", got.Body)
}

func TestDeleteMailMessageRowDropsTranslations(t *testing.T) {
	setupDB(t)
	_, err := store.WriteExec(
		`INSERT INTO mail_messages (id, account_id, folder_id, uid) VALUES (5, 1, 1, 5)`,
	)
	require.NoError(t, err)

	require.NoError(t, SaveMailTranslation(MailTranslation{MessageID: 5, TargetLang: "zh", Body: "你好"}))
	require.NoError(t, DeleteMailMessageRow(5))

	_, found, err := GetMailTranslation(5, "zh")
	require.NoError(t, err)
	assert.False(t, found, "deleting a message must not leave its translation behind")
}

// Bulk removals must take translations with them: a translation is only
// meaningful for the message it was produced from.
func TestBulkRemovalsDropTranslations(t *testing.T) {
	setupDB(t)
	_, err := store.WriteExec(
		`INSERT INTO mail_messages (id, account_id, folder_id, uid) VALUES (5, 1, 1, 5), (6, 2, 2, 6)`,
	)
	require.NoError(t, err)
	require.NoError(t, SaveMailTranslation(MailTranslation{MessageID: 5, TargetLang: "zh", Body: "a"}))
	require.NoError(t, SaveMailTranslation(MailTranslation{MessageID: 6, TargetLang: "zh", Body: "b"}))

	require.NoError(t, ClearMailFolderMessages(1))
	_, found, err := GetMailTranslation(5, "zh")
	require.NoError(t, err)
	assert.False(t, found)
	_, found, err = GetMailTranslation(6, "zh")
	require.NoError(t, err)
	assert.True(t, found, "another folder's translation stays")

	require.NoError(t, DeleteMailAccount(2))
	_, found, err = GetMailTranslation(6, "zh")
	require.NoError(t, err)
	assert.False(t, found)
}
