package portregistry

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/model"
	"clawbench/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------- harness ----------

// fakeBridgeDevice stands in for a bridge client's device channel: it answers
// stream_open like the connector does, records every stream frame the server
// sent, and hands pushed bytes to the test over dataCh.
type fakeBridgeDevice struct {
	deviceID string

	mu        sync.Mutex
	frames    []deviceaccess.StreamFrame
	resolve   func(deviceaccess.DeviceResult) bool
	refuse    bool
	refuseErr string
	dataCh    chan []byte
}

func attachFakeBridgeDevice(t *testing.T, broker *deviceaccess.Broker, deviceID string) *fakeBridgeDevice {
	t.Helper()
	d := &fakeBridgeDevice{deviceID: deviceID, dataCh: make(chan []byte, 32)}
	session := broker.AttachWithStreamSender(deviceID, 1,
		func(deviceaccess.DeviceCommand) bool { return true },
		func(f deviceaccess.StreamFrame) bool { return d.onFrame(f) },
	)
	d.mu.Lock()
	d.resolve = session.Resolve
	d.mu.Unlock()
	t.Cleanup(func() { broker.Detach(session) })
	return d
}

// refuseOpen makes the device answer stream_open with ok=false and err.
func (d *fakeBridgeDevice) refuseOpen(err string) {
	d.mu.Lock()
	d.refuse = true
	d.refuseErr = err
	d.mu.Unlock()
}

func (d *fakeBridgeDevice) onFrame(f deviceaccess.StreamFrame) bool {
	d.mu.Lock()
	d.frames = append(d.frames, f)
	resolve := d.resolve
	refuse := d.refuse
	refuseErr := d.refuseErr
	d.mu.Unlock()

	switch f.Kind {
	case "open":
		go func() {
			if refuse {
				resolve(deviceaccess.DeviceResult{ID: f.StreamID, OK: false, Error: refuseErr})
				return
			}
			resolve(deviceaccess.DeviceResult{ID: f.StreamID, OK: true})
		}()
	case "data":
		select {
		case d.dataCh <- f.Data:
		default:
		}
	}
	return true
}

func (d *fakeBridgeDevice) framesOfKind(kind string) []deviceaccess.StreamFrame {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []deviceaccess.StreamFrame
	for _, f := range d.frames {
		if f.Kind == kind {
			out = append(out, f)
		}
	}
	return out
}

// waitFor polls cond until it holds or the timeout expires.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// newBridgeTestRegistry builds a registry wired to a fresh fake broker.
func newBridgeTestRegistry(t *testing.T) (*Registry, *deviceaccess.Broker) {
	t.Helper()
	broker := deviceaccess.NewBroker()
	restore := deviceaccess.SetDefaultBrokerForTest(broker)
	r := newTestRegistry(t)
	t.Cleanup(func() {
		r.Stop()
		restore()
	})
	return r, broker
}

func bridgeAddr(localPort int) string {
	return fmt.Sprintf("127.0.0.1:%d", localPort)
}

func dialBridge(t *testing.T, localPort int) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", bridgeAddr(localPort), 2*time.Second)
	require.NoError(t, err, "dial the bridge listener on %d", localPort)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// readLine reads one '\n'-terminated line (the error line) with a deadline.
func readLine(t *testing.T, conn net.Conn) string {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil && line == "" {
		t.Fatalf("read error line: %v", err)
	}
	_ = conn.SetReadDeadline(time.Time{})
	return line
}

// readExactly reads n bytes from conn with a deadline.
func readExactly(t *testing.T, conn net.Conn, n int) string {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, n)
	_, err := io.ReadFull(conn, buf)
	require.NoError(t, err, "read %d bytes from bridge port", n)
	_ = conn.SetReadDeadline(time.Time{})
	return string(buf)
}

// assertClosed reports whether the peer closed conn (EOF / reset) promptly.
func assertClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	one := make([]byte, 1)
	_, err := conn.Read(one)
	_ = conn.SetReadDeadline(time.Time{})
	require.Error(t, err, "connection must be closed after the error line")
	assert.False(t, isTimeout(err), "expected the peer to close, got a read timeout")
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func registerTCPBridge(t *testing.T, r *Registry, deviceID string, targetPort int) int {
	t.Helper()
	localPort, err := r.RegisterMapping(MappingInput{
		Port: targetPort, Host: "192.168.1.50", Name: "bridge-tcp", Protocol: "tcp",
		Direction: model.DirectionReverse, TargetKind: model.TargetKindBridge, DeviceID: deviceID,
	})
	require.NoError(t, err)
	return localPort
}

func registerSerialBridge(t *testing.T, r *Registry, deviceID string, keepSecs int) int {
	t.Helper()
	localPort, err := r.RegisterMapping(MappingInput{
		Name: "uart0", Protocol: "serial", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: deviceID,
		Serial: &model.SerialSpec{Port: "/dev/ttyUSB0", KeepSecs: keepSecs},
	})
	require.NoError(t, err)
	return localPort
}

// ---------- error line ----------

// TestBridgeErrorLine_ExactFormat pins the fixed shape: the literal prefix, one
// line of JSON, a trailing newline — nothing else.
func TestBridgeErrorLine_ExactFormat(t *testing.T) {
	cases := []struct {
		code string
		want string
	}{
		{bridgeCodeSerialBusy, "!CLAWBENCH! {\"code\":\"serial_busy\",\"message\":\"串口被占用\"}\n"},
		{bridgeCodeDeviceOffline, "!CLAWBENCH! {\"code\":\"device_offline\",\"message\":\"设备不在线\"}\n"},
		{bridgeCodeTargetMissing, "!CLAWBENCH! {\"code\":\"target_missing\",\"message\":\"目标不存在\"}\n"},
		{bridgeCodeMappingDisabled, "!CLAWBENCH! {\"code\":\"mapping_disabled\",\"message\":\"映射已停用\"}\n"},
		{bridgeCodeStreamOverflow, "!CLAWBENCH! {\"code\":\"stream_overflow\",\"message\":\"并发流过多\"}\n"},
		{bridgeCodeInternal, "!CLAWBENCH! {\"code\":\"internal\",\"message\":\"内部错误\"}\n"},
	}
	for _, tc := range cases {
		got := formatBridgeErrorLine(tc.code, "")
		assert.Equal(t, tc.want, got, "error line for %s", tc.code)
		// One line, ends with '\n', prefix is literal, JSON round-trips.
		assert.Equal(t, 1, strings.Count(got, "\n"), "must be exactly one line")
		assert.True(t, strings.HasSuffix(got, "\n"))
		assert.True(t, strings.HasPrefix(got, "!CLAWBENCH! "))
		payload := strings.TrimSuffix(strings.TrimPrefix(got, "!CLAWBENCH! "), "\n")
		var decoded struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal([]byte(payload), &decoded))
		assert.Equal(t, tc.code, decoded.Code)
		assert.NotEmpty(t, decoded.Message)
	}
}

// TestBridgeErrorLine_UnknownCodeFallsBackInternal: the code set is closed, so
// an unknown code never leaks through — it becomes "internal".
func TestBridgeErrorLine_UnknownCodeFallsBackInternal(t *testing.T) {
	got := formatBridgeErrorLine("nope", "")
	assert.Equal(t, "!CLAWBENCH! {\"code\":\"internal\",\"message\":\"内部错误\"}\n", got)
}

// TestBridgeErrorLine_ExplicitMessageIsEscaped: an explicit sentence still
// yields a single JSON line.
func TestBridgeErrorLine_ExplicitMessageIsEscaped(t *testing.T) {
	got := formatBridgeErrorLine(bridgeCodeInternal, "bad \"thing\"\nhere")
	assert.Equal(t, 1, strings.Count(got, "\n"), "inner newline must be escaped, not emitted")
	assert.True(t, strings.HasSuffix(got, "\n"))
}

// TestBridgeErrorCode_Classification pins the stream-open failure → code map.
func TestBridgeErrorCode_Classification(t *testing.T) {
	assert.Equal(t, bridgeCodeDeviceOffline, bridgeErrorCode(deviceaccess.ErrDeviceOffline))
	assert.Equal(t, bridgeCodeDeviceOffline, bridgeErrorCode(fmt.Errorf("open: %w", deviceaccess.ErrDispatchTimeout)))
	assert.Equal(t, bridgeCodeStreamOverflow, bridgeErrorCode(deviceaccess.ErrStreamLimit))
	assert.Equal(t, bridgeCodeSerialBusy, bridgeErrorCode(fmt.Errorf("serial_busy: /dev/ttyUSB0")))
	assert.Equal(t, bridgeCodeInternal, bridgeErrorCode(deviceaccess.ErrUnsupportedCommand))
	assert.Equal(t, bridgeCodeInternal, bridgeErrorCode(deviceaccess.ErrStreamRefused))
	assert.Equal(t, bridgeCodeInternal, bridgeErrorCode(fmt.Errorf("boom")))
	assert.Equal(t, "", bridgeErrorCode(nil))
}

// ---------- listener lifecycle ----------

// TestBridgeMapping_BindsLoopbackOnly: the server binds 127.0.0.1:<localPort>
// itself, marks the mapping Active, and never touches a reverse proxy.
func TestBridgeMapping_BindsLoopbackOnly(t *testing.T) {
	r, _ := newBridgeTestRegistry(t)
	localPort := registerTCPBridge(t, r, "dev-1", 8080)

	ln := r.bridgeListenerForTest(localPort)
	require.NotNil(t, ln, "a bridge mapping must own a server-side listener")
	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok)
	assert.True(t, addr.IP.Equal(net.ParseIP("127.0.0.1")), "must bind loopback only, got %s", addr.IP)
	assert.Equal(t, localPort, addr.Port)

	p := findPort(r, localPort)
	require.NotNil(t, p)
	assert.True(t, p.Active, "a bound bridge listener marks the mapping active")
	assert.False(t, r.HasReverseProxy(localPort), "a bridge mapping must not start a reverse proxy")
}

// TestBridgeMapping_OfflineDeviceWritesErrorLine: the device is offline, so an
// accepted connection gets the exact one-line error and is closed.
func TestBridgeMapping_OfflineDeviceWritesErrorLine(t *testing.T) {
	r, _ := newBridgeTestRegistry(t)
	localPort := registerTCPBridge(t, r, "ghost", 8080)

	conn := dialBridge(t, localPort)
	line := readLine(t, conn)
	assert.Equal(t, "!CLAWBENCH! {\"code\":\"device_offline\",\"message\":\"设备不在线\"}\n", line)
	assertClosed(t, conn)
}

// TestBridgeMapping_SerialOfflineDeviceWritesErrorLine: same for a serial
// mapping whose bridge is offline.
func TestBridgeMapping_SerialOfflineDeviceWritesErrorLine(t *testing.T) {
	r, _ := newBridgeTestRegistry(t)
	localPort := registerSerialBridge(t, r, "ghost", 1)

	conn := dialBridge(t, localPort)
	line := readLine(t, conn)
	assert.Equal(t, "!CLAWBENCH! {\"code\":\"device_offline\",\"message\":\"设备不在线\"}\n", line)
	assertClosed(t, conn)
}

// TestBridgeMapping_DisableAndEnable: disabling closes the listener (dial is
// refused, Active=false); enabling binds it again.
func TestBridgeMapping_DisableAndEnable(t *testing.T) {
	r, _ := newBridgeTestRegistry(t)
	localPort := registerTCPBridge(t, r, "ghost", 8080)

	require.NoError(t, r.SetPortEnabled(localPort, false))
	assert.False(t, findPort(r, localPort).Active, "a disabled bridge mapping is inactive")
	assert.Nil(t, r.bridgeListenerForTest(localPort), "a disabled bridge mapping has no listener")
	conn, err := net.DialTimeout("tcp", bridgeAddr(localPort), 500*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatal("dial must be refused when the bridge mapping is disabled")
	}

	require.NoError(t, r.SetPortEnabled(localPort, true))
	assert.True(t, findPort(r, localPort).Active, "re-enabling binds the port again")
	assert.NotNil(t, r.bridgeListenerForTest(localPort))

	// The port serves again: accepted and answered (device is offline).
	c2 := dialBridge(t, localPort)
	assert.Equal(t, "!CLAWBENCH! {\"code\":\"device_offline\",\"message\":\"设备不在线\"}\n", readLine(t, c2))
}

// TestBridgeMapping_DisableDropsSerialHold: disabling a serial mapping must
// close the retained stream, not leave the UART open.
func TestBridgeMapping_DisableDropsSerialHold(t *testing.T) {
	r, broker := newBridgeTestRegistry(t)
	dev := attachFakeBridgeDevice(t, broker, "dev-1")
	localPort := registerSerialBridge(t, r, "dev-1", 30)

	conn := dialBridge(t, localPort)
	waitFor(t, 2*time.Second, "serial stream open", func() bool { return len(dev.framesOfKind("open")) == 1 })
	require.Equal(t, 1, broker.ActiveStreams())

	require.NoError(t, r.SetPortEnabled(localPort, false))
	_ = conn.Close()
	waitFor(t, 2*time.Second, "serial stream closed on disable", func() bool { return broker.ActiveStreams() == 0 })
	assert.NotEmpty(t, dev.framesOfKind("close"), "the device must be told to close the stream")
}

// TestBridgeMapping_UnregisterClosesListener: deleting the mapping closes the
// loopback listener.
func TestBridgeMapping_UnregisterClosesListener(t *testing.T) {
	r, _ := newBridgeTestRegistry(t)
	localPort := registerTCPBridge(t, r, "ghost", 8080)

	require.NoError(t, r.UnregisterPort(localPort))
	assert.Nil(t, r.bridgeListenerForTest(localPort))
	conn, err := net.DialTimeout("tcp", bridgeAddr(localPort), 500*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		t.Fatal("dial must fail after the mapping was unregistered")
	}
}

// TestBridgeMapping_StopClosesListener: Registry.Stop closes the listener and
// releases a retained serial stream.
func TestBridgeMapping_StopClosesListener(t *testing.T) {
	r, broker := newBridgeTestRegistry(t)
	dev := attachFakeBridgeDevice(t, broker, "dev-1")
	localPort := registerSerialBridge(t, r, "dev-1", 30)

	conn := dialBridge(t, localPort)
	waitFor(t, 2*time.Second, "serial stream open", func() bool { return len(dev.framesOfKind("open")) == 1 })
	_ = conn.Close()

	r.Stop()
	waitFor(t, 2*time.Second, "stream closed on Stop", func() bool { return broker.ActiveStreams() == 0 })
	assert.Nil(t, r.bridgeListenerForTest(localPort))
	_, err := net.DialTimeout("tcp", bridgeAddr(localPort), 500*time.Millisecond)
	if err == nil {
		t.Fatal("dial must fail after Stop")
	}
}

// TestBridgeMapping_SetReverseBoundIgnored: a bridge mapping's Active flag is
// driven by its own listener — a tunnel client binding/unbinding the same port
// number must not flip it.
func TestBridgeMapping_SetReverseBoundIgnored(t *testing.T) {
	r, _ := newBridgeTestRegistry(t)
	localPort := registerTCPBridge(t, r, "dev-1", 8080)
	require.True(t, findPort(r, localPort).Active)

	r.SetReverseBound(localPort, false)
	assert.True(t, findPort(r, localPort).Active, "SetReverseBound(false) must not clear a bridge mapping's Active")

	require.NoError(t, r.SetPortEnabled(localPort, false))
	assert.False(t, findPort(r, localPort).Active)
	r.SetReverseBound(localPort, true)
	assert.False(t, findPort(r, localPort).Active, "SetReverseBound(true) must not mark a disabled bridge mapping active")
}

// TestBridgeMapping_UpdateRestartsListener: changing the target (and the
// bridge device) tears the old listener down and starts one for the new target
// on the SAME server port.
func TestBridgeMapping_UpdateRestartsListener(t *testing.T) {
	r, broker := newBridgeTestRegistry(t)
	dev := attachFakeBridgeDevice(t, broker, "dev-1")
	dev2 := attachFakeBridgeDevice(t, broker, "dev-2")
	localPort := registerTCPBridge(t, r, "dev-1", 2211)

	// First connection opens a stream to the original target.
	c1 := dialBridge(t, localPort)
	waitFor(t, 2*time.Second, "first stream open", func() bool { return len(dev.framesOfKind("open")) == 1 })
	open := dev.framesOfKind("open")[0]
	assert.Equal(t, 2211, open.Port)
	assert.Equal(t, "192.168.1.50", open.Host)
	_ = c1.Close()

	require.NoError(t, r.UpdateMapping(localPort, MappingInput{
		Port: 2222, Host: "192.168.1.51", Name: "bridge-moved", Protocol: "tcp",
		Direction: model.DirectionReverse, TargetKind: model.TargetKindBridge, DeviceID: "dev-2",
	}))
	assert.True(t, findPort(r, localPort).Active, "the updated bridge mapping listens again")
	assert.NotNil(t, r.bridgeListenerForTest(localPort), "the server port must not move on update")

	waitFor(t, 2*time.Second, "stream from the old listener closed", func() bool { return broker.ActiveStreams() == 0 })

	c2 := dialBridge(t, localPort)
	waitFor(t, 2*time.Second, "second stream open", func() bool { return len(dev2.framesOfKind("open")) == 1 })
	second := dev2.framesOfKind("open")[0]
	assert.Equal(t, 2222, second.Port, "the new target port must be pushed to the device")
	assert.Equal(t, "192.168.1.51", second.Host)
	assert.Equal(t, "tcp", second.Protocol)
	assert.Equal(t, 1, len(dev.framesOfKind("open")), "the old device must not be dialed again")
	_ = c2.Close()
}

// TestBridgeMapping_UpdateFromTCPToSerial: re-pointing a bridge mapping at a
// serial port switches the listener to the serial rules (one client at a time).
func TestBridgeMapping_UpdateFromTCPToSerial(t *testing.T) {
	r, broker := newBridgeTestRegistry(t)
	dev := attachFakeBridgeDevice(t, broker, "dev-1")
	localPort := registerTCPBridge(t, r, "dev-1", 2211)

	require.NoError(t, r.UpdateMapping(localPort, MappingInput{
		Name: "uart0", Protocol: "serial", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-1",
		Serial: &model.SerialSpec{Port: "/dev/ttyUSB0", KeepSecs: 30},
	}))

	c1 := dialBridge(t, localPort)
	waitFor(t, 2*time.Second, "serial stream open", func() bool { return len(dev.framesOfKind("open")) == 1 })
	open := dev.framesOfKind("open")[0]
	assert.Equal(t, "serial", open.Protocol)
	assert.Empty(t, open.Host)
	assert.Equal(t, 0, open.Port)
	require.NotNil(t, open.Params)
	assert.Equal(t, "/dev/ttyUSB0", open.Params["port"])

	// Second connection is refused with serial_busy.
	c2 := dialBridge(t, localPort)
	assert.Equal(t, "!CLAWBENCH! {\"code\":\"serial_busy\",\"message\":\"串口被占用\"}\n", readLine(t, c2))
	assertClosed(t, c2)
	_ = c1.Close()
}

// TestBridgeMapping_LookupStatusCodes: the per-connection snapshot reports the
// closed error code when the mapping is gone or disabled.
func TestBridgeMapping_LookupStatusCodes(t *testing.T) {
	r, _ := newBridgeTestRegistry(t)
	localPort := registerTCPBridge(t, r, "dev-1", 8080)

	cfg, code := r.lookupBridgeConfig(localPort)
	assert.Equal(t, "", code)
	assert.Equal(t, localPort, cfg.localPort)

	require.NoError(t, r.SetPortEnabled(localPort, false))
	_, code = r.lookupBridgeConfig(localPort)
	assert.Equal(t, bridgeCodeMappingDisabled, code)

	_, code = r.lookupBridgeConfig(localPort + 1)
	assert.Equal(t, bridgeCodeTargetMissing, code)

	// A local (non-bridge) reverse mapping is not servable by a bridge listener.
	local, err := r.RegisterMapping(MappingInput{
		Port: 22, Host: "", Name: "local-rev", Protocol: "tcp", Direction: model.DirectionReverse,
	})
	require.NoError(t, err)
	_, code = r.lookupBridgeConfig(local)
	assert.Equal(t, bridgeCodeTargetMissing, code)
}

// ---------- TCP relay ----------

// TestBridgeTCP_RelaysBothWays: bytes flow device→client and client→device,
// credit is granted back as chunks are consumed, and the connection ends when
// the device closes the stream.
func TestBridgeTCP_RelaysBothWays(t *testing.T) {
	r, broker := newBridgeTestRegistry(t)
	dev := attachFakeBridgeDevice(t, broker, "dev-1")
	localPort := registerTCPBridge(t, r, "dev-1", 80)

	conn := dialBridge(t, localPort)
	waitFor(t, 2*time.Second, "stream open", func() bool { return len(dev.framesOfKind("open")) == 1 })
	open := dev.framesOfKind("open")[0]
	assert.Equal(t, "tcp", open.Protocol)
	assert.Equal(t, "192.168.1.50", open.Host)
	assert.Equal(t, 80, open.Port)
	streamID := open.StreamID

	// device → client
	require.True(t, broker.DeliverStreamData("dev-1", streamID, []byte("hello")))
	assert.Equal(t, "hello", readExactly(t, conn, 5))

	// Consuming the chunk grants credit back to the device.
	waitFor(t, 2*time.Second, "credit granted", func() bool {
		for _, f := range dev.framesOfKind("credit") {
			if f.Bytes == 5 {
				return true
			}
		}
		return false
	})

	// client → device
	_, err := conn.Write([]byte("ping"))
	require.NoError(t, err)
	select {
	case got := <-dev.dataCh:
		assert.Equal(t, "ping", string(got))
	case <-time.After(2 * time.Second):
		t.Fatal("the device never received the client's bytes")
	}

	// Device ends the stream → the TCP client sees EOF and the stream is gone.
	broker.CloseStreamFromDevice("dev-1", streamID)
	assertClosed(t, conn)
	waitFor(t, 2*time.Second, "stream closed", func() bool { return broker.ActiveStreams() == 0 })
}

// TestBridgeTCP_DeviceRefusalMapsToSerialBusy: a refusal carrying serial_busy
// text (the connector's UART lock) is reported as serial_busy.
func TestBridgeTCP_DeviceRefusalMapsToSerialBusy(t *testing.T) {
	r, broker := newBridgeTestRegistry(t)
	dev := attachFakeBridgeDevice(t, broker, "dev-1")
	dev.refuseOpen("serial_busy: /dev/ttyUSB0")
	localPort := registerSerialBridge(t, r, "dev-1", 30)

	conn := dialBridge(t, localPort)
	assert.Equal(t, "!CLAWBENCH! {\"code\":\"serial_busy\",\"message\":\"串口被占用\"}\n", readLine(t, conn))
	assertClosed(t, conn)
	waitFor(t, 2*time.Second, "no stream left", func() bool { return broker.ActiveStreams() == 0 })
}

// TestBridgeTCP_DeviceRefusalMapsToInternal: any other refusal is internal.
func TestBridgeTCP_DeviceRefusalMapsToInternal(t *testing.T) {
	r, broker := newBridgeTestRegistry(t)
	dev := attachFakeBridgeDevice(t, broker, "dev-1")
	dev.refuseOpen("connection refused")
	localPort := registerTCPBridge(t, r, "dev-1", 80)

	conn := dialBridge(t, localPort)
	assert.Equal(t, "!CLAWBENCH! {\"code\":\"internal\",\"message\":\"内部错误\"}\n", readLine(t, conn))
	assertClosed(t, conn)
}

// TestBridgeTCP_StreamLimitReportsOverflow: when the device is at its stream
// cap the client gets stream_overflow, not a silent drop.
func TestBridgeTCP_StreamLimitReportsOverflow(t *testing.T) {
	r, broker := newBridgeTestRegistry(t)
	dev := attachFakeBridgeDevice(t, broker, "dev-1")

	// Fill the device's stream budget with direct opens.
	streams := make([]string, 0, 64)
	for i := range 64 {
		st, err := broker.OpenStream(t.Context(), "dev-1", deviceaccess.StreamCommand{Host: "h", Port: 1}, 2*time.Second)
		require.NoError(t, err, "filler stream %d", i)
		streams = append(streams, st.ID())
	}
	defer func() {
		for _, id := range streams {
			broker.CloseStream(id)
		}
	}()

	localPort := registerTCPBridge(t, r, "dev-1", 80)
	conn := dialBridge(t, localPort)
	assert.Equal(t, "!CLAWBENCH! {\"code\":\"stream_overflow\",\"message\":\"并发流过多\"}\n", readLine(t, conn))
	assertClosed(t, conn)
	_ = dev
}

// ---------- serial ----------

// TestBridgeSerial_SecondClientGetsSerialBusy: a serial port is exclusive.
func TestBridgeSerial_SecondClientGetsSerialBusy(t *testing.T) {
	r, broker := newBridgeTestRegistry(t)
	dev := attachFakeBridgeDevice(t, broker, "dev-1")
	localPort := registerSerialBridge(t, r, "dev-1", 30)

	c1 := dialBridge(t, localPort)
	waitFor(t, 2*time.Second, "serial stream open", func() bool { return len(dev.framesOfKind("open")) == 1 })
	streamID := dev.framesOfKind("open")[0].StreamID

	c2 := dialBridge(t, localPort)
	assert.Equal(t, "!CLAWBENCH! {\"code\":\"serial_busy\",\"message\":\"串口被占用\"}\n", readLine(t, c2))
	assertClosed(t, c2)

	// The first client is untouched and still relaying.
	require.True(t, broker.DeliverStreamData("dev-1", streamID, []byte("ok")))
	assert.Equal(t, "ok", readExactly(t, c1, 2))
	assert.Equal(t, 1, len(dev.framesOfKind("open")), "the busy client must not open a second stream")
}

// TestBridgeSerial_KeepWindowReusesStream: after the last client disconnects
// the stream stays open for KeepSecs, data arriving meanwhile is kept, and the
// next client re-attaches to the SAME stream (no new stream_open → no UART
// reset). After the window elapses the stream is closed.
func TestBridgeSerial_KeepWindowReusesStream(t *testing.T) {
	r, broker := newBridgeTestRegistry(t)
	dev := attachFakeBridgeDevice(t, broker, "dev-1")
	localPort := registerSerialBridge(t, r, "dev-1", 1)

	c1 := dialBridge(t, localPort)
	waitFor(t, 2*time.Second, "serial stream open", func() bool { return len(dev.framesOfKind("open")) == 1 })
	streamID := dev.framesOfKind("open")[0].StreamID

	// Device → first client, then the client goes away.
	require.True(t, broker.DeliverStreamData("dev-1", streamID, []byte("abc")))
	assert.Equal(t, "abc", readExactly(t, c1, 3))
	_ = c1.Close()
	// Wait until the server noticed the disconnect: only then does the keep
	// window start, and only then may the next client attach.
	waitFor(t, 2*time.Second, "first client detached", func() bool {
		h := bridgeHoldOf(r, localPort)
		return h != nil && !bridgeHoldHasClient(h)
	})

	// Bytes arriving while nobody is attached are consumed (credit granted) and
	// buffered for the next client rather than stalling the device.
	require.True(t, broker.DeliverStreamData("dev-1", streamID, []byte("gap!")))
	waitFor(t, 2*time.Second, "buffered chunk consumed (credit granted)", func() bool {
		for _, f := range dev.framesOfKind("credit") {
			if f.Bytes == 4 {
				return true
			}
		}
		return false
	})
	assert.Equal(t, 1, broker.ActiveStreams(), "the serial stream must be held open in the keep window")

	// A client inside the window reuses the stream and receives the buffered bytes.
	c2 := dialBridge(t, localPort)
	assert.Equal(t, "gap!", readExactly(t, c2, 4))
	assert.Equal(t, 1, len(dev.framesOfKind("open")), "re-attaching must not open a new stream")

	// Client → device still uses the same stream.
	_, err := c2.Write([]byte("hi"))
	require.NoError(t, err)
	select {
	case got := <-dev.dataCh:
		assert.Equal(t, "hi", string(got))
	case <-time.After(2 * time.Second):
		t.Fatal("the device never received the re-attached client's bytes")
	}

	// After the last client leaves and KeepSecs passes, the stream is closed.
	_ = c2.Close()
	waitFor(t, 4*time.Second, "stream closed after the keep window", func() bool { return broker.ActiveStreams() == 0 })
	assert.NotEmpty(t, dev.framesOfKind("close"), "the device must be told to close the held stream")

	// A later client opens a fresh stream.
	c3 := dialBridge(t, localPort)
	waitFor(t, 2*time.Second, "fresh stream open", func() bool { return len(dev.framesOfKind("open")) == 2 })
	_ = c3.Close()
}

// TestBridgeSerial_DeviceClosingEndsHold: when the device closes the stream the
// attached client is disconnected and the state is cleaned up.
func TestBridgeSerial_DeviceClosingEndsHold(t *testing.T) {
	r, broker := newBridgeTestRegistry(t)
	dev := attachFakeBridgeDevice(t, broker, "dev-1")
	localPort := registerSerialBridge(t, r, "dev-1", 30)

	c1 := dialBridge(t, localPort)
	waitFor(t, 2*time.Second, "serial stream open", func() bool { return len(dev.framesOfKind("open")) == 1 })
	streamID := dev.framesOfKind("open")[0].StreamID

	require.True(t, broker.DeliverStreamData("dev-1", streamID, []byte("bye")))
	assert.Equal(t, "bye", readExactly(t, c1, 3))
	broker.CloseStreamFromDevice("dev-1", streamID)
	assertClosed(t, c1)
	waitFor(t, 2*time.Second, "stream forgotten", func() bool { return broker.ActiveStreams() == 0 })
	waitFor(t, 2*time.Second, "hold cleared", func() bool { return bridgeHoldOf(r, localPort) == nil })
}

// TestBridgeSerial_RestoredMappingListens: a persisted serial bridge mapping
// (not disabled) binds its port when the registry restores from the database.
func TestBridgeSerial_RestoredMappingListens(t *testing.T) {
	testDB := setupTestDB(t)
	cleanup := store.SetDBForTest(testDB, testDB)
	defer cleanup()

	r1 := NewProxyRegistry(0)
	localPort, err := r1.RegisterMapping(MappingInput{
		Name: "uart0", Protocol: "serial", Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-9",
		Serial: &model.SerialSpec{Port: "/dev/ttyACM0"},
	})
	require.NoError(t, err)
	r1.Stop()

	broker := deviceaccess.NewBroker()
	restore := deviceaccess.SetDefaultBrokerForTest(broker)
	defer restore()

	r2 := NewProxyRegistry(0)
	defer r2.Stop()

	p := findPort(r2, localPort)
	require.NotNil(t, p, "the serial bridge mapping must survive a restart")
	assert.True(t, p.Active, "a restored bridge mapping binds its loopback port")
	assert.NotNil(t, r2.bridgeListenerForTest(localPort))

	// It serves: accepted, and refused because the device is offline.
	conn := dialBridge(t, localPort)
	assert.Equal(t, "!CLAWBENCH! {\"code\":\"device_offline\",\"message\":\"设备不在线\"}\n", readLine(t, conn))
}

// bridgeHoldOf returns the retained serial stream of a listener (tests).
func bridgeHoldOf(r *Registry, localPort int) *serialHeld {
	r.mu.RLock()
	mgr := r.bridge
	r.mu.RUnlock()
	if mgr == nil {
		return nil
	}
	mgr.mu.Lock()
	l := mgr.listeners[localPort]
	mgr.mu.Unlock()
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.hold
}

// bridgeHoldHasClient reports whether a TCP client is currently attached.
func bridgeHoldHasClient(h *serialHeld) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.client != nil
}

// TestByteRing_DropsOldest pins the bounded buffer used for the serial keep
// window.
func TestByteRing_DropsOldest(t *testing.T) {
	r := &byteRing{max: 8}
	r.push([]byte("abcd"))
	assert.Equal(t, 4, r.len())
	r.push([]byte("efgh"))
	assert.Equal(t, 8, r.len())
	r.push([]byte("ij"))
	assert.Equal(t, 8, r.len())
	assert.Equal(t, "cdefghij", string(r.drain()), "the oldest bytes must be dropped")
	assert.Equal(t, 0, r.len())
	assert.Nil(t, r.drain())
}

// TestByteRing_OversizedChunkKeepsTail: a chunk larger than the cap keeps only
// its tail.
func TestByteRing_OversizedChunkKeepsTail(t *testing.T) {
	r := &byteRing{max: 4}
	r.push([]byte("0123456789"))
	assert.Equal(t, "6789", string(r.drain()))
}

// TestBridgeMapping_UnregisterPortsForDevice: deleting a device removes every
// mapping that pointed at it (and only those), closing the loopback listeners
// so a mapping with no device behind it cannot stay "active" forever.
func TestBridgeMapping_UnregisterPortsForDevice(t *testing.T) {
	r, _ := newBridgeTestRegistry(t)
	gone := registerTCPBridge(t, r, "dev-gone", 8080)
	goneSerial := registerSerialBridge(t, r, "dev-gone", 30)
	kept := registerTCPBridge(t, r, "dev-kept", 9090)
	local, err := r.RegisterMapping(MappingInput{Port: 3000, Host: "127.0.0.1", Direction: model.DirectionForward})
	require.NoError(t, err)

	removed := r.UnregisterPortsForDevice("dev-gone")
	assert.ElementsMatch(t, []int{gone, goneSerial}, removed)

	for _, lp := range []int{gone, goneSerial} {
		assert.Nil(t, findPort(r, lp), "mapping of the deleted device must be gone")
		assert.Nil(t, r.bridgeListenerForTest(lp), "its loopback listener must be closed")
	}
	assert.NotNil(t, findPort(r, kept), "another device's mapping stays")
	assert.NotNil(t, findPort(r, local), "a local mapping stays")
	assert.Empty(t, r.UnregisterPortsForDevice("no-such-device"))
}
