package portregistry

import (
	"io"
	"net"
	"testing"
	"time"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeForwardBridge stands in for a bridge that listens for a forward mapping:
// it records the listen / unlisten commands and can open an inbound stream.
type fakeForwardBridge struct {
	deviceID string

	commands chan deviceaccess.DeviceCommand
	frames   chan deviceaccess.StreamFrame
	session  *deviceaccess.Broker
}

func attachFakeForwardBridge(t *testing.T, broker *deviceaccess.Broker, deviceID string) *fakeForwardBridge {
	t.Helper()
	d := &fakeForwardBridge{
		deviceID: deviceID,
		commands: make(chan deviceaccess.DeviceCommand, 16),
		frames:   make(chan deviceaccess.StreamFrame, 64),
		session:  broker,
	}
	session := broker.AttachWithStreamSender(deviceID, 1,
		func(cmd deviceaccess.DeviceCommand) bool {
			d.commands <- cmd
			return true
		},
		func(f deviceaccess.StreamFrame) bool {
			d.frames <- f
			return true
		},
	)
	t.Cleanup(func() { broker.Detach(session) })
	return d
}

// waitCommand blocks for the next command of the given type (skipping others).
// The timeout is generous (a loaded CI runner is slow); on timeout it reports
// every command type that did arrive, so a wrong-type / missing command can be
// told apart from "nothing happened at all".
func (d *fakeForwardBridge) waitCommand(t *testing.T, typ string) deviceaccess.DeviceCommand {
	t.Helper()
	const timeout = 15 * time.Second
	deadline := time.After(timeout)
	var seen []string
	for {
		select {
		case c := <-d.commands:
			if c.Type == typ {
				return c
			}
			seen = append(seen, c.Type)
		case <-deadline:
			t.Fatalf("no %q command within %s (commands seen: %v)", typ, timeout, seen)
		}
	}
}

// waitFrame blocks for the next stream frame of the given kind, with the same
// timeout / diagnostics as waitCommand.
func (d *fakeForwardBridge) waitFrame(t *testing.T, kind string) deviceaccess.StreamFrame {
	t.Helper()
	const timeout = 15 * time.Second
	deadline := time.After(timeout)
	var seen []string
	for {
		select {
		case f := <-d.frames:
			if f.Kind == kind {
				return f
			}
			seen = append(seen, f.Kind)
		case <-deadline:
			t.Fatalf("no %q frame within %s (frames seen: %v)", kind, timeout, seen)
		}
	}
}

// A forward mapping whose far end is a bridge: the registry asks the device to
// listen, and an inbound stream_open from the device makes the server dial the
// mapping's target and pump bytes both ways.
func TestBridgeForward_InboundStreamDialsServerSideTarget(t *testing.T) {
	broker := deviceaccess.NewBroker()
	restore := deviceaccess.SetDefaultBrokerForTest(broker)
	defer restore()

	r := newTestRegistry(t)
	defer r.Stop()

	bridge := attachFakeForwardBridge(t, broker, "dev-fwd")

	target, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = target.Close() }()
	go func() {
		for {
			c, aerr := target.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				// Drain the request before closing. A socket closed with unread
				// bytes in its receive buffer makes the OS send RST instead of
				// FIN (on Windows this reliably discards the "pong" that was
				// just written), so the relay saw only credit+close and no data
				// frame. Reading what was sent keeps the teardown a clean FIN.
				buf := make([]byte, 64)
				_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
				_, _ = c.Read(buf)
				_, _ = io.WriteString(c, "pong")
				_ = c.Close()
			}(c)
		}
	}()
	targetPort := target.Addr().(*net.TCPAddr).Port

	listenPort := getFreePort(t)
	localPort, err := r.RegisterMapping(MappingInput{
		Port: targetPort, Host: "127.0.0.1", Name: "fwd-bridge",
		Protocol: model.ProtoTCP, Direction: model.DirectionForward,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-fwd",
		LocalPort: listenPort,
	})
	require.NoError(t, err)

	// The device is asked to listen on the mapping's port.
	cmd := bridge.waitCommand(t, "listen")
	assert.Equal(t, listenPort, cmd.Port)

	// The device accepts a connection and announces it.
	st := r.OpenInboundBridgeStream("dev-fwd", "s-1", listenPort)
	require.Empty(t, st.DeviceErr)
	require.True(t, st.OK)
	assert.Equal(t, targetPort, st.Port)

	// The server answered the device with stream_ready(ok).
	ready := bridge.waitFrame(t, "ready")
	assert.Equal(t, "s-1", ready.StreamID)
	assert.True(t, ready.OK)

	go st.Run()

	// The device sends the client's request bytes; the target answers pong and
	// the registry relays it back to the device through the broker.
	require.True(t, broker.DeliverStreamData("dev-fwd", "s-1", []byte("ping")))
	data := bridge.waitFrame(t, "data")
	assert.Equal(t, "pong", string(data.Data))

	// Deleting the mapping tells the device to stop listening.
	require.NoError(t, r.UnregisterPort(localPort))
	unlisten := bridge.waitCommand(t, "unlisten")
	assert.Equal(t, listenPort, unlisten.Port)
}

// A stream_open naming a port the server has no mapping for is refused, and no
// stream is left behind.
func TestBridgeForward_UnknownPortRefused(t *testing.T) {
	broker := deviceaccess.NewBroker()
	restore := deviceaccess.SetDefaultBrokerForTest(broker)
	defer restore()

	r := newTestRegistry(t)
	defer r.Stop()

	attachFakeForwardBridge(t, broker, "dev-fwd")

	st := r.OpenInboundBridgeStream("dev-fwd", "s-x", getFreePort(t))
	assert.False(t, st.OK)
	assert.NotEmpty(t, st.DeviceErr)
	assert.Equal(t, 0, broker.ActiveStreams(), "a refused stream must not stay in the table")
}

// A reverse mapping on the same device must not be mistaken for a forward one:
// the inbound open only matches forward bridge listeners.
func TestBridgeForward_ReverseMappingNotInbound(t *testing.T) {
	broker := deviceaccess.NewBroker()
	restore := deviceaccess.SetDefaultBrokerForTest(broker)
	defer restore()

	r := newTestRegistry(t)
	defer r.Stop()
	attachFakeForwardBridge(t, broker, "dev-rev")

	localPort, err := r.RegisterMapping(MappingInput{
		Port: getFreePort(t), Host: "192.168.1.9", Name: "rev-bridge",
		Protocol: model.ProtoTCP, Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-rev",
	})
	require.NoError(t, err)

	st := r.OpenInboundBridgeStream("dev-rev", "s-y", localPort)
	assert.False(t, st.OK, "a reverse bridge mapping listens on the server and is dialed by the device, not the other way round")
	assert.NotEmpty(t, st.DeviceErr)
}

// A bridge mapping can only be served by a device that declares the
// capability bit its direction needs; a device that cannot is refused at
// registration (and at update) instead of registering a mapping that can never
// carry traffic.
func TestBridgeMapping_RequiresDeviceCapability(t *testing.T) {
	caps := map[string][]string{
		"fwd-ok":    {"tcp_listen"},
		"fwd-nope":  {"tcp_stream"},
		"rev-ok":    {"tcp_stream"},
		"rev-nope":  {"tcp_listen"},
		"serial-ok": {"serial"},
	}
	restore := SetDeviceLookupForTest(func(id string) (deviceaccess.Device, error) {
		c, ok := caps[id]
		if !ok {
			return deviceaccess.Device{}, deviceaccess.ErrNotFound
		}
		return deviceaccess.Device{ID: id, Kind: "connector", Capabilities: c}, nil
	})
	defer restore()

	r := newTestRegistry(t)
	defer r.Stop()

	// forward + bridge needs tcp_listen (the device listens).
	_, err := r.RegisterMapping(MappingInput{
		Port: getFreePort(t), Host: "192.168.1.20", Name: "fwd",
		Protocol: model.ProtoTCP, Direction: model.DirectionForward,
		TargetKind: model.TargetKindBridge, DeviceID: "fwd-nope",
	})
	assert.ErrorIs(t, err, ErrBridgeNeedsCapability, "a device without tcp_listen cannot serve a forward mapping")

	// reverse + bridge needs tcp_stream (the device dials the target).
	_, err = r.RegisterMapping(MappingInput{
		Port: getFreePort(t), Host: "192.168.1.20", Name: "rev",
		Protocol: model.ProtoTCP, Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "rev-nope",
	})
	assert.ErrorIs(t, err, ErrBridgeNeedsCapability, "a device without tcp_stream cannot serve a reverse mapping")

	// An unknown device is refused too (never a silently dead mapping).
	_, err = r.RegisterMapping(MappingInput{
		Port: getFreePort(t), Host: "192.168.1.20", Name: "ghost",
		Protocol: model.ProtoTCP, Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "no-such-device",
	})
	assert.ErrorIs(t, err, ErrBridgeDeviceNotFound)

	// A device with the right bit registers, in either direction.
	fwdLocal, err := r.RegisterMapping(MappingInput{
		Port: getFreePort(t), Host: "192.168.1.20", Name: "fwd",
		Protocol: model.ProtoTCP, Direction: model.DirectionForward,
		TargetKind: model.TargetKindBridge, DeviceID: "fwd-ok",
	})
	require.NoError(t, err)
	assert.NotNil(t, findPort(r, fwdLocal))

	revLocal, err := r.RegisterMapping(MappingInput{
		Port: getFreePort(t), Host: "192.168.1.20", Name: "rev",
		Protocol: model.ProtoTCP, Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "rev-ok",
	})
	require.NoError(t, err)
	assert.NotNil(t, findPort(r, revLocal))

	// Updating to a device that cannot serve the mapping is refused as well.
	err = r.UpdateMapping(revLocal, MappingInput{
		Port: findPort(r, revLocal).Port, Host: "192.168.1.20", Name: "rev",
		Protocol: model.ProtoTCP, Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "rev-nope",
	})
	assert.ErrorIs(t, err, ErrBridgeNeedsCapability, "an update must not move the mapping onto a device that cannot serve it")
	assert.Equal(t, "rev-ok", findPort(r, revLocal).DeviceID, "the refused update leaves the mapping untouched")

	// A non-bridge mapping never consults the device lookup.
	_, err = r.RegisterMapping(MappingInput{
		Port: getFreePort(t), Host: "127.0.0.1", Name: "local",
		Protocol: model.ProtoTCP, Direction: model.DirectionForward,
	})
	assert.NoError(t, err)
}

// A device that declares only tcp_stream cannot serve a serial mapping: a
// serial target needs the serial bit.
func TestBridgeMapping_SerialNeedsSerialCapability(t *testing.T) {
	restore := SetDeviceLookupForTest(func(id string) (deviceaccess.Device, error) {
		return deviceaccess.Device{ID: id, Kind: "connector", Capabilities: []string{"tcp_stream"}}, nil
	})
	defer restore()

	r := newTestRegistry(t)
	defer r.Stop()
	_, err := r.RegisterMapping(MappingInput{
		Name: "uart", Protocol: model.ProtoSerial, Direction: model.DirectionReverse,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-1",
		Serial: &model.SerialSpec{Port: "/dev/ttyUSB0"},
	})
	assert.ErrorIs(t, err, ErrBridgeNeedsCapability)
}

// startBridgeForwardLocked re-checks the capability bit before sending
// `listen`: a mapping whose device lost the bit must stay inactive rather than
// have the device refuse the command (or silently do nothing).
func TestBridgeForward_StartSkipsWhenDeviceCannotListen(t *testing.T) {
	broker := deviceaccess.NewBroker()
	restoreBroker := deviceaccess.SetDefaultBrokerForTest(broker)
	defer restoreBroker()

	restore := SetDeviceLookupForTest(func(id string) (deviceaccess.Device, error) {
		return deviceaccess.Device{ID: id, Kind: "connector", Capabilities: []string{"tcp_listen"}}, nil
	})
	defer restore()

	r := newTestRegistry(t)
	defer r.Stop()
	// The registry's attach hook re-issues `listen` for every forward mapping of
	// a device that attaches, from an asynchronous goroutine. That would race the
	// manual startBridgeForwardLocked call below (an extra `listen` could land in
	// the channel at any moment), so unregister the hook for this test and let
	// the test drive startBridgeForwardLocked itself.
	if r.removeAttachHook != nil {
		r.removeAttachHook()
	}
	bridge := attachFakeForwardBridge(t, broker, "dev-fwd")

	localPort, err := r.RegisterMapping(MappingInput{
		Port: getFreePort(t), Host: "192.168.1.20", Name: "fwd",
		Protocol: model.ProtoTCP, Direction: model.DirectionForward,
		TargetKind: model.TargetKindBridge, DeviceID: "dev-fwd",
	})
	require.NoError(t, err)
	bridge.waitCommand(t, "listen")

	// The device reconnects reporting no tcp_listen any more.
	SetDeviceLookupForTest(func(id string) (deviceaccess.Device, error) {
		return deviceaccess.Device{ID: id, Kind: "connector", Capabilities: []string{"tcp_probe"}}, nil
	})
	r.mu.Lock()
	r.startBridgeForwardLocked(localPort, r.ports[localPort])
	r.mu.Unlock()

	// No second listen command is sent, and the mapping is marked inactive.
	// A negative check needs some wait to give a wrongly sent command time to
	// arrive; this only bounds how long a passing run waits, not correctness.
	select {
	case c := <-bridge.commands:
		if c.Type == "listen" {
			t.Fatalf("a device without tcp_listen must not be asked to listen")
		}
	case <-time.After(200 * time.Millisecond):
	}
	assert.False(t, findPort(r, localPort).Active)
}
