package tools

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// An integration param that names a file by path (Gmail MCP's
// attachments[].path) reads it through the chat's daemon: a relative path
// against the chat's workspace, raw bytes, the base name and its type.
func TestIntegrationFilesReadThroughTheDaemon(t *testing.T) {
	pdf := []byte("%PDF-1.7\n\xff\xfe not utf-8")
	d := &fileDaemon{
		files: map[string][]byte{"/home/workspace/worktrees/chat-1/out/report.pdf": pdf, "/tmp/abs.png": []byte("png")},
		dirs:  map[string]bool{"/home/workspace/worktrees/chat-1/out": true},
	}
	tc := createTestContext(t, t.Name())
	tc.Project = &rctx.Project{Checkout: "/home/workspace/worktrees/chat-1"}
	files := integrationFiles(tc.WithDaemon(d))
	if files == nil {
		t.Fatal("a chat with a daemon must have files")
	}
	ctx := context.Background()

	f, err := files.Read(ctx, " out/report.pdf ", 1<<20)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !bytes.Equal(f.Content, pdf) || f.Filename != "report.pdf" || f.MimeType != "application/pdf" {
		t.Fatalf("got %q %q %q", f.Filename, f.MimeType, f.Content)
	}
	if f, err = files.Read(ctx, "/tmp/abs.png", 0); err != nil || f.MimeType != "image/png" {
		t.Fatalf("an absolute path is read as given: %v %v", f, err)
	}

	for path, want := range map[string]error{
		"out/missing.pdf": httpaction.ErrFileNotFound,
		"out":             httpaction.ErrFileNotFound, // a directory
	} {
		if _, err := files.Read(ctx, path, 1<<20); !errors.Is(err, want) {
			t.Errorf("Read(%q) = %v, want %v", path, err, want)
		}
	}
	reads := len(d.reads)
	if _, err := files.Read(ctx, "out/report.pdf", 4); !errors.Is(err, httpaction.ErrAttachmentTooLarge) {
		t.Errorf("over the cap: %v", err)
	}
	if len(d.reads) != reads {
		t.Error("an oversized file is refused from its stat, before any bytes move")
	}
}

func TestIntegrationFilesNeedADaemon(t *testing.T) {
	if integrationFiles(nil) != nil || integrationFiles(createTestContext(t, t.Name())) != nil {
		t.Fatal("no daemon, no files: a path param is then refused")
	}
}
