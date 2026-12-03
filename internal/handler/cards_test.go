package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestServeCardActValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"missing ids", `{"verb":"dismiss"}`, http.StatusBadRequest},
		{"unsupported verb", `{"sessionId":"s","cardId":"c","action":"a","verb":"approve"}`, http.StatusBadRequest},
		{"no project", `{"sessionId":"s","cardId":"c","action":"a","verb":"dismiss"}`, http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/cards/act", strings.NewReader(c.body))
			req.Header.Set("Content-Type", "application/json")
			ServeCardAct(rec, req)
			if rec.Code != c.want {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, c.want, rec.Body.String())
			}
		})
	}
}

func TestServeCardDecisionsValidation(t *testing.T) {
	rec := httptest.NewRecorder()
	ServeCardDecisions(rec, httptest.NewRequest(http.MethodGet, "/api/cards/decisions", http.NoBody))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing session_id: status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	ServeCardDecisions(rec, httptest.NewRequest(http.MethodGet, "/api/cards/decisions?session_id=s", http.NoBody))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("no project: status = %d", rec.Code)
	}
}
