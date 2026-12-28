package model

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeProtocolAndTargetKind(t *testing.T) {
	for in, want := range map[string]string{
		// The retired http/https/ssh spellings and anything unknown collapse
		// to plain TCP: what a TCP target speaks is probed, not stored.
		"http": ProtoTCP, "HTTPS": ProtoTCP,
		"ssh": ProtoTCP, "ftp": ProtoTCP, "": ProtoTCP,
		"Serial": ProtoSerial, " serial ": ProtoSerial, //nolint:gocritic // 首尾空格是这条用例要测的输入
	} {
		assert.Equal(t, want, NormalizeProtocol(in), "input %q", in)
	}
	assert.Equal(t, TargetKindBridge, NormalizeTargetKind(" BRIDGE "))
	assert.Equal(t, TargetKindLocal, NormalizeTargetKind("local"))
	assert.Equal(t, TargetKindLocal, NormalizeTargetKind(""))
}

func TestSerialSpecNormalizeAndDefaults(t *testing.T) {
	var nilSpec *SerialSpec
	nilSpec.Normalize() // 不 panic

	s := SerialSpec{Port: "  /dev/ttyUSB0  ", Parity: " EVEN ", Flow: " RTSCTS "}
	s.Normalize()
	assert.Equal(t, DefaultSerialBaud, s.Baud)
	assert.Equal(t, DefaultSerialDataBits, s.DataBits)
	assert.Equal(t, DefaultSerialStopBits, s.StopBits)
	assert.Equal(t, "even", s.Parity)
	assert.Equal(t, "rtscts", s.Flow)
	assert.Equal(t, DefaultSerialKeepSecs, s.KeepSecs)
	assert.Equal(t, "/dev/ttyUSB0", s.Port)

	custom := SerialSpec{Baud: 9600, DataBits: 7, StopBits: 2, Parity: "odd", Flow: "xonxoff", KeepSecs: 5}
	custom.Normalize()
	assert.Equal(t, 9600, custom.Baud)
	assert.Equal(t, 5, custom.EffectiveKeepSecs())
	assert.Equal(t, DefaultSerialKeepSecs, (SerialSpec{}).EffectiveKeepSecs())
}

func TestSerialSpecValidate(t *testing.T) {
	valid := []SerialSpec{
		{Port: "/dev/ttyUSB0"},
		{USB: &USBSpec{VID: 0x1a86, PID: 0x7523, Serial: "abc"}},
		{Port: "COM3", Baud: 9600, DataBits: 7, StopBits: 2, Parity: "odd", Flow: "xonxoff"},
	}
	for i, s := range valid {
		require.NoError(t, s.Validate(), "valid case %d", i)
	}

	bad := []SerialSpec{
		{},
		{Port: strings.Repeat("p", 129)},
		{Port: "a\nb"},
		{USB: &USBSpec{VID: -1}},
		{USB: &USBSpec{VID: 0x10000}},
		{USB: &USBSpec{PID: -1}},
		{USB: &USBSpec{PID: 0x10000}},
		{USB: &USBSpec{Serial: strings.Repeat("s", 65)}},
		{USB: &USBSpec{Serial: "a\rb"}},
		{Port: "p", Baud: 49},
		{Port: "p", Baud: 4000001},
		{Port: "p", DataBits: 4},
		{Port: "p", DataBits: 9},
		{Port: "p", Parity: "mark"},
		{Port: "p", StopBits: 3},
		{Port: "p", Flow: "dtr"},
	}
	for i, s := range bad {
		err := s.Validate()
		require.Error(t, err, "bad case %d", i)
		assert.True(t, errors.Is(err, ErrInvalidSerial), "bad case %d: %v", i, err)
	}
}

func TestSerialSpecOpenParamsKeyLabelMarshal(t *testing.T) {
	s := SerialSpec{Port: "/dev/ttyUSB0"}
	params := s.OpenParams()
	assert.Equal(t, "/dev/ttyUSB0", params["port"])
	assert.Equal(t, DefaultSerialBaud, params["baud"])
	assert.Equal(t, DefaultSerialDataBits, params["data_bits"])
	assert.Equal(t, DefaultSerialParity, params["parity"])
	assert.Equal(t, DefaultSerialStopBits, params["stop_bits"])
	assert.Equal(t, DefaultSerialFlow, params["flow"])
	_, hasUSB := params["usb"]
	assert.False(t, hasUSB)

	usb := SerialSpec{USB: &USBSpec{VID: 0x1234, PID: 0x5678, Serial: "xyz"}}
	up := usb.OpenParams()
	u, ok := up["usb"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, 0x1234, u["vid"])
	assert.Equal(t, 0x5678, u["pid"])
	assert.Equal(t, "xyz", u["serial"])

	assert.Equal(t, "serial:/dev/ttyUSB0", s.Key())
	assert.Equal(t, "serial:usb:4660:22136:xyz", usb.Key())
	assert.Equal(t, "serial:?", (SerialSpec{}).Key())

	assert.Equal(t, "/dev/ttyUSB0 @ 115200 8N1", s.TargetLabel())
	even := SerialSpec{Port: "COM1", Parity: "even"}
	assert.Equal(t, "COM1 @ 115200 8E1", even.TargetLabel())
	odd := SerialSpec{Port: "COM1", Parity: "odd"}
	assert.Equal(t, "COM1 @ 115200 8O1", odd.TargetLabel())
	assert.Equal(t, "USB 1234:5678", usb.TargetLabel())
	assert.Equal(t, "", (SerialSpec{}).TargetLabel())

	raw, err := json.Marshal(SerialSpec{Port: "/dev/ttyS0"})
	require.NoError(t, err)
	var decoded SerialSpec
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, DefaultSerialBaud, decoded.Baud)

	assert.Equal(t, "127.0.0.1:8080", Endpoint("127.0.0.1", 8080))
}
