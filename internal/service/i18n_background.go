package service

import "clawbench/internal/i18n"

// backgroundText localizes one string for a path that runs without an HTTP
// request — a scheduler goroutine, a forge event hook, an IM bot callback.
//
// The implementation lives in internal/i18n.BackgroundText so a package that is
// being split out of service (internal/mailwork quotes a mail in the user's
// language) can call it without importing service. This stays as the name the
// rest of this package already calls.
func backgroundText(messageID string, templateData ...map[string]any) string {
	return i18n.BackgroundText(messageID, templateData...)
}
