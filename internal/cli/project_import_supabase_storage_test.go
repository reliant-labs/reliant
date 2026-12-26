package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/reliant-labs/forge/internal/supabaseimport"
)

// Objects are private files, and a download that fails leaves none behind.
func TestSupabaseStorageObjectsArePrivate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/storage/v1/object/docs/a/ok.txt" {
			http.Error(w, "gone", http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte("hello"))
	}))
	defer srv.Close()
	root := t.TempDir()
	buckets := []supabaseimport.Bucket{{ID: "docs", Name: "docs"}}
	download := func(name string) error {
		cat := &supabaseimport.Catalog{Buckets: buckets, Objects: []supabaseimport.Object{{Bucket: "docs", Name: name}}}
		rep := &supabaseimport.Report{Buckets: supabaseimport.PlanBuckets(buckets, cat.Objects)}
		return copyStorage(context.Background(), io.Discard, root, supabaseImportOptions{APIURL: srv.URL, ServiceKey: "svc"}, cat, rep, importFiles{Storage: "storage"})
	}
	if err := download("a/ok.txt"); err != nil {
		t.Fatal(err)
	}
	if err := download("a/gone.txt"); err == nil {
		t.Fatal("a download that fails is no error")
	}
	dir := filepath.Join(root, "storage", supabaseimport.PlanBuckets(buckets, nil)[0].Name, "a")
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name() != "ok.txt" {
		t.Fatalf("the bucket's folder has %v, want ok.txt alone", files)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "ok.txt")); err != nil || string(got) != "hello" {
		t.Errorf("ok.txt holds %q, %v", got, err)
	}
	if info, err := files[0].Info(); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Errorf("ok.txt has mode %v, %v; want 0600", info.Mode(), err)
	}
}
