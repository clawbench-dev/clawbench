package voiceprint

import (
	"encoding/binary"
	"testing"
)

// makeWAV builds a 16 kHz mono 16-bit PCM wav with n silent samples.
func makeWAV(n int) []byte {
	data := make([]byte, n*2)
	out := make([]byte, 44+len(data))
	copy(out[0:], "RIFF")
	binary.LittleEndian.PutUint32(out[4:], uint32(36+len(data)))
	copy(out[8:], "WAVE")
	copy(out[12:], "fmt ")
	binary.LittleEndian.PutUint32(out[16:], 16)
	binary.LittleEndian.PutUint16(out[20:], 1)
	binary.LittleEndian.PutUint16(out[22:], 1)
	binary.LittleEndian.PutUint32(out[24:], 16000)
	binary.LittleEndian.PutUint32(out[28:], 32000)
	binary.LittleEndian.PutUint16(out[32:], 2)
	binary.LittleEndian.PutUint16(out[34:], 16)
	copy(out[36:], "data")
	binary.LittleEndian.PutUint32(out[40:], uint32(len(data)))
	copy(out[44:], data)
	return out
}

func TestParseWAV(t *testing.T) {
	pcm, rate, err := ParseWAV(makeWAV(16000))
	if err != nil {
		t.Fatal(err)
	}
	if rate != 16000 || len(pcm) != 32000 {
		t.Fatalf("rate=%d pcm=%d", rate, len(pcm))
	}
}

func TestParseWAVRejects(t *testing.T) {
	cases := map[string][]byte{
		"not riff":   []byte("hello"),
		"too short":  makeWAV(10),
		"empty data": makeWAV(0),
	}
	for name, raw := range cases {
		if _, _, err := ParseWAV(raw); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
}

func TestVectorRoundTrip(t *testing.T) {
	in := []float32{0.5, -0.25, 1}
	out, err := DecodeVector(EncodeVector(in))
	if err != nil {
		t.Fatal(err)
	}
	for i := range in {
		if in[i] != out[i] {
			t.Fatalf("index %d: %v != %v", i, in[i], out[i])
		}
	}
}
