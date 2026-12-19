package mail

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"

	"clawbench/internal/httpx"
	mailcore "clawbench/internal/mail"
	"clawbench/internal/mailstore"
	"clawbench/internal/mailtrans"
	"clawbench/internal/mailwork"
)

// JSON keys reused across the mail endpoints. The generic ones already exist in
// this package (jsonTotal / jsonHasMore / messageKey); these are the mail-only
// ones.
const (
	jsonMailAccount  = "account"
	jsonMailAccounts = "accounts"
	jsonMailResult   = "result"

	// 以下四个是通用 API JSON key。handler 包里也有同名常量，但分散在
	// notifications.go / forge_endpoints.go / tts_audio_ws.go /
	// config_test_connectivity.go —— mail 搬进独立包后无法引用它们，这里
	// 复制一份。它们属于对外 API 契约，改动必须前后端同步。
	jsonTotal   = "total"
	jsonHasMore = "hasMore"
	messageKey  = "message"
	strMessages = "messages"
)

// ServeMail dispatches /api/mail/* .
//
// The fixed sub-resources (presets, accounts, folders, messages, unread, send,
// drafts) are registered as their own exact patterns; this handler covers the
// id-bearing tails.
func ServeMailPresets(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"presets": mailcore.Presets})
}

// --- accounts ---

// ServeMailAccounts handles /api/mail/accounts.
func ServeMailAccounts(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		accounts, err := mailstore.ListMailAccounts()
		if err != nil {
			writeMailError(w, r, err)
			return
		}
		if accounts == nil {
			accounts = []mailstore.MailAccount{}
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonMailAccounts: accounts})
	case http.MethodPost:
		var req mailAccountRequest
		if !httpx.DecodeJSON(w, r, &req) {
			return
		}
		acc := req.toAccount()
		if err := validateMailAccount(acc); err != nil {
			writeMailError(w, r, err)
			return
		}
		created, err := mailstore.CreateMailAccount(acc)
		if err != nil {
			writeMailError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonMailAccount: created})
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeMailAccountSubRoutes handles /api/mail/accounts/{id}[/test|/sync].
func ServeMailAccountSubRoutes(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/mail/accounts/")
	idPart, sub, hasSub := strings.Cut(path, "/")
	id, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	if hasSub {
		switch sub {
		case "test":
			serveMailAccountTest(w, r, id)
		case "sync":
			serveMailAccountSync(w, r, id)
		default:
			httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		}
		return
	}

	switch r.Method {
	case http.MethodGet:
		acc, err := mailstore.GetMailAccount(id)
		if err != nil {
			writeMailError(w, r, err)
			return
		}
		if r.URL.Query().Get("reveal") == "1" {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonMailAccount: acc, "password": acc.Password})
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonMailAccount: acc})
	case http.MethodPatch, http.MethodPut:
		var req mailAccountRequest
		if !httpx.DecodeJSON(w, r, &req) {
			return
		}
		acc := req.toAccount()
		acc.ID = id
		if err := validateMailAccount(acc); err != nil {
			writeMailError(w, r, err)
			return
		}
		updated, err := mailstore.UpdateMailAccount(acc)
		if err != nil {
			writeMailError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonMailAccount: updated})
	case http.MethodDelete:
		if err := mailstore.DeleteMailAccount(id); err != nil {
			writeMailError(w, r, err)
			return
		}
		mailwork.DeleteMailAccountAttachmentFiles(id)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

type mailAccountRequest struct {
	Name         string `json:"name"`
	Email        string `json:"email"`
	Username     string `json:"username"`
	Password     string `json:"password"`
	IMAPHost     string `json:"imapHost"`
	IMAPPort     int    `json:"imapPort"`
	IMAPSecurity string `json:"imapSecurity"`
	SMTPHost     string `json:"smtpHost"`
	SMTPPort     int    `json:"smtpPort"`
	SMTPSecurity string `json:"smtpSecurity"`
	InsecureTLS  bool   `json:"insecureTls"`
	Enabled      *bool  `json:"enabled"`
	SortOrder    int    `json:"sortOrder"`
}

func (r mailAccountRequest) toAccount() mailstore.MailAccount {
	enabled := true
	if r.Enabled != nil {
		enabled = *r.Enabled
	}
	acc := mailstore.MailAccount{
		Name:         strings.TrimSpace(r.Name),
		Email:        strings.TrimSpace(r.Email),
		Username:     strings.TrimSpace(r.Username),
		Password:     r.Password,
		IMAPHost:     strings.TrimSpace(r.IMAPHost),
		IMAPPort:     r.IMAPPort,
		IMAPSecurity: r.IMAPSecurity,
		SMTPHost:     strings.TrimSpace(r.SMTPHost),
		SMTPPort:     r.SMTPPort,
		SMTPSecurity: r.SMTPSecurity,
		InsecureTLS:  r.InsecureTLS,
		Enabled:      enabled,
		SortOrder:    r.SortOrder,
	}
	if acc.Username == "" {
		acc.Username = acc.Email
	}
	if acc.Name == "" {
		acc.Name = acc.Email
	}
	if acc.IMAPSecurity == "" {
		acc.IMAPSecurity = string(mailcore.SecurityTLS)
	}
	if acc.SMTPSecurity == "" {
		acc.SMTPSecurity = string(mailcore.SecurityTLS)
	}
	if acc.IMAPPort == 0 {
		acc.IMAPPort = 993
	}
	if acc.SMTPPort == 0 {
		acc.SMTPPort = 465
	}
	return acc
}

func validateMailAccount(a mailstore.MailAccount) error {
	if a.Email == "" || !strings.Contains(a.Email, "@") {
		return mailwork.ErrMailAccountInvalid
	}
	if a.IMAPHost == "" || a.SMTPHost == "" {
		return mailwork.ErrMailAccountInvalid
	}
	return nil
}

func serveMailAccountTest(w http.ResponseWriter, r *http.Request, id int64) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	if err := mailwork.TestMailAccount(r.Context(), id); err != nil {
		writeMailError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func serveMailAccountSync(w http.ResponseWriter, r *http.Request, id int64) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	result, err := mailwork.SyncMailAccount(r.Context(), id)
	if err != nil {
		writeMailError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonMailResult: result})
}

// --- folders / messages ---

// ServeMailFolders handles GET /api/mail/folders?accountId=.
func ServeMailFolders(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	accountID, err := strconv.ParseInt(r.URL.Query().Get("accountId"), 10, 64)
	if err != nil || accountID <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	folders, err := mailstore.ListMailFolders(accountID)
	if err != nil {
		writeMailError(w, r, err)
		return
	}
	if folders == nil {
		folders = []mailstore.MailFolder{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"folders": folders})
}

// ServeMailMessages handles GET /api/mail/messages.
func ServeMailMessages(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	q := r.URL.Query()
	folderID, err := strconv.ParseInt(q.Get("folderId"), 10, 64)
	if err != nil || folderID <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	beforeAt, _ := strconv.ParseInt(q.Get("beforeAt"), 10, 64)
	beforeID, _ := strconv.ParseInt(q.Get("beforeId"), 10, 64)

	msgs, err := mailstore.ListMailMessages(mailstore.MailMessageFilter{
		FolderID: folderID,
		Limit:    limit,
		BeforeAt: beforeAt,
		BeforeID: beforeID,
		Query:    q.Get("q"),
	})
	if err != nil {
		writeMailError(w, r, err)
		return
	}
	if msgs == nil {
		msgs = []mailstore.MailMessage{}
	}
	cached, _ := mailstore.MailFolderCachedCount(folderID)
	hasMore := false
	if folder, ferr := mailstore.GetMailFolder(folderID); ferr == nil {
		hasMore = cached < folder.Total
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{strMessages: msgs, jsonHasMore: hasMore})
}

// ServeMailFolderSubRoutes handles POST /api/mail/folders/{id}/load-older and
// POST /api/mail/folders/{id}/read-all.
func ServeMailFolderSubRoutes(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/mail/folders/")
	idPart, sub, hasSub := strings.Cut(path, "/")
	id, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil || id <= 0 || !hasSub || (sub != "load-older" && sub != "read-all") {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	if sub == "read-all" {
		if rerr := mailwork.MarkMailFolderRead(r.Context(), id); rerr != nil {
			writeMailError(w, r, rerr)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	msgs, err := mailwork.FetchOlderMailMessages(r.Context(), id)
	if err != nil {
		writeMailError(w, r, err)
		return
	}
	if msgs == nil {
		msgs = []mailstore.MailMessage{}
	}
	cached, _ := mailstore.MailFolderCachedCount(id)
	hasMore := false
	if folder, ferr := mailstore.GetMailFolder(id); ferr == nil {
		hasMore = cached < folder.Total
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{strMessages: msgs, jsonHasMore: hasMore})
}

// ServeMailMessageSubRoutes handles /api/mail/messages/{id}/...
func ServeMailMessageSubRoutes(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/api/mail/messages/")
	idPart, sub, hasSub := strings.Cut(path, "/")
	id, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	if !hasSub {
		serveMailMessageDetail(w, r, id)
		return
	}
	switch {
	case sub == "flags":
		serveMailMessageFlags(w, r, id)
	case sub == "move":
		serveMailMessageMove(w, r, id)
	case sub == "delete":
		serveMailMessageDelete(w, r, id)
	case sub == "reply-context":
		serveMailReplyContext(w, r, id)
	case sub == "translate":
		serveMailMessageTranslate(w, r, id)
	case strings.HasPrefix(sub, "attachments/"):
		attID, err := strconv.ParseInt(strings.TrimPrefix(sub, "attachments/"), 10, 64)
		if err != nil || attID <= 0 {
			httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
			return
		}
		serveMailAttachment(w, r, id, attID)
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
	}
}

func serveMailMessageDetail(w http.ResponseWriter, r *http.Request, id int64) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	detail, err := mailwork.GetMailMessageDetail(r.Context(), id, true)
	if err != nil {
		writeMailError(w, r, err)
		return
	}
	detail.BodyHTML = rewriteCidURLs(detail.BodyHTML, detail.ID, detail.Attachments)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{messageKey: detail})
}

var cidRe = regexp.MustCompile(`(?i)cid:([^"'\s)<>]+)`)

// rewriteCidURLs points inline images at the attachment endpoint. Doing it on
// the server keeps the browser from ever seeing a cid: URL it cannot resolve,
// and the mapping stays next to the attachment ids.
func rewriteCidURLs(htmlBody string, messageID int64, atts []mailstore.MailAttachment) string {
	if htmlBody == "" || !strings.Contains(strings.ToLower(htmlBody), "cid:") {
		return htmlBody
	}
	byCID := make(map[string]int64, len(atts))
	for _, a := range atts {
		if a.ContentID != "" {
			byCID[strings.ToLower(strings.Trim(a.ContentID, "<>"))] = a.ID
		}
	}
	return cidRe.ReplaceAllStringFunc(htmlBody, func(m string) string {
		key := strings.ToLower(strings.Trim(m[4:], "<>"))
		if id, ok := byCID[key]; ok {
			return fmt.Sprintf("/api/mail/messages/%d/attachments/%d", messageID, id)
		}
		return m
	})
}

func serveMailMessageFlags(w http.ResponseWriter, r *http.Request, id int64) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var patch mailwork.MailFlagPatch
	if !httpx.DecodeJSON(w, r, &patch) {
		return
	}
	msg, err := mailwork.SetMailMessageFlags(r.Context(), id, patch)
	if err != nil {
		writeMailError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{messageKey: msg})
}

func serveMailMessageMove(w http.ResponseWriter, r *http.Request, id int64) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		FolderID int64 `json:"folderId"`
	}
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if err := mailwork.MoveMailMessage(r.Context(), id, req.FolderID); err != nil {
		writeMailError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func serveMailMessageDelete(w http.ResponseWriter, r *http.Request, id int64) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var req struct {
		Permanent bool `json:"permanent"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if err := mailwork.DeleteMailMessage(r.Context(), id, req.Permanent); err != nil {
		writeMailError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func serveMailReplyContext(w http.ResponseWriter, r *http.Request, id int64) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	ctx, err := mailwork.BuildMailReplyContext(id, r.URL.Query().Get("mode"))
	if err != nil {
		writeMailError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"context": ctx})
}

// serveMailMessageTranslate handles POST /api/mail/messages/{id}/translate.
//
// Translation goes through the shared summary model; the result is cached per
// (message, language), so the second request for the same language returns
// immediately. `refresh` is the reader's explicit "retranslate".
// serveMailMessageTranslate handles /api/mail/messages/{id}/translate.
//
// GET returns the most recent cached translation (or null) so the reader can
// restore it when the mail is reopened. POST translates: the result is cached
// per (message, language), so asking for a language again returns immediately;
// `refresh` is the reader's explicit "retranslate".
func serveMailMessageTranslate(w http.ResponseWriter, r *http.Request, id int64) {
	switch r.Method {
	case http.MethodGet:
		translation, found, err := mailstore.LatestMailTranslation(id)
		if err != nil {
			writeMailError(w, r, err)
			return
		}
		var payload any
		if found {
			rewriteTranslationCids(&translation, id)
			payload = translation
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"translation": payload})
	case http.MethodPost:
		var req struct {
			TargetLang string `json:"targetLang"`
			Refresh    bool   `json:"refresh"`
		}
		if !httpx.DecodeJSON(w, r, &req) {
			return
		}
		translation, err := mailtrans.Translate(r.Context(), id, req.TargetLang, req.Refresh)
		if err != nil {
			writeMailError(w, r, err)
			return
		}
		rewriteTranslationCids(&translation, id)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"translation": translation})
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// rewriteTranslationCids points inline images in a translated body at the
// attachment endpoint, exactly as the detail response does: the stored markup
// still carries the original cid: URLs.
func rewriteTranslationCids(tr *mailstore.MailTranslation, id int64) {
	if tr.BodyHTML == "" || !strings.Contains(strings.ToLower(tr.BodyHTML), "cid:") {
		return
	}
	atts, err := mailstore.ListMailAttachments(id)
	if err != nil {
		return
	}
	tr.BodyHTML = rewriteCidURLs(tr.BodyHTML, id, atts)
}

func serveMailAttachment(w http.ResponseWriter, r *http.Request, messageID, attID int64) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	att, path, err := mailwork.OpenMailAttachment(r.Context(), attID)
	if err != nil {
		writeMailError(w, r, err)
		return
	}
	if att.MessageID != messageID {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeMailError(w, r, err)
		return
	}
	defer func() { _ = f.Close() }()

	ct := att.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment",
		map[string]string{"filename": att.Filename}))
	if att.Size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(att.Size, 10))
	}
	_, _ = io.Copy(w, f)
}

// --- unread / send / drafts ---

// ServeMailUnread handles GET /api/mail/unread (the dock badge).
func ServeMailUnread(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	accounts, total, err := mailstore.MailUnreadTotals()
	if err != nil {
		writeMailError(w, r, err)
		return
	}
	if accounts == nil {
		accounts = []mailstore.MailUnreadSummary{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{jsonMailAccounts: accounts, jsonTotal: total})
}

// ServeMailSend handles POST /api/mail/send.
func ServeMailSend(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var req mailwork.MailSendRequest
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if err := mailwork.SendMail(r.Context(), req); err != nil {
		writeMailError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ServeMailDrafts handles GET/POST /api/mail/drafts.
func ServeMailDrafts(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		accountID, err := strconv.ParseInt(r.URL.Query().Get("accountId"), 10, 64)
		if err != nil || accountID <= 0 {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		drafts, err := mailstore.ListMailDrafts(accountID)
		if err != nil {
			writeMailError(w, r, err)
			return
		}
		if drafts == nil {
			drafts = []mailstore.MailDraft{}
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"drafts": drafts})
	case http.MethodPost:
		var d mailstore.MailDraft
		if !httpx.DecodeJSON(w, r, &d) {
			return
		}
		d.ID = 0
		saved, err := mailstore.SaveMailDraft(d)
		if err != nil {
			writeMailError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"draft": saved})
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeMailDraftSubRoutes handles PATCH/DELETE /api/mail/drafts/{id}.
func ServeMailDraftSubRoutes(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(strings.TrimPrefix(r.URL.Path, "/api/mail/drafts/"), 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
		return
	}
	switch r.Method {
	case http.MethodPatch, http.MethodPut:
		var d mailstore.MailDraft
		if !httpx.DecodeJSON(w, r, &d) {
			return
		}
		d.ID = id
		saved, err := mailstore.SaveMailDraft(d)
		if err != nil {
			writeMailError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"draft": saved})
	case http.MethodDelete:
		if err := mailstore.DeleteMailDraft(id); err != nil {
			writeMailError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// --- errors ---

// writeMailError maps a mail failure onto a localized message key so the UI
// can say "wrong password" instead of dumping an IMAP protocol line.
func writeMailError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, mailstore.ErrMailAccountNotFound),
		errors.Is(err, mailstore.ErrMailMessageNotFound),
		errors.Is(err, mailstore.ErrMailFolderNotFound),
		errors.Is(err, mailstore.ErrMailDraftNotFound),
		errors.Is(err, mailstore.ErrMailAttachmentNotFound):
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "NotFound")
	case errors.Is(err, mailwork.ErrMailAccountInvalid):
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "MailAccountInvalid")
	case errors.Is(err, mailwork.ErrMailSyncBusy):
		httpx.WriteLocalizedErrorf(w, r, http.StatusConflict, "MailSyncBusy")
	case errors.Is(err, mailwork.ErrMailNoRecipients):
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "MailNoRecipients")
	case errors.Is(err, mailwork.ErrMailAttachmentMissing):
		httpx.WriteLocalizedErrorf(w, r, http.StatusNotFound, "FileNotFoundShort")
	case errors.Is(err, mailwork.ErrMailAttachmentTooLarge):
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "MailAttachmentTooLarge",
			map[string]any{"MaxMB": mailwork.MailMaxAttachmentBytes() / (1024 * 1024)})
	default:
		if writeMailTranslateError(w, r, err) {
			return
		}
		switch mailcore.KindOf(err) {
		case mailcore.KindAuth:
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "MailAuthFailed")
		case mailcore.KindConnect:
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadGateway, "MailConnectFailed")
		case mailcore.KindTLS:
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadGateway, "MailTLSFailed")
		case mailcore.KindTimeout:
			httpx.WriteLocalizedErrorf(w, r, http.StatusGatewayTimeout, "MailTimeout")
		case mailcore.KindUnsupported:
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "MailUnsupportedAddress")
		case mailcore.KindClientID:
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadGateway, "MailClientIDRequired")
		default:
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadGateway, "MailServerError")
		}
	}
}

// writeMailTranslateError maps a translation failure. Kept out of
// writeMailError so that switch stays readable (and under the complexity gate);
// it reports whether it answered, so the caller can fall through when the error
// is not ours.
func writeMailTranslateError(w http.ResponseWriter, r *http.Request, err error) bool {
	switch {
	case errors.Is(err, mailtrans.ErrUnsupportedLang):
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "MailTranslateBadLang")
	case errors.Is(err, mailtrans.ErrNoModel):
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "MailTranslateNoModel")
	case errors.Is(err, mailtrans.ErrNoBody):
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "MailTranslateNoBody")
	case errors.Is(err, mailtrans.ErrTooLong):
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "MailTranslateTooLong")
	case errors.Is(err, mailtrans.ErrModelFailed):
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadGateway, "MailTranslateFailed")
	default:
		return false
	}
	return true
}
