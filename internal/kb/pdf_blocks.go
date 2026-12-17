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
		return nil, &FileError{Reason: pdfOpenReason(err), Err: err}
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
// page (a scanned page the caller recognizes).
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
	// col is the column the line belongs to on a two-column page: -1 left,
	// +1 right, 0 for a full-width line or for every line of a one-column
	// page. It exists so the later passes can tell "the next line of my
	// paragraph" from "the same height in the other column".
	col int
}

// columnLayout says whether a page is set in two columns and, if so, where the
// gutter between them runs.
//
// The line grouper used to have no such idea: every glyph sharing a baseline
// went into ONE line, so a two-column page had the left and right columns glued
// together ("... that query image is successfully authenticated. For"). Every
// later pass inherited the damage: the modal line gap came out as half a
// leading (the left column's line and the right column's line are that far
// apart), so the paragraph threshold collapsed and every line became its own
// paragraph; and the fragment folder, measuring against the page's widest line
// (which on a two-column page is the FULL page width), took ordinary body lines
// for formula fragments and merged them across the gutter.
type columnLayout struct {
	twoColumn bool
	// gutterLo and gutterHi bound the blank band the two columns leave free.
	// A run of glyphs only splits across it when the white space it leaves
	// really does reach into that band — a reference list's "[15]" printed at
	// the band's left edge is still the right column's text, and a figure
	// caption's "(a) (b)" gap is nowhere near it.
	gutterLo float64
	gutterHi float64
	// bodySize is the page's dominant font size. Every gutter threshold is a
	// multiple of it, so the split pass needs it too.
	bodySize float64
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
	chains := groupIntoChains(chars)
	lay := detectColumnLayout(chains, typicalSize(chars))

	var out []line
	for _, chain := range chains {
		for _, part := range splitChainAtGutter(chain, lay) {
			if l, ok := buildLine(part); ok {
				out = append(out, l)
			}
		}
	}
	return dropBlankLines(reorderByColumn(out, lay))
}

// groupIntoChains splits the character stream into baseline chains: one chain
// is one baseline's worth of glyphs, sorted left to right.
//
// The obvious comparator — "same line when |dy| <= tol, else higher y first" —
// is NOT a strict weak ordering (y = 0, 0.15, 0.3 with tol = 0.2 gives
// 0 < 0.15 < 0.3 but 0 > 0.3), so sort.SliceStable's result would be
// unspecified and depend on input order. Two steps give a sound ordering:
//  1. stable-sort by baseline descending;
//  2. group into chains — a new chain starts when the next baseline is more
//     than tol below the chain's lowest baseline so far (a line of text is a
//     chain of individually-close baselines: a subscript sits 1.4pt off, a
//     hyphenated fragment may sit on a neighbor) — and stable-sort each chain
//     by x.
//
// Chain membership depends only on the set of baselines, never on which
// comparator pair the sort happens to ask about.
//
// A chain still holds BOTH columns of a two-column page: two lines at the same
// height are one chain whatever column they are in. splitChainAtGutter is what
// cuts those apart.
func groupIntoChains(chars []pdf.Text) [][]pdf.Text {
	size := typicalSize(chars)
	tol := size * 0.18
	if tol < 1.2 {
		tol = 1.2
	}

	sorted := make([]pdf.Text, len(chars))
	copy(sorted, chars)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Y > sorted[j].Y })

	var chains [][]pdf.Text
	for start := 0; start < len(sorted); {
		end := start + 1
		low := sorted[start].Y
		for end < len(sorted) && low-sorted[end].Y <= tol {
			low = sorted[end].Y
			end++
		}
		chain := sorted[start:end]
		if len(chain) > 1 {
			sort.SliceStable(chain, func(a, b int) bool { return chain[a].X < chain[b].X })
		}
		chains = append(chains, chain)
		start = end
	}
	return chains
}

// detectColumnLayout decides whether the page is set in two columns and, if
// so, where the gutter runs.
//
// Everything it measures is relative to bodySize, the page's dominant font
// size. Nothing is a fixed number of points: a page set in 20pt type has a
// gutter twice as wide as one set in 10pt, and the same page can be either —
// a threshold in points would call one of them a single column.
//
// Two questions are asked, in order:
//
//  1. Do the lines fall into two clusters with a gap between them? This is the
//     ordinary two-column page: left lines stop short of the gutter, right
//     lines start after it.
//  2. If not, is there a vertical band through the middle of the page that far
//     fewer lines touch than their neighbors? This is the page whose two
//     columns line up row for row, so no line stops at the gutter — every
//     "line" already holds both columns.
//
// Both paths measure the gutter the same way (the x-projection of the glyphs),
// because a line's box is the wrong ruler: one line that reaches into the
// gutter shrinks the measured gap to almost nothing (MagFace_CVPR2021 p4 has a
// 17pt gutter that the line boxes report as 3.5pt).
//
//nolint:gocognit,gocyclo // the two detection paths read as one sequence; splitting them hides which thresholds pair up
func detectColumnLayout(chains [][]pdf.Text, bodySize float64) columnLayout {
	if bodySize <= 0 {
		bodySize = 10
	}
	type box struct{ x, x2 float64 }
	boxes := make([]box, 0, len(chains))
	for _, chain := range chains {
		x, x2, ok := chainBox(chain)
		if ok {
			boxes = append(boxes, box{x, x2})
		}
	}
	// A guard, not a threshold: a page with one or two lines carries no
	// evidence either way. It used to be 10 — but a chain is a baseline, and on
	// a page whose columns line up row for row the two columns SHARE one chain
	// per row, so 10 chains means 10 rows. A short section or a page of 28pt
	// type with 8 rows was therefore never detected as two-column at all (its
	// columns stayed glued). The real "is there enough text" test lives in
	// gutterFromProjection, which counts glyphs on each side.
	if len(boxes) < 3 {
		return columnLayout{}
	}

	minX, maxX := boxes[0].x, boxes[0].x2
	for _, b := range boxes {
		if b.x < minX {
			minX = b.x
		}
		if b.x2 > maxX {
			maxX = b.x2
		}
	}
	span := maxX - minX
	if span <= 0 {
		return columnLayout{}
	}
	mid := (minX + maxX) / 2
	tol := span * 0.03

	// Path 1: two clusters of lines with a gap between them.
	leftN, rightN := 0, 0
	leftMax, rightMin := math.Inf(-1), math.Inf(1)
	for _, b := range boxes {
		w := b.x2 - b.x
		// A full-width line tells us nothing about columns.
		if w > span*0.62 {
			continue
		}
		// Neither does a scrap: a formula's exponent or a footnote marker is a
		// "line" four points wide, and a single-column page full of equations
		// has plenty of those on both sides of the middle. Counting them made
		// the detector call such a page two-column and then cut its real lines
		// at a gutter that was never there. A column's lines are a real
		// fraction of the text width.
		if w < span*0.2 {
			continue
		}
		// The two cases overlap inside ±tol (a box narrower than 2*tol passes
		// both); the first match wins, so a narrow box just left of center
		// counts as a left-column line. That is harmless: it only affects boxes
		// in the ±3% band around the middle, which are neither column's edge.
		switch {
		case b.x2 <= mid+tol:
			leftN++
			if b.x2 > leftMax {
				leftMax = b.x2
			}
		case b.x >= mid-tol:
			rightN++
			if b.x < rightMin {
				rightMin = b.x
			}
		}
	}
	// Five lines a side: a heading and a footnote do not make a column.
	if leftN >= 5 && rightN >= 5 && rightMin > leftMax {
		// The clusters prove the page has two columns; the projection measures
		// where the gutter really is, since a single wide line (a table row, a
		// long URL, a reference entry) can sit inside the gap the clusters
		// leave and shrink it to a couple of points.
		//
		// The projection band is used as measured, not clamped to the cluster
		// gap: MagFace_CVPR2021 p5 has its clusters leave 313.5..317.0 (a
		// reference line crosses the gutter) while the projection measures
		// 317.2..335.2, which is the real gutter — intersecting the two gives
		// an empty band and loses the page.
		//
		// The one guard the band needs is that it stays near the middle: a band
		// that starts inside the left column's text (ResilientClassIncremental
		// p7 measured 272.4 when the clusters left the gap at 301.0) would tag
		// the left column's own lines as full-width.
		lo, hi := gutterFromProjection(chains, minX, span, bodySize)
		if lo != 0 || hi != 0 {
			if !bandNearMiddle(lo, hi, mid, span) {
				return columnLayout{}
			}
		}
		if lo == 0 && hi == 0 {
			// No sparse band at all: fall back to the gap the clusters leave.
			// It is still measured against the type size — the clusters are
			// only evidence that the page has columns, not a license to accept
			// a gap that is really a word space (ConsensusDriven p26 and
			// DenStream p3 leave a 0.44em and a 0.49em "gap" between the
			// clusters, which is not a gutter).
			//
			// And it gets the same upper bound as the projection path: without
			// it a table page can hand back a 10.7em "gutter" and shred its own
			// text (VideoClusterNet_ECCV2024 p14).
			if rightMin-leftMax < gutterEm*bodySize || rightMin-leftMax > span*0.10 {
				return columnLayout{}
			}
			lo, hi = leftMax, rightMin
			if !bandNearMiddle(lo, hi, mid, span) {
				return columnLayout{}
			}
		}
		return columnLayout{
			twoColumn: true,
			gutterLo:  lo,
			gutterHi:  hi,
			bodySize:  bodySize,
		}
	}

	// Path 2: the columns line up row for row, so look for the gutter itself.
	if lo, hi := gutterFromProjection(chains, minX, span, bodySize); lo != 0 || hi != 0 {
		if !bandNearMiddle(lo, hi, mid, span) {
			return columnLayout{}
		}
		return columnLayout{
			twoColumn: true,
			gutterLo:  lo,
			gutterHi:  hi,
			bodySize:  bodySize,
		}
	}
	return columnLayout{}
}

// bandNearMiddle is the guard the band needs: the gutter of a two-column page
// runs down the middle of the text block. A band measured far from it is not a
// gutter — it is the blank space between the columns of a TABLE (measured at
// 14% of the text width off center on a one-column page whose table cells
// wrap), or the gap between an indented paragraph's first line and its
// continuation (OGMC_2021 p13).
//
// The tolerance is a tenth of the text width: real gutters sit within a couple
// of percent of the center, and a page with unequal columns still leaves the
// band well inside that window.
func bandNearMiddle(lo, hi, mid, span float64) bool {
	center := (lo + hi) / 2
	off := center - mid
	if off < 0 {
		off = -off
	}
	return off <= span*0.10
}

// gutterEm is the narrowest gap that counts as a gutter, in ems of the body
// type. It is the one threshold both places that look for a gutter share:
// gutterFromProjection measures the band with it, and splitChainAtGutter cuts
// a line on it. When the two disagreed (0.9em there, 1.5em here) every page
// with a 1.0-1.5em gutter was detected as two-column and then never split:
// ConfidenceEdges_ICCV2023 p1 has a 1.00em gutter and 44 of its 63 lines still
// came out with both columns glued together.
//
// The number itself: a word space measures 0.33em at the median and 0.61em at
// the 95th percentile across the papers this was tuned on, so 0.9em — three
// word spaces — is clearly a layout gap and not a space between words. The
// narrowest real gutters in the corpus are 0.95em (DenStream_SDM2006) and
// 0.99em (ResilientClassIncremental).
const gutterEm = 0.9

// gutterBandShare is how much of the measured band a white gap has to cover
// before it counts as a column break. The projection reports a band slightly
// wider than the real white space (the sparse run it finds includes the columns'
// own edges), so a real break covers about 0.9 of it; a stretched word space in
// a full-width heading covers about half. 0.75 sits between the two.
const gutterBandShare = 0.75

// gutterFromProjection measures the gutter between two text columns from the
// x-projection of the page: the widest run of x-buckets in the middle of the
// text block that far fewer lines touch than their neighbors.
//
// A "sparse" band, not an empty one: a figure caption or a table spanning the
// page crosses the gutter, so demanding a completely empty column would miss
// real two-column pages (CAGCN_ICASSP2023 has 11 lines crossing a gutter the
// rest of the page avoids). It is also measured from the glyphs, not from the
// lines' boxes — one line reaching into the gutter collapses a box-based
// measurement.
//
// Every bound is in ems of bodySize. A fixed number of points cannot work: the
// same layout set in 20pt type has a gutter twice as wide as in 10pt, and the
// threshold that passes one rejects the other.
//
// Returns (0, 0) when the page has no gutter.
//
//nolint:gocognit,gocyclo // projection + its four reject rules are one measurement; each rule's reason is a comment right above it
func gutterFromProjection(chains [][]pdf.Text, minX, span, bodySize float64) (lo, hi float64) {
	if bodySize <= 0 {
		bodySize = 10
	}
	// A tiny body size (a page of 0.05pt decoration glyphs) would make the
	// bucket fine enough to blow the n guard below and silently return "no
	// gutter" for every page. Clamp it: nothing is set in type smaller than 4pt.
	if bodySize < 4 {
		bodySize = 4
	}
	// One bucket per em/8: fine enough to see a narrow gutter, coarse enough
	// that a wide glyph does not smear the projection.
	bucket := bodySize / 8
	if bucket <= 0 {
		return 0, 0
	}
	n := int(span/bucket) + 1
	if n <= 0 || n > 40000 {
		return 0, 0
	}
	// counts[i] is how many chains have a glyph covering x-bucket i.
	counts := make([]int, n)
	seen := make([]bool, n)
	for _, chain := range chains {
		for i := range seen {
			seen[i] = false
		}
		touched := false
		for _, ch := range chain {
			w := glyphWidth(ch)
			if w <= 0 || ch.S == "\n" || ch.S == "\r" {
				continue
			}
			from := int((ch.X - minX) / bucket)
			to := int((ch.X + w - minX) / bucket)
			for i := from; i <= to && i < n; i++ {
				if i >= 0 && !seen[i] {
					seen[i] = true
					touched = true
				}
			}
		}
		if !touched {
			continue
		}
		for i := range seen {
			if seen[i] {
				counts[i]++
			}
		}
	}

	// Walk the middle half (a margin is sparse too, and it is not a gutter) and
	// take the widest run of sparse buckets.
	midFrom, midTo := n/4, n*3/4
	bestLo, bestHi, bestW := 0, 0, 0
	start := -1
	for i := midFrom; i < midTo; i++ {
		sparse := counts[i] <= denseNeighbour(counts, i, bodySize, bucket)
		if sparse {
			if start < 0 {
				start = i
			}
			if w := i - start + 1; w > bestW {
				bestW, bestLo, bestHi = w, start, i+1
			}
			continue
		}
		start = -1
	}
	if bestW <= 0 {
		return 0, 0
	}
	lo, hi = minX+float64(bestLo)*bucket, minX+float64(bestHi)*bucket
	width := hi - lo
	// Lower bound in ems of the body type — see gutterEm for the measurement.
	if width < gutterEm*bodySize {
		return 0, 0
	}
	// Upper bound: a gutter is a narrow band, a tenth of the text width at
	// most. Anything wider is a page layout gap (a column of figures, a
	// margin), not the space between two text columns. Expressed against the
	// text width, not the type size: it is the page's shape that decides this.
	if width > span*0.10 {
		return 0, 0
	}
	// Both sides must carry a comparable share of the page's text. A "gutter"
	// with 10% of the glyphs on one side and 90% on the other is not a gutter:
	// it is a paragraph's first-line indent (OGMC_2021 p13 is a one-column page
	// of author biographies, each paragraph starting at x=136 with its
	// continuation lines at x=54 — the projection saw the 2em band between the
	// two x positions and called the page two-column).
	//
	// The threshold is generous (a fifth) because a real page is uneven: one
	// column can hold a figure or a table while the other is all text.
	//
	// Counted over glyphs, not chains: when the two columns line up row for
	// row every chain spans the band, so a chain-based count sees nothing on
	// either side.
	left, right := 0, 0
	for _, chain := range chains {
		for _, ch := range chain {
			w := glyphWidth(ch)
			if w <= 0 || ch.S == "\n" || ch.S == "\r" {
				continue
			}
			if ch.X+w <= lo {
				left++
			}
			if ch.X >= hi {
				right++
			}
		}
	}
	// A handful of glyphs on each side — "handful" in ems, not in count: a
	// column of 20pt type holds a quarter as many glyphs as one of 10pt, so a
	// flat 20 would ask a large-type page for text it cannot have. The figure
	// is glyphs-per-em of type, so it falls as the type grows.
	//
	// (The old `int(20*(10/bodySize))` had the direction right but read like
	// "20pt pages need 10": it is really "10pt pages need 20".)
	need := int(200 / bodySize)
	if need < 5 {
		need = 5
	}
	if left < need || right < need {
		return 0, 0
	}
	// Neither side may be a sliver: a fifth of the total is the floor.
	total := left + right
	if left*5 < total || right*5 < total {
		return 0, 0
	}
	return lo, hi
}

// denseNeighbour is the traffic a bucket is compared against: the peaks on
// either side of it, within one gutter's reach. A bucket carrying less than a
// third of that is a gutter.
//
// The reach is measured in ems, not in buckets. Counting a fifth of the page's
// buckets looks a whole column-width away: on a narrow page it lands in the
// middle of the OTHER column, where the text is densest, and the peak there
// then rejects every bucket of the gutter. Two ems is just far enough to clear
// the gutter (which is ~1-2em) and reach the column's edge.
//
// The two windows are symmetric — [i-reach, i) and (i, i+reach] — because a
// bucket's verdict must not depend on which side of it happens to be dense: a
// table row on one side and a wide figure on the other would otherwise drag
// the whole band over the peak.
func denseNeighbour(counts []int, i int, bodySize, bucket float64) int {
	reach := int(2 * bodySize / bucket)
	if reach < 3 {
		reach = 3
	}
	peak := 0
	for _, w := range [][2]int{{i - reach, i}, {i + 1, i + 1 + reach}} {
		lo, hi := w[0], w[1]
		if lo < 0 {
			lo = 0
		}
		if hi > len(counts) {
			hi = len(counts)
		}
		for k := lo; k < hi; k++ {
			if counts[k] > peak {
				peak = counts[k]
			}
		}
	}
	return peak / 3
}

// chainBox is the horizontal extent of one baseline chain, measured over the
// glyphs that are actually visible.
func chainBox(chain []pdf.Text) (x, x2 float64, ok bool) {
	x, x2 = math.Inf(1), math.Inf(-1)
	for _, ch := range chain {
		w := glyphWidth(ch)
		if w <= 0 || ch.S == "\n" || ch.S == "\r" {
			continue
		}
		if ch.X < x {
			x = ch.X
		}
		if ch.X+w > x2 {
			x2 = ch.X + w
		}
		ok = true
	}
	return x, x2, ok
}

// splitChainAtGutter cuts one baseline chain where a horizontal gap swallows
// the gutter: two columns' lines that happen to share a baseline are not one
// line. A chain whose glyphs run unbroken across the gutter (a title, a wide
// figure caption) is left alone — the absence of a gap is exactly what makes it
// full-width.
//
// Two conditions, both needed:
//
//   - the white space is at least gutterEm wide, the same threshold that let
//     gutterFromProjection call this band a gutter at all. (It used to be
//     1.5em here against 0.9em there, so a page with a 1.0-1.5em gutter was
//     detected as two-column and then never split: ConfidenceEdges_ICCV2023 p1
//     has a 1.00em gutter and 44 of its 63 lines stayed glued.)
//   - the gap overlaps the band AND is nearly as wide as it. The overlap part
//     (rather than "both ends inside it") is needed because the band is the
//     widest SPARSE run, which is narrower than the real white space: the right
//     column's first glyph starts well past gutterHi, and requiring both ends
//     inside the band failed on almost every line
//     (RightColumnStartsPastTheBand). The width part is what separates a column
//     break from a stretched word space inside a full-width title: a title's
//     space is a word space however wide it is set, so it covers only a
//     fraction of the band, while a column break leaves the band's whole width
//     blank (the measured gap was 21pt against a 23.75pt band).
//
// What identifies a real gutter rather than a word space is the width — far
// wider than any word space — and where it sits: a reference list prints
// "[15]" at the band's left edge, so the blank stretch ends inside the band
// rather than at its far side. A full-width title or caption has nothing but
// word spaces in it.
//
// The width is judged against the size of the text BEFORE the gap: word
// spacing scales with the font it is set in, and the glyph after the gap may be
// a heading two points larger, which would raise the bar past the gutter itself
// and leave a cross-column heading glued to the sentence before it.
//
//nolint:gocyclo // the gap test is a single boolean with four conjuncts, each explained in the doc comment above
func splitChainAtGutter(chain []pdf.Text, lay columnLayout) [][]pdf.Text {
	if !lay.twoColumn {
		return [][]pdf.Text{chain}
	}
	bodySize := lay.bodySize
	if bodySize <= 0 {
		bodySize = 10
	}
	var parts [][]pdf.Text
	start := 0
	end := math.Inf(-1)
	// size is the size of the text that produced `end` — the text before the
	// gap, which is what the gap is measured against. It is only advanced when
	// a glyph actually moves the line's right edge, so a run of zero-width
	// glyphs cannot reset it to 0. Starts at the body size so a glyph with no
	// reported FontSize cannot make the threshold zero.
	size := bodySize
	for i, ch := range chain {
		w := glyphWidth(ch)
		if w <= 0 || ch.S == "\n" || ch.S == "\r" {
			continue
		}
		x := ch.X
		if x < end {
			x = end
		}
		band := lay.gutterHi - lay.gutterLo
		if i > start && end > math.Inf(-1) && x-end > gutterEm*size &&
			x-end >= band*gutterBandShare && end < lay.gutterHi && x > lay.gutterLo {
			parts = append(parts, chain[start:i])
			start = i
		}
		if x+w > end {
			end = x + w
			if ch.FontSize > 0 {
				size = ch.FontSize
			}
		}
	}
	return append(parts, chain[start:])
}

// buildLine lays one run of glyphs out as a single line. It reports false when
// the run carries no visible glyph at all (an arXiv stamp, a formatting glyph).
func buildLine(part []pdf.Text) (line, bool) {
	var l line
	started := false
	for _, ch := range part {
		if ch.S == "\n" || ch.S == "\r" {
			continue
		}
		if !started {
			w := glyphWidth(ch)
			if w <= 0 {
				continue
			}
			l = line{
				y: ch.Y, x: ch.X, x2: ch.X + w, size: ch.FontSize,
				text: normalizeChar(ch.S),
			}
			started = true
			continue
		}
		appendToLine(&l, ch)
	}
	return l, started
}

// reorderByColumn puts a two-column page's lines into reading order: the left
// column from top to bottom, then the right one. Without it the lines alternate
// left, right, left, right by height, so the gap between "the next line" and
// this one is half a leading and the paragraph rule fires on every line.
//
// A line's column is decided by how much of it lies on each side of the band.
// A line that ends before the band is the left column's; one that starts after
// it is the right column's; only a line with a real share on BOTH sides spans
// the page.
//
// The first attempt used the band's center: every line starting inside the band
// (a reference list's "[15]", a two-column table row) fell into the
// "full-width" bucket, which also cut the reading order in two
// (BetterSubgraphs_2023 p9 came out with its left column in 13-line fragments
// and its right column interleaved). Comparing the two sides instead of testing
// both edges keeps those lines with the column they belong to.
//
// A full-width line (title, wide caption) separates the runs: it keeps its own
// place, and the columns above and below it are read independently.
func reorderByColumn(lines []line, lay columnLayout) []line {
	if !lay.twoColumn {
		return lines
	}
	minX, maxX := math.Inf(1), math.Inf(-1)
	for _, l := range lines {
		if l.x < minX {
			minX = l.x
		}
		if l.x2 > maxX {
			maxX = l.x2
		}
	}
	// "A real share on both sides": a tenth of the text width. A full-width
	// title covers far more than that on each side; a column line that
	// overshoots the band by a few points covers almost nothing.
	share := (maxX - minX) * 0.1
	for i := range lines {
		left := lay.gutterLo - lines[i].x   // how far it reaches left of the band
		right := lines[i].x2 - lay.gutterHi // how far it reaches right of it
		switch {
		case left >= share && right >= share:
			lines[i].col = 0
		case right > left:
			lines[i].col = 1
		case left > right:
			lines[i].col = -1
		default:
			lines[i].col = 0
		}
	}

	out := make([]line, 0, len(lines))
	var left, right []line
	flush := func() {
		out = append(out, left...)
		out = append(out, right...)
		left, right = nil, nil
	}
	for _, l := range lines {
		switch l.col {
		case -1:
			left = append(left, l)
		case 1:
			right = append(right, l)
		default:
			flush()
			out = append(out, l)
		}
	}
	flush()
	return out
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
	// A space glyph in the stream is a word break, whatever its width. It has
	// to be handled before the width test: a file whose glyphs all report W=0
	// (LTC_CVPR2020) carries real spaces, and dropping them glued whole
	// paragraphs into one token — the words were all there, with no break
	// between them, which the translator cannot read.
	if ch.S == " " || ch.S == "\t" {
		if l.text != "" && !strings.HasSuffix(l.text, " ") {
			l.text += " "
		}
		return
	}
	w := glyphWidth(ch)
	if w <= 0 {
		return
	}
	gap := ch.X - l.x2
	// No space character in the stream: a word gap is a horizontal gap
	// wider than a fifth of the font size. Below that it is just kerning.
	if l.text != "" && gap > ch.FontSize*0.2 && !strings.HasSuffix(l.text, " ") {
		l.text += " "
	}
	l.text += normalizeChar(ch.S)
	if ch.X+w > l.x2 {
		l.x2 = ch.X + w
	}
	if ch.FontSize > l.size {
		l.size = ch.FontSize
	}
}

// glyphWidth is how much room a glyph takes on its line.
//
// A PDF can position text through a matrix the reader cannot reduce to a plain
// advance: LTC_CVPR2020 reports W = 0 for every one of its 26145 glyphs. The
// old rule — "a glyph with no width is formatting, drop it" — threw that whole
// 23-page document away: no line ever formed, every page came back as "no
// text", and the reading rail offered to send all 23 pages to a vision model
// while the words were sitting in the file. Half an em keeps the glyph and its
// text; the positions in such a file are meaningless anyway, so the block's box
// is an estimate either way.
//
// Whitespace stays zero-width: a space with no advance says nothing about the
// line's extent, and inventing one would move every box's right edge. A space
// is still a word break — appendToLine takes it before asking for a width.
func glyphWidth(ch pdf.Text) float64 {
	if ch.W > 0 {
		return ch.W
	}
	if ch.S == " " || ch.S == "\t" {
		return 0
	}
	if ch.FontSize > 0 {
		return ch.FontSize * 0.5
	}
	return 0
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
//
// Only same-column pairs count too. A two-column page's lines are read left
// column first and right column second, so the seam between them is not a line
// gap at all — including it drags the modal gap down to half a leading and the
// paragraph rule then fires on every single line.
func lineGaps(lines []line) []float64 {
	var gaps []float64
	for i := 0; i+1 < len(lines); i++ {
		if !lines[i].isBody || !lines[i+1].isBody {
			continue
		}
		if lines[i].col != lines[i+1].col {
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
	// col is the column the paragraph's lines came from (-1 left, +1 right,
	// 0 for a one-column page or a full-width line). A paragraph never spans
	// two columns: that would glue the left column's last sentence to the
	// right column's first one.
	col int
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
		// On a two-column page the reading order already puts the left column
		// before the right one, so the seam between them has no vertical gap
		// to show the break: the column tag is the break.
		if gap > threshold || columnJump || l.col != cur.col {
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
// A fragment only folds into a neighbor in the SAME COLUMN — otherwise a
// two-column page would have the left column's fragment swallowed by the right
// column's line. (It used to demand horizontal overlap instead; that lost a
// superscript printed just past its line's right edge, and it is the column
// tag, not the geometry, that says whose line this is.)
//
// "The text column" is measured per column, not per page. On a two-column page
// the page's widest line is a full-width title or caption, twice a column's
// width; measuring against it made every ordinary body line (a column's width
// is ~48% of the page) look "much narrower than the column", so the folder took
// real prose for formula fragments and merged it into whatever sat next to it.
//
// The per-column widths are measured once, up front: they depend only on the
// column tags, and asking for them inside the loop made this O(n³) (a 1000-line
// page took a second).
func foldFragments(lines []line, fragmentGap float64) []line {
	widths := columnWidths(lines)
	for {
		merged := false
		for i, l := range lines {
			if !isFragmentLine(l, widths[l.col]) {
				continue
			}
			j := fragmentHost(lines, i, fragmentGap, widths)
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

// columnWidths is the width of the text column each column tag holds: the
// widest line sharing that tag. On a one-column page every line carries tag 0,
// so this is just the page's widest line.
func columnWidths(lines []line) map[int]float64 {
	out := map[int]float64{}
	for _, l := range lines {
		if w := l.x2 - l.x; w > out[l.col] {
			out[l.col] = w
		}
	}
	return out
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
// within fragmentGap that is a normal line of the same column. Returns -1 when
// there is none, in which case the line stands on its own.
//
// The same-column requirement is the horizontal test: an exponent printed at
// the end of a formula can sit just past its line's right edge, so demanding
// overlap would lose it, but the other column's line is never a candidate —
// that is what glued "a key consideration." (left column's last line) onto the
// right column's prose.
func fragmentHost(lines []line, i int, fragmentGap float64, widths map[int]float64) int {
	best, bestGap := -1, fragmentGap
	for _, j := range []int{i - 1, i + 1} {
		if j < 0 || j >= len(lines) {
			continue
		}
		if lines[j].col != lines[i].col {
			continue
		}
		if isFragmentLine(lines[j], widths[lines[j].col]) {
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
		yTop: l.y + l.size, yBottom: l.y, size: l.size, col: l.col,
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
