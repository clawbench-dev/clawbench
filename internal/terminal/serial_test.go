package terminal

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"clawbench/internal/deviceaccess"
)

// TestSerialBackend_ReadsBytesThroughTheDeviceStream: a serial tab is an
// ordinary Session whose bytes come from a device stream (design §5 A).
func TestSerialBackend_ReadsBytesThroughTheDeviceStream(t *testing.T) {
	b := deviceaccess.DefaultBroker()
	session := b.Attach("dev-serial", 1, func(deviceaccess.DeviceCommand) bool { return true })
	t.Cleanup(func() { b.Detach(session) })

	var sent []deviceaccess.StreamFrame
	session.SetStreamSender(func(f deviceaccess.StreamFrame) bool {
		sent = append(sent, f)
		if f.Kind == "open" {
			go session.Resolve(deviceaccess.DeviceResult{ID: f.StreamID, OK: true})
		}
		return true
	})

	// The serial backend is built around a stream; drive it directly with the
	// same adapter the session uses.
	stream, err := b.OpenStream(context.Background(), "dev-serial", deviceaccess.StreamCommand{
		ServiceID: "svc-serial", Protocol: deviceaccess.ProtoSerial,
	}, 2*time.Second)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	be := &deviceSerialBackend{conn: newDeviceStreamConn(b, stream), ended: make(chan struct{})}

	// Device → backend: the bytes the serial port sent.
	b.DeliverStreamData("dev-serial", stream.ID(), []byte("boot ok\r\n"))
	buf := make([]byte, 64)
	n, err := be.Read(buf)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if string(buf[:n]) != "boot ok\r\n" {
		t.Fatalf("read %q", string(buf[:n]))
	}

	// Backend → device: what the user typed reaches the port as stream_data.
	if _, err := be.Write([]byte("help\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	var sawData bool
	for _, f := range sent {
		if f.Kind == "data" && string(f.Data) == "help\n" {
			sawData = true
		}
	}
	if !sawData {
		t.Fatalf("a stream_data frame with the typed bytes should have been sent: %+v", sent)
	}

	// Resize is a no-op for a serial port (a UART has no window size).
	if err := be.Resize(120, 40); err != nil {
		t.Fatalf("Resize: %v", err)
	}
}

// TestSerialBackend_EndsOnDeviceClose: when the device closes the port the
// backend's Read hits EOF and Wait unblocks (a serial tab ends like a shell
// exiting).
func TestSerialBackend_EndsOnDeviceClose(t *testing.T) {
	b := deviceaccess.DefaultBroker()
	session := b.Attach("dev-serial", 1, func(deviceaccess.DeviceCommand) bool { return true })
	t.Cleanup(func() { b.Detach(session) })
	session.SetStreamSender(func(f deviceaccess.StreamFrame) bool {
		if f.Kind == "open" {
			go session.Resolve(deviceaccess.DeviceResult{ID: f.StreamID, OK: true})
		}
		return true
	})

	stream, err := b.OpenStream(context.Background(), "dev-serial", deviceaccess.StreamCommand{
		ServiceID: "svc-serial", Protocol: deviceaccess.ProtoSerial,
	}, 2*time.Second)
	if err != nil {
		t.Fatalf("OpenStream: %v", err)
	}
	be := &deviceSerialBackend{conn: newDeviceStreamConn(b, stream), ended: make(chan struct{})}

	// The device closes its side.
	b.CloseStreamFromDevice("dev-serial", stream.ID())

	if _, err := be.Read(make([]byte, 8)); !errors.Is(err, io.EOF) {
		t.Fatalf("want EOF after the device closed, got %v", err)
	}
	select {
	case <-be.ended:
	case <-time.After(2 * time.Second):
		t.Fatal("Wait did not unblock after the device closed")
	}
	if code := be.Wait(); code != 0 {
		t.Errorf("Wait = %d, want 0 (a serial port has no exit code)", code)
	}
}

// TestClassifySerialError: the three serial open failures map to their codes.
func TestClassifySerialError(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{ErrSerialDeviceOffline, ErrCodeSerialOffline},
		{ErrSerialUnsupported, ErrCodeSerialUnsupported},
		{ErrSerialRefused, ErrCodeSerialRefused},
		{errors.New("serial_busy: /dev/ttyUSB0"), ErrCodeSerialRefused},
	}
	for _, c := range cases {
		if got := classifySerialError(c.err); got != c.want {
			t.Errorf("classifySerialError(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}
