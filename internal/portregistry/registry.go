//nolint:noctx,rowserrcheck // db global, context not applicable; legacy store.ReadDB().Query pattern
package portregistry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"clawbench/internal/store"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/localports"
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

// localhostName is the loopback host name users put in a target; the server
// dials it as bridgeBindHost (the literal loopback address) so DNS or an
// IPv6-only resolve can never pick a different interface.
const localhostName = "localhost"

// ProxyRegistry manages forwarded ports: registration, health checks, and auto-detection.
type Registry struct {
	mu            sync.RWMutex
	ports         map[int]*model.ForwardedPort // key = localPort (auto-assigned, unique)
	activity      map[int]*portActivity        // key = localPort; usage for idle reclamation
	proxies       map[int]*proxy.ReverseProxy  // key = localPort, active HTTP reverse proxies for non-localhost targets
	allowedPorts  string                       // Port ranges, e.g. "1024-65535" or "3000,5173,8080"
	selfPort      int                          // ClawBench's own port, excluded from detection
	reservedPorts map[int]bool                 // Ports reverse mappings must never bind (main port, SSH port)
	bridge        *bridgeManager               // server-bound listeners of bridge mappings (own lock — see bridge.go)
	cancel        context.CancelFunc
	// idleTimeout is the auto-mapping idle window. A field (not the constant
	// directly) so tests can shrink it instead of waiting 30 minutes.
	idleTimeout time.Duration
	// onPortsReclaimed, when set, is told which local ports were just reclaimed
	// so connected clients can drop their local listeners and refresh. Wired in
	// main.go to a WS broadcast; nil in tests and in registries built directly.
	onPortsReclaimed func(localPorts []int)
	// removeAttachHook unregisters the device-attach callback this registry
	// installed in NewProxyRegistry; Stop calls it so a torn-down registry
	// stops receiving attach events (and tests creating many registries do not
	// leak hooks that keep dispatching commands to their fake bridges).
	removeAttachHook func()
	// services caches what each mapping's target was probed to speak
	// ("http" / "https" / "ssh"), keyed by the probed address. Display-only
	// metadata (and the http/https choice of the Host-rewriting reverse
	// proxy); has its own lock so a probe (network I/O) never runs under r.mu.
	svcMu    sync.Mutex
	services map[string]string
}

// serviceDetector probes one address and reports what it speaks ("" = unknown).
// Injected so tests never touch the network.
type serviceDetector func(ctx context.Context, addr string) string

var detectServiceFn serviceDetector = DetectService

// SetServiceDetectorForTest swaps the service detector and returns a restore func.
func SetServiceDetectorForTest(fn serviceDetector) func() {
	prev := detectServiceFn
	detectServiceFn = fn
	return func() { detectServiceFn = prev }
}

// probeAddr is the address the server itself can dial to reach this mapping's
// target: a forward mapping's target lives on the server's side, while a
// reverse mapping's target lives on the peer — the server reaches it through
// its own loopback listener for that mapping.
func probeAddr(p *model.ForwardedPort) string {
	host := p.Host
	if host == "" {
		host = bridgeBindHost
	}
	if p.IsReverse() {
		host = bridgeBindHost
		return net.JoinHostPort(host, strconv.Itoa(p.LocalPort))
	}
	return net.JoinHostPort(host, strconv.Itoa(p.Port))
}

// detectOnDemand returns the cached service type for addr, probing it when it
// has not been probed yet (or force is set). Never called with r.mu held.
func (r *Registry) detectOnDemand(ctx context.Context, addr string, force bool) string {
	if !force {
		r.svcMu.Lock()
		got, ok := r.services[addr]
		r.svcMu.Unlock()
		if ok {
			return got
		}
	}
	kind := detectServiceFn(ctx, addr)
	r.svcMu.Lock()
	r.services[addr] = kind
	r.svcMu.Unlock()
	return kind
}

// cachedService returns the last probe result for addr without dialing.
// An empty result means "never probed" or "probed and unknown"; either way the
// caller only renders the stored kind.
func (r *Registry) cachedService(addr string) string {
	r.svcMu.Lock()
	defer r.svcMu.Unlock()
	return r.services[addr]
}

// forgetService drops the cached probe result for addr, so the next detection
// pass dials it again. Called whenever the mapping that owned that address is
// removed or retargeted: a stale answer would otherwise pin the badge and the
// reverse-proxy scheme to what the old target spoke.
func (r *Registry) forgetService(addr string) {
	if addr == "" {
		return
	}
	r.svcMu.Lock()
	delete(r.services, addr)
	r.svcMu.Unlock()
}

// DetectProtocols probes the targets of the given mappings and returns what
// each one speaks, keyed by localPort ("" = unknown / not a TCP target). A
// mapping whose target was already probed reuses the cached answer unless
// force is set. Serial mappings are never probed (a UART has no TCP endpoint).
func (r *Registry) DetectProtocols(ctx context.Context, force bool) map[int]string {
	ports := r.ListPorts()
	type job struct {
		localPort int
		addr      string
	}
	jobs := make([]job, 0, len(ports))
	for i := range ports {
		p := &ports[i]
		if !p.Enabled || p.Protocol == model.ProtoSerial || p.Port <= 0 {
			continue
		}
		jobs = append(jobs, job{localPort: p.LocalPort, addr: probeAddr(p)})
	}

	out := make(map[int]string, len(jobs))
	var mu sync.Mutex
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		go func(j job) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			kind := r.detectOnDemand(ctx, j.addr, force)
			mu.Lock()
			out[j.localPort] = kind
			mu.Unlock()
		}(j)
	}
	wg.Wait()
	r.resyncProxySchemes()
	return out
}

// proxySchemeFor is the scheme the server-side Host-rewriting reverse proxy
// needs for a forward non-localhost target: https only when the target was
// probed and answered a TLS handshake. Reads the cache only (never dials) — it
// is called with r.mu held.
//
// An unprobed target is treated as plain http until DetectProtocols fills the
// cache; that pass restarts the proxy when the answer was https.
func (r *Registry) proxySchemeFor(addr string) string {
	return serviceScheme(r.cachedService(addr))
}

// resyncProxySchemes restarts the Host-rewriting reverse proxy of every forward
// non-localhost mapping whose running scheme disagrees with the freshly probed
// answer. Called outside r.mu (it takes the lock itself).
func (r *Registry) resyncProxySchemes() {
	ports := r.ListPorts()
	for i := range ports {
		p := &ports[i]
		if !p.Enabled || !mappingUsesHostProxy(p.Direction, p.TargetKind, p.Host) {
			continue
		}
		addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
		want := r.proxySchemeFor(addr)
		r.mu.Lock()
		running := r.proxies[p.LocalPort]
		var cur string
		if running != nil {
			cur = running.Protocol()
		}
		if running == nil || cur == want {
			r.mu.Unlock()
			continue
		}
		r.stopReverseProxy(p.LocalPort)
		if err := r.startReverseProxy(p.LocalPort, p.Port, p.Host); err != nil {
			slog.Warn("failed to resync reverse proxy after service detection",
				slog.Int("local_port", p.LocalPort), slog.String("err", err.Error()))
		}
		r.mu.Unlock()
	}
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
//
// The scan also skips ports outside allowed_ports: this is the port the SERVER
// listens on, which is exactly what the whitelist bounds.
func (r *Registry) allocateServerPort(preferred int) int {
	return r.scanPort(preferred, func(p int) bool {
		return r.portTaken(p) || r.reservedPorts[p] || !isPortInRange(p, r.allowedPorts) || !portBindable(p)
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
	ln, err := net.Listen("tcp", net.JoinHostPort(bridgeBindHost, strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// hostDisplayName returns a human-readable host name for error messages.
func hostDisplayName(host string) string {
	if host == "" {
		return localhostName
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
		bridge:        newBridgeManager(),
		services:      make(map[string]string),
		idleTimeout:   autoIdleTimeout,
		cancel:        cancel,
	}

	// Restore persisted ports from database
	r.loadPortsFromDB()

	// A forward bridge mapping is served by the DEVICE's listener: re-issue the
	// listen command whenever that device connects (server restart, reconnect).
	r.removeAttachHook = deviceaccess.AddAttachHook(r.handleDeviceAttach)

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

// SetAllowedPorts overrides the allowed port range and removes any reverse
// mapping whose server-side port falls outside the new range.
//
// allowed_ports only bounds ports the SERVER listens on itself — the bind port
// of a reverse mapping (client, bridge and serial targets alike). A forward
// mapping's listening port lives on the client, and target ports are dialed,
// never listened on, so neither is checked here.
func (r *Registry) SetAllowedPorts(allowedPorts string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.allowedPorts = allowedPorts

	// Remove reverse mappings whose server-side port is no longer allowed.
	for lp, p := range r.ports {
		if !p.IsReverse() {
			continue
		}
		if !isPortInRange(lp, r.allowedPorts) {
			slog.Info("reverse mapping removed (server port outside allowed range)", slog.Int("local_port", lp), slog.Int("port", p.Port))
			r.stopReverseProxy(lp)
			r.stopBridgeLocked(lp)
			delete(r.ports, lp)
			delete(r.activity, lp)
			r.deletePortFromDB(lp)
		}
	}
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

	// Close every bridge mapping's loopback listener and release any serial
	// stream still inside its keep-open window.
	r.stopAllBridges()

	if r.cancel != nil {
		r.cancel()
	}
	if r.removeAttachHook != nil {
		r.removeAttachHook()
		r.removeAttachHook = nil
	}
	slog.Info("proxy service stopped")
}

// MappingInput is the input for registering or updating one port mapping.
//
// TargetKind is "local" (the far end is the client) or "bridge" (a registered
// bridge device the server streams to); empty means local. DeviceID is
// required for a bridge target. Serial is the serial-port target of a mapping
// whose Protocol is "serial" (always a bridge reverse mapping).
type MappingInput struct {
	Port       int
	Host       string
	Name       string
	Protocol   string
	Direction  string
	TargetKind string
	DeviceID   string
	Serial     *model.SerialSpec
	// LocalPort optionally pins the listening port (the server-side bound
	// port for a reverse mapping, the client-side listening port for a
	// forward one). 0 = auto-allocate. Ignored on update (the key is fixed).
	LocalPort int
	// Source is "manual" (default; stays until deleted) or "auto" (created on
	// the user's behalf; reclaimed once idle). Only ever moves UP the ladder:
	// a manual registration takes over an auto entry, never the reverse.
	Source string
}

// entryBridge reports whether a mapping input targets a registered bridge device.
func entryBridge(in MappingInput) bool {
	return in.TargetKind == model.TargetKindBridge && in.DeviceID != ""
}

// normalizeMappingInput applies defaults, canonicalises enum spellings and
// enforces the mapping rules. It returns a copy the registry can store: the
// serial spec is cloned so later mutations by the caller cannot reach it.
func normalizeMappingInput(in MappingInput) (MappingInput, error) {
	in.Protocol = model.NormalizeProtocol(in.Protocol)
	in.Direction = model.NormalizeDirection(in.Direction)
	in.TargetKind = model.NormalizeTargetKind(in.TargetKind)
	in.Source = model.NormalizePortSource(in.Source)
	in.DeviceID = strings.TrimSpace(in.DeviceID)
	if in.LocalPort < 0 || in.LocalPort > 65535 {
		return in, fmt.Errorf("invalid local port number: %d", in.LocalPort)
	}

	if in.TargetKind == model.TargetKindLocal {
		// A local target has no bridge device.
		in.DeviceID = ""
	} else if in.DeviceID == "" {
		// A bridge mapping works in either direction:
		//   reverse → the SERVER listens and the device dials its target;
		//   forward → the DEVICE listens and the server dials its target.
		return in, errors.New("bridge mapping requires a device id")
	}

	if in.Protocol == model.ProtoSerial {
		if in.Serial == nil {
			return in, errors.New("serial mapping requires a serial spec")
		}
		if in.TargetKind != model.TargetKindBridge {
			return in, fmt.Errorf("serial mapping must target a bridge, got %q", in.TargetKind)
		}
		if in.Direction != model.DirectionReverse {
			return in, fmt.Errorf("serial mapping must be reverse, got %q", in.Direction)
		}
		spec := *in.Serial
		if spec.USB != nil {
			usb := *spec.USB
			spec.USB = &usb
		}
		spec.Normalize()
		if err := spec.Validate(); err != nil {
			return in, err
		}
		in.Serial = &spec
		// A serial target is not a TCP endpoint: it has no host and no port.
		in.Host = ""
		in.Port = 0
		return in, nil
	}

	if in.Serial != nil {
		return in, fmt.Errorf("serial spec is only valid with the serial protocol, got %q", in.Protocol)
	}
	if in.Port <= 0 || in.Port > 65535 {
		return in, fmt.Errorf("invalid port number: %d", in.Port)
	}
	return in, nil
}

// mappingMatches reports whether an existing entry is the same mapping as in:
// same direction, target kind, bridge device, target host/port and — for a
// serial target — the same serial port. The bridge device is part of the
// identity: the same host:port behind two different bridges is two targets.
func mappingMatches(p *model.ForwardedPort, in MappingInput) bool {
	if p.Direction != in.Direction || p.Port != in.Port || p.Host != in.Host {
		return false
	}
	if model.NormalizeTargetKind(p.TargetKind) != in.TargetKind || p.DeviceID != in.DeviceID {
		return false
	}
	if in.Protocol == model.ProtoSerial {
		return p.Serial != nil && p.Serial.Key() == in.Serial.Key()
	}
	return true
}

// RegisterPort adds a local-target port mapping to the registry. It is a thin
// wrapper over RegisterMapping (targetKind = local, no bridge device).
//
// The mapping is registered as MANUAL: this is the call every user-initiated
// path uses (the panel's add button, its quick-add, an edit). Callers creating
// a mapping on the user's behalf must pass Source: model.PortSourceAuto so it
// can be reclaimed once idle.
func (r *Registry) RegisterPort(port int, host string, name string, protocol string, direction string) (int, error) {
	return r.RegisterMapping(MappingInput{
		Port:      port,
		Host:      host,
		Name:      name,
		Protocol:  protocol,
		Direction: direction,
	})
}

// RegisterMapping adds a mapping to the registry and returns the allocated
// listening port (the client-side port for a forward mapping, the server-side
// bound port for a reverse one).
//
// Rules:
//   - protocol is the target kind, clamped to tcp/serial (model.NormalizeProtocol);
//   - a bridge target is always reverse and needs a device id;
//   - a serial target is a bridge reverse mapping with a valid serial spec, and
//     has no TCP host/port of its own (Port may be 0);
//   - allowed_ports only bounds the port the SERVER listens on, i.e. the
//     allocated local port of a reverse mapping. Target ports (forward and
//     bridge alike) are dialed, never listened on, so they are not checked.
//
// Idempotent per (direction, targetKind, deviceID, port, host, serial key): an
// already registered mapping is returned as-is; its name and protocol are NOT
// updated. A manual registration takes over an existing auto entry (the user
// now wants it for good); an automatic one never downgrades a manual mapping.
// Re-registering an auto mapping refreshes its idle clock.
func (r *Registry) RegisterMapping(in MappingInput) (int, error) { //nolint:gocyclo,gocognit // many independent branches; splitting would obscure the flow
	in, err := normalizeMappingInput(in)
	if err != nil {
		return 0, err
	}
	// A bridge mapping can only be served by a device that exists, is not
	// revoked and declares the capability bit this direction needs. Checked
	// before taking r.mu (it reads the device store).
	if err := checkBridgeDevice(in); err != nil {
		return 0, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	// Idempotent: return the existing listening port for the same mapping.
	for _, p := range r.ports {
		if mappingMatches(p, in) {
			slog.Debug("proxy port already registered, returning existing",
				slog.Int("local_port", p.LocalPort),
				slog.Int("port", in.Port),
				slog.String("host", in.Host),
				slog.String("direction", in.Direction),
				slog.String("target_kind", in.TargetKind),
				slog.String("device_id", in.DeviceID),
			)
			// A bridge listener that failed to bind earlier gets another chance
			// here; when it is already up this is a no-op.
			r.startBridgeLocked(p.LocalPort, p)
			if in.Source == model.PortSourceManual && p.IsAuto() {
				p.Source = model.PortSourceManual
				// Write the WHOLE row, not just the column: an UPDATE would
				// silently match 0 rows if the original insert was skipped
				// (registered while the DB was not ready yet), and the mapping
				// would come back as auto after a restart — reclaimable even
				// though the user just took it over.
				r.savePortToDBWithEnabled(p, p.Enabled)
				slog.Info("auto port mapping taken over as manual", slog.Int("local_port", p.LocalPort))
			}
			r.touchLocked(p.LocalPort)
			return p.LocalPort, nil
		}
	}

	// Allocate the listening port. A caller may pin it (LocalPort): the port
	// must then be free (and, for a reverse mapping that the SERVER binds,
	// inside allowed_ports, not reserved and bindable) instead of silently
	// sliding to another one. With no preference, forward mappings listen on
	// the client (prefer the target port); reverse mappings listen on the
	// server, so they probe the OS, skip ClawBench's own ports and stay inside
	// allowed_ports.
	var listenPort int
	if in.LocalPort > 0 {
		if _, taken := r.ports[in.LocalPort]; taken {
			return 0, fmt.Errorf("local port %d is already registered", in.LocalPort)
		}
		if in.Direction == model.DirectionReverse {
			if !isPortInRange(in.LocalPort, r.allowedPorts) {
				return 0, fmt.Errorf("local port %d is outside allowed_ports (%q)", in.LocalPort, r.allowedPorts)
			}
			if r.reservedPorts[in.LocalPort] {
				return 0, fmt.Errorf("local port %d is reserved", in.LocalPort)
			}
			if !portBindable(in.LocalPort) {
				return 0, fmt.Errorf("local port %d is already in use", in.LocalPort)
			}
		}
		listenPort = in.LocalPort
	} else {
		listenPort = r.allocateLocalPort(in.Port)
		if in.Direction == model.DirectionReverse {
			listenPort = r.allocateServerPort(in.Port)
			if !isPortInRange(listenPort, r.allowedPorts) {
				return 0, fmt.Errorf("no allowed server port available for reverse mapping (allowed: %q)", r.allowedPorts)
			}
		}
	}

	entry := &model.ForwardedPort{
		Port:       in.Port,
		LocalPort:  listenPort,
		Host:       in.Host,
		Name:       in.Name,
		Protocol:   in.Protocol,
		Direction:  in.Direction,
		TargetKind: in.TargetKind,
		DeviceID:   in.DeviceID,
		Serial:     in.Serial,
		Source:     in.Source,
		// A reverse mapping is only live once its server-side port is bound
		// (by the client's SSH session, or by the server for a bridge target),
		// so it starts inactive and is driven by SetReverseBound. Forward
		// mappings are probed from the server; a forward BRIDGE mapping is live
		// once the device confirms it is listening (startBridgeForwardLocked).
		Active:  in.Direction == model.DirectionForward && !entryBridge(in) && checkPortActive(in.Port, in.Host),
		Enabled: true,
	}
	r.ports[listenPort] = entry
	r.activity[listenPort] = &portActivity{lastUsed: time.Now()}

	// A bridge mapping whose far end is a device: the server listens (reverse)
	// or asks the device to listen (forward).
	r.startBridgeLocked(listenPort, entry)
	r.startBridgeForwardLocked(listenPort, entry)

	// For non-localhost forward targets, start an HTTP reverse proxy to rewrite
	// the Host header. SSH tunnels are TCP-level and cannot modify HTTP
	// headers; the reverse proxy ensures the backend receives the correct Host
	// header (targetHost:targetPort).
	// Reverse mappings never need this (their target lives on the client), and
	// bridge/serial mappings have no server-side target to proxy to.
	if in.Direction == model.DirectionForward && in.TargetKind == model.TargetKindLocal && IsNonLocalhostTarget(in.Host) {
		if err := r.startReverseProxy(listenPort, in.Port, in.Host); err != nil {
			// Log but don't fail — the port is still registered for SSH tunneling
			slog.Warn(
				"failed to start reverse proxy for non-localhost target",
				slog.Int("local_port", listenPort),
				slog.Int("target_port", in.Port),
				slog.String("host", in.Host),
				slog.String("err", err.Error()),
			)
		}
	}

	// Persist to database
	r.savePortToDB(entry)

	slog.Info(
		"proxy port registered",
		slog.Int("local_port", listenPort),
		slog.Int("target_port", in.Port),
		slog.String("host", in.Host),
		slog.String("name", in.Name),
		slog.String("protocol", in.Protocol),
		slog.String("direction", in.Direction),
		slog.String("target_kind", in.TargetKind),
		slog.String("device_id", in.DeviceID),
		slog.String("source", in.Source),
	)

	return listenPort, nil
}

// UpdatePort modifies an existing local-target mapping. It is a thin wrapper
// over UpdateMapping (targetKind = local, no bridge device).
func (r *Registry) UpdatePort(localPort int, port int, host string, name string, protocol string, direction string) error {
	return r.UpdateMapping(localPort, MappingInput{
		Port:      port,
		Host:      host,
		Name:      name,
		Protocol:  protocol,
		Direction: direction,
	})
}

// UpdateMapping modifies an existing mapping's target, name and protocol.
// localPort is the immutable key; the target must remain unique among the
// other entries.
//
// A forward mapping listens on the client, so a changed target port may move
// its local port; a reverse mapping's local port is the SERVER-side bind port
// and never moves. Changing the target never moves a reverse mapping out of
// allowed_ports.
func (r *Registry) UpdateMapping(localPort int, in MappingInput) error { //nolint:gocyclo // 逐字段比对并决定要不要重启监听
	in, err := normalizeMappingInput(in)
	if err != nil {
		return err
	}
	// Same rule as registration: the target bridge must be able to serve the
	// updated mapping (a retarget may flip the direction's capability need).
	if err := checkBridgeDevice(in); err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	existing, ok := r.ports[localPort]
	if !ok {
		return fmt.Errorf("local port %d is not registered", localPort)
	}
	if err := r.validateUpdateTarget(localPort, in); err != nil {
		return err
	}

	newLocalPort := r.updatedListenPort(localPort, in.Port, existing, in.Direction)

	// The Host-rewriting proxy only applies to a forward mapping whose target
	// is a non-localhost LOCAL target (bridge and serial mappings never proxy).
	oldProxy := mappingUsesHostProxy(existing.Direction, existing.TargetKind, existing.Host)
	newProxy := mappingUsesHostProxy(in.Direction, in.TargetKind, in.Host)
	targetChanged := in.Host != existing.Host || in.Port != existing.Port || in.Protocol != existing.Protocol
	needProxyRestart := (targetChanged && (oldProxy || newProxy)) || oldProxy != newProxy

	if needProxyRestart {
		r.stopReverseProxy(localPort)
	}

	// A bridge mapping's listener is owned by the registry: tear the old one
	// down (device/protocol/serial spec may have changed) and let the new entry
	// bind again below.
	r.stopBridgeLocked(localPort)
	r.stopBridgeForwardLocked(localPort, existing)

	// The old target's probe result belongs to the address, not to the mapping:
	// retargeting must re-probe (a target that was unreachable and answered
	// nothing may now speak HTTP, and vice versa).
	r.forgetService(probeAddr(existing))

	// If localPort changed, move the entry in the map
	if newLocalPort != localPort {
		delete(r.ports, localPort)
		r.deletePortFromDB(localPort)
	}

	updated := &model.ForwardedPort{
		Port:       in.Port,
		LocalPort:  newLocalPort,
		Host:       in.Host,
		Name:       in.Name,
		Protocol:   in.Protocol,
		Direction:  in.Direction,
		TargetKind: in.TargetKind,
		DeviceID:   in.DeviceID,
		Serial:     in.Serial,
		// Editing a mapping in the panel is the user taking it over: an auto
		// entry stops being reclaimable once they have changed it.
		Source:  model.PortSourceManual,
		Active:  in.Direction == model.DirectionForward && !entryBridge(in) && checkPortActive(in.Port, in.Host),
		Enabled: true,
	}
	r.ports[newLocalPort] = updated
	r.moveActivityLocked(localPort, newLocalPort)

	// Restart the bridge listener against the updated target.
	r.startBridgeLocked(newLocalPort, updated)
	r.startBridgeForwardLocked(newLocalPort, updated)

	if needProxyRestart && newProxy {
		r.startReverseProxyAfterUpdate(newLocalPort, in.Port, in.Host)
	}

	r.savePortToDB(updated)

	slog.Info(
		"proxy port updated",
		slog.Int("local_port", newLocalPort),
		slog.Int("target_port", in.Port),
		slog.String("host", in.Host),
		slog.String("name", in.Name),
		slog.String("protocol", in.Protocol),
		slog.String("direction", in.Direction),
		slog.String("target_kind", in.TargetKind),
		slog.String("device_id", in.DeviceID),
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
		if err := r.startReverseProxy(newLocalPort, entry.Port, entry.Host); err != nil {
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
	r.savePortToDBWithEnabled(&moved, entry.Enabled)

	slog.Info(
		"proxy port rebound",
		slog.Int("old_local_port", localPort),
		slog.Int("new_local_port", newLocalPort),
		slog.Int("target_port", entry.Port),
	)
	return nil
}

// findDuplicate returns the local port of an entry that already maps the same
// mapping as in (direction, target kind, device, port, host, serial target),
// skipping exclude. Returns 0 when none.
func (r *Registry) findDuplicate(exclude int, in MappingInput) int {
	for lp, p := range r.ports {
		if lp == exclude {
			continue
		}
		if mappingMatches(p, in) {
			return lp
		}
	}
	return 0
}

// validateUpdateTarget enforces the update rules before the entry is replaced:
// the target must not duplicate another mapping, and a reverse mapping's
// server-side port (its LocalPort) must stay inside allowed_ports. Caller
// holds r.mu.
func (r *Registry) validateUpdateTarget(localPort int, in MappingInput) error {
	if dup := r.findDuplicate(localPort, in); dup != 0 {
		return fmt.Errorf("port %d → %s is already registered (local %d)", in.Port, hostDisplayName(in.Host), dup)
	}
	if in.Direction == model.DirectionReverse && !isPortInRange(localPort, r.allowedPorts) {
		return fmt.Errorf("server port %d is not in the allowed range %q", localPort, r.allowedPorts)
	}
	return nil
}

// mappingUsesHostProxy reports whether a mapping's traffic goes through the
// server-side Host-rewriting reverse proxy: only a FORWARD mapping whose target
// is a non-localhost LOCAL target (bridge and serial mappings never proxy).
func mappingUsesHostProxy(direction, targetKind, host string) bool {
	return direction == model.DirectionForward &&
		model.NormalizeTargetKind(targetKind) == model.TargetKindLocal &&
		IsNonLocalhostTarget(host)
}

// updatedListenPort decides the listening port after an update.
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
func (r *Registry) startReverseProxyAfterUpdate(localPort, port int, host string) {
	if err := r.startReverseProxy(localPort, port, host); err != nil {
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

// UnregisterPort removes a port from the forwarding registry by local port.
func (r *Registry) UnregisterPort(localPort int) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.ports[localPort]; !exists {
		return fmt.Errorf("local port %d is not registered", localPort)
	}
	p := r.ports[localPort]
	delete(r.ports, localPort)
	delete(r.activity, localPort)

	// The probe cache is keyed by target address, so an entry left behind here
	// would keep reporting the removed mapping's service if the same address is
	// mapped again later.
	r.forgetService(probeAddr(p))

	// Stop any reverse proxy running for this port
	r.stopReverseProxy(localPort)

	// A bridge mapping's loopback listener is the registry's own: close it.
	r.stopBridgeLocked(localPort)
	r.stopBridgeForwardLocked(localPort, p)

	// Remove from database
	r.deletePortFromDB(localPort)

	slog.Info("proxy port unregistered", slog.Int("local_port", localPort))
	return nil
}

// UnregisterPortsForDevice removes every mapping whose far end is deviceID
// (both directions, TCP and serial) and returns the local ports it removed.
//
// Called when the device itself is deleted: a mapping with no device behind it
// has nothing to serve, and a reverse bridge mapping's loopback listener would
// otherwise stay bound — reporting the mapping active — forever.
func (r *Registry) UnregisterPortsForDevice(deviceID string) []int {
	removed := make([]int, 0)
	if deviceID == "" {
		return removed
	}
	r.mu.RLock()
	targets := make([]int, 0)
	for lp, p := range r.ports {
		if p.IsBridge() && p.DeviceID == deviceID {
			targets = append(targets, lp)
		}
	}
	r.mu.RUnlock()
	sort.Ints(targets)
	for _, lp := range targets {
		if err := r.UnregisterPort(lp); err != nil {
			slog.Warn("failed to unregister mapping of deleted device",
				slog.Int("local_port", lp), slog.String("device_id", deviceID), slog.String("err", err.Error()))
			continue
		}
		removed = append(removed, lp)
	}
	return removed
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
		// A bridge mapping is served by the registry's own loopback listener.
		r.startBridgeLocked(localPort, p)
		r.startBridgeForwardLocked(localPort, p)
		// Restore reverse proxy for non-localhost targets (forward mappings only)
		if !p.IsReverse() && !p.IsBridge() && IsNonLocalhostTarget(p.Host) {
			if err := r.startReverseProxy(localPort, p.Port, p.Host); err != nil {
				slog.Warn(
					"failed to start reverse proxy after enabling port",
					slog.Int("local_port", localPort),
					slog.String("err", err.Error()),
				)
			}
		}
	} else {
		// Disabled — halt forwarding and mark inactive.
		// For a local reverse mapping this only clears the UI state: the
		// server-side listener is owned by the SSH session and is torn down when
		// the client cancels the forward (or disconnects). A bridge mapping's
		// listener is ours, so it is closed here (serial holds included).
		r.stopReverseProxy(localPort)
		r.stopBridgeLocked(localPort)
		r.stopBridgeForwardLocked(localPort, p)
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
	// A bridge mapping's server-side port is bound by this registry's own
	// loopback listener, not by a tunnel client: its Active flag is driven by
	// the bridge listener (startBridgeLocked / stopBridgeLocked), so a tunnel
	// client must not flip it.
	if p.IsBridge() {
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
		cp := *p
		// Attach the last probe result (display only): an empty value means
		// "not probed yet / unknown", which the UI shows as plain TCP.
		if cp.Protocol != model.ProtoSerial && cp.Enabled && cp.Port > 0 {
			cp.DetectedProtocol = r.cachedService(probeAddr(&cp))
		}
		result = append(result, cp)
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

// DetectListeningPorts returns the TCP ports currently in LISTEN state on the
// server host, excluding ClawBench's own listening port. The detection and
// protocol classification live in internal/localports (shared with the
// standalone bridge's listen_ports command).
func (r *Registry) DetectListeningPorts() []localports.DetectedPort {
	return localports.Detect(r.selfPort)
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
	if h == "" || h == localhostName {
		return bridgeBindHost
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return bridgeBindHost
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
// Auto mappings are always loopback targets in practice — the auto paths pass
// an empty host. A non-loopback auto mapping would not be accounted for on
// Android, which dials the server-side Host-rewriting reverse proxy instead of
// the target host, so its connections would never reach BeginForwardConnection.
func (r *Registry) ReapIdleAutoPorts(now time.Time) []int {
	r.mu.Lock()
	var reap []int
	for lp, p := range r.ports {
		// Only local-target forward mappings are auto-created (and they are the
		// only ones whose connections reach BeginForwardConnection). A reverse
		// mapping is owned by the client's tunnel session; a bridge mapping's
		// streams never pass through BeginForwardConnection, so its clock would
		// never advance and an in-use mapping would be reaped.
		if !p.IsAuto() || p.IsReverse() || p.IsBridge() {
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
		r.forgetService(probeAddr(p))
		r.stopReverseProxy(lp)
		r.stopBridgeLocked(lp)
		r.stopBridgeForwardLocked(lp, p)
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
		skipProbe bool
	}, 0, len(r.ports))
	for lp, p := range r.ports {
		portList = append(portList, struct {
			localPort int
			port      int
			host      string
			enabled   bool
			reverse   bool
			skipProbe bool
		}{localPort: lp, port: p.Port, host: p.Host, enabled: p.Enabled, reverse: p.IsReverse(), skipProbe: isBridgeForward(p)})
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
		// A forward BRIDGE mapping is not dial-probed either: the listener is on
		// the device, so Active means "the device confirmed it is listening".
		if entry.skipProbe {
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
//
// Guarded by portDialMu: the health check loop calls it from its own goroutine,
// so a test swapping the dialer concurrently with that loop is a data race.
var (
	portDialMu sync.RWMutex
	portDial   portDialFunc = dialPort
)

// SetPortDialForTest swaps the port probe's dialer and returns a restore func.
// Tests that register non-localhost targets must use this, or they dial a
// real (usually unreachable) address and stall the package.
func SetPortDialForTest(fn portDialFunc) func() {
	portDialMu.Lock()
	prev := portDial
	portDial = fn
	portDialMu.Unlock()
	return func() {
		portDialMu.Lock()
		portDial = prev
		portDialMu.Unlock()
	}
}

// checkPortActive attempts a TCP connection to determine if a port is listening.
// Uses a longer timeout for non-localhost targets (LAN/remote hosts may have higher latency).
func checkPortActive(port int, host string) bool {
	targetHost := host
	if targetHost == "" {
		targetHost = bridgeBindHost
	}
	timeout := 2 * time.Second
	if targetHost != bridgeBindHost && targetHost != localhostName {
		timeout = 5 * time.Second
	}
	addr := net.JoinHostPort(targetHost, strconv.Itoa(port))
	portDialMu.RLock()
	fn := portDial
	portDialMu.RUnlock()
	return fn(addr, timeout)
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

	rows, err := store.ReadDB().Query("SELECT local_port, port, host, name, protocol, enabled, direction, target_kind, device_id, serial_spec, source FROM forwarded_ports")
	if err != nil {
		slog.Warn("failed to load persisted ports from DB", slog.String("err", err.Error()))
		return
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var localPort, port int
		var host, name, protocol, direction, targetKind, deviceID, serialSpec, source string
		enabled := true
		if err := rows.Scan(&localPort, &port, &host, &name, &protocol, &enabled, &direction, &targetKind, &deviceID, &serialSpec, &source); err != nil {
			slog.Warn("failed to scan persisted port", slog.String("err", err.Error()))
			continue
		}
		direction = model.NormalizeDirection(direction)
		protocol = model.NormalizeProtocol(protocol)
		targetKind = model.NormalizeTargetKind(targetKind)
		source = model.NormalizePortSource(source)
		// allowed_ports only bounds the port the SERVER listens on: the
		// server-side bind port of a reverse mapping. A forward mapping listens
		// on the client, and a target port is dialed (never listened on), so
		// those are not filtered here.
		if direction == model.DirectionReverse && !isPortInRange(localPort, r.allowedPorts) {
			slog.Warn("skipping persisted reverse mapping outside allowed range", slog.Int("server_port", localPort))
			continue
		}
		var serial *model.SerialSpec
		if protocol == model.ProtoSerial {
			serial = decodeSerialSpec(serialSpec)
			if serial == nil {
				slog.Warn("persisted serial mapping has no valid serial spec",
					slog.Int("local_port", localPort), slog.String("device_id", deviceID))
			}
		}
		r.ports[localPort] = &model.ForwardedPort{
			Port:       port,
			LocalPort:  localPort,
			Host:       host,
			Name:       name,
			Protocol:   protocol,
			Direction:  direction,
			TargetKind: targetKind,
			DeviceID:   deviceID,
			Serial:     serial,
			Source:     source,
			Active:     false, // will be updated by health check (forward) or SetReverseBound (reverse)
			Enabled:    enabled,
		}
		// A restored mapping starts with a full idle window, not an empty clock:
		// usage lives in memory only, so a restart would otherwise look like
		// "idle since forever" and the first reaper round would wipe every auto
		// mapping the user was still using. (A zero lastUsed already reads as
		// idle — see ReapIdleAutoPorts — so stamping now is what grants the grace.)
		r.activity[localPort] = &portActivity{lastUsed: time.Now()}
		// For non-localhost local targets, start an HTTP reverse proxy to
		// rewrite the Host header. Reverse mappings never run one — their
		// target is on the client — and bridge/serial mappings have no
		// server-side target to proxy to.
		if enabled && direction == model.DirectionForward && targetKind == model.TargetKindLocal && IsNonLocalhostTarget(host) {
			if err := r.startReverseProxy(localPort, port, host); err != nil {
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

	// A restored bridge mapping listens again: the server owns its socket.
	r.mu.Lock()
	r.syncBridgeLocked()
	r.mu.Unlock()
}

// encodeSerialSpec renders a serial spec as the JSON text stored in
// forwarded_ports.serial_spec. A mapping without a serial target stores "".
func encodeSerialSpec(spec *model.SerialSpec) string {
	if spec == nil {
		return ""
	}
	cp := *spec
	cp.Normalize()
	data, err := json.Marshal(&cp)
	if err != nil {
		slog.Warn("failed to encode serial spec", slog.String("err", err.Error()))
		return ""
	}
	return string(data)
}

// decodeSerialSpec parses the serial_spec column back into a spec. An empty
// value (or the literal "null") means the mapping has no serial target.
func decodeSerialSpec(raw string) *model.SerialSpec {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil
	}
	var spec model.SerialSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		slog.Warn("failed to decode serial spec", slog.String("err", err.Error()))
		return nil
	}
	spec.Normalize()
	return &spec
}

// savePortToDB persists a single forwarded port to the database.
func (r *Registry) savePortToDB(p *model.ForwardedPort) {
	r.savePortToDBWithEnabled(p, p.Enabled)
}

// savePortToDBWithEnabled persists a forwarded port including its enabled state.
func (r *Registry) savePortToDBWithEnabled(p *model.ForwardedPort, enabled bool) {
	if !store.DBReady() {
		return
	}
	_, err := store.WriteExec(
		"INSERT OR REPLACE INTO forwarded_ports (local_port, port, host, name, protocol, direction, enabled, target_kind, device_id, serial_spec, source) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		p.LocalPort, p.Port, p.Host, p.Name, p.Protocol, model.NormalizeDirection(p.Direction), enabled,
		model.NormalizeTargetKind(p.TargetKind), p.DeviceID, encodeSerialSpec(p.Serial), model.NormalizePortSource(p.Source),
	)
	if err != nil {
		slog.Error("failed to persist port to DB", slog.Int("local_port", p.LocalPort), slog.String("err", err.Error()))
	}
}

// savePortEnabledToDB updates only the enabled state of a forwarded port.
// The other columns (including target_kind / device_id / serial_spec) are left
// untouched, so toggling a mapping never loses its bridge or serial target.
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
	return host != "" && host != localhostName && host != bridgeBindHost && host != "::1"
}

// startReverseProxy creates and starts an HTTP reverse proxy for a non-localhost target.
// The proxy listens on 127.0.0.1:{localPort} and forwards to {host}:{port},
// rewriting the Host header to match the target.
func (r *Registry) startReverseProxy(localPort int, targetPort int, host string) error {
	targetAddr := net.JoinHostPort(host, strconv.Itoa(targetPort))
	protocol := r.proxySchemeFor(targetAddr)
	rp, err := proxy.NewReverseProxy(bridgeBindHost, localPort, targetAddr, protocol)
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
