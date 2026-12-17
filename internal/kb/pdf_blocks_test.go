package kb

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ledongthuc/pdf"
	"github.com/stretchr/testify/require"
)

// TestBoxPadding_ScalesWithSize pins the padding rule itself: the hanging
// depth is a fraction of the font size, not a fixed offset — a 17pt heading
// hangs 2.4pt, which a flat 1pt pad would still clip.
func TestBoxPadding_ScalesWithSize(t *testing.T) {
	require.InDelta(t, 10*descentRatio, descent(10), 1e-9)
	require.InDelta(t, 17*descentRatio, descent(17), 1e-9)
	require.Greater(t, descent(17), descent(10),
		"the pad must grow with the font size")
	// The pad must clear the measured hanging depth of body text (2.1pt at
	// 10pt) with a little room, without eating the line gap (10.91pt).
	require.GreaterOrEqual(t, descent(10), 2.1)
	require.Less(t, descent(10), 3.5)
}

// TestFoldFragments pins the fragment rule on hand-built lines, without a PDF
// in the way: a small or narrow line closer than the leading joins the line it
// touches, and it may sit ABOVE that line or BELOW it — a footnote marker and
// a superscript are emitted in different orders. A short line on the normal
// line grid is a line of its own and must stay one.
func TestFoldFragments(t *testing.T) {
	const leading = 11.0
	const fragmentGap = leading * 0.6
	body := func(text string, y, x, x2 float64) line {
		return line{text: text, y: y, x: x, x2: x2, size: 10, isBody: true}
	}

	lines := []line{
		body("A real body line that fills the column", 300, 108, 504),
		// A superscript fragment 3pt below the baseline: not on the line grid.
		{text: "T", y: 297, x: 372, x2: 378, size: 7, isBody: false},
		// The next real line: same column, so it must join the same paragraph.
		body("and the sentence continues here", 289, 108, 504),
		// A footnote marker ABOVE the line it belongs to (it overlaps the
		// line's left edge, as a real superscript does).
		{text: "4", y: 250, x: 108, x2: 116, size: 6, isBody: false},
		body("the footnote line itself", 247, 112, 504),
		// A genuinely short last line on the grid: a line of its own, since
		// nothing sits within the fragment gap.
		body("works.", 220, 108, 160),
	}

	got := foldFragments(lines, fragmentGap)
	require.Len(t, got, 4, "two fragments should have been folded away")
	require.Contains(t, got[0].text, "A real body line")
	require.Contains(t, got[0].text, "T", "the fragment text must survive")
	require.Equal(t, got[0].y, 300.0, "the host line keeps its own geometry")
	require.Contains(t, got[2].text, "the footnote line itself")
	require.Contains(t, got[2].text, "4", "a fragment above its line must survive too")
	require.Equal(t, "works.", got[3].text)

	paras := groupIntoParas(got, leading*1.25, leading, 10)
	require.Len(t, paras, 3, "the fragments must not have split any paragraph")
	require.Contains(t, paras[0].text, "A real body line")
	require.Contains(t, paras[0].text, "and the sentence continues here")
}

// TestIsFragmentLine pins the two signals the fragment rule needs, and the
// limit of the rule: a line that fills the column is text, whatever its size.
func TestIsFragmentLine(t *testing.T) {
	const maxWidth = 396.0
	require.True(t, isFragmentLine(
		line{text: "T", y: 297, x: 372, x2: 378, size: 7, isBody: false}, maxWidth),
		"a superscript is narrow and small")
	require.True(t, isFragmentLine(
		line{text: "√", y: 297, x: 250, x2: 266, size: 10, isBody: true}, maxWidth),
		"a square-root sign is body size but narrow")
	require.False(t, isFragmentLine(
		line{text: "a body line", y: 289, x: 108, x2: 504, size: 10, isBody: true}, maxWidth),
		"a full-width body line is not a fragment")
}

// TestFragmentHost_NearestLine pins the host choice: the nearest normal line
// wins, above or below — an exponent can sit just past its line's right edge,
// so the rule must not demand horizontal overlap.
func TestFragmentHost_NearestLine(t *testing.T) {
	const maxWidth = 396.0
	const fragmentGap = 6.6
	above := line{text: "line above", y: 300, x: 108, x2: 504, size: 10, isBody: true}
	below := line{text: "line below", y: 289, x: 108, x2: 504, size: 10, isBody: true}
	// The fragment sits 4pt above `below` and 7pt under `above`… but 4 < 6.6,
	// so only the near one is in reach.
	frag := line{text: "T", y: 293, x: 280, x2: 288, size: 7, isBody: false}
	lines := []line{above, frag, below}

	require.Equal(t, 2, fragmentHost(lines, 1, maxWidth, fragmentGap),
		"the nearest normal line within the gap must win")
}

// TestFoldFragments_LeavesStandaloneFragmentAlone pins what happens when a
// fragment has no host: it stays as it is, so no text is ever dropped.
func TestFoldFragments_LeavesStandaloneFragmentAlone(t *testing.T) {
	lines := []line{
		{text: "T", y: 700, x: 372, x2: 378, size: 7, isBody: false},
		{text: "a body line far below", y: 400, x: 108, x2: 504, size: 10, isBody: true},
	}
	got := foldFragments(lines, 6.6)
	require.Len(t, got, 2)
	require.Equal(t, "T", got[0].text)
}

// TestDropBlankLines pins the other half of the same failure, the one the
// abstract of the test paper shows: an arXiv paper carries an invisible stamp
// beside the text column — zero-width, zero-size glyphs all at one x. They form
// a "line" with no text, and because that line sits at x=32 it then owns the
// paragraph's x: the next real line (x=144) looks like a column switch and the
// paragraph is cut in two.
func TestDropBlankLines(t *testing.T) {
	lines := []line{
		{
			text: "best models from the literature. We show that the Transformer generalizes well to",
			y:    240.13, x: 143.87, x2: 468.13, size: 9.92, isBody: true,
		},
		// The invisible stamp: no text, and an x nowhere near the column.
		{y: 237.00, x: 32.00, x2: 32.00},
		{
			text: "other tasks by applying it successfully to English constituency parsing both with",
			y:    229.22, x: 143.87, x2: 468.14, size: 10.11, isBody: true,
		},
	}

	got := dropBlankLines(lines)
	require.Len(t, got, 2, "the empty line survived")

	paras := groupIntoParas(got, 11*1.25, 11, 10)
	require.Len(t, paras, 1,
		"an empty line's x must not be read as a column switch")
	require.Contains(t, paras[0].text, "generalizes well to other tasks")
}

// TestGroupIntoLines_DropsBlankLine is the same rule one step earlier: the
// invisible stamp has to be gone by the time paragraph grouping sees the lines.
func TestGroupIntoLines_DropsBlankLine(t *testing.T) {
	chars := []pdf.Text{
		{S: "b", X: 144, W: 5, Y: 240, FontSize: 10},
		{S: "a", X: 149, W: 5, Y: 240, FontSize: 10},
		// The stamp glyphs: zero width and zero size, all at x=32.
		{S: "a", X: 32, W: 0, Y: 237, FontSize: 0},
		{S: "r", X: 32, W: 0, Y: 237, FontSize: 0},
		{S: "c", X: 32, W: 0, Y: 237, FontSize: 0},
		{S: "o", X: 144, W: 5, Y: 229, FontSize: 10},
		{S: "d", X: 149, W: 5, Y: 229, FontSize: 10},
	}

	lines := groupIntoLines(chars)
	require.Len(t, lines, 2, "a line with no text must not reach the grouper")
	require.Equal(t, "ba", lines[0].text)
	require.Equal(t, "od", lines[1].text)
}

// TestPDFPagesText_MissingTextPageIsImage pins the scanned-page marker: a page
// with no extractable text must come back as Kind "image" so the caller sends
// the rendered page to a vision model instead of translating nothing.
func TestPDFPagesText_MissingTextPageIsImage(t *testing.T) {
	path := writeFile(t, t.TempDir(), "no-text.pdf", minimalPDFWithNoPages())
	// A document with no pages at all is an error, not a page list.
	_, err := PDFPagesText(path)
	require.Error(t, err)
	var fe *FileError
	require.ErrorAs(t, err, &fe)
	require.Equal(t, ReasonPDFNoText, fe.Reason)

	// A page that exists but carries no text is the real "scanned page" case.
	textPath := writeFile(t, t.TempDir(), "blank.pdf", minimalPDFWithEmptyPage())
	pages, err := PDFPagesText(textPath)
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

func TestGroupIntoLines_NonTransitiveBaselinesStayOrdered(t *testing.T) {
	// y = 0, 0.15, 0.3 with tol = 0.2: the old comparator said "same line" for
	// (0, 0.15) and (0.15, 0.3) but "0 is above 0.3" — not a strict weak
	// ordering, so sort.SliceStable's output was unspecified. Quantising the
	// baseline into rows of height tol makes the ordering total: the result
	// must not depend on input order.
	chars := []pdf.Text{
		{S: "c", X: 20, Y: 0, W: 5, FontSize: 10},
		{S: "a", X: 0, Y: 0, W: 5, FontSize: 10},
		{S: "b", X: 10, Y: 0, W: 5, FontSize: 10},
		{S: "x", X: 0, Y: 0.15, W: 5, FontSize: 10},
		{S: "y", X: 10, Y: 0.15, W: 5, FontSize: 10},
		{S: "z", X: 0, Y: 0.3, W: 5, FontSize: 10},
	}
	perms := [][]int{
		{0, 1, 2, 3, 4, 5},
		{5, 4, 3, 2, 1, 0},
		{3, 0, 5, 1, 4, 2},
		{1, 5, 2, 4, 0, 3},
	}
	var want []string
	for _, perm := range perms {
		in := make([]pdf.Text, len(chars))
		for i, idx := range perm {
			in[i] = chars[idx]
		}
		lines := groupIntoLines(in)
		got := make([]string, len(lines))
		for i, l := range lines {
			got[i] = l.text
		}
		if want == nil {
			want = got
			// Rows are 0.2 high: 0.3 is alone on top, 0.15 and 0 in the next.
			require.Len(t, got, 1, "0.15 and 0 share a row; 0.3 chains onto it")
		} else {
			require.Equal(t, want, got, "result must not depend on input order")
		}
	}
}

func TestGroupIntoParas_ZeroHeightBox(t *testing.T) {
	// A single line has yTop = y + size > y, so the box is never empty.
	paras := groupIntoParas([]line{{text: "Hello world", x: 10, x2: 100, y: 50, size: 10}}, 15, 12, 10)
	require.Len(t, paras, 1)
	require.Equal(t, 60.0, paras[0].yTop)
	require.Equal(t, 50.0, paras[0].yBottom)
}

func TestRecoverPageBlocks_PanicBecomesError(t *testing.T) {
	// A panic while parsing one page must surface as an error naming the page,
	// not as "no blocks" (which the caller would send to a vision model).
	blocks, err := recoverPageBlocks(7, func() ([]PDFTextBlock, error) {
		panic("boom")
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "PDF page 7 parse failed")
	require.Contains(t, err.Error(), "boom")
	require.Nil(t, blocks)

	ok, err := recoverPageBlocks(7, func() ([]PDFTextBlock, error) {
		return []PDFTextBlock{{ID: "p7-0"}}, nil
	})
	require.NoError(t, err)
	require.Len(t, ok, 1)
}

func TestPageMarker(t *testing.T) {
	// A page that failed to parse is reported as its own kind: the client must
	// show the failure, not hand the page to a vision model as if it were a
	// scan. No blocks and no error is the scanned-page marker; blocks are a
	// text page.
	broken := pageMarker(3, nil, fmt.Errorf("PDF page 3 parse failed: boom"))
	require.Equal(t, "error", broken.Kind)
	require.Contains(t, broken.Broken, "boom")
	require.Empty(t, broken.Blocks)

	empty := pageMarker(4, nil, nil)
	require.Equal(t, "image", empty.Kind)
	require.Empty(t, empty.Broken)

	text := pageMarker(5, []PDFTextBlock{{ID: "p5-0", Text: "hi"}}, nil)
	require.Equal(t, "text", text.Kind)
	require.Len(t, text.Blocks, 1)
	require.Empty(t, text.Broken)
}

func TestGroupPageBlocks_DescentsBelowBaseline(t *testing.T) {
	// Body text: the block's bottom must sit 0.2em below the last baseline
	// (descenders), and the top stays at the first line's top.
	chars := pdf.Text{S: "x", X: 10, Y: 100, W: 5, FontSize: 10}
	row := make([]pdf.Text, 0, len("Opening paragraph ten"))
	for i, r := range "Opening paragraph ten" {
		chars.S = string(r)
		chars.X = 10 + float64(i)*6
		row = append(row, chars)
	}
	blocks := groupPageBlocks(1, row)
	require.Len(t, blocks, 1)
	require.InDelta(t, 100-descent(10), blocks[0].Y, 0.001)
	require.InDelta(t, 110, blocks[0].Y2, 0.001)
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
		{size: 10},
		{size: 10},
		{size: 10},
		{size: 7},
		{size: 7},
		{size: 12},
	}
	require.Equal(t, 10.0, dominantSize(lines))
}

var _ = fmt.Sprintf
