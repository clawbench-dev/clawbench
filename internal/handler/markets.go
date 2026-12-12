//nolint:goconst // JSON 字段名是领域字符串，不是配置常量
package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"

	"clawbench/internal/market"
)

// /api/markets 是 MCP / 技能 / 应用三个市场的目录层：源管理、浏览、详情、安装。
//
// 安装落在原有的位置（mcp.servers 配置 / skills 目录 / apps 目录），market
// 包负责协议和写入，这里只做参数解析、状态码映射，以及应用落位那一步——
// StageArchive → 停旧进程 → Commit 需要 appHost 这个包内全局。

// jsonKeySource is the wire key shared by the source create/update responses.
const jsonKeySource = "source"

// ServeMarkets handles GET /api/markets.
func ServeMarkets(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	writeJSON(w, http.StatusOK, market.AllSources())
}

// ServeMarketSources handles POST /api/markets/{kind}/sources and
// GET /api/markets/{kind}/sources (same list shape as /api/markets, one kind).
func ServeMarketSources(w http.ResponseWriter, r *http.Request, kind string) {
	if !requireMarketKind(w, kind) {
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"sources": market.Sources(kind)})
	case http.MethodPost:
		var req market.NewSourceRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		src, err := market.AddSource(kind, req)
		if err != nil {
			writeMarketError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{jsonKeySource: publicSource(kind, src.ID)})
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeMarketSource handles PATCH and DELETE /api/markets/{kind}/sources/{id}.
func ServeMarketSource(w http.ResponseWriter, r *http.Request, kind, id string) {
	if !requireMarketKind(w, kind) {
		return
	}
	switch r.Method {
	case http.MethodPatch:
		var req market.UpdateSourceRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		src, err := market.UpdateSource(kind, id, req)
		if err != nil {
			writeMarketError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{jsonKeySource: src})
	case http.MethodDelete:
		if err := market.DeleteSource(kind, id); err != nil {
			writeMarketError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeLocalizedErrorf(w, r, http.StatusMethodNotAllowed, "MethodNotAllowed")
	}
}

// ServeMarketItems handles GET /api/markets/{kind}/items.
func ServeMarketItems(w http.ResponseWriter, r *http.Request, kind string) {
	if !requireMarketKind(w, kind) {
		return
	}
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	q := r.URL.Query()
	limit := 50
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: "limit must be a positive integer"})
			return
		}
		limit = n
	}
	source := q.Get("source")
	if source == "" {
		source = "all"
	}
	res, err := market.List(kind, source, market.Cursor{Query: q.Get("q"), After: q.Get("cursor")}, limit)
	if err != nil {
		writeMarketError(w, err)
		return
	}
	if res.Items == nil {
		res.Items = []market.Item{}
	}
	writeJSON(w, http.StatusOK, res)
}

// ServeMarketItem handles GET /api/markets/{kind}/item.
func ServeMarketItem(w http.ResponseWriter, r *http.Request, kind string) {
	if !requireMarketKind(w, kind) {
		return
	}
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	q := r.URL.Query()
	d, err := market.GetDetail(kind, q.Get("source"), q.Get("id"))
	if err != nil {
		writeMarketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// ServeMarketInstall handles POST /api/markets/{kind}/install.
func ServeMarketInstall(w http.ResponseWriter, r *http.Request, kind string) {
	if !requireMarketKind(w, kind) {
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req market.InstallRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.SourceID == "" || req.ID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: "source_id and id are required"})
		return
	}
	if kind == market.KindApps {
		installMarketApp(w, r, req)
		return
	}
	res, err := market.Install(kind, req)
	if err != nil {
		writeMarketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// installMarketApp downloads + verifies the package, then stages and commits
// it in the app host. The order matches the upload path: stop the running copy
// BEFORE swapping the directory.
//
// The ledger row is written ONLY after a successful commit: a failed install
// must not leave a "this came from source X" record behind, or the update check
// would keep offering to update something that was never installed.
func installMarketApp(w http.ResponseWriter, r *http.Request, req market.InstallRequest) {
	if appHost == nil || appHost.Registry == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{strReqError: "app hosting is not enabled"})
		return
	}
	path, entry, src, err := market.InstallApp(req)
	if err != nil {
		writeMarketError(w, err)
		return
	}
	defer func() { _ = os.Remove(path) }()

	staged, err := appHost.Registry.StageArchive(path)
	if err != nil {
		writeInstallError(w, err)
		return
	}
	defer staged.Cleanup()

	name, replaced, err := commitApp(r.Context(), staged)
	if err != nil {
		var syncErr *agentSyncErr
		if errors.As(err, &syncErr) && staged.Replaced {
			// Upgrade with failed agent sync: the app IS installed (new
			// directory in place), so the market response is a success with a
			// warning rather than a silent no-op.
			slog.Warn("market app upgrade: agents were not synced", "app", staged.ID, "error", syncErr.err)
			market.RecordAppInstall(src, entry)
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":               true,
				"name":             name,
				"version":          entry.Version,
				"replaced":         true,
				"agent_sync_error": syncErr.err.Error(),
			})
			return
		}
		if isNewInstallAgentSync(err) {
			writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: err.Error()})
			return
		}
		writeInstallError(w, err)
		return
	}
	market.RecordAppInstall(src, entry)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"name":     name,
		"version":  entry.Version,
		"replaced": replaced,
	})
}

// writeMarketError maps a market error to a status code. The message names
// the source and the step, and the client shows it verbatim.
func writeMarketError(w http.ResponseWriter, err error) {
	var me *market.Error
	if errors.As(err, &me) {
		body := map[string]any{strReqError: me.Error()}
		if me.SuggestedName != "" {
			body["suggested_name"] = me.SuggestedName
		}
		writeJSON(w, marketStatus(me.Kind), body)
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]string{strReqError: err.Error()})
}

func marketStatus(kind market.ErrorKind) int {
	switch kind {
	case market.ErrNotFound:
		return http.StatusNotFound
	case market.ErrConflict:
		return http.StatusConflict
	case market.ErrUnsupported, market.ErrRuntime, market.ErrVerify, market.ErrConfig:
		return http.StatusBadRequest
	case market.ErrSource, market.ErrLocal:
		return http.StatusBadGateway
	default:
		return http.StatusInternalServerError
	}
}

// requireMarketKind rejects an unknown kind with 404 (the path names it).
func requireMarketKind(w http.ResponseWriter, kind string) bool {
	if !market.ValidKind(kind) {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: "unknown market kind: " + kind})
		return false
	}
	return true
}

// publicSource renders one just-written source (token never echoed back).
func publicSource(kind, id string) market.Source {
	for _, s := range market.Sources(kind) {
		if s.ID == id {
			return s
		}
	}
	return market.Source{ID: id}
}

// ServeMarketPrefix routes /api/markets/{kind}/... to the per-operation
// handlers. Parsing happens here rather than with ServeMux wildcards because
// the API also has a flat /api/markets/updates route.
//
//	{kind}/sources              GET list, POST add
//	{kind}/sources/{id}         PATCH edit, DELETE remove
//	{kind}/items                GET list (source=all aggregates)
//	{kind}/item                 GET detail (?source=&id=)
//	{kind}/install              POST install
//	{kind}/update               POST re-install from the ledger
func ServeMarketPrefix(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/markets/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) < 2 || parts[0] == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: "not found"})
		return
	}
	kind := parts[0]
	switch {
	case parts[1] == "sources" && len(parts) == 2:
		ServeMarketSources(w, r, kind)
	case parts[1] == "sources" && len(parts) == 3:
		ServeMarketSource(w, r, kind, parts[2])
	case parts[1] == "items" && len(parts) == 2:
		ServeMarketItems(w, r, kind)
	case parts[1] == "item" && len(parts) == 2:
		ServeMarketItem(w, r, kind)
	case parts[1] == "install" && len(parts) == 2:
		ServeMarketInstall(w, r, kind)
	case parts[1] == "update" && len(parts) == 2:
		ServeMarketUpdate(w, r, kind)
	default:
		writeJSON(w, http.StatusNotFound, map[string]string{strReqError: "not found"})
	}
}
