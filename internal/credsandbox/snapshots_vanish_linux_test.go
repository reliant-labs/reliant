// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// snapshotChange is what the init does to the host's files, as another process
// would, each time it is at Step with At: it removes Path, and with "replace"
// puts Path+".new" in its place, with "churn" a new file.
type snapshotChange struct{ Step, At, Path, Do string }

const snapshotChangeEnv = "CREDSANDBOX_TEST_SNAPSHOT_CHANGE"

// The init is this test binary; Dispatch, in TestMain, never returns in it.
func init() {
	raw := os.Getenv(snapshotChangeEnv)
	if raw == "" {
		return
	}
	var c snapshotChange
	must := func(err error) {
		if err != nil {
			fmt.Fprintln(os.Stderr, "the test's change failed:", err)
			os.Exit(99)
		}
	}
	must(json.Unmarshal([]byte(raw), &c))
	dir, name := filepath.Split(c.Path)
	var host *os.Root // of dir: from the mounts on, its path is the private one
	snapshotStep = func(step, at string) {
		if step == "listed" && at == filepath.Clean(dir) {
			var err error
			host, err = os.OpenRoot(dir)
			must(err)
		}
		if step != c.Step || at != c.At {
			return
		}
		must(host.RemoveAll(name))
		switch c.Do {
		case "replace":
			must(host.Rename(name+".new", name))
		case "churn":
			must(host.WriteFile(name, []byte("churned"), 0o600))
		}
	}
}

// approvedSnapshot is content as a sealed file for ExtraFiles, to be found at
// path.
func approvedSnapshot(t *testing.T, path, content string) (*os.File, Snapshot) {
	t.Helper()
	fd, err := unix.MemfdCreate("approved", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	require.NoError(t, err)
	f := os.NewFile(uintptr(fd), "approved")
	t.Cleanup(func() { _ = f.Close() })
	_, err = f.WriteString(content)
	require.NoError(t, err)
	_, err = unix.FcntlInt(f.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_WRITE|unix.F_SEAL_GROW|unix.F_SEAL_SHRINK|unix.F_SEAL_SEAL)
	require.NoError(t, err)
	_, err = f.Seek(0, 0)
	require.NoError(t, err)
	return f, Snapshot{FD: 3, Path: path}
}

// Other processes delete and replace files beside an approved script while its
// view of the directories is made. That does not stop the command, which sees
// each as it is or not at all, and what it writes under a name that went is
// kept. A part of the approved path that went or was replaced does stop it.
func TestSnapshotsWhileFilesDisappear(t *testing.T) {
	requireSandbox(t)
	const listed, pinned = "listed", "pinned"
	const script, throughLink = "scripts/approved.sh", "link/approved.sh"
	for name, tc := range map[string]struct {
		step, path, do string
		approved       string // the approved path; empty: script
		refused        string // what the refusal says; empty: the command runs
		sees           string // what the command finds at path; "made": nothing, and it makes it
	}{
		"a file goes after the listing":        {step: listed, path: "file", do: "remove", sees: "made"},
		"a file goes after it was opened":      {step: pinned, path: "file", do: "remove", sees: "made"},
		"a directory goes after the listing":   {step: listed, path: "directory", do: "remove", sees: "made"},
		"a directory goes after it was opened": {step: pinned, path: "directory", do: "remove", sees: "made"},
		"a file is replaced, listed":           {step: listed, path: "file", do: "replace", sees: "new"},
		"a file is replaced, opened":           {step: pinned, path: "file", do: "replace", sees: "new"},
		"a file becomes a directory":           {step: pinned, path: "to-directory", do: "replace", sees: "in the directory"},
		"a file becomes a link":                {step: pinned, path: "to-link", do: "replace", sees: "linked"},
		"a file is replaced all the time":      {step: "mounting", path: "file", do: "churn", sees: "nothing"},

		"the script's directory goes, listed": {step: listed, path: "scripts", do: "remove", refused: "no such file or directory"},
		"the script's directory goes, opened": {step: pinned, path: "scripts", do: "remove", refused: "no such file or directory"},
		"the script's directory is replaced":  {step: pinned, path: "scripts", do: "replace", refused: "was replaced"},
		"the script goes, listed":             {step: listed, path: script, do: "remove", refused: "no such file or directory"},
		"the script goes, opened":             {step: pinned, path: script, do: "remove", refused: "no such file or directory"},
		"the script is replaced":              {step: pinned, path: script, do: "replace", refused: "was replaced"},
		"the script is replaced all the time": {step: "mounting", path: script, do: "churn", refused: "no such file or directory"},

		// The path names link; that it leads through scripts is known only once
		// the directory holding both is private.
		"behind a link, the directory goes":            {approved: throughLink, step: pinned, path: "scripts", do: "remove", refused: "no such file or directory"},
		"behind a link, the directory is replaced":     {approved: throughLink, step: pinned, path: "scripts", do: "replace", refused: "was replaced"},
		"behind a link, the script is replaced":        {approved: throughLink, step: pinned, path: script, do: "replace", refused: "was replaced"},
		"the link on the way goes":                     {approved: throughLink, step: listed, path: "link", do: "remove", refused: "no such file or directory"},
		"behind a link, a file beside the script goes": {approved: throughLink, step: pinned, path: "scripts/beside", do: "remove", sees: "made"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			path := filepath.Join(root, tc.path)
			approved := filepath.Join(root, script)
			if tc.approved != "" {
				approved = filepath.Join(root, tc.approved)
			}
			for _, dir := range []string{"directory", "scripts", "scripts.new", "to-directory.new"} {
				require.NoError(t, os.Mkdir(filepath.Join(root, dir), 0o700))
			}
			for file, content := range map[string]string{
				"file": "old", "file.new": "new", "to-directory": "old", "to-directory.new/f": "in the directory",
				"to-link": "old", "target": "linked", "scripts/beside": "old",
				script: "", script + ".new": "echo unapproved", "scripts.new/approved.sh": "echo unapproved",
			} {
				require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte(content), 0o600))
			}
			require.NoError(t, os.Symlink("scripts", filepath.Join(root, "link")))
			require.NoError(t, os.Symlink("target", filepath.Join(root, "to-link.new")))
			at := filepath.Dir(path)
			if tc.step == "mounting" {
				at = path
			}
			change, err := json.Marshal(snapshotChange{Step: tc.step, At: at, Path: path, Do: tc.do})
			require.NoError(t, err)

			// It shows what is at path, or makes it when told to.
			file, snapshot := approvedSnapshot(t, approved, `printf ran:
if [ -d "$1" ]; then cat "$1"/*; elif [ -e "$1" ]; then cat "$1"; elif [ "$2" = made ]; then printf made | tee "$1"; else printf nothing; fi`)
			cmd := exec.Command("/bin/sh", approved, path, tc.sees)
			cmd.Dir, cmd.ExtraFiles = root, []*os.File{file}
			cmd.Env = []string{"PATH=/usr/bin:/bin", snapshotChangeEnv + "=" + string(change)}
			require.Empty(t, WrapSecret(cmd, "inherit", Writable{}, []Snapshot{snapshot}))
			defer Release(cmd)
			// With -cover the init, this test binary, warns on stderr as it ends.
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err = cmd.Run()
			both := stdout.String() + stderr.String()

			if tc.refused != "" {
				require.Error(t, err, "%s", both)
				require.Equal(t, RefusedExitCode, cmd.ProcessState.ExitCode(), "%s", both)
				require.Contains(t, both, tc.refused)
				require.NotContains(t, both, "ran:")
				require.NotContains(t, both, "unapproved")
				return
			}
			require.NoError(t, err, "%s", both)
			require.Equal(t, "ran:"+tc.sees, stdout.String(), "%s", both)
			if tc.sees == "made" {
				got, err := os.ReadFile(path)
				require.NoError(t, err, "the command's output under the name that went was not kept")
				require.Equal(t, "made", string(got))
			}
		})
	}
}

// A name that came back on the host while the command ran is not overwritten by
// what the command made under it.
func TestSnapshotOutputsNeverOverwrite(t *testing.T) {
	hostDir, viewDir := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(hostDir, "back"), []byte("host"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(viewDir, "back"), []byte("command"), 0o600))
	host, err := os.OpenRoot(hostDir)
	require.NoError(t, err)
	view, err := os.OpenRoot(viewDir)
	require.NoError(t, err)
	outputs := []snapshotOutput{{host: host, view: view, existing: map[string]bool{}}}
	defer closeSnapshotOutputs(outputs)
	require.ErrorIs(t, publishSnapshotOutputs(outputs), os.ErrExist)
	got, err := os.ReadFile(filepath.Join(hostDir, "back"))
	require.NoError(t, err)
	require.Equal(t, "host", string(got))
}
