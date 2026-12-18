package service

import "clawbench/internal/sharestore"

// Share-link persistence and the share master switch live in
// internal/sharestore: everything there is plain CRUD over file_shares /
// session_shares / share_views plus the security and expiry rules, and none of
// it touches a session's runtime state. These aliases keep the service.Xxx
// names the handlers, the share plugins and the tests already use.
//
// The share payload builder (session_share_payload.go) stays in service: it
// reads chat messages, group members, tool calls and thinking blocks, which are
// session runtime data.

type (
	FileShare         = sharestore.FileShare
	SessionShare      = sharestore.SessionShare
	ShareView         = sharestore.ShareView
	ShareViewSummary  = sharestore.ShareViewSummary
	ShareRevokeResult = sharestore.ShareRevokeResult
)

const (
	ShareKindFile    = sharestore.ShareKindFile
	ShareKindSession = sharestore.ShareKindSession
	ShareKindMeeting = sharestore.ShareKindMeeting
)

// lower-case names the rest of this package still calls by:
//   - live_notes.go builds a meeting link's expiry with shareLinkExpiry();
//   - db_hooks.go wires the table rebuild migration as a migration hook.
var (
	shareLinkExpiry              = sharestore.ShareLinkExpiry
	migrateSessionSharesToIDOnly = sharestore.MigrateSessionSharesToIDOnly
)

var (
	ShareExpiryForDays               = sharestore.ShareExpiryForDays
	ValidShareTTLDays                = sharestore.ValidShareTTLDays
	FormatShareTime                  = sharestore.FormatShareTime
	GetFileSharePasswordHash         = sharestore.GetFileSharePasswordHash
	GetFileShareSecurityByPath       = sharestore.GetFileShareSecurityByPath
	GetSessionShareSecurityBySession = sharestore.GetSessionShareSecurityBySession
	GetSessionSharePasswordHash      = sharestore.GetSessionSharePasswordHash
	GetLiveNoteSharePasswordHash     = sharestore.GetLiveNoteSharePasswordHash
	UpdateShareSecurity              = sharestore.UpdateShareSecurity
	RecordShareView                  = sharestore.RecordShareView
	ListShareViews                   = sharestore.ListShareViews
	ShareViewSummaries               = sharestore.ShareViewSummaries
	GenerateShareToken               = sharestore.GenerateShareToken
	UpsertFileShare                  = sharestore.UpsertFileShare
	UpsertFileShareWithSecurity      = sharestore.UpsertFileShareWithSecurity
	GetFileShareByToken              = sharestore.GetFileShareByToken
	GetFileShareProjectByToken       = sharestore.GetFileShareProjectByToken
	GetFileShareByPath               = sharestore.GetFileShareByPath
	DeleteFileShareByToken           = sharestore.DeleteFileShareByToken
	DeleteFileShareByPath            = sharestore.DeleteFileShareByPath
	DeleteFileSharesUnderPath        = sharestore.DeleteFileSharesUnderPath
	DeleteFileShareByPaths           = sharestore.DeleteFileShareByPaths
	DeleteAllFileShares              = sharestore.DeleteAllFileShares
	ListFileShares                   = sharestore.ListFileShares
	UpsertSessionShare               = sharestore.UpsertSessionShare
	UpsertSessionShareWithSecurity   = sharestore.UpsertSessionShareWithSecurity
	GetSessionShareByToken           = sharestore.GetSessionShareByToken
	GetSessionShareBySession         = sharestore.GetSessionShareBySession
	GetSessionShareProjectByToken    = sharestore.GetSessionShareProjectByToken
	DeleteSessionShareByToken        = sharestore.DeleteSessionShareByToken
	DeleteSessionShareBySession      = sharestore.DeleteSessionShareBySession
	ListSessionShares                = sharestore.ListSessionShares
	RevokeAllShares                  = sharestore.RevokeAllShares
)
