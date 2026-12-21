package frontend

import "mime"

// scriptMimeType is the media type every browser accepts for classic scripts
// and ES modules. `text/javascript` is the value RFC 9239 standardized, and Go's
// built-in table uses it as well.
const scriptMimeType = "text/javascript"

// scriptExts are the extensions whose served media type decides whether the
// browser executes the response as a script.
//
// `.mjs` is the one that actually breaks: pdf.js ships its worker as
// `pdf.worker.min-<hash>.mjs` and loads it with a dynamic import, which browsers
// refuse unless the response carries a JavaScript media type. `.js` and `.cjs`
// are pinned alongside it because they go through the same lookup.
var scriptExts = []string{".js", ".mjs", ".cjs"}

// pinScriptMimeTypes forces the script extensions to a JavaScript media type,
// overriding whatever the operating system claims.
//
// The serving path is http.ServeContent, which resolves Content-Type through
// mime.TypeByExtension. On Windows that lookup is not the built-in table: Go's
// mime init reads `HKCR\<ext>\Content Type` from the registry and overwrites the
// built-in entry for every extension it finds there. The only extension Go
// special-cases is `.js` (it ignores a `text/plain` answer); `.mjs` is not on
// that list, so a machine whose registry maps `.mjs` to `text/plain` — a
// configuration seen in the wild — serves the pdf.js worker as `text/plain` and
// PDF preview fails with a module-load error (issue #846).
//
// AddExtensionType calls once.Do(initMime) internally, so the registry is read
// first and this pin always lands last, no matter the call order.
func pinScriptMimeTypes() {
	for _, ext := range scriptExts {
		// AddExtensionType appends "; charset=utf-8" for text/* types itself.
		_ = mime.AddExtensionType(ext, scriptMimeType)
	}
}

func init() {
	pinScriptMimeTypes()
}
