package filex

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/gogs/chardet"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// ErrUnsupportedEncoding is returned when the requested encoding label is not
// one the server can decode or encode.
var ErrUnsupportedEncoding = errors.New("unsupported encoding")

// ErrEncodingEncodeFailed is returned when the text holds characters the
// requested encoding cannot represent (e.g. an emoji saved into GBK).
var ErrEncodingEncodeFailed = errors.New("text contains characters the encoding cannot represent")

// EncodingSniffSize is how many leading bytes are handed to the charset
// detector. Detection reads only this much, so a huge file is never loaded to
// guess its encoding.
const EncodingSniffSize = 32 * 1024

// EncodingAuto is the sentinel the API accepts for "detect it".
const EncodingAuto = "auto"

// Canonical labels for the three UTF encodings. They are the names the API
// accepts/returns and the ones DetectEncoding and the codec switches compare
// against, so they live in one place instead of being repeated as literals.
const (
	EncodingUTF8    = "UTF-8"
	EncodingUTF16LE = "UTF-16LE"
	EncodingUTF16BE = "UTF-16BE"
)

// encodingSpec is one selectable text encoding. Name is the canonical label
// the API accepts and returns; Aliases are extra spellings accepted on input.
type encodingSpec struct {
	name    string
	aliases []string
	enc     encoding.Encoding // nil for UTF-16 (handled through unicode.UTF16)
}

// encodingTable is the single list of encodings the file preview can open.
// Order matters for the frontend dropdown only through the shared list, not
// here; lookup is by name/alias.
var encodingTable = []encodingSpec{
	{name: EncodingUTF8, aliases: []string{"utf8"}},
	{name: "GBK", aliases: []string{"gb2312"}, enc: simplifiedchinese.GBK},
	{name: "GB18030", enc: simplifiedchinese.GB18030},
	{name: "Big5", enc: traditionalchinese.Big5},
	{name: EncodingUTF16LE},
	{name: EncodingUTF16BE},
	{name: "Shift_JIS", aliases: []string{"sjis", "shift-jis"}, enc: japanese.ShiftJIS},
	{name: "EUC-KR", enc: korean.EUCKR},
	{name: "EUC-JP", enc: japanese.EUCJP},
	{name: "ISO-8859-1", aliases: []string{"latin1", "latin-1"}, enc: charmap.ISO8859_1},
	{name: "ISO-8859-2", enc: charmap.ISO8859_2},
	{name: "ISO-8859-5", enc: charmap.ISO8859_5},
	{name: "ISO-8859-6", enc: charmap.ISO8859_6},
	{name: "ISO-8859-7", enc: charmap.ISO8859_7},
	{name: "ISO-8859-8", enc: charmap.ISO8859_8},
	{name: "ISO-8859-9", enc: charmap.ISO8859_9},
	{name: "Windows-1250", enc: charmap.Windows1250},
	{name: "Windows-1251", enc: charmap.Windows1251},
	{name: "Windows-1252", enc: charmap.Windows1252},
	{name: "Windows-1253", enc: charmap.Windows1253},
	{name: "Windows-1254", enc: charmap.Windows1254},
	{name: "Windows-1255", enc: charmap.Windows1255},
	{name: "Windows-1256", enc: charmap.Windows1256},
	{name: "KOI8-R", enc: charmap.KOI8R},
}

// lookupEncoding resolves a label (any case, alias) to its canonical name and
// x/text encoding. UTF-16 entries return a nil enc (caller builds them).
func lookupEncoding(name string) (string, encoding.Encoding, bool) {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return "", nil, false
	}
	for _, spec := range encodingTable {
		if strings.EqualFold(spec.name, lower) {
			return spec.name, spec.enc, true
		}
		for _, a := range spec.aliases {
			if a == lower {
				return spec.name, spec.enc, true
			}
		}
	}
	return "", nil, false
}

// ResolveEncoding validates the API's `encoding` parameter. "" and "auto" both
// mean "detect" and resolve to "". An unknown label is reported with ok=false
// so the handler can answer 400 instead of silently falling back.
func ResolveEncoding(requested string) (string, bool) {
	trimmed := strings.TrimSpace(requested)
	if trimmed == "" || strings.EqualFold(trimmed, EncodingAuto) {
		return "", true
	}
	canonical, _, ok := lookupEncoding(trimmed)
	if !ok {
		return "", false
	}
	return canonical, true
}

// trimIncompleteRune drops a trailing incomplete UTF-8 sequence (up to 3
// bytes) so a sniff window cut in the middle of a character is not mistaken
// for invalid UTF-8.
func trimIncompleteRune(b []byte) []byte {
	for i := 1; i <= 3 && i <= len(b); i++ {
		if utf8.RuneStart(b[len(b)-i]) {
			if !utf8.FullRune(b[len(b)-i:]) {
				return b[:len(b)-i]
			}
			return b
		}
	}
	return b
}

// Detection confidence floors, per family.
//
// Single-byte charsets need a confident guess (>= 50): chardet happily reports
// ISO-8859-7 at ~30 for a SHORT GBK sample ("你好，世界" scores 30 as Greek), and
// acting on that turns Chinese into Greek mojibake. A real latin1 text scores
// 80+.
//
// The CJK multi-byte families get a lower floor (>= 20): they are the likely
// truth for this user base, and a 20-50 score there is usually right.
const (
	minDetectConfidenceSingleByte = 50
	minDetectConfidenceMultiByte  = 20
)

func isMultiByteCJK(canonical string) bool {
	switch canonical {
	case "GBK", "GB18030", "Big5", "Shift_JIS", "EUC-KR", "EUC-JP":
		return true
	}
	return false
}

// utf8LooksValid reports whether b is UTF-8, tolerating a tiny share of
// invalid bytes (<= 2%). One stray byte in an otherwise valid UTF-8 file must
// not flip the whole file to a legacy charset and turn all of its Chinese
// into mojibake; the invalid bytes decode to U+FFFD instead. Legacy
// double-byte text (GBK/Big5/…) scores far above the threshold because its
// multi-byte sequences are almost never valid UTF-8.
func utf8LooksValid(b []byte) bool {
	if utf8.Valid(b) {
		return true
	}
	if len(b) == 0 {
		return true
	}
	invalid := 0
	for i := 0; i < len(b); {
		r, size := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && size == 1 {
			invalid++
			i++
		} else {
			i += size
		}
	}
	return invalid > 0 && invalid*100 <= len(b)*2
}

// DetectEncoding guesses the charset of raw text bytes:
//  1. a BOM wins (UTF-8 / UTF-16LE / UTF-16BE);
//  2. valid (or nearly valid) UTF-8 — the vast majority of source files;
//  3. otherwise the chardet detector, if it is reasonably confident and the
//     guess is an encoding we can decode;
//  4. otherwise GB18030 (superset of GBK, the most common non-UTF-8 case here).
//
// Only the first EncodingSniffSize bytes are inspected, for both the whole-file
// and the line-window path — the two must agree on a file's encoding.
func DetectEncoding(data []byte) string {
	head := data
	if len(head) > EncodingSniffSize {
		head = head[:EncodingSniffSize]
	}
	if enc, ok := bomEncoding(head); ok {
		return enc
	}
	if len(head) == 0 {
		return EncodingUTF8
	}
	if utf8LooksValid(trimIncompleteRune(head)) {
		return EncodingUTF8
	}
	if enc, ok := chardetEncoding(head); ok {
		return enc
	}
	return "GB18030"
}

// bomEncoding returns the encoding a leading BOM declares, if any. A UTF-32
// BOM starts with the UTF-16LE/BE pattern; it is not mistaken for UTF-16
// (UTF-32 is not supported, so detection falls through to the other rules).
func bomEncoding(head []byte) (string, bool) {
	for _, b := range bomTable {
		if bytes.HasPrefix(head, b.bom) {
			return b.name, b.name != ""
		}
	}
	return "", false
}

// bomTable is ordered longest first so the UTF-32 LE BOM (which starts with
// the UTF-16LE BOM bytes) wins over the shorter UTF-16 entry; UTF-32 is not a
// supported encoding, so it maps to "" and detection falls through.
var bomTable = []struct {
	bom  []byte
	name string
}{
	{[]byte{0xFF, 0xFE, 0x00, 0x00}, ""},
	{[]byte{0x00, 0x00, 0xFE, 0xFF}, ""},
	{[]byte{0xEF, 0xBB, 0xBF}, EncodingUTF8},
	{[]byte{0xFF, 0xFE}, EncodingUTF16LE},
	{[]byte{0xFE, 0xFF}, EncodingUTF16BE},
}

// chardetEncoding asks the charset detector for its best guess, accepting it
// only when the guess is an encoding we can decode and its confidence clears
// the family's floor (see minDetectConfidence*).
func chardetEncoding(head []byte) (string, bool) {
	r, err := chardet.NewTextDetector().DetectBest(head)
	if err != nil {
		return "", false
	}
	canonical, _, ok := lookupEncoding(r.Charset)
	if !ok {
		return "", false
	}
	floor := minDetectConfidenceSingleByte
	if isMultiByteCJK(canonical) {
		floor = minDetectConfidenceMultiByte
	}
	if r.Confidence < floor {
		return "", false
	}
	return canonical, true
}

// decoderFor builds the transformer that turns raw bytes into UTF-8.
//
// explicit is true when the user picked the encoding rather than auto-detection.
// For an explicit UTF-16LE/BE choice the BOM must not override the choice (a
// UTF-16LE file carrying a stray BE BOM still decodes as LE); the BOM bytes are
// stripped separately by the caller. On the auto path the BOM chose the
// endianness in the first place, so UseBOM consumes it.
func decoderFor(canonical string, enc encoding.Encoding, explicit bool) (transform.Transformer, error) {
	switch canonical {
	case EncodingUTF8:
		return unicode.UTF8BOM.NewDecoder(), nil
	case EncodingUTF16LE:
		if explicit {
			return unicode.UTF16(unicode.LittleEndian, unicode.IgnoreBOM).NewDecoder(), nil
		}
		return unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder(), nil
	case EncodingUTF16BE:
		if explicit {
			return unicode.UTF16(unicode.BigEndian, unicode.IgnoreBOM).NewDecoder(), nil
		}
		return unicode.UTF16(unicode.BigEndian, unicode.UseBOM).NewDecoder(), nil
	}
	if enc == nil {
		return nil, ErrUnsupportedEncoding
	}
	return enc.NewDecoder(), nil
}

// DecodeText decodes raw bytes into UTF-8 text. requested "" or "auto" means
// detect; anything else must be a supported label (ErrUnsupportedEncoding
// otherwise). The second return value is the canonical encoding actually
// used, so callers can report it back to the client.
func DecodeText(data []byte, requested string) (string, string, error) {
	canonical, ok := ResolveEncoding(requested)
	if !ok {
		return "", "", ErrUnsupportedEncoding
	}
	explicit := canonical != ""
	if !explicit {
		canonical = DetectEncoding(data)
	}
	_, enc, _ := lookupEncoding(canonical)
	dec, err := decoderFor(canonical, enc, explicit)
	if err != nil {
		return "", "", err
	}
	out, _, err := transform.Bytes(dec, data)
	if err != nil {
		return "", "", err
	}
	text := string(out)
	// An explicit UTF-16 choice decodes with IgnoreBOM, so a leading BOM byte
	// pair survives as U+FEFF; drop it like the auto path does.
	if explicit && (canonical == EncodingUTF16LE || canonical == EncodingUTF16BE) {
		// The BOM pair decodes to U+FEFF for the matching endianness and to the
		// reversed U+FFFE for the other one; either is a BOM marker, not text.
		text = strings.TrimPrefix(strings.TrimPrefix(text, "\uFEFF"), "\uFFFE")
	}
	return text, canonical, nil
}

// NewDecodingReader wraps r so the stream is decoded to UTF-8 on the fly.
// encodingName must be a canonical name (call ResolveEncoding first when the
// value came from a request); "auto" is not accepted here because detection
// needs the head bytes, which the caller has already read.
func NewDecodingReader(r io.Reader, encodingName string, explicit bool) (io.Reader, error) {
	canonical, enc, ok := lookupEncoding(encodingName)
	if !ok {
		return nil, ErrUnsupportedEncoding
	}
	dec, err := decoderFor(canonical, enc, explicit)
	if err != nil {
		return nil, err
	}
	if explicit && (canonical == EncodingUTF16LE || canonical == EncodingUTF16BE) {
		r = stripLeadingBOM(r)
	}
	return transform.NewReader(r, dec), nil
}

// stripLeadingBOM drops a leading UTF-8/UTF-16 BOM from the stream. Used only
// on the explicit-UTF-16 path, where the decoder was told to ignore the BOM.
func stripLeadingBOM(r io.Reader) io.Reader {
	head := make([]byte, 3)
	n, err := io.ReadFull(r, head)
	head = head[:n]
	switch {
	case bytes.HasPrefix(head, []byte{0xEF, 0xBB, 0xBF}):
		head = head[3:]
	case bytes.HasPrefix(head, []byte{0xFF, 0xFE}), bytes.HasPrefix(head, []byte{0xFE, 0xFF}):
		head = head[2:]
	}
	if err != nil {
		// EOF / ErrUnexpectedEOF: the whole stream was read into head.
		return bytes.NewReader(head)
	}
	return io.MultiReader(bytes.NewReader(head), r)
}

// EncodeText converts UTF-8 text back into the given encoding (the inverse of
// DecodeText, used when saving an edited file in its original encoding).
// encodingName "" or "UTF-8" writes UTF-8 bytes unchanged.
func EncodeText(text, encodingName string) ([]byte, error) {
	if strings.TrimSpace(encodingName) == "" {
		return []byte(text), nil
	}
	canonical, enc, ok := lookupEncoding(encodingName)
	if !ok {
		return nil, ErrUnsupportedEncoding
	}
	switch canonical {
	case EncodingUTF8:
		return []byte(text), nil
	case EncodingUTF16LE:
		return encodeUTF16(text, unicode.LittleEndian)
	case EncodingUTF16BE:
		return encodeUTF16(text, unicode.BigEndian)
	}
	if enc == nil {
		return nil, ErrUnsupportedEncoding
	}
	// A U+FFFD in the text means the decode replaced invalid bytes. GB18030
	// can encode U+FFFD as a real 4-byte sequence, so saving would silently
	// rewrite the original bytes into mojibake instead of failing. Refuse it
	// the same way as any other unrepresentable character.
	if strings.ContainsRune(text, utf8.RuneError) {
		return nil, fmt.Errorf("%w: text contains U+FFFD replacement characters", ErrEncodingEncodeFailed)
	}
	out, err := enc.NewEncoder().Bytes([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEncodingEncodeFailed, err)
	}
	return out, nil
}

// encodeUTF16 writes UTF-16 WITH a BOM (UseBOM). The BOM is the only thing
// DetectEncoding uses to recognize a UTF-16 file; writing without it turned a
// saved UTF-16 file into one that re-opened as UTF-8 mojibake.
func encodeUTF16(text string, endian unicode.Endianness) ([]byte, error) {
	out, err := unicode.UTF16(endian, unicode.UseBOM).NewEncoder().Bytes([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrEncodingEncodeFailed, err)
	}
	return out, nil
}
