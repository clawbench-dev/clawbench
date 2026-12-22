package terminal

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"clawbench/internal/deviceaccess"
	"clawbench/internal/sshclient"
)

// ErrEgressOffline means the device chosen as the exit is not connected.
var ErrEgressOffline = errors.New("ssh: the egress device is offline")

// ErrEgressUnsupported means the device cannot carry byte streams (it does not
// advertise the tcp_stream capability).
var ErrEgressUnsupported = errors.New("ssh: the egress device does not support streams")

// ErrEgressRefused means the device could not dial the registered service
// endpoint (target down, wrong port, or the device refused).
var ErrEgressRefused = errors.New("ssh: the egress device could not dial the target")

// egressDialTimeout bounds the "device, open me a stream" handshake. It is the
// device's own dial time, not the SSH handshake (which has its own budget).
const egressDialTimeout = 10 * time.Second

// dialViaDevice runs the SSH handshake over a byte stream opened THROUGH a
// connection-manager device (design §10-2/§10-3).
//
// The device is only ever given a registered service id + its endpoint; a raw
// host:port from the caller never reaches it. The caller (the handler) has
// already checked that the service belongs to the device and the active project
// — this function only dials what it is handed.
func dialViaDevice(target SSHTarget, sshCfg sshclient.Config) (*sshclient.Shell, error) {
	broker := deviceaccess.DefaultBroker()

	device, err := deviceaccess.GetDevice(target.Via)
	if err != nil {
		// Unknown device id: treat it as offline rather than leaking whether the
		// id exists.
		return nil, fmt.Errorf("%w: %w", ErrEgressOffline, err)
	}
	if device.Revoked {
		return nil, fmt.Errorf("%w: the device has been revoked", ErrEgressOffline)
	}
	if !device.HasCapability("tcp_stream") {
		return nil, fmt.Errorf("%w: %s does not advertise tcp_stream", ErrEgressUnsupported, device.Name)
	}
	if !broker.IsOnline(target.Via) {
		return nil, fmt.Errorf("%w: %s is not connected", ErrEgressOffline, device.Name)
	}

	ctx, cancel := context.WithTimeout(context.Background(), egressDialTimeout)
	defer cancel()

	stream, err := broker.OpenStream(ctx, target.Via, deviceaccess.StreamCommand{
		ServiceID: target.ViaServiceID,
		Protocol:  deviceaccess.ProtoSSH,
		Host:      target.Host,
		Port:      target.Port,
	}, egressDialTimeout)
	if err != nil {
		return nil, classifyEgressError(err)
	}

	conn := newDeviceStreamConn(broker, stream)
	addr := net.JoinHostPort(target.Host, strconv.Itoa(target.Port))
	shell, err := sshclient.DialConn(conn, addr, sshCfg)
	if err != nil {
		// DialConn closes the conn on failure, which closes the stream too.
		return nil, err
	}
	return shell, nil
}

// classifyEgressError maps a broker failure onto the sentinel the handler turns
// into an error code, so the dialog can say "the exit is offline" instead of a
// generic handshake failure.
func classifyEgressError(err error) error {
	switch {
	case errors.Is(err, deviceaccess.ErrDeviceOffline):
		return fmt.Errorf("%w: %w", ErrEgressOffline, err)
	case errors.Is(err, deviceaccess.ErrUnsupportedCommand):
		return fmt.Errorf("%w: %w", ErrEgressUnsupported, err)
	case errors.Is(err, deviceaccess.ErrDispatchTimeout):
		// The device is connected but did not answer: it is reachable, so this
		// is "could not dial" rather than "offline".
		return fmt.Errorf("%w: the device did not answer in time", ErrEgressRefused)
	case errors.Is(err, deviceaccess.ErrStreamLimit):
		return fmt.Errorf("%w: too many open streams on that device", ErrEgressRefused)
	case errors.Is(err, deviceaccess.ErrStreamRefused):
		return fmt.Errorf("%w: %w", ErrEgressRefused, err)
	default:
		return fmt.Errorf("%w: %w", ErrEgressRefused, err)
	}
}
