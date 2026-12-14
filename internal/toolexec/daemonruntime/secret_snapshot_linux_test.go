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

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/heavyjob"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

// requireSecretContainment skips a test that runs a secret exec for real on a
// host that cannot build its namespaces (secret exec fails closed there, and
// TestMain's DispatchForTest has turned the sandbox off), unless the run
// requires the sandbox (credsandbox.RequiredEnv), which fails instead.
func requireSecretContainment(t *testing.T) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	reason := ""
	if !credsandbox.Enabled() {
		reason = "the sandbox is off in this test binary"
	} else if err := credsandbox.Available(self); err != nil {
		reason = err.Error()
	}
	if reason == "" {
		return
	}
	if os.Getenv(credsandbox.RequiredEnv) == "1" { //nolint:forbidigo // the gate's explicit request, not the host's state
		t.Fatalf("%s=1 but host lacks PID namespace containment: %s", credsandbox.RequiredEnv, reason)
	}
	t.Skipf("host lacks PID namespace containment: %s", reason)
}

func TestSecretSnapshotPreservesOperands(t *testing.T) {
	dir := t.TempDir()
	script := writeScript(t, dir, "script.sh", "true")
	output := filepath.Join(dir, "output")
	if err := os.WriteFile(output, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, argv := range [][]string{{script, output}, {"/bin/sh", script, output}, {"/bin/sh", "-e", script, output}} {
		prep := prepareExec(t, secretexec.PrepareRequest{Argv: argv, WorkingDir: dir, Keygen: true})
		req := daemon.RunCommandRequest{Argv: argv, WorkingDir: dir, SecretEnv: sealedEnv(t, prep, "TOKEN", testSecretRef, testSecretValue)}
		bound, files, snapshots, err := snapshotSecretExec(req)
		if err != nil {
			t.Fatal(err)
		}
		closeSecretSnapshots(files)
		for i := range argv {
			if bound[i] != argv[i] {
				t.Fatalf("operand rewritten: %q != %q", bound, argv)
			}
		}
		for _, snapshot := range snapshots {
			if snapshot.Path == output {
				t.Fatal("writable output snapshotted")
			}
		}
		if snapshots[len(snapshots)-1].Path != script {
			t.Fatal("script not snapshotted at original path")
		}
	}
}

func TestSecretSnapshotReplacementAfterVerification(t *testing.T) {
	testkit.Slow(t, "starts namespace and heavy-slot subprocess wrappers")
	requireSecretContainment(t)
	for _, heavy := range []bool{false, true} {
		t.Run(map[bool]string{false: "direct", true: "heavy"}[heavy], func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "resource"), []byte("adjacent"), 0o600); err != nil {
				t.Fatal(err)
			}
			output := filepath.Join(dir, "output")
			if err := os.WriteFile(output, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			script := writeScript(t, dir, "approved.sh", `printf 'approved:%s:' "$TOKEN"
cat "$(dirname "$0")/resource"
printf updated > "$1"
printf created > "$(dirname "$0")/receipt.sha256"`)
			argv := []string{"/bin/sh", script, output}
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
			if !strings.Contains(string(out), "approved:"+testSecretValue+":adjacent") || strings.Contains(string(out), "replacement:") {
				t.Fatalf("unapproved bytes ran or adjacent resource lost: %s", out)
			}
			if got, err := os.ReadFile(output); err != nil || string(got) != "updated" {
				t.Fatalf("original output not updated: %q, %v", got, err)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "receipt.sha256")); err != nil || string(got) != "created" {
				t.Fatalf("new output not published: %q, %v", got, err)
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
	// Traversal directories have private entries in a secret exec. Pre-create
	// the outputs so the sandbox writes the same inodes the host checks.
	for _, name := range []string{"ready", "child.lock"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := writeScript(t, dir, "fork.sh", `flock -x child.lock -c 'echo ready > ready; exec sleep 600' </dev/null >/dev/null 2>&1 &
while [ ! -s ready ]; do :; done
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
	if ready, err := os.ReadFile(filepath.Join(dir, "ready")); err != nil || string(ready) != "ready\n" {
		t.Fatalf("descendant did not signal readiness: %q, %v", ready, err)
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
