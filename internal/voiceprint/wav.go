package voiceprint

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// ParseWAV extracts 16 kHz mono 16-bit PCM from a RIFF/WAVE payload. The
// browser records through PcmStreamer, which already produces exactly this
// shape (see web/src/utils/pcmCapture.ts), so anything else is a client bug.
func ParseWAV(raw []byte) ([]byte, int, error) { //nolint:gocyclo // flat sequence of independent header checks
	if len(raw) < 12 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return nil, 0, errors.New("not a RIFF/WAVE file")
	}
	var (
		channels, bits, rate int
		data                 []byte
	)
	for off := 12; off+8 <= len(raw); {
		id := string(raw[off : off+4])
		size := int(binary.LittleEndian.Uint32(raw[off+4 : off+8]))
		body := off + 8
		if size < 0 || body+size > len(raw) {
			size = len(raw) - body
		}
		switch id {
		case "fmt ":
			if size < 16 {
				return nil, 0, errors.New("short fmt chunk")
			}
			format := binary.LittleEndian.Uint16(raw[body : body+2])
			channels = int(binary.LittleEndian.Uint16(raw[body+2 : body+4]))
			rate = int(binary.LittleEndian.Uint32(raw[body+4 : body+8]))
			bits = int(binary.LittleEndian.Uint16(raw[body+14 : body+16]))
			if format != 1 {
				return nil, 0, fmt.Errorf("unsupported wav format %d", format)
			}
		case "data":
			data = raw[body : body+size]
		}
		off = body + size
		if size%2 == 1 {
			off++
		}
	}
	if channels != 1 {
		return nil, 0, fmt.Errorf("wav has %d channels (want mono)", channels)
	}
	if bits != 16 {
		return nil, 0, fmt.Errorf("wav has %d bits per sample (want 16)", bits)
	}
	if rate != 16000 {
		return nil, 0, fmt.Errorf("wav sample rate is %d (want 16000)", rate)
	}
	if len(data) < 3200 {
		return nil, 0, errors.New("recording is shorter than 100 ms")
	}
	return data, rate, nil
}
