package terminal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"

	"clawbench/internal/deviceaccess"
)

// ErrSerialDeviceOffline: the device hosting the serial port is not connected.
var ErrSerialDeviceOffline = errors.New("serial: the device is offline")

// ErrSerialUnsupported: the device does not declare the `serial` capability.
var ErrSerialUnsupported = errors.New("serial: the device does not support serial ports")

// ErrSerialRefused: the device could not open the port (busy / not found / no
// permission / bad params / io error — the device's own error text is carried
// through, see the serial error codes in the design §4.4).
var ErrSerialRefused = errors.New("serial: the device could not open the port")

// SerialTarget is one serial port on a device, opened as a terminal tab
// (design §5 A: the byte stream is shown raw — no shell, no echo, no cursor
// control; what the device sends is what appears).
type SerialTarget struct {
	// DeviceID is the connection-manager device that owns the port.
	DeviceID string
	// ServiceID is the registered device_services row (protocol = serial).
	ServiceID string
	// Spec is that service's serial spec (port path + baud/format). The server
	// sends it in the open frame so the device opens the right port with the
	// right parameters.
	Spec deviceaccess.ServiceSpec
}

// deviceSerialBackend shows a device's serial stream in an ordinary terminal
// Session: it implements the same `backend` interface as localBackend and
// sshBackend, so the ring buffer, replay, tabs and xterm rendering are reused
// unchanged.
//
// A serial port has no "process": Wait blocks until the stream ends (Read hits
// EOF), Resize is a no-op (a UART has no window size).
type deviceSerialBackend struct {
	conn *deviceStreamConn
	// ended is closed when the read loop sees EOF (the device closed its side),
	// which unblocks Wait.
	ended chan struct{}
	// closeOnce guards ended: both the EOF path and Terminate may try to close.
	closeOnce sync.Once
}

func (b *deviceSerialBackend) Read(p []byte) (int, error) {
	n, err := b.conn.Read(p)
	if err != nil {
		b.markEnded()
	}
	return n, err
}

func (b *deviceSerialBackend) Write(p []byte) (int, error) { return b.conn.Write(p) }

// Resize is a no-op: a serial port has no window size (design §5).
func (b *deviceSerialBackend) Resize(cols, rows uint16) error { return nil }

// Terminate closes the stream (the device closes its port).
func (b *deviceSerialBackend) Terminate() {
	_ = b.conn.Close()
	b.markEnded()
}

// ForceTerminate is a no-op: Terminate already closed the stream.
func (b *deviceSerialBackend) ForceTerminate() {}

// Wait blocks until the stream ends. A serial session has no exit code, so it
// always reports 0.
func (b *deviceSerialBackend) Wait() int {
	<-b.ended
	return 0
}

func (b *deviceSerialBackend) markEnded() { b.closeOnce.Do(func() { close(b.ended) }) }

func (b *deviceSerialBackend) Close() {
	_ = b.conn.Close()
	b.markEnded()
}

// ptyFile is nil: there is no local PTY, so the /proc probes degrade exactly
// as they do for an SSH session (no live cwd, no command-history recording).
func (b *deviceSerialBackend) ptyFile() *os.File { return nil }

// NewSerialSession opens a serial port on a device and wraps it in a Session.
//
// The dial happens here, so "device offline", "no serial capability" and the
// device's own open error (busy / not found / no permission / bad params) all
// come back as an error the caller reports before any tab exists.
func NewSerialSession(projectPath string, target SerialTarget, cfg TerminalConfig) (*Session, error) {
	broker := deviceaccess.DefaultBroker()

	device, err := deviceaccess.GetDevice(target.DeviceID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSerialDeviceOffline, err)
	}
	if device.Revoked {
		return nil, fmt.Errorf("%w: the device has been revoked", ErrSerialDeviceOffline)
	}
	if !device.HasCapability("serial") {
		return nil, fmt.Errorf("%w: %s does not advertise serial", ErrSerialUnsupported, device.Name)
	}
	if !broker.IsOnline(target.DeviceID) {
		return nil, fmt.Errorf("%w: %s is not connected", ErrSerialDeviceOffline, device.Name)
	}

	ctx, cancel := context.WithTimeout(context.Background(), egressDialTimeout)
	defer cancel()

	stream, err := broker.OpenStream(ctx, target.DeviceID, deviceaccess.StreamCommand{
		ServiceID: target.ServiceID,
		Protocol:  deviceaccess.ProtoSerial,
		Params:    deviceaccess.OpenParams(target.Spec),
	}, egressDialTimeout)
	if err != nil {
		return nil, classifySerialOpenError(err)
	}

	conn := newDeviceStreamConn(broker, stream)
	be := &deviceSerialBackend{conn: conn, ended: make(chan struct{})}
	return newSession(projectPath, "", KindSerial, be, cfg), nil
}

// classifySerialOpenError maps a broker failure onto the serial sentinels.
func classifySerialOpenError(err error) error {
	switch {
	case errors.Is(err, deviceaccess.ErrDeviceOffline):
		return fmt.Errorf("%w: %w", ErrSerialDeviceOffline, err)
	case errors.Is(err, deviceaccess.ErrUnsupportedCommand):
		return fmt.Errorf("%w: %w", ErrSerialUnsupported, err)
	default:
		// The device's own refusal (serial_busy / serial_not_found / …) is
		// carried through verbatim — the UI shows it instead of a generic
		// "could not open".
		return fmt.Errorf("%w: %w", ErrSerialRefused, err)
	}
}

// Error codes for a serial session open failure (the frontend maps them to its
// own localized sentences; the device's own serial_* text is carried in the
// error string for the detail line).
const (
	ErrCodeSerialOffline     = "serial_device_offline"
	ErrCodeSerialUnsupported = "serial_unsupported"
	ErrCodeSerialRefused     = "serial_refused"
)

// classifySerialError turns an open failure into the error code the UI maps.
func classifySerialError(err error) string {
	switch {
	case errors.Is(err, ErrSerialDeviceOffline):
		return ErrCodeSerialOffline
	case errors.Is(err, ErrSerialUnsupported):
		return ErrCodeSerialUnsupported
	default:
		return ErrCodeSerialRefused
	}
}
