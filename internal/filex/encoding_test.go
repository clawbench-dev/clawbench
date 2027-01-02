package filex

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"golang.org/x/text/encoding/charmap"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gbkBytes(t *testing.T, s string) []byte {
	t.Helper()
	b, err := EncodeText(s, "GBK")
	require.NoError(t, err)
	return b
}

func TestResolveEncoding(t *testing.T) {
	cases := map[string]string{
		"":         "",
		"auto":     "",
		"AUTO":     "",
		"utf-8":    "UTF-8",
		"utf8":     "UTF-8",
		"gbk":      "GBK",
		"GB2312":   "GBK",
		"gb18030":  "GB18030",
		"big5":     "Big5",
		"latin1":   "ISO-8859-1",
		"sjis":     "Shift_JIS",
		"euc-kr":   "EUC-KR",
		"utf-16le": "UTF-16LE",
	}
	for in, want := range cases {
		got, ok := ResolveEncoding(in)
		require.True(t, ok, "input %q should resolve", in)
		assert.Equal(t, want, got, "input %q", in)
	}
	_, ok := ResolveEncoding("not-a-charset")
	assert.False(t, ok)
}

func TestDetectEncoding(t *testing.T) {
	assert.Equal(t, "UTF-8", DetectEncoding([]byte("hello 你好")))
	assert.Equal(t, "UTF-8", DetectEncoding([]byte{0xEF, 0xBB, 0xBF, 'h', 'i'}))
	assert.Equal(t, "UTF-16LE", DetectEncoding([]byte{0xFF, 0xFE, 'h', 0}))
	assert.Equal(t, "UTF-16BE", DetectEncoding([]byte{0xFE, 0xFF, 0, 'h'}))
	assert.Equal(t, "UTF-8", DetectEncoding(nil))

	zh := "这是一个中文测试文件，用来检测编码是否正确识别。\n第二行。\n"
	assert.Equal(t, "GB18030", DetectEncoding(gbkBytes(t, zh)))

	big5, err := EncodeText("這是一個中文測試檔案，用來檢測編碼。\n第二行。\n", "Big5")
	require.NoError(t, err)
	assert.Equal(t, "Big5", DetectEncoding(big5))
}

func TestDecodeText_AutoAndExplicit(t *testing.T) {
	zh := "你好，世界\n"
	raw := gbkBytes(t, zh)

	got, enc, err := DecodeText(raw, "")
	require.NoError(t, err)
	assert.Equal(t, zh, got)
	assert.Equal(t, "GB18030", enc)

	got, enc, err = DecodeText(raw, "gbk")
	require.NoError(t, err)
	assert.Equal(t, zh, got)
	assert.Equal(t, "GBK", enc)

	// Explicitly asking for UTF-8 on GBK bytes keeps the invalid bytes as
	// U+FFFD rather than erroring — the user may be stepping through labels.
	got, enc, err = DecodeText(raw, "utf-8")
	require.NoError(t, err)
	assert.Equal(t, "UTF-8", enc)
	assert.Contains(t, got, "\uFFFD")

	_, _, err = DecodeText(raw, "nope")
	assert.ErrorIs(t, err, ErrUnsupportedEncoding)
}

func TestDecodeText_StripsUTF8BOM(t *testing.T) {
	got, enc, err := DecodeText([]byte{0xEF, 0xBB, 0xBF, 'h', 'i'}, "")
	require.NoError(t, err)
	assert.Equal(t, "hi", got)
	assert.Equal(t, "UTF-8", enc)
}

func TestEncodeText_RoundTripAndErrors(t *testing.T) {
	out, err := EncodeText("你好abc", "GBK")
	require.NoError(t, err)
	back, _, err := DecodeText(out, "GBK")
	require.NoError(t, err)
	assert.Equal(t, "你好abc", back)

	// UTF-8 / empty pass through unchanged.
	out, err = EncodeText("你好", "")
	require.NoError(t, err)
	assert.Equal(t, "你好", string(out))

	// Characters the charset cannot hold are an error, never silent loss.
	_, err = EncodeText("你好😀", "GBK")
	assert.ErrorIs(t, err, ErrEncodingEncodeFailed)

	_, err = EncodeText("x", "nope")
	assert.ErrorIs(t, err, ErrUnsupportedEncoding)
}

func TestNewDecodingReader(t *testing.T) {
	raw := gbkBytes(t, "第一行\n第二行\n")
	r, err := NewDecodingReader(strings.NewReader(string(raw)), "GBK", true)
	require.NoError(t, err)
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	assert.Equal(t, "第一行\n第二行\n", string(out))

	_, err = NewDecodingReader(strings.NewReader(""), "nope", false)
	assert.ErrorIs(t, err, ErrUnsupportedEncoding)
}

func TestUTF16RoundTripKeepsBOM(t *testing.T) {
	for _, enc := range []string{"UTF-16LE", "UTF-16BE"} {
		t.Run(enc, func(t *testing.T) {
			raw, err := EncodeText("你好\nworld\n", enc)
			require.NoError(t, err)
			// The encoder writes a BOM, which is how detection finds it again.
			assert.Equal(t, enc, DetectEncoding(raw))
			got, used, err := DecodeText(raw, "")
			require.NoError(t, err)
			assert.Equal(t, "你好\nworld\n", got)
			assert.Equal(t, enc, used)
		})
	}
}

func TestDecodeText_ExplicitUTF16IgnoresOppositeBOM(t *testing.T) {
	// A UTF-16LE file whose first rune is U+FEFF (i.e. a BE BOM) must still
	// decode as LE when the user explicitly chose UTF-16LE.
	raw := []byte{0xFE, 0xFF, 'h', 0, 'i', 0}
	got, used, err := DecodeText(raw, "UTF-16LE")
	require.NoError(t, err)
	assert.Equal(t, "UTF-16LE", used)
	assert.Equal(t, "hi", got)
}

func TestDetectEncoding_OneBadByteDoesNotFlipUTF8(t *testing.T) {
	zh := "这是一个正常的中文UTF-8文件，用来测试一个坏字节的情况。\n第二行内容。\n"
	bad := append([]byte(zh), 0xB8)
	assert.Equal(t, "UTF-8", DetectEncoding(bad))
	got, enc, err := DecodeText(bad, "")
	require.NoError(t, err)
	assert.Equal(t, "UTF-8", enc)
	assert.Contains(t, got, "这是一个正常的中文UTF-8文件")
}

func TestDetectEncoding_WholeFileAndWindowAgree(t *testing.T) {
	// 40KB of ASCII then GBK Chinese: the first 32KB window alone looks like
	// ASCII/UTF-8, the whole file is GB18030. Both must decide the same way
	// because detection only ever looks at the head.
	pre := bytes.Repeat([]byte("a"), 40000)
	pre = append(pre, '\n')
	gb, err := EncodeText("这是中文内容，用来测试窗口嗅探。\n", "GBK")
	require.NoError(t, err)
	pre = append(pre, gb...)
	full := pre
	assert.Equal(t, DetectEncoding(full), DetectEncoding(full[:EncodingSniffSize]))
}

func TestDetectEncoding_SingleByteEuropean(t *testing.T) {
	fr := "Ceci est un texte en français avec des accents éàèù et quelques phrases."
	b, err := charmap.ISO8859_1.NewEncoder().Bytes([]byte(fr))
	require.NoError(t, err)
	assert.Equal(t, "ISO-8859-1", DetectEncoding(b))

	// Short single-byte samples score below the confidence floor and fall to
	// the GB18030 default; the user can pick the charset by hand (the dropdown
	// lists every one of them). Only a confident latin1 sample is auto-picked.
}

func TestEncodeText_RefusesReplacementChar(t *testing.T) {
	// U+FFFD means the decode replaced invalid bytes; saving it back into
	// GB18030 would silently turn the original bytes into mojibake.
	_, err := EncodeText("ok\uFFFD", "GB18030")
	assert.ErrorIs(t, err, ErrEncodingEncodeFailed)
}

func TestLookupEncoding_EmptyRejected(t *testing.T) {
	_, _, ok := lookupEncoding("   ")
	assert.False(t, ok)
}

func TestTrimIncompleteRune(t *testing.T) {
	// A complete rune at the end is left alone.
	assert.Equal(t, []byte("你好"), trimIncompleteRune([]byte("你好")))
	// A trailing cut sequence (first byte of "你" alone) is dropped so the
	// sniff window is not mistaken for invalid UTF-8.
	full := []byte("你好")
	assert.Equal(t, []byte("你"), trimIncompleteRune(full[:len(full)-1]))
	// Three trailing continuation bytes: no rune start in the tail, returned as is.
	assert.Equal(t, []byte{0x80, 0x80, 0x80}, trimIncompleteRune([]byte{0x80, 0x80, 0x80}))
}

func TestUTF8LooksValid_EmptyIsValid(t *testing.T) {
	assert.True(t, utf8LooksValid(nil))
	assert.True(t, utf8LooksValid([]byte{}))
}

func TestDecoderFor_UnknownEncoding(t *testing.T) {
	_, err := decoderFor("NoSuchEncoding", nil, false)
	assert.ErrorIs(t, err, ErrUnsupportedEncoding)
}

func TestNewDecodingReader_ExplicitUTF16StripsBOM(t *testing.T) {
	for _, enc := range []string{"UTF-16LE", "UTF-16BE"} {
		t.Run(enc, func(t *testing.T) {
			raw, err := EncodeText("你好", enc)
			require.NoError(t, err)
			r, err := NewDecodingReader(bytes.NewReader(raw), enc, true)
			require.NoError(t, err)
			out, err := io.ReadAll(r)
			require.NoError(t, err)
			assert.Equal(t, "你好", string(out))
		})
	}
}

func TestNewDecodingReader_ExplicitUTF16NoBOMStream(t *testing.T) {
	// No BOM: stripLeadingBOM reads the whole short stream (ReadFull returns
	// ErrUnexpectedEOF) and must hand those bytes back, not lose them.
	raw := []byte{'h', 0, 'i', 0}
	r, err := NewDecodingReader(bytes.NewReader(raw), "UTF-16LE", true)
	require.NoError(t, err)
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	assert.Equal(t, "hi", string(out))
}

func TestEncodeText_UTF8Canonical(t *testing.T) {
	out, err := EncodeText("你好", "UTF-8")
	require.NoError(t, err)
	assert.Equal(t, "你好", string(out))
}
