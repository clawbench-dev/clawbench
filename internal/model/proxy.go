package model

// Port forwarding directions.
//
// DirectionForward ("forward") is the classic ssh -L mapping: the client
// listens locally and the server dials the target. DirectionReverse
// ("reverse") is ssh -R: the server binds a loopback port and every connection
// is handed back to the client, which dials the target on its own machine.
const (
	DirectionForward = "forward"
	DirectionReverse = "reverse"
)

// ForwardedPort represents a registered forwarded port.
//
// Port/LocalPort/Host are reused across directions; their meaning depends on
// Direction:
//
//	forward: Port = target port on the server side, LocalPort = client-side
//	         listening port, Host = server-side target host.
//	reverse: Port = port to expose on the client, LocalPort = port bound on the
//	         server, Host = client-side target host.
type ForwardedPort struct {
	Port      int    `json:"port"`      // Target port (see Direction)
	LocalPort int    `json:"localPort"` // Listening port (see Direction)
	Host      string `json:"host"`      // Target host (see Direction; empty = 127.0.0.1)
	Name      string `json:"name"`      // User-friendly name (e.g. "Vite Dev Server")
	Protocol  string `json:"protocol"`  // "http" or "https" (default: "http")
	Direction string `json:"direction"` // "forward" (default) or "reverse"
	Active    bool   `json:"active"`    // Whether the mapping is currently live
	Enabled   bool   `json:"enabled"`   // User-controlled enable/disable; disabled stops forwarding
	// Source records who created the mapping. Manual ("manual", the default)
	// mappings stay until the user deletes them; auto ones (created on the
	// user's behalf when AI opens a server-local URL in the browser, or when a
	// localhost link in chat is clicked) are reclaimed once they go idle. See
	// ReapIdleAutoPorts in internal/portregistry.
	Source string `json:"source"`
}

// Port mapping origins. Source is a one-way ladder: a manual registration may
// take over an auto entry (the user now wants it for good), but an automatic
// one never downgrades a mapping the user created or edited.
const (
	PortSourceManual = "manual"
	PortSourceAuto   = "auto"
)

// NormalizePortSource maps any input to a valid source, defaulting to
// "manual" — the conservative side, since manual mappings are never reclaimed.
func NormalizePortSource(source string) string {
	if source == PortSourceAuto {
		return PortSourceAuto
	}
	return PortSourceManual
}

// IsAuto reports whether this mapping was created automatically and may be
// reclaimed once idle.
func (p *ForwardedPort) IsAuto() bool {
	return p.Source == PortSourceAuto
}

// NormalizeDirection maps any input to a valid direction, defaulting to
// "forward". Mirrors how Protocol is normalized: an unknown value is not an
// error, it is simply the default.
func NormalizeDirection(direction string) string {
	if direction == DirectionReverse {
		return DirectionReverse
	}
	return DirectionForward
}

// IsReverse reports whether this port is an ssh -R (client → server) mapping.
func (p *ForwardedPort) IsReverse() bool {
	return p.Direction == DirectionReverse
}
