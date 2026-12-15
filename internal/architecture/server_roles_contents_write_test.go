package architecture

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// TestServerRolesWriteOnlyThroughContentPut proves the owner's exception
// (decision c669496f, 2026-12-15: server-side GitHub writes, workflows only)
// is exactly catalogContentsWriteAllowed's requests, from workflow-only
// actions: every other server-side write of a repository is still refused.
func TestServerRolesWriteOnlyThroughContentPut(t *testing.T) {
	t.Parallel()
	const (
		putPath = "internal/integrations/catalog/github/actions/content.put.yaml"
		refPath = "internal/integrations/catalog/github/actions/ref.create.yaml"
		getPath = "internal/integrations/catalog/github/actions/repo.get_content.yaml"
	)
	read := func(rel string) string {
		src, err := os.ReadFile(filepath.Join(root(t), rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(src)
	}
	put, ref := read(putPath), read(refPath)
	if !strings.Contains(put, "  method: PUT\n  path: /repos/{{ params.owner }}/{{ params.repo }}/contents/{{ params.path }}\n") {
		t.Fatalf("%s no longer makes the request this test rewrites", putPath)
	}
	if !strings.Contains(ref, "  method: POST\n  path: /repos/{{ params.owner }}/{{ params.repo }}/git/refs\n") {
		t.Fatalf("%s no longer makes the request this test rewrites", refPath)
	}
	action := func(method, path string) string {
		return "id: x\nplacement: server\nmutates: true\nrequest:\n  method: " + method + "\n  path: " + path + "\n"
	}
	const toolBlock = "tool:\n  name: github__content_put\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		// refused is how many violations the catalog must have.
		refused int
	}{
		{"content.put as it is", map[string]string{putPath: put}, 0},
		{"ref.create as it is", map[string]string{refPath: ref}, 0},
		{"a read that stays a read", map[string]string{getPath: action("GET", "/repos/o/r/contents/{{ params.path }}")}, 0},
		{"content.put deleting", map[string]string{putPath: strings.Replace(put, "method: PUT", "method: DELETE", 1)}, 1},
		{"content.put at another path", map[string]string{putPath: strings.Replace(put, "/contents/{{ params.path }}", "/contents/{{ params.dir }}/{{ params.path }}", 1)}, 1},
		{"content.put making a second contents request", map[string]string{putPath: put + "followup:\n  path: /repos/{{ params.owner }}/{{ params.repo }}/git/blobs\n"}, 1},
		{"content.put offered to agents as a tool", map[string]string{putPath: put + toolBlock}, 1},
		{"ref.create offered to agents as a tool", map[string]string{refPath: ref + toolBlock}, 1},
		{"content.put placed on the daemon", map[string]string{putPath: strings.Replace(put, "placement: server", "placement: daemon", 1)}, 1},
		{"ref.create updating a ref", map[string]string{refPath: strings.Replace(ref, "/git/refs", "/git/refs/heads/{{ params.branch }}", 1)}, 1},
		{"another action writing a file", map[string]string{"internal/integrations/catalog/github/actions/file.write.yaml": action("PUT", "/repos/{{ params.owner }}/{{ params.repo }}/contents/{{ params.path }}")}, 1},
		{"another action deleting a file", map[string]string{"internal/integrations/catalog/github/actions/file.delete.yaml": action("DELETE", "/repos/{{ params.owner }}/{{ params.repo }}/contents/{{ params.path }}")}, 1},
		{"another action moving a ref", map[string]string{"internal/integrations/catalog/github/actions/ref.update.yaml": action("PATCH", "/repos/{{ params.owner }}/{{ params.repo }}/git/refs/heads/{{ params.branch }}")}, 1},
		{"another action writing a commit", map[string]string{"internal/integrations/catalog/github/actions/commit.create.yaml": action("POST", "/repos/{{ params.owner }}/{{ params.repo }}/git/commits")}, 1},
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
			t.Errorf("%s may name a contents endpoint: the 2026-12-15 exception is the catalog's workflow-only writes", pkg)
		}
	}
}

// The actions this guard lets write a repository from the worker are exactly
// those the runtime holds to the owner's scope (httpaction's
// repoContentWrites: a workflow step, a run acting as the App, the
// activation's repository, the App's token for it). An action allowed here
// but missing there would write with no scope at all.
func TestServerSideRepoWritesAreHeldToTheirScope(t *testing.T) {
	t.Parallel()
	var allowed []string
	for _, w := range catalogContentsWriteAllowed {
		allowed = append(allowed, w.action)
	}
	sort.Strings(allowed)
	if got := httpaction.RepoContentWriteActions(); strings.Join(got, ",") != strings.Join(allowed, ",") {
		t.Fatalf("catalogContentsWriteAllowed allows %v, and httpaction holds %v to the owner's scope: they must be equal", allowed, got)
	}
}
