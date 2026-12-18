package ssh

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strconv"
	"sync"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"clawbench/internal/model"
	"clawbench/internal/portregistry"
)

// ipRecord tracks failed authentication attempts from a single IP.
type ipRecord struct {
	failCount    int
	lastFail     time.Time
	blockedUntil time.Time
}

// authTracker tracks failed SSH authentication attempts per IP address
// and temporarily blocks IPs with too many failures.
type authTracker struct {
	mu      sync.Mutex
	records map[string]*ipRecord // key: IP address
}

const (
	maxAuthFails    = 5 // Block after this many consecutive failures
	initialBlockDur = 5 * time.Minute
	maxBlockDur     = 1 * time.Hour
	cleanupInterval = 10 * time.Minute
	recordTTL       = 30 * time.Minute // Purge records idle this long
)

func newAuthTracker() *authTracker {
	return &authTracker{records: make(map[string]*ipRecord)}
}

// isBlocked returns true if the IP is currently blocked.
func (a *authTracker) isBlocked(ip string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.records[ip]
	if !ok {
		return false
	}
	if rec.blockedUntil.IsZero() || time.Now().Before(rec.blockedUntil) {
		return !rec.blockedUntil.IsZero()
	}
	// Block expired, clear it
	rec.blockedUntil = time.Time{}
	rec.failCount = 0
	return false
}

// recordFailure increments the failure counter for an IP.
// If the counter exceeds maxAuthFails, the IP is blocked with exponential backoff.
func (a *authTracker) recordFailure(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.records[ip]
	if !ok {
		rec = &ipRecord{}
		a.records[ip] = rec
	}
	rec.failCount++
	rec.lastFail = time.Now()
	if rec.failCount >= maxAuthFails {
		// Exponential backoff: initialBlockDur * 2^(infractions - 1), capped at maxBlockDur
		infractions := rec.failCount / maxAuthFails
		dur := initialBlockDur * time.Duration(1<<uint(infractions-1))
		if dur > maxBlockDur {
			dur = maxBlockDur
		}
		rec.blockedUntil = rec.lastFail.Add(dur)
	}
}

// reset clears the failure counter for an IP after successful authentication.
func (a *authTracker) reset(ip string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.records, ip)
}

// cleanup removes expired records. Called periodically.
func (a *authTracker) cleanup() {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for ip, rec := range a.records {
		// Remove records that are unblocked and idle past TTL
		if (rec.blockedUntil.IsZero() || now.After(rec.blockedUntil)) &&
			now.Sub(rec.lastFail) > recordTTL {
			delete(a.records, ip)
		}
	}
}

// extractIP extracts the IP address from a net.Addr.
func extractIP(addr net.Addr) string {
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	return host
}

// Server is an SSH server that supports both local port forwarding
// (direct-tcpip channels) and remote port forwarding (tcpip-forward global
// requests + forwarded-tcpip channels).
//
// Local forwarding lets authenticated clients create `-L` tunnels to any
// reachable host:port (localhost, LAN, or remote). Remote forwarding lets them
// publish a service running on their own machine on a loopback port of this
// server, so processes on the server can reach it.
type Server struct {
	mu               sync.Mutex
	listener         net.Listener
	hostKey          gossh.Signer
	password         string
	passwordIsSHA256 bool
	portReg          *portregistry.Registry
	done             chan struct{}
	closeOnce        sync.Once
	fingerprint      string
	addr             string
	cfg              model.PortForwardConfig
	mainPort         int // ClawBench's own HTTP port — never bindable by a reverse forward

	// Bind-retry budget. A restart can hand this process a port the outgoing
	// one has not released yet; see listenWithRetry. Held per-server (rather
	// than as package constants) so tests can shrink the window.
	bindRetryWindow   time.Duration
	bindRetryInterval time.Duration

	// afterBindHook runs after a successful bind but before the listener is
	// published. Test-only: it makes the narrow Close()-during-bind window
	// deterministic, which is otherwise unreachable from a test.
	afterBindHook func()

	connCount      int
	activeChannels int
	lastConnected  time.Time
	authTracker    *authTracker

	// Active reverse-forward registrations, keyed by connection. Tracked so
	// Close() can release the loopback listeners they bound: without this a
	// hot-reload or shutdown would leak the server-side ports until the client
	// happened to disconnect.
	reverseMu    sync.Mutex
	reverseConns map[*reverseConn]struct{}
}

// reverseConn holds the reverse forwards established by a single SSH connection.
// Each accepted connection on a bound port is handed back to the client over a
// forwarded-tcpip channel opened on this same SSH connection.
type reverseConn struct {
	mu        sync.Mutex
	conn      gossh.Conn
	listeners map[int]*reverseListener // key = server-side bound port
	closed    bool
}

// reverseListener is a loopback listener bound on behalf of a client request.
type reverseListener struct {
	port int
	ln   net.Listener
}

func newReverseConn(c gossh.Conn) *reverseConn {
	return &reverseConn{conn: c, listeners: make(map[int]*reverseListener)}
}

func (rc *reverseConn) add(port int, ln net.Listener) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.listeners[port] = &reverseListener{port: port, ln: ln}
}

// remove detaches and returns the listener for a port, if any.
func (rc *reverseConn) remove(port int) *reverseListener {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rl := rc.listeners[port]
	delete(rc.listeners, port)
	return rl
}

// closeAll closes every listener and returns the ports that were released.
func (rc *reverseConn) closeAll() []int {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.closed {
		return nil
	}
	rc.closed = true
	ports := make([]int, 0, len(rc.listeners))
	for p, rl := range rc.listeners {
		_ = rl.ln.Close()
		ports = append(ports, p)
	}
	rc.listeners = make(map[int]*reverseListener)
	return ports
}

// tcpipForwardRequest is the payload of a tcpip-forward / cancel-tcpip-forward
// global request (RFC 4254 section 7.1). Field order matters: gossh.Marshal
// serializes struct fields in declaration order.
type tcpipForwardRequest struct {
	Addr  string
	Rport uint32
}

// forwardedTCPPayload is the payload of a forwarded-tcpip channel open
// (RFC 4254 section 7.2). Addr/Port must echo the values the client used in its
// tcpip-forward request, because clients match incoming channels on them.
type forwardedTCPPayload struct {
	Addr       string
	Port       uint32
	OriginAddr string
	OriginPort uint32
}

// NewServer creates a new SSH tunnel server.
// When cfg.Port is 0 (unset), defaults to mainPort+1 so SSH runs on an
// adjacent port without requiring explicit configuration.
func NewServer(cfg model.PortForwardConfig, mainPort int, password string, portReg *portregistry.Registry) *Server {
	sshPort := cfg.Port
	if sshPort == 0 {
		sshPort = mainPort + 1
	}

	return &Server{
		password:         password,
		passwordIsSHA256: model.IsSHA256Password(password),
		portReg:          portReg,
		done:             make(chan struct{}),
		addr:             fmt.Sprintf("0.0.0.0:%d", sshPort),
		cfg:              cfg,
		mainPort:         mainPort,
		authTracker:      newAuthTracker(),
		reverseConns:     make(map[*reverseConn]struct{}),

		bindRetryWindow:   defaultBindRetryWindow,
		bindRetryInterval: defaultBindRetryInterval,
	}
}

const (
	// defaultBindRetryWindow bounds how long ListenAndServe keeps retrying a
	// failed bind before giving up.
	//
	// A restart re-launches the new process as soon as the MAIN port (20000)
	// is free, but the outgoing process releases the SSH port (20001) much
	// later: its Close is a deferred call registered early in main(), so LIFO
	// runs it after every other teardown — the terminal manager, file watcher,
	// and IM managers all close first. Measured on a real restart
	// (2026-10-01): "server stopped" at 11:24:15.423 but "SSH tunnel server
	// stopped" only at 11:24:21.459 — the port was held ~6s, and the
	// replacement's bind attempt at 11:24:20.722 lost by 737ms. That teardown
	// is not bounded by anything in this package: each terminal session alone
	// can take up to 4s (SIGTERM grace + SIGKILL grace), so the delay grows
	// with the session count.
	//
	// Before this retry existed the new process logged one error and never
	// listened again: the port stayed unbound for the whole process lifetime
	// and /api/config/test reported "SSH tunnel server is not listening on
	// port 20001" until the next restart. (releaseSSHPortOnShutdown now closes
	// the listener at the start of shutdown so the race window is small; this
	// retry is the safety net for the paths that do not go through it, e.g. a
	// SIGKILL'd process.)
	//
	// 10s comfortably covers the teardown observed above. Retrying longer
	// would only delay the (correct) failure report on a genuinely occupied
	// port.
	defaultBindRetryWindow = 10 * time.Second
	// defaultBindRetryInterval is the gap between bind attempts.
	defaultBindRetryInterval = 100 * time.Millisecond
)

// SetBindRetryForTest overrides the bind-retry window and interval (test helper).
func (s *Server) SetBindRetryForTest(window, interval time.Duration) {
	s.bindRetryWindow = window
	s.bindRetryInterval = interval
}

// SetAfterBindHookForTest installs a callback that runs after a successful bind
// but before the listener is published (test helper). It exists solely to make
// the Close()-during-bind race deterministic.
func (s *Server) SetAfterBindHookForTest(f func()) {
	s.afterBindHook = f
}

// listenWithRetry binds s.addr, retrying while the bind keeps failing until
// the retry window elapses.
//
// Retrying on ANY bind failure (rather than only on address-in-use) is
// deliberate: detecting address-in-use portably would need per-OS errno
// handling, because syscall.EADDRINUSE is an invented value on Windows and
// never matches the real WSAEADDRINUSE (see internal/tunnel/bind.go:165-169
// for the same conclusion). The cost of the broader predicate is bounded —
// a permanently un-bindable address (bad interface, permission) simply
// fails after the window instead of immediately — and it keeps this correct
// on every platform.
//
// The retry also checks s.done: a Close() during the window must not be
// followed by a successful bind, or shutdown would leave a listening socket
// owned by a stopped server.
func (s *Server) listenWithRetry() (net.Listener, error) {
	deadline := time.Now().Add(s.bindRetryWindow)
	for attempt := 0; ; attempt++ {
		select {
		case <-s.done:
			return nil, fmt.Errorf("ssh: server closed before binding %s", s.addr)
		default:
		}

		//nolint:noctx // SSH server uses net.Listener directly
		ln, err := net.Listen("tcp", s.addr)
		if err == nil {
			if attempt > 0 {
				slog.Info(
					"SSH tunnel server bound after retry",
					slog.String("addr", s.addr),
					slog.Int("attempts", attempt+1),
				)
			}
			return ln, nil
		}

		if !time.Now().Before(deadline) {
			return nil, err
		}
		slog.Warn(
			"ssh: bind failed, retrying (port may still be held by the outgoing process)",
			slog.String("addr", s.addr),
			slog.Int("attempt", attempt+1),
			slog.String("err", err.Error()),
		)

		select {
		case <-s.done:
			return nil, fmt.Errorf("ssh: server closed before binding %s", s.addr)
		case <-time.After(s.bindRetryInterval):
		}
	}
}

// ListenAndServe starts the SSH server.
func (s *Server) ListenAndServe() error {
	// Initialize host key (idempotent if already called)
	if err := s.InitHostKey(); err != nil {
		return err
	}

	// Configure SSH server
	config := &gossh.ServerConfig{
		PasswordCallback: func(c gossh.ConnMetadata, pass []byte) (*gossh.Permissions, error) {
			remoteIP := extractIP(c.RemoteAddr())

			if s.authTracker.isBlocked(remoteIP) {
				return nil, fmt.Errorf("ssh: too many authentication failures")
			}

			if c.User() == "clawbench" {
				if s.passwordIsSHA256 {
					// Password is stored as SHA-256 hash — hash the submitted password and compare
					hash := sha256.Sum256([]byte(string(pass) + "clawbench-salt"))
					candidate := hex.EncodeToString(hash[:])
					if subtle.ConstantTimeCompare([]byte(candidate), []byte(s.password[len("sha256:"):])) == 1 {
						s.authTracker.reset(remoteIP)
						return nil, nil
					}
				} else if subtle.ConstantTimeCompare(pass, []byte(s.password)) == 1 {
					s.authTracker.reset(remoteIP)
					return nil, nil
				}
			}

			s.authTracker.recordFailure(remoteIP)
			return nil, fmt.Errorf("ssh: authentication failed")
		},
	}
	config.AddHostKey(s.hostKey)

	// Start TCP listener. Retries, because a restart routinely races the
	// outgoing process for this port (see listenWithRetry).
	listener, err := s.listenWithRetry()
	if err != nil {
		return fmt.Errorf("ssh: failed to listen on %s: %w", s.addr, err)
	}

	if err := s.publishListener(listener); err != nil {
		return err
	}

	// Periodically cleanup expired auth records
	go func() {
		ticker := time.NewTicker(cleanupInterval)
		defer ticker.Stop()
		for {
			select {
			case <-s.done:
				return
			case <-ticker.C:
				s.authTracker.cleanup()
			}
		}
	}()

	slog.Info(
		"SSH tunnel server started",
		slog.String("addr", s.addr),
		slog.String("fingerprint", s.fingerprint),
	)

	for {
		conn, err := listener.Accept()
		if err != nil {
			select {
			case <-s.done:
				return nil // graceful shutdown
			default:
				slog.Error("ssh: accept error", slog.String("err", err.Error()))
				continue
			}
		}

		go s.handleConn(conn, config)
	}
}

// publishListener records the bound listener, refusing to do so if the server
// was closed while the bind was in flight.
//
// Close() reads s.listener under s.mu and would have seen nil had it run
// before this point, so it could not close the listener just created. Without
// this re-check the listener would be leaked and its port held for the life of
// the process — the very failure the bind retry exists to fix.
func (s *Server) publishListener(listener net.Listener) error {
	// Test-only window widener: Close() arriving exactly here is the race this
	// function defends against.
	if s.afterBindHook != nil {
		s.afterBindHook()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.done:
		_ = listener.Close()
		return fmt.Errorf("ssh: server closed before binding %s", s.addr)
	default:
	}
	s.listener = listener
	return nil
}

// Close shuts down the SSH server. Safe to call multiple times.
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		close(s.done)
		s.mu.Lock()
		listener := s.listener
		s.mu.Unlock()
		if listener != nil {
			_ = listener.Close()
		}
		// Release every reverse-forward listener. These live on client
		// connections, not on s.listener, so closing the accept loop above does
		// not free them — without this, shutting down (or hot-reloading onto a
		// new port) would leave the server-side ports bound.
		s.reverseMu.Lock()
		conns := make([]*reverseConn, 0, len(s.reverseConns))
		for rc := range s.reverseConns {
			conns = append(conns, rc)
		}
		s.reverseConns = make(map[*reverseConn]struct{})
		s.reverseMu.Unlock()
		for _, rc := range conns {
			s.releaseReversePorts(rc.closeAll())
		}
		slog.Info("SSH tunnel server stopped")
	})
}

// releaseReversePorts clears the bound state of the given reverse ports in the
// registry so the UI stops reporting them as live.
func (s *Server) releaseReversePorts(ports []int) {
	if s.portReg == nil {
		return
	}
	for _, p := range ports {
		s.portReg.SetReverseBound(p, false)
	}
}

// Fingerprint returns the SSH host key fingerprint.
// Returns empty string if the server has not been started yet.
//
// The read is guarded by s.mu because InitHostKey writes the field from the
// startup goroutine (ListenAndServe) while an HTTP handler may call this at any
// moment once the server reference has been published.
func (s *Server) Fingerprint() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fingerprint
}

// InitHostKey generates or loads the host key and computes the fingerprint.
// This is called automatically by ListenAndServe, but can be called explicitly
// to populate Fingerprint() without starting the TCP listener.
func (s *Server) InitHostKey() error {
	signer, err := s.loadOrGenerateHostKey()
	if err != nil {
		return fmt.Errorf("ssh: failed to setup host key: %w", err)
	}
	s.mu.Lock()
	s.hostKey = signer
	s.fingerprint = gossh.FingerprintSHA256(signer.PublicKey())
	s.mu.Unlock()
	return nil
}

// Port returns the SSH server port number.
func (s *Server) Port() int {
	_, portStr, _ := net.SplitHostPort(s.addr)
	port := 0
	_, _ = fmt.Sscanf(portStr, "%d", &port)
	return port
}

// SSHConnectionStats represents the current state of SSH client connections.
type SSHConnectionStats struct {
	Connected       bool   `json:"connected"`
	ClientCount     int    `json:"clientCount"`
	ActiveChannels  int    `json:"activeChannels"`
	LastConnectedAt string `json:"lastConnectedAt,omitempty"`
}

// ConnectionStats returns the current SSH connection statistics.
func (s *Server) ConnectionStats() SSHConnectionStats {
	s.mu.Lock()
	defer s.mu.Unlock()

	stats := SSHConnectionStats{
		Connected:      s.connCount > 0,
		ClientCount:    s.connCount,
		ActiveChannels: s.activeChannels,
	}
	if !s.lastConnected.IsZero() {
		stats.LastConnectedAt = s.lastConnected.Format(time.RFC3339)
	}
	return stats
}

// handleConn handles a single SSH connection.
func (s *Server) handleConn(conn net.Conn, config *gossh.ServerConfig) {
	defer func() { _ = conn.Close() }()

	sshConn, chans, reqs, err := gossh.NewServerConn(conn, config)
	if err != nil {
		slog.Debug("ssh: handshake failed", slog.String("err", err.Error()))
		return
	}
	defer func() { _ = sshConn.Close() }()

	slog.Info(
		"ssh: client connected",
		slog.String("remote", sshConn.RemoteAddr().String()),
		slog.String("user", sshConn.User()),
	)

	s.mu.Lock()
	s.connCount++
	s.lastConnected = time.Now()
	s.mu.Unlock()

	// Track this connection's reverse forwards so Close() can release them.
	rc := newReverseConn(sshConn)
	s.reverseMu.Lock()
	s.reverseConns[rc] = struct{}{}
	s.reverseMu.Unlock()

	defer func() {
		s.mu.Lock()
		s.connCount--
		s.mu.Unlock()

		// The connection is gone: every reverse listener it bound must be
		// closed, or the server-side ports stay bound with nobody behind them.
		s.releaseReversePorts(rc.closeAll())
		s.reverseMu.Lock()
		delete(s.reverseConns, rc)
		s.reverseMu.Unlock()

		slog.Info("ssh: client disconnected", slog.String("remote", sshConn.RemoteAddr().String()))
	}()

	// Global requests carry reverse-forward setup (tcpip-forward /
	// cancel-tcpip-forward). They must be serviced on their own goroutine:
	// servicing them inline would block the channel loop below, and the reply
	// the client waits on would never be sent.
	go s.handleGlobalRequests(reqs, rc)

	// Handle channels
	for newChannel := range chans {
		if newChannel.ChannelType() != "direct-tcpip" {
			slog.Debug("ssh: rejecting unknown channel type", slog.String("type", newChannel.ChannelType()))
			_ = newChannel.Reject(gossh.UnknownChannelType, fmt.Sprintf("unknown channel type: %s", newChannel.ChannelType()))
			continue
		}

		go s.handleDirectTCPIP(newChannel)
	}
}

// handleGlobalRequests services SSH global requests for one connection.
//
// This replaces the old blanket DiscardRequests: reverse port forwarding is
// negotiated through the tcpip-forward global request, so dropping the channel
// silently made `ssh -R` (and JSch's setPortForwardingR) hang forever.
func (s *Server) handleGlobalRequests(reqs <-chan *gossh.Request, rc *reverseConn) {
	for req := range reqs {
		switch req.Type {
		case "tcpip-forward":
			s.handleTCPIPForward(req, rc)
		case "cancel-tcpip-forward":
			s.handleCancelTCPIPForward(req, rc)
		default:
			// Keep-alives and anything else we do not implement. Reply false
			// when the client asked, so it does not wait on a reply that will
			// never come.
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

// handleTCPIPForward binds a loopback port on the server and hands every
// incoming connection back to the client over a forwarded-tcpip channel.
//
// The client's requested bind address is deliberately ignored: the listener is
// always bound to 127.0.0.1 (equivalent to OpenSSH's default GatewayPorts no),
// so a client can never expose its service to the server's network.
func (s *Server) handleTCPIPForward(req *gossh.Request, rc *reverseConn) {
	var p tcpipForwardRequest
	if err := gossh.Unmarshal(req.Payload, &p); err != nil {
		slog.Debug("ssh: failed to parse tcpip-forward payload", slog.String("err", err.Error()))
		_ = req.Reply(false, nil)
		return
	}
	// RFC 4254 encodes the port as uint32; anything above 65535 is not a port
	// this server can bind, so reject rather than truncate.
	if p.Rport > 65535 {
		_ = req.Reply(false, nil)
		return
	}
	requested := int(p.Rport)

	bindPort, ok := s.resolveReverseBindPort(requested)
	if !ok {
		_ = req.Reply(false, nil)
		return
	}

	//nolint:noctx // SSH listener is owned by the connection, not a request
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(bindPort)))
	if err != nil {
		slog.Debug("ssh: reverse bind failed", slog.Int("port", bindPort), slog.String("err", err.Error()))
		_ = req.Reply(false, nil)
		return
	}

	rc.add(bindPort, ln)
	if s.portReg != nil {
		s.portReg.SetReverseBound(bindPort, true)
	}

	// RFC 4254 section 7.1: the reply carries the allocated port only when the
	// client asked for 0. When it asked for a specific port it already knows.
	if requested == 0 {
		_ = req.Reply(true, gossh.Marshal(struct{ Port uint32 }{uint32(bindPort)})) //nolint:gosec // bounded to 65535
	} else {
		_ = req.Reply(true, nil)
	}

	slog.Info("ssh: reverse forward established", slog.Int("port", bindPort))

	go s.acceptReverse(rc, ln, bindPort)
}

// resolveReverseBindPort decides which server-side port to bind for a reverse
// forward, returning ok=false when the request must be rejected.
//
// A non-zero request is validated against the reserved and allowed sets before
// anything is bound, so a rejection never leaves a half-established forward.
// Port 0 means "pick one for me" (RFC 4254): an ephemeral listener is probed for
// a free port and immediately closed, then the chosen port is validated too.
func (s *Server) resolveReverseBindPort(requested int) (int, bool) {
	if requested != 0 {
		if !s.reverseBindAllowed(requested) {
			slog.Debug("ssh: reverse forward rejected", slog.Int("port", requested))
			return 0, false
		}
		return requested, true
	}

	//nolint:noctx // ephemeral probe listener, immediately closed
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, false
	}
	tcpAddr, addrOK := probe.Addr().(*net.TCPAddr)
	_ = probe.Close()
	if !addrOK {
		return 0, false
	}
	if !s.reverseBindAllowed(tcpAddr.Port) {
		return 0, false
	}
	return tcpAddr.Port, true
}

// reverseBindAllowed reports whether a reverse forward may bind this port: it
// must not be reserved for ClawBench itself and must be inside the configured
// allowed range.
func (s *Server) reverseBindAllowed(port int) bool {
	if s.isReservedPort(port) {
		return false
	}
	return s.portReg != nil && s.portReg.IsPortAllowed(port)
}

// handleCancelTCPIPForward releases a previously bound reverse port.
func (s *Server) handleCancelTCPIPForward(req *gossh.Request, rc *reverseConn) {
	var p tcpipForwardRequest
	if err := gossh.Unmarshal(req.Payload, &p); err != nil {
		_ = req.Reply(false, nil)
		return
	}
	if rl := rc.remove(int(p.Rport)); rl != nil {
		_ = rl.ln.Close()
		if s.portReg != nil {
			s.portReg.SetReverseBound(rl.port, false)
		}
		slog.Info("ssh: reverse forward cancelled", slog.Int("port", rl.port))
	}
	_ = req.Reply(true, nil)
}

// isReservedPort reports whether a port must never be bound by a reverse
// forward: ClawBench's own HTTP port, the SSH port itself, or any port the
// registry was told to protect.
func (s *Server) isReservedPort(port int) bool {
	if port <= 0 {
		return true
	}
	if port == s.mainPort || port == s.Port() {
		return true
	}
	return s.portReg != nil && s.portReg.IsPortReserved(port)
}

// acceptReverse hands every connection on a reverse-bound port back to the
// client that requested it. Returns when the listener is closed.
func (s *Server) acceptReverse(rc *reverseConn, ln net.Listener, port int) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go s.dialAndRelayReverse(rc, conn, port)
	}
}

// dialAndRelayReverse opens a forwarded-tcpip channel back to the client and
// relays the accepted connection through it. The client dials the real target
// on its own machine.
func (s *Server) dialAndRelayReverse(rc *reverseConn, conn net.Conn, port int) {
	defer func() { _ = conn.Close() }()

	originHost, originPortStr, err := net.SplitHostPort(conn.RemoteAddr().String())
	if err != nil {
		return
	}
	originPort, _ := strconv.Atoi(originPortStr)

	// Addr/Port echo what the client requested so it can match the channel to
	// its forward entry. The originator is informational (RFC 4254 section 7.2).
	// port came from a uint32 in the request (bounded to 65535 on the way in)
	// and originPort from a TCP address, so both fit uint32 by construction.
	payload := gossh.Marshal(&forwardedTCPPayload{
		Addr:       "127.0.0.1",
		Port:       uint32(port), //nolint:gosec // bounded to 65535 above
		OriginAddr: originHost,
		OriginPort: uint32(originPort), //nolint:gosec // TCP port, <= 65535
	})

	channel, requests, err := rc.conn.OpenChannel("forwarded-tcpip", payload)
	if err != nil {
		slog.Debug("ssh: reverse channel open failed", slog.Int("port", port), slog.String("err", err.Error()))
		return
	}
	defer func() { _ = channel.Close() }()
	go gossh.DiscardRequests(requests)

	s.mu.Lock()
	s.activeChannels++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.activeChannels--
		s.mu.Unlock()
	}()

	slog.Debug("ssh: relaying reverse connection", slog.Int("port", port), slog.String("origin", conn.RemoteAddr().String()))

	relayBidir(channel, conn)
}

// relayBidir copies bytes in both directions until either side closes, then
// half-closes the peer so the other direction can drain.
func relayBidir(channel gossh.Channel, backend net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		_, _ = io.Copy(channel, backend)
		// Signal the SSH channel that we're done writing
		if ch, ok := channel.(interface{ CloseWrite() error }); ok {
			_ = ch.CloseWrite()
		}
	}()

	go func() {
		defer wg.Done()
		_, _ = io.Copy(backend, channel)
		if tcpConn, ok := backend.(*net.TCPConn); ok {
			_ = tcpConn.CloseWrite()
		}
	}()

	wg.Wait()
}

// handleDirectTCPIP handles a direct-tcpip channel request (SSH -L port forwarding).
func (s *Server) handleDirectTCPIP(newChannel gossh.NewChannel) {
	// Parse the channel data per RFC 4254 Section 7.2
	type directTCPIPData struct {
		HostToConnect     string
		PortToConnect     uint32
		OriginatorAddress string
		OriginatorPort    uint32
	}

	var d directTCPIPData
	if err := gossh.Unmarshal(newChannel.ExtraData(), &d); err != nil {
		slog.Debug("ssh: failed to parse direct-tcpip data", slog.String("err", err.Error()))
		_ = newChannel.Reject(gossh.Prohibited, "failed to parse channel data")
		return
	}

	targetPort := int(d.PortToConnect)

	// Resolve the target host — normalize "localhost"/empty, resolve DNS hostnames
	targetHost := d.HostToConnect
	if targetHost == "" || targetHost == "localhost" {
		targetHost = "127.0.0.1"
	}

	// Validate the target port — only check allowed range.
	// SSH tunnels operate at the transport layer and don't need URL-rewriting
	// metadata, so IsPortRegistered (which tracks protocol info for the HTTP
	// reverse-proxy) is irrelevant here.
	if s.portReg == nil || !s.portReg.IsPortAllowed(targetPort) {
		slog.Debug("ssh: port not allowed", slog.Int("port", targetPort))
		_ = newChannel.Reject(gossh.Prohibited, fmt.Sprintf("port %d is not allowed", targetPort))
		return
	}

	// Accept the channel
	channel, requests, err := newChannel.Accept()
	if err != nil {
		slog.Debug("ssh: could not accept channel", slog.String("err", err.Error()))
		return
	}
	defer func() { _ = channel.Close() }()

	s.mu.Lock()
	s.activeChannels++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.activeChannels--
		s.mu.Unlock()
	}()

	// Discard channel-specific requests
	go gossh.DiscardRequests(requests)

	// Connect to the target host:port
	targetAddr := net.JoinHostPort(targetHost, strconv.Itoa(targetPort))
	//nolint:noctx // SSH tunnel dials target in goroutine per connection
	backend, err := net.Dial("tcp", targetAddr)
	if err != nil {
		slog.Debug("ssh: backend unreachable", slog.String("target", targetAddr), slog.String("err", err.Error()))
		return
	}
	defer func() { _ = backend.Close() }()

	// Record the connection against the mapping it belongs to: this is what
	// keeps an auto-created mapping alive while it is being used, and starts
	// its idle clock when the last connection closes (see ReapIdleAutoPorts).
	endConn := s.portReg.BeginForwardConnection(targetHost, targetPort)
	defer endConn()

	slog.Debug(
		"ssh: forwarding connection",
		slog.String("target", targetAddr),
		slog.String("originator", net.JoinHostPort(d.OriginatorAddress, strconv.FormatUint(uint64(d.OriginatorPort), 10))),
	)

	// Bidirectional relay
	relayBidir(channel, backend)
}

// loadOrGenerateHostKey loads the host key from file or generates a new one.
func (s *Server) loadOrGenerateHostKey() (gossh.Signer, error) {
	if s.cfg.HostKey != "" {
		return s.loadHostKey(s.cfg.HostKey)
	}
	return s.generateHostKey()
}

// loadHostKey loads an existing host key from a file, or generates and saves one if it doesn't exist.
func (s *Server) loadHostKey(path string) (gossh.Signer, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		// Security: check that the host key file has restrictive permissions (ISS-021).
		// Private key files must not be readable by other users.
		if info, statErr := os.Stat(path); statErr == nil {
			perm := info.Mode().Perm()
			if perm&0o077 != 0 {
				slog.Warn(
					"ssh: host key file has overly permissive permissions, fixing",
					slog.String("path", path),
					slog.String("mode", fmt.Sprintf("%04o", perm)),
				)
				if chmodErr := os.Chmod(path, 0o600); chmodErr != nil {
					slog.Warn("ssh: could not fix host key file permissions", slog.String("err", chmodErr.Error()))
				}
			}
		}

		signer, parseErr := gossh.ParsePrivateKey(data)
		if parseErr != nil {
			return nil, fmt.Errorf("failed to parse host key from %s: %w", path, parseErr)
		}
		slog.Info("ssh: loaded host key from file", slog.String("path", path))
		return signer, nil
	}

	// File doesn't exist, generate and save
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to read host key file %s: %w", path, err)
	}

	return s.generateAndSaveHostKey(path)
}

// generateAndSaveHostKey generates a new ECDSA host key and saves it to the specified path.
func (s *Server) generateAndSaveHostKey(path string) (gossh.Signer, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("failed to generate ECDSA key: %w", err)
	}

	keyBytes, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal ECDSA key: %w", err)
	}

	pemData := pem.EncodeToMemory(&pem.Block{
		Type:  "EC PRIVATE KEY",
		Bytes: keyBytes,
	})

	if writeErr := os.WriteFile(path, pemData, 0o600); writeErr != nil {
		// Can't save, fall back to ephemeral key
		slog.Warn("ssh: could not save host key, using ephemeral key", slog.String("path", path), slog.String("err", writeErr.Error()))
		return s.generateHostKey()
	}

	signer, err := gossh.NewSignerFromKey(key)
	if err != nil {
		return nil, fmt.Errorf("failed to create signer from generated key: %w", err)
	}

	slog.Info("ssh: generated and saved new host key", slog.String("path", path))
	return signer, nil
}

// generateHostKey generates an ephemeral ECDSA host key (not persisted).
func (s *Server) generateHostKey() (gossh.Signer, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("failed to generate ECDSA key: %w", err)
	}

	signer, err := gossh.NewSignerFromKey(key)
	if err != nil {
		return nil, fmt.Errorf("failed to create signer from generated key: %w", err)
	}

	slog.Info("ssh: using ephemeral host key (will change on restart)")
	return signer, nil
}
