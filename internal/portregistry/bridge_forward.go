package portregistry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

// Forward mappings whose far end is a bridge (targetKind=bridge, direction=forward).
//
// Here the BRIDGE is the one that listens: the server sends a `listen`
// command naming a port and the device binds 127.0.0.1:<port>. Every accepted
// connection comes back to the server as a device → server stream_open, and the
// server dials the mapping's target (an address in ITS OWN network) for it.
//
// This is the mirror image of the reverse bridge mapping (bridge.go), where the
// SERVER listens and the device dials.
//
// Nothing listens on the server for such a mapping: `Active` therefore means
// "the device confirmed it is listening", not "the server bound a port".

const (
	// bridgeListenTimeout bounds the listen / unlisten command handshake.
	bridgeListenTimeout = 10 * time.Second
	// bridgeDialTimeout bounds the server side's dial of the mapping target
	// for one inbound stream.
	bridgeDialTimeout = 10 * time.Second
)

// ErrBridgeNeedsCapability is returned when a mapping targets a bridge device
// that cannot serve it: the device does not declare the capability bit the
// mapping needs (see BridgeCapabilityFor).
var ErrBridgeNeedsCapability = errors.New("bridge device cannot serve this mapping")

// ErrBridgeDeviceNotFound is returned when a mapping names a bridge device that
// does not exist or has been revoked.
var ErrBridgeDeviceNotFound = errors.New("bridge device not found")

// deviceLookupFn resolves a bridge device by its stable ID. A package var so
// tests need no device database; production uses deviceaccess.GetDevice.
// Without an open database no device can be verified, which is reported as
// "not found" rather than crashing on a nil handle.
var (
	deviceLookupMu sync.RWMutex
	deviceLookupFn = func(id string) (deviceaccess.Device, error) {
		if !store.DBReady() {
			return deviceaccess.Device{}, deviceaccess.ErrNotFound
		}
		return deviceaccess.GetDevice(id)
	}
)

// lookupDevice reads the current device lookup under the lock: attach hooks
// (and the async listen path) call it from goroutines other than the test
// that installed the lookup.
func lookupDevice(id string) (deviceaccess.Device, error) {
	deviceLookupMu.RLock()
	fn := deviceLookupFn
	deviceLookupMu.RUnlock()
	return fn(id)
}

// SetDeviceLookupForTest swaps the device lookup and returns a restore func.
func SetDeviceLookupForTest(fn func(string) (deviceaccess.Device, error)) func() {
	deviceLookupMu.Lock()
	prev := deviceLookupFn
	deviceLookupFn = fn
	deviceLookupMu.Unlock()
	return func() {
		deviceLookupMu.Lock()
		deviceLookupFn = prev
		deviceLookupMu.Unlock()
	}
}

// BridgeCapabilityFor returns the device capability bit a bridge mapping of
// this direction and protocol requires:
//   - serial (always reverse + bridge) → serial (the device opens its UART);
//   - forward → tcp_listen (the device listens, the server dials its target);
//   - reverse → tcp_stream (the device dials the target and relays bytes).
func BridgeCapabilityFor(direction, protocol string) string {
	if model.NormalizeProtocol(protocol) == model.ProtoSerial {
		return "serial"
	}
	if model.NormalizeDirection(direction) == model.DirectionForward {
		return "tcp_listen"
	}
	return "tcp_stream"
}

// checkBridgeCapability verifies that the mapping's bridge device exists, is
// not revoked and declares the capability bit this mapping needs.
func checkBridgeCapability(direction, protocol, deviceID string) error {
	need := BridgeCapabilityFor(direction, protocol)
	dev, err := lookupDevice(deviceID)
	if err != nil || dev.Revoked {
		return fmt.Errorf("%w: device %q is unknown or revoked", ErrBridgeDeviceNotFound, deviceID)
	}
	if !dev.HasCapability(need) {
		return fmt.Errorf("%w: device %q lacks the %q capability", ErrBridgeNeedsCapability, deviceID, need)
	}
	return nil
}

// checkBridgeDevice is checkBridgeCapability for a MappingInput (no-op for a
// non-bridge target).
func checkBridgeDevice(in MappingInput) error {
	if !entryBridge(in) {
		return nil
	}
	return checkBridgeCapability(in.Direction, in.Protocol, in.DeviceID)
}

// checkBridgePort is checkBridgeCapability for a stored entry (no-op for a
// non-bridge mapping).
func checkBridgePort(p *model.ForwardedPort) error {
	if !p.IsBridge() {
		return nil
	}
	return checkBridgeCapability(p.Direction, p.Protocol, p.DeviceID)
}

// isBridgeForward reports whether p is a forward mapping carried by a bridge.
func isBridgeForward(p *model.ForwardedPort) bool {
	return p != nil && p.IsBridge() && p.Direction == model.DirectionForward
}

// startBridgeForwardLocked asks the device to listen for a forward bridge
// mapping and records the outcome in p.Active.
//
// The capability check is done here as well (not only at registration): a
// mapping that already exists may outlive a device whose reported capabilities
// changed (e.g. the desktop client connected without tcp_listen). When the
// device cannot listen the command is not sent at all and Active stays false —
// the mapping is visibly not serving, instead of looking alive while nothing
// listens.
//
// The command is sent asynchronously: register / update / enable run under
// r.mu and a device round-trip must never happen there.
func (r *Registry) startBridgeForwardLocked(localPort int, p *model.ForwardedPort) {
	if !isBridgeForward(p) || !p.Enabled {
		return
	}
	deviceID, listenPort := p.DeviceID, p.LocalPort
	if err := checkBridgeCapability(p.Direction, p.Protocol, deviceID); err != nil {
		slog.Warn("bridge forward listen skipped: device cannot serve this mapping",
			slog.Int("local_port", localPort),
			slog.String("device_id", deviceID),
			slog.String("err", err.Error()))
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), bridgeListenTimeout)
		defer cancel()
		res, err := deviceaccess.DefaultBroker().Dispatch(ctx, deviceID, deviceaccess.DeviceCommand{
			Type: "listen", Port: listenPort,
		}, bridgeListenTimeout)
		ok := err == nil && res.OK
		r.mu.Lock()
		cur, exists := r.ports[localPort]
		stillMine := exists && isBridgeForward(cur) && cur.DeviceID == deviceID && cur.Enabled
		if stillMine {
			cur.Active = ok
		}
		r.mu.Unlock()
		if err != nil {
			slog.Warn("bridge forward listen failed",
				slog.Int("local_port", localPort),
				slog.String("device_id", deviceID),
				slog.String("err", err.Error()))
			return
		}
		if !res.OK {
			slog.Warn("bridge refused to listen",
				slog.Int("local_port", localPort),
				slog.String("device_id", deviceID),
				slog.String("error", res.Error))
		}
	}()
}

// stopBridgeForwardLocked marks a forward bridge mapping inactive and tells the
// device to close its listener. Caller holds r.mu.
func (r *Registry) stopBridgeForwardLocked(localPort int, p *model.ForwardedPort) {
	if !isBridgeForward(p) {
		return
	}
	p.Active = false
	deviceID, listenPort := p.DeviceID, p.LocalPort
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), bridgeListenTimeout)
		defer cancel()
		if _, err := deviceaccess.DefaultBroker().Dispatch(ctx, deviceID, deviceaccess.DeviceCommand{
			Type: "unlisten", Port: listenPort,
		}, bridgeListenTimeout); err != nil {
			slog.Debug("bridge forward unlisten failed",
				slog.Int("local_port", localPort),
				slog.String("device_id", deviceID),
				slog.String("err", err.Error()))
		}
	}()
}

// syncBridgeForwardLocked re-issues `listen` for every enabled forward bridge
// mapping of deviceID. Called when the device's session comes online (a bridge
// that reconnected, or a server restart).
func (r *Registry) syncBridgeForwardLocked(deviceID string) {
	for lp, p := range r.ports {
		if isBridgeForward(p) && p.Enabled && p.DeviceID == deviceID {
			r.startBridgeForwardLocked(lp, p)
		}
	}
}

// handleDeviceAttach reacts to a device session coming up or going down:
// forward bridge mappings are (re)confirmed when it connects and marked
// inactive when it goes away.
func (r *Registry) handleDeviceAttach(deviceID string, online bool) {
	r.mu.Lock()
	if online {
		r.syncBridgeForwardLocked(deviceID)
		r.mu.Unlock()
		return
	}
	for _, p := range r.ports {
		if isBridgeForward(p) && p.DeviceID == deviceID {
			p.Active = false
		}
	}
	r.mu.Unlock()
}

// InboundBridgeStream is one stream the device opened for a connection it
// accepted on a forward bridge listener. The server dials the target and pumps
// bytes until either side ends.
//
// Open answering the device's stream_open (device → server) names the
// listening port; the target comes from the stored mapping, never from the
// device.
type InboundBridgeStream struct {
	// DeviceErr carries the reason the stream cannot be served. When set no
	// stream exists: the caller answers the device with OK=false + this text.
	DeviceErr string
	// StreamID / OK is what the caller must send back to the device.
	StreamID string
	OK       bool
	Host     string
	Port     int

	stream   deviceStream
	broker   *deviceaccess.Broker
	streamID string
}

// OpenInboundBridgeStream prepares the server side of a device-initiated stream
// on a forward bridge listener bound to listenPort on deviceID.
func (r *Registry) OpenInboundBridgeStream(deviceID, streamID string, listenPort int) *InboundBridgeStream {
	out := &InboundBridgeStream{StreamID: streamID}
	r.mu.RLock()
	var host string
	var port int
	enabled := false
	found := false
	for _, p := range r.ports {
		if isBridgeForward(p) && p.DeviceID == deviceID && p.LocalPort == listenPort {
			host, port, enabled = p.Host, p.Port, p.Enabled
			found = true
			break
		}
	}
	r.mu.RUnlock()
	if !found {
		out.DeviceErr = "mapping not found for this listening port"
		return out
	}
	if !enabled {
		out.DeviceErr = "mapping is disabled"
		return out
	}
	broker := deviceaccess.DefaultBroker()
	st, err := broker.OpenInboundStream(deviceID, streamID, "", host, port)
	if err != nil {
		out.DeviceErr = err.Error()
		return out
	}
	out.OK = true
	out.Host = host
	out.Port = port
	out.stream = st
	out.broker = broker
	out.streamID = streamID
	return out
}

// Run dials the target and pumps bytes until either side ends. It blocks; call
// it in its own goroutine after the ready frame was delivered.
func (s *InboundBridgeStream) Run() {
	if s.stream == nil {
		return
	}
	targetHost := s.Host
	if targetHost == "" {
		targetHost = bridgeBindHost
	}
	dctx, cancel := context.WithTimeout(context.Background(), bridgeDialTimeout)
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(dctx, "tcp", net.JoinHostPort(targetHost, strconv.Itoa(s.Port)))
	cancel()
	if err != nil {
		slog.Debug("inbound bridge stream dial failed",
			slog.String("stream_id", s.streamID), slog.String("err", err.Error()))
		s.broker.CloseStream(s.streamID)
		return
	}
	defer func() { _ = conn.Close() }()
	defer s.broker.CloseStream(s.streamID)

	ctx, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			chunk, ok := s.stream.Read(ctx)
			if !ok {
				break
			}
			if _, werr := conn.Write(chunk); werr != nil {
				break
			}
			s.broker.GrantStreamCredit(s.streamID, len(chunk))
		}
		cancel2()
		_ = conn.Close()
	}()

	buf := make([]byte, 32*1024)
	for {
		n, rerr := conn.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			if !s.broker.DeliverStreamToDevice(s.streamID, chunk) {
				break
			}
		}
		if rerr != nil {
			break
		}
	}
	cancel2()
	_ = conn.Close()
	wg.Wait()
}
