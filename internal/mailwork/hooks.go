package mailwork

import (
	"clawbench/internal/mail"
	"clawbench/internal/mailstore"
)

// Two things a mail sync must do after caching messages belong to the session
// runtime, not here: announce new inbox mail (the notification center and the
// IM push hooks live in internal/service) and evaluate email-triggered tasks
// (the scheduler is there too). Both are injected instead of imported, so this
// package stays free of the service package.
//
// The wiring happens once at startup, in service's installDBHooks.

// InboxNotifyHook announces messages a sync pass just cached. firstSync marks
// the initial pass of a freshly configured account, which is history rather
// than news.
type InboxNotifyHook func(accountID int64, folder mail.Folder, inserted []mailstore.MailMessage, firstSync bool)

// MailTriggerHook evaluates email-triggered tasks against the new messages.
type MailTriggerHook func(accountID int64, folderPath string, inserted []mailstore.MailMessage)

var (
	inboxNotifyHook InboxNotifyHook
	mailTriggerHook MailTriggerHook
)

// SetInboxNotifyHook wires the new-mail announcement. Called from service at
// startup.
func SetInboxNotifyHook(fn InboxNotifyHook) { inboxNotifyHook = fn }

// SetMailTriggerHook wires the email-trigger evaluation. Called from service at
// startup.
func SetMailTriggerHook(fn MailTriggerHook) { mailTriggerHook = fn }

func notifyNewInboxMail(accountID int64, folder mail.Folder, inserted []mailstore.MailMessage, firstSync bool) {
	if inboxNotifyHook == nil {
		return
	}
	inboxNotifyHook(accountID, folder, inserted, firstSync)
}

func fireMailTaskTriggers(accountID int64, folderPath string, inserted []mailstore.MailMessage) {
	if mailTriggerHook == nil {
		return
	}
	mailTriggerHook(accountID, folderPath, inserted)
}
