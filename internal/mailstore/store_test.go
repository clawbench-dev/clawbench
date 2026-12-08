package mailstore

import (
	"database/sql"
	"testing"

	"clawbench/internal/dbschema"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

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

func TestMailAccountCRUD(t *testing.T) {
	setupDB(t)

	created, err := CreateMailAccount(MailAccount{
		Name: "Work", Email: "me@example.com", Username: "me",
		IMAPHost: "imap.example.com", IMAPPort: 993,
		SMTPHost: "smtp.example.com", SMTPPort: 465, Enabled: true,
	})
	require.NoError(t, err)
	require.NotZero(t, created.ID)

	list, err := ListMailAccounts()
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, "Work", list[0].Name)

	got, err := GetMailAccount(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "imap.example.com", got.IMAPHost)

	got.Name = "Personal"
	_, err = UpdateMailAccount(got)
	require.NoError(t, err)
	again, err := GetMailAccount(created.ID)
	require.NoError(t, err)
	assert.Equal(t, "Personal", again.Name)

	require.NoError(t, DeleteMailAccount(created.ID))
	_, err = GetMailAccount(created.ID)
	assert.ErrorIs(t, err, ErrMailAccountNotFound)
}

func TestFolderAndMessageSync(t *testing.T) {
	setupDB(t)

	acct, err := CreateMailAccount(MailAccount{Name: "A", Email: "a@b.c", IMAPHost: "h", IMAPPort: 993, SMTPHost: "h", SMTPPort: 465})
	require.NoError(t, err)

	folderID, err := UpsertMailFolder(MailFolder{AccountID: acct.ID, Path: "INBOX", Name: "Inbox"})
	require.NoError(t, err)
	require.NotZero(t, folderID)

	// Upserting the same path returns the same row rather than a duplicate.
	again, err := UpsertMailFolder(MailFolder{AccountID: acct.ID, Path: "INBOX", Name: "Inbox"})
	require.NoError(t, err)
	assert.Equal(t, folderID, again)

	msgs, err := UpsertMailMessages([]MailMessage{
		{AccountID: acct.ID, FolderID: folderID, UID: 1, Subject: "Hello", FromAddr: "x@y.z", To: []MailAddr{{Addr: "a@b.c"}}},
		{AccountID: acct.ID, FolderID: folderID, UID: 2, Subject: "World", FromAddr: "x@y.z"},
	})
	require.NoError(t, err)
	require.Len(t, msgs, 2)

	list, err := ListMailMessages(MailMessageFilter{FolderID: folderID, Limit: 10})
	require.NoError(t, err)
	assert.Len(t, list, 2)

	require.NoError(t, UpdateMailMessageFlags(msgs[0].ID, true, true, false))
	got, err := GetMailMessage(msgs[0].ID)
	require.NoError(t, err)
	assert.True(t, got.Seen)
	assert.True(t, got.Flagged)
}

func TestDraftsAndAttachments(t *testing.T) {
	setupDB(t)

	acct, err := CreateMailAccount(MailAccount{Name: "A", Email: "a@b.c", IMAPHost: "h", IMAPPort: 993, SMTPHost: "h", SMTPPort: 465})
	require.NoError(t, err)

	draft, err := SaveMailDraft(MailDraft{AccountID: acct.ID, To: "x@y.z", Subject: "Draft", BodyText: "hi"})
	require.NoError(t, err)
	require.NotZero(t, draft.ID)

	got, err := GetMailDraft(draft.ID)
	require.NoError(t, err)
	assert.Equal(t, "Draft", got.Subject)

	drafts, err := ListMailDrafts(acct.ID)
	require.NoError(t, err)
	assert.Len(t, drafts, 1)

	require.NoError(t, DeleteMailDraft(draft.ID))
	_, err = GetMailDraft(draft.ID)
	assert.ErrorIs(t, err, ErrMailDraftNotFound)
}

func TestAddressEncodingRoundTrip(t *testing.T) {
	assert.Equal(t, "[]", MarshalAddrs(nil))

	in := []MailAddr{{Name: "A", Addr: "a@b.c"}, {Addr: "d@e.f"}}
	out := UnmarshalAddrs(MarshalAddrs(in))
	require.Len(t, out, 2)
	assert.Equal(t, "a@b.c", out[0].Addr)
	assert.Equal(t, "d@e.f", out[1].Addr)

	assert.Empty(t, UnmarshalAddrs(""))
	assert.Equal(t, "a@b.c, d@e.f", FormatMailAddrs(in))
}
