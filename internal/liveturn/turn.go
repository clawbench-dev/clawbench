// Package liveturn runs the embedded TCP relay used by meeting media.
//
// Browsers cannot accept TCP connections from each other for WebRTC, so a
// meeting that prefers (or falls back to) TCP needs a relay. This package embeds
// a small TURN server (pure Go, no cgo) listening on ONE TCP port; the relay's
// own hop to the peer stays UDP, which is how TURN over TCP normally works.
//
// The server is deliberately narrow: it only relays for credentials signed by
// this process for a meeting that still exists. It is not an open proxy.
package liveturn

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // TURN REST credentials are defined over HMAC-SHA1
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/logging"
	"github.com/pion/turn/v4"
)

const (
	// Realm is the TURN realm. Browsers never see it; it only feeds the
	// long-term credential key calculation.
	Realm = "clawbench"
	// CredentialTTL matches the LiveKit join token lifetime: long enough for a
	// meeting that runs over, short enough that a leaked credential expires the
	// same day.
	CredentialTTL = 12 * time.Hour
)

// Config is what Start needs. Port 0 means "disabled"; Host empty binds all
// interfaces. ValidToken rejects credentials for a meeting that no longer
// exists (called on every authentication).
type Config struct {
	Host       string
	Port       int
	PublicHost string
	ValidToken func(token string) bool
}

// Status is the snapshot shown in settings and returned by the status API.
type Status struct {
	// Enabled reports whether a relay port was configured (Port > 0).
	Enabled bool `json:"enabled"`
	// Running reports whether the listener is actually serving.
	Running bool `json:"running"`
	// Port is the configured/listening port (0 when disabled).
	Port int `json:"port"`
	// Host is the advertised public host, when configured.
	Host string `json:"host,omitempty"`
	// RelayIP is the address the relay puts in its own relayed candidates: the
	// only address a peer can reach it on. It is what a browser must be told
	// when it cannot use the address its own page was served from.
	RelayIP string `json:"relay_ip,omitempty"`
	// Error explains why a configured relay is not running.
	Error string `json:"error,omitempty"`
}

// Credentials is one participant's ephemeral TURN account. The client turns
// Port/Host into `turn:<host>:<port>?transport=tcp`; Host empty means "use the
// page's own hostname".
type Credentials struct {
	Host       string `json:"host,omitempty"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Credential string `json:"credential"`
}

// Server is one embedded TURN listener.
type Server struct {
	mu     sync.Mutex
	cfg    Config
	status Status
	secret string
	srv    *turn.Server
}

// NewServer returns an unstarted server.
func NewServer(cfg Config) *Server {
	return &Server{cfg: cfg}
}

// Start binds the TCP listener and starts the TURN server.
//
// A configured port that cannot be bound does NOT crash the process: the error
// is recorded in Status so settings can show "TCP relay unavailable" and
// meetings fall back to UDP instead of failing silently.
func (s *Server) Start() Status {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.srv != nil {
		return s.status
	}
	if s.cfg.Port == 0 {
		s.status = Status{Enabled: false, Running: false, Port: 0}
		return s.status
	}
	base := Status{Enabled: true, Port: s.cfg.Port, Host: s.cfg.PublicHost}
	if s.cfg.Port < 0 || s.cfg.Port > 65535 {
		base.Error = fmt.Sprintf("invalid tcp_port %d", s.cfg.Port)
		s.status = base
		return s.status
	}

	secret, err := randomSecret()
	if err != nil {
		base.Error = "generate relay secret: " + err.Error()
		s.status = base
		return s.status
	}

	addr := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	// ListenConfig (not net.Listen) so the listener is bound under a context:
	// the relay is started from a request path and must not outlive it silently.
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
	if err != nil {
		base.Error = fmt.Sprintf("listen %s: %v", addr, err)
		s.status = base
		return s.status
	}

	relayIP := s.relayIP()
	base.RelayIP = relayIP.String()
	relayBind := s.cfg.Host
	if relayBind == "" || relayBind == "localhost" {
		relayBind = "0.0.0.0"
	}
	s.secret = secret
	srv, err := turn.NewServer(turn.ServerConfig{
		Realm: Realm,
		AuthHandler: func(username, realm string, _ net.Addr) ([]byte, bool) {
			return s.authenticate(username, realm)
		},
		ListenerConfigs: []turn.ListenerConfig{
			{
				Listener: ln,
				RelayAddressGenerator: &turn.RelayAddressGeneratorStatic{
					RelayAddress: relayIP,
					Address:      relayBind,
				},
			},
		},
		LoggerFactory: logging.NewDefaultLoggerFactory(),
	})
	if err != nil {
		_ = ln.Close()
		base.Error = "start relay: " + err.Error()
		s.status = base
		return s.status
	}
	s.srv = srv
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		base.Port = tcpAddr.Port
	}
	base.Running = true
	s.status = base
	slog.Info("live TCP relay started", "port", base.Port, "bind_host", s.cfg.Host, "public_host", s.cfg.PublicHost)
	return s.status
}

// Stop closes the listener. Safe to call when not running.
func (s *Server) Stop() {
	s.mu.Lock()
	srv := s.srv
	s.srv = nil
	s.status.Running = false
	s.mu.Unlock()
	if srv != nil {
		_ = srv.Close()
	}
}

// Status returns the current snapshot.
func (s *Server) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Issue signs a short-lived credential for one meeting token. ok is false when
// the relay is not running (disabled or failed to start).
func (s *Server) Issue(meetingToken string) (Credentials, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.srv == nil || !s.status.Running || meetingToken == "" {
		return Credentials{}, false
	}
	username, credential, err := turn.GenerateLongTermTURNRESTCredentials(s.secret, meetingToken, CredentialTTL)
	if err != nil {
		return Credentials{}, false
	}
	return Credentials{
		Host:       s.cfg.PublicHost,
		Port:       s.status.Port,
		Username:   username,
		Credential: credential,
	}, true
}

func (s *Server) authenticate(username, realm string) ([]byte, bool) {
	// The realm is fixed: accepting a client-chosen realm would let a caller
	// pick the credential key derivation input. The TURN spec requires the
	// server to reject anything other than its configured realm.
	if realm != Realm {
		return nil, false
	}
	expRaw, token, ok := strings.Cut(username, ":")
	if !ok || token == "" {
		return nil, false
	}
	now := time.Now().Unix()
	exp, err := strconv.ParseInt(expRaw, 10, 64)
	if err != nil || exp < now || exp > now+int64(CredentialTTL/time.Second)+60 {
		return nil, false
	}
	if s.cfg.ValidToken != nil && !s.cfg.ValidToken(token) {
		return nil, false
	}
	password, err := restPassword(s.secret, username)
	if err != nil {
		return nil, false
	}
	return turn.GenerateAuthKey(username, realm, password), true
}

func restPassword(secret, username string) (string, error) {
	mac := hmac.New(sha1.New, []byte(secret))
	if _, err := mac.Write([]byte(username)); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}

// relayIP picks the address advertised in relayed candidates. An IP in
// PublicHost wins; otherwise the first non-loopback IPv4 on this machine; when
// there is none (offline container, loopback-only test) fall back to loopback.
func (s *Server) relayIP() net.IP {
	if ip := net.ParseIP(strings.TrimSpace(s.cfg.PublicHost)); ip != nil {
		return ip
	}
	// A specific bind address is the most reliable hint about which local IP
	// peers can reach this server on.
	if ip := net.ParseIP(strings.TrimSpace(s.cfg.Host)); ip != nil && !ip.IsUnspecified() {
		return ip
	}
	if host := strings.TrimSpace(s.cfg.PublicHost); host != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		cancel()
		if err == nil {
			for _, a := range addrs {
				if v4 := a.IP.To4(); v4 != nil && !v4.IsLoopback() {
					return v4
				}
			}
		}
	}
	if ip := firstLocalIPv4(); ip != nil {
		return ip
	}
	slog.Warn("liveturn: no reachable local IPv4; relayed candidates will point at loopback — set live.public_host")
	return net.ParseIP("127.0.0.1")
}

func firstLocalIPv4() net.IP {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		v4 := ip.To4()
		if v4 != nil && !v4.IsLoopback() {
			return v4
		}
	}
	return nil
}

// ErrNotRunning is returned by package-level helpers when no relay is active.
var ErrNotRunning = errors.New("liveturn: relay is not running")

var (
	defaultMu     sync.Mutex
	defaultServer *Server
)

// startLocked replaces the process-wide relay with srv, stopping prev first.
// The caller must hold defaultMu.
//
// prev.Stop() and srv.Start() both finish before defaultMu is released: a
// concurrent Stop()/Ensure()/Start() therefore sees a settled state instead of
// racing to close a relay another meeting has just bound. Server.Stop only
// closes the listener and never calls back into this package, so holding
// defaultMu across it cannot self-deadlock.
func startLocked(prev, srv *Server) Status {
	defaultServer = srv
	if prev != nil {
		prev.Stop()
	}
	return srv.Start()
}

// Start replaces the process-wide relay with one configured from cfg.
func Start(cfg Config) Status {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	return startLocked(defaultServer, NewServer(cfg))
}

// Ensure starts the process-wide relay if none is running, and returns the
// current status. An already-running relay is left alone: a second meeting
// shares it instead of rebinding the port under the first one. A previous
// failed start is retried (the port may have been freed since).
func Ensure(cfg Config) Status {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	if defaultServer != nil {
		if st := defaultServer.Status(); st.Running {
			return st
		}
	}
	return startLocked(defaultServer, NewServer(cfg))
}

// Stop stops the process-wide relay.
func Stop() {
	defaultMu.Lock()
	defer defaultMu.Unlock()
	srv := defaultServer
	defaultServer = nil
	if srv != nil {
		srv.Stop()
	}
}

// CurrentStatus returns the process-wide relay status.
func CurrentStatus() Status {
	defaultMu.Lock()
	srv := defaultServer
	defaultMu.Unlock()
	if srv == nil {
		return Status{}
	}
	return srv.Status()
}

// IssueForMeeting signs a credential for a meeting token on the process-wide
// relay.
func IssueForMeeting(meetingToken string) (Credentials, bool) {
	defaultMu.Lock()
	srv := defaultServer
	defaultMu.Unlock()
	if srv == nil {
		return Credentials{}, false
	}
	return srv.Issue(meetingToken)
}
