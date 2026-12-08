package ws

// DataScope* name the kinds of project-scoped data a "data_changed" hint can
// refer to. A page subscribes to the scopes it actually shows; the server never
// guesses finer than "this project may have changed".
const (
	// DataScopeProject: anything in this project may have changed.
	DataScopeProject = "project"
	// DataScopeFiles: files in this project may have changed.
	DataScopeFiles = "files"
	// DataScopeTasks: scheduled tasks may have changed.
	DataScopeTasks = "tasks"
	// DataScopeApp: one hosted app's own data may have changed (AppID set).
	DataScopeApp = "app"
)

// DataChangedData is the payload for "data_changed" events.
//
// It is a silent hint, not a notification: never recorded in the notification
// center, never pushed to IM, never replayed. Its only consumer is a page that
// shows project-scoped data (a left-dock panel, a hosted app page, a card) and
// wants to refetch when an AI turn or another actor may have changed it.
type DataChangedData struct {
	ProjectPath string `json:"project_path,omitempty"`
	Scope       string `json:"scope"`
	AppID       string `json:"app_id,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
}
