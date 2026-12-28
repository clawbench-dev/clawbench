package deviceaccess

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// Errors returned by device dispatch.
var (
	// ErrDeviceOffline means the requested device has no live connection.
	ErrDeviceOffline = errors.New("device is not connected")
	// ErrDispatchTimeout means the device did not answer in time.
	ErrDispatchTimeout = errors.New("device did not answer in time")
	// ErrUnsupportedCommand means the device reported it cannot run the command.
	ErrUnsupportedCommand = errors.New("device does not support this command")
)

// DeviceCommand is a server → device request. It is intentionally narrow: a
// probe only carries an already-authorized target endpoint, a scan only
// carries a CIDR that the device itself re-validates against its own NICs,
// list_interfaces only asks the device to enumerate its own NICs, and
// listen/unlisten name the local port of a mapping the server already stored
// (the device binds 127.0.0.1 on that port and reports the outcome).
type DeviceCommand struct {
	ID        string `json:"id"`
	Type      string `json:"type"` // "probe" | "scan" | "list_interfaces" | "listen_ports" | "listen" | "unlisten"
	ServiceID string `json:"service_id,omitempty"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	CIDR      string `json:"cidr,omitempty"`
}

// DeviceResult is a device → server answer for one command.
type DeviceResult struct {
	ID        string          `json:"id"`
	OK        bool            `json:"ok"`
	Reachable bool            `json:"reachable,omitempty"`
	Error     string          `json:"error,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
}

// attachHooks run whenever a device session comes online (Attach) or goes
// away (Detach / Disconnect / session replace). The port registry uses them to
// re-issue "listen" commands to a bridge that reconnected (forward mappings
// whose far end is that bridge) and to mark those listeners inactive when the
// channel dies.
//
// Registered at startup; each registration can be undone with the returned
// remove func (a Registry being torn down must call it).
var (
	attachHooksMu    sync.Mutex
	attachHookNextID int
	attachHooks      = map[int]func(deviceID string, online bool){}
)

// AddAttachHook registers a callback invoked with online=true when a device
// session attaches and online=false when it detaches. Hooks run WITHOUT any
// broker lock held (they may dispatch commands back to the broker).
//
// The returned func unregisters the hook. A long-lived owner that stops (a
// Registry being torn down, tests creating many registries) must call it, or
// the stale hook keeps receiving attach events of every later session.
func AddAttachHook(fn func(deviceID string, online bool)) (remove func()) {
	attachHooksMu.Lock()
	id := attachHookNextID
	attachHookNextID++
	attachHooks[id] = fn
	attachHooksMu.Unlock()
	removed := false
	return func() {
		attachHooksMu.Lock()
		defer attachHooksMu.Unlock()
		if removed {
			return
		}
		removed = true
		delete(attachHooks, id)
	}
}

func notifyAttach(deviceID string, online bool) {
	attachHooksMu.Lock()
	hooks := make([]func(string, bool), 0, len(attachHooks))
	for _, fn := range attachHooks {
		hooks = append(hooks, fn)
	}
	attachHooksMu.Unlock()
	for _, fn := range hooks {
		fn(deviceID, online)
	}
}

// liveSession is one authenticated device connection. Commands are addressed to
// this session only; a newer connection for the same device replaces it and
// any pending command on the old session fails instead of being answered by a
// stale connection.
type liveSession struct {
	deviceID   string
	generation int64
	connSeq    uint64

	send func(DeviceCommand) bool
	// streamSend writes one stream frame (open/data/close) to the same socket.
	// Nil until SetStreamSender is called: a device connection that predates
	// the data plane simply cannot carry streams.
	streamSend StreamSender

	mu      sync.Mutex
	pending map[string]chan DeviceResult
	closed  bool
	done    chan struct{}
}

// SetStreamSender installs the stream-frame sender on this session. Called by
// the device WS handler right after Attach; the sender shares the socket's
// write mutex with the command sender.
func (s *liveSession) SetStreamSender(fn StreamSender) {
	s.mu.Lock()
	s.streamSend = fn
	s.mu.Unlock()
}

// streamSender returns the installed stream sender, or nil.
func (s *liveSession) streamSender() StreamSender {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streamSend
}

// Resolve delivers a device answer to the pending command it belongs to.
func (s *liveSession) Resolve(res DeviceResult) bool {
	s.mu.Lock()
	ch, ok := s.pending[res.ID]
	if ok {
		delete(s.pending, res.ID)
	}
	s.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- res:
	default:
	}
	return true
}

// Done is closed when this session is detached or superseded, so the owning
// transport can close its socket instead of lingering as a zombie.
func (s *liveSession) Done() <-chan struct{} { return s.done }

func (s *liveSession) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	for id, ch := range s.pending {
		delete(s.pending, id)
		close(ch)
	}
	close(s.done)
	s.mu.Unlock()
}

// Broker tracks live device connections by stable device ID. It is the only
// place that knows which connection is allowed to answer a command for a
// device, so commands are never broadcast to "any online client".
type Broker struct {
	mu       sync.Mutex
	sessions map[string]*liveSession
	connSeq  uint64
	now      func() time.Time
	streams  *liveStreams
}

// NewBroker returns an empty device broker.
func NewBroker() *Broker {
	return &Broker{sessions: map[string]*liveSession{}, now: time.Now, streams: newLiveStreams()}
}

var defaultBroker = NewBroker()

// DefaultBroker returns the process-wide broker.
func DefaultBroker() *Broker { return defaultBroker }

// SetDefaultBrokerForTest swaps the process-wide broker and returns a restore
// function.
func SetDefaultBrokerForTest(b *Broker) func() {
	orig := defaultBroker
	defaultBroker = b
	return func() { defaultBroker = orig }
}

// Attach registers a live connection for deviceID. A previous live connection
// for the same device is detached (its pending commands fail). The supplied
// send function writes one command to that connection and reports delivery.
func (b *Broker) Attach(deviceID string, generation int64, send func(DeviceCommand) bool) *liveSession {
	return b.AttachWithStreamSender(deviceID, generation, send, nil)
}

// AttachWithStreamSender is Attach plus the stream-frame sender, installed
// BEFORE the session becomes visible.
//
// Setting the sender after Attach left a window in which IsOnline was true but
// the sender was still nil: a stream requested in that window failed with
// ErrUnsupportedCommand ("device does not support streams") for a device that
// does. Passing it here closes the window.
func (b *Broker) AttachWithStreamSender(deviceID string, generation int64, send func(DeviceCommand) bool, streamSend StreamSender) *liveSession {
	s := &liveSession{
		deviceID:   deviceID,
		generation: generation,
		send:       send,
		streamSend: streamSend,
		pending:    map[string]chan DeviceResult{},
		done:       make(chan struct{}),
	}
	b.mu.Lock()
	b.connSeq++
	s.connSeq = b.connSeq
	if prev, ok := b.sessions[deviceID]; ok {
		prev.close()
	}
	// Drop the superseded connection's streams BEFORE publishing the new
	// session: removing them after would race a stream opened on the new
	// connection in the window between the unlock and removeDevice.
	b.streams.removeDevice(deviceID)
	b.sessions[deviceID] = s
	b.mu.Unlock()
	go notifyAttach(deviceID, true)
	return s
}

// Detach removes s if it is still the current session for its device.
//
// The streams are dropped ONLY when s was the current session: a superseded
// connection's handler runs this defer after the new session has already
// attached, and removing by device ID there would kill the new session's
// live streams.
func (b *Broker) Detach(s *liveSession) {
	if s == nil {
		return
	}
	b.mu.Lock()
	wasCurrent := false
	if cur, ok := b.sessions[s.deviceID]; ok && cur == s {
		delete(b.sessions, s.deviceID)
		wasCurrent = true
	}
	// Removing the streams INSIDE the same critical section is what makes the
	// "only this session's streams" promise hold: unlocking first would let a
	// new Attach + a stream opened on the new session land in between, and the
	// removeDevice below would then kill the NEW session's streams. Lock order
	// is always b.mu -> streams.mu (Attach already nests them the same way).
	if wasCurrent {
		b.streams.removeDevice(s.deviceID)
	}
	b.mu.Unlock()
	s.close()
	if wasCurrent {
		go notifyAttach(s.deviceID, false)
	}
}

// Disconnect closes the live session for deviceID, if any. Used when a device
// is revoked so its command channel dies immediately rather than on next use.
func (b *Broker) Disconnect(deviceID string) {
	b.mu.Lock()
	s, ok := b.sessions[deviceID]
	if ok {
		delete(b.sessions, deviceID)
	}
	// Same critical section as the session removal: a concurrent Attach must
	// not have its new streams dropped by this call.
	b.streams.removeDevice(deviceID)
	b.mu.Unlock()
	if ok {
		s.close()
		go notifyAttach(deviceID, false)
	}
}

// Close shuts the broker down: every live device session is closed (so any
// waiter on Dispatch/OpenStream wakes immediately instead of hanging until the
// HTTP drain timeout) and every open stream ends. Called on server shutdown.
// Idempotent.
func (b *Broker) Close() {
	b.mu.Lock()
	sessions := b.sessions
	b.sessions = map[string]*liveSession{}
	b.streams.removeAll()
	b.mu.Unlock()
	for _, s := range sessions {
		s.close()
	}
}

// IsOnline reports whether deviceID has a live connection.
func (b *Broker) IsOnline(deviceID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	_, ok := b.sessions[deviceID]
	return ok
}

// Session returns the current live session for a device, or nil.
func (b *Broker) Session(deviceID string) *liveSession {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sessions[deviceID]
}

func newCommandID() string {
	id, err := newID()
	if err != nil {
		return "cmd-0"
	}
	return id
}

// Dispatch sends cmd to the live connection of deviceID and waits for that same
// connection to answer, until timeout or ctx cancellation.
func (b *Broker) Dispatch(ctx context.Context, deviceID string, cmd DeviceCommand, timeout time.Duration) (DeviceResult, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	s := b.Session(deviceID)
	if s == nil {
		return DeviceResult{}, ErrDeviceOffline
	}
	if cmd.ID == "" {
		cmd.ID = newCommandID()
	}
	ch := make(chan DeviceResult, 1)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return DeviceResult{}, ErrDeviceOffline
	}
	s.pending[cmd.ID] = ch
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.pending, cmd.ID)
		s.mu.Unlock()
	}()

	if s.send == nil || !s.send(cmd) {
		return DeviceResult{}, ErrDeviceOffline
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res, ok := <-ch:
		if !ok {
			return DeviceResult{}, ErrDeviceOffline
		}
		return res, nil
	case <-timer.C:
		return DeviceResult{}, ErrDispatchTimeout
	case <-s.done:
		return DeviceResult{}, ErrDeviceOffline
	case <-ctx.Done():
		return DeviceResult{}, ctx.Err()
	}
}
