package userguide

import (
	"os"
	"strings"
	"testing"
)

// pushAddressingDocs are the pages that tell a user how to point an IM message
// at one session. The scope is deliberately this fixed list and not all of
// docs/: "十六进制" and "短 ID" are legitimate words elsewhere (git doc, terminal
// doc, design guide), and a repo-wide scan would fail on them for no reason.
var pushAddressingDocs = []string{
	"DINGTALK_PUSH.md",
	"FEISHU_PUSH.md",
	"WECHAT_PUSH.md",
	"configuration.md",
}

// bannedPushAddressing describes a wording that taught the OLD addressing rule
// and a sample of what it cost.
type bannedPushAddressing struct {
	pattern string
	why     string
}

// The current rule is a row number: /ls numbers every session, and "@3" or
// "/show 3" picks that row. The hex-prefix rule is gone — "@a1b2c3d4 hello"
// parses as no pick at all, so it is delivered verbatim to the sticky session
// with no error. A page that still teaches the old form is worse than no page:
// the user follows it and their message silently lands somewhere else.
var bannedPushAddressingForms = []bannedPushAddressing{
	{"十六进制", "the address is a row number, not a hex prefix"},
	{"短ID", "the address is a row number, not a shortened id"},
	{"短 ID", "the address is a row number, not a shortened id"},
	{"@会话ID", "the address is a row number (@序号), not a session id"},
	{"@a1b2c3d4", "an @ followed by a hex string is not an address and is delivered as text"},
}

// TestPushDocsDoNotTeachDeadAddressing pins the wording of the four pages a
// user actually follows. Without it the next doc written from an older copy
// reintroduces the stale rule, and every future reader who obeys it sends their
// message to the wrong session without seeing an error.
func TestPushDocsDoNotTeachDeadAddressing(t *testing.T) {
	for _, name := range pushAddressingDocs {
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(body)
		for _, form := range bannedPushAddressingForms {
			idx := strings.Index(text, form.pattern)
			if idx < 0 {
				continue
			}
			line := 1 + strings.Count(text[:idx], "\n")
			t.Errorf("%s:%d still says %q — %s", name, line, form.pattern, form.why)
		}
	}
}

// TestPushDocsDoTeachTheRowNumber is the other half of the guard: deleting the
// stale wording must not be "fixed" by deleting the instructions altogether.
// Each page has to spell out both forms the user needs — "@序号 消息" to send one
// message and replying with a row number to make it the default.
func TestPushDocsDoTeachTheRowNumber(t *testing.T) {
	for _, name := range pushAddressingDocs[:3] {
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(body)
		for _, want := range []string{"@序号", "回复序号"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: no longer documents %q", name, want)
			}
		}
	}
}
