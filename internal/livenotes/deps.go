package livenotes

import "errors"

// Names this package needs that are declared elsewhere in internal/service (or
// in a package it was split from). Defined locally rather than imported: the
// service package imports this one through its alias file, so importing back
// would be a cycle.
const (
	// i18nNameKey is the placeholder name every i18n key with a {{.Name}} slot
	// uses. Same value as the constant in service/group_store.go.
	i18nNameKey = "Name"
	// sourceManual is the message source recorded for a turn the user typed.
	sourceManual = "manual"
)

// ErrSummaryModelNotConfigured is the "nothing to do" outcome when the summary
// model is not configured. It is the same sentinel the service package exposes
// (declared there in session_auto_title.go); livenotes keeps its own copy so it
// does not have to import service, and the service alias file points at THIS
// one so errors.Is keeps matching across the two packages.
var ErrSummaryModelNotConfigured = errors.New("summary model not configured")
