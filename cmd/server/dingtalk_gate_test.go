package main

import (
	"testing"

	"clawbench/internal/model"
)

// The DingTalk Stream client owns the AppKey's single session. The startup
// gate must honor dingtalk.enabled as a real kill switch, not just push_mode
// — otherwise `enabled: false` in config.yaml looks off but still connects.
func TestDingTalkPushEnabledStartupGate(t *testing.T) {
	base := func() model.Config {
		return model.Config{
			PushMode: "dingtalk",
			DingTalk: model.DingTalkConfig{
				Enabled:   true,
				AppKey:    "key",
				AppSecret: "secret",
			},
		}
	}

	t.Run("explicitly disabled stops the channel", func(t *testing.T) {
		cfg := base()
		cfg.DingTalk.Enabled = false
		if dingtalkPushEnabled(cfg) {
			t.Fatal("enabled=false must gate the Stream client off")
		}
	})

	t.Run("enabled with dingtalk mode and credentials starts", func(t *testing.T) {
		if !dingtalkPushEnabled(base()) {
			t.Fatal("enabled=true with push_mode=dingtalk and credentials must start")
		}
	})

	t.Run("enabled alone cannot override another push mode", func(t *testing.T) {
		cfg := base()
		cfg.PushMode = "feishu"
		if dingtalkPushEnabled(cfg) {
			t.Fatal("push_mode must still select the single active channel")
		}
	})

	t.Run("missing credentials do not start", func(t *testing.T) {
		cfg := base()
		cfg.DingTalk.AppSecret = ""
		if dingtalkPushEnabled(cfg) {
			t.Fatal("missing app_secret must gate the Stream client off")
		}
	})
}
