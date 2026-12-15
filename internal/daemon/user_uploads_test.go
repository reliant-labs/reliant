package daemon

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestUserUploadPinnedDirectorySurvivesSymlinkSwap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, err := OpenUserUploadsRoot(filepath.Join(base, "uploads"))
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	dir, err := openUploadDirectory(root, "chat")
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	part := filepath.Join(base, "part")
	if err := os.WriteFile(part, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	original := filepath.Join(base, "uploads", "chat")
	pinned := original + "-pinned"
	if err := os.Rename(original, pinned); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, original); err != nil {
		t.Fatal(err)
	}
	// Swap after the destination directory has been validated AND opened,
	// immediately before the write. Placement must still use the opened inode.
	if _, _, err := placeUserUploadIn(dir, part, filepath.Join(original, "file.txt")); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("write escaped to symlink target: %v, %v", entries, err)
	}
	if got, err := os.ReadFile(filepath.Join(pinned, "file.txt")); err != nil || string(got) != "content" {
		t.Fatalf("pinned directory content = %q, %v", got, err)
	}
}

func TestUserUploadsRootRejectsSymlinkAncestor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(base, "reliant")); err != nil {
		t.Fatal(err)
	}
	root, err := OpenUserUploadsRoot(filepath.Join(base, "reliant", "uploads"))
	if err == nil {
		root.Close()
		t.Fatal("accepted a symlink ancestor")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("created directories through symlink: %v, %v", entries, err)
	}
}
