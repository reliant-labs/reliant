package daemonruntime

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/groupworkspace"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// beginCommand admits a command on gate the way beginRecoveryCommand admits
// it on the daemon's.
func beginCommand(gate *recoveryAdmission, name string, payload []byte) (func(), error) {
	_, release, err := gate.beginID(recoveryCommandPaths(name, payload), insideOnlyCommand(name))
	return release, err
}

func pathPayload(key, path string) []byte {
	b, _ := json.Marshal(map[string]any{key: path})
	return b
}

func baseDirPayload(path string) []byte {
	b, _ := json.Marshal(map[string]any{"pattern": "x", "opts": map[string]any{"base_dir": path}})
	return b
}

func wantRefused(t *testing.T, what string, release func(), err error) {
	t.Helper()
	if err == nil {
		release()
	}
	if !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
		t.Fatalf("%s = %v, want the recovery refusal", what, err)
	}
}

func wantAdmitted(t *testing.T, what string, release func(), err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s was refused: %v", what, err)
	}
	release()
}

// Reading what is at a path, or writing the one entry at it, cannot lose a
// worktree below it, so a worktree finalizing inside $HOME or a project folder
// does not refuse listing, reading or downloading that folder: they were
// refused for as long as the reclaim sweep finalized worktree after worktree
// under it (2026-12-17, report 77e49968). At or inside the leased worktree
// they are still refused.
func TestReadsAndSingleEntryWritesAreAdmittedAboveAFinalizingWorktree(t *testing.T) {
	root := t.TempDir()
	leased := filepath.Join(root, "projects", "worktree")
	cases := []struct {
		name    string
		payload func(string) []byte
	}{
		{"fs.read_file", func(p string) []byte { return pathPayload("path", p) }},
		{"fs.read_binary_file", func(p string) []byte { return pathPayload("path", p) }},
		{"fs.stat", func(p string) []byte { return pathPayload("path", p) }},
		{"fs.list_dir", func(p string) []byte { return pathPayload("path", p) }},
		{"fs.get_tree", func(p string) []byte { return pathPayload("path", p) }},
		{"fs.preview_info", func(p string) []byte { return pathPayload("path", p) }},
		{fsListFilesCommand, func(p string) []byte { return pathPayload("path", p) }},
		{fsListMachineDirCommand, func(p string) []byte { return pathPayload("path", p) }},
		{daemon.ReadRangeCommand, func(p string) []byte { return pathPayload("path", p) }},
		{daemon.ArchivePrepareCommand, func(p string) []byte { return pathPayload("path", p) }},
		{"fs.write_file", func(p string) []byte { return pathPayload("path", p) }},
		{"fs.patch_file", func(p string) []byte { return pathPayload("path", p) }},
		{"fs.mkdir", func(p string) []byte { return pathPayload("path", p) }},
		{"fs.search", baseDirPayload},
		{"fs.glob", baseDirPayload},
		{"skills.read_file", func(p string) []byte { return pathPayload("path", p) }},
		{"skills.read_skill_assets", func(p string) []byte { return pathPayload("skill_dir", p) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gate := newTestRecoveryGate()
			lease, err := gate.acquire([]string{leased})
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Release()

			for _, above := range []string{root, filepath.Dir(leased), filepath.Join(root, "elsewhere")} {
				release, err := beginCommand(gate, tc.name, tc.payload(above))
				wantAdmitted(t, tc.name+" on "+above, release, err)
			}
			for _, in := range []string{leased, filepath.Join(leased, "sub", "file")} {
				release, err := beginCommand(gate, tc.name, tc.payload(in))
				wantRefused(t, tc.name+" on "+in, release, err)
			}
		})
	}
}

// An agent's MCP commands are refused only while the project they name is
// finalized, not while any worktree on the machine is: each refusal left a
// turn without a live tool list. A command that names no absolute project
// stays unknown, and so do the ones that change the MCP setup.
func TestMCPCommandsAreScopedToTheirProject(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	leased := filepath.Join(project, ".worktrees", "old")
	gate := newTestRecoveryGate()
	lease, err := gate.acquire([]string{leased})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()

	for _, name := range []string{"mcp.ensure_loaded", "mcp.server_status", "mcp.list_tools", "mcp.call_tool"} {
		for _, p := range []string{filepath.Join(root, "elsewhere"), project, " " + project + " "} {
			release, err := beginCommand(gate, name, pathPayload("project_path", p))
			wantAdmitted(t, name+" for "+p, release, err)
		}
		for _, p := range []string{leased, filepath.Join(leased, "nested"), "", "project"} {
			release, err := beginCommand(gate, name, pathPayload("project_path", p))
			wantRefused(t, name+" for "+p, release, err)
		}
		release, err := beginCommand(gate, name, []byte("not json"))
		wantRefused(t, name+" with a payload that does not parse", release, err)
	}
	for _, name := range []string{"mcp.manage_server", "mcp.write_config"} {
		release, err := beginCommand(gate, name, pathPayload("project_path", project))
		wantRefused(t, name, release, err)
	}
}

// A group chat's folder is links the daemon keeps under its home. Making or
// removing it is refused only while a worktree it links to is finalized, not
// while any worktree on the machine is: every refusal moved the chat's prompt
// to another working directory and back, and rewrote its prompt cache twice.
func TestGroupWorkspaceCommandsAreScopedToTheirFolderAndTargets(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const chat = "0b5f8a52-7c1e-4f57-9a51-000000000001"
	projects := t.TempDir()
	primary, api := filepath.Join(projects, "primary"), filepath.Join(projects, "api")
	nested := filepath.Join(primary, ".worktrees", "old")
	for _, dir := range []string{nested, api} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ensure := func(chatID string, targets ...string) []byte {
		req := groupworkspace.EnsureRequest{ChatID: chatID}
		for _, target := range targets {
			req.Links = append(req.Links, groupworkspace.Link{Name: filepath.Base(target), Target: target})
		}
		b, _ := json.Marshal(req)
		return b
	}
	remove, _ := json.Marshal(groupworkspace.RemoveRequest{ChatID: chat})
	folder := filepath.Join(groupworkspace.Root(home), chat)

	for _, tc := range []struct {
		name, leased, command string
		payload               []byte
		refused               bool
	}{
		{"ensure, an unrelated worktree", filepath.Join(home, ".reliant", "worktrees", "x"), groupworkspace.EnsureCommand, ensure(chat, primary, api), false},
		{"ensure, a worktree nested in a target", nested, groupworkspace.EnsureCommand, ensure(chat, primary, api), false},
		{"ensure, a target", api, groupworkspace.EnsureCommand, ensure(chat, primary, api), true},
		{"ensure, above a target", projects, groupworkspace.EnsureCommand, ensure(chat, primary, api), true},
		{"ensure, the folder itself", folder, groupworkspace.EnsureCommand, ensure(chat, primary, api), true},
		{"ensure, a target nobody can link", filepath.Join(projects, "z"), groupworkspace.EnsureCommand, ensure(chat, primary, "relative"), false},
		{"ensure, not a chat id", filepath.Join(projects, "z"), groupworkspace.EnsureCommand, ensure("../x", primary), true},
		{"ensure, not JSON", filepath.Join(projects, "z"), groupworkspace.EnsureCommand, []byte("not json"), true},
		{"remove, an unrelated worktree", api, groupworkspace.RemoveCommand, remove, false},
		{"remove, the folder itself", folder, groupworkspace.RemoveCommand, remove, true},
		{"remove, not JSON", api, groupworkspace.RemoveCommand, []byte("not json"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gate := newTestRecoveryGate()
			lease, err := gate.acquire([]string{tc.leased})
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Release()
			release, err := beginCommand(gate, tc.command, tc.payload)
			if tc.refused {
				wantRefused(t, tc.name, release, err)
				return
			}
			wantAdmitted(t, tc.name, release, err)
		})
	}

	// A target whose path cannot be resolved stays unknown rather than
	// failing the command: the handler answers for that one link.
	file := filepath.Join(projects, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	release, err := beginCommand(newTestRecoveryGate(), groupworkspace.EnsureCommand, ensure(chat, primary, filepath.Join(file, "x")))
	wantAdmitted(t, "ensure of a target under a file", release, err)
}

// A deletion and a copy act on the whole tree under their path, so a worktree
// finalizing inside it still refuses them; elsewhere it does not.
// Find-and-replace stays unknown-scoped even with an explicit base directory.
func TestWholeTreeWritesStayRefusedAboveAFinalizingWorktree(t *testing.T) {
	root := t.TempDir()
	leased := filepath.Join(root, "projects", "worktree")
	parent := filepath.Dir(leased)
	elsewhere := filepath.Join(root, "elsewhere")
	copyPayload := func(src, dst string) []byte {
		b, _ := json.Marshal(map[string]string{"source": src, "destination": dst})
		return b
	}
	gate := newTestRecoveryGate()
	lease, err := gate.acquire([]string{leased})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()

	type call struct {
		what, command string
		payload       []byte
	}
	for _, c := range []call{
		{"fs.delete of the parent", "fs.delete", pathPayload("path", parent)},
		{"fs.copy from the parent", "fs.copy", copyPayload(parent, elsewhere)},
		{"fs.copy onto the parent", "fs.copy", copyPayload(elsewhere, parent)},
		{"fs.find_replace over the parent", "fs.find_replace", baseDirPayload(parent)},
		{"fs.find_replace elsewhere", "fs.find_replace", baseDirPayload(elsewhere)},
		{"fs.upload_begin under the parent", daemon.UploadBeginCommand, pathPayload("path", parent)},
		// No usable path: unknown, refused during any lease.
		{"fs.copy with no destination", "fs.copy", copyPayload(elsewhere, "")},
		{"fs.find_replace with no base", "fs.find_replace", []byte(`{"pattern":"x","replacement":"y"}`)},
		{"fs.search with a relative base", "fs.search", baseDirPayload("projects")},
		{"fs.glob with no base", "fs.glob", []byte(`{"pattern":"*.go"}`)},
		{"skills.read_file of a relative path", "skills.read_file", pathPayload("path", "SKILL.md")},
	} {
		release, err := beginCommand(gate, c.command, c.payload)
		wantRefused(t, c.what, release, err)
	}

	for _, c := range []call{
		{"fs.delete elsewhere", "fs.delete", pathPayload("path", elsewhere)},
		{"fs.copy elsewhere", "fs.copy", copyPayload(elsewhere, filepath.Join(root, "other"))},
	} {
		release, err := beginCommand(gate, c.command, c.payload)
		wantAdmitted(t, c.what, release, err)
	}
}

// A base directory beside a leased worktree can contain a matched file symlink
// into it. Admission must refuse find-and-replace before its handler can follow
// the symlink and write into the finalizing worktree.
func TestFindReplaceWithSymlinkIntoFinalizingWorktreeIsRefused(t *testing.T) {
	root := t.TempDir()
	leased := filepath.Join(root, "worktree")
	base := filepath.Join(root, "elsewhere")
	for _, dir := range []string{leased, base} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	target := filepath.Join(leased, "file.txt")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(base, "match.txt")); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{
		"pattern": "x", "replacement": "y",
		"opts": map[string]any{"base_dir": base, "file_glob": "*.txt"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if paths := recoveryCommandPaths("fs.find_replace", payload); len(paths) != 0 {
		t.Fatalf("find_replace scope = %v, want unknown", paths)
	}
	gate := newTestRecoveryGate()
	lease, err := gate.acquire([]string{leased})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	release, err := beginCommand(gate, "fs.find_replace", payload)
	wantRefused(t, "find_replace following a symlink into the leased worktree", release, err)
}

// Terminal input is admitted where its session's processes run: a shell in
// $HOME takes input while a worktree elsewhere finalizes, one inside it does
// not, and a session whose processes cannot be read stays refused.
func TestTerminalInputIsAdmittedWhereItsSessionRuns(t *testing.T) {
	root := t.TempDir()
	leased := filepath.Join(root, "worktrees", "wt")
	home := filepath.Join(root, "home")

	gate := newTestRecoveryGate()
	asked := 0
	cwds := func(dirs []string, ok bool) func(int) ([]string, bool) {
		return func(int) ([]string, bool) { asked++; return dirs, ok }
	}

	release, err := gate.beginTerminalInput(42, cwds(nil, false))
	wantAdmitted(t, "input with no finalization anywhere", release, err)
	if asked != 0 {
		t.Fatalf("the session was inspected %d times with no finalization running, want 0", asked)
	}

	lease, err := gate.acquire([]string{leased})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()

	release, err = gate.beginTerminalInput(42, cwds([]string{home, root}, true))
	wantAdmitted(t, "input to a shell in $HOME and its ancestor", release, err)

	release, err = gate.beginTerminalInput(42, cwds([]string{home, filepath.Join(leased, "src")}, true))
	wantRefused(t, "input to a session with a process inside the finalizing worktree", release, err)

	release, err = gate.beginTerminalInput(42, cwds(nil, false))
	wantRefused(t, "input to a session that cannot be read", release, err)

	release, err = gate.beginTerminalInput(42, cwds(nil, true))
	wantRefused(t, "input to a session with no processes", release, err)

	release, err = gate.beginTerminalInput(0, cwds([]string{home}, true))
	wantRefused(t, "input to an unknown session", release, err)
}

// A lease its holder never released stops refusing new work a grace period
// after its deadline: its holder can no longer pass a Check, so it protects
// nothing, and refusing for it would refuse until the daemon restarts.
func TestALeaseLongPastItsDeadlineNoLongerRefusesWork(t *testing.T) {
	gate := newTestRecoveryGate()
	lease, err := gate.acquire([]string{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()

	lease.deadline = time.Now().Add(-expiredLeaseGrace / 2)
	release, err := gate.begin(nil)
	wantRefused(t, "unscoped work just past the lease's deadline", release, err)

	lease.deadline = time.Now().Add(-expiredLeaseGrace - time.Second)
	release, err = gate.begin(nil)
	wantAdmitted(t, "unscoped work long past the lease's deadline", release, err)
}
