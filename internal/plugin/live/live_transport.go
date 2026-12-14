package live

import (
	"net/http"

	"clawbench/internal/httpx"
	"clawbench/internal/liveshare"
	"clawbench/internal/liveturn"
)

// turnInfoForRoom signs a TCP relay account for this room, or returns nil when
// the embedded relay is disabled or failed to start. A nil result is not an
// error: the client then skips the TCP attempt and uses UDP directly.
func turnInfoForRoom(room *liveshare.Room) *liveshare.TURNInfo {
	cred, ok := liveturn.IssueForMeeting(room.Token())
	if !ok {
		return nil
	}
	return &liveshare.TURNInfo{
		Host:       cred.Host,
		Port:       cred.Port,
		Username:   cred.Username,
		Credential: cred.Credential,
	}
}

// ServeLiveTransportStatus reports the embedded TCP relay's configured port and
// whether it is actually running. Settings shows this read-only so an operator
// can see why a TCP-preferred meeting fell back to UDP.
func ServeLiveTransportStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.WriteLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, liveturn.CurrentStatus())
}
