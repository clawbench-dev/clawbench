package live

import (
	"log/slog"

	"clawbench/internal/liveshare"
	"clawbench/internal/liveturn"
	"clawbench/internal/model"
)

// ensureLiveTransport starts the embedded TCP relay for an active meeting.
//
// The listener exists ONLY while at least one meeting room exists: a meeting
// start calls this, and the last room going away stops it. A port that is busy
// is logged and otherwise ignored — the meeting still starts and simply uses
// UDP, which is exactly the automatic fallback the client already implements.
func ensureLiveTransport() {
	cfg := model.ConfigInstance
	if cfg.Live.TCPPort == 0 {
		return
	}
	host := cfg.Live.TCPHost
	if host == "" {
		host = cfg.Host
	}
	st := liveturn.Ensure(liveturn.Config{
		Host:       host,
		Port:       cfg.Live.TCPPort,
		PublicHost: cfg.Live.PublicHost,
		ValidToken: func(token string) bool { return LiveRegistry.Get(token) != nil },
	})
	if st.Enabled && !st.Running && st.Error != "" {
		slog.Warn("meeting TCP relay unavailable, meetings will use UDP", "port", st.Port, "err", st.Error)
	}
}

// stopLiveTransportIfIdle closes the relay once the last meeting room is gone,
// so the TCP port is not held while nobody is in a meeting.
func stopLiveTransportIfIdle() {
	if LiveRegistry.Len() == 0 {
		liveturn.Stop()
	}
}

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
