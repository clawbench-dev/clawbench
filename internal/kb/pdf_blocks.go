package kb

import (
	"fmt"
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
// twice.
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
	// vision model instead).
	Kind   string         `json:"kind"`
	Blocks []PDFTextBlock `json:"blocks,omitempty"`
}

// PDFPagesText extracts paragraph blocks per page, keeping coordinates.
//
// This is the coordinate-carrying companion of extractPDF: that one flattens
// a whole page to one string for indexing, while a translated reading view
// needs to point back at "this paragraph, on this page".
//
// Malformed pages are skipped rather than failing the document, and the
// library's panics on broken cross-reference tables are recovered — same
// policy as extractPDF, for the same reason (an uncaught panic in a goroutine
// takes the server down).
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
		if pageErr != nil || len(blocks) == 0 {
			pages = append(pages, PDFPage{Page: i, Kind: "image"})
			continue
		}
		pages = append(pages, PDFPage{Page: i, Kind: "text", Blocks: blocks})
	}
	return pages, nil
}

// pdfPageBlocks reads one page's characters, groups them into lines, then
// groups lines into paragraphs.
func pdfPageBlocks(r *pdf.Reader, pageNum int) (blocks []PDFTextBlock, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			blocks = nil
			err = fmt.Errorf("PDF page %d parse failed", pageNum)
		}
	}()
	p := r.Page(pageNum)
	if p.V.IsNull() {
		return nil, nil
	}
	chars := p.Content().Text
	if len(chars) == 0 {
		return nil, nil
	}

	lines := groupIntoLines(chars)
	if len(lines) == 0 {
		return nil, nil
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

	paragraphs := groupIntoParas(lines, paraGap, leading)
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
		blocks = append(blocks, PDFTextBlock{
			// The id keys the translation panel's per-block result: it must be
			// unique in this page and stable for an unchanged file.
			ID:   fmt.Sprintf("p%d-%d", pageNum, len(blocks)),
			Text: text,
			X:    para.x,
			X2:   para.x2,
			Y:    para.yBottom,
			Y2:   para.yTop,
		})
	}
	return blocks, nil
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

	// Sort by baseline (descending = top to bottom), then x.
	sorted := make([]pdf.Text, len(chars))
	copy(sorted, chars)
	sort.SliceStable(sorted, func(i, j int) bool {
		if math.Abs(sorted[i].Y-sorted[j].Y) > tol {
			return sorted[i].Y > sorted[j].Y
		}
		return sorted[i].X < sorted[j].X
	})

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
func groupIntoParas(lines []line, paraGap, leading float64) []paragraph {
	var out []paragraph
	for _, l := range lines {
		last := len(out) - 1
		if last < 0 {
			out = append(out, paragraph{
				text: l.text, x: l.x, x2: l.x2,
				yTop: l.y + l.size, yBottom: l.y, size: l.size,
			})
			continue
		}
		cur := &out[last]
		gap := cur.yBottom - l.y
		// A line whose columns jump (x moved by more than four leadings) is a
		// different column of the same page → new paragraph.
		columnJump := math.Abs(l.x-cur.x) > leading*4
		if gap > paraGap || columnJump {
			out = append(out, paragraph{
				text: l.text, x: l.x, x2: l.x2,
				yTop: l.y + l.size, yBottom: l.y, size: l.size,
			})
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
