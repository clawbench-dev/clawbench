package stt

import (
	"context"
	"encoding/binary"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCurrentProvider(t *testing.T) {
	orig := Current()
	t.Cleanup(func() { SetCurrent(orig) })

	require.NotNil(t, Current(), "there is a default provider")

	p := &fakeProvider{}
	SetCurrent(p)
	assert.Same(t, p, Current())
}

type fakeProvider struct{}

func (fakeProvider) Transcribe(_ context.Context, _ io.Reader, _ string) (string, error) {
	return "", nil
}

func TestPeakRMS(t *testing.T) {
	for _, tc := range []struct {
		name string
		pcm  []byte
		want float64
	}{
		{"empty", nil, 0},
		{"single byte is not a sample", []byte{1}, 0},
		{"half scale", []byte{0x00, 0x40}, 0.5},
		{"negative peaks folded to magnitude", []byte{0x00, 0xC0}, 0.5},
	} {
		assert.InDelta(t, tc.want, PeakRMS(tc.pcm), 0.001, tc.name)
	}
}

func TestWAVFromPCM(t *testing.T) {
	pcm := []byte{1, 2, 3, 4}
	for _, tc := range []struct {
		name     string
		rate     int
		wantRate uint32
	}{
		{"requested rate", 16000, 16000},
		{"zero rate falls back to 16kHz", 0, 16000},
		{"out-of-range rate falls back to 16kHz", 999_999, 16000},
	} {
		out := WAVFromPCM(pcm, tc.rate)
		require.Len(t, out, 44+len(pcm), tc.name)
		assert.Equal(t, "RIFF", string(out[0:4]), tc.name)
		assert.Equal(t, "WAVE", string(out[8:12]), tc.name)
		assert.Equal(t, "fmt ", string(out[12:16]), tc.name)
		assert.Equal(t, "data", string(out[36:40]), tc.name)
		assert.Equal(t, tc.wantRate, binary.LittleEndian.Uint32(out[24:28]), tc.name+": sample rate")
		assert.Equal(t, uint32(len(pcm)), binary.LittleEndian.Uint32(out[40:44]), tc.name+": data size")
		assert.Equal(t, pcm, out[44:], tc.name)
	}
}
