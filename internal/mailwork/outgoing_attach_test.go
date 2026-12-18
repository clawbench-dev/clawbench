package mailwork

import (
	"os"
	"path/filepath"
	"testing"
)

// TestReadOutgoingAttachmentRejectsDirectoryAndOversize moved here with
// readOutgoingAttachment: the check is a mailwork concern (what the composer
// will accept as an attachment), and the function it drives is unexported.

func TestReadOutgoingAttachmentRejectsDirectoryAndOversize(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := readOutgoingAttachment(MailOutgoingAttachment{Filename: "dir", Path: dir}); err == nil {
		t.Fatal("a directory is not an attachment")
	}

	big := filepath.Join(dir, "big.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(mailMaxAttachmentBytes + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if _, _, err := readOutgoingAttachment(MailOutgoingAttachment{Filename: "big.bin", Path: big}); err == nil {
		t.Fatal("an oversized attachment must be rejected")
	}

	small := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(small, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	data, name, err := readOutgoingAttachment(MailOutgoingAttachment{Path: small})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != "hi" {
		t.Fatalf("data = %q", data)
	}
	// An empty display name falls back to the file's base name.
	if name != "note.txt" {
		t.Fatalf("name = %q", name)
	}
}
