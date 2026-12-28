package handler

import (
	"net/http"

	"clawbench/internal/service"
)

// rejectWorkflowRunSession answers 409 and reports true when sessionID is a
// workflow RUN session (`session_type = workflow`).
//
// A run session is a projection of its run: model / mode / thinking effort /
// auto-approve / cruise / title / tags are owned by the run, and archive,
// destroy, fork, rewind, reset and scheduled messages would either end the run
// behind the canvas's back or corrupt the node bookkeeping it reads. The UI
// hides all of these; this is the server-side half so an old client or a
// hand-written request cannot break a run.
func rejectWorkflowRunSession(w http.ResponseWriter, r *http.Request, sessionID string) bool {
	if sessionID == "" || !service.IsWorkflowRunSession(sessionID) {
		return false
	}
	writeLocalizedErrorf(w, r, http.StatusConflict, "WorkflowRunNotAllowed")
	return true
}
