package common

import (
	"testing"

	"clawbench/internal/model"
)

// The web-online suppression is ON by default (zero value) and lifted only by
// the explicit push_when_client_online switch. Every IM channel delegates to
// this helper, so one test pins the behaviour for all of them.
func TestSuppressWhenClientOnline(t *testing.T) {
	orig := model.ConfigInstance.PushWhenClientOnline
	defer func() { model.ConfigInstance.PushWhenClientOnline = orig }()

	model.ConfigInstance.PushWhenClientOnline = false
	if !SuppressWhenClientOnline() {
		t.Fatal("default (zero value) must keep the web-online suppression active")
	}

	model.ConfigInstance.PushWhenClientOnline = true
	if SuppressWhenClientOnline() {
		t.Fatal("push_when_client_online=true must lift the web-online suppression")
	}
}
