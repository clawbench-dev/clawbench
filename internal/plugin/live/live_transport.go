package live

import (
	"log/slog"
	"net"
	"sync"

	"clawbench/internal/liveshare"
	"clawbench/internal/liveturn"
	"clawbench/internal/model"
)

// liveTransportMu serializes starting the relay for a meeting against the
// "last room is gone → stop" check. Without it, a meeting ending on one
// goroutine (Len()==0, about to Stop) can race a new meeting starting on
// another (Ensure sees the old relay, then Stop closes the port under it).
var liveTransportMu sync.Mutex

// isLoopbackHost reports whether host names only the local machine, so a
// relay bound there is unreachable from other participants.
func isLoopbackHost(host string) bool {
	h := host
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	if h == "localhost" {
		return true
	}
	return false
}

// ensureLiveTransport starts the embedded TCP relay for an active meeting.
//
// The listener exists ONLY while at least one meeting room exists: a meeting
// start calls this, and the last room going away stops it. A port that is busy
// is logged and otherwise ignored — the meeting still starts and simply uses
// UDP, which is exactly the automatic fallback the client already implements.
func ensureLiveTransport() {
	liveTransportMu.Lock()
	defer liveTransportMu.Unlock()

	cfg := model.ConfigInstance
	if cfg.Live.TCPPort == 0 {
		// Disabled: make sure a relay started for an earlier configuration does
		// not keep listening (and signing credentials) after the port was set
		// back to 0.
		liveturn.Stop()
		return
	}
	host := cfg.Live.TCPHost
	if host == "" {
		host = cfg.Host
	}
	if cfg.Live.PublicHost == "" && isLoopbackHost(host) {
		slog.Warn("meeting TCP relay binds to loopback with no live.public_host; remote participants cannot reach it unless live.public_host or a port forward is configured",
			"bind_host", host, "port", cfg.Live.TCPPort)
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
//
// The room count and the stop happen under liveTransportMu, the same lock
// ensureLiveTransport takes: a room created concurrently either is visible to
// Len() (so the relay stays up for it) or waits until the stop finishes and
// then starts a fresh relay.
func stopLiveTransportIfIdle() {
	liveTransportMu.Lock()
	defer liveTransportMu.Unlock()
	if LiveRegistry.Len() == 0 {
		liveturn.Stop()
	}
}

// ReconcileLiveTransport applies a changed relay configuration after a config
// PATCH. Disabling the relay (tcp_port 0) stops a running listener even while
// a meeting is in progress — the "disabled" setting must not leave the port
// exposed; existing media falls back to UDP. Enabling it (or changing the
// port) leaves startup to the next meeting: no listener is opened outside a
// meeting.
func ReconcileLiveTransport() {
	liveTransportMu.Lock()
	defer liveTransportMu.Unlock()
	if model.ConfigInstance.Live.TCPPort == 0 {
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
