package common

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clawbench/internal/model"
)

// withTempDataDir points model.DataDir at a temp dir so SetPushAlways's
// cfgwrite.Patch writes into a throwaway config.yaml.
func withTempDataDir(t *testing.T) {
	t.Helper()
	orig := model.DataDir
	model.DataDir = t.TempDir()
	t.Cleanup(func() { model.DataDir = orig })
}

func TestClassifyIncoming_PushCommand(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		wantArg string
	}{
		{"bare shows status", "/push", ""},
		{"on", "/push on", "on"},
		{"off", "/push off", "off"},
		{"padded", "  /push   off  ", "off"},
		{"bad value passed through", "/push maybe", "maybe"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ClassifyIncoming(tt.text, "s1")
			if got.Kind != RoutePushAlways {
				t.Fatalf("Kind = %v, want RoutePushAlways", got.Kind)
			}
			if got.Arg != tt.wantArg {
				t.Errorf("Arg = %q, want %q", got.Arg, tt.wantArg)
			}
			if got.Message != "" {
				t.Errorf("Message = %q, want empty (a command never goes to the AI)", got.Message)
			}
			if !got.Kind.IsCommand() || got.Kind.CommandWord() != SessionPushCommand {
				t.Errorf("RoutePushAlways must be a /push command")
			}
		})
	}
	// A command needs no session: it must work before any target is picked.
	if got := ClassifyIncoming("/push on", ""); got.Kind != RoutePushAlways {
		t.Errorf("/push with no sticky session = %v, want RoutePushAlways", got.Kind)
	}
	// Only the exact word is a command.
	if got := ClassifyIncoming("/pushy", "s1"); got.Kind != RouteToSession {
		t.Errorf("/pushy must stay plain text, got %v", got.Kind)
	}
}

func TestRunnerPush_ShowsStatus(t *testing.T) {
	orig := model.ConfigInstance.PushAlways
	model.ConfigInstance.PushAlways = true
	t.Cleanup(func() { model.ConfigInstance.PushAlways = orig })

	h := &recordingHost{scope: "chat"}
	newRunnerForTest(h, nil).Handle(context.Background(), Route{Kind: RoutePushAlways})

	if len(h.sent) != 1 {
		t.Fatalf("replies = %d, want 1", len(h.sent))
	}
	if h.sent[0].title != T("PushAlwaysTitle") {
		t.Errorf("title = %q", h.sent[0].title)
	}
	if !strings.Contains(h.sent[0].body, T("PushAlwaysOn")) {
		t.Errorf("body %q must say the switch is on", h.sent[0].body)
	}
}

func TestRunnerPush_OnOffPersists(t *testing.T) {
	withTempDataDir(t)
	orig := model.ConfigInstance.PushAlways
	model.ConfigInstance.PushAlways = false
	t.Cleanup(func() { model.ConfigInstance.PushAlways = orig })

	for _, tc := range []struct {
		arg  string
		want bool
	}{{"on", true}, {"off", false}, {"ON", true}, {"Off", false}} {
		h := &recordingHost{scope: "chat"}
		newRunnerForTest(h, nil).Handle(context.Background(), Route{Kind: RoutePushAlways, Arg: tc.arg})
		if len(h.sent) != 1 {
			t.Fatalf("/push %s replies = %d, want 1", tc.arg, len(h.sent))
		}
		if got := model.ConfigInstance.PushAlways; got != tc.want {
			t.Errorf("/push %s left PushAlways = %v, want %v", tc.arg, got, tc.want)
		}
		raw, err := os.ReadFile(filepath.Join(model.DataDir, "config", "config.yaml"))
		if err != nil {
			t.Fatalf("config.yaml was not written: %v", err)
		}
		wantLine := "push_always: " + map[bool]string{true: "true", false: "false"}[tc.want]
		if !strings.Contains(string(raw), wantLine) {
			t.Errorf("config.yaml must contain %q, got:\n%s", wantLine, raw)
		}
	}
}

func TestRunnerPush_RejectsUnknownArgument(t *testing.T) {
	orig := model.ConfigInstance.PushAlways
	model.ConfigInstance.PushAlways = false
	t.Cleanup(func() { model.ConfigInstance.PushAlways = orig })

	h := &recordingHost{scope: "chat"}
	newRunnerForTest(h, nil).Handle(context.Background(), Route{Kind: RoutePushAlways, Arg: "maybe"})

	if len(h.sent) != 0 || len(h.texts) != 1 {
		t.Fatalf("a bad argument must be answered with the usage line (sent=%d texts=%d)", len(h.sent), len(h.texts))
	}
	if h.texts[0] != T("PushAlwaysUsage") {
		t.Errorf("reply = %q, want the usage line", h.texts[0])
	}
	if model.ConfigInstance.PushAlways {
		t.Error("a bad argument must not change the switch")
	}
}

func TestSetPushAlways_RollsBackWhenWriteFails(t *testing.T) {
	// A regular file where the data dir should be makes MkdirAll fail, so
	// cfgwrite.Patch cannot persist the value.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	origDir := model.DataDir
	model.DataDir = blocker
	t.Cleanup(func() { model.DataDir = origDir })

	orig := model.ConfigInstance.PushAlways
	model.ConfigInstance.PushAlways = false
	t.Cleanup(func() { model.ConfigInstance.PushAlways = orig })

	if err := SetPushAlways(true); err == nil {
		t.Fatal("expected an error when config.yaml cannot be written")
	}
	if model.ConfigInstance.PushAlways {
		t.Error("a failed write must roll the in-memory value back to false")
	}

	h := &recordingHost{scope: "chat"}
	newRunnerForTest(h, nil).Handle(context.Background(), Route{Kind: RoutePushAlways, Arg: "on"})
	if len(h.texts) != 1 || h.texts[0] != T("PushAlwaysSaveFailed") {
		t.Errorf("reply = %v, want the save-failed notice", h.texts)
	}
}
