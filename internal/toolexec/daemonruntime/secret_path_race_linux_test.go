// Copyright (c) 2026 Reliant Labs
//go:build linux

package daemonruntime

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/heavyjob"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

// secretRunLimit only ends a command that hangs. How long one takes is not
// under test: on a busy machine its sandbox alone took over 10 seconds to start.
const secretRunLimit = 2 * time.Minute

// secretRunStopped fails the test for a command that ended with err, saying
// what it had reached. A replacement that ran is reported as that, however the
// command ended.
func secretRunStopped(t *testing.T, ctx context.Context, phase string, err error, stdout, stderr string) {
	t.Helper()
	if strings.Contains(stdout, "replacement") {
		t.Fatalf("unapproved bytes ran: %q (%v): %s", stdout, err, stderr)
	}
	if ctx.Err() != nil {
		t.Fatalf("too slow, nothing was judged: after %s still %s (%v): %q %s", secretRunLimit, phase, err, stdout, stderr)
	}
	t.Fatalf("%s: %v: %q %s", phase, err, stdout, stderr)
}

func TestSecretSnapshotTraversalAfterInstallation(t *testing.T) {
	testkit.Slow(t, "namespace and heavy-slot subprocess wrappers")
	requireSecretContainment(t)
	for _, heavy := range []bool{false, true} {
		for _, symlink := range []bool{false, true} {
			t.Run(fmt.Sprintf("heavy=%v/symlink=%v", heavy, symlink), func(t *testing.T) {
				root := t.TempDir()
				dir := filepath.Join(root, "scripts")
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				real := writeScript(t, dir, "approved.sh", "printf approved")
				script := real
				if symlink {
					script = filepath.Join(root, "link.sh")
					if err := os.Symlink(real, script); err != nil {
						t.Fatal(err)
					}
				}
				argv := []string{"/bin/sh", script}
				prep := prepareExec(t, secretexec.PrepareRequest{Argv: argv, WorkingDir: root, Keygen: true})
				req := daemon.RunCommandRequest{Argv: argv, WorkingDir: root, SecretEnv: sealedEnv(t, prep, "TOKEN", testSecretRef, testSecretValue)}
				bound, files, snapshots, err := snapshotSecretExec(req)
				if err != nil {
					t.Fatal(err)
				}
				defer closeSecretSnapshots(files)
				ctx, cancel := context.WithTimeout(context.Background(), secretRunLimit)
				defer cancel()
				// This harness barrier runs inside the final namespace, AFTER installation.
				// Only after the host replaces the path does it start the approved argv.
				args := append([]string{"/bin/sh", "-c", `echo installed; read release; exec "$@"`, "barrier"}, bound...)
				cmd := exec.CommandContext(ctx, args[0], args[1:]...)
				cmd.Dir, cmd.Env, cmd.ExtraFiles = root, []string{"PATH=/usr/bin:/bin", "FORGE_SLOT_LANE=express", "TOKEN=" + testSecretValue}, files
				cmd.WaitDelay = time.Second
				if heavy {
					self, _ := os.Executable()
					helper := filepath.Join(root, "slot-helper")
					if err := os.Link(self, helper); err != nil {
						t.Fatal(err)
					}
					cmd.Path = helper
					cmd.Args = append([]string{helper, heavyjob.WrapperArg, "--dir", filepath.Join(root, "slots"), "--"}, args...)
				}
				if refusal := credsandbox.WrapSecret(cmd, "inherit", credsandbox.Writable{}, snapshots); refusal != "" {
					t.Fatal(refusal)
				}
				defer credsandbox.Release(cmd)
				stdout, err := cmd.StdoutPipe()
				if err != nil {
					t.Fatal(err)
				}
				stdin, err := cmd.StdinPipe()
				if err != nil {
					t.Fatal(err)
				}
				var stderr strings.Builder
				cmd.Stderr = &stderr
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				reader := bufio.NewReader(stdout)
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						_ = cmd.Wait()
						secretRunStopped(t, ctx, "starting the sandbox and installing the approved files", err, line, stderr.String())
					}
					if strings.TrimSpace(line) == "installed" {
						break
					}
				}
				if symlink {
					evil := writeScript(t, root, "evil.sh", "printf replacement")
					if err := os.Remove(script); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(evil, script); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := os.Rename(dir, dir+"-old"); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(dir, 0o700); err != nil {
						t.Fatal(err)
					}
					writeScript(t, dir, "approved.sh", "printf replacement")
				}
				_, _ = fmt.Fprintln(stdin, "release")
				_ = stdin.Close()
				var out strings.Builder
				_, readErr := io.Copy(&out, reader)
				if err := cmd.Wait(); err != nil {
					secretRunStopped(t, ctx, "running the approved command after the path was replaced", err, out.String(), stderr.String())
				}
				if readErr != nil || out.String() != "approved" {
					t.Fatalf("unapproved traversal: %q (%v)", out.String(), readErr)
				}
			})
		}
	}
}
