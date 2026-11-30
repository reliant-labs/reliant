package daemonruntime

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/reliant/internal/gitpublish"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// While a recovery lease is held anywhere on the machine, a command that names
// a path conflicts only with a lease over an overlapping path. Commands whose
// path is missing stay unknown-scope and are refused (fail closed).
func TestPathNamingCommandsAreAdmittedByTheirPathNotMachineWide(t *testing.T) {
	root := t.TempDir()
	leased := filepath.Join(root, "a", "worktree")
	other := filepath.Join(root, "b", "checkout")

	cases := []struct {
		name    string
		command string
		payload func(path string) string
	}{
		{"repo.discover", "repo.discover", func(p string) string { return `{"path":"` + p + `","max_depth":3,"forge_apps":true}` }},
		{"git.clone", "git.clone", func(p string) string {
			return `{"repo":"https://example.com/x.git","branch":"main","path":"` + p + `"}`
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gate := newTestRecoveryGate()
			lease, err := gate.acquire([]string{leased})
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Release()

			begin := func(payload string) (func(), error) {
				return gate.begin(recoveryCommandPaths(tc.command, []byte(payload)))
			}

			release, err := begin(tc.payload(other))
			if err != nil {
				t.Fatalf("%s on an unrelated path was refused during a lease elsewhere: %v", tc.command, err)
			}
			release()

			for _, overlapping := range []string{leased, filepath.Join(leased, "sub"), filepath.Dir(leased)} {
				if release, err := begin(tc.payload(overlapping)); !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
					if err == nil {
						release()
					}
					t.Fatalf("%s on %s overlaps the lease on %s and must be refused, got %v", tc.command, overlapping, leased, err)
				}
			}

			for _, unscoped := range []string{`{"path":""}`, `{}`, `not json`} {
				if release, err := begin(unscoped); !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
					if err == nil {
						release()
					}
					t.Fatalf("%s with payload %q has no usable path and must stay unknown-scope (refused), got %v", tc.command, unscoped, err)
				}
			}
		})
	}
}

// A publish (git.publish_prepare, git.publish) is scoped to the checkout it
// names and that checkout's git directories, so a lease elsewhere on the
// machine does not refuse it (prod 2026-11-29: ~7h of pr-workflow publishes
// refused on a pool member while the reclaim sweep finalized other
// worktrees). A lease over the checkout, or over the main checkout holding a
// linked worktree's common git directory, still does, and a checkout whose
// git directories cannot be read stays unknown.
func TestGitPublishIsAdmittedByItsCheckoutAndGitDirs(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "projects", "repo")
	linked := filepath.Join(root, ".reliant", "worktrees", "repo", "feature")
	elsewhere := filepath.Join(root, ".reliant", "worktrees", "repo", "archived")
	admin := filepath.Join(main, ".git", "worktrees", "feature")
	for _, dir := range []string{admin, linked, elsewhere} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, data string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(linked, ".git"), "gitdir: "+admin+"\n")
	write(filepath.Join(admin, "commondir"), "../..\n")

	for _, command := range []string{gitpublish.CommandPrepare, gitpublish.CommandPush} {
		t.Run(command, func(t *testing.T) {
			payload := func(worktree string) []byte { return []byte(`{"worktree":"` + worktree + `","branch":"b"}`) }
			try := func(leased, worktree string) error {
				gate := newTestRecoveryGate()
				lease, err := gate.acquire([]string{leased})
				if err != nil {
					t.Fatal(err)
				}
				defer lease.Release()
				release, err := gate.begin(recoveryCommandPaths(command, payload(worktree)))
				if err == nil {
					release()
				}
				return err
			}

			for _, worktree := range []string{linked, main} {
				if err := try(elsewhere, worktree); err != nil {
					t.Fatalf("publish of %s was refused during a lease on %s: %v", worktree, elsewhere, err)
				}
			}
			for _, c := range []struct{ leased, worktree string }{
				{linked, linked},
				{main, linked}, // the linked worktree's git directories are in main
				{main, main},
				{admin, main}, // main's .git scope overlaps nested linked-worktree metadata
				{admin, linked},
				{filepath.Join(linked, "sub"), linked},
			} {
				if err := try(c.leased, c.worktree); !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
					t.Fatalf("publish of %s during a lease on %s = %v, want the recovery refusal", c.worktree, c.leased, err)
				}
			}

			noGit := filepath.Join(root, "plain")
			if err := os.MkdirAll(noGit, 0o755); err != nil {
				t.Fatal(err)
			}
			broken := filepath.Join(root, "broken")
			if err := os.MkdirAll(broken, 0o755); err != nil {
				t.Fatal(err)
			}
			write(filepath.Join(broken, ".git"), "not a gitdir line\n")
			for _, p := range [][]byte{payload(noGit), payload(broken), payload("relative/path"), payload(""), []byte(`{}`), []byte(`not json`)} {
				if got := recoveryCommandPaths(command, p); got != nil {
					t.Fatalf("%s with payload %s scope = %v, want unknown", command, p, got)
				}
			}
		})
	}
}

func TestGitPublishSymlinkScopeConflictsWithResolvedTarget(t *testing.T) {
	for _, alias := range []string{"checkout", "git directory"} {
		t.Run(alias, func(t *testing.T) {
			root := t.TempDir()
			checkout := filepath.Join(root, "checkout")
			target := filepath.Join(root, "target")
			if err := os.MkdirAll(checkout, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(target, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			link, dest := filepath.Join(checkout, ".git"), filepath.Join(target, ".git")
			if alias == "checkout" {
				checkout = filepath.Join(root, "alias")
				link, dest = checkout, target
			}
			if err := os.Symlink(dest, link); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			for _, command := range []string{gitpublish.CommandPrepare, gitpublish.CommandPush} {
				paths := recoveryCommandPaths(command, []byte(`{"worktree":"`+checkout+`","branch":"b"}`))
				resolved, err := filepath.EvalSymlinks(dest)
				if err != nil {
					t.Fatal(err)
				}
				if !admissionConflict(paths, []string{resolved}) || len(paths) == 0 {
					t.Fatalf("%s scope %v must include resolved target %s", command, paths, resolved)
				}
				gate := newTestRecoveryGate()
				lease, err := gate.acquire([]string{resolved})
				if err != nil {
					t.Fatal(err)
				}
				defer lease.Release()
				release, err := gate.begin(paths)
				if err == nil {
					release()
				}
				if !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
					t.Fatalf("%s through %s during a resolved-target lease = %v, want recovery refusal", command, alias, err)
				}
			}
		})
	}
}

func TestGitPublishMissingCommonDirStaysUnknownScope(t *testing.T) {
	root := t.TempDir()
	linked := filepath.Join(root, "linked")
	common := filepath.Join(root, "repo", ".git")
	admin := filepath.Join(common, "worktrees", "feature")
	for _, dir := range []string{linked, admin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(linked, ".git"), []byte("gitdir: "+admin+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, command := range []string{gitpublish.CommandPrepare, gitpublish.CommandPush} {
		t.Run(command, func(t *testing.T) {
			paths := recoveryCommandPaths(command, []byte(`{"worktree":"`+linked+`","branch":"b"}`))
			if paths != nil {
				t.Fatalf("missing commondir scope = %v, want unknown", paths)
			}
			gate := newTestRecoveryGate()
			lease, err := gate.acquire([]string{common})
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Release()
			release, err := gate.begin(paths)
			if err == nil {
				release()
			}
			if !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
				t.Fatalf("publish with missing commondir during a common-directory lease = %v, want recovery refusal", err)
			}
		})
	}
}

func TestGitPublishLinkedMetadataScope(t *testing.T) {
	for _, metadata := range []string{"empty", "whitespace", "common alias", "admin alias"} {
		t.Run(metadata, func(t *testing.T) {
			root := t.TempDir()
			linked := filepath.Join(root, "linked")
			admin := filepath.Join(root, "admin")
			common := filepath.Join(root, "common")
			for _, dir := range []string{linked, admin, common} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			gitDir, entry, leased := admin, "", common
			switch metadata {
			case "whitespace":
				entry = " \t\n"
			case "common alias", "admin alias":
				target := common
				if metadata == "admin alias" {
					target, leased = admin, admin
				}
				alias := filepath.Join(root, "alias")
				if err := os.Symlink(target, alias); err != nil {
					t.Skipf("symlinks unavailable: %v", err)
				}
				entry = "../alias\n"
				if metadata == "admin alias" {
					gitDir, entry = alias, "../common\n"
				}
			}
			if err := os.WriteFile(filepath.Join(linked, ".git"), []byte("gitdir: "+gitDir+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(admin, "commondir"), []byte(entry), 0o644); err != nil {
				t.Fatal(err)
			}
			for _, command := range []string{gitpublish.CommandPrepare, gitpublish.CommandPush} {
				paths := recoveryCommandPaths(command, []byte(`{"worktree":"`+linked+`","branch":"b"}`))
				if metadata == "empty" || metadata == "whitespace" {
					if paths != nil {
						t.Fatalf("%s with %s commondir scope = %v, want unknown", command, metadata, paths)
					}
				} else {
					resolved, err := filepath.EvalSymlinks(leased)
					if err != nil {
						t.Fatal(err)
					}
					if len(paths) == 0 || !admissionConflict(paths, []string{resolved}) {
						t.Fatalf("%s scope %v must include resolved metadata %s", command, paths, resolved)
					}
				}
				gate := newTestRecoveryGate()
				lease, err := gate.acquire([]string{leased})
				if err != nil {
					t.Fatal(err)
				}
				defer lease.Release()
				release, err := gate.begin(paths)
				if err == nil {
					release()
				}
				if !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
					t.Fatalf("%s with %s commondir during metadata lease = %v, want recovery refusal", command, metadata, err)
				}
			}
		})
	}
}

// These write beyond the one path they name (a linked worktree's shared git
// dir) or delete a whole checkout, so they stay refused during any lease.
func TestOtherGitCommandsStayUnknownScope(t *testing.T) {
	for _, name := range []string{"git.pull", "git.reclone", "git.remove", "git.teardown_status"} {
		if got := recoveryCommandPaths(name, []byte(`{"path":"/a/b","op_id":"op-1"}`)); got != nil {
			t.Fatalf("%s scope = %v, want unknown", name, got)
		}
	}
}
