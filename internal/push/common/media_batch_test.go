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

// The success reply must mention a partial failure, otherwise the user believes
// the whole message arrived and never re-sends the missing file.
func TestAttachmentSentText_NotesPartialAndTruncated(t *testing.T) {
	got := AttachmentSentText("sess-id", "My Session", 2, BatchOutcome{
		Sent: 2, Failed: 1, Truncated: true,
	})
	if !strings.Contains(got, "My Session") {
		t.Errorf("reply should name the session: %q", got)
	}
	if !strings.Contains(got, T("PushPartialDownloadFailed", map[string]any{TemplateCount: 1})) {
		t.Errorf("reply should report the partial failure: %q", got)
	}
	if !strings.Contains(got, "1") {
		t.Errorf("reply should report the failed count: %q", got)
	}
}
