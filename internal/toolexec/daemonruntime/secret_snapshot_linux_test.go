// Copyright (c) 2026 Reliant Labs
//go:build linux

package daemonruntime

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/heavyjob"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

func requireSecretContainment(t *testing.T) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !credsandbox.Enabled() {
		t.Skip("host lacks PID namespace containment")
	}
	if err := credsandbox.Available(self); err != nil {
		t.Skipf("host lacks PID namespace containment: %v", err)
	}
}

func TestSecretSnapshotReplacementAfterVerification(t *testing.T) {
	requireSecretContainment(t)
	for _, heavy := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "heavy"}[heavy], func(t *testing.T) {
			dir := t.TempDir()
			script := writeScript(t, dir, "approved.sh", `printf 'approved:%s' "$TOKEN"`)
			argv := []string{"/bin/sh", script}
			prep := prepareExec(t, secretexec.PrepareRequest{Argv: argv, WorkingDir: dir, Keygen: true})
			req := daemon.RunCommandRequest{Argv: argv, WorkingDir: dir, SecretEnv: sealedEnv(t, prep, "TOKEN", testSecretRef, testSecretValue)}
			if err := checkSecretExec(context.Background(), req); err != nil {
				t.Fatal(err)
			}
			bound, files, snapshots, err := snapshotSecretExec(req)
			if err != nil {
				t.Fatal(err)
			}
			defer closeSecretSnapshots(files)
			// Deterministically mutate after verification and snapshotting, before
			// any wrapper or child has started. Neither wrapper may reopen this path.
			writeScript(t, dir, "approved.sh", `printf 'replacement:%s' "$TOKEN"`)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bound[0], bound[1:]...)
			cmd.WaitDelay = time.Second
			cmd.Dir, cmd.Env, cmd.ExtraFiles = dir, []string{"PATH=/usr/bin:/bin", "FORGE_SLOT_LANE=express", "TOKEN=" + testSecretValue}, files
			if heavy {
				self, _ := os.Executable()
				// Keep the helper visible through private /tmp without loading
				// the instrumented test binary into memory a second time. Under
				// the check's concurrent packages that copy can exhaust memory.
				helper := filepath.Join(dir, "slot-helper")
				if err := os.Link(self, helper); err != nil {
					t.Fatal(err)
				}
				self = helper
				cmd.Path = self
				cmd.Args = append([]string{self, heavyjob.WrapperArg, "--dir", filepath.Join(dir, "slots"), "--"}, bound...)
			}
			if refusal := credsandbox.WrapSecret(cmd, "inherit", credsandbox.Writable{}, snapshots); refusal != "" {
				t.Fatal(refusal)
			}
			defer credsandbox.Release(cmd)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if !strings.Contains(string(out), "approved:"+testSecretValue) || strings.Contains(string(out), "replacement:") {
				t.Fatalf("unapproved bytes ran: %s", out)
			}
		})
	}
}

func TestSecretExecKillsRedirectedDescendant(t *testing.T) {
	requireSecretContainment(t)
	dir := t.TempDir()
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock unavailable")
	}
	script := writeScript(t, dir, "fork.sh", `flock -x child.lock -c 'echo ready > ready; exec sleep 600' </dev/null >/dev/null 2>&1 &
while [ ! -f ready ]; do :; done
`)
	argv := []string{script}
	prep := prepareExec(t, secretexec.PrepareRequest{Argv: argv, WorkingDir: dir, Keygen: true})
	req := daemon.RunCommandRequest{Argv: argv, WorkingDir: dir, Credentials: "inherit", SecretEnv: sealedEnv(t, prep, testSecretVar, testSecretRef, testSecretValue)}
	payload, _ := json.Marshal(req)
	raw, err := handleExecRun(context.Background(), payload)
	if err != nil {
		t.Fatal(err)
	}
	var result daemon.CommandResult
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	if result.ExitCode != 0 {
		t.Fatalf("%+v", result)
	}
	if _, err := os.Stat(filepath.Join(dir, "ready")); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(dir, "child.lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatalf("secret-bearing descendant survived completion: %v", err)
	}
}
