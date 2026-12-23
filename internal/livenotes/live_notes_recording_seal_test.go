package livenotes

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The fixtures below reproduce what MediaRecorder writes: an EBML header, an
// open Segment, Info without a Duration, Tracks, and Clusters with no size.
// The codec payload is never decoded, so fake frames are enough.

var sealTestUnknownSize = []byte{0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}

func sealTestElement(id uint32, payload ...byte) []byte {
	return encodeLiveNoteElement(encodeEBMLID(id), payload)
}

func sealTestHeader() []byte {
	body := make([]byte, 0, 64)
	body = append(body, sealTestElement(0x4286, 1)...)                 // EBMLVersion
	body = append(body, sealTestElement(0x42F7, 1)...)                 // EBMLReadVersion
	body = append(body, sealTestElement(0x42F2, 4)...)                 // EBMLMaxIDLength
	body = append(body, sealTestElement(0x42F3, 8)...)                 // EBMLMaxSizeLength
	body = append(body, sealTestElement(0x4282, []byte("webm")...)...) // DocType
	body = append(body, sealTestElement(0x4287, 4)...)                 // DocTypeVersion
	body = append(body, sealTestElement(0x4285, 2)...)                 // DocTypeReadVersion
	return sealTestElement(ebmlIDHeader, body...)
}

func sealTestInfo() []byte {
	body := sealTestElement(ebmlIDTimecodeScale, 0x0F, 0x42, 0x40) // 1ms
	body = append(body, sealTestElement(ebmlIDMuxingApp, []byte("seal-test")...)...)
	body = append(body, sealTestElement(0x5741, []byte("seal-test")...)...)
	return sealTestElement(ebmlIDInfo, body...)
}

func sealTestTracks() []byte {
	video := sealTestElement(0xE0, append(
		sealTestElement(0xB0, 0x02, 0x80),    // PixelWidth 640
		sealTestElement(0xBA, 0x01, 0x68)..., // PixelHeight 360
	)...)
	entry := sealTestElement(ebmlIDTrackNumber, 1)
	entry = append(entry, sealTestElement(ebmlIDTrackType, 1)...) // video
	entry = append(entry, sealTestElement(0x86, []byte("V_VP8")...)...)
	entry = append(entry, video...)
	return sealTestElement(ebmlIDTracks, sealTestElement(ebmlIDTrackEntry, entry...)...)
}

// sealTestCluster writes an open Cluster, the way MediaRecorder does. Each
// relative time gets one BlockGroup (the form Chrome uses for video).
func sealTestCluster(timecode uint64, relatives ...int16) []byte {
	body := sealTestElement(ebmlIDTimecode, encodeLiveNoteUint(timecode)...)
	for _, rel := range relatives {
		block := []byte{0x81, byte(uint16(rel) >> 8), byte(uint16(rel)), 0x00, 0x11, 0x22, 0x33, 0x44}
		body = append(body, sealTestElement(ebmlIDBlockGroup, sealTestElement(ebmlIDBlock, block...)...)...)
	}
	out := append(encodeEBMLID(ebmlIDCluster), sealTestUnknownSize...)
	return append(out, body...)
}

// sealTestRecording assembles a MediaRecorder-like stream with two clusters.
// The furthest block is at 1000+33ms, and the frame before it is 33ms earlier.
func sealTestRecording() []byte {
	body := sealTestInfo()
	body = append(body, sealTestTracks()...)
	body = append(body, sealTestCluster(0, 0, 33)...)
	body = append(body, sealTestCluster(1000, 0, 33)...)
	out := append(sealTestHeader(), encodeEBMLID(ebmlIDSegment)...)
	out = append(out, sealTestUnknownSize...)
	return append(out, body...)
}

func writeSealTestFile(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "recording.webm")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

// sealTestChildren returns the child elements inside a top-level element.
func sealTestChildren(t *testing.T, data []byte) []byte {
	t.Helper()
	el, err := decodeLiveNoteElement(data)
	require.NoError(t, err)
	require.Equal(t, uint32(ebmlIDHeader), el.id)
	pos := el.header + el.size

	seg, err := decodeLiveNoteElement(data[pos:])
	require.NoError(t, err)
	require.Equal(t, uint32(ebmlIDSegment), seg.id)
	return data[pos+seg.header : pos+seg.header+seg.size]
}

func sealTestFind(t *testing.T, body []byte, id uint32) []byte {
	t.Helper()
	for pos := 0; pos < len(body); {
		el, err := decodeLiveNoteElement(body[pos:])
		require.NoError(t, err)
		end := pos + el.header + el.size
		if el.id == id {
			return body[pos:end]
		}
		pos = end
	}
	return nil
}

func TestSealLiveNoteRecording_AddsDurationAndCues(t *testing.T) {
	path := writeSealTestFile(t, sealTestRecording())

	require.NoError(t, SealLiveNoteRecording(path))

	sealed, err := os.ReadFile(path)
	require.NoError(t, err)

	// The Segment must now be finite: players need that to trust the Duration.
	body := sealTestChildren(t, sealed)
	segStart := len(sealed) - len(body)
	seg, err := decodeLiveNoteElement(sealed[segStart-len(encodeEBMLID(ebmlIDSegment))-8:])
	require.NoError(t, err)
	assert.Equal(t, len(sealed)-segStart, seg.size)

	// Duration = last block (1033ms) + the frame interval before it (33ms).
	info := sealTestFind(t, body, ebmlIDInfo)
	require.NotNil(t, info)
	assert.InDelta(t, 1066, liveNoteInfoDuration(info), 0.001)

	// Cues: one point per Cluster, pointing at the video track.
	cues := sealTestFind(t, body, ebmlIDCues)
	require.NotNil(t, cues)
	points := sealTestCuePoints(t, cues)
	require.Len(t, points, 2)
	assert.Equal(t, uint64(0), points[0].time)
	assert.Equal(t, uint64(1000), points[1].time)
	assert.Equal(t, uint64(1), points[0].track)
	assert.Equal(t, uint64(1), points[1].track)

	// Each CueClusterPosition must land on an actual Cluster element.
	clusterOffsets := sealTestClusterOffsets(t, body)
	require.Len(t, clusterOffsets, 2)
	assert.Equal(t, clusterOffsets[0], points[0].pos)
	assert.Equal(t, clusterOffsets[1], points[1].pos)

	// The result is readable by the same parser the audio merge uses.
	parsed, err := readLiveNoteWebM(path)
	require.NoError(t, err)
	assert.Len(t, parsed.clusters, 2)

	// Sealing twice must be a no-op: the second run sees a finite Segment with
	// a Duration and leaves the bytes alone.
	require.NoError(t, SealLiveNoteRecording(path))
	again, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, sealed, again)
}

func TestSealLiveNoteRecording_LeavesUnreadableFileAlone(t *testing.T) {
	original := []byte("this is not a webm file")
	path := writeSealTestFile(t, original)

	err := SealLiveNoteRecording(path)
	require.Error(t, err)

	after, readErr := os.ReadFile(path)
	require.NoError(t, readErr)
	assert.Equal(t, original, after)
}

func TestSealLiveNoteRecording_LeavesTruncatedFileAlone(t *testing.T) {
	data := sealTestRecording()
	// Cut inside the last Cluster's last block.
	truncated := data[:len(data)-6]
	path := writeSealTestFile(t, truncated)

	err := SealLiveNoteRecording(path)
	require.Error(t, err)

	after, readErr := os.ReadFile(path)
	require.NoError(t, readErr)
	assert.Equal(t, truncated, after)
}

// A finite Segment without a Duration still needs the rewrite; only the pair
// (finite size + Duration) means a previous run already sealed the file.
func TestSealLiveNoteRecording_SealsFiniteSegmentWithoutDuration(t *testing.T) {
	body := sealTestInfo()
	body = append(body, sealTestTracks()...)
	body = append(body, sealTestCluster(0, 0, 33)...)

	recording := make([]byte, 0, len(body)+32)
	recording = append(recording, sealTestHeader()...)
	recording = append(recording, encodeEBMLID(ebmlIDSegment)...)
	recording = append(recording, encodeEBMLSize(len(body))...)
	recording = append(recording, body...)

	path := writeSealTestFile(t, recording)
	require.NoError(t, SealLiveNoteRecording(path))

	sealed, err := os.ReadFile(path)
	require.NoError(t, err)
	parsed, err := readLiveNoteWebM(path)
	require.NoError(t, err)
	assert.InDelta(t, 66, parsed.durationMS, 0.001)
	assert.NotEmpty(t, sealTestFind(t, sealTestChildren(t, sealed), ebmlIDCues))
}

type sealTestCue struct {
	time  uint64
	track uint64
	pos   uint64
}

func sealTestCuePoints(t *testing.T, cues []byte) []sealTestCue {
	t.Helper()
	el, err := decodeLiveNoteElement(cues)
	require.NoError(t, err)
	payload := cues[el.header : el.header+el.size]
	var out []sealTestCue
	for pos := 0; pos < len(payload); {
		point, err := decodeLiveNoteElement(payload[pos:])
		require.NoError(t, err)
		require.Equal(t, uint32(ebmlIDCuePoint), point.id)
		pointBody := payload[pos+point.header : pos+point.header+point.size]
		var cue sealTestCue
		for inner := 0; inner < len(pointBody); {
			child, err := decodeLiveNoteElement(pointBody[inner:])
			require.NoError(t, err)
			value := pointBody[inner+child.header : inner+child.header+child.size]
			switch child.id {
			case ebmlIDCueTime:
				cue.time = decodeLiveNoteUint(value)
			case ebmlIDCueTrackPositions:
				for p := 0; p < len(value); {
					posEl, err := decodeLiveNoteElement(value[p:])
					require.NoError(t, err)
					posValue := value[p+posEl.header : p+posEl.header+posEl.size]
					switch posEl.id {
					case ebmlIDCueTrack:
						cue.track = decodeLiveNoteUint(posValue)
					case ebmlIDCueClusterPos:
						cue.pos = decodeLiveNoteUint(posValue)
					}
					p += posEl.header + posEl.size
				}
			}
			inner += child.header + child.size
		}
		out = append(out, cue)
		pos += point.header + point.size
	}
	return out
}

func sealTestClusterOffsets(t *testing.T, body []byte) []uint64 {
	t.Helper()
	var out []uint64
	for pos := 0; pos < len(body); {
		el, err := decodeLiveNoteElement(body[pos:])
		require.NoError(t, err)
		if el.id == ebmlIDCluster {
			out = append(out, uint64(pos))
		}
		pos += el.header + el.size
	}
	return out
}

// Guard the Duration encoding itself: a float written as an integer element
// would make every player read a nonsense length.
func TestSealLiveNoteRecording_DurationIsFloat64(t *testing.T) {
	path := writeSealTestFile(t, sealTestRecording())
	require.NoError(t, SealLiveNoteRecording(path))
	sealed, err := os.ReadFile(path)
	require.NoError(t, err)

	info := sealTestFind(t, sealTestChildren(t, sealed), ebmlIDInfo)
	require.NotNil(t, info)
	el, err := decodeLiveNoteElement(info)
	require.NoError(t, err)
	payload := info[el.header : el.header+el.size]
	for pos := 0; pos < len(payload); {
		child, err := decodeLiveNoteElement(payload[pos:])
		require.NoError(t, err)
		if child.id == ebmlIDDuration {
			require.Equal(t, 8, child.size)
			bits := binary.BigEndian.Uint64(payload[pos+child.header : pos+child.header+child.size])
			assert.Equal(t, 1066.0, math.Float64frombits(bits))
			return
		}
		pos += child.header + child.size
	}
	t.Fatal("no Duration element")
}

func TestSealLiveNoteRecording_EmptyFileIsLeftAlone(t *testing.T) {
	path := writeSealTestFile(t, nil)
	require.NoError(t, SealLiveNoteRecording(path))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Zero(t, info.Size())
}

// A file that is not ours must not be replaced even if the rewrite got partway:
// the temp file is the only thing that may disappear.
func TestSealLiveNoteRecording_DoesNotLeaveTempFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "recording.webm")
	require.NoError(t, os.WriteFile(path, []byte("garbage"), 0o600))

	_ = SealLiveNoteRecording(path)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "recording.webm", entries[0].Name())
}

func sealTestConcat(parts ...[]byte) []byte {
	total := 0
	for _, part := range parts {
		total += len(part)
	}
	out := make([]byte, 0, total)
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

func sealTestTrackEntry(number, kind uint64, codec string) []byte {
	entry := sealTestElement(ebmlIDTrackNumber, encodeLiveNoteUint(number)...)
	entry = append(entry, sealTestElement(ebmlIDTrackType, encodeLiveNoteUint(kind)...)...)
	entry = append(entry, sealTestElement(0x86, []byte(codec)...)...)
	return sealTestElement(ebmlIDTrackEntry, entry...)
}

func sealTestTracksAudioAndVideo() []byte {
	audio := sealTestTrackEntry(1, 2, "A_OPUS")
	video := sealTestTrackEntry(2, 1, "V_VP8")
	return sealTestElement(ebmlIDTracks, append(audio, video...)...)
}

func sealTestClusterSimpleBlock(timecode uint64, track byte, relatives ...int16) []byte {
	body := sealTestElement(ebmlIDTimecode, encodeLiveNoteUint(timecode)...)
	for _, rel := range relatives {
		block := []byte{track, byte(uint16(rel) >> 8), byte(uint16(rel)), 0x80, 0x11, 0x22, 0x33}
		body = append(body, sealTestElement(ebmlIDSimpleBlock, block...)...)
	}
	return append(append(encodeEBMLID(ebmlIDCluster), sealTestUnknownSize...), body...)
}

// sealTestRichRecording adds the parts a real stream carries that the minimal
// fixture does not: an old SeekHead and Cues (both stale and must be dropped),
// a Void element, audio before video, and SimpleBlock frames instead of
// BlockGroups.
func sealTestRichRecording() []byte {
	body := sealTestElement(ebmlIDSeekHead, sealTestElement(0x4DBB, 0, 0, 0, 0, 0, 0, 0, 0)...)
	body = append(body, sealTestElement(ebmlIDCues)...)
	body = append(body, sealTestInfo()...)
	body = append(body, sealTestTracksAudioAndVideo()...)
	body = append(body, sealTestElement(0xEC, 0, 0, 0)...) // Void
	body = append(body, sealTestClusterSimpleBlock(0, 0x81, 0, 33)...)
	body = append(body, sealTestClusterSimpleBlock(1000, 0x82, 0, 33)...)
	return sealTestConcat(
		sealTestHeader(),
		encodeEBMLID(ebmlIDSegment),
		sealTestUnknownSize,
		body,
	)
}

func TestSealLiveNoteRecording_RebuildsTheIndexAndDropsStaleElements(t *testing.T) {
	path := writeSealTestFile(t, sealTestRichRecording())
	require.NoError(t, SealLiveNoteRecording(path))

	sealed, err := os.ReadFile(path)
	require.NoError(t, err)
	body := sealTestChildren(t, sealed)

	// The old SeekHead pointed at the old layout, so it must be gone.
	assert.Zero(t, sealTestCount(t, body, ebmlIDSeekHead))

	cues := sealTestFind(t, body, ebmlIDCues)
	require.NotNil(t, cues)
	points := sealTestCuePoints(t, cues)
	require.Len(t, points, 2)
	// Audio is track 1; the index must point at the video track (2).
	assert.Equal(t, uint64(2), points[0].track)
	assert.Equal(t, uint64(2), points[1].track)
	assert.Equal(t, sealTestClusterOffsets(t, body), []uint64{points[0].pos, points[1].pos})

	parsed, err := readLiveNoteWebM(path)
	require.NoError(t, err)
	assert.InDelta(t, 1066, parsed.durationMS, 0.001)
}

func TestSealLiveNoteRecording_CuesPointAtTheOnlyTrackWhenThereIsNoVideo(t *testing.T) {
	body := sealTestElement(ebmlIDTracks, sealTestTrackEntry(1, 2, "A_OPUS")...)
	body = append(body, sealTestClusterSimpleBlock(0, 0x81, 0)...)
	recording := sealTestConcat(sealTestHeader(), encodeEBMLID(ebmlIDSegment), sealTestUnknownSize, sealTestInfo(), body)

	path := writeSealTestFile(t, recording)
	require.NoError(t, SealLiveNoteRecording(path))
	sealed, err := os.ReadFile(path)
	require.NoError(t, err)

	points := sealTestCuePoints(t, sealTestFind(t, sealTestChildren(t, sealed), ebmlIDCues))
	require.Len(t, points, 1)
	assert.Equal(t, uint64(1), points[0].track)
}

func sealTestCount(t *testing.T, body []byte, id uint32) int {
	t.Helper()
	count := 0
	for pos := 0; pos < len(body); {
		el, err := decodeLiveNoteElement(body[pos:])
		require.NoError(t, err)
		if el.id == id {
			count++
		}
		pos += el.header + el.size
	}
	return count
}

func TestSealLiveNoteRecording_LeavesMalformedFilesAlone(t *testing.T) {
	prefix := sealTestConcat(sealTestHeader(), encodeEBMLID(ebmlIDSegment), sealTestUnknownSize)
	headerAndTracks := sealTestConcat(prefix, sealTestInfo(), sealTestTracks())

	unknownChild := sealTestConcat(
		encodeEBMLID(ebmlIDCluster), sealTestUnknownSize,
		sealTestElement(ebmlIDTimecode, 0),
		[]byte{0xEC, 0xFF}, // Void with an unknown size
	)
	overrun := sealTestConcat(
		encodeEBMLID(ebmlIDCluster), encodeEBMLSize(1),
		sealTestElement(ebmlIDTimecode, 0),
	)
	wideTimecode := sealTestConcat(
		encodeEBMLID(ebmlIDCluster), sealTestUnknownSize,
		sealTestElement(ebmlIDTimecode, 0, 0, 0, 0, 0, 0, 0, 0, 0),
	)

	cases := map[string][]byte{
		"only the EBML header":            sealTestHeader(),
		"second element is not a Segment": sealTestConcat(sealTestHeader(), sealTestInfo()),
		"no Info or Tracks":               prefix,
		"truncated element header":        append(append([]byte{}, prefix...), 0x40),
		"Info with an unknown size":       sealTestConcat(prefix, encodeEBMLID(ebmlIDInfo), []byte{0xFF}),
		"unknown-size child in a cluster": sealTestConcat(headerAndTracks, unknownChild),
		"child overruns its cluster":      sealTestConcat(headerAndTracks, overrun),
		"timecode wider than 8 bytes":     sealTestConcat(headerAndTracks, wideTimecode),
	}

	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			path := writeSealTestFile(t, data)
			require.Error(t, SealLiveNoteRecording(path))
			after, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, data, after)
		})
	}
}

func TestSealLiveNoteRecording_RejectsDirectories(t *testing.T) {
	dir := t.TempDir()
	require.Error(t, SealLiveNoteRecording(dir))
}

func TestSealLiveNoteRecording_OutOfOrderBlockTimestamps(t *testing.T) {
	body := sealTestInfo()
	body = append(body, sealTestTracks()...)
	body = append(body, sealTestCluster(0, 0, 33, 20)...)
	path := writeSealTestFile(t, sealTestConcat(
		sealTestHeader(), encodeEBMLID(ebmlIDSegment), sealTestUnknownSize, body,
	))

	require.NoError(t, SealLiveNoteRecording(path))
	parsed, err := readLiveNoteWebM(path)
	require.NoError(t, err)
	// max 33, the frame before it 20 -> 33 + 13.
	assert.InDelta(t, 46, parsed.durationMS, 0.001)
}

func TestSealLiveNoteRecording_EmptyClusterHasZeroDuration(t *testing.T) {
	emptyCluster := sealTestConcat(
		encodeEBMLID(ebmlIDCluster), sealTestUnknownSize,
		sealTestElement(ebmlIDTimecode, 0),
	)
	body := sealTestConcat(sealTestInfo(), sealTestElement(ebmlIDTracks), emptyCluster)
	path := writeSealTestFile(t, sealTestConcat(
		sealTestHeader(), encodeEBMLID(ebmlIDSegment), sealTestUnknownSize, body,
	))

	require.NoError(t, SealLiveNoteRecording(path))
	sealed, err := os.ReadFile(path)
	require.NoError(t, err)
	points := sealTestCuePoints(t, sealTestFind(t, sealTestChildren(t, sealed), ebmlIDCues))
	require.Len(t, points, 1)
	assert.Equal(t, uint64(1), points[0].track)
	parsed, err := readLiveNoteWebM(path)
	require.NoError(t, err)
	assert.Zero(t, parsed.durationMS)
}
