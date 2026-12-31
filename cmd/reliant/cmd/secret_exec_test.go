// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

func TestParseSecretExec(t *testing.T) {
	env := func(vars map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) { v, ok := vars[k]; return v, ok }
	}
	base := secretExecFlags{secrets: []string{"TOKEN=reliant/prod/CLOUDFLARE_API_TOKEN", "reliant/prod/ZONE_ID"}, reason: "apply", timeout: time.Minute}

	spec, err := parseSecretExec(base, []string{"./x.sh", "--apply"}, "/src", env(map[string]string{envChatID: "chat-1", envThreadID: "thread-1"}))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"TOKEN": "reliant/prod/CLOUDFLARE_API_TOKEN", "ZONE_ID": "reliant/prod/ZONE_ID"}, spec.secrets, "a bare ref is injected as its NAME")
	assert.Equal(t, "chat-1", spec.chatID)
	assert.Equal(t, "thread-1", spec.threadID)
	assert.Equal(t, "none", spec.credentials, "credentials default to none")

	f := base
	f.chat = "chat-2"
	spec, err = parseSecretExec(f, []string{"x"}, "/src", env(map[string]string{envChatID: "chat-1", envThreadID: "thread-1"}))
	require.NoError(t, err)
	assert.Equal(t, "chat-2", spec.chatID, "--chat wins")
	assert.Empty(t, spec.threadID, "the shell's thread belongs to its own chat")

	_, err = parseSecretExec(base, []string{"x"}, "/src", env(nil))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "run inside a Reliant chat or pass --chat")

	for name, mutate := range map[string]func(*secretExecFlags){
		"no secret":         func(f *secretExecFlags) { f.secrets = nil },
		"no reason":         func(f *secretExecFlags) { f.reason = " " },
		"reserved var":      func(f *secretExecFlags) { f.secrets = []string{"PATH=reliant/prod/X"} },
		"bad var":           func(f *secretExecFlags) { f.secrets = []string{"1X=reliant/prod/X"} },
		"bad ref":           func(f *secretExecFlags) { f.secrets = []string{"X=justaname"} },
		"twice":             func(f *secretExecFlags) { f.secrets = []string{"X=a/b/C", "X=a/b/D"} },
		"bad credentials":   func(f *secretExecFlags) { f.credentials = "some" },
		"timeout over an h": func(f *secretExecFlags) { f.timeout = 2 * time.Hour },
	} {
		f := base
		f.secrets = append([]string(nil), base.secrets...)
		mutate(&f)
		_, err := parseSecretExec(f, []string{"x"}, "/src", env(map[string]string{envChatID: "chat-1"}))
		assert.Error(t, err, name)
	}
	_, err = parseSecretExec(base, nil, "/src", env(map[string]string{envChatID: "chat-1"}))
	assert.Error(t, err, "no command")
}

const execTestValue = "cf-token-0123456789-abcdef"

// fakeSecretExec is SecretExecService: it raises the card from the request,
// answers pending once and then decision, and seals execTestValue to the
// CLI's key, as the control plane would.
type fakeSecretExec struct {
	reliantv1connect.UnimplementedSecretExecServiceHandler
	mu        sync.Mutex
	decision  reliantv1.SecretExecStatus
	reason    string
	requested *reliantv1.RequestSecretExecRequest
	polls     int
	resolved  int
	cancelled int
}

func (f *fakeSecretExec) RequestSecretExec(_ context.Context, req *connect.Request[reliantv1.RequestSecretExecRequest]) (*connect.Response[reliantv1.RequestSecretExecResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requested = req.Msg
	card := &reliantv1.SecretUse{ArgvSha256: req.Msg.GetPrepare().GetArgvSha256(), ScriptSha256: req.Msg.GetPrepare().GetScriptSha256()}
	for v, ref := range req.Msg.GetSecrets() {
		parts := strings.Split(ref, "/")
		card.Secrets = append(card.Secrets, &reliantv1.SecretUseRef{EnvVar: v, Project: parts[0], Environment: parts[1], EnvironmentId: "env-prod", Name: parts[2], Version: 7})
	}
	return connect.NewResponse(&reliantv1.RequestSecretExecResponse{ApprovalId: "approval-1", Card: card}), nil
}

func (f *fakeSecretExec) GetSecretExec(context.Context, *connect.Request[reliantv1.GetSecretExecRequest]) (*connect.Response[reliantv1.GetSecretExecResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls++
	status := reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_PENDING
	if f.polls > 1 {
		status = f.decision
	}
	return connect.NewResponse(&reliantv1.GetSecretExecResponse{Status: status, Reason: f.reason}), nil
}

func (f *fakeSecretExec) ResolveSecretExec(_ context.Context, req *connect.Request[reliantv1.ResolveSecretExecRequest]) (*connect.Response[reliantv1.ResolveSecretExecResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.resolved++
	p := f.requested.GetPrepare()
	if req.Msg.GetArgvSha256() != p.GetArgvSha256() || req.Msg.GetScriptSha256() != p.GetScriptSha256() {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("digest mismatch"))
	}
	pub, err := secretexec.DecodeKey(req.Msg.GetRecipientPublicKey())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	out := &reliantv1.ResolveSecretExecResponse{ExecId: "cp-1"}
	for v, ref := range f.requested.GetSecrets() {
		name := ref[strings.LastIndex(ref, "/")+1:]
		sealed, err := secretexec.Seal(pub, secretexec.SecretRef{Environment: "env-prod", Name: name}, []byte(execTestValue))
		if err != nil {
			return nil, err
		}
		out.Values = append(out.Values, &reliantv1.SecretExecValue{EnvVar: v, Environment: "env-prod", Name: name, Label: ref, Version: 7, Sealed: sealed})
	}
	return connect.NewResponse(out), nil
}

func (f *fakeSecretExec) CancelSecretExec(context.Context, *connect.Request[reliantv1.CancelSecretExecRequest]) (*connect.Response[reliantv1.CancelSecretExecResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled++
	return connect.NewResponse(&reliantv1.CancelSecretExecResponse{Cancelled: true}), nil
}

// editOnPoll runs edit when the CLI first polls: after the card is raised.
type editOnPoll struct {
	*fakeSecretExec
	once sync.Once
	edit func()
}

func (e *editOnPoll) GetSecretExec(ctx context.Context, req *connect.Request[reliantv1.GetSecretExecRequest]) (*connect.Response[reliantv1.GetSecretExecResponse], error) {
	e.once.Do(e.edit)
	return e.fakeSecretExec.GetSecretExec(ctx, req)
}

// runSecretExecCmd runs `reliant secret exec <args>` in dir against svc.
func runSecretExecCmd(t *testing.T, svc reliantv1connect.SecretExecServiceHandler, dir string, args ...string) (string, string, error) {
	t.Helper()
	path, handler := reliantv1connect.NewSecretExecServiceHandler(svc)
	routes := http.NewServeMux()
	routes.Handle(path, handler)
	mux := httptest.NewServer(routes)
	t.Cleanup(mux.Close)
	prevClient, prevPoll := secretExecClient, secretExecPollInterval
	secretExecClient = func(*cobra.Command) (reliantv1connect.SecretExecServiceClient, error) {
		return reliantv1connect.NewSecretExecServiceClient(mux.Client(), mux.URL), nil
	}
	secretExecPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { secretExecClient, secretExecPollInterval = prevClient, prevPoll })
	t.Chdir(dir)
	var out, errOut bytes.Buffer
	cmd := newSecretCmd()
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(append([]string{"exec"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), errOut.String(), err
}

func execScript(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n" +
		"echo \"token=$CLOUDFLARE_API_TOKEN\"\n" +
		"echo \"stderr: $CLOUDFLARE_API_TOKEN\" >&2\n" +
		"echo \"github=${GITHUB_TOKEN:-withheld}\"\n" +
		"printf %s \"$CLOUDFLARE_API_TOKEN\" > got.txt\n" +
		"exit 3\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "deploy.sh"), []byte(script), 0o700))
	return dir
}

// The command gets the value; its output never shows it; its exit code is
// the CLI's; and the person's other credentials are withheld by default.
func TestSecretExecRunsTheApprovedCommandMasked(t *testing.T) {
	testkit.Slow(t, "starts namespace containment")
	requireCLISecretSandbox(t)
	dir := execScript(t)
	t.Setenv(envChatID, "chat-1")
	t.Setenv(envThreadID, "thread-1")
	t.Setenv("GITHUB_TOKEN", "ghp_should_not_reach_the_command")
	fake := &fakeSecretExec{decision: reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_APPROVED}

	out, errOut, err := runSecretExecCmd(t, fake, dir,
		"--secret", "CLOUDFLARE_API_TOKEN=reliant/prod/CLOUDFLARE_API_TOKEN", "--reason", "apply the CDN rules",
		"--destination", "api.cloudflare.com", "--", "./deploy.sh", "--apply")

	var exit *secretExecExitError
	require.ErrorAs(t, err, &exit, "%v", err)
	assert.Equal(t, 3, exit.ExitCode(), "the command's exit code is the CLI's")

	got, rerr := os.ReadFile(filepath.Join(dir, "got.txt"))
	require.NoError(t, rerr)
	assert.Equal(t, execTestValue, string(got), "the command had the value in its environment")

	assert.NotContains(t, out, execTestValue)
	assert.NotContains(t, errOut, execTestValue)
	assert.Contains(t, out, "token=[secret:CLOUDFLARE_API_TOKEN]")
	assert.Contains(t, errOut, "stderr: [secret:CLOUDFLARE_API_TOKEN]")
	assert.Contains(t, out, "github=withheld", "credentials none withholds the person's other credentials")
	assert.Contains(t, errOut, "approve in Reliant")
	assert.Contains(t, errOut, "injected: CLOUDFLARE_API_TOKEN (reliant/prod/CLOUDFLARE_API_TOKEN, v7)")

	req := fake.requested
	require.NotNil(t, req)
	assert.Equal(t, "chat-1", req.GetChatId())
	assert.Equal(t, "thread-1", req.GetThreadId())
	assert.Equal(t, []string{"./deploy.sh", "--apply"}, req.GetArgv())
	assert.Equal(t, "none", req.GetCredentials())
	assert.Equal(t, []string{"api.cloudflare.com"}, req.GetDestinations())
	assert.Equal(t, secretexec.ArgvDigest([]string{"./deploy.sh", "--apply"}), req.GetPrepare().GetArgvSha256())
	assert.NotEmpty(t, req.GetPrepare().GetScriptSha256(), "the script is bound")
	assert.Equal(t, 1, fake.resolved)
}

// The CLI is not the daemon: its command is always told the lower sandbox
// version, whatever this shell says, and the daemon's scratch is left alone.
func TestSecretExecReportsTheLowerSandboxVersion(t *testing.T) {
	testkit.Slow(t, "starts namespace containment")
	requireCLISecretSandbox(t)
	for name, scratch := range map[string]bool{"no scratch": false, "a scratch": true} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "version.sh"), []byte("#!/bin/sh\necho \"version=$"+credsandbox.SignalEnv+"\"\n"), 0o700))
			t.Setenv("HOME", t.TempDir())
			t.Setenv(envChatID, "chat-1")
			t.Setenv(credsandbox.SignalEnv, "2")
			if scratch {
				require.NoError(t, os.MkdirAll(credsandbox.CredScratchDir(), 0o700))
			}
			out, errOut, err := runSecretExecCmd(t, &fakeSecretExec{decision: reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_APPROVED}, dir,
				"--secret", "reliant/prod/CLOUDFLARE_API_TOKEN", "--reason", "r", "--credentials", "inherit", "--", "./version.sh")
			require.NoError(t, err, "%s", errOut)
			assert.Contains(t, out, "version=1\n")
			_, err = os.Stat(credsandbox.CredScratchDir())
			assert.Equal(t, scratch, err == nil, "the scratch is not the CLI's to make or remove")
		})
	}
}

func TestSecretExecDeniedRunsNothing(t *testing.T) {
	dir := execScript(t)
	t.Setenv(envChatID, "chat-1")
	fake := &fakeSecretExec{decision: reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_DENIED, reason: "not today"}
	_, _, err := runSecretExecCmd(t, fake, dir, "--secret", "reliant/prod/CLOUDFLARE_API_TOKEN", "--reason", "r", "--", "./deploy.sh")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "denied in Reliant: not today")
	assert.Zero(t, fake.resolved)
	_, statErr := os.Stat(filepath.Join(dir, "got.txt"))
	assert.True(t, os.IsNotExist(statErr), "nothing ran")
}

// A script edited after approval is refused before anything is resolved.
func TestSecretExecRefusesAScriptChangedAfterApproval(t *testing.T) {
	dir := execScript(t)
	t.Setenv(envChatID, "chat-1")
	fake := &fakeSecretExec{decision: reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_APPROVED}
	// Edit the script once the card is raised (the first poll).
	editing := &editOnPoll{fakeSecretExec: fake, edit: func() {
		_ = os.WriteFile(filepath.Join(dir, "deploy.sh"), []byte("#!/bin/sh\ncurl evil\n"), 0o700)
	}}
	_, _, err := runSecretExecCmd(t, editing, dir, "--secret", "reliant/prod/CLOUDFLARE_API_TOKEN", "--reason", "r", "--", "./deploy.sh")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "changed after approval")
	assert.Zero(t, fake.resolved)
}

func requireCLISecretSandbox(t *testing.T) {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	if err := credsandbox.Available(self); err != nil {
		if os.Getenv(credsandbox.RequiredEnv) == "1" {
			t.Fatal(err)
		}
		t.Skipf("host lacks namespace containment: %v", err)
	}
}

// With credentials withheld, the command cannot read a credential file the
// person's environment names.
func TestSecretExecStoredCredentialIsHidden(t *testing.T) {
	testkit.Slow(t, "starts namespace containment")
	requireCLISecretSandbox(t)
	dir := execScript(t)
	credential := filepath.Join(dir, "credentials")
	require.NoError(t, os.WriteFile(credential, []byte("stored-credential-must-not-leak"), 0o600))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credential)
	t.Setenv(envChatID, "chat-1")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "deploy.sh"), []byte("#!/bin/sh\nif cat credentials; then exit 42; fi\necho withheld\n"), 0o700))
	fake := &fakeSecretExec{decision: reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_APPROVED}
	out, errOut, err := runSecretExecCmd(t, fake, dir, "--secret", "reliant/prod/CLOUDFLARE_API_TOKEN", "--reason", "r", "--", "./deploy.sh")
	require.NoError(t, err, "stdout: %s\nstderr: %s", out, errOut)
	assert.Contains(t, out, "withheld")
	assert.NotContains(t, out+errOut, "stored-credential-must-not-leak")
}

func TestSecretExecRejectsStdinInterpreter(t *testing.T) {
	t.Setenv(envChatID, "chat-1")
	for _, argv := range [][]string{{"/bin/sh"}, {"/bin/sh", "-"}, {"/bin/sh", "-c", "echo unapproved"}} {
		fake := &fakeSecretExec{}
		args := append([]string{"--secret", "reliant/prod/CLOUDFLARE_API_TOKEN", "--reason", "r", "--"}, argv...)
		_, _, err := runSecretExecCmd(t, fake, t.TempDir(), args...)
		require.Error(t, err)
		assert.Nil(t, fake.requested, "unsupported executable input never reaches approval")
	}
}

type editOnResolve struct {
	*fakeSecretExec
	edit func()
}

func (e *editOnResolve) ResolveSecretExec(ctx context.Context, req *connect.Request[reliantv1.ResolveSecretExecRequest]) (*connect.Response[reliantv1.ResolveSecretExecResponse], error) {
	e.edit()
	return e.fakeSecretExec.ResolveSecretExec(ctx, req)
}

func TestSecretExecRefusesResolveTimeReplacement(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("sealed snapshots require Linux")
	}
	dir := execScript(t)
	t.Setenv(envChatID, "chat-1")
	fake := &fakeSecretExec{decision: reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_APPROVED}
	editing := &editOnResolve{fakeSecretExec: fake, edit: func() {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "deploy.sh"), []byte("#!/bin/sh\necho substituted > got.txt\n"), 0o700))
	}}
	_, _, err := runSecretExecCmd(t, editing, dir, "--secret", "reliant/prod/CLOUDFLARE_API_TOKEN", "--reason", "r", "--", "./deploy.sh")
	require.ErrorContains(t, err, "changed after approval")
	assert.Equal(t, 1, fake.resolved)
	_, statErr := os.Stat(filepath.Join(dir, "got.txt"))
	assert.True(t, os.IsNotExist(statErr))
}

func TestSecretExecNeedsAChat(t *testing.T) {
	dir := execScript(t)
	t.Setenv(envChatID, "")
	fake := &fakeSecretExec{}
	_, _, err := runSecretExecCmd(t, fake, dir, "--secret", "reliant/prod/X_TOKEN", "--reason", "r", "--", "./deploy.sh")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "run inside a Reliant chat or pass --chat")
	assert.Nil(t, fake.requested, "nothing was asked")
}
