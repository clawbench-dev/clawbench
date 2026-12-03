package dingtalk

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"clawbench/internal/model"
)

// TestMain pins the push locale to Chinese, the production default
// (model.DefaultLanguage).
//
// The push strings are localized through common.T -> i18n.LocalizerForLocale(
// model.Language). In a bare test binary model.Language is the zero value "",
// which the localizer resolves to English — so every assertion on the Chinese
// wording would fail even though production (which sets model.Language from
// config, defaulting to zh) renders Chinese. Pinning it here keeps the tests
// asserting the same output the default deployment produces.
//
// It also points every outbound DingTalk API URL at a local stub that always
// fails. Best-effort paths (the received-emotion ack, media download, card
// calls) fire from handlers that many tests do not stub individually; without
// this they would reach api.dingtalk.com and make results depend on network
// state. Tests that exercise a success path override the URL vars themselves
// and restore the stub on cleanup.
func TestMain(m *testing.M) {
	model.Language = model.DefaultLanguage

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"errcode":1,"errmsg":"test stub: no network"}`))
	}))
	dingtalkTokenURL = srv.URL
	dingtalkRobotSendURL = srv.URL
	dingtalkGroupSendURL = srv.URL
	dingtalkMediaUploadURL = srv.URL
	dingtalkMessageFileURL = srv.URL
	dingtalkCardCreateURL = srv.URL + "/card/createAndDeliver"
	dingtalkCardUpdateURL = srv.URL + "/card/instances"
	dingtalkCardStreamURL = srv.URL + "/card/streaming"
	dingtalkEmotionReplyURL = srv.URL + "/emotion/reply"

	code := m.Run()
	srv.Close()
	os.Exit(code)
}
