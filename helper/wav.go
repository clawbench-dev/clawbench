package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

const audioRate = 16000

// readWav reads a 16 kHz mono 16-bit PCM wav into float32 samples in [-1, 1].
// The pipeline always hands us exactly this shape (ffmpeg -ar 16000 -ac 1
// -c:a pcm_s16le), so anything else is a programming error, not a user error.
func readWav(path string) ([]float32, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) < 12 || string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return nil, errors.New("not a RIFF/WAVE file")
	}

	var (
		channels, bits, rate int
		data                 []byte
	)
	for off := 12; off+8 <= len(raw); {
		id := string(raw[off : off+4])
		size := int(binary.LittleEndian.Uint32(raw[off+4 : off+8]))
		body := off + 8
		if body+size > len(raw) {
			size = len(raw) - body
		}
		switch id {
		case "fmt ":
			if size < 16 {
				return nil, errors.New("short fmt chunk")
			}
			format := binary.LittleEndian.Uint16(raw[body : body+2])
			channels = int(binary.LittleEndian.Uint16(raw[body+2 : body+4]))
			rate = int(binary.LittleEndian.Uint32(raw[body+4 : body+8]))
			bits = int(binary.LittleEndian.Uint16(raw[body+14 : body+16]))
			if format != 1 {
				return nil, fmt.Errorf("unsupported wav format %d (want PCM)", format)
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
		return nil, fmt.Errorf("wav has %d channels (want mono)", channels)
	}
	if bits != 16 {
		return nil, fmt.Errorf("wav has %d bits per sample (want 16)", bits)
	}
	if rate != audioRate {
		return nil, fmt.Errorf("wav sample rate is %d (want %d)", rate, audioRate)
	}
	if len(data) < 2 {
		return nil, errors.New("wav has no audio")
	}

	out := make([]float32, len(data)/2)
	for i := range out {
		out[i] = float32(int16(binary.LittleEndian.Uint16(data[i*2:]))) / 32768
	}
	return out, nil
}

// clampRange turns seconds into a sample range, clamped to the file.
func clampRange(n, rate int, start, end float64) (int, int, error) {
	if start < 0 || end < 0 {
		return 0, 0, errors.New("negative time range")
	}
	lo := int(start * float64(rate))
	hi := n
	if end > 0 {
		hi = int(end * float64(rate))
	}
	if lo > n {
		lo = n
	}
	if hi > n {
		hi = n
	}
	if hi-lo < rate/10 {
		return 0, 0, errors.New("audio range is shorter than 100 ms")
	}
	return lo, hi, nil
}
