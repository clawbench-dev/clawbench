package handler

import (
	"net/http"

	"clawbench/internal/market"
)

// ServeMarketUpdates handles GET /api/markets/updates.
//
// Only ledger rows whose source still exists and is enabled are checked; the
// whole call is time-boxed inside market.CheckUpdates, and a slow or broken
// source is skipped rather than failing the response.
func ServeMarketUpdates(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	updates := market.CheckUpdates()
	if updates == nil {
		updates = []market.Update{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"updates": updates})
}

// ServeMarketUpdate handles POST /api/markets/{kind}/update: re-install one
// ledger row with replace semantics.
//
// Apps go through the same download/verify/stage/commit path as install,
// because the commit needs the app host.
func ServeMarketUpdate(w http.ResponseWriter, r *http.Request, kind string) {
	if !requireMarketKind(w, kind) {
		return
	}
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		LocalKey string `json:"local_key"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.LocalKey == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{strReqError: "local_key is required"})
		return
	}
	req, err := market.UpdateRequestFor(kind, body.LocalKey)
	if err != nil {
		writeMarketError(w, err)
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
