package live

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// riffChunk builds one chunk: id + little-endian size + payload, plus the
// padding byte RIFF puts after an odd-sized payload.
func riffChunk(id string, payload []byte) []byte {
	out := make([]byte, 8, 8+len(payload)+1)
	copy(out[0:4], id)
	binary.LittleEndian.PutUint32(out[4:8], uint32(len(payload)))
	out = append(out, payload...)
	if len(payload)%2 == 1 {
		out = append(out, 0)
	}
	return out
}

// wavFile wraps chunks in a RIFF/WAVE header, the way ffmpeg writes them.
func wavFile(chunks ...[]byte) []byte {
	body := []byte("WAVE")
	for _, c := range chunks {
		body = append(body, c...)
	}
	out := []byte("RIFF")
	out = binary.LittleEndian.AppendUint32(out, uint32(len(body)))
	return append(out, body...)
}

func fmtChunk() []byte {
	p := make([]byte, 16)
	binary.LittleEndian.PutUint16(p[0:2], 1)                            // PCM
	binary.LittleEndian.PutUint16(p[2:4], 1)                            // mono
	binary.LittleEndian.PutUint32(p[4:8], uint32(diarizeSampleRate))    // sample rate
	binary.LittleEndian.PutUint32(p[8:12], uint32(diarizeSampleRate*2)) // byte rate
	binary.LittleEndian.PutUint16(p[12:14], 2)                          // block align
	binary.LittleEndian.PutUint16(p[14:16], 16)                         // bits per sample
	return riffChunk("fmt ", p)
}

// samples returns four 16-bit little-endian samples: 0x1234, -2, 0, 32767.
func samples() []byte {
	out := make([]byte, 0, 8)
	for _, s := range []int16{0x1234, -2, 0, 32767} {
		out = binary.LittleEndian.AppendUint16(out, uint16(s))
	}
	return out
}

func writeTempWav(t *testing.T, raw []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "channel.wav")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write wav: %v", err)
	}
	return path
}

// TestReadWavPCM_CanonicalHeader covers the textbook 44-byte file: RIFF, fmt,
// data with nothing in between.
func TestReadWavPCM_CanonicalHeader(t *testing.T) {
	pcm := samples()
	raw := wavFile(fmtChunk(), riffChunk("data", pcm))
	if dataAt := bytes.Index(raw, []byte("data")); dataAt != 36 {
		t.Fatalf("fixture is not the canonical layout: data at %#x, want 0x24", dataAt)
	}

	got, err := readWavPCM(writeTempWav(t, raw))
	if err != nil {
		t.Fatalf("readWavPCM: %v", err)
	}
	if !bytes.Equal(got, pcm) {
		t.Fatalf("samples = %x, want %x", got, pcm)
	}
	if binary.LittleEndian.Uint16(got[0:2]) != 0x1234 {
		t.Fatalf("first sample = %#x, want 0x1234", binary.LittleEndian.Uint16(got[0:2]))
	}
}

// TestReadWavPCM_LISTChunkBeforeData replicates ffmpeg 6.1.1 output: a LIST
// chunk holding an odd-length ISFT string sits between fmt and data, so the
// samples start at 0x4e and not at 0x2c.
func TestReadWavPCM_LISTChunkBeforeData(t *testing.T) {
	// LIST payload = list type "INFO" + an ISFT sub-chunk whose 13-byte payload
	// ("Lavf61.7.100\x00") is odd, so it carries one padding byte.
	info := append([]byte("INFO"), riffChunk("ISFT", []byte("Lavf61.7.100\x00"))...)
	pcm := samples()
	raw := wavFile(fmtChunk(), riffChunk("LIST", info), riffChunk("data", pcm))

	if dataAt := bytes.Index(raw, []byte("data")); dataAt != 0x46 {
		t.Fatalf("fixture is not the ffmpeg layout: data chunk at %#x, want 0x46", dataAt)
	}

	got, err := readWavPCM(writeTempWav(t, raw))
	if err != nil {
		t.Fatalf("readWavPCM: %v", err)
	}
	if !bytes.Equal(got, pcm) {
		t.Fatalf("samples = %x, want %x (the old 44-byte assumption returned %x)",
			got, pcm, raw[44:])
	}
	if binary.LittleEndian.Uint16(got[0:2]) != 0x1234 {
		t.Fatalf("first sample = %#x, want 0x1234", binary.LittleEndian.Uint16(got[0:2]))
	}
}

// TestReadWavPCM_NoDataChunk: a file with no data chunk must be an error, never
// an empty sample stream that reads as "silent recording".
func TestReadWavPCM_NoDataChunk(t *testing.T) {
	raw := wavFile(fmtChunk())
	_, err := readWavPCM(writeTempWav(t, raw))
	if err == nil {
		t.Fatal("expected an error for a wav without a data chunk")
	}
	if !strings.Contains(err.Error(), "no data chunk") {
		t.Fatalf("err = %v, want it to name the missing data chunk", err)
	}
}

// chunkWithSize writes a chunk whose declared size is whatever the caller
// wants, so fixtures can carry sizes a real length can never be.
func chunkWithSize(id string, size uint32, payload []byte) []byte {
	out := make([]byte, 8, 8+len(payload))
	copy(out[0:4], id)
	binary.LittleEndian.PutUint32(out[4:8], size)
	return append(out, payload...)
}

// TestReadWavPCM_StreamingDataSize: a recorder that has not finalized its header
// writes the data chunk size as 0xFFFFFFFF, meaning "read to the end of the
// file". Calling that truncated would point at a broken file that is not broken.
func TestReadWavPCM_StreamingDataSize(t *testing.T) {
	pcm := samples()
	raw := wavFile(fmtChunk(), chunkWithSize("data", 0xFFFFFFFF, pcm))

	got, err := readWavPCM(writeTempWav(t, raw))
	if err != nil {
		t.Fatalf("readWavPCM: %v", err)
	}
	if !bytes.Equal(got, pcm) {
		t.Fatalf("samples = %x, want %x", got, pcm)
	}

	// The sentinel is honored on the data chunk alone: any other chunk
	// declaring it is still corruption, not a length-less payload.
	other := wavFile(fmtChunk(), chunkWithSize("junk", 0xFFFFFFFF, pcm))
	if _, err := readWavPCM(writeTempWav(t, other)); err == nil {
		t.Fatal("expected an error: the streaming sentinel is data-only")
	}
}

// TestReadWavPCM_TruncatedDataChunk: a data chunk claiming more bytes than the
// file holds is corrupt; returning the short tail would shift nothing visible
// but hand the diarizer half a file.
func TestReadWavPCM_TruncatedDataChunk(t *testing.T) {
	raw := wavFile(fmtChunk(), riffChunk("data", samples()))
	raw = raw[:len(raw)-3]
	if _, err := readWavPCM(writeTempWav(t, raw)); err == nil {
		t.Fatal("expected an error for a truncated data chunk")
	}
}

// TestReadWavPCM_NotWav keeps the two cheap sanity checks honest.
func TestReadWavPCM_NotWav(t *testing.T) {
	for name, raw := range map[string][]byte{
		"empty":      {},
		"riffe-only": append([]byte("RIFF"), make([]byte, 20)...),
		"not riff":   append([]byte("RIFX"), make([]byte, 40)...),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := readWavPCM(writeTempWav(t, raw)); err == nil {
				t.Fatal("expected an error for a non-wav file")
			}
		})
	}
}
