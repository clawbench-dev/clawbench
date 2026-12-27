package portregistry

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/i18n"
	"clawbench/internal/model"
)

// This file is the runtime of a bridge mapping (design §2.3 / §2.4, contract
// §7.4 / §7.5).
//
// A bridge mapping is a reverse mapping whose far end is a registered bridge
// device instead of "this client": the SERVER binds the loopback port itself
// and, for every accepted TCP connection, opens a stream through the device's
// command channel (`deviceaccess.Broker.OpenStream`). Bytes are pumped both
// ways with the broker's credit backpressure.
//
// Two shapes share that one path:
//
//   - TCP target (http / https / ssh): one device stream per TCP connection.
//   - Serial target: a serial port is EXCLUSIVE and opening a real UART toggles
//     DTR (resetting many boards), so only one client may use it at a time and
//     the stream is KEPT OPEN for KeepSecs after the last client disconnects — a
//     new client inside that window re-attaches to the same stream instead of
//     re-opening the port.
//
// When the mapping cannot serve a connection, the server accepts it, writes ONE
// line in the closed error format and closes immediately:
//
//	!CLAWBENCH! {"code":"device_offline","message":"设备不在线"}\n
//
// (a raw TCP port has no other way to say "why"; the prefix is fixed so
// programs recognize it without guessing).

// Bridge mapping bind and pump tuning.
const (
	// bridgeBindHost is the only interface a bridge mapping listens on: the
	// server's own loopback, never the LAN.
	bridgeBindHost = "127.0.0.1"
	// bridgeOpenTimeout bounds the stream_open handshake with the device (the
	// dial itself, not the stream lifetime).
	bridgeOpenTimeout = 10 * time.Second
	// bridgeChunkSize is the TCP read buffer of the client→device pump.
	bridgeChunkSize = 32 * 1024
	// bridgeErrorWriteTimeout bounds writing the one-line error to a client
	// that may already be gone.
	bridgeErrorWriteTimeout = 2 * time.Second
	// serialKeepRingBytes bounds what is kept for the next client while a serial
	// stream is held open with nobody attached. Past it the OLDEST bytes are
	// dropped: the device keeps moving (credit is granted) and the next client
	// gets a bounded tail instead of a stalled port.
	serialKeepRingBytes = 64 * 1024
)

// Closed set of codes carried by the error line (design §6.5). A reader keys on
// the prefix and then on one of these — nothing else is ever emitted.
const (
	bridgeCodeSerialBusy      = "serial_busy"
	bridgeCodeDeviceOffline   = "device_offline"
	bridgeCodeTargetMissing   = "target_missing"
	bridgeCodeMappingDisabled = "mapping_disabled"
	bridgeCodeStreamOverflow  = "stream_overflow"
	bridgeCodeInternal        = "internal"
)

// bridgeErrorPrefix is the fixed, literal start of an error line.
const bridgeErrorPrefix = "!CLAWBENCH! "

// bridgeErrorMessageKeys maps each code to its localized sentence. The message
// follows the server UI language; the code is the stable contract clients key on.
var bridgeErrorMessageKeys = map[string]string{
	bridgeCodeSerialBusy:      "BridgeSerialBusy",
	bridgeCodeDeviceOffline:   "BridgeDeviceOffline",
	bridgeCodeTargetMissing:   "BridgeTargetMissing",
	bridgeCodeMappingDisabled: "BridgeMappingDisabled",
	bridgeCodeStreamOverflow:  "BridgeStreamOverflow",
	bridgeCodeInternal:        "BridgeInternal",
}

// bridgeErrorMessage returns the sentence for code, falling back to the
// internal message for an unknown code (the set is closed, so that is a bug —
// never a value a client should see).
func bridgeErrorMessage(code string) string {
	key, ok := bridgeErrorMessageKeys[code]
	if !ok {
		key = bridgeErrorMessageKeys[bridgeCodeInternal]
	}
	locale := model.Language
	if locale == "" {
		locale = model.DefaultLanguage
	}
	return i18n.T(i18n.LocalizerForLocale(locale), key)
}

// formatBridgeErrorLine renders one error line: the fixed prefix, one line of
// UTF-8 JSON (no newline inside, json.Marshal escapes control characters) and a
// trailing '\n'.
func formatBridgeErrorLine(code, message string) string {
	if _, ok := bridgeErrorMessageKeys[code]; !ok {
		code = bridgeCodeInternal
	}
	if message == "" {
		message = bridgeErrorMessage(code)
	}
	data, err := json.Marshal(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{Code: code, Message: message})
	if err != nil {
		// json.Marshal of two strings cannot fail; keep the format valid anyway.
		data = []byte(`{"code":"internal","message":"internal error"}`)
	}
	return bridgeErrorPrefix + string(data) + "\n"
}

// writeBridgeErrorLine writes the error line for code and flushes it before
// the caller closes the connection.
func writeBridgeErrorLine(conn net.Conn, code string) {
	line := formatBridgeErrorLine(code, "")
	_ = conn.SetWriteDeadline(time.Now().Add(bridgeErrorWriteTimeout))
	_, _ = conn.Write([]byte(line))
}

// bridgeErrorCode maps a stream-open failure onto the closed code set.
func bridgeErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, deviceaccess.ErrDeviceOffline), errors.Is(err, deviceaccess.ErrDispatchTimeout):
		return bridgeCodeDeviceOffline
	case errors.Is(err, deviceaccess.ErrStreamLimit):
		return bridgeCodeStreamOverflow
	case strings.Contains(err.Error(), bridgeCodeSerialBusy):
		// The device refused the dial because another program holds the UART
		// (the connector reports plain text like "serial_busy: /dev/ttyUSB0").
		return bridgeCodeSerialBusy
	default:
		// ErrUnsupportedCommand, ErrStreamRefused, ctx errors: nothing the client
		// can act on.
		return bridgeCodeInternal
	}
}

// deviceStream is the read half of one device stream. `deviceaccess.stream` is
// unexported on purpose (the broker owns its lifecycle); this is the narrow
// interface the pumps need.
type deviceStream interface {
	Read(ctx context.Context) ([]byte, bool)
	ID() string
}

// bridgeConfig is an immutable snapshot of one bridge mapping, taken when its
// listener starts. The listener is torn down whenever the mapping changes, so
// its snapshot is authoritative for its whole lifetime.
type bridgeConfig struct {
	localPort int
	deviceID  string
	protocol  string
	host      string
	port      int
	serial    *model.SerialSpec // non-nil only for a serial target
}

// bridgeConfigFromPort builds the snapshot of a mapping, reporting false when
// the mapping is not served by a bridge listener at all.
func bridgeConfigFromPort(p *model.ForwardedPort) (bridgeConfig, bool) {
	if p == nil || !p.IsBridge() || p.Direction != model.DirectionReverse {
		return bridgeConfig{}, false
	}
	cfg := bridgeConfig{
		localPort: p.LocalPort,
		deviceID:  p.DeviceID,
		protocol:  p.Protocol,
		host:      p.Host,
		port:      p.Port,
	}
	if p.Protocol == model.ProtoSerial && p.Serial != nil {
		spec := *p.Serial
		if spec.USB != nil {
			usb := *spec.USB
			spec.USB = &usb
		}
		spec.Normalize()
		cfg.serial = &spec
		// A serial target has no TCP endpoint of its own.
		cfg.host = ""
		cfg.port = 0
	}
	return cfg, true
}

// equal compares two snapshots (used to keep an unchanged listener instead of
// bouncing it).
func (c bridgeConfig) equal(o bridgeConfig) bool {
	if c.localPort != o.localPort || c.deviceID != o.deviceID || c.protocol != o.protocol ||
		c.host != o.host || c.port != o.port {
		return false
	}
	return serialSpecEqual(c.serial, o.serial)
}

func serialSpecEqual(a, b *model.SerialSpec) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a.Port != b.Port || a.Baud != b.Baud || a.DataBits != b.DataBits ||
		a.Parity != b.Parity || a.StopBits != b.StopBits || a.Flow != b.Flow ||
		a.KeepSecs != b.KeepSecs {
		return false
	}
	if (a.USB == nil) != (b.USB == nil) {
		return false
	}
	if a.USB != nil && *a.USB != *b.USB {
		return false
	}
	return true
}

// targetLabel is the human-readable target for the logs.
func (c bridgeConfig) targetLabel() string {
	if c.serial != nil {
		return c.serial.TargetLabel()
	}
	host := c.host
	if host == "" {
		host = bridgeBindHost
	}
	return model.Endpoint(host, c.port)
}

// streamCommand is the stream_open command sent to the device for this mapping.
func (c bridgeConfig) streamCommand() deviceaccess.StreamCommand {
	cmd := deviceaccess.StreamCommand{
		Protocol: c.protocol,
		Host:     c.host,
		Port:     c.port,
	}
	if c.serial != nil {
		cmd.Protocol = model.ProtoSerial
		cmd.Host = ""
		cmd.Port = 0
		cmd.Params = c.serial.OpenParams()
	}
	return cmd
}

// bridgeLookup returns the CURRENT mapping for a server-side port. When it is
// no longer servable it returns the error code to answer the connection with
// ("" means ok).
type bridgeLookup func(bindPort int) (bridgeConfig, string)

// bridgeManager owns every bridge listener, keyed by the server-side port. It
// has its own lock so no listener operation ever runs under Registry.mu, and
// nothing it calls re-enters Registry while holding it.
type bridgeManager struct {
	mu        sync.Mutex
	listeners map[int]*bridgeListener
}

func newBridgeManager() *bridgeManager {
	return &bridgeManager{listeners: map[int]*bridgeListener{}}
}

// start binds the loopback listener for a bridge mapping. An existing listener
// with an identical snapshot is kept; one with a different snapshot is stopped
// and replaced. The accept loop runs in its own goroutine, so this returns
// without waiting on any connection.
func (m *bridgeManager) start(localPort int, cfg bridgeConfig, lookup bridgeLookup) error {
	m.mu.Lock()
	old := m.listeners[localPort]
	if old != nil && old.cfg.equal(cfg) {
		m.mu.Unlock()
		return nil
	}
	if old != nil {
		delete(m.listeners, localPort)
	}
	m.mu.Unlock()
	if old != nil {
		old.stop()
	}

	ln, err := net.Listen("tcp", net.JoinHostPort(bridgeBindHost, strconv.Itoa(localPort))) //nolint:noctx // loopback bind, no caller context applies
	if err != nil {
		return err
	}
	l := &bridgeListener{cfg: cfg, ln: ln, lookup: lookup}

	m.mu.Lock()
	prev := m.listeners[localPort]
	m.listeners[localPort] = l
	m.mu.Unlock()
	if prev != nil && prev != l {
		prev.stop()
	}

	go l.acceptLoop()
	return nil
}

// stop closes the listener (and any retained serial stream) for localPort.
func (m *bridgeManager) stop(localPort int) {
	m.mu.Lock()
	l, ok := m.listeners[localPort]
	if ok {
		delete(m.listeners, localPort)
	}
	m.mu.Unlock()
	if ok {
		l.stop()
	}
}

// stopAll closes every listener. Used by Registry.Stop.
func (m *bridgeManager) stopAll() {
	m.mu.Lock()
	listeners := m.listeners
	m.listeners = map[int]*bridgeListener{}
	m.mu.Unlock()
	for _, l := range listeners {
		l.stop()
	}
}

// bridgeListener serves one server-bound loopback port.
type bridgeListener struct {
	cfg    bridgeConfig
	ln     net.Listener
	lookup bridgeLookup

	// mu guards the retained serial stream and the closed flag. Never hold it
	// across a client write or a device call.
	mu      sync.Mutex
	closed  bool
	opening bool        // a serial stream open is in flight
	hold    *serialHeld // retained serial stream (nil when none)
}

// isClosed reports whether stop() was called.
func (l *bridgeListener) isClosed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}

// stop closes the listening socket and releases a retained serial stream. It
// never waits for an in-flight connection or open handshake.
func (l *bridgeListener) stop() {
	l.mu.Lock()
	l.closed = true
	hold := l.hold
	l.hold = nil
	l.mu.Unlock()

	_ = l.ln.Close()
	if hold != nil {
		hold.stop()
	}
}

// clearHold drops the retained serial stream once it ended on its own (idle
// timeout or the device closed the stream).
func (l *bridgeListener) clearHold(h *serialHeld) {
	l.mu.Lock()
	if l.hold == h {
		l.hold = nil
	}
	l.mu.Unlock()
}

// acceptLoop accepts connections until the listener is closed.
func (l *bridgeListener) acceptLoop() {
	for {
		conn, err := l.ln.Accept()
		if err != nil {
			if l.isClosed() || errors.Is(err, net.ErrClosed) {
				return
			}
			slog.Warn("bridge listener accept failed",
				slog.Int("local_port", l.cfg.localPort),
				slog.String("err", err.Error()))
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go l.handleConn(conn)
	}
}

// handleConn serves one accepted TCP connection.
func (l *bridgeListener) handleConn(conn net.Conn) {
	// Take a fresh snapshot: the mapping may have been deleted or disabled while
	// the connection sat in the backlog (the listener is torn down on those, but
	// a connection accepted in the same instant must still be refused correctly).
	cfg, code := l.lookup(l.cfg.localPort)
	if code != "" {
		writeBridgeErrorLine(conn, code)
		_ = conn.Close()
		return
	}
	if cfg.serial != nil {
		l.handleSerialConn(conn, cfg)
		return
	}
	serveBridgeTCPConn(conn, cfg)
}

// serveBridgeTCPConn pushes one TCP connection to the mapping's bridge device
// and pumps until either side ends.
func serveBridgeTCPConn(conn net.Conn, cfg bridgeConfig) {
	defer func() { _ = conn.Close() }()

	broker := deviceaccess.DefaultBroker()
	if !broker.IsOnline(cfg.deviceID) {
		writeBridgeErrorLine(conn, bridgeCodeDeviceOffline)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st, err := broker.OpenStream(ctx, cfg.deviceID, cfg.streamCommand(), bridgeOpenTimeout)
	if err != nil {
		code := bridgeErrorCode(err)
		slog.Warn("bridge stream open failed",
			slog.Int("local_port", cfg.localPort),
			slog.String("device_id", cfg.deviceID),
			slog.String("code", code),
			slog.String("err", err.Error()))
		writeBridgeErrorLine(conn, code)
		return
	}
	defer broker.CloseStream(st.ID())

	pumpBridgeStream(conn, st, broker)
}

// pumpBridgeStream relays bytes between the TCP connection and the device
// stream. Either side ending tears down both; no goroutine outlives the call.
// The caller closes the device stream.
func pumpBridgeStream(conn net.Conn, st deviceStream, broker *deviceaccess.Broker) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		buf := make([]byte, bridgeChunkSize)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				// Copy: the broker frames data through the session's sender and
				// must not see buf change under it.
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				if !broker.DeliverStreamToDevice(st.ID(), chunk) {
					break
				}
			}
			if err != nil {
				break
			}
		}
		// The client ended: unblock the device→client loop.
		cancel()
		_ = conn.Close()
	}()

	for {
		chunk, ok := st.Read(ctx)
		if !ok {
			break
		}
		if _, err := conn.Write(chunk); err != nil {
			break
		}
		broker.GrantStreamCredit(st.ID(), len(chunk))
	}

	// Device ended (or the client did): stop the reader goroutine and wait for
	// it — conn.Close makes its pending Read return.
	cancel()
	_ = conn.Close()
	wg.Wait()
}

// ---------- serial mappings ----------

// handleSerialConn serves one TCP connection on a serial mapping: at most one
// client at a time, and the device stream outlives the client by KeepSecs.
func (l *bridgeListener) handleSerialConn(conn net.Conn, cfg bridgeConfig) {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = conn.Close()
		return
	}
	if hold := l.hold; hold != nil {
		if hold.attach(conn) {
			l.mu.Unlock()
			go hold.pumpClient(conn)
			return
		}
		// The port is in use (or the held stream is on its way out): a serial
		// port is exclusive, so refuse rather than queue.
		l.mu.Unlock()
		writeBridgeErrorLine(conn, bridgeCodeSerialBusy)
		_ = conn.Close()
		return
	}
	if l.opening {
		// Another connection is already opening the port: it owns it.
		l.mu.Unlock()
		writeBridgeErrorLine(conn, bridgeCodeSerialBusy)
		_ = conn.Close()
		return
	}
	l.opening = true
	l.mu.Unlock()

	hold, code := openSerialHold(l, cfg)

	l.mu.Lock()
	l.opening = false
	if l.closed {
		l.mu.Unlock()
		if hold != nil {
			hold.stop()
		}
		_ = conn.Close()
		return
	}
	if code != "" {
		l.mu.Unlock()
		writeBridgeErrorLine(conn, code)
		_ = conn.Close()
		return
	}
	l.hold = hold
	l.mu.Unlock()

	hold.start()
	if !hold.attach(conn) {
		// Cannot happen for a fresh hold; refuse rather than hang the client.
		hold.stop()
		writeBridgeErrorLine(conn, bridgeCodeSerialBusy)
		_ = conn.Close()
		return
	}
	go hold.pumpClient(conn)
}

// openSerialHold opens the device stream for a serial mapping. It runs without
// any listener lock held: the handshake waits on the device (up to
// bridgeOpenTimeout).
func openSerialHold(owner *bridgeListener, cfg bridgeConfig) (*serialHeld, string) {
	broker := deviceaccess.DefaultBroker()
	if !broker.IsOnline(cfg.deviceID) {
		return nil, bridgeCodeDeviceOffline
	}
	ctx, cancel := context.WithTimeout(context.Background(), bridgeOpenTimeout)
	defer cancel()

	st, err := broker.OpenStream(ctx, cfg.deviceID, cfg.streamCommand(), bridgeOpenTimeout)
	if err != nil {
		code := bridgeErrorCode(err)
		slog.Warn("bridge serial stream open failed",
			slog.Int("local_port", cfg.localPort),
			slog.String("device_id", cfg.deviceID),
			slog.String("code", code),
			slog.String("err", err.Error()))
		return nil, code
	}
	keep := model.DefaultSerialKeepSecs
	if cfg.serial != nil {
		keep = cfg.serial.EffectiveKeepSecs()
	}
	return newSerialHeld(owner, st, broker, keep), ""
}

// serialHeld is ONE serial device stream kept open across client disconnects.
//
// The controller goroutine (`run`) is the only reader of the ring buffer and
// the only writer to the attached client; attach/detach from connection
// goroutines only swap the client under `mu`. Nothing holds `mu` across a
// write or a device call.
type serialHeld struct {
	stream   deviceStream
	broker   *deviceaccess.Broker
	keepSecs int

	// chunks is fed by the reader goroutine (device → controller).
	chunks chan []byte
	// wake tells the controller a client just attached (flush the ring buffer).
	wake chan struct{}
	// idleC fires when the keep-open timer elapses with nobody attached.
	idleC chan struct{}
	// endCh asks the controller to stop reading/writing the stream.
	endCh chan struct{}

	ring *byteRing

	mu     sync.Mutex
	client net.Conn
	timer  *time.Timer
	closed bool

	owner    *bridgeListener
	tearOnce sync.Once
}

func newSerialHeld(owner *bridgeListener, st deviceStream, broker *deviceaccess.Broker, keepSecs int) *serialHeld {
	if keepSecs <= 0 {
		keepSecs = model.DefaultSerialKeepSecs
	}
	return &serialHeld{
		owner:    owner,
		stream:   st,
		broker:   broker,
		keepSecs: keepSecs,
		chunks:   make(chan []byte, 16),
		wake:     make(chan struct{}, 1),
		idleC:    make(chan struct{}, 1),
		endCh:    make(chan struct{}),
		ring:     &byteRing{max: serialKeepRingBytes},
	}
}

// start launches the device reader and the controller.
func (h *serialHeld) start() {
	go h.runReader()
	go h.run()
}

// runReader drains the device stream into the chunks channel. Granting credit
// happens in the controller (after the chunk is stored or delivered), so a slow
// client cannot make the device send without bound.
func (h *serialHeld) runReader() {
	defer close(h.chunks)
	for {
		// The read unblocks when the stream ends: the device closed it, the
		// session died, or teardown CloseStream'd it.
		chunk, ok := h.stream.Read(context.Background())
		if !ok {
			return
		}
		select {
		case h.chunks <- chunk:
		case <-h.endCh:
			return
		}
	}
}

// run is the single owner of the retained stream's buffer and client writes.
func (h *serialHeld) run() {
	defer h.teardown()
	for {
		select {
		case chunk, ok := <-h.chunks:
			if !ok {
				// The device closed the stream (or its session died).
				return
			}
			h.broker.GrantStreamCredit(h.stream.ID(), len(chunk))
			if !h.writeClient(chunk) {
				// Nobody attached, or the client just went away: keep the bytes
				// for the next client (oldest dropped past the cap).
				h.ring.push(chunk)
			}
		case <-h.wake:
			h.flushRing()
		case <-h.idleC:
			h.mu.Lock()
			idle := !h.closed && h.client == nil
			h.mu.Unlock()
			if idle {
				slog.Info("serial keep window elapsed, closing stream",
					slog.Int("keep_secs", h.keepSecs))
				return
			}
		case <-h.endCh:
			return
		}
	}
}

// attach hands a new client to the retained stream. It reports false when the
// port is in use or the held stream is already ending.
func (h *serialHeld) attach(conn net.Conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.client != nil {
		return false
	}
	h.client = conn
	if h.timer != nil {
		h.timer.Stop()
		h.timer = nil
	}
	select {
	case h.wake <- struct{}{}:
	default:
	}
	return true
}

// detach drops conn (if it is the attached one) and starts the keep-open timer.
// The device stream stays open: a new client inside the window reuses it.
func (h *serialHeld) detach(conn net.Conn) {
	h.mu.Lock()
	if h.client != conn {
		h.mu.Unlock()
		return
	}
	h.client = nil
	if !h.closed && h.timer == nil {
		h.timer = time.AfterFunc(time.Duration(h.keepSecs)*time.Second, func() {
			select {
			case h.idleC <- struct{}{}:
			default:
			}
		})
	}
	h.mu.Unlock()
	_ = conn.Close()
}

// writeClient writes b to the attached client. It reports false when there is
// no client or the write failed (in which case the client is detached first).
func (h *serialHeld) writeClient(b []byte) bool {
	h.mu.Lock()
	c := h.client
	closed := h.closed
	h.mu.Unlock()
	if closed || c == nil {
		return false
	}
	if _, err := c.Write(b); err != nil {
		h.detach(c)
		return false
	}
	return true
}

// flushRing hands the bytes buffered while nobody was attached to the client
// that just connected.
func (h *serialHeld) flushRing() {
	pending := h.ring.drain()
	if len(pending) == 0 {
		return
	}
	if !h.writeClient(pending) {
		h.ring.push(pending)
	}
}

// pumpClient moves bytes from the attached TCP client into the device stream.
// When the client goes away only the client is dropped — the stream is kept
// (detach starts the keep timer).
func (h *serialHeld) pumpClient(conn net.Conn) {
	defer h.detach(conn)
	buf := make([]byte, bridgeChunkSize)
	for {
		n, err := conn.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			if !h.broker.DeliverStreamToDevice(h.stream.ID(), chunk) {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// stop ends the hold from outside the controller (mapping disabled / deleted /
// registry stopping): the device stream is closed and the attached client (if
// any) is disconnected.
func (h *serialHeld) stop() {
	h.teardown()
}

// teardown closes the stream exactly once: client off, reader cancelled,
// stream closed, and the listener forgets the hold.
func (h *serialHeld) teardown() {
	h.tearOnce.Do(func() {
		h.mu.Lock()
		h.closed = true
		if h.timer != nil {
			h.timer.Stop()
			h.timer = nil
		}
		client := h.client
		h.client = nil
		h.mu.Unlock()

		close(h.endCh)
		if client != nil {
			_ = client.Close()
		}
		h.broker.CloseStream(h.stream.ID())
		if h.owner != nil {
			h.owner.clearHold(h)
		}
	})
}

// byteRing keeps the most recent max bytes of a byte stream, dropping the
// oldest when full.
type byteRing struct {
	buf []byte
	max int
}

func (r *byteRing) push(b []byte) {
	if r.max <= 0 || len(b) == 0 {
		return
	}
	if len(b) >= r.max {
		r.buf = append(r.buf[:0], b[len(b)-r.max:]...)
		return
	}
	r.buf = append(r.buf, b...)
	if excess := len(r.buf) - r.max; excess > 0 {
		copy(r.buf, r.buf[excess:])
		r.buf = r.buf[:r.max]
	}
}

// drain returns everything buffered (in order) and empties the ring.
func (r *byteRing) drain() []byte {
	if len(r.buf) == 0 {
		return nil
	}
	out := make([]byte, len(r.buf))
	copy(out, r.buf)
	r.buf = r.buf[:0]
	return out
}

// len reports the number of buffered bytes (tests / diagnostics).
func (r *byteRing) len() int { return len(r.buf) }

// ---------- Registry wiring ----------

// lookupBridgeConfig is the live view a bridge listener consults for each
// accepted connection. It only reads Registry state (RLock), which is why
// listeners may call it freely — nothing here waits on a listener.
func (r *Registry) lookupBridgeConfig(bindPort int) (bridgeConfig, string) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	p, ok := r.ports[bindPort]
	if !ok {
		return bridgeConfig{}, bridgeCodeTargetMissing
	}
	if !p.Enabled {
		return bridgeConfig{}, bridgeCodeMappingDisabled
	}
	cfg, ok := bridgeConfigFromPort(p)
	if !ok {
		return bridgeConfig{}, bridgeCodeTargetMissing
	}
	return cfg, ""
}

// startBridgeLocked starts (or keeps) the loopback listener of a bridge mapping
// and mirrors the outcome into p.Active. A mapping that is not a bridge, or is
// disabled, is left alone. The caller holds r.mu; nothing here blocks on a
// connection or on the device.
func (r *Registry) startBridgeLocked(localPort int, p *model.ForwardedPort) {
	cfg, ok := bridgeConfigFromPort(p)
	if !ok || !p.Enabled {
		return
	}
	// A bridge mapping can only be served by a device that declares the bit its
	// direction needs (tcp_stream for a reverse target, serial for a UART).
	// Registration checks this too; re-checking here covers mappings restored
	// from the database and devices whose reported capabilities changed.
	if err := checkBridgePort(p); err != nil {
		slog.Warn("bridge mapping listener skipped: device cannot serve it",
			slog.Int("local_port", localPort),
			slog.String("device_id", cfg.deviceID),
			slog.String("err", err.Error()))
		p.Active = false
		return
	}
	if r.bridge == nil {
		r.bridge = newBridgeManager()
	}
	if err := r.bridge.start(localPort, cfg, r.lookupBridgeConfig); err != nil {
		slog.Warn("bridge mapping listener failed to start",
			slog.Int("local_port", localPort),
			slog.String("device_id", cfg.deviceID),
			slog.String("err", err.Error()))
		p.Active = false
		return
	}
	p.Active = true
	slog.Info("bridge mapping listening on loopback",
		slog.Int("local_port", localPort),
		slog.String("device_id", cfg.deviceID),
		slog.String("protocol", cfg.protocol),
		slog.String("target", cfg.targetLabel()),
	)
}

// stopBridgeLocked tears down the loopback listener of a bridge mapping and
// clears its Active flag. Non-bridge mappings are untouched. Caller holds r.mu.
func (r *Registry) stopBridgeLocked(localPort int) {
	if p, ok := r.ports[localPort]; ok && p.IsBridge() {
		p.Active = false
	}
	if r.bridge != nil {
		r.bridge.stop(localPort)
	}
}

// syncBridgeLocked starts a listener for every enabled bridge mapping. Used
// after restoring persisted mappings from the database. Caller holds r.mu.
func (r *Registry) syncBridgeLocked() {
	for lp, p := range r.ports {
		if !p.Enabled {
			continue
		}
		if _, ok := bridgeConfigFromPort(p); ok {
			r.startBridgeLocked(lp, p)
		}
	}
}

// stopAllBridges closes every bridge listener (serial holds included).
func (r *Registry) stopAllBridges() {
	r.mu.Lock()
	mgr := r.bridge
	for _, p := range r.ports {
		if p.IsBridge() {
			p.Active = false
		}
	}
	r.mu.Unlock()
	if mgr != nil {
		mgr.stopAll()
	}
}

// bridgeListenerForTest returns the listener bound on localPort (tests).
func (r *Registry) bridgeListenerForTest(localPort int) net.Listener {
	r.mu.RLock()
	mgr := r.bridge
	r.mu.RUnlock()
	if mgr == nil {
		return nil
	}
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	if l, ok := mgr.listeners[localPort]; ok {
		return l.ln
	}
	return nil
}
