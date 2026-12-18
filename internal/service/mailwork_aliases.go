package service

import "clawbench/internal/mailwork"

// Mail sync, sending and attachment staging live in internal/mailwork: IMAP
// fetches, message actions and the background sync worker — none of it touches
// a session. What stays here is the two hooks that DO belong to the runtime
// (mail_notify.go announces new inbox mail, mail_task_trigger.go evaluates
// email-triggered tasks), wired in installDBHooks.

type (
	MailFlagPatch          = mailwork.MailFlagPatch
	MailOutgoingAttachment = mailwork.MailOutgoingAttachment
	MailReplyContext       = mailwork.MailReplyContext
	MailSendRequest        = mailwork.MailSendRequest
	MailStagedAttachment   = mailwork.MailStagedAttachment
	MailSyncResult         = mailwork.MailSyncResult
	MailSyncWorker         = mailwork.MailSyncWorker
)

var (
	ErrMailAccountInvalid            = mailwork.ErrMailAccountInvalid
	ErrMailAttachmentMissing         = mailwork.ErrMailAttachmentMissing
	ErrMailAttachmentTooLarge        = mailwork.ErrMailAttachmentTooLarge
	ErrMailNoRecipients              = mailwork.ErrMailNoRecipients
	ErrMailSyncBusy                  = mailwork.ErrMailSyncBusy
	BuildMailReplyContext            = mailwork.BuildMailReplyContext
	DeleteMailAccountAttachmentFiles = mailwork.DeleteMailAccountAttachmentFiles
	DeleteMailAttachmentFiles        = mailwork.DeleteMailAttachmentFiles
	DeleteMailMessage                = mailwork.DeleteMailMessage
	FetchOlderMailMessages           = mailwork.FetchOlderMailMessages
	GetMailMessageDetail             = mailwork.GetMailMessageDetail
	MailMaxAttachmentBytes           = mailwork.MailMaxAttachmentBytes
	MarkMailFolderRead               = mailwork.MarkMailFolderRead
	MoveMailMessage                  = mailwork.MoveMailMessage
	OpenMailAttachment               = mailwork.OpenMailAttachment
	SendMail                         = mailwork.SendMail
	SetMailMessageFlags              = mailwork.SetMailMessageFlags
	StageMailAttachments             = mailwork.StageMailAttachments
	StartMailSyncWorker              = mailwork.StartMailSyncWorker
	StopMailSyncWorker               = mailwork.StopMailSyncWorker
	SyncMailAccount                  = mailwork.SyncMailAccount
	TestMailAccount                  = mailwork.TestMailAccount
)
