package push

import (
	"testing"

	"clawbench/internal/model"
)

// stubChannel builds a channel that records which entry point was used and
// returns the given result. Selection is tested without starting a real
// backend: the table is the seam.
func stubChannel(name string, started, accepted bool, calls *[]string) channel {
	return channel{
		name:    name,
		started: func() bool { return started },
		message: func(_, _ string) bool {
			*calls = append(*calls, name+":message")
			return accepted
		},
		session: func(_, _, _, _, _, _, _ string) bool {
			*calls = append(*calls, name+":session")
			return accepted
		},
		task: func(_, _, _, _, _ string) bool {
			*calls = append(*calls, name+":task")
			return accepted
		},
	}
}

func withChannels(t *testing.T, chans []channel) {
	t.Helper()
	orig := channels
	channels = chans
	t.Cleanup(func() { channels = orig })
}

func TestDispatchUsesTheFirstStartedChannel(t *testing.T) {
	var calls []string
	withChannels(t, []channel{
		stubChannel("off", false, true, &calls),
		stubChannel("on", true, true, &calls),
	})

	if !Message("title", "body") {
		t.Fatal("Message must report the channel's acceptance")
	}
	if !SessionEvent("s1", "completed", "T", "preview", "/p", "", "") {
		t.Fatal("SessionEvent must report the channel's acceptance")
	}
	if !TaskEvent("t1", "completed", "T", "preview", "/p") {
		t.Fatal("TaskEvent must report the channel's acceptance")
	}

	want := []string{"on:message", "on:session", "on:task"}
	if len(calls) != len(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("calls = %v, want %v", calls, want)
		}
	}
}

func TestDispatchWithoutARunningChannel(t *testing.T) {
	var calls []string
	withChannels(t, []channel{stubChannel("off", false, true, &calls)})

	if Message("title", "body") {
		t.Error("Message must fail when no channel is running")
	}
	if SessionEvent("s1", "completed", "T", "preview", "/p", "", "") {
		t.Error("SessionEvent must fail when no channel is running")
	}
	if TaskEvent("t1", "completed", "T", "preview", "/p") {
		t.Error("TaskEvent must fail when no channel is running")
	}
	if len(calls) != 0 {
		t.Errorf("no channel may be called, got %v", calls)
	}
}

// TestDispatchReportsRefusal: a running channel that declines (empty title,
// push_mode off, ...) must surface false, because the caller only drops the
// pending event on success.
func TestDispatchReportsRefusal(t *testing.T) {
	var calls []string
	withChannels(t, []channel{stubChannel("on", true, false, &calls)})

	if Message("title", "body") {
		t.Error("Message must propagate a refusal")
	}
	if SessionEvent("s1", "completed", "T", "preview", "/p", "", "") {
		t.Error("SessionEvent must propagate a refusal")
	}
	if TaskEvent("t1", "completed", "T", "preview", "/p") {
		t.Error("TaskEvent must propagate a refusal")
	}
}

func TestAskQuestionAndFilesDispatch(t *testing.T) {
	var calls []string
	withChannels(t, []channel{{
		name:    "on",
		started: func() bool { return true },
		ask: func(sessionID, sessionTitle string, questions []model.AskQuestionCard) bool {
			calls = append(calls, "ask:"+sessionID)
			return true
		},
		files: func(sessionID, sessionTitle string, paths []string) bool {
			calls = append(calls, "files:"+sessionID)
			return true
		},
	}})

	if !AskQuestion("s1", "T", []model.AskQuestionCard{{Question: "q?"}}) {
		t.Error("AskQuestion must report the channel's acceptance")
	}
	if !SessionFiles("s1", "T", []string{"/tmp/a"}) {
		t.Error("SessionFiles must report the channel's acceptance")
	}
	if len(calls) != 2 || calls[0] != "ask:s1" || calls[1] != "files:s1" {
		t.Fatalf("calls = %v", calls)
	}
}

func TestAskQuestionUnsupportedChannel(t *testing.T) {
	var calls []string
	withChannels(t, []channel{stubChannel("on", true, true, &calls)})

	if AskQuestion("s1", "T", []model.AskQuestionCard{{Question: "q?"}}) {
		t.Error("a channel without ask support must return false")
	}
	if SessionFiles("s1", "T", []string{"/tmp/a"}) {
		t.Error("a channel without file support must return false")
	}
	if len(calls) != 0 {
		t.Fatalf("unsupported entry points must not call the channel, got %v", calls)
	}
}
