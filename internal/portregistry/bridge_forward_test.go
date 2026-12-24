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
func (d *fakeForwardBridge) waitCommand(t *testing.T, typ string) deviceaccess.DeviceCommand {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case c := <-d.commands:
			if c.Type == typ {
				return c
			}
		case <-deadline:
			t.Fatalf("no %q command within 3s", typ)
		}
	}
}

// waitFrame blocks for the next stream frame of the given kind.
func (d *fakeForwardBridge) waitFrame(t *testing.T, kind string) deviceaccess.StreamFrame {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case f := <-d.frames:
			if f.Kind == kind {
				return f
			}
		case <-deadline:
			t.Fatalf("no %q frame within 3s", kind)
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
