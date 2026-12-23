package handler

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"clawbench/internal/model"
	"clawbench/internal/portregistry"
	"clawbench/internal/tunnel"
)

// tunnelControlWriteTimeout bounds a single control-line write. The client is
// expected to consume control lines promptly (they are rare and tiny); a client
// that stalls long enough to blow this has gone away, and holding the bind's
// accept loop open for it would let one dead peer back up every reverse port.
const tunnelControlWriteTimeout = 10 * time.Second

// tunnelClaimTimeout bounds how long an accepted reverse connection waits to be
// claimed before it is closed. A var so tests can shorten it; it is captured
// into controlSession at construction (see newControlSession) rather than read
// here, because park() runs on an accept-loop goroutine that outlives the
// request — the same class of reader as the Race-1 globals.
var tunnelClaimTimeout = tunnel.DefaultClaimTimeout

// tunnelBindReservedHook, when non-nil, runs in handleBind after ListenReverse
// has reserved the port and before startAcceptLoop arms the registry's Active
// flag. It is a test seam (nil in production, and the nil check is the only
// cost): it lets a test deterministically park a bind inside the exact window
// between the reservation and the Active flip, which is where a concurrent
// Close used to be able to strand Active=true forever. See
// TestControlSession_CloseDuringBindLeavesNoActiveFlag.
var tunnelBindReservedHook func()

// Reverse-tunnel registries. They are process-wide because a reverse bind
// outlives the request that created it and a claim arrives on a different HTTP
// request than its control stream, so no single handler invocation can own the
// state. They are package variables (not tunnel package globals) so tests can
// swap in isolated instances instead of mutating state shared across cases.
var (
	// tunnelBinds is the reverse-bind table: which ports are listening for
	// which authenticated connection, and the listeners themselves.
	tunnelBinds = tunnel.NewBindRegistry()
	// tunnelClaims parks accepted reverse connections until the owning client
	// redeems their single-use token.
	tunnelClaims = tunnel.NewClaimRegistry()
)

// controlSession owns the state one POST /api/tunnel/control connection
// created: the write side of its control stream and the identity its claims are
// scoped to. The listeners and parked connections live in the process-wide
// registries (see tunnelBinds / tunnelClaims) because they must be reachable
// from the claim request.
type controlSession struct {
	binding tunnel.Binding

	// binds/claims/proxy are captured at construction rather than read from
	// the package globals at teardown time. Close can run on the
	// context-cancellation goroutine (registered via context.AfterFunc in
	// TunnelControl), which is NOT part of the HTTP server's goroutine set and
	// so can still be executing after the request's handler has returned.
	// Reading the reassignable globals there races with anything that swaps
	// them (tests do, for isolation); the captured references are immutable for
	// the life of the session, so the teardown cannot race. In production the
	// registries never change while a session is alive, so behavior is
	// identical.
	binds  *tunnel.BindRegistry
	claims *tunnel.ClaimRegistry
	proxy  *portregistry.Registry

	// claimTimeout is tunnelClaimTimeout captured at construction, for the same
	// reason as binds/claims/proxy: park() reads it on the accept-loop
	// goroutine, which outlives the request and can still be running after a
	// test has restored the global (Cleanup). Reading the global there is a
	// data race; the captured value is immutable for the session's life. In
	// production the global is set once at init, so behavior is identical.
	claimTimeout time.Duration

	// w is the response writer; rc is its controller, used to flush after each
	// line (net/http and the h2 framer both buffer) and to bound each write.
	w  io.Writer
	rc *http.ResponseController

	// writeMu serializes control-line writes: the reader goroutine answers
	// `ping` while an accept goroutine pushes `incoming`, and interleaved
	// writes would corrupt the NDJSON stream.
	writeMu sync.Mutex

	// wgMu guards the wg.Add in handleBind against the wg.Wait in Close.
	// handleBind runs on the handler goroutine while Close may run on the
	// context-cancellation goroutine, so without this the two can race — which
	// sync.WaitGroup documents as misuse ("Add called concurrently with Wait")
	// and the race detector flags on wg.sema. closing makes the Add a no-op once
	// teardown has begun, so no accept loop is started after Wait may have
	// already returned.
	wgMu    sync.Mutex
	closing bool

	// wg tracks the per-listener accept loops so cleanup can wait for them to
	// stop touching shared state.
	wg sync.WaitGroup

	// closeOnce makes Close idempotent: the normal exit path, the deferred
	// cleanup and the context watcher may all race to tear down.
	closeOnce sync.Once
}

// newControlSession builds a session around an established control stream. It
// captures the process-wide registries and the live proxy service so teardown
// (which may run on a context-cancellation goroutine, see controlSession) never
// reads the reassignable package globals.
func newControlSession(binding tunnel.Binding, w io.Writer, rc *http.ResponseController) *controlSession {
	return &controlSession{
		binding:      binding,
		binds:        tunnelBinds,
		claims:       tunnelClaims,
		proxy:        portregistry.ProxyService,
		claimTimeout: tunnelClaimTimeout,
		w:            w,
		rc:           rc,
	}
}

// write sends one control message, serialized against other writers and bounded
// by tunnelControlWriteTimeout so a stalled client cannot block a goroutine
// forever. The deadline is cleared afterwards: the stream is long-lived and
// must not carry a deadline into its next write.
//
// Flushing is mandatory, not an optimization: without it a `bound` or
// `incoming` line sits in net/http's (or the h2 framer's) buffer while the
// client waits for it, which is a deadlock, not a delay.
func (s *controlSession) write(msg tunnel.ControlMessage) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if s.rc != nil {
		_ = s.rc.SetWriteDeadline(time.Now().Add(tunnelControlWriteTimeout))
		defer func() { _ = s.rc.SetWriteDeadline(time.Time{}) }()
	}

	if _, err := s.w.Write(tunnel.EncodeControl(msg)); err != nil {
		return err
	}
	if s.rc != nil {
		return s.rc.Flush()
	}
	return nil
}

// handleBind validates and establishes a reverse listener for port.
func (s *controlSession) handleBind(port int) {
	ln, actual, err := tunnel.ListenReverse(tunnelGuard(), s.binds, tunnel.BindRequest{
		Port:    port,
		Binding: s.binding,
	})
	if err != nil {
		code := bindErrCode(err)
		slog.Debug("tunnel: reverse bind rejected",
			slog.Int("port", port), slog.Int("code", code), slog.String("err", err.Error()))
		if werr := s.write(tunnel.ControlMessage{
			Type: tunnel.MsgBindErr, Port: port, Code: code, Msg: err.Error(),
		}); werr != nil {
			slog.Debug("tunnel: failed to report bind_err", slog.String("err", werr.Error()))
		}
		return
	}

	if tunnelBindReservedHook != nil {
		tunnelBindReservedHook()
	}

	// Starting the accept loop (and, with it, arming the registry's Active flag)
	// must be serialized against Close: otherwise this wg.Add can race Close's
	// wg.Wait (sync.WaitGroup misuse, flagged on wg.sema), and an Add after
	// Wait has returned would leave a listener the teardown already closed but
	// whose reservation Close never saw. See startAcceptLoop for why the Active
	// flip lives there rather than here.
	if !s.startAcceptLoop(ln, actual) {
		// Teardown began between the bind and here. Release the reservation so
		// the port does not leak, and start no loop Wait would miss. No Active
		// flag was set (startAcceptLoop observed closing), so there is nothing
		// to clear here even though Release reports false.
		s.releaseReverseBind(actual)
		return
	}

	slog.Info("tunnel: reverse bind established", slog.Int("port", actual))
	if err := s.write(tunnel.ControlMessage{Type: tunnel.MsgBound, Port: actual}); err != nil {
		slog.Debug("tunnel: failed to report bound", slog.String("err", err.Error()))
		// The client never learned the port, so the bind is unusable. Release
		// it rather than leaving a listener nobody will ever unbind.
		s.releaseReverseBind(actual)
		return
	}
}

// startAcceptLoop registers an accept loop for ln under wgMu and starts it. It
// returns false when Close has already begun, in which case the caller must
// release the bind rather than start a loop Close's wg.Wait would miss.
//
// The registry's Active flag is armed HERE, under wgMu, not by the caller
// before this call. That ordering is what keeps Active from being stranded:
//
//   - Close's release scan and its `closing = true` flip are one critical
//     section under the same mutex. So this call either runs BEFORE that
//     section (its reservation, made earlier on this goroutine, is visible to
//     the scan, which then clears the flag) or AFTER it (closing is observed
//     and no flag is set, because this call returns before reaching the flip).
//   - If the flag were armed outside wgMu — as it was until this fix — a Close
//     landing between the reservation and the arm could scan, release the
//     reservation and clear Active, and only THEN let this goroutine run
//     SetReverseBound(port, true). The reservation is gone, so the later
//     releaseReverseBind's binds.Release returns false and returns early,
//     leaving Active stuck true for a port nothing is listening on. Reverse
//     mappings are never dial-probed (see checkAllPorts in service/proxy.go),
//     so Active is the UI's only signal and the panel would show a live port
//     forever.
//
// Arming the flag before startAcceptLoop returns also preserves the ordering
// the registry lifecycle relies on: `bound` is written by the caller only after
// this returns true, so Active is always true by the time the client sees the
// acknowledgement (TestTunnelControl_RegistryActiveLifecycle).
func (s *controlSession) startAcceptLoop(ln net.Listener, port int) bool {
	s.wgMu.Lock()
	defer s.wgMu.Unlock()
	if s.closing {
		return false
	}
	// Drive the registry's Active flag, exactly as the SSH server does after a
	// successful tcpip-forward (internal/ssh/server.go:538). Unknown ports are
	// ignored by SetReverseBound, so a manual bind for an unregistered port
	// still works.
	if s.proxy != nil {
		s.proxy.SetReverseBound(port, true)
	}
	s.wg.Add(1)
	go s.acceptLoop(ln, port)
	return true
}

// handleUnbind releases a previously bound port.
func (s *controlSession) handleUnbind(port int) {
	if !s.releaseReverseBind(port) {
		// Unknown or already-released port: still answer so the client's
		// bookkeeping completes rather than retrying forever.
		slog.Debug("tunnel: unbind for unknown port", slog.Int("port", port))
	}
	if err := s.write(tunnel.ControlMessage{Type: tunnel.MsgUnbound, Port: port}); err != nil {
		slog.Debug("tunnel: failed to report unbound", slog.String("err", err.Error()))
	}
}

// acceptLoop parks every accepted connection and offers it to the client. It
// returns when the listener is closed (unbind, session end, or error).
func (s *controlSession) acceptLoop(ln net.Listener, port int) {
	defer s.wg.Done()

	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		s.park(conn, port)
	}
}

// park hands one accepted connection to the client: it is held (not relayed)
// until the client redeems the token via POST /api/tunnel/stream?claim=...
func (s *controlSession) park(conn net.Conn, port int) {
	token, err := s.claims.Park(s.binding, port, conn, s.claimTimeout)
	if err != nil {
		slog.Warn("tunnel: failed to mint claim token", slog.String("err", err.Error()))
		_ = conn.Close()
		return
	}

	// Deliberately no deadline is set on conn: it is about to be relayed, and
	// any deadline would fire mid-transfer and kill a healthy connection. The
	// parked connection's own lifetime is bounded by the claim timeout instead.
	if err := s.write(tunnel.ControlMessage{Type: tunnel.MsgIncoming, Port: port, Token: token}); err != nil {
		slog.Debug("tunnel: failed to send incoming", slog.String("err", err.Error()))
		s.claims.Discard(token)
		return
	}
	slog.Debug("tunnel: connection parked awaiting claim", slog.Int("port", port))
}

// Close releases every listener, parked connection and reservation owned by
// this session and clears the registry Active flags. Safe to call repeatedly.
func (s *controlSession) Close() {
	s.closeOnce.Do(func() {
		// The release scan and the closing flip must be one critical section.
		//
		// ListenReverse reserves a port OUTSIDE wgMu (bind.go:197-202), while
		// the wg.Add that makes the reservation reachable by Wait happens under
		// wgMu in startAcceptLoop. If the scan ran before taking wgMu, a bind
		// whose reservation landed after the scan but whose Add landed before
		// the flip would be counted by wg.Wait but invisible to the scan —
		// nothing would ever close that listener, so Wait would hang forever.
		// Holding wgMu across scan+flip closes the window: every Add either
		// happens-before the scan (its reservation, made earlier on the same
		// goroutine, is then seen by the scan) or after the flip (startAcceptLoop
		// observes closing and starts no loop, and the caller releases the
		// reservation itself).
		//
		// wg.Wait is deliberately called AFTER unlocking: an accept loop needs
		// wgMu to be free to run to completion, so waiting under it would
		// deadlock.
		s.wgMu.Lock()
		for _, port := range s.binds.ReleaseBinding(s.binding) {
			if s.proxy != nil {
				s.proxy.SetReverseBound(port, false)
			}
		}
		s.claims.ReleaseBinding(s.binding)
		s.closing = true
		s.wgMu.Unlock()

		s.wg.Wait()
		slog.Info("tunnel: control session closed")
	})
}

// releaseReverseBind closes a port's listener, discards its parked connections
// and clears its Active flag. It reports whether this binding owned the port.
func (s *controlSession) releaseReverseBind(port int) bool {
	if !s.binds.Release(s.binding, port) {
		return false
	}
	s.claims.ReleasePort(s.binding, port)
	if s.proxy != nil {
		s.proxy.SetReverseBound(port, false)
	}
	slog.Info("tunnel: reverse bind released", slog.Int("port", port))
	return true
}

// bindErrCode maps a bind failure onto the bind_err.code documented in design
// doc §4.6.
func bindErrCode(err error) int {
	switch {
	case errors.Is(err, tunnel.ErrBindNotAllowed):
		return tunnel.BindErrNotAllowed
	case errors.Is(err, tunnel.ErrBindReservedOrTaken):
		return tunnel.BindErrReservedOrTaken
	case errors.Is(err, tunnel.ErrBindListenFailed):
		return tunnel.BindErrListenFailed
	default:
		return tunnel.BindErrInternal
	}
}

// tunnelBinding derives the identity a claim token is scoped to.
//
// ConnID is the underlying TCP connection, which for HTTP/2 is the whole h2
// session: every stream on it shares the RemoteAddr, and the claim stream must
// ride the same connection as its control stream (design doc §4.5). AuthID is
// the session cookie, so even a connection-identifier collision (two clients
// behind one NAT) cannot let one client redeem another's token. It is empty
// when authentication is disabled, which is why ConnID is also required.
func tunnelBinding(r *http.Request) tunnel.Binding {
	authID := ""
	if c, err := r.Cookie(model.ScopedCookieName(model.SessionCookie)); err == nil && c != nil {
		authID = c.Value
	}
	return tunnel.Binding{AuthID: authID, ConnID: r.RemoteAddr}
}

// tunnelGuard builds the SSH-equivalent port guard from the live registry.
//
// MainPort comes from model.ServerPort (set once at startup, before listeners
// bind) and SSHPort mirrors the SSH server's own default of mainPort+1. The
// registry's reserved set is consulted as well, matching
// internal/ssh/server.go:616-624 branch for branch.
func tunnelGuard() tunnel.PortGuard {
	g := tunnel.PortGuard{
		MainPort: model.ServerPort,
		SSHPort:  model.ServerPort + 1,
	}
	if portregistry.ProxyService != nil {
		g.IsAllowed = portregistry.ProxyService.IsPortAllowed
		g.IsReserved = portregistry.ProxyService.IsPortReserved
	}
	return g
}

// TunnelControl handles POST /api/tunnel/control — the -R (reverse) control
// plane of the HTTP/2 stream tunnel.
//
// HTTP/2 cannot open a stream from the server side (RFC 9113 §8.4: a pushed
// stream is half-closed(local) on the client and therefore unwritable), so a
// reverse forward cannot be dialed by the server. Instead the client keeps this
// long-lived duplex stream open and sends NDJSON commands on it; when a
// connection arrives on a bound port the server parks it and sends `incoming`
// with a single-use token, which the client redeems by opening a
// POST /api/tunnel/stream?claim=<token> data stream.
//
// Request body = client -> server control lines; response body = server ->
// client control lines. Both directions stream for the life of the tunnel.
//
// Auth runs in middleware.Auth before this handler (registered via `register`).
//
// HTTP/2 is REQUIRED: this handler answers 426 (Upgrade Required) on HTTP/1.1.
// The claim stream is scoped to Binding.ConnID = r.RemoteAddr, which only
// identifies the peer correctly when many streams share one h2 session. On h1
// the control stream owns its TCP connection outright, so the claim request
// cannot share its RemoteAddr and would be rejected as a foreign claim (403) —
// a misleading error. See the ProtoMajor guard below for the full reasoning.
//
// Error mapping (documented in internal/api/openapi.yaml):
//   - 401 handled by middleware.Auth
//   - 426 the request is not HTTP/2 (see above)
//   - 503 no port registry configured (no forwarding enabled at all)
//
// Per-command failures (reserved port, duplicate bind, listen failure) are NOT
// HTTP errors: the stream stays open and the client gets a bind_err line, so
// one bad command does not tear down the whole tunnel.
func TunnelControl(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}

	// Nil guard, mirroring internal/handler/ssh_info.go:117. Without a
	// registry there is no whitelist and no way to flag a port Active, so every
	// bind must be refused rather than silently allowed.
	if portregistry.ProxyService == nil {
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "PortForwardUnavailable")
		return
	}

	// Transport guard: with transport "ssh" the server carries forwards over
	// the SSH listener only, so this endpoint must refuse rather than bind
	// ports the operator turned off.
	if !h2TransportEnabled() {
		writeLocalizedErrorf(w, r, http.StatusServiceUnavailable, "TunnelTransportDisabled")
		return
	}

	// `-R` needs HTTP/2, and refusing h1 here makes that failure clear and
	// early. The reason is tunnelBinding: a claim is scoped to
	// Binding.ConnID = r.RemoteAddr, which on h2 is the whole multiplexed
	// session (the claim stream rides the same connection as its control
	// stream). On h1 the control stream is a long-lived duplex request that
	// OWNS its TCP connection, so the client's claim request necessarily opens
	// a second connection with a different RemoteAddr and can never match —
	// the client would get a bare 403 at claim time, which reads as "denied"
	// rather than "unsupported". Rejecting up front turns that into an
	// explicit, diagnosable error. Both bundled native clients (Electron and
	// Android) use h2 for this transport; SSH remains the h1-capable path.
	if r.ProtoMajor < 2 {
		slog.Debug("tunnel: control stream refused on HTTP/1.1", slog.String("proto", r.Proto))
		writeLocalizedErrorf(w, r, http.StatusUpgradeRequired, "TunnelReverseRequiresHTTP2")
		return
	}

	rc := http.NewResponseController(w)
	// Only h2 reaches this point (h1 is refused above), where this is a
	// documented no-op (net/http/h2_bundle.go:6856). Kept as a guard so the
	// handler stays correct if the protocol check above is ever relaxed: on h1
	// net/http would otherwise consume the unread request body before the
	// handler may write (net/http/server.go:1392).
	if err := rc.EnableFullDuplex(); err != nil {
		slog.Debug("tunnel: EnableFullDuplex unsupported on control stream", slog.String("err", err.Error()))
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	// Flush the 200 immediately: the client waits for response headers before
	// it starts writing commands.
	if err := rc.Flush(); err != nil {
		return
	}

	session := newControlSession(tunnelBinding(r), w, rc)

	// If the client disappears, unblock the reader and release everything. The
	// AfterFunc stop must be called on normal exit to avoid leaking the
	// registration.
	stop := context.AfterFunc(r.Context(), func() { session.Close() })
	defer stop()
	defer session.Close()

	slog.Info("tunnel: control stream opened")
	readControlLoop(session, r)
	slog.Info("tunnel: control stream ended")
}

// readControlLoop consumes NDJSON control lines until EOF or an unrecoverable
// error. Malformed lines are skipped rather than fatal: a single bad byte must
// not drop every reverse port the client has established.
func readControlLoop(s *controlSession, r *http.Request) {
	scanner := bufio.NewScanner(r.Body)
	scanner.Buffer(make([]byte, 0, 4096), 64*1024)

	for scanner.Scan() {
		msg, err := tunnel.DecodeControl(scanner.Bytes())
		if err != nil {
			slog.Debug("tunnel: dropping malformed control line", slog.String("err", err.Error()))
			continue
		}
		if !dispatchControl(s, msg) {
			return
		}
	}
	if err := scanner.Err(); err != nil {
		slog.Debug("tunnel: control stream read error", slog.String("err", err.Error()))
	}
}

// dispatchControl handles one control message, returning false when the loop
// must end.
func dispatchControl(s *controlSession, msg tunnel.ControlMessage) bool {
	switch msg.Type {
	case tunnel.MsgBind:
		s.handleBind(msg.Port)
	case tunnel.MsgUnbind:
		s.handleUnbind(msg.Port)
	case tunnel.MsgPing:
		if err := s.write(tunnel.ControlMessage{Type: tunnel.MsgPong}); err != nil {
			return false
		}
	case tunnel.MsgBound, tunnel.MsgBindErr, tunnel.MsgIncoming, tunnel.MsgUnbound, tunnel.MsgPong:
		// Server -> client types arriving from the client are protocol
		// violations; ignore them rather than trusting their payload.
		slog.Debug("tunnel: ignoring server-to-client message from client", slog.String("type", msg.Type))
	default:
		// DecodeControl rejects unknown types, so this is unreachable.
	}
	return true
}

// claimStream hands a parked reverse connection to the claiming data stream.
//
// It is the `claim` branch of TunnelStream. The token is single-use and scoped
// to the connection that minted it (see tunnel.Binding), so this call is the
// only way to reach a parked socket and it works exactly once.
func claimStream(w http.ResponseWriter, r *http.Request, token string) {
	pc, err := tunnelClaims.ClaimConn(token, tunnelBinding(r))
	if err != nil {
		slog.Debug("tunnel: claim rejected")
		writeLocalizedErrorf(w, r, http.StatusForbidden, "AccessDenied")
		return
	}
	defer func() { _ = pc.Conn.Close() }()

	rc := http.NewResponseController(w)
	if err := rc.EnableFullDuplex(); err != nil {
		slog.Debug("tunnel: EnableFullDuplex unsupported on claim stream", slog.String("err", err.Error()))
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return
	}

	// Release the parked connection when the client goes away so the relay
	// unblocks instead of leaking a socket per abandoned stream.
	stop := context.AfterFunc(r.Context(), func() { _ = pc.Conn.Close() })
	defer stop()

	slog.Debug("tunnel: claim stream relaying", slog.Int("port", pc.Port))
	tunnel.RelayDuplex(pc.Conn, r.Body, w, rc.Flush)
}
