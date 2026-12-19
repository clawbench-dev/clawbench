package model

// Notification kinds. Kept as constants so the writer, the API filter and the
// start-up migration of the old per-kind subject columns agree.
const (
	NotificationKindSession = "session"
	NotificationKindTask    = "task"
	NotificationKindForge   = "forge"
	// NotificationKindUsage is a usage-meter threshold crossing. Unlike the
	// other three it has no subject row to navigate to: clicking it opens the
	// meter itself (wide screen) or the settings page (narrow screen).
	NotificationKindUsage = "usage"
	// NotificationKindMeeting is one thing that happened in a running meeting:
	// a remote-control request, a viewer joining, a member starting to share a
	// screen, or the post-meeting minutes finishing. It has no session: the
	// meeting is identified by its share token (live_notes.token), which is
	// what the click opens.
	NotificationKindMeeting = "meeting"
	// NotificationKindMail is newly arrived inbox mail. Its subject is the
	// cached mail_messages row, so the click opens that message in the mail
	// panel. Unlike forge/meeting it carries no project: a mailbox belongs to
	// the person, not to a repository.
	NotificationKindMail = "mail"
	// NotificationKindApp is one entry written by a hosted app on behalf of the
	// user (see internal/apphost). It has no local subject row: the app owns
	// its own domain, and the notification is only a log line the user asked
	// the app to leave. Declared like forge/usage so it is never probed.
	NotificationKindApp = "app"
)
