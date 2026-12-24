package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// Errs returned by SerialSpec validation.
var ErrInvalidSerial = errors.New("invalid serial spec")

// Protocol names WHAT KIND OF TARGET a mapping points at:
//   - tcp    — an ordinary TCP endpoint (the historical default);
//   - serial — a device UART exposed as a local TCP port (bridge reverse only).
//
// http / https / ssh are NOT stored here: what a tcp target actually speaks is
// probed on demand (see portregistry.DetectProtocols) and only drives the UI
// badge and how the mapping is opened.
const (
	ProtoTCP    = "tcp"
	ProtoSerial = "serial"
)

// NormalizeProtocol clamps unknown values (including the retired http / https
// / ssh spellings) to "tcp" and keeps the two supported kinds.
func NormalizeProtocol(protocol string) string {
	if strings.ToLower(strings.TrimSpace(protocol)) == ProtoSerial {
		return ProtoSerial
	}
	return ProtoTCP
}

// Target kinds: where the far end of a mapping is.
const (
	TargetKindLocal  = "local"  // the client (existing behavior)
	TargetKindBridge = "bridge" // a registered bridge device
)

// NormalizeTargetKind maps any value to a valid target kind, defaulting to
// "local" (existing rows have an empty value).
func NormalizeTargetKind(kind string) string {
	if strings.ToLower(strings.TrimSpace(kind)) == TargetKindBridge {
		return TargetKindBridge
	}
	return TargetKindLocal
}

// Serial parameter defaults (115200 8N1, no flow control).
const (
	DefaultSerialBaud     = 115200
	DefaultSerialDataBits = 8
	DefaultSerialStopBits = 1
	DefaultSerialParity   = "none"
	DefaultSerialFlow     = "none"
	DefaultSerialKeepSecs = 60
)

// USBSpec identifies a USB-serial chip on a device that has no stable port path
// (Android). The server only shape-checks it; the device resolves it.
type USBSpec struct {
	VID    int    `json:"vid"`
	PID    int    `json:"pid"`
	Serial string `json:"serial,omitempty"`
}

// SerialSpec is the serial-port target of a serial mapping. `Port` is a device
// path on Linux/macOS (e.g. /dev/ttyUSB0) or a COM name on Windows; Android has
// no path and locates the hardware by the `usb` triple instead.
//
// KeepSecs is how long the serial port stays open after the last client
// disconnects (default 60). Opening a real UART toggles DTR and resets many
// boards (Arduino etc.), so the port is kept open for a while instead of being
// closed on every disconnect.
type SerialSpec struct {
	Port     string   `json:"port,omitempty"`
	USB      *USBSpec `json:"usb,omitempty"`
	Baud     int      `json:"baud"`
	DataBits int      `json:"dataBits"`
	Parity   string   `json:"parity"`   // none | even | odd
	StopBits int      `json:"stopBits"` // 1 | 2
	Flow     string   `json:"flow"`     // none | rtscts | xonxoff
	KeepSecs int      `json:"keepSecs,omitempty"`
}

// Normalize fills in the serial defaults and canonicalises enum spellings.
func (s *SerialSpec) Normalize() {
	if s == nil {
		return
	}
	if s.Baud == 0 {
		s.Baud = DefaultSerialBaud
	}
	if s.DataBits == 0 {
		s.DataBits = DefaultSerialDataBits
	}
	if s.StopBits == 0 {
		s.StopBits = DefaultSerialStopBits
	}
	if s.Parity == "" {
		s.Parity = DefaultSerialParity
	}
	if s.Flow == "" {
		s.Flow = DefaultSerialFlow
	}
	if s.KeepSecs <= 0 {
		s.KeepSecs = DefaultSerialKeepSecs
	}
	s.Port = strings.TrimSpace(s.Port)
	s.Parity = strings.ToLower(strings.TrimSpace(s.Parity))
	s.Flow = strings.ToLower(strings.TrimSpace(s.Flow))
}

// EffectiveKeepSecs returns the configured keep-open duration or its default.
func (s SerialSpec) EffectiveKeepSecs() int {
	if s.KeepSecs > 0 {
		return s.KeepSecs
	}
	return DefaultSerialKeepSecs
}

// Validate checks the serial shape: a port path or a USB triple, plus the
// parameter ranges a real UART accepts. It validates a normalized copy so a
// spec that omits the optional fields is still valid.
func (s SerialSpec) Validate() error { //nolint:gocyclo // many independent branches; splitting would obscure the flow
	cp := s
	cp.Normalize()
	port := strings.TrimSpace(cp.Port)
	if port == "" && cp.USB == nil {
		return fmt.Errorf("%w: a serial target needs a port or a usb id", ErrInvalidSerial)
	}
	if len(port) > 128 || strings.ContainsAny(port, "\x00\n\r") {
		return fmt.Errorf("%w: invalid serial port path", ErrInvalidSerial)
	}
	if u := cp.USB; u != nil {
		if u.VID < 0 || u.VID > 0xffff || u.PID < 0 || u.PID > 0xffff {
			return fmt.Errorf("%w: usb vid/pid must be 0-65535", ErrInvalidSerial)
		}
		if len(u.Serial) > 64 || strings.ContainsAny(u.Serial, "\x00\n\r") {
			return fmt.Errorf("%w: invalid usb serial", ErrInvalidSerial)
		}
	}
	if cp.Baud < 50 || cp.Baud > 4000000 {
		return fmt.Errorf("%w: baud must be 50-4000000", ErrInvalidSerial)
	}
	if cp.DataBits < 5 || cp.DataBits > 8 {
		return fmt.Errorf("%w: dataBits must be 5-8", ErrInvalidSerial)
	}
	if cp.Parity != "none" && cp.Parity != "even" && cp.Parity != "odd" {
		return fmt.Errorf("%w: parity must be none/even/odd", ErrInvalidSerial)
	}
	if cp.StopBits != 1 && cp.StopBits != 2 {
		return fmt.Errorf("%w: stopBits must be 1 or 2", ErrInvalidSerial)
	}
	if cp.Flow != "none" && cp.Flow != "rtscts" && cp.Flow != "xonxoff" {
		return fmt.Errorf("%w: flow must be none/rtscts/xonxoff", ErrInvalidSerial)
	}
	return nil
}

// OpenParams renders the spec as the `params` map of a device stream_open frame
// (keys mirror what the connector's serial reader expects: data_bits, etc.).
func (s SerialSpec) OpenParams() map[string]any {
	cp := s
	cp.Normalize()
	params := map[string]any{
		"port":      cp.Port,
		"baud":      cp.Baud,
		"data_bits": cp.DataBits,
		"parity":    cp.Parity,
		"stop_bits": cp.StopBits,
		"flow":      cp.Flow,
	}
	if cp.USB != nil {
		params["usb"] = map[string]any{"vid": cp.USB.VID, "pid": cp.USB.PID, "serial": cp.USB.Serial}
	}
	return params
}

// Key is the canonical identity used to dedupe serial mappings.
func (s SerialSpec) Key() string {
	if p := strings.TrimSpace(s.Port); p != "" {
		return "serial:" + p
	}
	if s.USB != nil {
		return fmt.Sprintf("serial:usb:%d:%d:%s", s.USB.VID, s.USB.PID, s.USB.Serial)
	}
	return "serial:?"
}

// TargetLabel is the human-facing "what does this point at" string.
func (s SerialSpec) TargetLabel() string {
	cp := s
	cp.Normalize()
	if cp.Port != "" {
		letter := "N"
		switch cp.Parity {
		case "even":
			letter = "E"
		case "odd":
			letter = "O"
		}
		return fmt.Sprintf("%s @ %d %d%s%d", cp.Port, cp.Baud, cp.DataBits, letter, cp.StopBits)
	}
	if cp.USB != nil {
		return fmt.Sprintf("USB %04x:%04x", cp.USB.VID, cp.USB.PID)
	}
	return ""
}

// MarshalJSON serializes the normalized spec.
func (s SerialSpec) MarshalJSON() ([]byte, error) {
	cp := s
	cp.Normalize()
	type plain SerialSpec
	return json.Marshal(plain(cp))
}

// Endpoint is the host:port label for TCP targets; kept here so helpers that
// format both TCP and serial targets share one shape.
func Endpoint(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}
