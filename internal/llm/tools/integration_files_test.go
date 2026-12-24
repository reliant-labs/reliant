package tools

import (
	"bytes"
	"context"
	"errors"
	"strings"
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

func TestIntegrationFilesCreateRefusesCancelledLockWait(t *testing.T) {
	d := &fileDaemon{files: map[string][]byte{}}
	tc := createTestContext(t, t.Name())
	tc.Project = &rctx.Project{Checkout: "/home/workspace/worktrees/chat-1"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tc.Context = ctx
	const path = "/home/workspace/worktrees/chat-1/locked.pdf"
	lock := pathLockFor(path)
	if err := lock.acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer lock.release()

	got, err := integrationFiles(tc.WithDaemon(d)).Create(ctx, "locked.pdf", []byte("ours"))
	if err == nil || !strings.Contains(err.Error(), "Nothing was written") || got != "" {
		t.Fatalf("Create with held lock = %q, %v", got, err)
	}
	if len(d.files) != 0 || len(d.writes) != 0 {
		t.Fatal("a refused lock must not create a file")
	}
}

func TestIntegrationFilesNeedADaemon(t *testing.T) {
	if integrationFiles(nil) != nil || integrationFiles(createTestContext(t, t.Name())) != nil {
		t.Fatal("no daemon, no files: a path param is then refused")
	}
}

// Create writes a new file through the daemon's exclusive create, relative
// to the chat's workspace, and never replaces one: an existing path is
// ErrFileExists with a free name to use instead.
func TestIntegrationFilesCreateNeverReplaces(t *testing.T) {
	d := &fileDaemon{files: map[string][]byte{"/home/workspace/worktrees/chat-1/docs/menu.pdf": []byte("theirs")}}
	tc := createTestContext(t, t.Name())
	t.Cleanup(func() { ClearFileRecordsForThread(t.Name(), t.Name()) })
	tc.Project = &rctx.Project{Checkout: "/home/workspace/worktrees/chat-1"}
	files := integrationFiles(tc.WithDaemon(d))
	ctx := context.Background()

	got, err := files.Create(ctx, "docs/new.pdf", []byte("ours"))
	if err != nil || got != "/home/workspace/worktrees/chat-1/docs/new.pdf" {
		t.Fatalf("Create = %q, %v", got, err)
	}
	if string(d.files[got]) != "ours" {
		t.Fatalf("wrote %q", d.files[got])
	}
	_, err = files.Create(ctx, "docs/menu.pdf", []byte("ours"))
	if !errors.Is(err, httpaction.ErrFileExists) || !strings.Contains(err.Error(), "docs/menu-1.pdf") {
		t.Fatalf("an existing file: %v", err)
	}
	if string(d.files["/home/workspace/worktrees/chat-1/docs/menu.pdf"]) != "theirs" {
		t.Fatal("the existing file was replaced")
	}
	if len(d.overwrites) != 0 {
		t.Fatalf("WriteBinaryFile, which replaces, was called: %v", d.overwrites)
	}

	old := &fileDaemon{preExclusive: true}
	if _, err := integrationFiles(tc.WithDaemon(old)).Create(ctx, "x.pdf", []byte("x")); err == nil || !strings.Contains(err.Error(), "too old") {
		t.Fatalf("a daemon without exclusive create: %v", err)
	}
	if len(old.writes) != 0 {
		t.Fatal("nothing is written on a daemon that cannot create exclusively")
	}
}
