package mailwork

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"

	"clawbench/internal/mailstore"

	"clawbench/internal/mail"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

const (
	// mailDefaultSyncWindow is the fallback for the configured sync window. It
	// is how many of the newest messages a folder caches when nothing is set.
	// Pulling an entire 50k-message archive on first connect would take minutes
	// and fill the database with mail nobody is going to read; older pages are
	// fetched on demand when the user scrolls back.
	mailDefaultSyncWindow = 100
	// mailFlagRefreshWindow is how many cached messages get their flags
	// re-read on every sync, so read/star changes made on the phone show up.
	// Deliberately not configurable: it is an internal consistency window, and
	// making it smaller would silently drop flag changes on older mail.
	mailFlagRefreshWindow = 200
	// mailDefaultBodyPrefetch is the fallback prefetch count.
	mailDefaultBodyPrefetch = 10
	// mailPrefetchMaxSize skips prefetching huge messages (usually a big
	// attachment); they are parsed when opened instead.
	mailPrefetchMaxSize = 300 * 1024
)

// mailSyncWindow is how many of the newest messages each folder caches.
//
// Read per sync rather than captured at startup so a settings change applies to
// the next pass without restarting the worker. A non-positive value can only
// come from an uninitialised config (validation rejects it), so it falls back
// to the default instead of caching nothing.
func mailSyncWindow() int {
	if n := model.ConfigInstance.Mail.SyncWindow; n > 0 {
		return n
	}
	return mailDefaultSyncWindow
}

// mailBodyPrefetchCount is how many of the newest messages get their body
// decoded during a sync.
//
// 0 is a real choice ("do not prefetch", for metered connections), so unlike
// the window this does NOT fall back on zero — the default is written into the
// config by ApplyDefaults.
func mailBodyPrefetchCount() int {
	n := model.ConfigInstance.Mail.BodyPrefetch
	if n < 0 {
		return 0
	}
	return n
}

// mailDialer / mailSender are variables so tests can inject fakes.
var (
	mailDialer mail.Dialer = mail.DialIMAP
	mailSender mail.Sender = mail.SMTPSender{}
)

// mailSyncMu serializes syncs per account. The background worker and a manual
// "refresh" click must not open two connections to the same mailbox.
var mailSyncMu sync.Map // map[int64]*sync.Mutex

func accountSyncLock(accountID int64) *sync.Mutex {
	if m, ok := mailSyncMu.Load(accountID); ok {
		if lock, ok := m.(*sync.Mutex); ok {
			return lock
		}
	}
	mu := &sync.Mutex{}
	actual, _ := mailSyncMu.LoadOrStore(accountID, mu)
	if lock, ok := actual.(*sync.Mutex); ok {
		return lock
	}
	return mu
}

// MailSyncResult summarizes one sync pass.
type MailSyncResult struct {
	Folders     int      `json:"folders"`
	NewMessages int      `json:"newMessages"`
	Errors      []string `json:"errors,omitempty"`
}

// SyncMailAccount pulls the newest messages of every folder into the local
// cache. A failure in one folder does not abort the others; the per-folder
// errors are reported in the result.
func SyncMailAccount(ctx context.Context, accountID int64) (MailSyncResult, error) {
	var result MailSyncResult

	mu := accountSyncLock(accountID)
	if !mu.TryLock() {
		return result, ErrMailSyncBusy
	}
	defer mu.Unlock()

	acc, err := mailstore.GetMailAccount(accountID)
	if err != nil {
		return result, err
	}

	client, err := mailDialer(ctx, acc.ProtocolAccount())
	if err != nil {
		_ = mailstore.SetMailAccountSyncResult(accountID, err.Error())
		return result, err
	}
	// Close whatever client is current at return time: a dead connection is
	// replaced mid-loop, and closing the captured variable would leak the new
	// one.
	defer func() { _ = client.Close() }()

	folders, err := client.ListFolders(ctx)
	if err != nil {
		_ = mailstore.SetMailAccountSyncResult(accountID, err.Error())
		return result, err
	}

	for i, f := range folders {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		folderID, err := mailstore.UpsertMailFolder(mailstore.MailFolder{
			AccountID:  accountID,
			Path:       f.Path,
			Name:       f.Name,
			Delimiter:  f.Delimiter,
			SpecialUse: f.SpecialUse,
			SortOrder:  i,
		})
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", f.Name, err))
			continue
		}
		result.Folders++

		newCount, err := syncMailFolder(ctx, client, accountID, folderID, f)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("%s: %v", f.Name, err))
			// A dead connection must not fail every remaining folder with
			// "use of closed network connection" — that turned one bad message
			// into an account-wide outage. Dial a fresh connection and carry on.
			if mailConnectionDead(err) {
				_ = client.Close()
				fresh, dialErr := mailDialer(ctx, acc.ProtocolAccount())
				if dialErr != nil {
					result.Errors = append(result.Errors, dialErr.Error())
					break
				}
				client = fresh
			}
			continue
		}
		result.NewMessages += newCount
	}

	lastErr := ""
	if len(result.Errors) > 0 {
		lastErr = strings.Join(result.Errors, "; ")
	}
	_ = mailstore.SetMailAccountSyncResult(accountID, lastErr)
	return result, nil
}

// mailConnectionDead reports whether err means the IMAP connection itself is
// gone (as opposed to one folder being unreadable).
func mailConnectionDead(err error) bool {
	var me *mail.Error
	if errors.As(err, &me) {
		switch me.Kind {
		case mail.KindConnect, mail.KindTimeout, mail.KindTLS:
			return true
		}
	}
	if errors.Is(err, net.ErrClosed) {
		return true
	}
	// A server that drops the socket mid-response surfaces as EOF, not as a
	// net.OpError, and the sync must redial rather than reuse a dead client.
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	return strings.Contains(err.Error(), "use of closed network connection")
}

// ErrMailSyncBusy is returned when a sync for the same account is already running.
var ErrMailSyncBusy = errors.New("mail sync already running")

func syncMailFolder(ctx context.Context, client mail.Client, accountID, folderID int64, f mail.Folder) (int, error) {
	st, err := client.Status(ctx, f.Path)
	if err != nil {
		return 0, err
	}

	cached, err := mailstore.GetMailFolder(folderID)
	if err != nil {
		return 0, err
	}
	// A changed UIDVALIDITY means every cached UID now points at a different
	// message. There is no way to reconcile that incrementally.
	reset := cached.UIDValidity != 0 && st.UIDValidity != 0 && cached.UIDValidity != st.UIDValidity
	if reset {
		if cerr := mailstore.ClearMailFolderMessages(folderID); cerr != nil {
			return 0, cerr
		}
	}

	headers, err := client.FetchNewest(ctx, f.Path, mailSyncWindow())
	if err != nil {
		return 0, err
	}
	msgs := cacheableRows(accountID, folderID, headers)
	firstSync := cached.LastSeenUID == 0 || reset
	inserted, err := mailstore.UpsertMailMessages(msgs)
	if err != nil {
		return 0, err
	}

	if err := refreshFolderFlags(ctx, client, folderID, f.Path); err != nil {
		slog.Debug("mail: refresh flags failed", "folder", f.Name, "error", err)
	}

	lastSeen := newestUID(headers)
	if err := mailstore.UpdateMailFolderState(folderID, st.UIDValidity, st.UIDNext, lastSeen,
		int(st.Unseen), int(st.Messages)); err != nil {
		return len(inserted), err
	}

	prefetchMailBodies(ctx, client, folderID, f.Path, mailBodyPrefetchCount())
	dispatchMailTriggers(accountID, f.Path, inserted, firstSync)
	// Same firstSync guard as the triggers: the newest 100 messages cached on
	// first connect are history, not "new mail". Deliberately keyed on
	// UIDVALIDITY rather than LastSeenUID: a folder that was synced while
	// EMPTY keeps LastSeenUID at 0, so the UID-based test would treat the first
	// message it ever receives as history and never announce it. A UIDVALIDITY
	// reset re-fetches the whole window for the same reason: history, not new.
	notifyNewInboxMail(accountID, f, inserted, cached.UIDValidity == 0 || reset)
	return len(inserted), nil
}

// cacheableRows turns a fetched window into rows, dropping messages another
// client already flagged for removal (or that we flagged ourselves on a server
// without UIDPLUS): caching one would put it back in the list on every pass.
func cacheableRows(accountID, folderID int64, headers []mail.MessageHeader) []mailstore.MailMessage {
	msgs := make([]mailstore.MailMessage, 0, len(headers))
	for _, h := range headers {
		if h.Deleted {
			continue
		}
		msgs = append(msgs, headerToRow(accountID, folderID, h))
	}
	return msgs
}

// newestUID is the highest UID in the fetched window, 0 when it is empty.
func newestUID(headers []mail.MessageHeader) uint32 {
	var lastSeen uint32
	for _, h := range headers {
		if h.UID > lastSeen {
			lastSeen = h.UID
		}
	}
	return lastSeen
}

// dispatchMailTriggers hands freshly cached messages to the email-trigger
// matcher.
//
// firstSync is the guard that makes a new mailbox safe to connect: the initial
// sync caches the newest 100 messages, and without it every email task would
// fire once per pre-existing message the moment an account is added.
func dispatchMailTriggers(accountID int64, folderPath string, inserted []mailstore.MailMessage, firstSync bool) {
	if firstSync || len(inserted) == 0 {
		return
	}
	fireMailTaskTriggers(accountID, folderPath, inserted)
}

func refreshFolderFlags(ctx context.Context, client mail.Client, folderID int64, path string) error {
	cached, err := mailstore.ListMailMessages(mailstore.MailMessageFilter{FolderID: folderID, Limit: mailFlagRefreshWindow})
	if err != nil || len(cached) == 0 {
		return err
	}
	uids := make([]uint32, 0, len(cached))
	byUID := make(map[uint32]mailstore.MailMessage, len(cached))
	for _, m := range cached {
		uids = append(uids, m.UID)
		byUID[m.UID] = m
	}
	fresh, err := client.FetchHeaders(ctx, path, uids)
	if err != nil {
		return err
	}
	for _, h := range fresh {
		old, ok := byUID[h.UID]
		if !ok {
			continue
		}
		if h.Deleted {
			// Expunged elsewhere, or flagged by us on a server that cannot
			// expunge a single UID (see imapClient.expungeOne). Either way it
			// must leave the cache, or the next sync re-adds it.
			if err := mailstore.DeleteMailMessageRow(old.ID); err != nil {
				return err
			}
			DeleteMailAttachmentFiles(old.ID)
			continue
		}
		if old.Seen == h.Seen && old.Flagged == h.Flagged && old.Answered == h.Answered {
			continue
		}
		if err := mailstore.UpdateMailMessageFlags(old.ID, h.Seen, h.Flagged, h.Answered); err != nil {
			return err
		}
	}
	return nil
}

func headerToRow(accountID, folderID int64, h mail.MessageHeader) mailstore.MailMessage {
	to := make([]mailstore.MailAddr, 0, len(h.To))
	for _, a := range h.To {
		to = append(to, mailstore.MailAddr{Name: a.Name, Addr: a.Addr})
	}
	cc := make([]mailstore.MailAddr, 0, len(h.Cc))
	for _, a := range h.Cc {
		cc = append(cc, mailstore.MailAddr{Name: a.Name, Addr: a.Addr})
	}
	sentAt := h.Date.Unix()
	if h.Date.IsZero() {
		sentAt = 0
	}
	return mailstore.MailMessage{
		AccountID:      accountID,
		FolderID:       folderID,
		UID:            h.UID,
		MessageID:      h.MessageID,
		Subject:        h.Subject,
		FromName:       h.FromName,
		FromAddr:       h.FromAddr,
		To:             to,
		Cc:             cc,
		ReplyTo:        firstMailAddr(h.ReplyTo),
		InReplyTo:      h.InReplyTo,
		References:     strings.Join(h.References, " "),
		SentAt:         sentAt,
		Size:           h.Size,
		Seen:           h.Seen,
		Flagged:        h.Flagged,
		Answered:       h.Answered,
		HasAttachments: h.HasAttachments,
		Snippet:        h.Preview,
	}
}

func firstMailAddr(addrs []mail.Address) string {
	if len(addrs) == 0 {
		return ""
	}
	return addrs[0].Addr
}

// FetchOlderMailMessages loads one page of messages older than the oldest
// cached row. The list endpoint calls this when the user scrolls past what is
// already cached.
func FetchOlderMailMessages(ctx context.Context, folderID int64) ([]mailstore.MailMessage, error) {
	folder, err := mailstore.GetMailFolder(folderID)
	if err != nil {
		return nil, err
	}
	acc, err := mailstore.GetMailAccount(folder.AccountID)
	if err != nil {
		return nil, err
	}

	oldest, err := oldestCachedMessage(folderID)
	if err != nil {
		return nil, err
	}
	if oldest == nil {
		return nil, nil
	}

	client, err := mailDialer(ctx, acc.ProtocolAccount())
	if err != nil {
		return nil, err
	}
	defer func() { _ = client.Close() }()

	// A server that does not report UIDNEXT (163) leaves the folder's UIDNext
	// at zero, so the density estimate behind the window has nothing to divide
	// by. The newest UID already cached is a valid lower bound for the next
	// one, and on a mailbox with sparse UIDs that is the difference between one
	// round trip and six.
	nextUIDHint := folder.UIDNext
	if nextUIDHint <= 1 && folder.LastSeenUID > 0 {
		nextUIDHint = folder.LastSeenUID + 1
	}
	headers, err := client.FetchBefore(ctx, folder.Path, oldest.UID, 50, nextUIDHint)
	if err != nil {
		return nil, err
	}
	msgs := make([]mailstore.MailMessage, 0, len(headers))
	for _, h := range headers {
		msgs = append(msgs, headerToRow(folder.AccountID, folderID, h))
	}
	if _, err := mailstore.UpsertMailMessages(msgs); err != nil {
		return nil, err
	}
	return mailstore.ListMailMessages(mailstore.MailMessageFilter{
		FolderID: folderID, Limit: 50,
		BeforeAt: oldest.SentAt, BeforeID: oldest.ID,
	})
}

func oldestCachedMessage(folderID int64) (*mailstore.MailMessage, error) {
	row := store.ReadDB().QueryRow(`SELECT `+mailstore.MailMessageColumns+` FROM mail_messages
		WHERE folder_id = ? ORDER BY sent_at ASC, id ASC LIMIT 1`, folderID)
	m, err := mailstore.ScanMailMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &m, nil
}
