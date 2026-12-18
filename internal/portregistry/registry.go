//nolint:noctx,goconst,rowserrcheck // db global and platform exec.Command calls, context not applicable; protocol/role strings are domain constants; legacy store.ReadDB().Query pattern
package portregistry

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"clawbench/internal/platform"
	"clawbench/internal/store"

	"clawbench/internal/model"
	"clawbench/internal/proxy"
)

// portActivity tracks live usage of a mapping so idle AUTO mappings can be
// reclaimed. Conns counts open forwarded connections right now; lastUsed is the
// last moment one opened or closed. An auto mapping is idle only when BOTH
// halves say so (no open connection AND nothing happened for the idle window) —
// a dev server page holding one long WebSocket stays in use forever, and a
// connection that just closed still buys the full window.
type portActivity struct {
	conns    int
	lastUsed time.Time
}

// autoIdleTimeout is how long an auto-created mapping must sit idle (no open
// connection and no new one) before it is reclaimed. Manual mappings are never
// reclaimed.
const autoIdleTimeout = 30 * time.Minute

// ProxyRegistry manages forwarded ports: registration, health checks, and auto-detection.
type Registry struct {
	mu            sync.RWMutex
	ports         map[int]*model.ForwardedPort // key = localPort (auto-assigned, unique)
	activity      map[int]*portActivity        // key = localPort; usage for idle reclamation
	proxies       map[int]*proxy.ReverseProxy  // key = localPort, active HTTP reverse proxies for non-localhost targets
	allowedPorts  string                       // Port ranges, e.g. "1024-65535" or "3000,5173,8080"
	selfPort      int                          // ClawBench's own port, excluded from detection
	reservedPorts map[int]bool                 // Ports reverse mappings must never bind (main port, SSH port)
	cancel        context.CancelFunc
	// idleTimeout is the auto-mapping idle window. A field (not the constant
	// directly) so tests can shrink it instead of waiting 30 minutes.
	idleTimeout time.Duration
	// onPortsReclaimed, when set, is told which local ports were just reclaimed
	// so connected clients can drop their local listeners and refresh. Wired in
	// main.go to a WS broadcast; nil in tests and in registries built directly.
	onPortsReclaimed func(localPorts []int)
}

// allocateLocalPort finds an available local port for forwarding.
// Prefers the requested port; if taken, scans upward until a free one is found.
// Privileged ports (< 1024) are never returned directly — they are mapped to
// high ports (1024+) since Android/non-root cannot bind privileged ports.
func (r *Registry) allocateLocalPort(preferred int) int {
	return r.scanPort(preferred, r.portTaken)
}

// allocateServerPort finds an available SERVER-side port for a reverse (ssh -R)
// mapping. Unlike allocateLocalPort it also probes the OS, because the SSH
// server will bind this port on the server itself: a port that is free in the
// registry but already bound by an unrelated process must not be handed out.
//
// The probe is bind-then-close, so it narrows but cannot eliminate the window
// between allocation and the SSH server's own bind. If that bind still fails
// the request is rejected — see handleTCPIPForward.
//
// Callers must hold r.mu (it is only used from the registration path).
func (r *Registry) allocateServerPort(preferred int) int {
	return r.scanPort(preferred, func(p int) bool {
		return r.portTaken(p) || r.reservedPorts[p] || !portBindable(p)
	})
}

// scanPort walks from preferred (or 1024 for privileged input) to 65535 and
// returns the first port the taken predicate reports as free.
func (r *Registry) scanPort(preferred int, taken func(int) bool) int {
	start := preferred
	if preferred < 1024 {
		// Privileged ports must be remapped to non-privileged range
		start = 1024
	}
	for p := start; p <= 65535; p++ {
		if !taken(p) {
			return p
		}
	}
	return start // Should never happen in practice
}

// portTaken reports whether a port is already claimed in the registry.
func (r *Registry) portTaken(port int) bool {
	_, taken := r.ports[port]
	return taken
}

// portBindable probes whether a loopback port can be bound right now. Used only
// for reverse mappings, where the server (not the client) does the listening.
func portBindable(port int) bool {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// hostDisplayName returns a human-readable host name for error messages.
func hostDisplayName(host string) string {
	if host == "" {
		return "localhost"
	}
	return host
}

// ProxyService is the global singleton, initialized from main.go.
var ProxyService *Registry

// NewProxyRegistry creates a new port registry and starts background health checks.
// It also restores any previously persisted ports from the database.
// The caller (main.go) always creates this; see shouldCreateProxyRegistry.
func NewProxyRegistry(selfPort int) *Registry {
	ctx, cancel := context.WithCancel(context.Background())
	allowedPorts := "1024-65535" // default: non-privileged ports only (ISS-186 — was empty=allow-all)
	r := &Registry{
		ports:         make(map[int]*model.ForwardedPort),
		activity:      make(map[int]*portActivity),
		proxies:       make(map[int]*proxy.ReverseProxy),
		allowedPorts:  allowedPorts,
		selfPort:      selfPort,
		reservedPorts: make(map[int]bool),
		idleTimeout:   autoIdleTimeout,
		cancel:        cancel,
	}

	// Restore persisted ports from database
	r.loadPortsFromDB()

	slog.Info(
		"proxy service initialized",
		slog.String("allowed_ports", r.allowedPorts),
		slog.Int("self_port", selfPort),
		slog.Int("restored_ports", len(r.ports)),
	)

	// Start background health checker
	go r.healthCheckLoop(ctx)

	return r
}

// SetAllowedPorts overrides the allowed port range and removes any already-loaded
// ports that fall outside the new range.
//
// The port that must be inside the range is direction-dependent: a forward
// mapping exposes the target (Port) on the server, while a reverse mapping
// exposes the port the server binds (LocalPort). Checking Port for a reverse
// entry would test the client-side port, which the server never exposes.
func (r *Registry) SetAllowedPorts(allowedPorts string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.allowedPorts = allowedPorts

	// Remove ports that are no longer allowed
	for lp, p := range r.ports {
		if !isPortInRange(exposedPort(p), r.allowedPorts) {
			slog.Info("proxy port removed (outside allowed range)", slog.Int("local_port", lp), slog.Int("port", p.Port))
			r.stopReverseProxy(lp)
			delete(r.ports, lp)
			delete(r.activity, lp)
			r.deletePortFromDB(lp)
		}
	}
}

// exposedPort returns the port a mapping exposes on the server: the target port
// for a forward mapping, the server-side bound port for a reverse one. This is
// the port the allowed-range whitelist must be applied to.
func exposedPort(p *model.ForwardedPort) int {
	if p.IsReverse() {
		return p.LocalPort
	}
	return p.Port
}

// SetReservedPorts records ports that reverse mappings must never bind on the
// server (ClawBench's own HTTP port and the SSH tunnel port). Without this a
// client could forward its local service onto the port ClawBench itself serves
// on, or onto the SSH port, either of which breaks the platform.
func (r *Registry) SetReservedPorts(ports ...int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range ports {
		if p > 0 {
			r.reservedPorts[p] = true
		}
	}
}

// IsPortReserved reports whether a port is reserved for ClawBench's own use.
func (r *Registry) IsPortReserved(port int) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.reservedPorts[port]
}

// Stop shuts down the proxy registry and all health check goroutines.
func (r *Registry) Stop() {
	// Stop all reverse proxies
	r.mu.Lock()
	for lp, rp := range r.proxies {
		rp.Close()
		delete(r.proxies, lp)
	}
	r.mu.Unlock()

	if r.cancel != nil {
		r.cancel()
	}
	slog.Info("proxy service stopped")
}

// RegisterPort adds a port to the forwarding registry and returns the allocated
// listening port (the client-side port for a forward mapping, the server-side
// bound port for a reverse one).
//
// port is the target port. If the same (direction, port, host) is already
// registered, the existing listening port is returned; if only the listening
// port is taken, a nearby free one is auto-assigned.
//
// The mapping is registered as MANUAL: this is the call every user-initiated
// path uses (the panel's add button, its quick-add, an edit). Callers creating
// a mapping on the user's behalf must use RegisterPortWithSource with
// model.PortSourceAuto so it can be reclaimed once idle.
func (r *Registry) RegisterPort(port int, host string, name string, protocol string, direction string) (int, error) {
	return r.RegisterPortWithSource(port, host, name, protocol, direction, model.PortSourceManual)
}

// RegisterPortWithSource is RegisterPort with an explicit origin.
//
// Source only ever moves UP the ladder: a manual registration takes over an
// existing auto entry (the user now wants the mapping for good, so it stops
// being reclaimable), while an automatic one never downgrades a mapping the
// user created. Re-registering an auto mapping refreshes its idle clock — it
// was just asked for again.
func (r *Registry) RegisterPortWithSource(port int, host string, name string, protocol string, direction string, source string) (int, error) {
	if port <= 0 || port > 65535 {
		return 0, fmt.Errorf("invalid port number: %d", port)
	}
	if !r.IsPortAllowed(port) {
		return 0, fmt.Errorf("port %d is not in the allowed range", port)
	}
	if protocol != "https" {
		protocol = "http"
	}
	direction = model.NormalizeDirection(direction)
	source = model.NormalizePortSource(source)

	r.mu.Lock()
	defer r.mu.Unlock()

	// Idempotent: if (direction, port, host) already exists, returns existing localPort.
	// Does NOT update name, protocol, or other fields of the existing entry.
	for _, p := range r.ports {
		if p.Port == port && p.Host == host && p.Direction == direction {
			slog.Debug("proxy port already registered, returning existing", slog.Int("local_port", p.LocalPort), slog.Int("port", port), slog.String("host", host), slog.String("direction", direction))
			if source == model.PortSourceManual && p.IsAuto() {
				p.Source = model.PortSourceManual
				// Write the WHOLE row, not just the column: an UPDATE would
				// silently match 0 rows if the original insert was skipped
				// (registered while the DB was not ready yet), and the mapping
				// would come back as auto after a restart — reclaimable even
				// though the user just took it over.
				r.savePortToDBWithEnabled(p.LocalPort, p.Port, p.Host, p.Name, p.Protocol, p.Direction, p.Enabled, p.Source)
				slog.Info("auto port mapping taken over as manual", slog.Int("local_port", p.LocalPort))
			}
			r.touchLocked(p.LocalPort)
			return p.LocalPort, nil
		}
	}

	// Auto-allocate the listening port. Forward mappings listen on the client
	// (prefer the target port); reverse mappings listen on the server, so they
	// additionally probe the OS and skip ClawBench's own ports.
	listenPort := r.allocateLocalPort(port)
	if direction == model.DirectionReverse {
		listenPort = r.allocateServerPort(port)
	}

	r.ports[listenPort] = &model.ForwardedPort{
		Port:      port,
		LocalPort: listenPort,
		Host:      host,
		Name:      name,
		Protocol:  protocol,
		Direction: direction,
		Source:    source,
		// A reverse mapping is only live once the client's SSH session binds
		// the server-side port, so it starts inactive and is driven by
		// SetReverseBound. Forward mappings are probed from the server.
		Active:  direction == model.DirectionForward && checkPortActive(port, host),
		Enabled: true,
	}
	r.activity[listenPort] = &portActivity{lastUsed: time.Now()}

	// For non-localhost targets, start an HTTP reverse proxy to rewrite the Host header.
	// SSH tunnel is TCP-level and cannot modify HTTP headers; the reverse proxy
	// ensures the backend receives the correct Host header (targetHost:targetPort).
	// Reverse mappings never need this: the target lives on the client, so no
	// HTTP traffic reaches the server for this port.
	if direction == model.DirectionForward && IsNonLocalhostTarget(host) {
		if err := r.startReverseProxy(listenPort, port, host, protocol); err != nil {
			// Log but don't fail — the port is still registered for SSH tunneling
			slog.Warn(
				"failed to start reverse proxy for non-localhost target",
				slog.Int("local_port", listenPort),
				slog.Int("target_port", port),
				slog.String("host", host),
				slog.String("err", err.Error()),
			)
		}
	}

	// Persist to database
	r.savePortToDB(listenPort, port, host, name, protocol, direction, source)

	slog.Info(
		"proxy port registered",
		slog.Int("local_port", listenPort),
		slog.Int("target_port", port),
		slog.String("host", host),
		slog.String("name", name),
		slog.String("protocol", protocol),
		slog.String("direction", direction),
		slog.String("source", source),
	)

	return listenPort, nil
}

// UpdatePort modifies an existing forwarded port's host, name, and protocol.
// localPort is the immutable key; the target (port, host) must remain unique
// among other entries of the same direction.
func (r *Registry) UpdatePort(localPort int, port int, host string, name string, protocol string, direction string) error {
	if port <= 0 || port > 65535 {
		return fmt.Errorf("invalid port number: %d", port)
	}
	if !r.IsPortAllowed(port) {
		return fmt.Errorf("port %d is not in the allowed range", port)
	}
	if protocol != "https" {
		protocol = "http"
	}
	direction = model.NormalizeDirection(direction)

	r.mu.Lock()
	defer r.mu.Unlock()

	existing, ok := r.ports[localPort]
	if !ok {
		return fmt.Errorf("local port %d is not registered", localPort)
	}
	if dup := r.findDuplicate(localPort, port, host, direction); dup != 0 {
		return fmt.Errorf("port %d → %s is already registered (local %d)", port, hostDisplayName(host), dup)
	}

	newLocalPort := r.updatedListenPort(localPort, port, existing, direction)
	needProxyRestart := direction == model.DirectionForward && r.needsProxyRestart(existing, host, port, protocol)

	if needProxyRestart {
		r.stopReverseProxy(localPort)
	}

	// If localPort changed, move the entry in the map
	if newLocalPort != localPort {
		delete(r.ports, localPort)
		r.deletePortFromDB(localPort)
	}

	r.ports[newLocalPort] = &model.ForwardedPort{
		Port:      port,
		LocalPort: newLocalPort,
		Host:      host,
		Name:      name,
		Protocol:  protocol,
		Direction: direction,
		// Editing a mapping in the panel is the user taking it over: an auto
		// entry stops being reclaimable once they have changed it.
		Source:  model.PortSourceManual,
		Active:  direction == model.DirectionForward && checkPortActive(port, host),
		Enabled: true,
	}
	r.moveActivityLocked(localPort, newLocalPort)

	if needProxyRestart && IsNonLocalhostTarget(host) {
		r.startReverseProxyAfterUpdate(newLocalPort, port, host, protocol)
	}

	r.savePortToDB(newLocalPort, port, host, name, protocol, direction, model.PortSourceManual)

	slog.Info(
		"proxy port updated",
		slog.Int("local_port", newLocalPort),
		slog.Int("target_port", port),
		slog.String("host", host),
		slog.String("name", name),
		slog.String("protocol", protocol),
		slog.String("direction", direction),
	)

	return nil
}

// Sentinel errors for RebindPort, mapped to distinct HTTP statuses by the
// handler. A caller that gets ErrRebindTargetTaken can retry with another port;
// ErrRebindPortNotFound means the mapping vanished (deleted concurrently).
var (
	ErrRebindPortNotFound = errors.New("rebind: source local port is not registered")
	ErrRebindTargetTaken  = errors.New("rebind: target local port is already registered")
)

// RebindPort moves an existing forward mapping to a different LOCAL listen port,
// keeping the target (port/host/name/protocol/direction) untouched.
//
// This exists because the CLIENT owns the forward's listener: when the requested
// local port is already occupied on the client's machine, the client binds the
// next free one and must tell the server, or the registry key (used by DELETE /
// PUT / enable) and the UI URL would point at a port nothing listens on.
//
// The reverse proxy for a non-localhost target listens on the server's loopback
// at `localPort`, so it is torn down and restarted on the new port — same
// best-effort policy as startReverseProxyAfterUpdate: a failure is logged, not
// returned, because the mapping still tunnels with a stale Host header rather
// than breaking outright.
func (r *Registry) RebindPort(localPort, newLocalPort int) error {
	if newLocalPort < 1024 || newLocalPort > 65535 {
		return fmt.Errorf("invalid new local port %d", newLocalPort)
	}
	if localPort == newLocalPort {
		return nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	entry, ok := r.ports[localPort]
	if !ok {
		return ErrRebindPortNotFound
	}
	if _, taken := r.ports[newLocalPort]; taken {
		return ErrRebindTargetTaken
	}

	// A reverse mapping's localPort is the SERVER-side bind port chosen by
	// allocateServerPort (which probes the server OS). The client never rebinds
	// it, so a rebind request for one is a caller bug rather than a conflict.
	if entry.IsReverse() {
		return fmt.Errorf("cannot rebind a reverse mapping")
	}

	// Move the entry. The struct is shared by pointer, so update the field too —
	// ListPorts() copies *p, and callers key off LocalPort.
	moved := *entry
	moved.LocalPort = newLocalPort
	delete(r.ports, localPort)
	r.ports[newLocalPort] = &moved
	r.moveActivityLocked(localPort, newLocalPort)

	// The server-side Host-rewriting proxy is bound to the OLD port; move it.
	if IsNonLocalhostTarget(entry.Host) {
		r.stopReverseProxy(localPort)
		if err := r.startReverseProxy(newLocalPort, entry.Port, entry.Host, entry.Protocol); err != nil {
			slog.Warn(
				"failed to move reverse proxy after rebind",
				slog.Int("old_local_port", localPort),
				slog.Int("new_local_port", newLocalPort),
				slog.String("err", err.Error()),
			)
		}
	}

	// Persist under the new key.
	r.deletePortFromDB(localPort)
	r.savePortToDBWithEnabled(newLocalPort, entry.Port, entry.Host, entry.Name, entry.Protocol, entry.Direction, entry.Enabled, entry.Source)

	slog.Info(
		"proxy port rebound",
		slog.Int("old_local_port", localPort),
		slog.Int("new_local_port", newLocalPort),
		slog.Int("target_port", entry.Port),
	)
	return nil
}

// findDuplicate returns the local port of an entry that already maps the same
// (direction, target port, host), skipping exclude. Returns 0 when none.
func (r *Registry) findDuplicate(exclude, port int, host, direction string) int {
	for lp, p := range r.ports {
		if lp == exclude {
			continue
		}
		if p.Port == port && p.Host == host && p.Direction == direction {
			return lp
		}
	}
	return 0
}

// updatedListenPort decides the listening port after an update.
//
// A forward mapping listens on the client, so a changed target port may move it
// (reallocateLocalPort). A reverse mapping's listening port is the SERVER-side
// bind port, which must NOT move when the client-side target changes — moving it
// would silently rebind a different server port while the UI showed the same
// entry.
func (r *Registry) updatedListenPort(localPort, port int, existing *model.ForwardedPort, direction string) int {
	if direction == model.DirectionForward {
		return r.reallocateLocalPort(localPort, port, existing.Port)
	}
	return localPort
}

// startReverseProxyAfterUpdate restarts the Host-rewriting proxy for a forward
// mapping whose target changed. Failures are logged, not returned: the mapping
// still works over the tunnel, just with the wrong Host header.
func (r *Registry) startReverseProxyAfterUpdate(localPort, port int, host, protocol string) {
	if err := r.startReverseProxy(localPort, port, host, protocol); err != nil {
		slog.Warn(
			"failed to restart reverse proxy after UpdatePort",
			slog.Int("local_port", localPort),
			slog.Int("target_port", port),
			slog.String("host", host),
			slog.String("err", err.Error()),
		)
	}
}

// reallocateLocalPort determines the new local port if the target port changed.
// If the old local port matched the old target port and the new target port is available,
// reassign to the new target port; otherwise keep the current local port.
func (r *Registry) reallocateLocalPort(localPort, newTargetPort, oldTargetPort int) int {
	if newTargetPort == oldTargetPort {
		return localPort
	}
	if localPort == oldTargetPort {
		if _, taken := r.ports[newTargetPort]; !taken {
			return newTargetPort
		}
	}
	return localPort
}

// needsProxyRestart returns true if the reverse proxy must be restarted after a port update.
// This happens when host/port/protocol changed for a non-localhost target,
// or when the target switches between localhost and non-localhost.
func (r *Registry) needsProxyRestart(existing *model.ForwardedPort, host string, port int, protocol string) bool {
	hostChanged := host != existing.Host
	portChanged := port != existing.Port
	protocolChanged := protocol != existing.Protocol
	wasNonLocalhost := IsNonLocalhostTarget(existing.Host)
	isNonLocalhost := IsNonLocalhostTarget(host)
	return (hostChanged || portChanged || protocolChanged) && (wasNonLocalhost || isNonLocalhost)
}

// UnregisterPort removes a port from the forwarding registry by local port.
func (r *Registry) UnregisterPort(localPort int) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.ports[localPort]; !exists {
		return fmt.Errorf("local port %d is not registered", localPort)
	}

	delete(r.ports, localPort)
	delete(r.activity, localPort)

	// Stop any reverse proxy running for this port
	r.stopReverseProxy(localPort)

	// Remove from database
	r.deletePortFromDB(localPort)

	slog.Info("proxy port unregistered", slog.Int("local_port", localPort))
	return nil
}

// SetPortEnabled enables or disables an existing forwarded port.
// Disabling stops forwarding: it halts any active reverse proxy (non-localhost
// targets) and marks the port inactive. Enabling restores forwarding. The
// change is persisted to the database and reflected in ListPorts via Enabled.
func (r *Registry) SetPortEnabled(localPort int, enabled bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	p, ok := r.ports[localPort]
	if !ok {
		return fmt.Errorf("local port %d is not registered", localPort)
	}
	if p.Enabled == enabled {
		return nil
	}

	p.Enabled = enabled
	if enabled {
		// Restore reverse proxy for non-localhost targets (forward mappings only)
		if !p.IsReverse() && IsNonLocalhostTarget(p.Host) {
			if err := r.startReverseProxy(localPort, p.Port, p.Host, p.Protocol); err != nil {
				slog.Warn(
					"failed to start reverse proxy after enabling port",
					slog.Int("local_port", localPort),
					slog.String("err", err.Error()),
				)
			}
		}
	} else {
		// Disabled — halt forwarding and mark inactive.
		// For a reverse mapping this only clears the UI state: the server-side
		// listener is owned by the SSH session and is torn down when the client
		// cancels the forward (or disconnects).
		r.stopReverseProxy(localPort)
		p.Active = false
	}

	r.savePortEnabledToDB(localPort, enabled)

	slog.Info(
		"proxy port enabled state updated",
		slog.Int("local_port", localPort),
		slog.Bool("enabled", enabled),
	)
	return nil
}

// SetReverseBound records whether the server-side port of a reverse mapping is
// currently bound by a client's SSH session. Called by the SSH server when a
// tcpip-forward is accepted or released. Unknown ports are ignored: the client
// may run a manual `ssh -R` for a port that was never registered here.
func (r *Registry) SetReverseBound(serverPort int, bound bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	p, ok := r.ports[serverPort]
	if !ok || !p.IsReverse() {
		return
	}
	if p.Active == bound {
		return
	}
	p.Active = bound
	slog.Info("reverse port bound state updated", slog.Int("server_port", serverPort), slog.Bool("bound", bound))
}

// ListPorts returns all registered ports with current health status.
func (r *Registry) ListPorts() []model.ForwardedPort {
	r.mu.RLock()
	defer r.mu.RUnlock()

	result := make([]model.ForwardedPort, 0, len(r.ports))
	for _, p := range r.ports {
		result = append(result, *p)
	}

	// Sort by local port number for stable output
	sort.Slice(result, func(i, j int) bool {
		return result[i].LocalPort < result[j].LocalPort
	})

	return result
}

// IsPortAllowed checks whether a port falls within the configured allowed range.
// RLock ensures concurrent reads of cfg.AllowedPorts are synchronized with SetAllowedPorts writes (ISS-185).
func (r *Registry) IsPortAllowed(port int) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return isPortInRange(port, r.allowedPorts)
}

// HasReverseProxy returns whether a reverse proxy is active for the given local port.
func (r *Registry) HasReverseProxy(localPort int) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.proxies[localPort]
	return ok
}

// DetectedPort represents an auto-detected listening port with its protocol and process.
type DetectedPort struct {
	Port        int    `json:"port"`
	Protocol    string `json:"protocol"`    // "http", "https", or "other" (non-HTTP like SSH)
	ProcessName string `json:"processName"` // Name of the process listening on this port
	ProcessArgs string `json:"processArgs"` // Partial command-line arguments
}

// detectedPortInfo is an internal type for platform-specific scan results.
type detectedPortInfo struct {
	Port        int
	ProcessName string
	ProcessArgs string
}

// TLS probe tuning. The probe target is always loopback, where a real handshake
// completes in well under a millisecond, so these are generous by orders of
// magnitude. They must stay short because ports that accept TCP but never speak
// TLS (a very common shape — dev-server worker pools and ephemeral listeners)
// burn the full handshake timeout each. A busy host can expose 100+ listening
// ports, so a long per-port timeout multiplies straight into the request
// latency the UI waits on.
const (
	// detectProbeConcurrency is the number of ports probed in parallel.
	detectProbeConcurrency = 32
	// detectDialTimeout bounds establishing the TCP connection.
	detectDialTimeout = 500 * time.Millisecond
	// detectHandshakeTimeout bounds the TLS handshake that follows.
	detectHandshakeTimeout = 500 * time.Millisecond
)

// tlsProbe reports whether a loopback port speaks TLS. Injected so tests can
// observe and control probing without touching the network.
type tlsProbe func(port int) bool

// detectSem bounds the TOTAL number of concurrent TLS probes across every
// in-flight scan, not just within one request — N simultaneous
// /api/proxy/detect calls would otherwise each fan out to the per-call worker
// count. Mirrors thumbDecodeSem in internal/handler/file_thumb.go.
var detectSem = make(chan struct{}, detectProbeConcurrency)

// classifyPorts determines the protocol of every detected port, probing in
// parallel with a bounded worker pool.
//
// Each goroutine writes only its own result[i], so no mutex is needed. Input
// order is preserved because the index is the loop index, not completion order.
func classifyPorts(infos []detectedPortInfo, probe tlsProbe) []DetectedPort {
	result := make([]DetectedPort, len(infos))
	var wg sync.WaitGroup

	for i, p := range infos {
		wg.Add(1)
		go func(i int, p detectedPortInfo) {
			defer wg.Done()
			detectSem <- struct{}{}
			defer func() { <-detectSem }()
			result[i] = DetectedPort{
				Port:        p.Port,
				Protocol:    classifyPort(p.Port, p.ProcessName, probe),
				ProcessName: p.ProcessName,
				ProcessArgs: p.ProcessArgs,
			}
		}(i, p)
	}

	wg.Wait()
	return result
}

// DetectListeningPorts returns a list of TCP ports currently in LISTEN state
// on the server, filtered to exclude system ports and ClawBench's own port.
// Each port is probed to determine if it speaks TLS (https).
func (r *Registry) DetectListeningPorts() []DetectedPort {
	var portInfos []detectedPortInfo

	switch runtime.GOOS {
	case "linux":
		portInfos = parseProcNetTCP()
	case "darwin":
		portInfos = parseLsof()
	case "windows":
		portInfos = parseNetstat()
	default:
		slog.Warn("port auto-detection not supported on this OS", slog.String("os", runtime.GOOS))
		return nil
	}

	// Filter: exclude our own port (allow all other ports including privileged ones)
	filtered := make([]detectedPortInfo, 0, len(portInfos))
	for _, p := range portInfos {
		if p.Port > 0 && p.Port != r.selfPort {
			filtered = append(filtered, p)
		}
	}

	sort.Slice(filtered, func(i, j int) bool {
		return filtered[i].Port < filtered[j].Port
	})

	// Classify each port (parallel: the TLS probe dominates the scan latency)
	return classifyPorts(filtered, detectTLS)
}

// classifyPort determines the protocol of a listening port.
// Known non-HTTP ports (SSH, MySQL, Redis, etc.) are marked as "other"
// since they cannot be forwarded through an HTTP proxy/browser.
// probe is only consulted for ports that survive the known-service checks.
func classifyPort(port int, processName string, probe tlsProbe) string { //nolint:gocyclo // multi-condition port classification
	// Well-known non-HTTP ports
	switch port {
	case 22, 2222: // SSH
		return "other"
	case 25, 465, 587: // SMTP
		return "other"
	case 3306: // MySQL
		return "other"
	case 5432: // PostgreSQL
		return "other"
	case 6379: // Redis
		return "other"
	case 27017: // MongoDB
		return "other"
	case 21: // FTP
		return "other"
	}

	// Check process name for known non-HTTP services
	name := strings.ToLower(processName)
	if strings.Contains(name, "ssh") || strings.Contains(name, "sshd") {
		return "other"
	}
	if strings.Contains(name, "mysql") || strings.Contains(name, "mysqld") {
		return "other"
	}
	if strings.Contains(name, "postgres") {
		return "other"
	}
	if strings.Contains(name, "redis") {
		return "other"
	}
	if strings.Contains(name, "mongod") {
		return "other"
	}

	// Probe for TLS
	if probe(port) {
		return "https"
	}
	return "http"
}

// detectTLS attempts a TLS handshake to determine if a port speaks HTTPS.
// The target is always loopback, so the timeouts stay short — see the tuning
// constants above for why that matters.
func detectTLS(port int) bool {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	conn, err := net.DialTimeout("tcp", addr, detectDialTimeout)
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()

	tlsConn := tls.Client(conn, &tls.Config{InsecureSkipVerify: true})
	_ = conn.SetDeadline(time.Now().Add(detectHandshakeTimeout))
	err = tlsConn.Handshake()
	return err == nil
}

// touchLocked stamps an entry's last-used time. Caller must hold r.mu.
func (r *Registry) touchLocked(localPort int) {
	a := r.activity[localPort]
	if a == nil {
		a = &portActivity{}
		r.activity[localPort] = a
	}
	a.lastUsed = time.Now()
}

// moveActivityLocked carries usage across a re-key (update / rebind), so a
// renumbered mapping does not lose its idle clock. Caller must hold r.mu.
func (r *Registry) moveActivityLocked(from, to int) {
	if from == to {
		return
	}
	if a, ok := r.activity[from]; ok {
		r.activity[to] = a
		delete(r.activity, from)
		return
	}
	r.touchLocked(to)
}

// targetHostKey normalizes a target host so a forwarded connection matches the
// registry entry it belongs to. Loopback has many spellings ("", "localhost",
// "127.0.0.1", "::1", "[::1]", "127.1.2.3") and both tunnel paths dial the
// server's own loopback for an entry whose host is empty, so they must all
// collapse to one key — otherwise a real auto mapping (host "") would never
// match a connection that arrives as 127.0.0.1, its usage would go unrecorded,
// and it would be reclaimed while in use.
//
// The collapse is deliberately generous: two entries that differ only in
// loopback spelling (legal — registration dedupes on the exact host string)
// both get the connection counted. That over-keeps them alive, which is the
// safe direction for a reaper.
func targetHostKey(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimSuffix(h, ".")
	h = strings.Trim(h, "[]")
	if h == "" || h == "localhost" {
		return "127.0.0.1"
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return "127.0.0.1"
	}
	return h
}

// BeginForwardConnection records that a forwarded connection to host:port just
// opened, and returns a func that records its end. It is the only source of
// usage data the idle reaper has, so both tunnel transports call it: the SSH
// direct-tcpip handler and the h2 stream handler.
//
// The returned func is idempotent (defer it right after calling) and safe on a
// registry with no matching entry — a client may forward a port that was never
// registered here (a manual `ssh -L`), which simply has no idle clock to move.
//
// The closure holds the *portActivity it incremented, NOT the local port it was
// keyed by. A re-key (RebindPort / UpdatePort) moves that same struct to a new
// key while the connection is still open; a port-keyed closure would then find
// nothing on close and leave conns > 0 forever, making an auto mapping that was
// rebound mid-connection permanently unreapable.
func (r *Registry) BeginForwardConnection(host string, port int) func() {
	if r == nil {
		return func() {}
	}
	key := targetHostKey(host)
	now := time.Now()

	r.mu.Lock()
	var matched []*portActivity
	for lp, p := range r.ports {
		if p.Port != port || p.IsReverse() || targetHostKey(p.Host) != key {
			continue
		}
		a := r.activity[lp]
		if a == nil {
			a = &portActivity{}
			r.activity[lp] = a
		}
		a.conns++
		a.lastUsed = now
		matched = append(matched, a)
	}
	r.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			for _, a := range matched {
				if a.conns > 0 {
					a.conns--
				}
				a.lastUsed = time.Now()
			}
			r.mu.Unlock()
		})
	}
}

// SetPortsReclaimedHook installs the callback invoked after auto mappings are
// reclaimed, so connected clients can drop their local listeners and refresh.
func (r *Registry) SetPortsReclaimedHook(fn func(localPorts []int)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onPortsReclaimed = fn
}

// SetIdleTimeoutForTest shrinks the auto-mapping idle window (test helper).
func (r *Registry) SetIdleTimeoutForTest(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.idleTimeout = d
}

// ReapIdleAutoPorts removes auto-created mappings that have been idle past the
// idle window, and returns the local ports it removed. Idle means BOTH halves
// agree: no forwarded connection is open right now AND the last one opened or
// closed longer ago than the window.
//
// The clock starts at registration and is refreshed by every registration of
// the same mapping, by every connection opened, and by every connection closed.
// Manual mappings are never touched.
//
// A reverse mapping is skipped: only the panel can create one, and its
// server-side listener is owned by the client's tunnel session, not by us.
//
// Auto mappings are always loopback targets in practice — the two auto paths
// (`browser_navigate` on a server-local URL and the localhost-link click) both
// pass an empty host. A non-loopback auto mapping would not be accounted for on
// Android, which dials the server-side Host-rewriting reverse proxy instead of
// the target host, so its connections would never reach BeginForwardConnection;
// no such mapping can currently be created.
func (r *Registry) ReapIdleAutoPorts(now time.Time) []int {
	r.mu.Lock()
	var reap []int
	for lp, p := range r.ports {
		if !p.IsAuto() || p.IsReverse() {
			continue
		}
		a := r.activity[lp]
		if a != nil && a.conns > 0 {
			continue
		}
		last := time.Time{}
		if a != nil {
			last = a.lastUsed
		}
		if !last.IsZero() && now.Sub(last) < r.idleTimeout {
			continue
		}
		reap = append(reap, lp)
	}
	if len(reap) == 0 {
		r.mu.Unlock()
		return nil
	}

	for _, lp := range reap {
		p := r.ports[lp]
		delete(r.ports, lp)
		delete(r.activity, lp)
		r.stopReverseProxy(lp)
		r.deletePortFromDB(lp)
		slog.Info(
			"idle auto port mapping reclaimed",
			slog.Int("local_port", lp),
			slog.Int("target_port", p.Port),
			slog.String("host", p.Host),
		)
	}
	hook := r.onPortsReclaimed
	r.mu.Unlock()

	if hook != nil {
		hook(reap)
	}
	return reap
}

// healthCheckLoop periodically checks if registered ports are still listening.
func (r *Registry) healthCheckLoop(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	// Run an immediate check
	r.checkAllPorts()

	for {
		select {
		case <-ticker.C:
			r.checkAllPorts()
			r.ReapIdleAutoPorts(time.Now())
		case <-ctx.Done():
			return
		}
	}
}

// checkAllPorts dials each registered port to determine if it's active.
func (r *Registry) checkAllPorts() {
	r.mu.RLock()
	portList := make([]struct {
		localPort int
		port      int
		host      string
		enabled   bool
		reverse   bool
	}, 0, len(r.ports))
	for lp, p := range r.ports {
		portList = append(portList, struct {
			localPort int
			port      int
			host      string
			enabled   bool
			reverse   bool
		}{localPort: lp, port: p.Port, host: p.Host, enabled: p.Enabled, reverse: p.IsReverse()})
	}
	r.mu.RUnlock()

	for _, entry := range portList {
		// Disabled ports are not probed — they stay inactive until re-enabled.
		if !entry.enabled {
			continue
		}
		// Reverse mappings are not dial-probed. The target lives on the client,
		// and the server-side port is bound by the SSH session, so a dial from
		// here would just connect to our own listener and always succeed. Their
		// Active flag is driven by SetReverseBound instead.
		if entry.reverse {
			continue
		}
		active := checkPortActive(entry.port, entry.host)

		r.mu.Lock()
		if p, ok := r.ports[entry.localPort]; ok {
			p.Active = active
		}
		r.mu.Unlock()
	}
}

// portDialFunc attempts a TCP connection to addr within timeout, reporting
// whether it succeeded. Injected so tests do not touch the network.
//
// This exists because checkPortActive is called SYNCHRONOUSLY from RegisterPort
// and UpdatePort, and the proxy tests register non-localhost targets
// (192.168.1.100) to exercise host persistence. Every such call paid the full
// 5s non-localhost budget against an unreachable address — 17 tests × 5s ≈ 95s
// on Linux, and on Windows the OS connect can outlast even the 5s cap, pushing
// the whole package past Go's 600s test timeout (observed on main). Substituting
// a fake dialer keeps the tests hermetic and fast without changing what they
// assert (host/port persistence), since none of them care whether the probe
// actually connected.
type portDialFunc func(addr string, timeout time.Duration) bool

// dialPort is the production implementation of portDialFunc.
func dialPort(addr string, timeout time.Duration) bool {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// portDial is the active dialer. A package var (not a field) because
// checkPortActive is a free function called from several methods.
var portDial portDialFunc = dialPort

// SetPortDialForTest swaps the port probe's dialer and returns a restore func.
// Tests that register non-localhost targets must use this, or they dial a
// real (usually unreachable) address and stall the package.
func SetPortDialForTest(fn portDialFunc) func() {
	prev := portDial
	portDial = fn
	return func() { portDial = prev }
}

// checkPortActive attempts a TCP connection to determine if a port is listening.
// Uses a longer timeout for non-localhost targets (LAN/remote hosts may have higher latency).
func checkPortActive(port int, host string) bool {
	targetHost := host
	if targetHost == "" {
		targetHost = "127.0.0.1"
	}
	timeout := 2 * time.Second
	if targetHost != "127.0.0.1" && targetHost != "localhost" {
		timeout = 5 * time.Second
	}
	addr := net.JoinHostPort(targetHost, strconv.Itoa(port))
	return portDial(addr, timeout)
}

// parseProcNetTCP reads /proc/net/tcp on Linux to find LISTEN sockets
// and resolves the process name for each port.
func parseProcNetTCP() []detectedPortInfo {
	data, err := os.ReadFile("/proc/net/tcp")
	if err != nil {
		slog.Debug("failed to read /proc/net/tcp", slog.String("err", err.Error()))
		return nil
	}

	// Parse /proc/net/tcp to get port -> inode mapping
	portInodes := parseProcNetTCPData(string(data))

	// Build inode -> process name mapping by scanning /proc/PID/fd/
	inodeProcess := resolveInodeToProcess()

	result := make([]detectedPortInfo, 0, len(portInodes))
	for port, inode := range portInodes {
		info := procInfo{}
		if inode > 0 {
			if p, ok := inodeProcess[inode]; ok {
				info = p
			}
		}
		result = append(result, detectedPortInfo{Port: port, ProcessName: info.Name, ProcessArgs: info.Args})
	}

	return result
}

// parseProcNetTCPData parses the content of /proc/net/tcp.
// Returns a mapping of port number to socket inode for LISTEN sockets.
func parseProcNetTCPData(data string) map[int]uint64 {
	portInodes := make(map[int]uint64)
	scanner := bufio.NewScanner(strings.NewReader(data))

	// Skip header line
	if !scanner.Scan() {
		return portInodes
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}

		// local_address:port is in field[1], e.g. "00000000:1F90"
		localAddr := fields[1]
		colonIdx := strings.LastIndex(localAddr, ":")
		if colonIdx < 0 {
			continue
		}
		portHex := localAddr[colonIdx+1:]

		// state is in field[3], "0A" = LISTEN
		state := fields[3]
		if state != "0A" {
			continue
		}

		port, err := strconv.ParseInt(portHex, 16, 32)
		if err != nil {
			continue
		}

		// inode is in field[9]
		var inode uint64
		if len(fields) > 9 {
			inode, _ = strconv.ParseUint(fields[9], 10, 64)
		}

		portInodes[int(port)] = inode
	}

	return portInodes
}

// procInfo holds resolved process information for a PID.
type procInfo struct {
	Name string
	Args string
}

// resolveInodeToProcess scans /proc/PID/fd/ to build a mapping from
// socket inode numbers to process info.
func resolveInodeToProcess() map[uint64]procInfo { //nolint:gocognit,gocyclo // multi-source inode resolution
	inodeMap := make(map[uint64]procInfo)

	entries, err := os.ReadDir("/proc")
	if err != nil {
		return inodeMap
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pidStr := entry.Name()
		// Check if directory name is a number (PID)
		pid, err := strconv.Atoi(pidStr)
		if err != nil || pid <= 0 {
			continue
		}

		// Read process info from /proc/PID/cmdline
		// cmdline uses null bytes as separators; fields: exe_path arg1 arg2 ...
		cmdlinePath := "/proc/" + pidStr + "/cmdline"
		cmdlineData, err := os.ReadFile(cmdlinePath)
		if err != nil {
			continue
		}

		// Split by null bytes
		fields := bytes.Split(cmdlineData, []byte{0})
		if len(fields) == 0 || len(fields[0]) == 0 {
			continue
		}

		// First field is the executable path — extract basename
		procName := filepath.Base(string(fields[0]))

		// Remaining fields are arguments — join with space, truncate to 120 chars
		var argsStr string
		if len(fields) > 1 {
			argParts := make([]string, 0, len(fields)-1)
			for _, f := range fields[1:] {
				if len(f) > 0 {
					argParts = append(argParts, string(f))
				}
			}
			argsStr = strings.Join(argParts, " ")
			// Truncate long args
			if len(argsStr) > 120 {
				argsStr = argsStr[:120] + "…"
			}
		}

		info := procInfo{Name: procName, Args: argsStr}

		// Scan /proc/PID/fd/ for socket inodes
		fdDir := "/proc/" + pidStr + "/fd"
		fdEntries, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}

		for _, fd := range fdEntries {
			link, err := os.Readlink(fdDir + "/" + fd.Name())
			if err != nil {
				continue
			}
			// Links look like: socket:[12345]
			if !strings.HasPrefix(link, "socket:[") {
				continue
			}
			inodeStr := strings.TrimPrefix(link, "socket:[")
			inodeStr = strings.TrimSuffix(inodeStr, "]")
			inode, err := strconv.ParseUint(inodeStr, 10, 64)
			if err != nil {
				continue
			}
			// Only store first process per inode (avoid overwriting with less relevant one)
			if _, exists := inodeMap[inode]; !exists {
				inodeMap[inode] = info
			}
		}
	}

	return inodeMap
}

// parseLsof uses lsof on macOS to find LISTEN sockets and their process names.
func parseLsof() []detectedPortInfo {
	cmd := exec.Command("lsof", "-iTCP", "-sTCP:LISTEN", "-P", "-n")
	platform.HideWindow(cmd)
	output, err := cmd.Output()
	if err != nil {
		slog.Debug("lsof command failed", slog.String("err", err.Error()))
		return nil
	}

	// Map port -> process name (first process wins for dedup)
	portProcess := make(map[int]string)
	scanner := bufio.NewScanner(strings.NewReader(string(output)))
	for scanner.Scan() {
		line := scanner.Text()
		// Lines look like: node  12345 user  23u  IPv4 ...  TCP *:5173 (LISTEN)
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		// COMMAND is field[0]
		procName := fields[0]

		if idx := strings.LastIndex(line, ":"); idx >= 0 {
			rest := line[idx+1:]
			// Extract port number (stop at space or paren)
			var portStr string
			for _, ch := range rest {
				if ch >= '0' && ch <= '9' {
					portStr += string(ch)
				} else {
					break
				}
			}
			if port, err := strconv.Atoi(portStr); err == nil && port > 0 {
				if _, exists := portProcess[port]; !exists {
					portProcess[port] = procName
				}
			}
		}
	}

	result := make([]detectedPortInfo, 0, len(portProcess))
	for port, procName := range portProcess {
		result = append(result, detectedPortInfo{Port: port, ProcessName: procName})
	}

	return result
}

// parseNetstat uses netstat on Windows to find LISTEN sockets and their process names.
func parseNetstat() []detectedPortInfo {
	cmd := exec.Command("netstat", "-ano")
	platform.HideWindow(cmd)
	output, err := cmd.Output()
	if err != nil {
		slog.Debug("netstat command failed", slog.String("err", err.Error()))
		return nil
	}

	// Map port -> PID
	portPID := make(map[int]int)
	scanner := bufio.NewScanner(strings.NewReader(string(output)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.Contains(line, "LISTENING") {
			continue
		}
		// Lines look like:  TCP    0.0.0.0:5173          0.0.0.0:0              LISTENING       12345
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		localAddr := fields[1]
		colonIdx := strings.LastIndex(localAddr, ":")
		if colonIdx < 0 {
			continue
		}
		port, err := strconv.Atoi(localAddr[colonIdx+1:])
		if err != nil || port <= 0 {
			continue
		}
		pid, err := strconv.Atoi(fields[len(fields)-1])
		if err != nil {
			continue
		}
		if _, exists := portPID[port]; !exists {
			portPID[port] = pid
		}
	}

	// Resolve PID -> process name via tasklist
	pidProcess := resolveWindowsPIDs(portPID)

	result := make([]detectedPortInfo, 0, len(portPID))
	for port, pid := range portPID {
		procName := pidProcess[pid]
		result = append(result, detectedPortInfo{Port: port, ProcessName: procName})
	}

	return result
}

// resolveWindowsPIDs uses tasklist to map PIDs to process names.
func resolveWindowsPIDs(portPID map[int]int) map[int]string {
	pidProcess := make(map[int]string)
	if len(portPID) == 0 {
		return pidProcess
	}

	// Collect unique PIDs
	pids := make(map[int]bool)
	for _, pid := range portPID {
		pids[pid] = true
	}

	// Run tasklist to get process names
	cmd := exec.Command("tasklist", "/FO", "CSV", "/NH")
	platform.HideWindow(cmd)
	output, err := cmd.Output()
	if err != nil {
		slog.Debug("tasklist command failed", slog.String("err", err.Error()))
		return pidProcess
	}

	scanner := bufio.NewScanner(strings.NewReader(string(output)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		// CSV format: "name.exe","12345","Console","1","12,345 K"
		// Simple CSV parse
		parts := strings.Split(line, ",")
		if len(parts) < 2 {
			continue
		}
		name := strings.Trim(parts[0], "\"")
		pidStr := strings.Trim(parts[1], "\"")
		pid, err := strconv.Atoi(pidStr)
		if err != nil {
			continue
		}
		if pids[pid] {
			pidProcess[pid] = name
		}
	}

	return pidProcess
}

// isPortInRange checks if a port number falls within the allowed range string.
// Supported formats: "1024-65535", "3000,5173,8080", "1024-5000,8080"
func isPortInRange(port int, rangeStr string) bool {
	if rangeStr == "" {
		return true // empty = allow all
	}

	parts := strings.Split(rangeStr, ",")
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if strings.Contains(part, "-") {
			rangeParts := strings.SplitN(part, "-", 2)
			if len(rangeParts) != 2 {
				continue
			}
			low, err1 := strconv.Atoi(strings.TrimSpace(rangeParts[0]))
			high, err2 := strconv.Atoi(strings.TrimSpace(rangeParts[1]))
			if err1 != nil || err2 != nil {
				continue
			}
			if port >= low && port <= high {
				return true
			}
		} else {
			p, err := strconv.Atoi(part)
			if err != nil {
				continue
			}
			if port == p {
				return true
			}
		}
	}

	return false
}

// loadPortsFromDB restores previously persisted forwarded ports from the database.
// Called once during ProxyRegistry initialization.
func (r *Registry) loadPortsFromDB() {
	if !store.DBReady() {
		return
	}

	rows, err := store.ReadDB().Query("SELECT local_port, port, host, name, protocol, enabled, direction, source FROM forwarded_ports")
	if err != nil {
		slog.Warn("failed to load persisted ports from DB", slog.String("err", err.Error()))
		return
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var localPort, port int
		var host, name, protocol, direction, source string
		enabled := true
		if err := rows.Scan(&localPort, &port, &host, &name, &protocol, &enabled, &direction, &source); err != nil {
			slog.Warn("failed to scan persisted port", slog.String("err", err.Error()))
			continue
		}
		direction = model.NormalizeDirection(direction)
		source = model.NormalizePortSource(source)
		// The allowed-range check applies to the port this mapping exposes on
		// the server: the target for a forward mapping, the bound port for a
		// reverse one.
		if !r.IsPortAllowed(port) {
			slog.Warn("skipping persisted port outside allowed range", slog.Int("port", port))
			continue
		}
		if direction == model.DirectionReverse && !r.IsPortAllowed(localPort) {
			slog.Warn("skipping persisted reverse port outside allowed range", slog.Int("server_port", localPort))
			continue
		}
		if protocol != "https" {
			protocol = "http"
		}
		r.ports[localPort] = &model.ForwardedPort{
			Port:      port,
			LocalPort: localPort,
			Host:      host,
			Name:      name,
			Protocol:  protocol,
			Direction: direction,
			Source:    source,
			Active:    false, // will be updated by health check (forward) or SetReverseBound (reverse)
			Enabled:   enabled,
		}
		// A restored mapping starts with a full idle window, not an empty clock:
		// usage lives in memory only, so a restart would otherwise look like
		// "idle since forever" and the first reaper round would wipe every auto
		// mapping the user was still using. (A zero lastUsed already reads as
		// idle — see ReapIdleAutoPorts — so stamping now is what grants the grace.)
		r.activity[localPort] = &portActivity{lastUsed: time.Now()}
		// For non-localhost targets, start an HTTP reverse proxy to rewrite Host header.
		// Reverse mappings never run one — their target is on the client.
		if enabled && direction == model.DirectionForward && IsNonLocalhostTarget(host) {
			if err := r.startReverseProxy(localPort, port, host, protocol); err != nil {
				slog.Warn(
					"failed to start reverse proxy on DB load",
					slog.Int("local_port", localPort),
					slog.Int("target_port", port),
					slog.String("host", host),
					slog.String("err", err.Error()),
				)
			}
		}
	}

	if len(r.ports) > 0 {
		slog.Info("restored forwarded ports from database", slog.Int("count", len(r.ports)))
	}
}

// savePortToDB persists a single forwarded port to the database.
func (r *Registry) savePortToDB(localPort int, port int, host string, name, protocol, direction, source string) {
	r.savePortToDBWithEnabled(localPort, port, host, name, protocol, direction, true, source)
}

// savePortToDBWithEnabled persists a forwarded port including its enabled state.
func (r *Registry) savePortToDBWithEnabled(localPort int, port int, host string, name, protocol, direction string, enabled bool, source string) {
	if !store.DBReady() {
		return
	}
	_, err := store.WriteExec(
		"INSERT OR REPLACE INTO forwarded_ports (local_port, port, host, name, protocol, direction, enabled, source) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		localPort, port, host, name, protocol, model.NormalizeDirection(direction), enabled, model.NormalizePortSource(source),
	)
	if err != nil {
		slog.Error("failed to persist port to DB", slog.Int("local_port", localPort), slog.String("err", err.Error()))
	}
}

// savePortEnabledToDB updates only the enabled state of a forwarded port.
func (r *Registry) savePortEnabledToDB(localPort int, enabled bool) {
	if !store.DBReady() {
		return
	}
	_, err := store.WriteExec("UPDATE forwarded_ports SET enabled = ? WHERE local_port = ?", enabled, localPort)
	if err != nil {
		slog.Error("failed to persist port enabled state to DB", slog.Int("local_port", localPort), slog.String("err", err.Error()))
	}
}

// deletePortFromDB removes a forwarded port from the database.
func (r *Registry) deletePortFromDB(localPort int) {
	if !store.DBReady() {
		return
	}
	_, err := store.WriteExec("DELETE FROM forwarded_ports WHERE local_port = ?", localPort)
	if err != nil {
		slog.Error("failed to delete port from DB", slog.Int("local_port", localPort), slog.String("err", err.Error()))
	}
}

// IsNonLocalhostTarget returns true if the target host is not localhost/127.0.0.1.
// Non-localhost targets need an HTTP reverse proxy to rewrite the Host header.
func IsNonLocalhostTarget(host string) bool {
	return host != "" && host != "localhost" && host != "127.0.0.1" && host != "::1"
}

// startReverseProxy creates and starts an HTTP reverse proxy for a non-localhost target.
// The proxy listens on 127.0.0.1:{localPort} and forwards to {host}:{port},
// rewriting the Host header to match the target.
func (r *Registry) startReverseProxy(localPort int, targetPort int, host string, protocol string) error {
	targetAddr := net.JoinHostPort(host, strconv.Itoa(targetPort))
	rp, err := proxy.NewReverseProxy("127.0.0.1", localPort, targetAddr, protocol)
	if err != nil {
		return fmt.Errorf("failed to create reverse proxy: %w", err)
	}

	go rp.Serve()
	r.proxies[localPort] = rp

	slog.Info(
		"reverse proxy started for non-localhost target",
		slog.Int("local_port", localPort),
		slog.String("target", targetAddr),
		slog.String("protocol", protocol),
	)

	return nil
}

// stopReverseProxy stops and removes the reverse proxy for the given local port.
func (r *Registry) stopReverseProxy(localPort int) {
	if rp, ok := r.proxies[localPort]; ok {
		rp.Close()
		delete(r.proxies, localPort)
		slog.Info("reverse proxy stopped", slog.Int("local_port", localPort))
	}
}
