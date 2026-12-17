package kb

import (
	"fmt"
	"os"
	"strconv"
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
// so the rule must not demand overlap; but the other column's line is never a
// candidate, however close it sits.
func TestFragmentHost_NearestLine(t *testing.T) {
	const fragmentGap = 6.6
	above := line{text: "line above", y: 300, x: 108, x2: 504, size: 10, isBody: true}
	below := line{text: "line below", y: 289, x: 108, x2: 504, size: 10, isBody: true}
	// The fragment sits 4pt above `below` and 7pt under `above`… but 4 < 6.6,
	// so only the near one is in reach.
	frag := line{text: "T", y: 293, x: 280, x2: 288, size: 7, isBody: false}
	lines := []line{above, frag, below}

	require.Equal(t, 2, fragmentHost(lines, 1, fragmentGap, columnWidths(lines)),
		"the nearest normal line within the gap must win")

	// A two-column page: the same geometry, but the fragment belongs to the
	// left column and the near line is the right column's. Folding across the
	// gutter is what glued the left column's last line onto the right column's
	// prose.
	left := line{text: "left col", y: 289, x: 58, x2: 297, size: 10, isBody: true, col: -1}
	right := line{text: "right col", y: 293, x: 314, x2: 553, size: 10, isBody: true, col: 1}
	fragLeft := line{text: "T", y: 293, x: 280, x2: 288, size: 7, isBody: false, col: -1}
	twoCol := []line{right, fragLeft, left}
	require.Equal(t, 2, fragmentHost(twoCol, 1, fragmentGap, columnWidths(twoCol)),
		"a fragment must never fold into the other column's line")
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

// TestGroupIntoLines_TwoColumnsStayApart pins the fix for the two-column
// failure: two lines at the same height in different columns are two lines.
// Before, the grouper only looked at the baseline, so it produced one line
// holding the left column's sentence followed by the right column's.
func TestGroupIntoLines_TwoColumnsStayApart(t *testing.T) {
	chars := twoColumnPageChars(12)

	lines := groupIntoLines(chars)
	require.Len(t, lines, 24, "each column's lines must be a line of its own")

	// The reading order is the left column from top to bottom, then the right.
	for i, l := range lines {
		if i < 12 {
			require.Equal(t, -1, l.col, "line %d is left column", i)
		} else {
			require.Equal(t, 1, l.col, "line %d is right column", i)
		}
	}
	require.Equal(t, "left0 a full column of body text that fills it", lines[0].text)
	require.Equal(t, "left9 a full column of body text that fills it", lines[9].text)
	require.Equal(t, "right0 a full column of body text that fills it", lines[12].text,
		"the right column starts after the whole left column, not interleaved")
	require.NotContains(t, lines[0].text, "right",
		"the columns must never be glued into one line")
}

// TestDetectColumnLayout_OneColumnPageHasNoGutter pins the negative case: a
// single column of text must not be cut in two. The detector is what decides
// whether the split runs at all, so a false positive here would shred every
// one-column paper.
func TestDetectColumnLayout_OneColumnPageHasNoGutter(t *testing.T) {
	// Twelve full-width lines: one column, no gutter.
	chars := make([]pdf.Text, 0, 12*22)
	for row := range 12 {
		chars = append(chars, textRun("full width line of text", 72, 720-float64(row)*12, 10)...)
	}
	lay := detectColumnLayout(groupIntoChains(chars), typicalSize(chars))
	require.False(t, lay.twoColumn, "a one-column page must not be split")
}

// TestDetectColumnLayout_IgnoresScraps pins the other false positive: a page
// whose equations leave small fragments on both sides of the middle is still
// one column. Counting those scraps as "lines" of a column made the detector
// call such a page two-column and cut its real prose at a gutter that was
// never there.
func TestDetectColumnLayout_IgnoresScraps(t *testing.T) {
	chars := make([]pdf.Text, 0, 12*30+6*2)
	for row := range 12 {
		chars = append(chars, textRun("a full width line of body text", 72, 720-float64(row)*12, 10)...)
	}
	// Small fragments on both sides of the middle (an equation's sub/superscripts).
	for row := range 6 {
		y := 700 - float64(row)*24
		chars = append(chars, textRun("i", 200, y, 7)...)
		chars = append(chars, textRun("j", 400, y, 7)...)
	}
	lay := detectColumnLayout(groupIntoChains(chars), typicalSize(chars))
	require.False(t, lay.twoColumn,
		"fragments are not lines of a column and must not make a page two-column")
}

// TestSplitChainAtGutter_KeepsFullWidthLine pins what must NOT be split: a
// title or caption running across the page has word spaces only, so it stays
// one line. Cutting it would turn every heading into two half sentences.
func TestSplitChainAtGutter_KeepsFullWidthLine(t *testing.T) {
	lay := columnLayout{twoColumn: true, gutterLo: 296, gutterHi: 314, bodySize: 10}
	// One run of text at 10pt crossing the gutter with ordinary word spacing.
	chain := textRun("FewFaceNet A Lightweight Few Shot Learning based Incremental Face", 58, 700, 10)
	parts := splitChainAtGutter(chain, lay)
	require.Len(t, parts, 1, "a full-width line has no gutter to split at")
}

// TestSplitChainAtGutter_SplitsOnRealGap pins the positive case: a chain with
// glyphs on both sides of a real blank band is two columns' lines.
func TestSplitChainAtGutter_SplitsOnRealGap(t *testing.T) {
	lay := columnLayout{twoColumn: true, gutterLo: 296, gutterHi: 314, bodySize: 10}
	left := textRun("left column line ends here", 58, 700, 10)
	right := textRun("right column line starts here", 334, 700, 10)
	chain := append(append([]pdf.Text{}, left...), right...)
	parts := splitChainAtGutter(chain, lay)
	require.Len(t, parts, 2, "the gutter must cut the chain in two")
}

// TestLineGaps_IgnoresTheColumnSeam pins the second symptom: the paragraph
// threshold is the modal gap between consecutive body lines, and the seam
// between the left column's last line and the right column's first is not a
// line gap. Counting it dragged the modal gap to half a leading, so every line
// became its own paragraph.
//
// The fixture is built so the seam would WIN the mode if it were counted: each
// column has two lines, so there are 2 real gaps and 1 seam — and the seam is
// 12pt against the real leading's 24pt. Counting the seam would make 12 the
// mode; the real leading is 24.
func TestLineGaps_IgnoresTheColumnSeam(t *testing.T) {
	lines := []line{
		{text: "l1", y: 324, x: 58, x2: 297, size: 10, isBody: true, col: -1},
		{text: "l2", y: 300, x: 58, x2: 297, size: 10, isBody: true, col: -1},
		// The seam: the right column's top line sits 12pt above the left
		// column's last line — a plausible-looking "gap" that is not a gap.
		{text: "r1", y: 312, x: 314, x2: 553, size: 10, isBody: true, col: 1},
		{text: "r2", y: 288, x: 314, x2: 553, size: 10, isBody: true, col: 1},
	}
	gaps := lineGaps(lines)
	require.Equal(t, []float64{24, 24}, gaps,
		"only same-column pairs are line gaps; the seam is not one")
	require.Equal(t, 24.0, mostCommonFloat(gaps),
		"the leading is the real line spacing, not the seam's 12pt")
}

// TestFoldFragments_DoesNotEatBodyLines pins the third symptom: on a
// two-column page the widest line is a full-width title, twice a column's
// width, so measuring against it made every ordinary body line look like a
// formula fragment.
//
// The column width is deliberately 30% of the page width: 148.5 < 495*0.35 is
// TRUE, so the old page-wide threshold would call every one of these body lines
// a fragment and fold it into its neighbor. Per column the widest line is 148.5
// itself, and a line that fills its column is never a fragment.
func TestFoldFragments_DoesNotEatBodyLines(t *testing.T) {
	const colX, colX2 = 58.0, 206.5 // 148.5pt wide: 30% of the page
	const col2X, col2X2 = 314.0, 462.5
	lines := make([]line, 0, 9)
	lines = append(lines, line{text: "A full width title that spans both columns of the page", y: 700, x: 58, x2: 553, size: 14, isBody: true, col: 0})
	for i := range 4 {
		y := 680 - float64(i)*12
		lines = append(lines,
			line{text: "left column body line", y: y, x: colX, x2: colX2, size: 10, isBody: true, col: -1},
			line{text: "right column body line", y: y, x: col2X, x2: col2X2, size: 10, isBody: true, col: 1},
		)
	}
	// The fixture only means anything if the page-wide threshold really would
	// have called these fragments.
	pageWidest := 553.0 - 58.0
	require.True(t, colX2-colX < pageWidest*0.35,
		"fixture check: the column must be narrow enough for the old rule to bite")

	before := len(lines)
	got := foldFragments(lines, 6.6)
	require.Len(t, got, before, "no body line is a fragment")
	for _, l := range got {
		require.NotContains(t, l.text, "left column body line right",
			"lines must never be merged across the gutter")
	}
}

// TestGroupIntoParas_NeverSpansTwoColumns pins the paragraph rule: the left
// column's last line and the right column's first line are adjacent in reading
// order but belong to different paragraphs.
//
// The fixture makes the column tag the ONLY thing that can separate them: both
// lines share the same x (so the column-jump rule cannot fire), the gap is 12pt
// with a 15pt threshold (so the spacing rule cannot fire), and the sizes match.
// The old code — which had neither the col tag nor the rule — merged them into
// one paragraph.
func TestGroupIntoParas_NeverSpansTwoColumns(t *testing.T) {
	lines := []line{
		{text: "the left column ends here", y: 300, x: 58, x2: 297, size: 10, isBody: true, col: -1},
		{text: "and the right column begins", y: 288, x: 58, x2: 297, size: 10, isBody: true, col: 1},
	}
	paras := groupIntoParas(lines, 15, 12, 10)
	require.Len(t, paras, 2, "a paragraph must not span two columns")
	require.Equal(t, "the left column ends here", paras[0].text)
	require.Equal(t, "and the right column begins", paras[1].text)

	// And the control: with the same geometry but one column tag, they DO
	// merge — the fixture is not passing for some other reason.
	oneCol := []line{
		{text: "the left column ends here", y: 300, x: 58, x2: 297, size: 10, isBody: true, col: 0},
		{text: "and the right column begins", y: 288, x: 58, x2: 297, size: 10, isBody: true, col: 0},
	}
	require.Len(t, groupIntoParas(oneCol, 15, 12, 10), 1,
		"same tag, same geometry: these are one paragraph")
}

// TestGlyphWidth_KeepsZeroWidthText pins the fourth fix: LTC_CVPR2020 reports
// W = 0 for all 26145 glyphs, and dropping zero-width glyphs threw the whole
// 23-page document away — every page came back as "no text" and the reading
// rail offered to send it to a vision model.
func TestGlyphWidth_KeepsZeroWidthText(t *testing.T) {
	require.InDelta(t, 5.0, glyphWidth(pdf.Text{S: "a", W: 0, FontSize: 10}), 1e-9,
		"a zero-width glyph gets half an em, not nothing")
	require.Equal(t, 0.0, glyphWidth(pdf.Text{S: " ", W: 0, FontSize: 10}),
		"whitespace stays zero-width: it must not move a box's right edge")
	require.Equal(t, 6.0, glyphWidth(pdf.Text{S: "a", W: 6, FontSize: 10}),
		"a measured glyph keeps its own width")
}

// TestGroupPageBlocks_ZeroWidthGlyphsStillProduceText is the same fix one level
// up: a page whose glyphs all report zero width still yields blocks.
func TestGroupPageBlocks_ZeroWidthGlyphsStillProduceText(t *testing.T) {
	chars := make([]pdf.Text, 0, 21)
	for i, r := range "Opening paragraph ten" {
		chars = append(chars, pdf.Text{S: string(r), X: 10 + float64(i)*5, Y: 100, W: 0, FontSize: 10})
	}
	blocks := groupPageBlocks(1, chars)
	require.NotEmpty(t, blocks, "a page with zero-width glyphs still has text")
	require.Contains(t, blocks[0].Text, "Opening paragraph")
}

// TestDetectColumnLayout_ScalesWithTypeSize pins the rule that the gutter
// thresholds follow the type size rather than a fixed number of points.
//
// The same two-column layout set in 8pt and in 28pt type is the same layout;
// its gutter is 1.6em in both cases, which is 12.8pt in the small one and
// 44.8pt in the large one. A threshold written in points would accept one and
// reject the other.
func TestDetectColumnLayout_ScalesWithTypeSize(t *testing.T) {
	for _, size := range []float64{8, 10, 12, 16, 20, 28} {
		// Two columns of 24 glyphs, a 1.6em gutter between them: a real paper's
		// proportions, scaled with the type.
		colW := 24 * size
		gutter := 1.6 * size
		left := 60.0
		right := left + colW + gutter
		chars := make([]pdf.Text, 0, 24*24*2)
		for row := range 24 {
			y := 700 - float64(row)*size*1.2
			for i := range 24 {
				chars = append(chars,
					pdf.Text{S: "a", X: left + float64(i)*size, Y: y, W: size * 0.8, FontSize: size},
					pdf.Text{S: "b", X: right + float64(i)*size, Y: y, W: size * 0.8, FontSize: size},
				)
			}
		}
		lay := detectColumnLayout(groupIntoChains(chars), typicalSize(chars))
		require.True(t, lay.twoColumn, "%.0fpt type: the two columns must still be found", size)
		// The gutter is 1.6em: the measured band has to sit inside it, not at
		// a fixed distance.
		require.GreaterOrEqual(t, lay.gutterLo, left+colW-size,
			"%.0fpt type: the gutter must start at the left column's edge", size)
		require.LessOrEqual(t, lay.gutterHi, right+size,
			"%.0fpt type: the gutter must end at the right column's edge", size)
		require.Len(t, groupIntoLines(chars), 48,
			"%.0fpt type: 24 rows x 2 columns must be 48 lines", size)
	}
}

// TestSplitChainAtGutter_UsesTheSameThresholdAsDetection pins the consistency
// between the two places that look for a gutter.
//
// Detection accepts a band from gutterEm (0.9em) up, so the split has to cut on
// the same threshold. It used to demand 1.5em: every page whose gutter measured
// 0.9-1.5em was detected as two-column and then never split, so its lines came
// out with both columns glued together — ConfidenceEdges_ICCV2023 p1 has a
// 1.00em gutter and 44 of its 63 lines were still merged.
func TestSplitChainAtGutter_UsesTheSameThresholdAsDetection(t *testing.T) {
	const size = 10.0
	for _, em := range []float64{0.9, 1.0, 1.2, 1.5, 2.0} {
		// The band is what gutterFromProjection would report: a window of one
		// em around the middle of the gutter.
		gutterW := em * size
		const leftX2 = 296.0
		lay := columnLayout{
			twoColumn: true,
			gutterLo:  leftX2,
			gutterHi:  leftX2 + gutterW,

			bodySize: size,
		}
		left := textRun("left column line ends", 58, 700, size)
		right := textRun("right column line starts", leftX2+gutterW+2, 700, size)
		chain := append(append([]pdf.Text{}, left...), right...)
		parts := splitChainAtGutter(chain, lay)
		require.Len(t, parts, 2,
			"a %.1fem gutter must cut the line: detection accepts it, so the split must too", em)
	}
}

// TestSplitChainAtGutter_RightColumnStartsPastTheBand pins the "overlaps the
// band" condition. The band is the widest SPARSE run, which is narrower than
// the real white space: the right column's first glyph starts past gutterHi.
// Requiring both ends to be inside the band failed on almost every line.
func TestSplitChainAtGutter_RightColumnStartsPastTheBand(t *testing.T) {
	lay := columnLayout{
		twoColumn: true,
		gutterLo:  296, gutterHi: 306, bodySize: 10,
	}
	// The left column ends at 296 (inside the band's edge), the right column
	// starts at 322 — well past gutterHi.
	left := textRun("left column line ends", 58, 700, 10)
	right := textRun("right column line starts", 322, 700, 10)
	chain := append(append([]pdf.Text{}, left...), right...)
	require.Len(t, splitChainAtGutter(chain, lay), 2,
		"the right column starting past the band is still a gutter, not a word space")
}

// TestReorderByColumn_AssignsByBandNotCenter pins how a line is tagged: by the
// band, not by its center. A line that starts inside the band (a reference
// list's "[15]", a two-column table row) used to be tagged full-width, which
// cut the reading order in two — BetterSubgraphs_2023 p9 came out with its left
// column in 13-line fragments and its right column interleaved.
func TestReorderByColumn_AssignsByBandNotCenter(t *testing.T) {
	lay := columnLayout{
		twoColumn: true,
		gutterLo:  296, gutterHi: 314, bodySize: 10,
	}
	lines := []line{
		{text: "left 1", y: 700, x: 58, x2: 296, size: 10, isBody: true},
		{text: "right 1", y: 700, x: 315, x2: 553, size: 10, isBody: true},
		{text: "left 2", y: 688, x: 58, x2: 296, size: 10, isBody: true},
		{text: "right 2", y: 688, x: 315, x2: 553, size: 10, isBody: true},
		// Starts inside the band but ends well right of it: the right column.
		{text: "[15] right 3", y: 676, x: 300, x2: 553, size: 10, isBody: true},
		{text: "left 3", y: 676, x: 58, x2: 296, size: 10, isBody: true},
	}
	got := reorderByColumn(lines, lay)
	require.Equal(t, []string{"left 1", "left 2", "left 3", "right 1", "right 2", "[15] right 3"},
		lineTexts(got),
		"a line starting inside the band is the right column's, not full-width")
	for _, l := range got {
		require.NotEqual(t, 0, l.col,
			"%q must belong to a column: no line here spans the whole band", l.text)
	}
}

// TestDetectColumnLayout_ShortPageIsStillTwoColumns pins the chain-count guard.
// A chain is a baseline, and on a page whose columns line up row for row the
// two columns SHARE one chain per row — so the old "at least 10 chains" guard
// meant "at least 10 rows", and a short section or a page of 28pt type was
// never detected. Its columns stayed glued.
func TestDetectColumnLayout_ShortPageIsStillTwoColumns(t *testing.T) {
	const size = 10.0
	const colW = 24 * size
	const gutter = 1.6 * size
	const left = 60.0
	right := left + colW + gutter
	for _, rows := range []int{6, 8, 9, 10} {
		var chars []pdf.Text
		for row := range rows {
			y := 700 - float64(row)*size*1.2
			for i := range 24 {
				chars = append(chars,
					pdf.Text{S: "a", X: left + float64(i)*size, Y: y, W: size * 0.8, FontSize: size},
					pdf.Text{S: "b", X: right + float64(i)*size, Y: y, W: size * 0.8, FontSize: size},
				)
			}
		}
		lay := detectColumnLayout(groupIntoChains(chars), typicalSize(chars))
		require.True(t, lay.twoColumn, "%d rows: a short two-column page must still be detected", rows)
		require.Len(t, groupIntoLines(chars), rows*2,
			"%d rows: both columns must come out as separate lines", rows)
	}
}

// TestDetectColumnLayout_GutterBandStaysInsideTheClusters pins where the band
// the projection measures has to sit: inside the gap the line clusters left,
// not inside either column's text. A band that starts inside the left column
// (ResilientClassIncremental p7 measured a band starting at 272.4 when the
// clusters left the gap at 301.0) tags the left column's own lines as
// full-width and breaks the reading order.
//
// The fixture includes one wide table row crossing the gutter, which is what
// makes the projection's band narrower than the cluster gap in the first place.
func TestDetectColumnLayout_GutterBandStaysInsideTheClusters(t *testing.T) {
	const size = 10.0
	// Two columns with a 1.6em gutter, and one wide table row crossing it.
	const colW = 24 * size
	const gutter = 1.6 * size
	const left = 60.0
	right := left + colW + gutter
	chars := make([]pdf.Text, 0, 20*24*2+45)
	for row := range 20 {
		y := 700 - float64(row)*size*1.2
		for i := range 24 {
			chars = append(chars,
				pdf.Text{S: "a", X: left + float64(i)*size, Y: y, W: size * 0.8, FontSize: size},
				pdf.Text{S: "b", X: right + float64(i)*size, Y: y, W: size * 0.8, FontSize: size},
			)
		}
	}
	// One full-width caption row crossing the gutter (what makes the
	// projection's band narrower than the cluster gap).
	chars = append(chars, textRun("a figure caption running across the whole page width here", left, 500, size)...)
	lay := detectColumnLayout(groupIntoChains(chars), typicalSize(chars))
	require.True(t, lay.twoColumn)
	require.GreaterOrEqual(t, lay.gutterLo, left+colW-size,
		"the band must not start inside the left column's text")
	require.LessOrEqual(t, lay.gutterHi, right+size,
		"the band must not end inside the right column's text")
}

// TestDetectColumnLayout_TablePageIsNotTwoColumns pins the false positive the
// "band stays near the middle" guard exists for.
//
// A single-column page with a two-column table has two clusters of lines (the
// cells), so the cluster path says "two columns" — but the band it measures is
// the gap between the table's columns, which sits off to one side of the text
// block. Treating it as a gutter splits every wrapped cell in two and reorders
// the page: the table is read as "all left cells, then all right cells", with
// the rows' y jumping back up between the two halves.
func TestDetectColumnLayout_TablePageIsNotTwoColumns(t *testing.T) {
	const size = 10.0
	chars := make([]pdf.Text, 0, 3*50+5*3*2*9)
	y := 700.0
	// Three full-width body lines.
	for range 3 {
		chars = append(chars, textRun("a full width body line of text spanning the whole page", 60, y, size)...)
		y -= size * 1.2
	}
	// A five-row, two-column table whose cells wrap onto three lines each. The
	// table sits in the left two thirds of the page, so its column gap is not
	// the page's middle.
	for range 5 {
		for range 3 {
			chars = append(chars, textRun("cell text", 100, y, size)...)
			chars = append(chars, textRun("other cell", 190, y, size)...)
			y -= size * 1.2
		}
		y -= 4
	}
	lay := detectColumnLayout(groupIntoChains(chars), typicalSize(chars))
	require.False(t, lay.twoColumn,
		"a table's column gap is not the page's gutter: the page must stay one column")
}

// TestSplitChainAtGutter_KeepsStretchedHeadingSpace pins the other half of the
// width rule: a full-width heading whose word space happens to land inside the
// band must stay one line. The space is a word space however wide it is set,
// so it covers only part of the band; cutting there turned one heading into two
// half sentences and pushed its right half after the left column.
func TestSplitChainAtGutter_KeepsStretchedHeadingSpace(t *testing.T) {
	lay := columnLayout{twoColumn: true, gutterLo: 290, gutterHi: 313, bodySize: 10}
	// A heading at 10pt whose stretched space lands inside the band: the first
	// half ends at 296 (inside the band's left edge) and the second starts at
	// 310 — a 14pt gap, two thirds of the 23pt band. A column break leaves the
	// whole band blank, so this is not one.
	// textRun lays glyphs 5pt apart, so a 10-glyph run starting at 246 ends at 296.
	left := textRun("A Study of", 246, 740, 10)
	right := textRun("Gutter Splits", 310, 740, 10)
	chain := append(append([]pdf.Text{}, left...), right...)
	parts := splitChainAtGutter(chain, lay)
	require.Len(t, parts, 1,
		"a stretched word space inside a heading is not a column break")
}

// TestAppendToLine_KeepsSpaceGlyphs pins the space fix. A file whose glyphs all
// report W=0 (LTC_CVPR2020) still carries real space glyphs; the old code asked
// for a width first and dropped every space, so a 580-character block came out
// as 7 tokens with no break between the words.
func TestAppendToLine_KeepsSpaceGlyphs(t *testing.T) {
	l := line{text: "text", x: 10, x2: 30, size: 12, y: 700}
	appendToLine(&l, pdf.Text{S: " ", X: 30, Y: 700, W: 0, FontSize: 12})
	appendToLine(&l, pdf.Text{S: "P", X: 30, Y: 700, W: 0, FontSize: 12})
	appendToLine(&l, pdf.Text{S: "r", X: 30, Y: 700, W: 0, FontSize: 12})
	require.Equal(t, "text Pr", l.text,
		"a space glyph is a word break even when it has no width")

	// A run of spaces collapses to one break: the first closes "Pr", the rest
	// change nothing.
	appendToLine(&l, pdf.Text{S: " ", X: 30, Y: 700, W: 0, FontSize: 12})
	appendToLine(&l, pdf.Text{S: " ", X: 30, Y: 700, W: 0, FontSize: 12})
	appendToLine(&l, pdf.Text{S: "o", X: 30, Y: 700, W: 0, FontSize: 12})
	require.Equal(t, "text Pr o", l.text, "a run of spaces is one break")
	require.NotContains(t, l.text, "  ", "never two spaces in a row")
}

// TestGroupPageBlocks_ZeroWidthGlyphsKeepWordBreaks is the same fix one level
// up: a page whose glyphs all report zero width must still have spaces between
// its words.
func TestGroupPageBlocks_ZeroWidthGlyphsKeepWordBreaks(t *testing.T) {
	chars := make([]pdf.Text, 0, 18)
	for i, r := range "one two three four" {
		chars = append(chars, pdf.Text{
			S: string(r), X: 10 + float64(i)*5, Y: 100, W: 0, FontSize: 10,
		})
	}
	blocks := groupPageBlocks(1, chars)
	require.NotEmpty(t, blocks)
	require.Equal(t, "one two three four", blocks[0].Text,
		"every word must survive as a separate token")
}

// twoColumnPageChars builds a two-column page as a character stream, with the
// proportions of a real paper: two 239pt columns and a 17pt gutter.
func twoColumnPageChars(rows int) []pdf.Text {
	body := " a full column of body text that fills it"
	chars := make([]pdf.Text, 0, rows*2*(len(body)+7))
	for row := range rows {
		y := 700 - float64(row)*12
		chars = append(chars, textRun("left"+colTag(row)+body, 58, y, 10)...)
		chars = append(chars, textRun("right"+colTag(row)+body, 314, y, 10)...)
	}
	return chars
}

// textRun lays one string out as a run of glyphs, 5pt per glyph.
func textRun(s string, x, y, size float64) []pdf.Text {
	out := make([]pdf.Text, 0, len(s))
	for i, r := range s {
		out = append(out, pdf.Text{
			S: string(r), X: x + float64(i)*5, Y: y, W: 5, FontSize: size,
		})
	}
	return out
}

// colTag names a row for the two-column fixture ("left0", "right3", …).
func colTag(n int) string {
	return strconv.Itoa(n)
}

// lineTexts is the text of each line, in order — what a reading-order test
// wants to assert on.
func lineTexts(lines []line) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.text
	}
	return out
}
