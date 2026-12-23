// Closing a screen recording.
//
// MediaRecorder writes a live WebM stream: the Segment has no size, every
// Cluster is left open, and there is no Duration and no Cues element. Players
// accept such a file (the picture plays), but the length is unknown and the
// seek bar does not work — the file was never "closed".
//
// Closing it is a container rewrite, not a transcode: the codec payloads are
// copied byte for byte, only the framing changes (finite sizes, a Duration, a
// Cues index). It runs once, when the recording ends, so the price is one
// sequential pass over the file and a second copy on disk while it runs.
//
// The alternative — patching the header in place — cannot work here: the
// header has no room for a Duration, and MediaRecorder's chunks are arbitrary
// byte ranges (a chunk boundary may fall inside a block), so the server cannot
// reserve room when the first chunk arrives without re-muxing the stream as it
// is uploaded.
package livenotes

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

const (
	// liveNoteSealHeaderCap bounds the Info and Tracks elements read into
	// memory. Both are a few hundred bytes in practice; the cap only stops a
	// corrupt file from allocating the whole recording.
	liveNoteSealHeaderCap = 4 << 20
	// liveNoteSealPeekBytes is enough for the longest element header (4-byte ID
	// + 8-byte size).
	liveNoteSealPeekBytes = 12
)

// Element IDs the rewrite reads or writes that the audio merge does not use.
const (
	ebmlIDSeekHead          = 0x114D9B74
	ebmlIDCues              = 0x1C53BB6B
	ebmlIDCuePoint          = 0xBB
	ebmlIDCueTime           = 0xB3
	ebmlIDCueTrackPositions = 0xB7
	ebmlIDCueTrack          = 0xF7
	ebmlIDCueClusterPos     = 0xF1
	ebmlIDTrackEntry        = 0xAE
	ebmlIDTrackNumber       = 0xD7
	ebmlIDTrackType         = 0x83
	ebmlIDBlockGroup        = 0xA0
	ebmlIDBlock             = 0xA1
)

// errLiveNoteAlreadySealed means the file already has a finite Segment size and
// a Duration: rewriting it would only copy it.
var errLiveNoteAlreadySealed = errors.New("live notes: recording is already sealed")

// SealLiveNoteRecording rewrites one screen recording so it has a finite
// duration and a seek index.
//
// A file that is already sealed is left untouched, and a file that cannot be
// parsed is left untouched as well: the original is still playable (without a
// length), and replacing it with a half-rewritten copy would be worse.
func SealLiveNoteRecording(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("live notes: stat recording: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("live notes: %s is not a regular file", filepath.Base(path))
	}
	if info.Size() == 0 {
		return nil
	}

	src, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("live notes: open recording: %w", err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".seal-*.tmp")
	if err != nil {
		return fmt.Errorf("live notes: create sealed recording: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	sealErr := sealLiveNoteStream(bufio.NewReaderSize(src, 64<<10), tmp)
	// Closed BEFORE the rename below: Windows refuses to replace a file that is
	// still open, so leaving this deferred made sealing fail on every Windows
	// recording with "Access is denied".
	if closeErr := src.Close(); sealErr == nil {
		sealErr = closeErr
	}
	if sealErr != nil {
		cleanup()
		if errors.Is(sealErr, errLiveNoteAlreadySealed) {
			return nil
		}
		return fmt.Errorf("live notes: seal %s: %w", filepath.Base(path), sealErr)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("live notes: sync sealed recording: %w", err)
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		cleanup()
		return fmt.Errorf("live notes: chmod sealed recording: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("live notes: close sealed recording: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("live notes: publish sealed recording: %w", err)
	}
	return nil
}

// liveNoteCountingWriter tracks the output length without a second Stat.
type liveNoteCountingWriter struct {
	w io.Writer
	n int64
}

func (c *liveNoteCountingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// liveNoteCue is one seek entry: a Cluster's time and its position relative to
// the start of the Segment payload (what CueClusterPosition means).
type liveNoteCue struct {
	time uint64
	pos  int64
}

// liveNoteBlockStats is the furthest point on the timeline and the frame
// interval before it, which is how the Duration gets its last frame.
type liveNoteBlockStats struct {
	maxTS  int64
	prevTS int64
	seen   bool
}

func (s *liveNoteBlockStats) add(ts int64) {
	if !s.seen {
		s.seen = true
		s.maxTS = ts
		return
	}
	if ts > s.maxTS {
		s.prevTS = s.maxTS
		s.maxTS = ts
	} else if ts > s.prevTS {
		s.prevTS = ts
	}
}

// durationMS is the recording's length in TimecodeScale units (milliseconds for
// every MediaRecorder file). The last frame has no explicit duration, so the
// gap before it is used as its length; without that the seek bar stops one
// frame short, which players show as a clipped tail.
func (s *liveNoteBlockStats) durationMS() float64 {
	if !s.seen {
		return 0
	}
	frame := s.maxTS - s.prevTS
	if frame <= 0 || frame > 5000 {
		frame = 1
	}
	return float64(s.maxTS + frame)
}

// liveNoteSealer holds the state one rewrite pass needs between elements.
type liveNoteSealer struct {
	out *os.File
	cw  *liveNoteCountingWriter

	segmentUnknown bool
	sizePos        int64
	bodyStart      int64

	infoSeen    bool
	tracksSeen  bool
	durationPos int64
	track       uint64
	cues        []liveNoteCue
	stats       liveNoteBlockStats
}

// sealLiveNoteStream is the rewrite itself. It reads one WebM stream and writes
// a closed one to out.
func sealLiveNoteStream(br *bufio.Reader, out *os.File) error {
	s := &liveNoteSealer{
		out:         out,
		cw:          &liveNoteCountingWriter{w: out},
		durationPos: -1,
		track:       1,
	}
	if err := s.writeHeader(br); err != nil {
		return err
	}
	if err := s.copyChildren(br); err != nil {
		return err
	}
	return s.finish()
}

// writeHeader copies the EBML header and opens a Segment whose size is patched
// once the end is known.
func (s *liveNoteSealer) writeHeader(br *bufio.Reader) error {
	head, err := peekLiveNoteElement(br)
	if err != nil {
		return fmt.Errorf("read EBML header: %w", err)
	}
	if head.id != ebmlIDHeader || head.unknown {
		return errors.New("not a WebM recording (no EBML header)")
	}
	if writeErr := writeLiveNoteElement(s.cw, br, head); writeErr != nil {
		return writeErr
	}

	segment, err := peekLiveNoteElement(br)
	if err != nil {
		return fmt.Errorf("read Segment: %w", err)
	}
	if segment.id != ebmlIDSegment {
		return errors.New("not a WebM recording (no Segment)")
	}
	if discardErr := segment.discard(br); discardErr != nil {
		return discardErr
	}
	if _, err := s.cw.Write(encodeEBMLID(ebmlIDSegment)); err != nil {
		return err
	}
	s.sizePos = s.cw.n
	if _, err := s.cw.Write(encodeEBMLSizeFixed(0, 8)); err != nil {
		return err
	}
	s.bodyStart = s.cw.n
	s.segmentUnknown = segment.unknown
	return nil
}

func (s *liveNoteSealer) copyChildren(br *bufio.Reader) error {
	for {
		el, err := peekLiveNoteElement(br)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.copyChild(br, el); err != nil {
			return err
		}
	}
}

func (s *liveNoteSealer) copyChild(br *bufio.Reader, el liveNoteElement) error {
	switch el.id {
	case ebmlIDInfo:
		return s.copyInfo(br, el)
	case ebmlIDTracks:
		return s.copyTracks(br, el)
	case ebmlIDCluster:
		return s.copyCluster(br, el)
	case ebmlIDSeekHead, ebmlIDCues:
		// SeekHead offsets would point at the old layout, and Cues is rebuilt
		// below. Both are dropped rather than copied.
		if el.unknown {
			return fmt.Errorf("element %#x has an unknown size", el.id)
		}
		if err := el.discard(br); err != nil {
			return err
		}
		return copyLiveNoteBytes(s.cw, br, int64(el.size))
	default:
		if el.unknown {
			return fmt.Errorf("element %#x has an unknown size", el.id)
		}
		return writeLiveNoteElement(s.cw, br, el)
	}
}

func (s *liveNoteSealer) copyInfo(br *bufio.Reader, el liveNoteElement) error {
	element, err := readLiveNoteElementBytes(br, el, liveNoteSealHeaderCap)
	if err != nil {
		return err
	}
	// A finite Segment plus a Duration is what this function produces; seeing
	// both means a previous run already closed the file.
	if !s.segmentUnknown && liveNoteInfoDuration(element) > 0 {
		return errLiveNoteAlreadySealed
	}
	stripped, err := stripLiveNoteDuration(element)
	if err != nil {
		return err
	}
	sealed, err := liveNoteInfoWithDuration(stripped)
	if err != nil {
		return err
	}
	if _, err := s.cw.Write(sealed); err != nil {
		return err
	}
	s.durationPos = s.cw.n - 8
	s.infoSeen = true
	return nil
}

func (s *liveNoteSealer) copyTracks(br *bufio.Reader, el liveNoteElement) error {
	element, err := readLiveNoteElementBytes(br, el, liveNoteSealHeaderCap)
	if err != nil {
		return err
	}
	if _, err := s.cw.Write(element); err != nil {
		return err
	}
	s.track = liveNoteVideoTrackNumber(element)
	s.tracksSeen = true
	return nil
}

func (s *liveNoteSealer) copyCluster(br *bufio.Reader, el liveNoteElement) error {
	clusterPos := s.cw.n - s.bodyStart
	if err := el.discard(br); err != nil {
		return err
	}
	if _, err := s.cw.Write(encodeEBMLID(ebmlIDCluster)); err != nil {
		return err
	}
	sizePos := s.cw.n
	if _, err := s.cw.Write(encodeEBMLSizeFixed(0, 8)); err != nil {
		return err
	}
	bodyStart := s.cw.n
	timecode, err := copyLiveNoteClusterBody(br, s.cw, el, &s.stats)
	if err != nil {
		return err
	}
	if err := patchLiveNoteAt(s.out, sizePos, encodeEBMLSizeFixed(int(s.cw.n-bodyStart), 8)); err != nil {
		return err
	}
	s.cues = append(s.cues, liveNoteCue{time: timecode, pos: clusterPos})
	return nil
}

func (s *liveNoteSealer) finish() error {
	if !s.infoSeen || !s.tracksSeen {
		// Without Tracks no decoder can open the result, and without Info there
		// is no place for the Duration. Leave the original alone.
		return errors.New("recording has no Info or Tracks element")
	}
	if s.durationPos < 0 {
		return errors.New("recording has no Duration slot")
	}
	if len(s.cues) > 0 {
		if _, err := s.cw.Write(encodeLiveNoteCues(s.cues, s.track)); err != nil {
			return err
		}
	}

	var duration [8]byte
	binary.BigEndian.PutUint64(duration[:], math.Float64bits(s.stats.durationMS()))
	if err := patchLiveNoteAt(s.out, s.durationPos, duration[:]); err != nil {
		return err
	}
	return patchLiveNoteAt(s.out, s.sizePos, encodeEBMLSizeFixed(int(s.cw.n-s.bodyStart), 8))
}

// liveNoteElement is one element header plus the bytes it was decoded from.
// `raw` aliases the bufio buffer and is only valid until the reader advances.
type liveNoteElement struct {
	ebmlElement
	raw     []byte
	unknown bool
}

// peekLiveNoteElement decodes the next element header without consuming it.
func peekLiveNoteElement(br *bufio.Reader) (liveNoteElement, error) {
	prefix, err := br.Peek(liveNoteSealPeekBytes)
	if err != nil && !errors.Is(err, io.EOF) {
		return liveNoteElement{}, err
	}
	if len(prefix) == 0 {
		return liveNoteElement{}, io.EOF
	}
	el, unknown, err := decodeLiveNoteHeaderPrefix(prefix)
	if err != nil {
		return liveNoteElement{}, err
	}
	raw, err := br.Peek(el.header)
	if err != nil && !errors.Is(err, io.EOF) {
		return liveNoteElement{}, err
	}
	if len(raw) < el.header {
		return liveNoteElement{}, io.ErrUnexpectedEOF
	}
	return liveNoteElement{ebmlElement: el, raw: raw, unknown: unknown}, nil
}

func (e liveNoteElement) discard(br *bufio.Reader) error {
	_, err := br.Discard(e.header)
	return err
}

// decodeLiveNoteHeaderPrefix is decodeLiveNoteElementHeader without the
// "payload must fit in the buffer" check: a streaming caller only ever has the
// header, never the payload.
func decodeLiveNoteHeaderPrefix(b []byte) (ebmlElement, bool, error) {
	id, idLen, err := readLiveNoteID(b)
	if err != nil {
		return ebmlElement{}, false, err
	}
	size, sizeLen, unknown, err := readLiveNoteSize(b[idLen:])
	if err != nil {
		return ebmlElement{}, false, err
	}
	return ebmlElement{id: id, idLen: idLen, size: size, header: idLen + sizeLen}, unknown, nil
}

// writeLiveNoteElement copies one known-size element verbatim.
func writeLiveNoteElement(out io.Writer, br *bufio.Reader, el liveNoteElement) error {
	if _, err := out.Write(el.raw); err != nil {
		return err
	}
	if err := el.discard(br); err != nil {
		return err
	}
	return copyLiveNoteBytes(out, br, int64(el.size))
}

// readLiveNoteElementBytes reads one whole element into memory. Only Info and
// Tracks go through this; both are tiny.
func readLiveNoteElementBytes(br *bufio.Reader, el liveNoteElement, limit int64) ([]byte, error) {
	if el.unknown {
		return nil, fmt.Errorf("element %#x has an unknown size", el.id)
	}
	if int64(el.size) > limit {
		return nil, fmt.Errorf("element %#x is too large (%d bytes)", el.id, el.size)
	}
	buf := make([]byte, el.header+el.size)
	copy(buf, el.raw)
	if err := el.discard(br); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(br, buf[el.header:]); err != nil {
		return nil, err
	}
	return buf, nil
}

func copyLiveNoteBytes(out io.Writer, br *bufio.Reader, n int64) error {
	if n <= 0 {
		return nil
	}
	if _, err := io.CopyN(out, br, n); err != nil {
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	return nil
}

// copyLiveNoteClusterBody copies a Cluster's children and reports the Cluster's
// Timecode. The caller has already written the Cluster's ID and reserved its
// size field.
//
// A Cluster from a live muxer has an unknown size: it ends where the next
// element is no longer a Cluster child (the next Cluster, Cues, Tags, or EOF).
func copyLiveNoteClusterBody(br *bufio.Reader, out io.Writer, cluster liveNoteElement, stats *liveNoteBlockStats) (uint64, error) {
	remaining := int64(cluster.size)
	var timecode uint64

	for cluster.unknown || remaining > 0 {
		child, err := peekLiveNoteElement(br)
		if errors.Is(err, io.EOF) {
			if cluster.unknown {
				break
			}
			return 0, io.ErrUnexpectedEOF
		}
		if err != nil {
			return 0, err
		}
		if cluster.unknown && !liveNoteClusterChild(child.id) {
			break
		}
		if child.unknown {
			return 0, fmt.Errorf("element %#x inside a cluster has an unknown size", child.id)
		}
		if !cluster.unknown && int64(child.header)+int64(child.size) > remaining {
			return 0, fmt.Errorf("element %#x overruns its cluster", child.id)
		}
		if err := copyLiveNoteClusterChild(br, out, child, &timecode, stats); err != nil {
			return 0, err
		}
		remaining -= int64(child.header) + int64(child.size)
	}
	return timecode, nil
}

func copyLiveNoteClusterChild(
	br *bufio.Reader, out io.Writer, child liveNoteElement, timecode *uint64, stats *liveNoteBlockStats,
) error {
	if _, err := out.Write(child.raw); err != nil {
		return err
	}
	if err := child.discard(br); err != nil {
		return err
	}

	switch child.id {
	case ebmlIDTimecode:
		return copyLiveNoteTimecode(br, out, child, timecode)
	case ebmlIDSimpleBlock:
		if rel, ok := peekLiveNoteBlockTime(br, child.size, false); ok {
			stats.add(liveNoteAbsoluteTime(*timecode, rel))
		}
		return copyLiveNoteBytes(out, br, int64(child.size))
	case ebmlIDBlockGroup:
		if rel, ok := peekLiveNoteBlockTime(br, child.size, true); ok {
			stats.add(liveNoteAbsoluteTime(*timecode, rel))
		}
		return copyLiveNoteBytes(out, br, int64(child.size))
	default:
		return copyLiveNoteBytes(out, br, int64(child.size))
	}
}

func copyLiveNoteTimecode(br *bufio.Reader, out io.Writer, child liveNoteElement, timecode *uint64) error {
	if child.size > 8 {
		return fmt.Errorf("timecode of %d bytes", child.size)
	}
	var buf [8]byte
	if _, err := io.ReadFull(br, buf[:child.size]); err != nil {
		return err
	}
	if _, err := out.Write(buf[:child.size]); err != nil {
		return err
	}
	*timecode = decodeLiveNoteUint(buf[:child.size])
	return nil
}

// peekLiveNoteBlockTime reads the relative time from the head of a block
// without consuming it. Only the header is needed, never the frame.
func peekLiveNoteBlockTime(br *bufio.Reader, size int, group bool) (int64, bool) {
	if size < 4 {
		return 0, false
	}
	n := size
	if n > 32 {
		n = 32
	}
	prefix, err := br.Peek(n)
	if err != nil && !errors.Is(err, io.EOF) {
		return 0, false
	}
	return liveNoteBlockRelativeTime(prefix, group)
}

// liveNoteAbsoluteTime puts a block's relative time on its Cluster's timeline.
func liveNoteAbsoluteTime(timecode uint64, rel int64) int64 {
	//nolint:gosec // G115: a cluster timecode is a millisecond value, far below int64 max.
	return int64(timecode) + rel
}

// liveNoteBlockRelativeTime decodes the signed millisecond offset of a Block or
// SimpleBlock payload. A BlockGroup wraps the Block in one extra element.
func liveNoteBlockRelativeTime(b []byte, group bool) (int64, bool) {
	if group {
		el, _, err := decodeLiveNoteHeaderPrefix(b)
		if err != nil || el.id != ebmlIDBlock {
			return 0, false
		}
		b = b[el.header:]
	}
	if len(b) < 3 {
		return 0, false
	}
	_, n, unknown, err := readLiveNoteSize(b)
	if err != nil || unknown || n+3 > len(b) {
		return 0, false
	}
	//nolint:gosec // G115: the block timecode is a signed 16-bit value on the wire.
	return int64(int16(binary.BigEndian.Uint16(b[n : n+2]))), true
}

// liveNoteVideoTrackNumber returns the TrackNumber Cues should point at: the
// first video track, or the first track when the file has no video.
func liveNoteVideoTrackNumber(tracks []byte) uint64 {
	el, err := decodeLiveNoteElement(tracks)
	if err != nil {
		return 1
	}
	payload := tracks[el.header : el.header+el.size]
	var first uint64
	for pos := 0; pos < len(payload); {
		child, err := decodeLiveNoteElement(payload[pos:])
		if err != nil {
			break
		}
		start := pos + child.header
		end := start + child.size
		if child.id == ebmlIDTrackEntry {
			number, kind := liveNoteTrackEntry(payload[start:end])
			if number != 0 {
				if first == 0 {
					first = number
				}
				if kind == 1 {
					return number
				}
			}
		}
		pos = end
	}
	if first != 0 {
		return first
	}
	return 1
}

func liveNoteTrackEntry(entry []byte) (number uint64, kind uint64) {
	for pos := 0; pos < len(entry); {
		el, err := decodeLiveNoteElement(entry[pos:])
		if err != nil {
			break
		}
		start := pos + el.header
		end := start + el.size
		switch el.id {
		case ebmlIDTrackNumber:
			number = decodeLiveNoteUint(entry[start:end])
		case ebmlIDTrackType:
			kind = decodeLiveNoteUint(entry[start:end])
		}
		pos = end
	}
	return number, kind
}

// encodeLiveNoteCues builds a Cues element with one point per Cluster.
//
// MediaRecorder starts every Cluster on a keyframe, so a point per Cluster is
// also a point per seekable position. CueClusterPosition is relative to the
// start of the Segment payload, not the file.
func encodeLiveNoteCues(cues []liveNoteCue, track uint64) []byte {
	body := make([]byte, 0, len(cues)*32)
	for _, cue := range cues {
		positions := encodeLiveNoteElement(encodeEBMLID(ebmlIDCueTrack), encodeLiveNoteUint(track))
		//nolint:gosec // G115: cue positions are file offsets, never negative.
		positions = append(positions, encodeLiveNoteElement(encodeEBMLID(ebmlIDCueClusterPos), encodeLiveNoteUint(uint64(cue.pos)))...)
		point := encodeLiveNoteElement(encodeEBMLID(ebmlIDCueTime), encodeLiveNoteUint(cue.time))
		point = append(point, encodeLiveNoteElement(encodeEBMLID(ebmlIDCueTrackPositions), positions)...)
		body = append(body, encodeLiveNoteElement(encodeEBMLID(ebmlIDCuePoint), point)...)
	}
	return encodeLiveNoteElement(encodeEBMLID(ebmlIDCues), body)
}

// patchLiveNoteAt writes a fixed-width field and restores the file offset, so
// the caller can keep appending.
func patchLiveNoteAt(f *os.File, pos int64, data []byte) error {
	current, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if _, seekErr := f.Seek(pos, io.SeekStart); seekErr != nil {
		return seekErr
	}
	if _, writeErr := f.Write(data); writeErr != nil {
		return writeErr
	}
	_, err = f.Seek(current, io.SeekStart)
	return err
}
