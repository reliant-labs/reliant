// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/secretmask"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonruntime"
)

// `reliant secret exec` runs one command, here, with stored secrets in its
// environment, after a person approves that exact use on a secret_use card
// (the card run_with_secrets raises). The CLI never resolves on its own
// authority: every agent shell on this machine holds the same login, so it
// only asks (SecretExecService.RequestSecretExec), waits for a person to
// decide the card in the app, and then resolves the values sealed to a key
// it made for this one run. It is the child's parent: it masks the values out
// of the child's output and zeroes its opened copies when the child exits.
//
// It signs in with this machine's daemon credential, which names the machine
// on the card and the ticket.

const (
	// envChatID and envThreadID are what an agent shell carries
	// (tools.ChatIDEnv, tools.ThreadIDEnv).
	envChatID   = tools.ChatIDEnv
	envThreadID = tools.ThreadIDEnv
)

// secretExecPollInterval is how often the CLI asks whether the card was
// decided; tests shorten it.
var secretExecPollInterval = 2 * time.Second

// secretExecClient is SecretExecService as this machine's daemon credential;
// tests replace it.
var secretExecClient = func(cmd *cobra.Command) (reliantv1connect.SecretExecServiceClient, error) {
	conn, err := secretExecConnection(cmd)
	if err != nil {
		return nil, err
	}
	return reliantv1connect.NewSecretExecServiceClient(conn.HTTPClient(), conn.ServerURL), nil
}

// secretExecConnection prefers this machine's signed-in daemon credential
// (the --daemon-session one): only a credential bound to a machine is
// accepted. Without one it falls back to RELIANT_TOKEN or the login, which
// the server refuses with the reason unless it too is bound to a machine.
func secretExecConnection(cmd *cobra.Command) (*cliconn.Connection, error) {
	conn, err := cliconn.ResolveServer(cmd)
	if err != nil {
		return nil, err
	}
	if conn.EnvToken == "" {
		if creds, err := auth.ReadDaemonCredentials(conn.ServerURL, ""); err == nil && creds != nil && strings.TrimSpace(creds.PAT) != "" &&
			(creds.ExpiresAt == nil || creds.ExpiresAt.After(time.Now())) {
			conn.Token, conn.TokenFrom = creds.PAT, "daemon-session (this machine's daemon credential)"
			return conn, nil
		}
	}
	return cliconn.ResolveConnection(cmd)
}

type secretExecFlags struct {
	secrets      []string
	chat         string
	credentials  string
	destinations []string
	reason       string
	timeout      time.Duration
}

// secretExecSpec is a parsed `reliant secret exec`.
type secretExecSpec struct {
	argv         []string
	workingDir   string
	secrets      map[string]string // ENV_VAR -> ref
	chatID       string
	threadID     string
	credentials  string
	destinations []string
	reason       string
	timeout      time.Duration
}

func newSecretExecCmd() *cobra.Command {
	var f secretExecFlags
	cmd := &cobra.Command{
		Use:   "exec --secret VAR=<project>/<env>/<NAME> [flags] -- <command> [args...]",
		Short: "Run a command with stored secrets in its environment, after a person approves it",
		Long: `Run one command, on this machine, with stored secrets in its environment,
after a person approves that exact use in the Reliant app.

The command raises a "run a command with stored secrets" card in a chat you
own: the chat this shell runs in (RELIANT_CHAT_ID, set in an agent's shell),
or --chat. The card shows the command, the files it runs and their digests,
each secret and its version, this machine, and your reason. Someone must
approve it in the Reliant app; nothing here, and no token, can approve it.

Once approved, the secrets are resolved sealed to a key made for this one run,
the command runs directly (no shell) with them appended to its environment,
and every value is masked out of its output. The exit code is the command's.
If the command or a file it names changes after approval, nothing runs.

--secret VAR=<project>/<env>/<NAME> injects that secret as VAR;
--secret <project>/<env>/<NAME> injects it as NAME. Find names with
'reliant secret list'.

--credentials none (the default) withholds your other GitHub, git, ssh and
cloud credentials from the command; inherit passes this shell's environment.

The value is on this machine while the command runs, and the command can print
(masked here) or send it. It needs this machine's Reliant daemon signed in.`,
		Example: `  reliant secret exec --secret CLOUDFLARE_API_TOKEN=reliant/prod/CLOUDFLARE_API_TOKEN \
    --destination api.cloudflare.com --reason "apply the CDN cache rules" \
    -- scripts/downloads-cdn.sh --apply`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if dash := cmd.ArgsLenAtDash(); dash > 0 {
				return fmt.Errorf("put the command after --: reliant secret exec [flags] -- <command> (got %q before it)", strings.Join(args[:dash], " "))
			}
			wd, err := os.Getwd()
			if err != nil {
				return fmt.Errorf("reading the working directory: %w", err)
			}
			spec, err := parseSecretExec(f, args, wd, os.LookupEnv) //nolint:forbidigo // the agent shell's chat and thread, not configuration
			if err != nil {
				return err
			}
			client, err := secretExecClient(cmd)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runSecretExec(ctx, client, spec, secretExecIO{in: cmd.InOrStdin(), out: cmd.OutOrStdout(), err: cmd.ErrOrStderr()})
		},
	}
	cmd.Flags().StringArrayVar(&f.secrets, "secret", nil, "VAR=<project>/<env>/<NAME>, or <project>/<env>/<NAME> to inject it as NAME (repeatable)")
	cmd.Flags().StringVar(&f.chat, "chat", "", "the chat to raise the card in (default: $"+envChatID+", set in an agent's shell)")
	cmd.Flags().StringVar(&f.credentials, "credentials", daemonpolicy.CredentialsNone, "none: withhold your other credentials from the command; inherit: pass this shell's environment")
	cmd.Flags().StringArrayVar(&f.destinations, "destination", nil, "a host the command sends the secret to; shown on the card as declared, not enforced (repeatable)")
	cmd.Flags().StringVar(&f.reason, "reason", "", "why the command needs these secrets, shown on the card (required)")
	cmd.Flags().DurationVar(&f.timeout, "timeout", 10*time.Minute, "how long to wait for a person to decide the card (at most 1h)")
	return cmd
}

// parseSecretExec checks the flags and argv, and reads the chat from
// --chat or the agent shell's environment.
func parseSecretExec(f secretExecFlags, argv []string, workingDir string, lookupEnv func(string) (string, bool)) (secretExecSpec, error) {
	spec := secretExecSpec{
		argv: argv, workingDir: workingDir, secrets: map[string]string{},
		destinations: f.destinations, reason: strings.TrimSpace(f.reason), timeout: f.timeout,
	}
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return spec, errors.New("no command: reliant secret exec --secret VAR=<project>/<env>/<NAME> -- <command> [args...]")
	}
	if len(f.secrets) == 0 {
		return spec, errors.New("--secret is required: VAR=<project>/<env>/<NAME> ('reliant secret list' names them)")
	}
	for _, s := range f.secrets {
		envVar, ref, ok := strings.Cut(strings.TrimSpace(s), "=")
		if !ok {
			ref = envVar
			parts := strings.Split(ref, "/")
			envVar = parts[len(parts)-1]
		}
		if strings.Count(ref, "/") < 1 || strings.Count(ref, "/") > 2 {
			return spec, fmt.Errorf("--secret %q: use VAR=<project>/<env>/<NAME> or <project>/<env>/<NAME>", s)
		}
		if err := secretexec.CheckEnvVar(envVar); err != nil {
			return spec, fmt.Errorf("--secret %q: %s", s, strings.TrimPrefix(err.Error(), "secretexec: "))
		}
		if _, dup := spec.secrets[envVar]; dup {
			return spec, fmt.Errorf("--secret names %s twice", envVar)
		}
		spec.secrets[envVar] = ref
	}
	switch c := strings.ToLower(strings.TrimSpace(f.credentials)); c {
	case "", daemonpolicy.CredentialsNone:
		spec.credentials = daemonpolicy.CredentialsNone
	case "inherit":
		spec.credentials = "inherit"
	default:
		return spec, fmt.Errorf("--credentials %q is not one of none, inherit", f.credentials)
	}
	if spec.reason == "" {
		return spec, errors.New("--reason is required: say why the command needs these secrets (it is shown on the card)")
	}
	if spec.timeout <= 0 || spec.timeout > time.Hour {
		return spec, errors.New("--timeout must be between 1s and 1h")
	}
	spec.chatID = strings.TrimSpace(f.chat)
	envChat, _ := lookupEnv(envChatID)
	envChat = strings.TrimSpace(envChat)
	if spec.chatID == "" {
		spec.chatID = envChat
	}
	if spec.chatID == "" {
		return spec, errors.New("reliant secret exec needs a chat for its approval card: run inside a Reliant chat or pass --chat")
	}
	if spec.chatID == envChat {
		// The agent shell's own thread, so the card shows where it asked.
		thread, _ := lookupEnv(envThreadID)
		spec.threadID = strings.TrimSpace(thread)
	}
	return spec, nil
}

// secretExecIO is the command's own streams; the child gets them, masked.
type secretExecIO struct {
	in       io.Reader
	out, err io.Writer
}

// secretExecExitError carries the child's exit code out unchanged.
type secretExecExitError struct{ code int }

func (e *secretExecExitError) Error() string { return fmt.Sprintf("command exited %d", e.code) }

// ExitCode is the process exit code the CLI's main returns.
func (e *secretExecExitError) ExitCode() int { return e.code }

func runSecretExec(ctx context.Context, client reliantv1connect.SecretExecServiceClient, spec secretExecSpec, stdio secretExecIO) error {
	prep, err := daemonruntime.DescribeLocalSecretExec(ctx, spec.argv, spec.workingDir)
	if err != nil {
		return fmt.Errorf("inspecting the command: %w", err)
	}
	asked, err := client.RequestSecretExec(ctx, connect.NewRequest(&reliantv1.RequestSecretExecRequest{
		ChatId: spec.chatID, ThreadId: spec.threadID, Argv: spec.argv, WorkingDir: spec.workingDir,
		Secrets: spec.secrets, Destinations: spec.destinations, Credentials: spec.credentials, Reason: spec.reason,
		Prepare: secretexec.PrepareToProto(prep), TimeoutSeconds: int32(spec.timeout / time.Second), //nolint:gosec // bounded to 1h by parseSecretExec
	}))
	if err != nil {
		return fmt.Errorf("asking for approval: %w", rpcRefusal(err))
	}
	approvalID := asked.Msg.GetApprovalId()
	card := asked.Msg.GetCard()
	fmt.Fprintf(stdio.err, "approve in Reliant: a \"run a command with stored secrets\" card is waiting in chat %s (and in your Inbox); nothing runs until a person approves it\n", spec.chatID)
	for _, s := range card.GetSecrets() {
		fmt.Fprintf(stdio.err, "  %s = %s/%s (v%d)\n", s.GetEnvVar(), secretRefWhere(s), s.GetName(), s.GetVersion())
	}

	if err := waitForSecretExec(ctx, client, approvalID, spec.timeout); err != nil {
		return err
	}

	// Approved: inspect the command again, with this run's key.
	again, err := daemonruntime.DescribeLocalSecretExec(ctx, spec.argv, spec.workingDir)
	if err != nil {
		return fmt.Errorf("inspecting the command again: %w", err)
	}
	if again.ArgvSHA256 != card.GetArgvSha256() || again.ScriptSHA256 != card.GetScriptSha256() {
		return errors.New("the command or a file it names changed after approval; nothing ran: approve again")
	}
	pub, priv, err := secretexec.GenerateKey()
	if err != nil {
		return fmt.Errorf("making this run's key: %w", err)
	}
	defer func() { *priv = [32]byte{} }()
	resolved, err := client.ResolveSecretExec(ctx, connect.NewRequest(&reliantv1.ResolveSecretExecRequest{
		ApprovalId: approvalID, RecipientPublicKey: secretexec.EncodeKey(pub),
		ArgvSha256: again.ArgvSHA256, ScriptSha256: again.ScriptSHA256,
	}))
	if err != nil {
		return fmt.Errorf("resolving the secrets: %w", rpcRefusal(err))
	}
	// Capture and hash the bytes that will actually run after the network round
	// trip. The sandbox mounts these sealed copies, never mutable host paths.
	_, handles, snapshots, err := daemonruntime.SnapshotLocalSecretExec(spec.argv, spec.workingDir, card.GetScriptSha256())
	if err != nil {
		return fmt.Errorf("snapshotting the approved command: %w", err)
	}
	defer func() {
		for _, f := range handles {
			_ = f.Close()
		}
	}()
	opened, err := openSecretExecValues(pub, priv, spec.secrets, resolved.Msg.GetValues())
	if err != nil {
		return err
	}
	defer opened.zero()
	return runSecretExecChild(ctx, spec, again, opened, stdio, handles, snapshots)
}

// waitForSecretExec polls until the card is decided. Giving up (timeout or
// interrupt) closes the card, so it does not wait in the app for nobody.
func waitForSecretExec(ctx context.Context, client reliantv1connect.SecretExecServiceClient, approvalID string, timeout time.Duration) error {
	wctx, cancel := context.WithTimeout(ctx, timeout+30*time.Second)
	defer cancel()
	giveUp := func(why string) error {
		cctx, ccancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer ccancel()
		_, _ = client.CancelSecretExec(cctx, connect.NewRequest(&reliantv1.CancelSecretExecRequest{ApprovalId: approvalID}))
		return errors.New(why + "; nothing ran")
	}
	for {
		got, err := client.GetSecretExec(wctx, connect.NewRequest(&reliantv1.GetSecretExecRequest{ApprovalId: approvalID}))
		if err != nil {
			if wctx.Err() != nil {
				if ctx.Err() != nil {
					return giveUp("interrupted while waiting for approval")
				}
				return giveUp("no one decided the card in time")
			}
			return fmt.Errorf("checking the card: %w", rpcRefusal(err))
		}
		reason := strings.TrimSpace(got.Msg.GetReason())
		withReason := func(s string) string {
			if reason == "" {
				return s
			}
			return s + ": " + reason
		}
		switch got.Msg.GetStatus() {
		case reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_APPROVED:
			return nil
		case reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_PENDING:
		case reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_DENIED:
			return errors.New(withReason("denied in Reliant") + "; nothing ran")
		case reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_EXPIRED:
			return errors.New(withReason("the card expired") + "; nothing ran")
		case reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_USED:
			return errors.New("this approval was already used; nothing ran: approve again")
		default:
			return errors.New(withReason("the card was closed") + "; nothing ran")
		}
		select {
		case <-wctx.Done():
			if ctx.Err() != nil {
				return giveUp("interrupted while waiting for approval")
			}
			return giveUp("no one decided the card in time")
		case <-time.After(secretExecPollInterval):
		}
	}
}

// openedSecretExec is one run's values, opened.
type openedSecretExec struct {
	env    []string // VAR=value
	names  []string
	values [][]byte
	lines  []string // injected: VAR (label, vN)
	masker *secretmask.Masker
}

func (o *openedSecretExec) zero() {
	for _, v := range o.values {
		for i := range v {
			v[i] = 0
		}
	}
}

// openSecretExecValues opens every value, exactly one per asked variable.
func openSecretExecValues(pub, priv *[32]byte, asked map[string]string, values []*reliantv1.SecretExecValue) (*openedSecretExec, error) {
	o := &openedSecretExec{}
	seen := map[string]bool{}
	secrets := make([]secretmask.Secret, 0, len(values))
	for _, v := range values {
		name := v.GetEnvVar()
		if _, ok := asked[name]; !ok || seen[name] {
			o.zero()
			return nil, fmt.Errorf("the server resolved %q, which was not asked for once; nothing ran", name)
		}
		if err := secretexec.CheckEnvVar(name); err != nil {
			o.zero()
			return nil, fmt.Errorf("%w; nothing ran", err)
		}
		seen[name] = true
		value, err := secretexec.Open(pub, priv, secretexec.SecretRef{Environment: v.GetEnvironment(), Name: v.GetName()}, v.GetSealed())
		if err != nil {
			o.zero()
			return nil, fmt.Errorf("%w; nothing ran", err)
		}
		o.values = append(o.values, value)
		o.names = append(o.names, name)
		o.env = append(o.env, name+"="+string(value))
		o.lines = append(o.lines, fmt.Sprintf("injected: %s (%s, v%d)", name, v.GetLabel(), v.GetVersion()))
		secrets = append(secrets, secretmask.Secret{Name: name, Value: value})
	}
	if len(seen) != len(asked) {
		o.zero()
		return nil, errors.New("the server did not resolve every secret asked for; nothing ran")
	}
	m, err := secretmask.New(secrets)
	if err != nil {
		o.zero()
		return nil, fmt.Errorf("%w; nothing ran", err)
	}
	o.masker = m
	return o, nil
}

// runSecretExecChild runs argv directly (no shell) with the values appended
// to its environment, its output masked, and returns its exit code.
func runSecretExecChild(ctx context.Context, spec secretExecSpec, prep secretexec.PrepareResponse, o *openedSecretExec, stdio secretExecIO, handles []*os.File, snapshots []credsandbox.Snapshot) error {
	credentials := ""
	if spec.credentials == daemonpolicy.CredentialsNone {
		credentials = daemonpolicy.CredentialsNone
	}
	env := withoutEnvNames(daemonpolicy.ChildEnv(ctx, nil, credentials), o.names)
	env = append(env, o.env...)

	// The program run is the file the card bound, when argv[0] names one.
	path := spec.argv[0]
	if prep.Argv0Resolved != "" {
		path = prep.Argv0Resolved
	}
	child := exec.CommandContext(ctx, path, spec.argv[1:]...) //nolint:gosec // the exact argv a person approved, digests rechecked
	child.Args[0] = spec.argv[0]
	child.Dir = spec.workingDir
	child.Env = env
	// No interactive executable input can arrive after approval.
	child.ExtraFiles = handles
	defer credsandbox.Release(child)
	if refusal := credsandbox.WrapSecretOutsideDaemon(child, spec.credentials, snapshots); refusal != "" {
		return errors.New(refusal)
	}
	stdout, stderr := o.masker.Writer(stdio.out), o.masker.Writer(stdio.err)
	child.Stdout, child.Stderr = stdout, stderr
	runErr := credsandbox.Start(child)
	credsandbox.Release(child)
	if runErr == nil {
		runErr = child.Wait()
	}
	_ = stdout.Close()
	_ = stderr.Close()
	for _, l := range o.lines {
		fmt.Fprintln(stdio.err, l)
	}
	var exitErr *exec.ExitError
	switch {
	case runErr == nil:
		return nil
	case errors.As(runErr, &exitErr):
		code := exitErr.ExitCode()
		if code < 0 {
			code = 1
		}
		return &secretExecExitError{code: code}
	default:
		return fmt.Errorf("running the command: %w", runErr)
	}
}

// withoutEnvNames drops every entry of env named in names, so a variable
// this shell already had cannot shadow the injected one.
func withoutEnvNames(env, names []string) []string {
	drop := make(map[string]bool, len(names))
	for _, n := range names {
		drop[n] = true
	}
	out := env[:0:0]
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !drop[name] {
			out = append(out, kv)
		}
	}
	return out
}

func secretRefWhere(s *reliantv1.SecretUseRef) string {
	if s.GetProject() != "" && s.GetEnvironment() != "" {
		return s.GetProject() + "/" + s.GetEnvironment()
	}
	return s.GetEnvironmentId()
}

// rpcRefusal is a Connect error's own message, which the server words for
// the person.
func rpcRefusal(err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) && ce.Message() != "" {
		return errors.New(ce.Message())
	}
	return err
}
