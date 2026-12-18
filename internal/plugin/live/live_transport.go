package live

import (
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"

	"clawbench/internal/liveshare"
	"clawbench/internal/liveturn"
	"clawbench/internal/model"
	"clawbench/internal/platform"
)

// liveTransportMu serializes starting the relay for a meeting against the
// "last room is gone → stop" check. Without it, a meeting ending on one
// goroutine (Len()==0, about to Stop) can race a new meeting starting on
// another (Ensure sees the old relay, then Stop closes the port under it).
var liveTransportMu sync.Mutex

// isLoopbackHost reports whether host names only the local machine, so a
// relay bound there is unreachable from other participants.
func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(host)
	// A Host header may carry the port and IPv6 brackets; strip both so the
	// literal forms (`[::1]:20000`, `localhost:20000`) are recognized too.
	if stripped, _, err := net.SplitHostPort(h); err == nil {
		h = stripped
	}
	h = strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return h == "localhost"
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
//
// pageHost is the host the participant's page is served from (the request's
// Host header). When live.public_host is empty the account carries NO host, so
// the browser builds `turn:<its own hostname>:<port>` itself — which is the
// right answer for every real deployment. The one exception is a loopback page:
// Firefox refuses to contact a TURN server on a loopback address (it fails the
// allocation with error 701 and never opens the TCP connection), so a meeting
// opened at 127.0.0.1 / localhost would silently lose its TCP attempt. For that
// case we hand out a LAN address instead, which the relay is already bound to.
func turnInfoForRoom(room *liveshare.Room, pageHost string) *liveshare.TURNInfo {
	cred, ok := liveturn.IssueForMeeting(room.Token())
	if !ok {
		return nil
	}
	host := cred.Host
	if host == "" && isLoopbackHost(pageHost) {
		host = relayFallbackHost()
	}
	return &liveshare.TURNInfo{
		Host:       host,
		Port:       cred.Port,
		Username:   cred.Username,
		Credential: cred.Credential,
	}
}

// relayFallbackHost is the address a loopback page is pointed at instead of
// loopback. Package-level so tests can pin it: a test machine's real interfaces
// decide what it returns.
var relayFallbackHost = func() string {
	if ip := platform.GetOutboundIP(); ip != "" {
		return ip
	}
	for _, ip := range platform.GetLocalIPs() {
		if parsed := net.ParseIP(ip); parsed != nil && parsed.To4() != nil && !parsed.IsLoopback() {
			return ip
		}
	}
	return ""
}

// requestPageHost is the hostname the request was made to, without the port.
func requestPageHost(r *http.Request) string {
	if r == nil {
		return ""
	}
	h := strings.TrimSpace(r.Host)
	if stripped, _, err := net.SplitHostPort(h); err == nil {
		h = stripped
	}
	return strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
}
