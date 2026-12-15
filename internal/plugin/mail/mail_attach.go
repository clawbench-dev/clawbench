package mail

import (
	"errors"
	"net/http"
	"path"
	"path/filepath"

	"clawbench/internal/filex"
	"clawbench/internal/httpx"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/service"
)

// maxMailAttachPaths bounds one staging request. The composer is a single
// message, so this only has to stop a runaway list, not describe a limit users
// could legitimately hit.
const maxMailAttachPaths = 20

// maxVirtualMailAttachBytes bounds one entry read out of an archive for
// mailing. It matches the per-attachment cap the mail sender enforces, so an
// oversized entry fails here with a clear reason instead of after staging.
const maxVirtualMailAttachBytes = 25 << 20

// ServeMailAttachments handles POST /api/mail/attachments.
//
// It turns paths the user picked in the file manager / file header into
// composer attachments: a file is used in place, a directory is packed into one
// zip. Doing this on the server keeps a folder out of the browser entirely —
// the alternative (download the zip, upload it back) would push the whole tree
// through the client and its memory.
func ServeMailAttachments(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}

	var req struct {
		Paths []string `json:"paths"`
	}
	if !httpx.DecodeJSON(w, r, &req) {
		return
	}
	if len(req.Paths) == 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "MissingPath")
		return
	}
	if len(req.Paths) > maxMailAttachPaths {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "TooManyPaths")
		return
	}

	// Same resolution as every other file endpoint: project-relative paths are
	// resolved against the project cookie, absolute ones are checked against
	// the allowed roots.
	projectPath := middleware.GetProjectFromCookie(r)
	absPaths := make([]string, 0, len(req.Paths))
	for _, p := range req.Paths {
		// A path inside an archive is not a file on disk: the composer needs a
		// real path to send, so copy the entry out to a scratch file first.
		// Checked before the on-disk resolver, which rejects the path outright.
		if archiveAbs, inner, isVirtual := resolveVirtualArchivePath(projectPath, p); isVirtual && inner != "" {
			materialized, ok := materializeArchiveEntry(w, r, archiveAbs, inner)
			if !ok {
				return
			}
			absPaths = append(absPaths, materialized)
			continue
		}
		abs, ok := httpx.ResolveAbsPath(w, r, p)
		if !ok {
			return
		}
		absPaths = append(absPaths, abs)
	}

	atts, err := service.StageMailAttachments(absPaths)
	if err != nil {
		writeMailError(w, r, err)
		return
	}
	if atts == nil {
		atts = []service.MailStagedAttachment{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "attachments": atts})
}

// resolveVirtualArchivePath reports whether pathStr (project-relative or
// absolute) points inside an archive file rather than at a file on disk. The
// archive itself must sit under the project or under a configured root.
func resolveVirtualArchivePath(projectPath, pathStr string) (archiveAbs, inner string, ok bool) {
	if pathStr == "" {
		return "", "", false
	}
	if filepath.IsAbs(pathStr) {
		archiveAbs, inner, ok = filex.SplitVirtualArchivePath(pathStr)
		if !ok || !httpx.IsPathUnderAnyRoot(archiveAbs) {
			return "", "", false
		}
		return archiveAbs, inner, true
	}
	if projectPath == "" {
		return "", "", false
	}
	basePath, err := filepath.Abs(projectPath)
	if err != nil {
		return "", "", false
	}
	archiveAbs, inner, ok = filex.SplitVirtualArchivePath(filepath.Join(basePath, filepath.FromSlash(path.Clean(pathStr))))
	if !ok || !httpx.IsPathUnderBase(archiveAbs, basePath) {
		return "", "", false
	}
	return archiveAbs, inner, true
}

// materializeArchiveEntry copies one archive entry to a scratch file under the
// mail outbox so the composer has a path it can send. The outbox sweep already
// removes abandoned files, and a sent message deletes its own copy.
func materializeArchiveEntry(w http.ResponseWriter, r *http.Request, archiveAbs, inner string) (string, bool) {
	dir := filepath.Join(model.DataDir, "mail", "outbox")
	target, err := filex.MaterializeArchiveEntry(archiveAbs, inner, dir, maxVirtualMailAttachBytes)
	if err != nil {
		switch {
		case errors.Is(err, filex.ErrArchiveEncrypted):
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveEncrypted")
		case errors.Is(err, filex.ErrArchiveEntryNotFound):
			httpx.WriteLocalizedError(w, r, model.NotFound(nil, "FileNotFoundShort"))
		case errors.Is(err, filex.ErrArchiveExtractLimit):
			writeMailError(w, r, service.ErrMailAttachmentTooLarge)
		default:
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveInvalid")
		}
		return "", false
	}
	return target, true
}
