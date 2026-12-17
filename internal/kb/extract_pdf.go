package kb

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/ledongthuc/pdf"
)

// extractPDF emits one block per page. It is deliberately tolerant: a malformed
// page is skipped with a warning rather than failing the whole document, and the
// library's panics on broken cross-reference tables are recovered per page.
//
// The recover has to wrap the WHOLE body, not just a page: NumPage() resolves
// the page tree and the library panics with bare strings there too. An
// uncaught panic in a goroutine takes the server down, and the document is
// re-queued on the next start, so the same file would crash it in a loop.
func extractPDF(path string) (blocks []Block, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			blocks = nil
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
		text, pageErr := pdfPageText(r, i)
		if pageErr != nil {
			continue
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		blocks = append(blocks, Block{Text: text, Location: Location{Kind: "page", Start: i}})
	}
	if len(blocks) == 0 {
		return nil, &FileError{Reason: ReasonPDFNoText, Err: ErrNoText}
	}
	return blocks, nil
}

// pdfOpenReason classifies a failure from pdf.Open.
//
// It used to be a flat "encrypted" for every failure, which is what the panel
// then showed the user: a truncated download ("not a PDF file: missing %EOF")
// or a missing file came back as "this PDF is encrypted", and the advice that
// goes with that code — remove the password — cannot fix either of them.
//
// The other direction matters too: an encrypted file does not always fail with
// the library's password error. The library rejects encryption it cannot handle
// outright (AES-256, an unknown filter, a missing O/U entry) with its own
// message, and those ARE encryption problems — the user's fix is still "remove
// the password", not "download the file again". So the check is on the message
// as well as the sentinel.
func pdfOpenReason(err error) string {
	if errors.Is(err, pdf.ErrInvalidPassword) {
		return ReasonPDFEncrypted
	}
	// A file that is not there, or cannot be opened at all, is not an
	// encryption problem — and its error text carries the PATH, which may well
	// contain the word "encrypt". Check it before the message match.
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
		return ReasonPDFMalformed
	}
	if strings.Contains(strings.ToLower(err.Error()), "encrypt") {
		return ReasonPDFEncrypted
	}
	return ReasonPDFMalformed
}

func pdfPageText(r *pdf.Reader, pageNum int) (text string, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("PDF page %d parse failed", pageNum)
		}
	}()
	p := r.Page(pageNum)
	if p.V.IsNull() {
		return "", nil
	}
	return p.GetPlainText(nil)
}
