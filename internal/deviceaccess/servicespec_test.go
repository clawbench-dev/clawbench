package deviceaccess

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServiceSpec_SSHShapeRoundTrips(t *testing.T) {
	spec := ServiceSpec{Host: "192.168.1.10", Port: 22}
	raw, err := json.Marshal(spec)
	require.NoError(t, err)
	assert.JSONEq(t, `{"host":"192.168.1.10","port":22}`, string(raw))

	var back ServiceSpec
	require.NoError(t, json.Unmarshal(raw, &back))
	assert.Equal(t, "192.168.1.10", back.Host)
	assert.Equal(t, 22, back.Port)
	assert.False(t, back.IsSerial())
	assert.Equal(t, "tcp:192.168.1.10:22", spec.SpecKey(ProtoSSH))
	assert.Equal(t, "192.168.1.10:22", spec.TargetLabel(ProtoSSH))
}

func TestServiceSpec_SerialShapeRoundTrips(t *testing.T) {
	spec := ServiceSpec{Serial: &SerialSpec{
		Port: "/dev/ttyUSB0", Baud: 115200, DataBits: 8, Parity: "none", StopBits: 1, Flow: "none",
	}}
	raw, err := json.Marshal(spec)
	require.NoError(t, err)
	// The serial shape has a STRING `port`, the ssh one a number — the two must
	// stay distinguishable on the wire.
	assert.Contains(t, string(raw), `"port":"/dev/ttyUSB0"`)

	var back ServiceSpec
	require.NoError(t, json.Unmarshal(raw, &back))
	require.NotNil(t, back.Serial)
	assert.True(t, back.IsSerial())
	assert.Equal(t, "/dev/ttyUSB0", back.Serial.Port)
	assert.Equal(t, 115200, back.Serial.Baud)
	assert.Equal(t, "serial:/dev/ttyUSB0", spec.SpecKey(ProtoSerial))
}

func TestServiceSpec_SerialDefaults(t *testing.T) {
	// Only the port is given: the rest must normalise to 115200 8N1 none.
	spec := ServiceSpec{Serial: &SerialSpec{Port: "/dev/ttyUSB0"}}
	require.NoError(t, spec.Validate(ProtoSerial))
	raw, err := encodeSpec(spec, ProtoSerial)
	require.NoError(t, err)
	var back ServiceSpec
	require.NoError(t, json.Unmarshal([]byte(raw), &back))
	assert.Equal(t, 115200, back.Serial.Baud)
	assert.Equal(t, 8, back.Serial.DataBits)
	assert.Equal(t, 1, back.Serial.StopBits)
	assert.Equal(t, "none", back.Serial.Parity)
	assert.Equal(t, "none", back.Serial.Flow)
}

func TestServiceSpec_SerialUSBKey(t *testing.T) {
	// Android: no port path, the chip is located by VID/PID.
	spec := ServiceSpec{Serial: &SerialSpec{USB: &USBSpec{VID: 6790, PID: 29987}}}
	require.NoError(t, spec.Validate(ProtoSerial))
	assert.Equal(t, "serial:usb:6790:29987:", spec.SpecKey(ProtoSerial))
}

func TestServiceSpec_Validation(t *testing.T) {
	// ssh: bad host / port.
	assert.Error(t, ServiceSpec{Host: "localhost", Port: 22}.Validate(ProtoSSH))
	assert.Error(t, ServiceSpec{Host: "192.168.1.10", Port: 0}.Validate(ProtoSSH))
	assert.Error(t, ServiceSpec{Serial: &SerialSpec{Port: "/dev/ttyUSB0"}}.Validate(ProtoSSH),
		"an ssh spec must not carry serial fields")

	// serial: needs a port or a usb id; params in range.
	assert.Error(t, ServiceSpec{Serial: &SerialSpec{}}.Validate(ProtoSerial), "no port and no usb")
	assert.Error(t, ServiceSpec{Serial: &SerialSpec{Port: "/dev/ttyUSB0", Baud: 1}}.Validate(ProtoSerial))
	assert.Error(t, ServiceSpec{Serial: &SerialSpec{Port: "/dev/ttyUSB0", DataBits: 9}}.Validate(ProtoSerial))
	assert.Error(t, ServiceSpec{Serial: &SerialSpec{Port: "/dev/ttyUSB0", Parity: "mark"}}.Validate(ProtoSerial))
	assert.Error(t, ServiceSpec{Serial: &SerialSpec{Port: "/dev/ttyUSB0", StopBits: 3}}.Validate(ProtoSerial))
	assert.Error(t, ServiceSpec{Serial: &SerialSpec{Port: "/dev/ttyUSB0", Flow: "dtr"}}.Validate(ProtoSerial))
	assert.Error(t, ServiceSpec{Serial: &SerialSpec{USB: &USBSpec{VID: 70000}}}.Validate(ProtoSerial))

	// unknown protocol.
	assert.Error(t, ServiceSpec{Host: "192.168.1.10", Port: 22}.Validate("http"))
}

func TestOpenParams_Serial(t *testing.T) {
	spec := ServiceSpec{Serial: &SerialSpec{
		Port: "/dev/ttyUSB0", Baud: 9600, DataBits: 7, Parity: "even", StopBits: 2, Flow: "rtscts",
	}}
	params := OpenParams(spec)
	require.NotNil(t, params)
	assert.Equal(t, "/dev/ttyUSB0", params["port"])
	assert.Equal(t, 9600, params["baud"])
	assert.Equal(t, 7, params["data_bits"])
	assert.Equal(t, "even", params["parity"])
	assert.Equal(t, 2, params["stop_bits"])
	assert.Equal(t, "rtscts", params["flow"])

	// an ssh spec has no serial params.
	assert.Nil(t, OpenParams(ServiceSpec{Host: "192.168.1.10", Port: 22}))
}
