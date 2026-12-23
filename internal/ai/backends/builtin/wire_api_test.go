package builtin

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"clawbench/internal/model"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wireServer answers on any path with a completed Responses stream and records
// the path it was asked for.
func wireServer(t *testing.T, paths chan<- string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case paths <- r.URL.Path:
		default:
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"id\":\"r\",\"model\":\"m\",\"status\":\"completed\",\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestBuildClient_FollowsTheProvidersWireAPI pins that a provider set to the
// Responses API is called on /v1/responses and one set to chat on
// /v1/chat/completions. A Codex-oriented gateway serves ONLY the former and
// 404s the latter, so ignoring the setting makes every turn fail with nothing
// in the UI pointing at the cause.
func TestBuildClient_FollowsTheProvidersWireAPI(t *testing.T) {
	for _, tc := range []struct {
		wireAPI string
		want    string
	}{
		{model.ProviderWireResponses, "/v1/responses"},
		{model.ProviderWireChat, "/v1/chat/completions"},
	} {
		t.Run(tc.wireAPI, func(t *testing.T) {
			paths := make(chan string, 1)
			srv := wireServer(t, paths)

			model.ReplaceProviders([]*model.Provider{{
				ID: 1, Name: "W", Protocol: model.ProviderProtocolOpenAI,
				WireAPI: tc.wireAPI, BaseURL: srv.URL, APIKey: "k",
				Models: []string{"m"}, DefaultModel: "m",
			}})
			t.Cleanup(func() { model.ReplaceProviders(nil) })

			bound := int64(1)
			agent := &model.Agent{
				ID: "builtin-wire-api", Backend: BackendID, BuiltinBackend: true,
				ProviderID: &bound, PreferredModel: "m",
			}
			client, _, err := buildClient(agent, "", "")
			require.NoError(t, err)
			drain(t, client)

			select {
			case got := <-paths:
				assert.Equal(t, tc.want, got)
			default:
				t.Fatal("the provider was never called")
			}
		})
	}
}
