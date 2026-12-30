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
	// Protocol is what KIND of target this mapping points at: "tcp" (an
	// ordinary TCP endpoint) or "serial" (a device UART). What a tcp target
	// actually speaks (http / https / ssh) is not stored — it is probed on
	// demand and reported in DetectedProtocol.
	Protocol  string `json:"protocol"`  // tcp | serial
	Direction string `json:"direction"` // "forward" (default) or "reverse"
	// TargetKind is "local" (the client; existing behavior) or "bridge" (a
	// registered bridge device the server streams to). Empty values are local.
	TargetKind string      `json:"targetKind,omitempty"`
	DeviceID   string      `json:"deviceId,omitempty"`
	Serial     *SerialSpec `json:"serial,omitempty"`
	Active     bool        `json:"active"`  // Whether the mapping is currently live
	Enabled    bool        `json:"enabled"` // User-controlled enable/disable; disabled stops forwarding
	// Source records who created the mapping. Manual ("manual", the default)
	// mappings stay until the user deletes them; auto ones (created on the
	// user's behalf when a localhost link in chat is clicked, or when the
	// built-in browser is told to open a server-local URL) are reclaimed once
	// they go idle. See ReapIdleAutoPorts in internal/portregistry.
	Source string `json:"source"`
	// DetectedProtocol is what the target actually speaks on the wire
	// ("http" / "https" / "ssh"), filled in from a probe for display only.
	// Empty when the mapping is serial, was never probed, or the probe did not
	// recognize the answer (then the UI just shows it as plain TCP).
	DetectedProtocol string `json:"detectedProtocol,omitempty"`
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

// IsBridge reports whether the far end of this mapping is a bridge device.
func (p *ForwardedPort) IsBridge() bool {
	return p.TargetKind == TargetKindBridge && p.DeviceID != ""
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
