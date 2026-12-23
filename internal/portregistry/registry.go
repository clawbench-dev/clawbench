//nolint:noctx,rowserrcheck // db global and platform exec.Command calls, context not applicable; legacy store.ReadDB().Query pattern
package portregistry

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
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

	"clawbench/internal/lanscan"
	"clawbench/internal/platform"
	"clawbench/internal/store"

	"clawbench/internal/model"
	"clawbench/internal/proxy"
)

// ProxyRegistry manages forwarded ports: registration, health checks, and auto-detection.
type Registry struct {
	mu            sync.RWMutex
	ports         map[int]*model.ForwardedPort // key = localPort (auto-assigned, unique)
	proxies       map[int]*proxy.ReverseProxy  // key = localPort, active HTTP reverse proxies for non-localhost targets
	allowedPorts  string                       // Port ranges, e.g. "1024-65535" or "3000,5173,8080"
	selfPort      int                          // ClawBench's own port, excluded from detection
	reservedPorts map[int]bool                 // Ports reverse mappings must never bind (main port, SSH port)
	bridge        *bridgeManager               // server-bound listeners of bridge mappings (own lock — see bridge.go)
	cancel        context.CancelFunc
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
		proxies:       make(map[int]*proxy.ReverseProxy),
		allowedPorts:  allowedPorts,
		selfPort:      selfPort,
		reservedPorts: make(map[int]bool),
		bridge:        newBridgeManager(),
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
}

// normalizeMappingInput applies defaults, canonicalises enum spellings and
// enforces the mapping rules. It returns a copy the registry can store: the
// serial spec is cloned so later mutations by the caller cannot reach it.
func normalizeMappingInput(in MappingInput) (MappingInput, error) {
	in.Protocol = model.NormalizeProtocol(in.Protocol)
	in.Direction = model.NormalizeDirection(in.Direction)
	in.TargetKind = model.NormalizeTargetKind(in.TargetKind)
	in.DeviceID = strings.TrimSpace(in.DeviceID)
	if in.LocalPort < 0 || in.LocalPort > 65535 {
		return in, fmt.Errorf("invalid local port number: %d", in.LocalPort)
	}

	if in.TargetKind == model.TargetKindLocal {
		// A local target has no bridge device.
		in.DeviceID = ""
	} else {
		// A bridge mapping is always reverse: the server binds the local port
		// and pushes the stream to the bridge device.
		if in.Direction != model.DirectionReverse {
			return in, fmt.Errorf("bridge mapping must be reverse, got direction %q", in.Direction)
		}
		if in.DeviceID == "" {
			return in, errors.New("bridge mapping requires a device id")
		}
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
//   - protocol is clamped to http/https/ssh/serial (model.NormalizeProtocol);
//   - a bridge target is always reverse and needs a device id;
//   - a serial target is a bridge reverse mapping with a valid serial spec, and
//     has no TCP host/port of its own (Port may be 0);
//   - allowed_ports only bounds the port the SERVER listens on, i.e. the
//     allocated local port of a reverse mapping. Target ports (forward and
//     bridge alike) are dialed, never listened on, so they are not checked.
//
// Idempotent per (direction, targetKind, deviceID, port, host, serial key): an
// already registered mapping is returned as-is; its name and protocol are NOT
// updated.
//
// Every mapping is user-created (there is no automatic creation): it stays
// until the user deletes it.
func (r *Registry) RegisterMapping(in MappingInput) (int, error) { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	in, err := normalizeMappingInput(in)
	if err != nil {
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
		// A reverse mapping is only live once its server-side port is bound
		// (by the client's SSH session, or by the server for a bridge target),
		// so it starts inactive and is driven by SetReverseBound. Forward
		// mappings are probed from the server.
		Active:  in.Direction == model.DirectionForward && checkPortActive(in.Port, in.Host),
		Enabled: true,
	}
	r.ports[listenPort] = entry

	// A bridge mapping (target = a registered bridge device) is served by the
	// server itself: bind its loopback port now and push each connection to the
	// device over its command channel.
	r.startBridgeLocked(listenPort, entry)

	// For non-localhost forward targets, start an HTTP reverse proxy to rewrite
	// the Host header. SSH tunnels are TCP-level and cannot modify HTTP
	// headers; the reverse proxy ensures the backend receives the correct Host
	// header (targetHost:targetPort).
	// Reverse mappings never need this (their target lives on the client), and
	// bridge/serial mappings have no server-side target to proxy to.
	if in.Direction == model.DirectionForward && in.TargetKind == model.TargetKindLocal && IsNonLocalhostTarget(in.Host) {
		if err := r.startReverseProxy(listenPort, in.Port, in.Host, in.Protocol); err != nil {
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
func (r *Registry) UpdateMapping(localPort int, in MappingInput) error {
	in, err := normalizeMappingInput(in)
	if err != nil {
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
		Active:     in.Direction == model.DirectionForward && checkPortActive(in.Port, in.Host),
		Enabled:    true,
	}
	r.ports[newLocalPort] = updated

	// Restart the bridge listener against the updated target.
	r.startBridgeLocked(newLocalPort, updated)

	if needProxyRestart && newProxy {
		r.startReverseProxyAfterUpdate(newLocalPort, in.Port, in.Host, in.Protocol)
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

// UnregisterPort removes a port from the forwarding registry by local port.
func (r *Registry) UnregisterPort(localPort int) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.ports[localPort]; !exists {
		return fmt.Errorf("local port %d is not registered", localPort)
	}

	delete(r.ports, localPort)

	// Stop any reverse proxy running for this port
	r.stopReverseProxy(localPort)

	// A bridge mapping's loopback listener is the registry's own: close it.
	r.stopBridgeLocked(localPort)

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
		// A bridge mapping is served by the registry's own loopback listener.
		r.startBridgeLocked(localPort, p)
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
		// For a local reverse mapping this only clears the UI state: the
		// server-side listener is owned by the SSH session and is torn down when
		// the client cancels the forward (or disconnects). A bridge mapping's
		// listener is ours, so it is closed here (serial holds included).
		r.stopReverseProxy(localPort)
		r.stopBridgeLocked(localPort)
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
//
// The table lives in internal/lanscan and is shared with the LAN scan: both
// answer the same question ("does this port speak HTTP?") and a port known to
// be non-HTTP must be treated the same way on both paths.
func classifyPort(port int, processName string, probe tlsProbe) string {
	return lanscan.Classify(port, processName, probe)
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

	rows, err := store.ReadDB().Query("SELECT local_port, port, host, name, protocol, enabled, direction, target_kind, device_id, serial_spec FROM forwarded_ports")
	if err != nil {
		slog.Warn("failed to load persisted ports from DB", slog.String("err", err.Error()))
		return
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var localPort, port int
		var host, name, protocol, direction, targetKind, deviceID, serialSpec string
		enabled := true
		if err := rows.Scan(&localPort, &port, &host, &name, &protocol, &enabled, &direction, &targetKind, &deviceID, &serialSpec); err != nil {
			slog.Warn("failed to scan persisted port", slog.String("err", err.Error()))
			continue
		}
		direction = model.NormalizeDirection(direction)
		protocol = model.NormalizeProtocol(protocol)
		targetKind = model.NormalizeTargetKind(targetKind)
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
			Active:     false, // will be updated by health check (forward) or SetReverseBound (reverse)
			Enabled:    enabled,
		}
		// For non-localhost local targets, start an HTTP reverse proxy to
		// rewrite the Host header. Reverse mappings never run one — their
		// target is on the client — and bridge/serial mappings have no
		// server-side target to proxy to.
		if enabled && direction == model.DirectionForward && targetKind == model.TargetKindLocal && IsNonLocalhostTarget(host) {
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
		"INSERT OR REPLACE INTO forwarded_ports (local_port, port, host, name, protocol, direction, enabled, target_kind, device_id, serial_spec) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		p.LocalPort, p.Port, p.Host, p.Name, p.Protocol, model.NormalizeDirection(p.Direction), enabled,
		model.NormalizeTargetKind(p.TargetKind), p.DeviceID, encodeSerialSpec(p.Serial),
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
