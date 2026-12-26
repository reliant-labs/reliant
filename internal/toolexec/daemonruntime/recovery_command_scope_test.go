package daemonruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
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
		{"project.check_git", "project.check_git", func(p string) string { return `{"path":"` + p + `"}` }},
		{"project.check_init_status", "project.check_init_status", func(p string) string { return `{"path":"` + p + `","is_git_repo":true}` }},
		{"project.init_files", "project.init_files", func(p string) string {
			return `{"path":"` + p + `","default_content":"# memory","skip_reliant_md":false}`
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

// A command that runs git in one checkout (a publish, worktree.git_status,
// worktree.commit, worktree.push, project.git_*, ...) is scoped to the
// checkout it names and that checkout's git directories, so a lease elsewhere
// on the machine does not refuse it (prod 2026-11-29: ~7h of pr-workflow
// publishes refused on a pool member while the reclaim sweep finalized other
// worktrees). A lease over the checkout, or over the main checkout holding a
// linked worktree's common git directory, still does, and a checkout whose
// git directories cannot be read stays unknown.
func TestSingleCheckoutCommandsAreAdmittedByTheirCheckoutAndGitDirs(t *testing.T) {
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

	// Listed here, not read from singleCheckoutCommandField, so dropping a
	// command from the table fails this test.
	for _, tc := range []struct{ command, field string }{
		{gitpublish.CommandPrepare, "worktree"},
		{gitpublish.CommandPush, "worktree"},
		{"git.pull", "path"},
		{"project.git_info", "path"},
		{"project.git_branches", "path"},
		{"project.git_changes", "path"},
		{"worktree.git_status", "worktree_path"},
		{"worktree.git_changes", "worktree_path"},
		{"worktree.git_commits", "worktree_path"},
		{"worktree.stage", "worktree_path"},
		{"worktree.unstage", "worktree_path"},
		{"worktree.commit", "worktree_path"},
		{"worktree.push", "worktree_path"},
		{"worktree.pull", "worktree_path"},
		{"worktree.revert", "worktree_path"},
		{"worktree.get_pr", "worktree_path"},
		{"worktree.create_pr", "worktree_path"},
		{"worktree.get_default_branch", "repo_path"},
		{"worktree.delete_branch", "project_path"},
	} {
		command := tc.command
		t.Run(command, func(t *testing.T) {
			payload := func(worktree string) []byte {
				return []byte(`{"` + tc.field + `":"` + worktree + `","branch":"b"}`)
			}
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
					t.Fatalf("%s of %s was refused during a lease on %s: %v", command, worktree, elsewhere, err)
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
					t.Fatalf("%s of %s during a lease on %s = %v, want the recovery refusal", command, c.worktree, c.leased, err)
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
			wrongField := []byte(`{"not_` + tc.field + `":"` + linked + `"}`)
			notAString := []byte(`{"` + tc.field + `":["` + linked + `"]}`)
			null := []byte(`{"` + tc.field + `":null}`)
			for _, p := range [][]byte{payload(noGit), payload(broken), payload("relative/path"), payload(""), wrongField, notAString, null, []byte(`{}`), []byte(`null`), []byte(`not json`)} {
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

// These delete or replace a whole checkout, or initialize one whose git
// directories do not exist yet, so they stay refused during any lease.
// (git.pull is scoped by gitCheckoutScope: TestSingleCheckoutCommands...)
func TestOtherGitCommandsStayUnknownScope(t *testing.T) {
	// A real checkout, so a command wrongly given gitCheckoutScope would get
	// a non-nil scope here.
	checkout := t.TempDir()
	if err := os.Mkdir(filepath.Join(checkout, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"path":"` + checkout + `","worktree_path":"` + checkout + `","source_root":"` + checkout +
		`","dest_root":"` + checkout + `","op_id":"op-1"}`)
	for _, name := range []string{"git.reclone", "git.remove", "git.teardown_status", "project.init_git_repo", "worktree.copy_paths"} {
		if got := recoveryCommandPaths(name, payload); got != nil {
			t.Fatalf("%s scope = %v, want unknown", name, got)
		}
	}
}

// Reading the background-process registry (the web's process list, a
// process's status, its output) touches no file, so a worktree finalizing
// anywhere on the machine does not refuse it. Admitted as unknown scope, 256
// of 370 exec.bg_list commands in prod were refused over three days
// (2026-11-28 to 12-01). Starting, stopping or touching a process still is
// admitted, and so refused during a lease.
func TestProcessRegistryReadsAreAnsweredDuringARecoveryFinalization(t *testing.T) {
	// The machine-wide gate's lease, without the in-use check the real
	// finalization makes first (it reads every process on the host).
	lease, err := recoveryAdmissions.acquireFor([]string{t.TempDir()}, time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()

	for _, name := range []string{"exec.bg_list", "exec.bg_status", "exec.bg_output"} {
		_, release, err := beginRecoveryCommand(context.Background(), name, []byte(`{"process_id":"p-1"}`))
		if err != nil {
			t.Fatalf("%s was refused during a recovery finalization: %v", name, err)
		}
		release()
	}
	for _, name := range []string{"exec.bg_kill", "exec.bg_touch"} {
		_, release, err := beginRecoveryCommand(context.Background(), name, []byte(`{"process_id":"p-1"}`))
		if err == nil {
			release()
		}
		if !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
			t.Fatalf("%s during a recovery finalization = %v, want the recovery refusal", name, err)
		}
	}
}

// Asking the machine for its home directory reads $HOME and touches no file,
// so a worktree finalizing anywhere on the machine does not refuse it.
// Admitted as unknown scope, every viewer read of a "~/..." path (the file
// viewer resolves one with skills.get_home_dir first) failed with the recovery
// refusal for as long as any reclaim held a lease.
func TestHomeDirIsAnsweredDuringARecoveryFinalization(t *testing.T) {
	lease, err := recoveryAdmissions.acquireFor([]string{t.TempDir()}, time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()

	_, release, err := beginRecoveryCommand(context.Background(), "skills.get_home_dir", []byte(`{}`))
	if err != nil {
		t.Fatalf("skills.get_home_dir was refused during a recovery finalization: %v", err)
	}
	release()
}

// worktree.ensure and worktree.recreate are scoped to the workspace they check
// or rebuild and the repositories they add its checkouts from, so a reclaim
// finalizing ANOTHER worktree on the machine does not refuse them. Admitted
// with unknown scope, every machine tool of a chat whose revived worktree
// carries a retire fence was refused for minutes on a machine whose sweep was
// removing worktree after worktree (obs c282a641, d7206984; 1297 refusals in
// 50 min across 17 chats in prod). Into the workspace being finalized, from a
// leased repository, or with a payload whose paths cannot be told, they still
// are refused.
func TestWorkspaceRebuildCommandsAreScopedToTheirWorkspaceAndRepos(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(home, "projects", "proj")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	worktrees := filepath.Join(home, ".reliant", "worktrees", "proj")
	finalizing := filepath.Join(worktrees, "archived-1234")
	mine := filepath.Join(worktrees, "mine-5678")
	for _, dir := range []string{finalizing, mine} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ensure := func(path string, repair bool, retire string, repoPath string) []byte {
		t.Helper()
		p, err := json.Marshal(toolexec.WorkspaceEnsureRequest{
			Path: path, Repair: repair, Retire: retire, WorktreeID: "w", Branch: "b",
			Repos: []toolexec.WorkspaceEnsureRepo{{RepoPath: repoPath, Rel: "proj"}}, FallbackPath: repo,
		})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	recreate := func(path, repoPath string) []byte {
		t.Helper()
		p, err := json.Marshal(worktreeRecreateRequest{WorktreePath: path, Branch: "b", Repos: []worktreeRecreateRepo{{RepoPath: repoPath, Rel: "proj"}}})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	type command struct {
		name    string
		payload []byte
	}
	admitted := map[string]command{
		"ensure":                   {toolexec.WorkspaceEnsureCommand, ensure(mine, false, "", "")},
		"ensure with repair":       {toolexec.WorkspaceEnsureCommand, ensure(mine, true, "", repo)},
		"ensure retiring a fence":  {toolexec.WorkspaceEnsureCommand, ensure(mine, true, "fence-1", repo)},
		"ensure of a missing root": {toolexec.WorkspaceEnsureCommand, ensure(filepath.Join(worktrees, "gone-9"), true, "", repo)},
		"recreate":                 {"worktree.recreate", recreate(mine, repo)},
		"recreate single-repo form": {"worktree.recreate", func() []byte {
			p, _ := json.Marshal(worktreeRecreateRequest{ProjectPath: repo, WorktreePath: mine, Branch: "b"})
			return p
		}()},
	}
	refused := map[string]command{
		"ensure of the finalizing workspace":     {toolexec.WorkspaceEnsureCommand, ensure(finalizing, false, "", "")},
		"ensure inside the finalizing workspace": {toolexec.WorkspaceEnsureCommand, ensure(filepath.Join(finalizing, "proj"), true, "", repo)},
		"ensure naming no workspace":             {toolexec.WorkspaceEnsureCommand, ensure("", true, "", repo)},
		"ensure naming a relative workspace":     {toolexec.WorkspaceEnsureCommand, ensure("ws", true, "", repo)},
		"ensure repairing from a non-checkout":   {toolexec.WorkspaceEnsureCommand, ensure(mine, true, "", filepath.Join(home, "missing"))},
		"ensure not json":                        {toolexec.WorkspaceEnsureCommand, []byte("{")},
		"recreate of the finalizing workspace":   {"worktree.recreate", recreate(finalizing, repo)},
		"recreate from a non-checkout":           {"worktree.recreate", recreate(mine, filepath.Join(home, "missing"))},
		"recreate not json":                      {"worktree.recreate", []byte("{")},
	}

	gate := newTestRecoveryGate()
	lease, err := gate.acquire([]string{finalizing})
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range admitted {
		release, err := gate.begin(recoveryCommandPaths(c.name, c.payload))
		if err != nil {
			t.Fatalf("%s was refused while %s finalizes: %v", name, finalizing, err)
		}
		release()
	}
	for name, c := range refused {
		if release, err := gate.begin(recoveryCommandPaths(c.name, c.payload)); !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
			if err == nil {
				release()
			}
			t.Fatalf("%s admitted (%v); want the recovery refusal", name, err)
		}
	}
	lease.Release()

	// A lease over the repository refuses what may write it, and only that:
	// an ensure that neither repairs nor retires only looks at its workspace.
	repoLease, err := gate.acquire([]string{repo})
	if err != nil {
		t.Fatal(err)
	}
	defer repoLease.Release()
	for name, c := range map[string]command{
		"ensure with repair":      admitted["ensure with repair"],
		"ensure retiring a fence": {toolexec.WorkspaceEnsureCommand, ensure(mine, false, "fence-1", repo)},
		"recreate":                admitted["recreate"],
	} {
		if release, err := gate.begin(recoveryCommandPaths(c.name, c.payload)); !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
			if err == nil {
				release()
			}
			t.Fatalf("%s from a leased repository admitted (%v)", name, err)
		}
	}
	release, err := gate.begin(recoveryCommandPaths(toolexec.WorkspaceEnsureCommand, ensure(mine, false, "", repo)))
	if err != nil {
		t.Fatalf("a plain ensure was refused by a lease over the repository it does not write: %v", err)
	}
	release()
}

// A listing that names no path lists the home directory, so it is scoped there:
// a worktree finalizing below or outside it does not refuse the project picker,
// which opens on the home directory by sending an empty path. A lease on the
// home directory itself, a payload that does not parse, and a confined caller
// (whose empty path means its grant, not the home directory) stay refused.
func TestListingTheHomeDirectoryIsScopedToIt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	confined := daemonpolicy.NewContext(context.Background(), &daemonpolicy.Policy{GrantID: "grant-1", PathRoot: t.TempDir()})

	for _, name := range []string{"fs.list_dir", fsListMachineDirCommand} {
		for _, tc := range []struct {
			what    string
			ctx     context.Context
			leased  string
			payload string
			refused bool
		}{
			{"a worktree below home", context.Background(), filepath.Join(home, "worktrees", "wt"), `{"path":""}`, false},
			{"a worktree outside home", context.Background(), t.TempDir(), `{}`, false},
			{"home itself", context.Background(), home, `{"path":""}`, true},
			{"an unparsable payload", context.Background(), t.TempDir(), `{`, true},
			{"a confined caller", confined, t.TempDir(), `{"path":""}`, true},
		} {
			t.Run(name+" during a lease: "+tc.what, func(t *testing.T) {
				lease, err := recoveryAdmissions.acquireFor([]string{tc.leased}, time.Time{}, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer lease.Release()
				_, release, err := beginRecoveryCommand(tc.ctx, name, []byte(tc.payload))
				if tc.refused {
					wantRefused(t, name, release, err)
				} else {
					wantAdmitted(t, name, release, err)
				}
			})
		}
	}
}
