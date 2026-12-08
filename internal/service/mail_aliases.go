package service

import "clawbench/internal/mailstore"

// Mail storage lives in internal/mailstore: it is plain CRUD over the mail
// tables and owns no protocol state. These aliases keep the service.Xxx names
// the handler, the mail worker and the tests already use.

type (
	MailAccount       = mailstore.MailAccount
	MailAddr          = mailstore.MailAddr
	MailAttachment    = mailstore.MailAttachment
	MailDraft         = mailstore.MailDraft
	MailDraftFile     = mailstore.MailDraftFile
	MailFolder        = mailstore.MailFolder
	MailMessage       = mailstore.MailMessage
	MailMessageDetail = mailstore.MailMessageDetail
	MailMessageFilter = mailstore.MailMessageFilter
	MailUnreadSummary = mailstore.MailUnreadSummary
)

var (
	ErrMailAccountNotFound    = mailstore.ErrMailAccountNotFound
	ErrMailAttachmentNotFound = mailstore.ErrMailAttachmentNotFound
	ErrMailDraftNotFound      = mailstore.ErrMailDraftNotFound
	ErrMailFolderNotFound     = mailstore.ErrMailFolderNotFound
	ErrMailMessageNotFound    = mailstore.ErrMailMessageNotFound
)

var (
	AdjustMailFolderUnread       = mailstore.AdjustMailFolderUnread
	ClearMailFolderMessages      = mailstore.ClearMailFolderMessages
	CreateMailAccount            = mailstore.CreateMailAccount
	DeleteMailAccount            = mailstore.DeleteMailAccount
	DeleteMailDraft              = mailstore.DeleteMailDraft
	DeleteMailMessageRow         = mailstore.DeleteMailMessageRow
	FormatMailAddrs              = mailstore.FormatMailAddrs
	GetMailAccount               = mailstore.GetMailAccount
	GetMailAttachment            = mailstore.GetMailAttachment
	GetMailDraft                 = mailstore.GetMailDraft
	GetMailFolder                = mailstore.GetMailFolder
	GetMailFolderByPath          = mailstore.GetMailFolderByPath
	GetMailMessage               = mailstore.GetMailMessage
	GetMailMessageBody           = mailstore.GetMailMessageBody
	ListMailAccounts             = mailstore.ListMailAccounts
	ListMailAttachments          = mailstore.ListMailAttachments
	ListMailDrafts               = mailstore.ListMailDrafts
	ListMailFolders              = mailstore.ListMailFolders
	ListMailMessages             = mailstore.ListMailMessages
	MailFolderCachedCount        = mailstore.MailFolderCachedCount
	MailUnreadTotals             = mailstore.MailUnreadTotals
	MarkMailFolderReadLocally    = mailstore.MarkMailFolderReadLocally
	SaveMailAttachments          = mailstore.SaveMailAttachments
	SaveMailDraft                = mailstore.SaveMailDraft
	SaveMailMessageBody          = mailstore.SaveMailMessageBody
	SetMailAccountSyncResult     = mailstore.SetMailAccountSyncResult
	SetMailMessageHasAttachments = mailstore.SetMailMessageHasAttachments
	UpdateMailAccount            = mailstore.UpdateMailAccount
	UpdateMailFolderState        = mailstore.UpdateMailFolderState
	UpdateMailMessageFlags       = mailstore.UpdateMailMessageFlags
	UpdateMailMessageFlagsByUID  = mailstore.UpdateMailMessageFlagsByUID
	UpsertMailFolder             = mailstore.UpsertMailFolder
	UpsertMailMessages           = mailstore.UpsertMailMessages
)

// Address encoding helpers, kept addressable from the service tests.
var (
	marshalAddrs   = mailstore.MarshalAddrs
	unmarshalAddrs = mailstore.UnmarshalAddrs
)
