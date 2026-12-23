package mailwork

import (
	"context"

	"clawbench/internal/mail"
)

// SetDialerForTest swaps the IMAP dialer for the duration of a test and returns
// a restore function. It exists for the mail tests that live outside this
// package (internal/service drives a real sync to assert what it announces);
// the tests inside can assign mailDialer directly.
func SetDialerForTest(fn func(context.Context, mail.Account) (mail.Client, error)) (restore func()) {
	prev := mailDialer
	mailDialer = fn
	return func() { mailDialer = prev }
}
