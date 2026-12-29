package ledgerfile

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func sumOf(s string) string {
	h := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(h[:])
}

func TestFileRoundTripIsContentAddressedUnderItsName(t *testing.T) {
	t.Parallel()
	s := openTest(t)
	const body = "a functions bundle"
	path, err := s.PutFile(sumOf(body), "dist/functions.tgz", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(s.Dir(), "files", "sha256-"+strings.TrimPrefix(sumOf(body), "sha256:"), "functions.tgz")
	if path != want {
		t.Fatalf("stored at %s, want %s", path, want)
	}
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != storedFileMode) {
		t.Fatalf("stored file: %v, %v (want read-only)", info, err)
	}
	got, err := s.File(sumOf(body), "functions.tgz")
	if err != nil || got != path {
		t.Fatalf("File = %q, %v", got, err)
	}
	// Storing it again reads nothing it does not need and changes nothing.
	if again, err := s.PutFile(sumOf(body), "functions.tgz", strings.NewReader(body)); err != nil || again != path {
		t.Fatalf("PutFile again = %q, %v", again, err)
	}
	// The same bytes asked for under another name are served under it.
	renamed, err := s.File(sumOf(body), "functions-v2.tgz")
	if err != nil || filepath.Base(renamed) != "functions-v2.tgz" {
		t.Fatalf("File under a new name = %q, %v", renamed, err)
	}
	if data, _ := os.ReadFile(renamed); string(data) != body {
		t.Fatalf("renamed copy holds %q", data)
	}
}

func TestPutFileRefusesBytesThatAreNotTheClaimedOnes(t *testing.T) {
	t.Parallel()
	s := openTest(t)
	_, err := s.PutFile(sumOf("the released bytes"), "app.ipa", strings.NewReader("rebuilt since"))
	if !errors.Is(err, ErrFileCorrupt) {
		t.Fatalf("PutFile of other bytes = %v, want ErrFileCorrupt", err)
	}
	if _, err := s.File(sumOf("the released bytes"), "app.ipa"); !errors.Is(err, ErrFileNotFound) {
		t.Fatalf("a refused put left something behind: %v", err)
	}
	if _, err := s.PutFile("md5:abc", "app.ipa", strings.NewReader("x")); err == nil {
		t.Error("a non-sha256 integrity was accepted")
	}
	if _, err := s.PutFile(sumOf("x"), "..", strings.NewReader("x")); err == nil {
		t.Error("a file without a name was accepted")
	}
}

func TestFileReportsDamageAndRepairs(t *testing.T) {
	t.Parallel()
	s := openTest(t)
	const body = "bundle"
	path, err := s.PutFile(sumOf(body), "b.tgz", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.File(sumOf(body), "b.tgz"); !errors.Is(err, ErrFileCorrupt) {
		t.Fatalf("File of a damaged copy = %v, want ErrFileCorrupt", err)
	}
	if _, err := s.PutFile(sumOf(body), "b.tgz", strings.NewReader(body)); err != nil {
		t.Fatalf("re-storing the right bytes over a damaged copy: %v", err)
	}
	if got, err := s.File(sumOf(body), "b.tgz"); err != nil || got != path {
		t.Fatalf("File after repair = %q, %v", got, err)
	}
}
