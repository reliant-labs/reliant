package architecture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestServerRolesWriteOnlyThroughContentPut proves the owner's exception
// (2026-12-15) is exactly github/content.put's one request: every other
// server-side write of repository contents is still refused.
func TestServerRolesWriteOnlyThroughContentPut(t *testing.T) {
	t.Parallel()
	const (
		putPath = "internal/integrations/catalog/github/actions/content.put.yaml"
		getPath = "internal/integrations/catalog/github/actions/repo.get_content.yaml"
	)
	real, err := os.ReadFile(filepath.Join(root(t), putPath))
	if err != nil {
		t.Fatal(err)
	}
	put := string(real)
	request := "  method: PUT\n  path: /repos/{{ params.owner }}/{{ params.repo }}/contents/{{ params.path }}\n"
	if !strings.Contains(put, request) {
		t.Fatalf("%s no longer makes the request this test rewrites", putPath)
	}
	action := func(method, path string) string {
		return "id: x\nrequest:\n  method: " + method + "\n  path: " + path + "\n"
	}
	for _, tc := range []struct {
		name  string
		files map[string]string
		// refused is how many violations the catalog must have.
		refused int
	}{
		{"content.put as it is", map[string]string{putPath: put}, 0},
		{"a read that stays a read", map[string]string{getPath: action("GET", "/repos/o/r/contents/{{ params.path }}")}, 0},
		{"content.put deleting", map[string]string{putPath: strings.Replace(put, "method: PUT", "method: DELETE", 1)}, 1},
		{"content.put at another path", map[string]string{putPath: strings.Replace(put, "/contents/{{ params.path }}", "/contents/{{ params.dir }}/{{ params.path }}", 1)}, 1},
		{"content.put making a second contents request", map[string]string{putPath: put + "followup:\n  path: /repos/{{ params.owner }}/{{ params.repo }}/git/blobs\n"}, 1},
		{"another action writing a file", map[string]string{"internal/integrations/catalog/github/actions/file.write.yaml": action("PUT", "/repos/{{ params.owner }}/{{ params.repo }}/contents/{{ params.path }}")}, 1},
		{"another action deleting a file", map[string]string{"internal/integrations/catalog/github/actions/file.delete.yaml": action("DELETE", "/repos/{{ params.owner }}/{{ params.repo }}/contents/{{ params.path }}")}, 1},
		{"another integration writing blobs", map[string]string{"internal/integrations/catalog/gitea/actions/blob.create.yaml": action("POST", "/repos/{{ params.owner }}/{{ params.repo }}/git/blobs")}, 1},
		{"a read turned into a write", map[string]string{getPath: action("PUT", "/repos/o/r/contents/{{ params.path }}")}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := t.TempDir()
			for rel, src := range tc.files {
				path := filepath.Join(repo, rel)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			violations, _, err := catalogContentsViolations(repo)
			if err != nil {
				t.Fatal(err)
			}
			if len(violations) != tc.refused {
				t.Errorf("violations %q, want %d", violations, tc.refused)
			}
		})
	}

	// Go code the server roles reach has no exception at all: a hand-written
	// contents write is a finding wherever it is.
	dir := t.TempDir()
	src := "package bad\n\nfunc put() string { return \"/repos/o/r/contents/\" + \"post.md\" }\n"
	if err := os.WriteFile(filepath.Join(dir, "bad.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	found, err := codeFindings(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(found[findContents]) != 1 {
		t.Errorf("a Go contents write is not found: %v", found)
	}
	for pkg, allowed := range serverCodeAllowed {
		if contains(allowed.findings, findContents) && pkg != "internal/integrations/ghblobs" {
			t.Errorf("%s may name a contents endpoint: the 2026-12-15 exception is the catalog's content.put only", pkg)
		}
	}
}
