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
)

// liveTransportMu serializes starting the relay for a meeting against the
// "last room is gone → stop" check. Without it, a meeting ending on one
// goroutine (Len()==0, about to Stop) can race a new meeting starting on
// another (Ensure sees the old relay, then Stop closes the port under it).
var liveTransportMu sync.Mutex

// isLoopbackHost reports whether host names only the local machine, so a
// relay bound there is unreachable from other participants.
//
// Mirrors the rule in internal/plugin/browser/loopback.go (RFC 6761: `localhost`
// and every `*.localhost` name resolve to loopback). It cannot be imported from
// there — plugins may not import each other — so the rules live in both places;
// keep them in step.
func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	// A Host header may carry the port and IPv6 brackets; strip both so the
	// literal forms (`[::1]:20000`, `localhost:20000`) are recognized too.
	if stripped, _, err := net.SplitHostPort(h); err == nil {
		h = stripped
	}
	h = strings.TrimSuffix(h, ".")
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(strings.Trim(h, "[]")); ip != nil {
		return ip.IsLoopback()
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
//
// pageHost is the host the participant's page is served from (the request's
// Host header, or X-Forwarded-Host). When live.public_host is empty the account
// carries NO host, so the browser builds `turn:<its own hostname>:<port>` itself
// — the right answer for every real deployment. The exception is a loopback
// address: Firefox refuses to contact a TURN server on loopback (the allocation
// fails with error 701 and it never opens the TCP connection), so a meeting
// opened at 127.0.0.1 / localhost would silently lose its TCP attempt. There we
// hand out the address the relay advertises to its own peers instead — the ONLY
// address that can work, since the peer is told the same one.
func turnInfoForRoom(room *liveshare.Room, pageHost string) *liveshare.TURNInfo {
	cred, ok := liveturn.IssueForMeeting(room.Token())
	if !ok {
		return nil
	}
	host := cred.Host
	if isLoopbackHost(host) || (host == "" && isLoopbackHost(pageHost)) {
		// Empty when the relay has no non-loopback address of its own: it is
		// bound to loopback (reachable only there) or the machine has no usable
		// interface. Leaving the host unset keeps the browser on its own
		// hostname, which is what worked before; inventing an address here
		// would break a configuration that currently connects.
		if alt := relayFallbackHost(); alt != "" {
			host = alt
		}
	}
	return &liveshare.TURNInfo{
		Host:       host,
		Port:       cred.Port,
		Username:   cred.Username,
		Credential: cred.Credential,
	}
}

// advertisedRelayHost picks the address to hand a browser from what the relay
// advertises to its own peers. Loopback and unspecified addresses are useless
// as a substitute (that is the case we are fixing), so they answer "".
func advertisedRelayHost(raw string) string {
	ip := net.ParseIP(strings.TrimSpace(raw))
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
		return ""
	}
	return ip.String()
}

// relayFallbackHost is the address a loopback page is pointed at instead of
// loopback, or "" when the relay has none to offer.
//
// A package-level var so tests can pin it (the test machine's real interfaces
// decide what it returns), matching platform.dialOutbound. NOTE: no test in this
// package may call t.Parallel() while this is a plain var — the race detector
// would flag the tests that replace it.
var relayFallbackHost = func() string {
	return advertisedRelayHost(liveturn.CurrentStatus().RelayIP)
}

// requestPageHost is the hostname the participant's page is served from.
//
// X-Forwarded-Host wins when present: a reverse proxy that rewrites Host to its
// own upstream address (127.0.0.1) would otherwise make every remote participant
// look like a loopback page, and they would be handed a LAN address of the
// SERVER that they cannot reach.
func requestPageHost(r *http.Request) string {
	if r == nil {
		return ""
	}
	h := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if h != "" {
		if first, _, found := strings.Cut(h, ","); found {
			h = first
		}
		h = strings.TrimSpace(h)
	} else {
		h = strings.TrimSpace(r.Host)
	}
	if stripped, _, err := net.SplitHostPort(h); err == nil {
		h = stripped
	}
	return strings.TrimSuffix(strings.TrimPrefix(h, "["), "]")
}
