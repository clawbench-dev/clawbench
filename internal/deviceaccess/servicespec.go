package deviceaccess

import (
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// Service protocols. The set is closed: a device service is either a TCP
// endpoint on the device's network (ssh) or a serial port on the device itself.
const (
	ProtoSSH    = "ssh"
	ProtoSerial = "serial"
)

// Serial parameter defaults: the most common console configuration (115200 8N1,
// no flow control). Every field is overridable per service.
const (
	defaultBaud      = 115200
	defaultDataBits  = 8
	defaultStopBits  = 1
	serialParityNone = "none"
)

// SerialSpec describes one serial port on a device. `Port` is a device path on
// Linux/macOS (/dev/ttyUSB0) and a COM name on Windows (COM3); Android has no
// path and locates the hardware through the `usb` triple instead.
//
// The baud/format fields are fixed at stream-open time (a serial port carries no
// per-byte metadata), which is why they live on the service record rather than
// on each stream.
type SerialSpec struct {
	Port     string   `json:"port,omitempty"`
	USB      *USBSpec `json:"usb,omitempty"`
	Baud     int      `json:"baud"`
	DataBits int      `json:"data_bits"`
	Parity   string   `json:"parity"`    // none | even | odd
	StopBits int      `json:"stop_bits"` // 1 | 2
	Flow     string   `json:"flow"`      // none | rtscts | xonxoff
}

// USBSpec identifies a USB-serial chip on a device that has no stable port path
// (Android). The server only shape-checks it; the device resolves it.
type USBSpec struct {
	VID    int    `json:"vid"`
	PID    int    `json:"pid"`
	Serial string `json:"serial,omitempty"`
}

// ServiceSpec is the protocol-specific target description stored in the
// device_services.spec column.
//
//	ssh:    {"host":"192.168.1.10","port":22}
//	serial: {"port":"/dev/ttyUSB0","baud":115200,"data_bits":8,"parity":"none","stop_bits":1,"flow":"none"}
//
// The two shapes share the JSON key `port` with different types, so the
// (un)marshalers below switch on which shape is present rather than using
// struct tags.
type ServiceSpec struct {
	// TCP fields (ssh).
	Host string
	Port int
	// Serial fields (serial). Nil for an ssh service.
	Serial *SerialSpec
}

// IsSerial reports whether this spec describes a serial target.
func (s ServiceSpec) IsSerial() bool { return s.Serial != nil }

// MarshalJSON writes the ssh shape or the serial shape.
func (s ServiceSpec) MarshalJSON() ([]byte, error) {
	if s.Serial != nil {
		return json.Marshal(s.Serial)
	}
	return json.Marshal(struct {
		Host string `json:"host"`
		Port int    `json:"port"`
	}{Host: s.Host, Port: s.Port})
}

// UnmarshalJSON reads either shape. A serial spec is recognized by having a
// string `port` or any serial parameter (baud / data_bits / ...).
func (s *ServiceSpec) UnmarshalJSON(raw []byte) error {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return err
	}
	if isSerialShape(probe) {
		var ser SerialSpec
		if err := json.Unmarshal(raw, &ser); err != nil {
			return err
		}
		*s = ServiceSpec{Serial: &ser}
		return nil
	}
	var tcp struct {
		Host string `json:"host"`
		Port int    `json:"port"`
	}
	if err := json.Unmarshal(raw, &tcp); err != nil {
		return err
	}
	*s = ServiceSpec{Host: tcp.Host, Port: tcp.Port}
	return nil
}

// isSerialShape decides which of the two shapes a spec JSON is.
func isSerialShape(probe map[string]json.RawMessage) bool {
	if p, ok := probe["port"]; ok {
		// A string port is a serial path; a number is a TCP port.
		trimmed := strings.TrimSpace(string(p))
		if strings.HasPrefix(trimmed, `"`) {
			return true
		}
	}
	for _, k := range []string{"baud", "data_bits", "stop_bits", "parity", "flow", "usb"} {
		if _, ok := probe[k]; ok {
			return true
		}
	}
	return false
}

// SpecKey is the canonical, deduplicated identity of a service target: the
// UNIQUE(project_id, device_id, spec_key) constraint is on this string.
//
//	ssh    -> tcp:192.168.1.10:22
//	serial -> serial:/dev/ttyUSB0
//	          serial:usb:6790:29987:<serial>  (Android: no path, chip by VID/PID)
func (s ServiceSpec) SpecKey(protocol string) string {
	if protocol == ProtoSerial && s.Serial != nil {
		if p := strings.TrimSpace(s.Serial.Port); p != "" {
			return "serial:" + p
		}
		if s.Serial.USB != nil {
			return fmt.Sprintf("serial:usb:%d:%d:%s", s.Serial.USB.VID, s.Serial.USB.PID, s.Serial.USB.Serial)
		}
		return ""
	}
	return fmt.Sprintf("tcp:%s:%d", strings.ToLower(strings.TrimSpace(s.Host)), s.Port)
}

// normalise fills in the serial defaults and canonicalises enum spellings, so a
// spec with omitted optional fields and one with them spelled out produce the
// same spec_key (and therefore collide on the unique constraint).
func (s *ServiceSpec) normalise(protocol string) {
	if protocol != ProtoSerial || s.Serial == nil {
		return
	}
	if s.Serial.Baud == 0 {
		s.Serial.Baud = defaultBaud
	}
	if s.Serial.DataBits == 0 {
		s.Serial.DataBits = defaultDataBits
	}
	if s.Serial.StopBits == 0 {
		s.Serial.StopBits = defaultStopBits
	}
	if s.Serial.Parity == "" {
		s.Serial.Parity = serialParityNone
	}
	if s.Serial.Flow == "" {
		s.Serial.Flow = serialParityNone
	}
	s.Serial.Port = strings.TrimSpace(s.Serial.Port)
}

// Validate checks a spec against its protocol. The ssh branch keeps the
// existing host rules (loopback / link-local / metadata addresses refused); the
// serial branch checks the parameter ranges a real UART accepts.
func (s ServiceSpec) Validate(protocol string) error {
	// Validate a NORMALIZED copy: a spec that omits the optional serial fields
	// (baud/data_bits/...) is valid — they default to 115200 8N1. The caller
	// normalizes the stored copy separately; doing it here keeps a direct
	// Validate() from rejecting a perfectly good partial spec.
	if protocol == ProtoSerial && s.Serial != nil {
		cp := *s.Serial
		s.Serial = &cp
		s.normalise(protocol)
	}
	switch protocol {
	case ProtoSSH:
		return s.validateSSH()
	case ProtoSerial:
		if s.Serial == nil {
			return fmt.Errorf("%w: a serial service needs a serial spec", ErrInvalid)
		}
		return s.Serial.validate()
	default:
		return fmt.Errorf("%w: unknown protocol %q", ErrInvalid, protocol)
	}
}

// validateSSH checks the TCP shape of a service target.
func (s ServiceSpec) validateSSH() error {
	if s.Serial != nil {
		return fmt.Errorf("%w: an ssh service cannot carry serial fields", ErrInvalid)
	}
	if !validTargetHost(strings.TrimSpace(s.Host)) {
		return fmt.Errorf("%w: invalid host", ErrInvalid)
	}
	if s.Port < 1 || s.Port > 65535 {
		return fmt.Errorf("%w: port must be 1-65535", ErrInvalid)
	}
	return nil
}

// validate checks the serial shape: a port path or a USB triple, plus the
// parameter ranges a real UART accepts.
func (s *SerialSpec) validate() error {
	if err := s.validateTarget(); err != nil {
		return err
	}
	return s.validateParams()
}

// validateTarget checks the port path / USB triple shape.
func (s *SerialSpec) validateTarget() error {
	port := strings.TrimSpace(s.Port)
	// A port path is the Linux/macOS/Windows way; a USB triple is the Android
	// way (no stable path). One of the two must be present.
	if port == "" && s.USB == nil {
		return fmt.Errorf("%w: a serial service needs a port or a usb id", ErrInvalid)
	}
	if len(port) > 128 || strings.ContainsAny(port, "\x00\n\r") {
		return fmt.Errorf("%w: invalid serial port path", ErrInvalid)
	}
	if u := s.USB; u != nil {
		if u.VID < 0 || u.VID > 0xffff || u.PID < 0 || u.PID > 0xffff {
			return fmt.Errorf("%w: usb vid/pid must be 0-65535", ErrInvalid)
		}
		if len(u.Serial) > 64 || strings.ContainsAny(u.Serial, "\x00\n\r") {
			return fmt.Errorf("%w: invalid usb serial", ErrInvalid)
		}
	}
	return nil
}

// validateParams checks the UART parameter ranges.
func (s *SerialSpec) validateParams() error {
	if s.Baud < 50 || s.Baud > 4000000 {
		return fmt.Errorf("%w: baud must be 50-4000000", ErrInvalid)
	}
	if s.DataBits < 5 || s.DataBits > 8 {
		return fmt.Errorf("%w: data_bits must be 5-8", ErrInvalid)
	}
	if s.Parity != serialParityNone && s.Parity != "even" && s.Parity != "odd" {
		return fmt.Errorf("%w: parity must be none/even/odd", ErrInvalid)
	}
	if s.StopBits != 1 && s.StopBits != 2 {
		return fmt.Errorf("%w: stop_bits must be 1 or 2", ErrInvalid)
	}
	if s.Flow != serialParityNone && s.Flow != "rtscts" && s.Flow != "xonxoff" {
		return fmt.Errorf("%w: flow must be none/rtscts/xonxoff", ErrInvalid)
	}
	return nil
}

// encodeSpec normalises and marshals a spec for storage.
func encodeSpec(s ServiceSpec, protocol string) (string, error) {
	s.normalise(protocol)
	raw, err := json.Marshal(s)
	if err != nil {
		return "", fmt.Errorf("encode service spec: %w", err)
	}
	return string(raw), nil
}

// decodeSpec parses a stored spec. A row written by the pre-spec schema has no
// spec column value; decodeSpec then reconstructs the ssh shape from the legacy
// host/port arguments.
func decodeSpec(raw, legacyHost string, legacyPort int) (ServiceSpec, error) {
	if strings.TrimSpace(raw) != "" {
		var s ServiceSpec
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			return ServiceSpec{}, fmt.Errorf("decode service spec: %w", err)
		}
		return s, nil
	}
	if legacyHost != "" {
		return ServiceSpec{Host: legacyHost, Port: legacyPort}, nil
	}
	return ServiceSpec{}, nil
}

// TargetLabel is the human-facing "what does this service point at" string the
// list endpoints return, so the UI does not have to know the spec shape.
func (s ServiceSpec) TargetLabel(protocol string) string {
	if protocol == ProtoSerial && s.Serial != nil {
		if s.Serial.Port != "" {
			return fmt.Sprintf("%s @ %d %d%s%d", s.Serial.Port, s.Serial.Baud,
				s.Serial.DataBits, parityLetter(s.Serial.Parity), s.Serial.StopBits)
		}
		if s.Serial.USB != nil {
			return fmt.Sprintf("USB %04x:%04x", s.Serial.USB.VID, s.Serial.USB.PID)
		}
		return ""
	}
	return net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
}

func parityLetter(p string) string {
	switch p {
	case "even":
		return "E"
	case "odd":
		return "O"
	default:
		return "N"
	}
}

// OpenParams renders a spec as the open-parameters map the device receives in
// the stream_open frame. The device uses it to open the right port with the
// right baud/format; the service record stays authoritative (the device may
// also look it up by service_id).
func OpenParams(spec ServiceSpec) map[string]any {
	if spec.Serial == nil {
		return nil
	}
	params := map[string]any{
		"port":      spec.Serial.Port,
		"baud":      spec.Serial.Baud,
		"data_bits": spec.Serial.DataBits,
		"parity":    spec.Serial.Parity,
		"stop_bits": spec.Serial.StopBits,
		"flow":      spec.Serial.Flow,
	}
	if u := spec.Serial.USB; u != nil {
		params["usb"] = map[string]any{"vid": u.VID, "pid": u.PID, "serial": u.Serial}
	}
	return params
}
