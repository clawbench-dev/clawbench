package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"testing"

	"clawbench/internal/market"
	"clawbench/internal/store"
)

// openMarketLedgerDB opens the test DB and creates the ledger table, the same
// shape internal/db creates. It mirrors the fixture in markets_test.go.
func openMarketLedgerDB(t *testing.T, dataDir string) {
	t.Helper()
	restore := store.SnapshotDBForTest()
	t.Cleanup(restore)
	t.Cleanup(func() { store.Close() })
	if err := store.Open(filepath.Join(dataDir, "ClawBench.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.WriteExec(`CREATE TABLE IF NOT EXISTS market_installs (
		kind TEXT NOT NULL, local_key TEXT NOT NULL, source_id TEXT NOT NULL, item_id TEXT NOT NULL,
		version TEXT NOT NULL DEFAULT '', hash TEXT NOT NULL DEFAULT '',
		installed_at INTEGER NOT NULL, checked_at INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (kind, local_key))`); err != nil {
		t.Fatal(err)
	}
}

func TestMarketStatusMapping(t *testing.T) {
	cases := map[market.ErrorKind]int{
		market.ErrNotFound:    http.StatusNotFound,
		market.ErrConflict:    http.StatusConflict,
		market.ErrUnsupported: http.StatusBadRequest,
		market.ErrRuntime:     http.StatusBadRequest,
		market.ErrVerify:      http.StatusBadRequest,
		market.ErrConfig:      http.StatusBadRequest,
		market.ErrSource:      http.StatusBadGateway,
		market.ErrLocal:       http.StatusBadGateway,
		market.ErrorKind(999): http.StatusInternalServerError,
	}
	for kind, want := range cases {
		if got := marketStatus(kind); got != want {
			t.Fatalf("marketStatus(%d) = %d, want %d", kind, got, want)
		}
	}
}

func TestWriteMarketErrorFallsBackTo500(t *testing.T) {
	w := callHandler(func(w http.ResponseWriter, r *http.Request) {
		writeMarketError(w, errors.New("plain failure"))
	}, newRequest(t, http.MethodGet, "/x", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestPublicSourceUnknownID(t *testing.T) {
	marketHandlerEnv(t)
	if got := publicSource("mcp", "missing"); got.ID != "missing" {
		t.Fatalf("fallback source = %+v", got)
	}
}

func TestMarketHandlersRejectBadRequests(t *testing.T) {
	marketHandlerEnv(t)

	t.Run("markets method", func(t *testing.T) {
		w := callHandler(ServeMarkets, newRequest(t, http.MethodPost, "/api/markets", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("unknown kind", func(t *testing.T) {
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketSources(w, r, "nope")
		}, newRequest(t, http.MethodGet, "/api/markets/nope/sources", nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("sources bad json", func(t *testing.T) {
		req := newRequest(t, http.MethodPost, "/api/markets/mcp/sources", nil)
		req.Header.Set("Content-Type", "application/json")
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketSources(w, r, "mcp")
		}, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
		}
	})
	t.Run("sources wrong method", func(t *testing.T) {
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketSources(w, r, "mcp")
		}, newRequest(t, http.MethodPut, "/api/markets/mcp/sources", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("source patch bad json", func(t *testing.T) {
		req := newRequest(t, http.MethodPatch, "/api/markets/mcp/sources/official", nil)
		req.Header.Set("Content-Type", "application/json")
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketSource(w, r, "mcp", "official")
		}, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("source patch unknown id", func(t *testing.T) {
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketSource(w, r, "mcp", "missing")
		}, newRequest(t, http.MethodPatch, "/api/markets/mcp/sources/missing", map[string]any{"name": "x"}))
		if w.Code < 400 {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("source wrong method", func(t *testing.T) {
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketSource(w, r, "mcp", "official")
		}, newRequest(t, http.MethodPut, "/api/markets/mcp/sources/official", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("items wrong method", func(t *testing.T) {
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketItems(w, r, "mcp")
		}, newRequest(t, http.MethodPost, "/api/markets/mcp/items", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("items bad limit", func(t *testing.T) {
		for _, raw := range []string{"abc", "0", "-3"} {
			w := callHandler(func(w http.ResponseWriter, r *http.Request) {
				ServeMarketItems(w, r, "mcp")
			}, newRequest(t, http.MethodGet, "/api/markets/mcp/items?limit="+raw, nil))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("limit=%s status = %d", raw, w.Code)
			}
		}
	})
	t.Run("items unknown source", func(t *testing.T) {
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketItems(w, r, "mcp")
		}, newRequest(t, http.MethodGet, "/api/markets/mcp/items?source=missing", nil))
		if w.Code < 400 {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("item missing id", func(t *testing.T) {
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketItem(w, r, "mcp")
		}, newRequest(t, http.MethodGet, "/api/markets/mcp/item", nil))
		if w.Code < 400 {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("item wrong method", func(t *testing.T) {
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketItem(w, r, "mcp")
		}, newRequest(t, http.MethodPost, "/api/markets/mcp/item", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("install wrong method", func(t *testing.T) {
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketInstall(w, r, "mcp")
		}, newRequest(t, http.MethodGet, "/api/markets/mcp/install", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("install missing fields", func(t *testing.T) {
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketInstall(w, r, "mcp")
		}, newRequest(t, http.MethodPost, "/api/markets/mcp/install", map[string]any{}))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("install bad json", func(t *testing.T) {
		req := newRequest(t, http.MethodPost, "/api/markets/mcp/install", nil)
		req.Header.Set("Content-Type", "application/json")
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketInstall(w, r, "mcp")
		}, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("prefix short path", func(t *testing.T) {
		w := callHandler(ServeMarketPrefix, newRequest(t, http.MethodGet, "/api/markets/mcp", nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("prefix unknown subpath", func(t *testing.T) {
		w := callHandler(ServeMarketPrefix, newRequest(t, http.MethodGet, "/api/markets/mcp/bogus", nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d", w.Code)
		}
	})
}

func TestServeMarketUpdateValidation(t *testing.T) {
	marketHandlerEnv(t)

	t.Run("unknown kind", func(t *testing.T) {
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketUpdate(w, r, "nope")
		}, newRequest(t, http.MethodPost, "/api/markets/nope/update", nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("wrong method", func(t *testing.T) {
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketUpdate(w, r, "mcp")
		}, newRequest(t, http.MethodGet, "/api/markets/mcp/update", nil))
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("missing local_key", func(t *testing.T) {
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketUpdate(w, r, "mcp")
		}, newRequest(t, http.MethodPost, "/api/markets/mcp/update", map[string]any{}))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", w.Code)
		}
	})
	t.Run("bad json", func(t *testing.T) {
		req := newRequest(t, http.MethodPost, "/api/markets/mcp/update", nil)
		req.Header.Set("Content-Type", "application/json")
		w := callHandler(func(w http.ResponseWriter, r *http.Request) {
			ServeMarketUpdate(w, r, "mcp")
		}, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", w.Code)
		}
	})
}

// TestServeMarketUpdateLedger covers the ledger-driven update path: a row whose
// source is gone is a 404, and an app row with no app host is a 503.
func TestServeMarketUpdateLedger(t *testing.T) {
	dataDir := marketHandlerEnv(t)
	openMarketLedgerDB(t, dataDir)

	if _, err := store.WriteExec(`INSERT INTO market_installs
		(kind, local_key, source_id, item_id, installed_at) VALUES
		('mcp', 'gone-row', 'gone-source', 'io.x/y', 0)`); err != nil {
		t.Fatal(err)
	}

	w := callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketUpdate(w, r, "mcp")
	}, newRequest(t, http.MethodPost, "/api/markets/mcp/update", map[string]any{"local_key": "gone-row"}))
	if w.Code != http.StatusNotFound {
		t.Fatalf("gone source = %d %s", w.Code, w.Body.String())
	}

	// An app row whose source exists but whose install needs the app host.
	created := callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketSources(w, r, "apps")
	}, newRequest(t, http.MethodPost, "/api/markets/apps/sources",
		map[string]any{"name": "internal", "type": "clawbench-app-index", "url": "https://example.com/index.json"}))
	if created.Code != http.StatusCreated {
		t.Fatalf("add app source = %d %s", created.Code, created.Body.String())
	}
	var src struct {
		Source struct {
			ID string `json:"id"`
		} `json:"source"`
	}
	_ = json.Unmarshal(created.Body.Bytes(), &src)
	if _, err := store.WriteExec(`INSERT INTO market_installs
		(kind, local_key, source_id, item_id, installed_at) VALUES ('apps', 'hello2', ?, 'hello', 0)`, src.Source.ID); err != nil {
		t.Fatal(err)
	}
	SetAppHost(nil)
	w = callHandler(func(w http.ResponseWriter, r *http.Request) {
		ServeMarketUpdate(w, r, "apps")
	}, newRequest(t, http.MethodPost, "/api/markets/apps/update", map[string]any{"local_key": "hello2"}))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("app update without host = %d %s", w.Code, w.Body.String())
	}
}
