package service

import (
	"context"
	"fmt"
	"sort"
	"testing"
	"time"

	"clawbench/internal/dbschema"
	"clawbench/internal/mail"
	"clawbench/internal/mailstore"
	"clawbench/internal/mailwork"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/require"
)

// The mail sync machinery moved to internal/mailwork, so its rich fixture went
// with it. The three test files that stayed here (mail_notify_test.go,
// mail_task_trigger_test.go, mail_trigger_helpers_test.go) drive a real sync
// against the notification center and the task scheduler, so they need a
// minimal copy of the same fixture plus a fake IMAP client.
//
// Same reasoning as session_share_helpers_test.go: the copy is deliberate and
// only carries what these tests reach for.

func setupMailDB(t *testing.T) {
	t.Helper()
	db, err := InitInMemoryDB()
	if err != nil {
		t.Fatalf("init db: %v", err)
	}
	for _, ddl := range []string{dbschema.MailDDL, dbschema.MailTaskTriggerDDL, dbschema.NotificationsDDL} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("ddl: %v", err)
		}
	}
	cleanup := store.SetDBForTest(db, db)
	prevDataDir := model.DataDir
	model.DataDir = t.TempDir()
	prevConfig := model.ConfigInstance
	model.ConfigInstance.Mail.Enabled = true
	model.ConfigInstance.Mail.Notify = true
	model.ConfigInstance.Mail.SyncWindow = 100
	model.ConfigInstance.Mail.BodyPrefetch = 10
	t.Cleanup(func() {
		cleanup()
		_ = db.Close()
		model.DataDir = prevDataDir
		model.ConfigInstance = prevConfig
	})
}

func newTestAccount(t *testing.T) mailstore.MailAccount {
	t.Helper()
	acc, err := mailstore.CreateMailAccount(mailstore.MailAccount{
		Name: "工作邮箱", Email: "me@example.com", Username: "me@example.com",
		Password: "secret", IMAPHost: "imap.example.com", IMAPPort: 993,
		IMAPSecurity: "tls", SMTPHost: "smtp.example.com", SMTPPort: 465,
		SMTPSecurity: "tls", Enabled: true,
	})
	if err != nil {
		t.Fatalf("create account: %v", err)
	}
	return acc
}

// fakeMailClient is the in-memory mail.Client these tests drive a real sync
// against.
type fakeMailClient struct {
	folders  []mail.Folder
	status   map[string]mail.Status
	headers  map[string][]mail.MessageHeader
	raw      map[string]map[uint32][]byte
	moved    []string
	deleted  []string
	flagOps  []string
	appended []string
	opened   []string
	closed   bool
	failOn   string
}

func newFakeClient() *fakeMailClient {
	return &fakeMailClient{
		status:  map[string]mail.Status{},
		headers: map[string][]mail.MessageHeader{},
		raw:     map[string]map[uint32][]byte{},
	}
}

func (f *fakeMailClient) err(op string) error {
	if f.failOn == op {
		return fmt.Errorf("fake failure on %s", op)
	}
	return nil
}

func (f *fakeMailClient) ListFolders(context.Context) ([]mail.Folder, error) {
	if err := f.err("list"); err != nil {
		return nil, err
	}
	return f.folders, nil
}

func (f *fakeMailClient) OpenFolder(_ context.Context, folder string) error {
	if err := f.err("open"); err != nil {
		return err
	}
	f.opened = append(f.opened, folder)
	return nil
}

func (f *fakeMailClient) Status(_ context.Context, folder string) (mail.Status, error) {
	if err := f.err("status"); err != nil {
		return mail.Status{}, err
	}
	return f.status[folder], nil
}

func (f *fakeMailClient) FetchHeaders(_ context.Context, folder string, uids []uint32) ([]mail.MessageHeader, error) {
	want := map[uint32]bool{}
	for _, u := range uids {
		want[u] = true
	}
	var out []mail.MessageHeader
	for _, h := range f.headers[folder] {
		if want[h.UID] {
			out = append(out, h)
		}
	}
	return out, f.err("fetch")
}

func (f *fakeMailClient) FetchNewest(_ context.Context, folder string, n int) ([]mail.MessageHeader, error) {
	all := f.headers[folder]
	if len(all) > n {
		all = all[len(all)-n:]
	}
	out := append([]mail.MessageHeader(nil), all...)
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out, f.err("fetch")
}

func (f *fakeMailClient) FetchBefore(_ context.Context, folder string, beforeUID uint32, n int, _ uint32) ([]mail.MessageHeader, error) {
	var out []mail.MessageHeader
	for _, h := range f.headers[folder] {
		if h.UID < beforeUID {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	if len(out) > n {
		out = out[len(out)-n:]
	}
	return out, f.err("fetch")
}

func (f *fakeMailClient) FetchRaw(_ context.Context, folder string, uid uint32) ([]byte, error) {
	if err := f.err("raw"); err != nil {
		return nil, err
	}
	if m, ok := f.raw[folder]; ok {
		if b, ok := m[uid]; ok {
			return b, nil
		}
	}
	return nil, fmt.Errorf("no raw message")
}

func (f *fakeMailClient) FetchRawBatch(_ context.Context, folder string, uids []uint32) (map[uint32][]byte, error) {
	out := map[uint32][]byte{}
	for _, u := range uids {
		if b, ok := f.raw[folder][u]; ok {
			out[u] = b
		}
	}
	return out, nil
}

func (f *fakeMailClient) StoreFlags(_ context.Context, folder string, uid uint32, add, remove []string) error {
	f.flagOps = append(f.flagOps, fmt.Sprintf("%s/%d +%v -%v", folder, uid, add, remove))
	for i := range f.headers[folder] {
		if f.headers[folder][i].UID != uid {
			continue
		}
		for _, a := range add {
			if a == "\\Seen" {
				f.headers[folder][i].Seen = true
			}
			if a == "\\Flagged" {
				f.headers[folder][i].Flagged = true
			}
		}
		for _, r := range remove {
			if r == "\\Seen" {
				f.headers[folder][i].Seen = false
			}
		}
	}
	return f.err("store")
}

func (f *fakeMailClient) MarkAllSeen(_ context.Context, folder string) error {
	f.flagOps = append(f.flagOps, folder+"/* +[\\Seen]")
	if err := f.err("mark all seen"); err != nil {
		return err
	}
	for i := range f.headers[folder] {
		f.headers[folder][i].Seen = true
	}
	return nil
}

func (f *fakeMailClient) Move(_ context.Context, folder string, uid uint32, dest string) error {
	f.moved = append(f.moved, fmt.Sprintf("%s/%d->%s", folder, uid, dest))
	return f.err("move")
}

func (f *fakeMailClient) Delete(_ context.Context, folder string, uid uint32) error {
	f.deleted = append(f.deleted, fmt.Sprintf("%s/%d", folder, uid))
	return f.err("delete")
}

func (f *fakeMailClient) Append(_ context.Context, folder string, raw []byte, seen bool) error {
	f.appended = append(f.appended, fmt.Sprintf("%s/%d/%v", folder, len(raw), seen))
	return nil
}

func (f *fakeMailClient) Close() error { f.closed = true; return nil }

// installFakeDialer swaps the dialer for the duration of a test. The dialer
// itself lives in internal/mailwork now, so the swap goes through its test hook.
func installFakeDialer(t *testing.T, c *fakeMailClient) {
	t.Helper()
	restore := mailwork.SetDialerForTest(func(context.Context, mail.Account) (mail.Client, error) { return c, nil })
	t.Cleanup(restore)
}

func seedFolder(f *fakeMailClient, path string, special string) {
	f.folders = append(f.folders, mail.Folder{
		Path: path, Name: path, Delimiter: "/", SpecialUse: special, Selectable: true,
	})
}

func seedMessages(f *fakeMailClient, n int, base time.Time) {
	const folder = "INBOX"
	for i := 1; i <= n; i++ {
		uid := uint32(i)
		f.headers[folder] = append(f.headers[folder], mail.MessageHeader{
			UID: uid, Subject: fmt.Sprintf("邮件 %d", i),
			FromName: "Alice", FromAddr: "alice@example.com",
			Date: base.Add(time.Duration(i) * time.Minute),
			Size: 1024, Seen: i%2 == 0,
		})
		if f.raw[folder] == nil {
			f.raw[folder] = map[uint32][]byte{}
		}
		f.raw[folder][uid] = []byte(fmt.Sprintf(
			"From: Alice <alice@example.com>\r\nSubject: 邮件 %d\r\nDate: %s\r\n"+
				"Message-ID: <m%d@example.com>\r\nMIME-Version: 1.0\r\n"+
				"Content-Type: text/plain; charset=utf-8\r\n\r\nbody %d\r\n",
			i, base.Add(time.Duration(i)*time.Minute).Format(time.RFC1123Z), i, i,
		))
	}
	f.status[folder] = mail.Status{
		Messages: uint32(n), Unseen: uint32(n / 2), UIDNext: uint32(n + 1), UIDValidity: 7,
	}
}

// seedOneMessage inserts a folder and one cached message without touching the
// network.
func seedOneMessage(t *testing.T, accountID int64) (mailstore.MailFolder, mailstore.MailMessage) {
	t.Helper()
	folderID, err := mailstore.UpsertMailFolder(mailstore.MailFolder{
		AccountID: accountID, Path: "INBOX", Name: "INBOX", Delimiter: "/",
		SpecialUse: mail.SpecialUseInbox, Unread: 1, Total: 1,
	})
	require.NoError(t, err)
	folder, err := mailstore.GetMailFolder(folderID)
	require.NoError(t, err)
	rows, err := mailstore.UpsertMailMessages([]mailstore.MailMessage{{
		AccountID: accountID, FolderID: folderID, UID: 1, MessageID: "m1@example.com",
		Subject: "周报", FromName: "Boss", FromAddr: "boss@example.com",
		SentAt: time.Now().Unix(), Size: 42,
	}})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	return folder, rows[0]
}
