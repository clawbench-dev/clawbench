package common

import (
	"context"
	"errors"
	"strings"
	"testing"

	"clawbench/internal/model"
)

func TestDownloadBatch_CountsSuccessAndFailure(t *testing.T) {
	items := []string{"ok-1", "bad", "ok-2"}
	entries, out := DownloadBatch(context.Background(), "test", items, "/p",
		func(_ context.Context, item, _ string) (model.FileEntry, error) {
			if item == "bad" {
				return model.FileEntry{}, errors.New("boom")
			}
			return model.FileEntry{Path: item}, nil
		})

	if out.Sent != 2 || out.Failed != 1 {
		t.Fatalf("outcome = sent %d failed %d, want 2/1", out.Sent, out.Failed)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want only the two that downloaded", len(entries))
	}
	if out.TooLarge || out.Truncated {
		t.Errorf("neither flag should be set: %+v", out)
	}
}

// One oversize file must be reported as the size-limit case, which is the only
// variant whose message names the configured cap and helps the user.
func TestDownloadBatch_MarksTooLarge(t *testing.T) {
	_, out := DownloadBatch(context.Background(), "test", []string{"big"}, "/p",
		func(context.Context, string, string) (model.FileEntry, error) {
			return model.FileEntry{}, ErrAttachmentTooLarge
		})

	if !out.TooLarge || out.Failed != 1 {
		t.Fatalf("outcome = %+v, want TooLarge with one failure", out)
	}
	if got := DownloadFailureText(out); !strings.Contains(got, "MB") {
		t.Errorf("size failure text should name the cap, got %q", got)
	}
}

func TestDownloadBatch_TruncatesAtCap(t *testing.T) {
	var seen int
	items := make([]string, AttachmentMaxFiles()+3)
	_, out := DownloadBatch(context.Background(), "test", items, "/p",
		func(context.Context, string, string) (model.FileEntry, error) {
			seen++
			return model.FileEntry{}, nil
		})

	if !out.Truncated {
		t.Fatal("exceeding the per-message cap must set Truncated")
	}
	if seen != AttachmentMaxFiles() {
		t.Fatalf("downloaded %d items, want the cap %d", seen, AttachmentMaxFiles())
	}
}

func TestDownloadFailureText_PlainVSMultiple(t *testing.T) {
	if got := DownloadFailureText(BatchOutcome{Failed: 1}); got != T("PushFileDownloadFailed") {
		t.Errorf("single failure = %q, want the singular text", got)
	}
	got := DownloadFailureText(BatchOutcome{Failed: 3})
	if !strings.Contains(got, "3") {
		t.Errorf("multiple failures should name the count, got %q", got)
	}
}

// A receipt must name the project and the session: it is how the user confirms
// the message went where they meant, and the project is what tells two
// similarly named sessions apart.
func TestBuildSentReply_NamesProjectAndSession(t *testing.T) {
	notes := []string{T("PushFilesCount", map[string]any{TemplateCount: 2})}
	got := BuildSentReply("sess-id", "My Session", "/home/me/projects/clawbench", notes, true)

	if got.Title != T(SentTitleKey) {
		t.Errorf("title = %q, want the shared sent title", got.Title)
	}
	for _, want := range []string{"My Session", "clawbench", "（共 2 个文件）"} {
		if !strings.Contains(got.Body, want) {
			t.Errorf("receipt is missing %q:\n%s", want, got.Body)
		}
	}
	if strings.Contains(got.Body, "/home/me/projects/") {
		t.Errorf("a full path must not be printed:\n%s", got.Body)
	}
}

// A session with no project still gets a readable receipt rather than a blank.
func TestBuildSentReply_NoProject(t *testing.T) {
	got := BuildSentReply("sess-id", "My Session", "", nil, false)
	if !strings.Contains(got.Body, T("PushNoProjectName")) {
		t.Errorf("receipt should name the missing project: %q", got.Body)
	}
	if !strings.Contains(got.Body, "My Session") {
		t.Errorf("receipt should still name the session: %q", got.Body)
	}
}

// An attachment receipt and a plain-message receipt must share one title, or
// the user has to re-read the heading to learn the same thing.
func TestSentReply_TitleIsShared(t *testing.T) {
	attachment := BuildSentReply("s", "T", "/p/x", []string{"note"}, true)
	plain := BuildSentReply("s", "T", "/p/x", nil, true)
	if attachment.Title != plain.Title {
		t.Fatalf("attachment title %q != plain title %q", attachment.Title, plain.Title)
	}
	if attachment.Title != T("PushMessageSent") {
		t.Fatalf("title = %q, want the message-sent wording", attachment.Title)
	}
}

// The project and the session are the two facts a user checks, so they are
// bolded where the channel renders Markdown — and left as plain words where it
// does not, because WeChat would print the asterisks literally.
func TestBuildSentReply_MarksProjectAndSession(t *testing.T) {
	md := BuildSentReply("s", "My Session", "/p/clawbench", nil, true)
	if !strings.Contains(md.Body, "**clawbench**") {
		t.Errorf("markdown receipt should bold the project: %q", md.Body)
	}
	if !strings.Contains(md.Body, "**My Session**") {
		t.Errorf("markdown receipt should bold the session: %q", md.Body)
	}

	plain := BuildSentReply("s", "My Session", "/p/clawbench", nil, false)
	if strings.Contains(plain.Body, "**") {
		t.Errorf("plain receipt must not contain asterisks: %q", plain.Body)
	}
	for _, want := range []string{"clawbench", "My Session"} {
		if !strings.Contains(plain.Body, want) {
			t.Errorf("plain receipt is missing %q: %q", want, plain.Body)
		}
	}
}
