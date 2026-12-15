package kb

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPDFPagesText_RealPaper is the test that matters: it runs the real
// grouping over a real paper and asserts the things a fake coordinate array
// cannot catch.
//
// The fixture is the Transformer paper (arXiv:1706.03762), 15 pages. The
// prototype showed the failure this guards against: with the line-spacing
// threshold taken as the MINIMUM on the page, a formula page (super/subscript
// fragments 2.6pt apart) collapsed the threshold so every single line became
// its own "paragraph" — 47 blocks on a page that has ~8 real ones.
func TestPDFPagesText_RealPaper(t *testing.T) {
	path := "../../.clawbench/generated/pdf-translate-demo/attention.pdf"
	if _, statErr := os.Stat(path); statErr != nil {
		t.Skip("demo paper not present; see .clawbench/generated/pdf-translate-demo/")
	}

	pages, err := PDFPagesText(path)
	require.NoError(t, err)
	require.Len(t, pages, 15)

	// Page 2 (index 1) is body text: title + 4 paragraphs + 2 section headings.
	p2 := pages[1]
	require.Equal(t, "text", p2.Kind)
	require.GreaterOrEqual(t, len(p2.Blocks), 6,
		"page 2 has 2 headings + 4 paragraphs; fewer means text was lost")
	require.LessOrEqual(t, len(p2.Blocks), 20,
		"more than 20 blocks on a prose page means the paragraph threshold collapsed")

	// Every block must be non-trivial prose, and the text must be readable
	// (spaces restored — the PDF character stream has no space characters,
	// they have to come back from x-coordinate gaps).
	for _, b := range p2.Blocks {
		require.GreaterOrEqual(t, len(b.Text), 6, "block too short: %q", b.Text)
		require.NotContains(t, b.Text, "  ", "double space means the gap rule is wrong: %q", b.Text)
	}
	joined := ""
	for _, b := range p2.Blocks {
		joined += " " + b.Text
	}
	require.Contains(t, joined, "Recurrent neural networks",
		"words must be separated — the space-gap rule is what restores them")
	require.Contains(t, joined, "Introduction")
	require.Contains(t, joined, "Background")

	// Ligatures must be expanded: a translator given "ﬁrmly" has to guess.
	require.NotContains(t, joined, "\ufb01", "unexpanded fi ligature")
	require.NotContains(t, joined, "\ufb02", "unexpanded fl ligature")

	// Hyphenated line breaks must be rejoined: "transduc-" + "tion".
	require.NotContains(t, joined, "transduc-",
		"a hyphen at a line break is a line-break artifact, not a word")

	// Coordinates must be inside the page box and ordered top-down: y is the
	// baseline of the last line of a block, y2 the top of its first line.
	for _, b := range p2.Blocks {
		require.Greater(t, b.X2, b.X, "block %q has x2 <= x", b.Text)
		require.GreaterOrEqual(t, b.Y2, b.Y, "block %q has Y2 < Y", b.Text)
		require.Greater(t, b.Y2, 0.0, "block %q has a negative top", b.Text)
		require.Less(t, b.Y2, 800.0, "block %q top is off the page", b.Text)
	}

	// A page with formulas (page 4, index 3) must still produce a sane number
	// of blocks — this is the exact page the prototype broke on (47 blocks).
	p4 := pages[3]
	require.Equal(t, "text", p4.Kind)
	require.Less(t, len(p4.Blocks), 30,
		"formula page fragmented into %d blocks: the leading threshold took the "+
			"minimum gap instead of the most common one", len(p4.Blocks))
	require.Greater(t, len(p4.Blocks), 3)
}

// TestPDFPagesText_MissingTextPageIsImage pins the scanned-page marker: a page
// with no extractable text must come back as Kind "image" so the caller sends
// the rendered page to a vision model instead of translating nothing.
func TestPDFPagesText_MissingTextPageIsImage(t *testing.T) {
	path := writeFile(t, t.TempDir(), "no-text.pdf", minimalPDFWithNoPages())
	pages, err := PDFPagesText(path)
	// A document with no pages at all is an error, not a page list.
	require.Error(t, err)
	var fe *FileError
	require.ErrorAs(t, err, &fe)
	require.Equal(t, ReasonPDFNoText, fe.Reason)

	// A page that exists but carries no text is the real "scanned page" case.
	textPath := writeFile(t, t.TempDir(), "blank.pdf", minimalPDFWithEmptyPage())
	pages, err = PDFPagesText(textPath)
	require.NoError(t, err)
	require.Len(t, pages, 1)
	require.Equal(t, "image", pages[0].Kind)
	require.Empty(t, pages[0].Blocks)
}

// TestPDFPagesText_MissingFileIsRejected pins the error the handler maps to a
// user-facing message.
func TestPDFPagesText_MissingFileIsRejected(t *testing.T) {
	_, err := PDFPagesText("/no/such/file.pdf")
	require.Error(t, err)
	var fe *FileError
	require.ErrorAs(t, err, &fe)
}

// TestPDFPagesText_ImageOnlySample pins the scanned-page sample in test/pdf.
//
// The file is the fixture for the "image-only page" case: one page, one
// bitmap, no text at all. The reading rail routes such a page to a vision
// model instead of translating an empty string, so the classification here is
// what makes that path reachable.
func TestPDFPagesText_ImageOnlySample(t *testing.T) {
	path := "../../test/pdf/scanned-pdf-image-only.pdf"
	if _, statErr := os.Stat(path); statErr != nil {
		t.Skip("scanned sample not present; see test/pdf/")
	}

	pages, err := PDFPagesText(path)
	require.NoError(t, err)
	require.Len(t, pages, 1)
	require.Equal(t, "image", pages[0].Kind,
		"an image-only page must be classified as image, not as an empty text page")
	require.Empty(t, pages[0].Blocks)
}

// TestPDFPagesText_TextSample pins the text-bearing counterpart of the scanned
// sample: the full paper (15 pages) with the characters really in the file.
//
// The pair exists so a reader can compare what the two paths do: the full
// paper boils down to paragraphs with coordinates, the one-page scanned copy
// to the "image" marker above.
func TestPDFPagesText_TextSample(t *testing.T) {
	path := "../../test/pdf/text-pdf-with-text.pdf"
	if _, statErr := os.Stat(path); statErr != nil {
		t.Skip("text sample not present; see test/pdf/")
	}

	pages, err := PDFPagesText(path)
	require.NoError(t, err)
	require.Len(t, pages, 15, "the sample is the full 15-page paper")

	// Every page carries text — this paper has no image-only pages.
	for _, p := range pages {
		require.Equal(t, "text", p.Kind, "page %d must be a text page", p.Page)
		require.NotEmpty(t, p.Blocks, "page %d lost all its text", p.Page)
	}

	// Every block carries a coordinate box — that box is what the reading
	// rail uses to point back at the page.
	for _, p := range pages {
		for _, b := range p.Blocks {
			require.NotEmpty(t, b.ID)
			require.Greater(t, b.X2, b.X, "block %q has no width", b.Text)
			require.GreaterOrEqual(t, b.Y2, b.Y, "block %q has an inverted box", b.Text)
		}
	}

	joined := ""
	for _, b := range pages[0].Blocks {
		joined += " " + b.Text
	}
	require.Contains(t, joined, "Attention Is All You Need")
}

// minimalPDFWithEmptyPage builds a well-formed 1-page PDF whose content stream
// is empty: a scanned page, as far as text extraction is concerned.
func minimalPDFWithEmptyPage() []byte {
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, 5)
	writeObj := func(i int, body string) {
		offsets[i] = b.Len()
		b.WriteString(itoa(i) + " 0 obj\n" + body + "\nendobj\n")
	}
	writeObj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	writeObj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
	writeObj(3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] >>")
	writeObj(4, "<< /Length 0 >>\nstream\n\nendstream")
	xref := b.Len()
	b.WriteString("xref\n0 5\n0000000000 65535 f \n")
	for i := 1; i <= 4; i++ {
		off := itoa(offsets[i])
		for len(off) < 10 {
			off = "0" + off
		}
		b.WriteString(off + " 00000 n \n")
	}
	b.WriteString("trailer\n<< /Size 5 /Root 1 0 R >>\nstartxref\n" + itoa(xref) + "\n%%EOF\n")
	return []byte(b.String())
}

func TestNormalizeChar(t *testing.T) {
	require.Equal(t, "fi", normalizeChar("\ufb01"))
	require.Equal(t, "fl", normalizeChar("\ufb02"))
	require.Equal(t, "ffi", normalizeChar("\ufb03"))
	require.Equal(t, "a", normalizeChar("a"))
}

func TestJoinLines_RejoinsHyphen(t *testing.T) {
	require.Equal(t, "transduction models", joinLines("transduc-", "tion models"))
	require.Equal(t, "a b", joinLines("a", "b"))
}

func TestMostCommonFloat(t *testing.T) {
	require.Equal(t, 10.5, mostCommonFloat([]float64{2.6, 2.6, 10.5, 10.5, 10.5}))
	require.Equal(t, 0.0, mostCommonFloat(nil))
	// ties → the smaller value
	require.Equal(t, 3.0, mostCommonFloat([]float64{5.0, 3.0}))
}

func TestIsPageFurniture(t *testing.T) {
	require.True(t, isPageFurniture("ashish@google.com"))
	require.True(t, isPageFurniture("arXiv:1706.03762v7 [cs.CL] 2 Aug 2023"))
	require.True(t, isPageFurniture("[∗][∗][∗][∗]"))
	require.False(t, isPageFurniture("Recurrent neural networks are great"))
}

func TestDominantSize(t *testing.T) {
	lines := []line{
		{size: 10}, {size: 10}, {size: 10},
		{size: 7}, {size: 7},
		{size: 12},
	}
	require.Equal(t, 10.0, dominantSize(lines))
}

var _ = fmt.Sprintf
