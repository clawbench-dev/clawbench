package model

// LiveConfig is the config.yaml `live` section: the TCP relay used by meetings.
//
// It exists because WebRTC media normally rides UDP, and browsers cannot listen
// on TCP for each other. A TCP-only network therefore needs a relay server; we
// embed a small TURN server for that (see internal/liveturn). Only ONE TCP port
// is opened — the client-to-relay hop is TCP, and the relay reaches its peer
// over UDP as TURN normally does.
type LiveConfig struct {
	// TCPPort is the TCP listener port for the embedded relay.
	//
	//   0 (explicitly configured) = relay disabled
	//   omitted                   = main port + 10 (e.g. 20000 → 20010)
	//
	// The default avoids the SSH tunnel port (main + 1) so one machine can run
	// both without a collision. Presence is resolved in ApplyDefaults because
	// "omitted" and an explicit 0 mean different things.
	TCPPort int `yaml:"tcp_port"`
	// TCPHost is the bind address for the relay listener. Empty follows `host`
	// (the main server's bind address).
	TCPHost string `yaml:"tcp_host"`
	// PublicHost is the host name or IP browsers use to reach the relay. Leave
	// it empty to use the page's own hostname; set it when the server sits
	// behind NAT or a reverse proxy that presents a different name.
	PublicHost string `yaml:"public_host"`
}

// DefaultLiveTCPPortOffset is how far the default relay port sits above the
// main port. Ten leaves room for the SSH tunnel (main + 1) and a few manual
// experiments without stepping on them.
const DefaultLiveTCPPortOffset = 10
