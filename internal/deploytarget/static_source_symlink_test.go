package deploytarget

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCopySiteSourceDirRejectsSymlinks(t *testing.T) {
	for _, target := range []string{".env", "secrets/dev.yaml", "outside"} {
		t.Run(target, func(t *testing.T) {
			src, dst := t.TempDir(), t.TempDir()
			path := filepath.Join(src, target)
			if target == "outside" {
				path = filepath.Join(t.TempDir(), "private.txt")
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("private"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(path, filepath.Join(src, "public.txt")); err != nil {
				t.Fatal(err)
			}
			if err := copySiteSourceDir(src, dst); err == nil || !strings.Contains(err.Error(), "symlinks are not supported") {
				t.Fatalf("copy error = %v", err)
			}
			if _, err := os.Stat(filepath.Join(dst, "public.txt")); !os.IsNotExist(err) {
				t.Fatalf("symlink published: %v", err)
			}
		})
	}
}
