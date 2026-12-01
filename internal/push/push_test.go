package push

import "testing"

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
