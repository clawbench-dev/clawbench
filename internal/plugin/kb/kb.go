package kb

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"

	"clawbench/internal/agentstore"
	"clawbench/internal/filex"
	"clawbench/internal/httpx"
	"clawbench/internal/kb"
	"clawbench/internal/middleware"
	"clawbench/internal/model"
	"clawbench/internal/store"
)

const (
	// 与 handler/upload.go 的同名常量一致（API JSON key）。
	fieldDeleted = "deleted"
)

const (
	fieldDetail = "detail"
	fieldQueued = "queued"
)

// kbProjectID resolves the current project cookie to its registry id without
// creating a row (listing collections must not register a project as a side
// effect). An unknown project behaves like "no project": global collections
// still work.
func kbProjectID(r *http.Request) int64 {
	path := middleware.GetProjectFromCookie(r)
	if path == "" {
		return 0
	}
	id, ok, err := store.ProjectIDByPath(path)
	if err != nil {
		slog.Warn("kb: resolve project id failed", slog.String("path", path), slog.String("err", err.Error()))
		return 0
	}
	if !ok {
		return 0
	}
	return id
}

func writeKBError(w http.ResponseWriter, r *http.Request, err error) {
	// Typed file rejections and typed sentinels go through their own helpers;
	// the switch below only keeps the ones needing bespoke bodies (499, the
	// private-address detail blob, the reason-coded extraction errors).
	if errors.Is(err, kb.ErrPrivateAddress) {
		var fileErr *kb.FileError
		data := map[string]any{}
		if errors.As(err, &fileErr) {
			data[fieldDetail] = fileErr.Detail
		}
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "KBPrivateAddress", data)
		return
	}
	if errors.Is(err, kb.ErrFileTooLarge) || errors.Is(err, kb.ErrUnsupportedFile) || errors.Is(err, kb.ErrNoText) {
		writeKBFileError(w, r, err)
		return
	}
	if status, key := kbErrorStatus(err); status != 0 {
		httpx.WriteLocalizedErrorf(w, r, status, key)
		return
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		// The client went away while a long operation was running; there is no
		// one left to read a body. 499 is the de-facto "client closed request".
		w.WriteHeader(499)
		return
	}
	httpx.WriteLocalizedError(w, r, model.Internal(err))
}

// kbFileErrorStatus is the HTTP status for a typed extraction error: too large
// gets 413, everything else is a 400.
func kbFileErrorStatus(err error) int {
	if errors.Is(err, kb.ErrFileTooLarge) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

// writeKBFileError renders a typed kb.FileError, passing its reason to the
// locale table so the user sees WHY a file was rejected rather than "failed".
func writeKBFileError(w http.ResponseWriter, r *http.Request, err error) {
	var fileErr *kb.FileError
	if !errors.As(err, &fileErr) {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "KBUnsupportedFile")
		return
	}
	data := map[string]any{fieldDetail: fileErr.Detail}
	if fileErr.Reason == kb.ReasonFileTooLarge {
		data["MaxMB"] = fileErr.Detail
		data["LimitMB"] = strconv.FormatInt(kb.MaxFileBytes()>>20, 10)
	}
	httpx.WriteLocalizedErrorf(w, r, kbFileErrorStatus(err), kbReasonKey(fileErr.Reason), data)
}

// kbErrorStatus maps the remaining kb sentinels to (status, message key).
// Returns 0 when err matches none of them.
func kbErrorStatus(err error) (status int, msgKey string) {
	switch {
	case errors.Is(err, kb.ErrCollectionNotFound), errors.Is(err, kb.ErrDocumentNotFound):
		return http.StatusNotFound, "KBNotFound"
	case errors.Is(err, kb.ErrDuplicateDocument):
		return http.StatusConflict, "KBDuplicate"
	case errors.Is(err, kb.ErrAccessDenied):
		return http.StatusForbidden, "AccessDenied"
	case errors.Is(err, kb.ErrInvalidScope):
		return http.StatusBadRequest, "InvalidRequestBody"
	case errors.Is(err, kb.ErrNotDirectory):
		return http.StatusBadRequest, "KBNotDirectory"
	case errors.Is(err, kb.ErrSourceMissing):
		return http.StatusConflict, "KBSourceMissing"
	case errors.Is(err, kb.ErrInvalidURL):
		return http.StatusBadRequest, "KBInvalidURL"
	case errors.Is(err, kb.ErrFetchFailed):
		return http.StatusBadGateway, "KBFetchFailed"
	case errors.Is(err, kb.ErrUnavailable):
		return http.StatusServiceUnavailable, "KBUnavailable"
	}
	return 0, ""
}

// kbReasonKey maps a stable extraction reason to its i18n key. The codes live
// in the kb package (which must not depend on i18n); the wording lives in the
// locale tables.
func kbReasonKey(reason string) string { //nolint:gocyclo // flat reason-code lookup table
	switch reason {
	case kb.ReasonLegacyDoc:
		return "KBReasonLegacyDoc"
	case kb.ReasonLegacyXls:
		return "KBReasonLegacyXls"
	case kb.ReasonLegacyPpt:
		return "KBReasonLegacyPpt"
	case kb.ReasonWPSDoc:
		return "KBReasonWPSDoc"
	case kb.ReasonWPSSheet:
		return "KBReasonWPSSheet"
	case kb.ReasonWPSSlides:
		return "KBReasonWPSSlides"
	case kb.ReasonPages:
		return "KBReasonPages"
	case kb.ReasonNumbers:
		return "KBReasonNumbers"
	case kb.ReasonKeynote:
		return "KBReasonKeynote"
	case kb.ReasonImage:
		return "KBReasonImage"
	case kb.ReasonSVG:
		return "KBReasonSVG"
	case kb.ReasonAudioVideo:
		return "KBReasonAudioVideo"
	case kb.ReasonArchive:
		return "KBReasonArchive"
	case kb.ReasonExecutable:
		return "KBReasonExecutable"
	case kb.ReasonBinary:
		return "KBReasonBinary"
	case kb.ReasonFont:
		return "KBReasonFont"
	case kb.ReasonPDFEncrypted:
		return "KBReasonPDFEncrypted"
	case kb.ReasonPDFNoText:
		return "KBReasonPDFNoText"
	case kb.ReasonNoText:
		return "KBReasonNoText"
	case kb.ReasonFileTooLarge:
		return "KBReasonFileTooLarge"
	case kb.ReasonNotRegular:
		return "KBReasonNotRegular"
	case kb.ReasonUnknownFormat:
		return "KBReasonUnknownFormat"
	case kb.ReasonPrivateAddress:
		return "KBReasonPrivateAddress"
	default:
		return "KBUnsupportedFile"
	}
}

func kbQueryID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.URL.Query().Get("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return 0, false
	}
	return id, true
}

// kbRequireCollectionAccess checks that the collection is visible from the
// current project.
//
// 当请求来自带身份的 MCP 子进程（内置服务启动命令里的 --agent-id）时，还要
// 过该智能体的知识库勾选清单：它没勾的库一律拒绝。不带身份头的请求（浏览器、
// 没写 {{AGENT_ID}} 的第三方服务）保持原样，只按项目归属校验——把浏览器也
// 拦掉会让知识库面板直接不可用。
func kbRequireCollectionAccess(w http.ResponseWriter, r *http.Request, collectionID int64) bool {
	pid := kbProjectID(r)
	ok, err := kb.CollectionAccessible(collectionID, pid)
	if err != nil {
		writeKBError(w, r, err)
		return false
	}
	if !ok {
		writeKBError(w, r, kb.ErrAccessDenied)
		return false
	}
	if !kbAgentAllows(r, collectionID) {
		writeKBError(w, r, kb.ErrAccessDenied)
		return false
	}
	return true
}

// kbAgentAllows reports whether the calling agent's knowledge-base checklist
// has this collection on.
//
// 没有身份头时返回 true（不做智能体级限制）。有身份但智能体已不存在时返回
// false：一个指向已删除智能体的请求不该有权限。
func kbAgentAllows(r *http.Request, collectionID int64) bool {
	agentID, ok := middleware.MCPAgentID(r)
	if !ok {
		return true
	}
	agent := model.GetAgent(agentID)
	if agent == nil {
		return false
	}
	return model.CollectionPicked(agent.KBCollections, collectionID)
}

// kbAgentCollectionFilter returns the subset of ids the calling agent may use.
//
// 没有身份头时原样返回。带身份时逐条过清单——给「列表」与「搜索」用：列表
// 不把没勾的库显示给模型（少让它猜 id），搜索时 collection_ids 为空则只搜
// 它勾上的那些库。
func kbAgentCollectionFilter(r *http.Request, ids []int64) []int64 {
	agentID, ok := middleware.MCPAgentID(r)
	if !ok {
		return ids
	}
	agent := model.GetAgent(agentID)
	if agent == nil {
		return nil
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if model.CollectionPicked(agent.KBCollections, id) {
			out = append(out, id)
		}
	}
	return out
}

// kbFilterCollections 把知识库列表收窄到调用方智能体勾上的那些。
//
// 没有身份头时原样返回。带身份但智能体已不存在时返回空——一个指向已删除
// 智能体的请求不该看到任何库（与 kbAgentAllows 的 fail-closed 一致）。
func kbFilterCollections(r *http.Request, cols []kb.Collection) []kb.Collection {
	agentID, ok := middleware.MCPAgentID(r)
	if !ok {
		return cols
	}
	agent := model.GetAgent(agentID)
	if agent == nil {
		return nil
	}
	out := make([]kb.Collection, 0, len(cols))
	for _, c := range cols {
		if model.CollectionPicked(agent.KBCollections, c.ID) {
			out = append(out, c)
		}
	}
	return out
}

// PATCH ?id= update, DELETE ?id= remove).
func ServeKBCollections(w http.ResponseWriter, r *http.Request) { //nolint:gocognit,gocyclo // one resource, four methods
	switch r.Method {
	case http.MethodGet:
		pid := kbProjectID(r)
		cols, err := kb.ListCollections(pid)
		if err != nil {
			writeKBError(w, r, err)
			return
		}
		// 带身份的 MCP 回调只看到它勾上的库：列表里不出现没勾的库，模型就
		// 不会拿着一个 id 去猜（真正的拦截在 kbRequireCollectionAccess）。
		cols = kbFilterCollections(r, cols)
		if cols == nil {
			cols = []kb.Collection{}
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"collections": cols})

	case http.MethodPost:
		var body struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Scope       string `json:"scope"`
		}
		if !httpx.DecodeJSON(w, r, &body) {
			return
		}
		body.Name = strings.TrimSpace(body.Name)
		if body.Name == "" || len([]rune(body.Name)) > 100 {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "KBNameRequired")
			return
		}
		scope := strings.TrimSpace(body.Scope)
		if scope == "" {
			scope = kb.ScopeProject
		}
		var projectID int64
		switch scope {
		case kb.ScopeGlobal:
			projectID = 0
		case kb.ScopeProject:
			projectPath, ok := httpx.RequireProject(w, r)
			if !ok {
				return
			}
			id, err := store.ProjectIDForPath(projectPath)
			if err != nil {
				writeKBError(w, r, err)
				return
			}
			projectID = id
		default:
			writeKBError(w, r, kb.ErrInvalidScope)
			return
		}
		col, err := kb.CreateCollection(body.Name, strings.TrimSpace(body.Description), scope, projectID)
		if err != nil {
			writeKBError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusCreated, col)

	case http.MethodPatch:
		id, ok := kbQueryID(w, r)
		if !ok {
			return
		}
		if !kbRequireCollectionAccess(w, r, id) {
			return
		}
		var body struct {
			Name        *string `json:"name"`
			Description *string `json:"description"`
		}
		if !httpx.DecodeJSON(w, r, &body) {
			return
		}
		if body.Name != nil {
			name := strings.TrimSpace(*body.Name)
			if name == "" || len([]rune(name)) > 100 {
				httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "KBNameRequired")
				return
			}
			body.Name = &name
		}
		if err := kb.UpdateCollection(id, body.Name, body.Description); err != nil {
			writeKBError(w, r, err)
			return
		}
		col, err := kb.GetCollection(id)
		if err != nil {
			writeKBError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, col)

	case http.MethodDelete:
		id, ok := kbQueryID(w, r)
		if !ok {
			return
		}
		if !kbRequireCollectionAccess(w, r, id) {
			return
		}
		if err := kb.DeleteCollection(id); err != nil {
			writeKBError(w, r, err)
			return
		}
		// 库删掉了，编号要从所有智能体的知识库清单里摘掉：否则它一直留着，
		// 以后新建的库万一拿到同一个编号，旧勾选会套到新库上。
		if _, perr := agentstore.PruneKBCollections(kb.CollectionExists); perr != nil {
			slog.Warn("kb: prune agent checklists after delete failed",
				slog.Int64("collection_id", id), slog.String("err", perr.Error()))
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{fieldDeleted: true})

	default:
		httpx.RequireMethod(w, r, http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete)
	}
}

// ServeKBDocuments handles /api/kb/documents:
//   - GET ?id=       document detail plus its first chunks
//   - GET ?collection_id=  document list
//   - POST {collection_id, path}  add a file already on the server
//   - DELETE ?id=    remove a document and its stored copy
func ServeKBDocuments(w http.ResponseWriter, r *http.Request) { //nolint:gocognit,gocyclo // one resource, three methods + detail/list split
	switch r.Method {
	case http.MethodGet:
		if raw := r.URL.Query().Get("id"); raw != "" {
			id, ok := kbQueryID(w, r)
			if !ok {
				return
			}
			doc, err := kb.GetDocument(id)
			if err != nil {
				writeKBError(w, r, err)
				return
			}
			if !kbRequireCollectionAccess(w, r, doc.CollectionID) {
				return
			}
			// A search hit may live far past the first page, so ?chunk_id=
			// returns a window around it instead of the document's head. An id
			// that no longer exists (re-indexed since the search) falls back to
			// the first page rather than failing the whole request.
			var chunks []kb.Chunk
			focusChunkID := int64(0)
			if rawChunk := r.URL.Query().Get("chunk_id"); rawChunk != "" {
				chunkID, parseErr := strconv.ParseInt(rawChunk, 10, 64)
				if parseErr != nil || chunkID <= 0 {
					httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
					return
				}
				var target int
				chunks, target, err = kb.DocumentChunkWindow(id, chunkID, 5, 5)
				if err != nil {
					writeKBError(w, r, err)
					return
				}
				if target >= 0 {
					focusChunkID = chunkID
				} else {
					chunks = nil
				}
			}
			if chunks == nil {
				chunks, err = kb.DocumentChunks(id, 20)
				if err != nil {
					writeKBError(w, r, err)
					return
				}
			}
			if chunks == nil {
				chunks = []kb.Chunk{}
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{
				"document":       doc,
				"chunks":         chunks,
				"focus_chunk_id": focusChunkID,
			})
			return
		}
		raw := r.URL.Query().Get("collection_id")
		collectionID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || collectionID <= 0 {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		if !kbRequireCollectionAccess(w, r, collectionID) {
			return
		}
		docs, err := kb.ListDocuments(collectionID)
		if err != nil {
			writeKBError(w, r, err)
			return
		}
		if docs == nil {
			docs = []kb.Document{}
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"documents": docs})

	case http.MethodPost:
		var body struct {
			CollectionID int64  `json:"collection_id"`
			Path         string `json:"path"`
		}
		if !httpx.DecodeJSON(w, r, &body) {
			return
		}
		if body.CollectionID <= 0 || strings.TrimSpace(body.Path) == "" {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		if !kbRequireCollectionAccess(w, r, body.CollectionID) {
			return
		}
		// A file inside an archive is not on disk, so the on-disk resolver
		// rejects it. Hand the entry's bytes to the reader path instead, which
		// already owns extension validation, the size cap and hashing.
		if archiveAbs, inner, isVirtual := filex.ResolveVirtualArchivePath(middleware.GetProjectFromCookie(r), strings.TrimSpace(body.Path)); isVirtual && inner != "" {
			addArchiveEntryToKB(w, r, body.CollectionID, archiveAbs, inner)
			return
		}
		absPath, ok := httpx.ResolveAbsPath(w, r, strings.TrimSpace(body.Path))
		if !ok {
			return
		}
		doc, err := kb.AddDocumentFromPath(body.CollectionID, absPath)
		if err != nil {
			writeKBError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusCreated, doc)

	case http.MethodPatch:
		id, ok := kbQueryID(w, r)
		if !ok {
			return
		}
		doc, err := kb.GetDocument(id)
		if err != nil {
			writeKBError(w, r, err)
			return
		}
		if !kbRequireCollectionAccess(w, r, doc.CollectionID) {
			return
		}
		var body struct {
			Tags *string `json:"tags"`
		}
		if !httpx.DecodeJSON(w, r, &body) {
			return
		}
		if body.Tags == nil {
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
			return
		}
		if tagsErr := kb.SetDocumentTags(id, strings.TrimSpace(*body.Tags)); tagsErr != nil {
			writeKBError(w, r, tagsErr)
			return
		}
		updated, err := kb.GetDocument(id)
		if err != nil {
			writeKBError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, updated)

	case http.MethodDelete:
		id, ok := kbQueryID(w, r)
		if !ok {
			return
		}
		doc, err := kb.GetDocument(id)
		if err != nil {
			writeKBError(w, r, err)
			return
		}
		if !kbRequireCollectionAccess(w, r, doc.CollectionID) {
			return
		}
		if err := kb.DeleteDocument(id); err != nil {
			writeKBError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{fieldDeleted: true})

	default:
		httpx.RequireMethod(w, r, http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete)
	}
}

// ServeKBDocumentUpload handles POST /api/kb/documents/upload (multipart).
func ServeKBDocumentUpload(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	limit := kb.MaxFileBytes()
	r.Body = http.MaxBytesReader(w, r.Body, limit+(1<<20))
	if err := r.ParseMultipartForm(32 << 20); err != nil { //nolint:gosec // body is bounded by MaxBytesReader above
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLargeOrInvalid")
		return
	}

	rawID := r.URL.Query().Get("collection_id")
	if rawID == "" {
		rawID = r.FormValue("collection_id")
	}
	collectionID, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || collectionID <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if !kbRequireCollectionAccess(w, r, collectionID) {
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "NoFileProvided")
		return
	}
	defer func() { _ = file.Close() }()

	doc, err := kb.AddDocumentFromReader(collectionID, header.Filename, file)
	if err != nil {
		writeKBError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, doc)
}

// ServeKBDocumentMove handles POST /api/kb/documents/move.
//
// Moves one document to another collection. Both ends must be visible from the
// current project.
func ServeKBDocumentMove(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		ID           int64 `json:"id"`
		CollectionID int64 `json:"collection_id"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	if body.ID <= 0 || body.CollectionID <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	doc, err := kb.GetDocument(body.ID)
	if err != nil {
		writeKBError(w, r, err)
		return
	}
	if !kbRequireCollectionAccess(w, r, doc.CollectionID) {
		return
	}
	if !kbRequireCollectionAccess(w, r, body.CollectionID) {
		return
	}
	if err := kb.MoveDocument(body.ID, body.CollectionID); err != nil {
		writeKBError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"moved": true})
}

// ServeKBDocumentURL handles POST /api/kb/documents/url.
//
// Fetches an http(s) page and indexes it like an uploaded file.
func ServeKBDocumentURL(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		CollectionID int64  `json:"collection_id"`
		URL          string `json:"url"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	if body.CollectionID <= 0 || strings.TrimSpace(body.URL) == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if !kbRequireCollectionAccess(w, r, body.CollectionID) {
		return
	}
	doc, err := kb.AddDocumentFromURL(r.Context(), body.CollectionID, body.URL)
	if err != nil {
		writeKBError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, doc)
}

// ServeKBDocumentImport handles POST /api/kb/documents/import.
//
// Adds every supported file under a folder in one request. The frontend could
// list the folder and POST each file, but that turns a large pick into hundreds
// of round trips and lets the UI's own walk drift from the server's rules.
func ServeKBDocumentImport(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		CollectionID int64  `json:"collection_id"`
		Path         string `json:"path"`
		DryRun       bool   `json:"dry_run"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	if body.CollectionID <= 0 || strings.TrimSpace(body.Path) == "" {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if !kbRequireCollectionAccess(w, r, body.CollectionID) {
		return
	}
	absPath, ok := httpx.ResolveAbsPath(w, r, strings.TrimSpace(body.Path))
	if !ok {
		return
	}
	var result *kb.DirImportResult
	var err error
	if body.DryRun {
		result, err = kb.PreviewDirectory(r.Context(), body.CollectionID, absPath)
	} else {
		result, err = kb.ImportDirectory(r.Context(), body.CollectionID, absPath)
	}
	if err != nil {
		// A client that hung up (or hit its own timeout) leaves nothing to
		// answer; the import has already stopped copying.
		if r.Context().Err() != nil {
			return
		}
		writeKBError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, result)
}

// ServeKBDocumentReindex handles POST /api/kb/documents/reindex?id=.
func ServeKBDocumentReindex(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	id, ok := kbQueryID(w, r)
	if !ok {
		return
	}
	doc, err := kb.GetDocument(id)
	if err != nil {
		writeKBError(w, r, err)
		return
	}
	if !kbRequireCollectionAccess(w, r, doc.CollectionID) {
		return
	}
	if err := kb.ReindexDocument(id); err != nil {
		writeKBError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{fieldQueued: true})
}

// ServeKBDocumentProgress handles GET /api/kb/documents/progress?collection_id=.
//
// Polling endpoint: only the fields that change while indexing, so the panel
// can merge them into its list instead of replacing it.
func ServeKBDocumentProgress(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	raw := r.URL.Query().Get("collection_id")
	collectionID, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || collectionID <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if !kbRequireCollectionAccess(w, r, collectionID) {
		return
	}
	docs, err := kb.ListDocumentProgress(collectionID)
	if err != nil {
		writeKBError(w, r, err)
		return
	}
	if docs == nil {
		docs = []kb.DocumentProgress{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"documents": docs})
}

// ServeKBDocumentUsage handles GET /api/kb/documents/usage?collection_id=.
func ServeKBDocumentUsage(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	raw := r.URL.Query().Get("collection_id")
	collectionID, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || collectionID <= 0 {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "InvalidRequestBody")
		return
	}
	if !kbRequireCollectionAccess(w, r, collectionID) {
		return
	}
	usage, err := kb.ListDocumentUsage(collectionID)
	if err != nil {
		writeKBError(w, r, err)
		return
	}
	if usage == nil {
		usage = []kb.DocumentUsage{}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"usage": usage})
}

// ServeKBDocumentRefresh handles POST /api/kb/documents/refresh?id=.
//
// Re-copies the original file over the stored copy and reindexes only when the
// content changed. `changed:false` means the original is byte-identical.
func ServeKBDocumentRefresh(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	id, ok := kbQueryID(w, r)
	if !ok {
		return
	}
	doc, err := kb.GetDocument(id)
	if err != nil {
		writeKBError(w, r, err)
		return
	}
	if !kbRequireCollectionAccess(w, r, doc.CollectionID) {
		return
	}
	changed, err := kb.RefreshDocumentFromSource(id)
	if err != nil {
		writeKBError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"changed": changed})
}

// ServeKBSearch handles POST /api/kb/search.
func ServeKBSearch(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		Query         string  `json:"q"`
		CollectionIDs []int64 `json:"collection_ids"`
		Limit         int     `json:"limit"`
		Mode          string  `json:"mode"`
		// SessionID is the conversation this search belongs to. The MCP tool
		// fills it when it knows one (the built-in agent does); a panel search
		// leaves it empty and the usage row simply has no conversation.
		SessionID string `json:"session_id,omitempty"`
		// CountUsage=false 表示这次搜索不记引用统计。缺省为 true：MCP 工具与
		// 面板的「回车/按钮」搜索都该算一次；只有面板逐字输入的防抖搜索会
		// 传 false——打一个词会触发好几次，每次都记会把「被引用」刷上天。
		CountUsage *bool `json:"count_usage,omitempty"`
	}
	if !httpx.DecodeJSON(w, r, &body) {
		return
	}
	pid := kbProjectID(r)
	agentScoped, ids, allowed := kbSearchScope(r, pid, body.CollectionIDs)
	if !allowed {
		writeKBError(w, r, kb.ErrAccessDenied)
		return
	}
	if agentScoped && len(ids) == 0 {
		// 带身份的智能体一个库都没勾（或者传进来的 id 全都没勾上）：不能把
		// 空列表交给 kb.Search——那里「空 = 搜全部可见库」，等于把权限反过
		// 来。直接返回空结果。
		httpx.WriteJSON(w, http.StatusOK, &kb.SearchResult{Mode: kb.SearchModeFTS})
		return
	}
	res, err := kb.Search(r.Context(), kb.SearchParams{
		Query:         body.Query,
		CollectionIDs: ids,
		ProjectID:     pid,
		Limit:         body.Limit,
		Mode:          body.Mode,
	})
	if err != nil {
		writeKBError(w, r, err)
		return
	}
	// 引用统计：面板手动搜一次、智能体经 MCP 搜一次，各算一次命中。
	// 面板搜索没有对话，会话 id 留空；MCP 调用方带的对话 id 记在 session_id。
	// 逐字输入的防抖搜索显式传 count_usage=false，不重复计数。
	if body.CountUsage == nil || *body.CountUsage {
		kb.RecordDocumentUsage(hitDocumentIDs(res), strings.TrimSpace(body.SessionID))
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// kbSearchScope 算出这次搜索该搜哪些库。
//
// 返回 agentScoped（这次请求带智能体身份吗）、ids（收窄后的库列表）与
// allowed（显式传进来的 id 是否全部合法）。
//
// 不带身份：ids 原样返回（kb.Search 自己会校验它们是否属于当前项目）。
// 带身份：
//   - 传了 id → 逐个查该智能体的清单，有一个没勾上就整体拒绝（403），不静默
//     忽略——静默忽略会让模型以为搜了、实际只搜了一部分；
//   - 没传 id → 收窄成「该智能体勾上的 ∩ 当前项目可见」。
func kbSearchScope(r *http.Request, pid int64, requested []int64) (agentScoped bool, ids []int64, allowed bool) {
	if _, ok := middleware.MCPAgentID(r); !ok {
		return false, requested, true
	}
	if len(requested) > 0 {
		for _, id := range requested {
			if !kbAgentAllows(r, id) {
				return true, nil, false
			}
		}
		return true, requested, true
	}
	// 没传 id：从「当前项目可见的库」里挑出它勾上的那些。
	visible, err := kb.ListCollectionIDs(pid)
	if err != nil {
		// 查不动可见库：不能当成「没有可搜的库」返回成功（那会让模型以为
		// 「知识库里没有相关内容」并据此下结论），报错让它知道是检索失败。
		return true, nil, false
	}
	return true, kbAgentCollectionFilter(r, visible), true
}

// hitDocumentIDs 取本次搜索结果里的文档 id（去重后按首次出现顺序）。
func hitDocumentIDs(res *kb.SearchResult) []int64 {
	if res == nil || len(res.Results) == 0 {
		return nil
	}
	seen := make(map[int64]bool, len(res.Results))
	out := make([]int64, 0, len(res.Results))
	for _, h := range res.Results {
		if h.DocumentID <= 0 || seen[h.DocumentID] {
			continue
		}
		seen[h.DocumentID] = true
		out = append(out, h.DocumentID)
	}
	return out
}

// ServeKBReindex handles POST /api/kb/reindex. Body:
//
//	{"collection_id": 3}       re-extract one collection
//	{"kind": "vector"}         drop and rebuild the semantic index only
//	{}                         re-extract every collection visible here
func ServeKBReindex(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		CollectionID int64  `json:"collection_id"`
		Kind         string `json:"kind"`
	}
	if r.ContentLength > 0 && !httpx.DecodeJSON(w, r, &body) {
		return
	}
	if body.Kind == "vector" {
		// 重置整个向量索引是全局动作（所有项目、所有库），没有「按库」的语义。
		// 带身份的 MCP 回调不该能触发它：它越过了「这个智能体勾没勾这个库」
		// 这层判断。浏览器（不带身份头）照常可用。
		if _, ok := middleware.MCPAgentID(r); ok {
			writeKBError(w, r, kb.ErrAccessDenied)
			return
		}
		if err := kb.ResetVectorIndex(); err != nil {
			writeKBError(w, r, err)
			return
		}
		httpx.WriteJSON(w, http.StatusAccepted, map[string]any{fieldQueued: true})
		return
	}

	var ids []int64
	if body.CollectionID > 0 {
		if !kbRequireCollectionAccess(w, r, body.CollectionID) {
			return
		}
		ids = []int64{body.CollectionID}
	} else {
		pid := kbProjectID(r)
		var err error
		ids, err = kb.ListCollectionIDs(pid)
		if err != nil {
			writeKBError(w, r, err)
			return
		}
		// 带身份的 MCP 回调只能重建它勾上的库：否则它能把没勾的库一起重建
		// （改了那些库的索引状态），等于绕过了清单。
		ids = kbAgentCollectionFilter(r, ids)
		// Nothing visible here means nothing to rebuild. Passing the empty
		// slice through is still safe (the store reads it as "no collections"),
		// but returning early keeps the response honest instead of accepting a
		// "rebuild started" that will not touch anything.
		if len(ids) == 0 {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{
				fieldQueued: false,
				fieldDetail: "no_collections",
			})
			return
		}
	}
	if err := kb.ReindexCollections(ids); err != nil {
		writeKBError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]any{fieldQueued: true})
}

// ServeKBStatus handles GET /api/kb/status.
//
// `scope=project` restricts the counters to what the current project can see
// (its own collections plus the global ones), which is exactly what the
// knowledge-base panel lists. Every other caller gets installation-wide totals:
// the settings page is global, and the completion watcher runs outside any
// project context.
func ServeKBStatus(w http.ResponseWriter, r *http.Request) {
	if !httpx.RequireMethod(w, r, http.MethodGet) {
		return
	}
	available := kb.Available()
	vectorEnabled := kb.VectorEnabled()
	var stats kb.IndexStats
	if available {
		var err error
		if r.URL.Query().Get("scope") == "project" {
			stats, err = kb.StatsForProject(kbProjectID(r))
		} else {
			stats, err = kb.Stats()
		}
		if err != nil {
			writeKBError(w, r, err)
			return
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"available":      available,
		"vector_enabled": vectorEnabled,
		"stats":          stats,
	})
}

// maxVirtualKBEntryBytes bounds one archive entry read for indexing. It matches
// the per-file cap the knowledge base applies to on-disk files, so an oversized
// entry fails with the same reason instead of being read whole.
const maxVirtualKBEntryBytes = 50 << 20

// addArchiveEntryToKB adds one archive entry to a collection through the same
// reader path an upload takes: extension checks, the size cap and hashing all
// live there, so the entry is treated exactly like a file the user uploaded.
func addArchiveEntryToKB(w http.ResponseWriter, r *http.Request, collectionID int64, archiveAbs, inner string) {
	stream, err := filex.OpenArchiveEntryByName(archiveAbs, inner)
	if err != nil {
		switch {
		case errors.Is(err, filex.ErrArchiveEncrypted):
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveEncrypted")
		case errors.Is(err, filex.ErrArchiveEntryNotFound):
			httpx.WriteLocalizedError(w, r, model.NotFound(nil, "FileNotFoundShort"))
		default:
			httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "ArchiveInvalid")
		}
		return
	}
	defer func() { _ = stream.Close() }()
	if stream.Size > maxVirtualKBEntryBytes {
		httpx.WriteLocalizedErrorf(w, r, http.StatusBadRequest, "FileTooLarge")
		return
	}
	doc, err := kb.AddDocumentFromReader(collectionID, path.Base(inner), io.LimitReader(stream, maxVirtualKBEntryBytes))
	if err != nil {
		writeKBError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, doc)
}
