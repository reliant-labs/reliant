package toolfetch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Download is the package's fetch, exported for a caller that verifies the
// sum itself: it reports the body's sha256, and a non-200 as a StatusError,
// which a Fetcher with a mirror annotates.
func TestDownloadAndStatusError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ok" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("body"))
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()

	got, err := Download(context.Background(), srv.Client(), srv.URL+"/ok", filepath.Join(dir, "ok"))
	if err != nil || got != sum([]byte("body")) {
		t.Fatalf("Download = %q, %v", got, err)
	}
	if _, err := Download(context.Background(), srv.Client(), srv.URL+"/ok", filepath.Join(dir, "ok")); err == nil {
		t.Error("Download overwrote an existing file")
	}

	_, err = Download(context.Background(), srv.Client(), srv.URL+"/gone", filepath.Join(dir, "gone"))
	var status *StatusError
	if !errors.As(err, &status) || status.Code != http.StatusNotFound || err.Error() != "download "+srv.URL+"/gone: HTTP 404" {
		t.Errorf("err = %v, want a StatusError for the 404", err)
	}

	f := &Fetcher{BaseURL: "https://mirror.example", Client: srv.Client()}
	if _, err := f.download(context.Background(), srv.URL+"/gone", filepath.Join(dir, "gone2")); err == nil ||
		!strings.HasSuffix(err.Error(), "HTTP 404 (from the mirror "+EnvMirror+"=https://mirror.example)") {
		t.Errorf("mirror hint: %v", err)
	}
}

// ReadMember returns one file of an archive, bounded.
func TestReadMember(t *testing.T) {
	t.Parallel()
	archive := filepath.Join(t.TempDir(), "pkg.tgz")
	if err := os.WriteFile(archive, tarGz(t, "release-checksums.txt", "abc  forge.tar.gz\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadMember(archive, "pkg.tgz", "release-checksums.txt", 1<<10)
	if err != nil || string(got) != "abc  forge.tar.gz\n" {
		t.Fatalf("ReadMember = %q, %v", got, err)
	}
	if _, err := ReadMember(archive, "pkg.tgz", "release-checksums.txt", 4); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Errorf("an oversized member: %v", err)
	}
	if _, err := ReadMember(archive, "pkg.tgz", "absent.txt", 1<<10); err == nil {
		t.Error("an absent member was read")
	}
}
