package kb

import (
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/ledongthuc/pdf"
)

// PDFTextBlock is one paragraph of a PDF page, with the box it occupies.
//
// The coordinates are PDF points, y increasing UPWARD (the PDF convention):
// Y is the baseline of the block's LAST line, Y2 the top of its first line.
// The caller converts to screen coordinates (which measure from the top) —
// keeping the PDF's own convention here means nothing has to be un-flipped
// twice. The box is in the page's own (unrotated) user space: a page carrying
// a /Rotate entry is drawn rotated by the viewer, not here.
type PDFTextBlock struct {
	// ID is stable for one page's block: "p<page>-<index>". The translation
	// panel keys its per-block results on it, so it must be unique within a
	// document and not change between two reads of the same file.
	ID   string  `json:"id"`
	Text string  `json:"text"`
	X    float64 `json:"x"`
	X2   float64 `json:"x2"`
	Y    float64 `json:"y"`
	Y2   float64 `json:"y2"`
}

// PDFPage is one page as the translator needs it: either its paragraph blocks,
// or a marker saying the page has no extractable text (a scanned page).
type PDFPage struct {
	Page int `json:"page"`
	// Kind is "text" when Blocks holds paragraphs, "image" when the page
	// carries no text at all (the caller then sends the rendered page to a
	// vision model instead), or "error" when the page's content could not be
	// parsed (Broken). An unreadable page is never sent to the vision model:
	// that would pay for an answer the page's own text already contradicts.
	Kind   string         `json:"kind"`
	Blocks []PDFTextBlock `json:"blocks,omitempty"`
	// Broken says why Kind is "error" — shown to the user under that page.
	Broken string `json:"broken,omitempty"`
}

// PDFPagesText extracts paragraph blocks per page, keeping coordinates.
//
// This is the coordinate-carrying companion of extractPDF: that one flattens
// a whole page to one string for indexing, while a translated reading view
// needs to point back at "this paragraph, on this page".
//
// A page whose content fails to parse (the library panics on broken content
// streams) is reported as Kind "error" with its own Broken reason, NOT as an
// image page: the two look the same to a caller ("no blocks") but mean
// different things, and sending an unreadable page to a vision model spends
// the user's money to get text that was never really missing. A panic outside
// any single page (the cross-reference table itself) still fails the whole
// document — same policy as extractPDF, for the same reason (an uncaught panic
// in a goroutine takes the server down).
func PDFPagesText(path string) (pages []PDFPage, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			pages = nil
			err = &FileError{Reason: ReasonPDFMalformed, Err: fmt.Errorf("PDF parse failed: %v", rec)}
		}
	}()

	f, r, err := pdf.Open(path)
	if err != nil {
		return nil, &FileError{Reason: ReasonPDFEncrypted, Err: err}
	}
	defer func() { _ = f.Close() }()

	n := r.NumPage()
	if n == 0 {
		return nil, &FileError{Reason: ReasonPDFNoText, Err: ErrNoText}
	}
	for i := 1; i <= n; i++ {
		blocks, pageErr := pdfPageBlocks(r, i)
		if pageErr != nil {
			slog.Warn("kb: PDF page content failed to parse", "path", path, "page", i, "err", pageErr)
		}
		pages = append(pages, pageMarker(i, blocks, pageErr))
	}
	return pages, nil
}

// pdfPageBlocks reads one page's characters, groups them into lines, then
// groups lines into paragraphs.
//
// A panic while reading this page is recovered and returned as an error, which
// the caller reports as Kind "error". It is NOT reported as "no text": "no
// text" (nil error, no blocks) is the scanned-page case the caller sends to a
// vision model, and a broken page is not one.
func pdfPageBlocks(r *pdf.Reader, pageNum int) (blocks []PDFTextBlock, err error) {
	return recoverPageBlocks(pageNum, func() ([]PDFTextBlock, error) {
		p := r.Page(pageNum)
		if p.V.IsNull() {
			return nil, nil
		}
		chars := p.Content().Text
		if len(chars) == 0 {
			return nil, nil
		}
		return groupPageBlocks(pageNum, chars), nil
	})
}

// recoverPageBlocks runs one page's parse and turns a panic into an error
// naming the page. Split out so the recover contract is testable without a
// corrupt PDF (the library's own failure modes are not reliably triggerable).
func recoverPageBlocks(pageNum int, parse func() ([]PDFTextBlock, error)) (blocks []PDFTextBlock, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			blocks = nil
			err = fmt.Errorf("PDF page %d parse failed: %v", pageNum, rec)
		}
	}()
	return parse()
}

// groupPageBlocks is the pure part of pdfPageBlocks: characters in, paragraph
// blocks out.
func groupPageBlocks(pageNum int, chars []pdf.Text) []PDFTextBlock {
	var blocks []PDFTextBlock
	lines := groupIntoLines(chars)
	if len(lines) == 0 {
		return nil
	}

	bodySize := dominantSize(lines)
	// 0.82: body text is 10pt, a sub/superscript is 7pt — anything clearly
	// smaller than the page's dominant size is a formula fragment.
	smallEnough := bodySize * 0.82
	for i := range lines {
		lines[i].isBody = lines[i].size >= smallEnough
	}

	gaps := lineGaps(lines)
	leading := mostCommonFloat(gaps)
	if leading <= 0 {
		leading = bodySize * 1.1
	}
	paraGap := leading * 1.25

	lines = foldFragments(lines, leading*0.6)

	paragraphs := groupIntoParas(lines, paraGap, leading, bodySize)
	for _, para := range paragraphs {
		text := para.text
		// A heading like "2 Background" is 11 non-space characters, so a
		// length gate has to sit well below that — the page-artifact filter
		// below is what actually removes noise (page numbers, footnote marks).
		if len(strings.ReplaceAll(text, " ", "")) < 6 {
			continue
		}
		if isPageFurniture(text) {
			continue
		}
		// The box must cover the glyphs, not just the baseline-to-top span:
		// the descenders of g/p/q/y sit ~0.2em BELOW the last baseline.
		// Without it the highlight clips the bottom of the last line. The top
		// stays where it was (never raised above the first line's top, which
		// the real-paper test pins below 800pt).
		blocks = append(blocks, PDFTextBlock{
			// The id keys the translation panel's per-block result: it must be
			// unique in this page and stable for an unchanged file.
			ID:   fmt.Sprintf("p%d-%d", pageNum, len(blocks)),
			Text: text,
			X:    para.x,
			X2:   para.x2,
			Y:    para.yBottom - descent(para.size),
			Y2:   para.yTop,
		})
	}
	return blocks
}

// pageMarker builds the PDFPage for one page from a parse result: blocks →
// text page, parse error → error page (with its reason), no blocks → image
// page (a scanned page the caller recognises).
func pageMarker(pageNum int, blocks []PDFTextBlock, pageErr error) PDFPage {
	if pageErr != nil {
		return PDFPage{Page: pageNum, Kind: "error", Broken: pageErr.Error()}
	}
	if len(blocks) == 0 {
		return PDFPage{Page: pageNum, Kind: "image"}
	}
	return PDFPage{Page: pageNum, Kind: "text", Blocks: blocks}
}

// line is one baseline's worth of text.
type line struct {
	text   string
	x      float64
	x2     float64
	y      float64 // baseline
	size   float64 // largest character size on the line
	isBody bool
}

// groupIntoLines turns the character stream into lines by baseline.
//
// A super/subscript sits a point or two off the baseline (h_t's subscript in
// the test paper is 1.4pt below at 7pt size), so a strict "same baseline"
// rule splits it off into a line of its own and the symbol then vanishes from
// the paragraph text. The tolerance is therefore proportional to the font
// size, and capped well below the line spacing so two real lines can never
// merge.
func groupIntoLines(chars []pdf.Text) []line {
	if len(chars) == 0 {
		return nil
	}
	size := typicalSize(chars)
	tol := size * 0.18
	if tol < 1.2 {
		tol = 1.2
	}

	// Sort by baseline (descending = top to bottom), then x, within rows of
	// height tol.
	//
	// The obvious comparator — "same line when |dy| <= tol, else higher y
	// first" — is NOT a strict weak ordering (y = 0, 0.15, 0.3 with tol = 0.2
	// gives 0 < 0.15 < 0.3 but 0 > 0.3), so sort.SliceStable's result would be
	// unspecified and depend on input order. Two steps give a sound ordering:
	//  1. stable-sort by baseline descending;
	//  2. group into chains — a new chain starts when the next baseline is
	//     more than tol below the chain's lowest baseline so far (a line of
	//     text is a chain of individually-close baselines: a subscript sits
	//     1.4pt off, a hyphenated fragment may sit on a neighbour) — and
	//     stable-sort each chain by x.
	// Chain membership depends only on the set of baselines, never on which
	// comparator pair the sort happens to ask about.
	sorted := make([]pdf.Text, len(chars))
	copy(sorted, chars)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Y > sorted[j].Y })
	start := 0
	for start < len(sorted) {
		end := start + 1
		low := sorted[start].Y
		for end < len(sorted) && low-sorted[end].Y <= tol {
			low = sorted[end].Y
			end++
		}
		if end-start > 1 {
			chain := sorted[start:end]
			sort.SliceStable(chain, func(a, b int) bool { return chain[a].X < chain[b].X })
		}
		start = end
	}

	var out []line
	for _, ch := range sorted {
		if ch.S == "\n" || ch.S == "\r" {
			continue
		}
		last := len(out) - 1
		if last >= 0 && math.Abs(out[last].y-ch.Y) <= tol {
			appendToLine(&out[last], ch)
			continue
		}
		l := line{y: ch.Y, x: ch.X, x2: ch.X + ch.W}
		appendToLine(&l, ch)
		out = append(out, l)
	}
	return dropBlankLines(out)
}

// dropBlankLines removes lines that carry no visible text.
//
// An arXiv paper has an invisible stamp beside the text column (zero width,
// zero font size, one character per glyph). Those glyphs make a "line" of
// their own with no text, and because the whole run sits at one x, that empty
// line then owns the paragraph's x — the next real line looks like a column
// switch and the paragraph is cut in two. Nothing is lost by dropping them:
// paragraph breaks are decided by vertical gaps, so a line with no text can
// only ever hide a gap.
func dropBlankLines(lines []line) []line {
	out := lines[:0]
	for _, l := range lines {
		if strings.TrimSpace(l.text) == "" {
			continue
		}
		out = append(out, l)
	}
	return out
}

// typicalSize is the most common font size in the text stream, used to pick a
// baseline tolerance before the line grouping exists.
func typicalSize(chars []pdf.Text) float64 {
	counts := map[float64]int{}
	for _, ch := range chars {
		if ch.FontSize <= 0 {
			continue
		}
		counts[math.Round(ch.FontSize*2)/2]++
	}
	best, bestCount := 0.0, 0
	for size, n := range counts {
		if n > bestCount || (n == bestCount && size > best) {
			best, bestCount = size, n
		}
	}
	if best == 0 {
		return 10
	}
	return best
}

func appendToLine(l *line, ch pdf.Text) {
	if ch.W > 0 {
		gap := ch.X - l.x2
		// No space character in the stream: a word gap is a horizontal gap
		// wider than a fifth of the font size. Below that it is just kerning.
		if l.text != "" && gap > ch.FontSize*0.2 {
			l.text += " "
		}
		l.text += normalizeChar(ch.S)
		if ch.X+ch.W > l.x2 {
			l.x2 = ch.X + ch.W
		}
		if ch.FontSize > l.size {
			l.size = ch.FontSize
		}
		return
	}
	// Zero-width characters are newlines (already skipped) or formatting.
	if ch.S != " " {
		return
	}
}

// normalizeChar undoes the typographic substitutions a PDF's font encoding
// applies: ligatures (ﬁ ﬂ ﬀ …) are a typesetting artifact, not the author's
// choice, and a translator given "ﬁrmly" has to guess.
func normalizeChar(s string) string {
	switch s {
	case "\ufb00", "\ufb01", "\ufb02", "\ufb03", "\ufb04":
		res := map[string]string{
			"\ufb00": "ff", "\ufb01": "fi", "\ufb02": "fl",
			"\ufb03": "ffi", "\ufb04": "ffl",
		}[s]
		return res
	}
	return s
}

// dominantSize returns the most frequent line size: the page's body text.
func dominantSize(lines []line) float64 {
	counts := map[float64]int{}
	for _, l := range lines {
		if l.size <= 0 {
			continue
		}
		counts[math.Round(l.size*2)/2]++
	}
	best, bestCount := 0.0, 0
	for size, n := range counts {
		if n > bestCount || (n == bestCount && size > best) {
			best, bestCount = size, n
		}
	}
	if best == 0 {
		return 10
	}
	return best
}

// lineGaps returns the distances between consecutive BODY lines.
//
// Only body lines count: a formula page has super/subscript fragments sitting
// 2-3pt apart, and including those would collapse the paragraph threshold to
// a few points so every line became its own paragraph.
func lineGaps(lines []line) []float64 {
	var gaps []float64
	for i := 0; i+1 < len(lines); i++ {
		if !lines[i].isBody || !lines[i+1].isBody {
			continue
		}
		g := lines[i].y - lines[i+1].y
		if g > 1 {
			gaps = append(gaps, math.Round(g*2)/2)
		}
	}
	return gaps
}

// mostCommonFloat returns the most frequent value (ties → the smaller one).
func mostCommonFloat(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	counts := map[float64]int{}
	for _, v := range values {
		counts[v]++
	}
	best, bestCount := 0.0, 0
	for v, n := range counts {
		if n > bestCount || (n == bestCount && v < best) {
			best, bestCount = v, n
		}
	}
	return best
}

// paragraph is a run of lines that belong together.
type paragraph struct {
	text    string
	x       float64
	x2      float64
	yTop    float64 // top of the first line
	yBottom float64 // baseline of the last line
	size    float64
}

// groupIntoParas splits lines into paragraphs by line spacing and column.
//
// Fragments are handled first (see foldFragments): a super/subscript, a formula
// piece or a footnote marker joins the line it touches, so it never opens a
// paragraph, never becomes a block of its own, and never owns a paragraph's x.
// That last part is what used to cut prose in two — the column rule measured
// the next real line against the fragment's x and read it as a column switch.
func groupIntoParas(lines []line, paraGap, leading, bodySize float64) []paragraph {
	var out []paragraph
	for _, l := range lines {
		last := len(out) - 1
		if last < 0 {
			out = append(out, newParagraph(l))
			continue
		}
		cur := &out[last]
		gap := cur.yBottom - l.y
		// The paragraph threshold scales with the text: a 12pt notice line
		// (the arXiv permission notice) spaces its lines 14pt apart, and at a
		// fixed threshold that reads as a paragraph break on every line.
		threshold := paraGap
		if refSize := math.Min(cur.size, l.size); refSize > 0 && bodySize > 0 {
			threshold = paraGap * (refSize / bodySize)
		}
		// A line whose columns jump (x moved by more than four leadings and
		// sharing no horizontal space with the paragraph) is a different
		// column of the same page → new paragraph. The overlap test is what
		// keeps a centered line ("scholarly works.") with its paragraph: its x
		// sits well right of the text, but it runs across the column.
		columnJump := math.Abs(l.x-cur.x) > leading*4 &&
			(l.x > cur.x2 || l.x2 < cur.x)
		if gap > threshold || columnJump {
			out = append(out, newParagraph(l))
			continue
		}
		// Same paragraph: extend it.
		cur.text = joinLines(cur.text, l.text)
		if l.x < cur.x {
			cur.x = l.x
		}
		if l.x2 > cur.x2 {
			cur.x2 = l.x2
		}
		cur.yBottom = l.y
		if l.size > cur.size {
			cur.size = l.size
		}
	}
	return out
}

// foldFragments folds every fragment line into the line it touches.
//
// A fragment is a line that is much narrower than the text column or set in a
// smaller size, and it sits closer to its neighbor than the leading: the
// square-root sign and the exponent of a formula, a footnote marker, the
// superscript of d_k. The PDF emits those as separate "lines", sometimes above
// the line they belong to and sometimes below. Left alone they do real damage:
// they become blocks of their own, and their x (a few points from the left
// margin) makes the next real line look like a column switch, so the paragraph
// they sat in arrives at the translator in pieces.
//
// A fragment only folds into a neighbor it overlaps horizontally — otherwise a
// two-column page would have the left column's fragment swallowed by the right
// column's line.
func foldFragments(lines []line, fragmentGap float64) []line {
	maxWidth := widestLine(lines)
	for {
		merged := false
		for i, l := range lines {
			if !isFragmentLine(l, maxWidth) {
				continue
			}
			j := fragmentHost(lines, i, maxWidth, fragmentGap)
			if j < 0 {
				continue
			}
			lines[j] = absorbFragment(lines[j], l, j < i)
			lines = append(lines[:i], lines[i+1:]...)
			merged = true
			break
		}
		if !merged {
			return lines
		}
	}
}

// isFragmentLine reports whether a line looks like a piece of another line:
// much narrower than the text column, or set in a smaller size. Both signals
// are needed — a superscript is small but a square-root sign in a formula is
// body size, and a superscript inside a table is narrow but not small.
func isFragmentLine(l line, maxWidth float64) bool {
	if maxWidth <= 0 {
		return false
	}
	return l.x2-l.x < maxWidth*0.35 || !l.isBody
}

// fragmentHost finds the line a fragment belongs to: the nearest neighbor
// within fragmentGap that is a normal line. Returns -1 when there is none, in
// which case the line stands on its own.
//
// No horizontal test: an exponent printed at the end of a formula can sit just
// past the line's right edge, and a superscript before its line can sit just
// left of it — demanding overlap loses those, and a small line right next to a
// big one is a fragment wherever it is.
func fragmentHost(lines []line, i int, maxWidth, fragmentGap float64) int {
	best, bestGap := -1, fragmentGap
	for _, j := range []int{i - 1, i + 1} {
		if j < 0 || j >= len(lines) {
			continue
		}
		if isFragmentLine(lines[j], maxWidth) {
			continue
		}
		gap := math.Abs(lines[j].y - lines[i].y)
		if gap >= bestGap {
			continue
		}
		best, bestGap = j, gap
	}
	return best
}

// absorbFragment adds a fragment's text to its host line, above or below as
// the fragment was printed. The host keeps its own geometry: the fragment must
// not move the line's box or its baseline.
func absorbFragment(host, fragment line, fragmentAbove bool) line {
	if fragmentAbove {
		host.text = joinLines(fragment.text, host.text)
		return host
	}
	host.text = joinLines(host.text, fragment.text)
	return host
}

// newParagraph starts a paragraph from one line.
func newParagraph(l line) paragraph {
	return paragraph{
		text: l.text, x: l.x, x2: l.x2,
		yTop: l.y + l.size, yBottom: l.y, size: l.size,
	}
}

// The box of a block has to cover the glyphs, and a line's baseline is not
// the bottom of its text: descenders (p, g, y, the tail of a comma) hang below
// it. Measured on the test paper at 288dpi, 10pt body text hangs 2.1pt below
// the baseline, 12pt text 2.3pt, and a 17pt heading 2.4pt. The ratio below is
// that measurement rounded up, so the highlight box clears every glyph.
//
// It is a ratio and not a flat offset for exactly that heading: a fixed 1pt
// pad would still clip its 2.4pt tail.
//
// Only the bottom needs padding: the top of the box is already
// baseline + font size (see newParagraph), which sits above the tallest
// ascender by construction.
const descentRatio = 0.24

// descent is how far a line of the given size hangs below its baseline.
func descent(size float64) float64 { return size * descentRatio }

// widestLine is the width of the widest line on the page: the text column,
// which is what "narrow" is measured against.
func widestLine(lines []line) float64 {
	best := 0.0
	for _, l := range lines {
		if w := l.x2 - l.x; w > best {
			best = w
		}
	}
	return best
}

// joinLines appends one line's text to a paragraph, undoing a hyphenated
// line break ("transduc-" + "tion" → "transduction").
func joinLines(prev, next string) string {
	if prev == "" {
		return next
	}
	if next == "" {
		return prev
	}
	if strings.HasSuffix(prev, "-") {
		// Drop the hyphen: in a PDF the hyphen at the end of a line is a
		// line-break artifact, not part of the word.
		return strings.TrimSuffix(prev, "-") + next
	}
	return prev + " " + next
}

// isPageFurniture reports whether a block is a page artifact rather than prose:
// an email address row, an arXiv stamp, a footnote marker.
func isPageFurniture(text string) bool {
	t := strings.TrimSpace(text)
	if strings.Contains(t, "@") && len(t) < 120 {
		return true
	}
	if strings.HasPrefix(t, "arXiv:") {
		return true
	}
	letters := 0
	for _, r := range t {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	return letters < 4
}
