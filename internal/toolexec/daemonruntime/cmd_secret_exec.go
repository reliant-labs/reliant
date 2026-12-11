// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/instanceid"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/secretmask"
	"github.com/reliant-labs/reliant/internal/shellaudit"
)

// An approved secret exec is two daemon commands (internal/secretexec):
//
//	exec.prepare  digests the command the card shows: argv, argv[0]'s file,
//	              and its checkout's HEAD and diff. With Keygen it also makes
//	              an ephemeral X25519 key pair and keeps the private half in
//	              memory, for one exec, for secretexec.KeyTTL.
//	exec.run      with RunCommandRequest.SecretEnv: recomputes both digests and
//	              refuses on a mismatch before opening anything, takes the key
//	              (so it is used once), opens each value and appends it to the
//	              child's environment, and masks the values in the output.
//
// A value exists on this machine only between opening and the child's exit,
// in the child's environment and in this process's memory. The opened bytes
// are zeroed after the exit; the copies Go makes for cmd.Env (strings) and the
// masker's encoded forms cannot be, and stay until the collector reuses them.
func init() {
	RegisterCommand(secretexec.CommandPrepare, handleExecPrepare)
}

const (
	// maxPendingExecKeys bounds the keys waiting for their exec; a prepare
	// beyond it is refused rather than evicting a key an exec is about to use.
	maxPendingExecKeys = 64
)

// errSecretExecConfined refuses a secret exec from a connector: secrets are
// for the account's own approved runs.
var errSecretExecConfined = errors.New("secret exec is not available to connectors")

// daemonDisplayName is the name the card shows for this machine, set once by
// the runtime at start.
var daemonDisplayName atomic.Value // string

// SetDaemonDisplayName records the daemon's display name for exec.prepare.
func SetDaemonDisplayName(name string) {
	if name = strings.TrimSpace(name); name != "" {
		daemonDisplayName.Store(name)
	}
}

func machineDisplayName() string {
	if v, ok := daemonDisplayName.Load().(string); ok && v != "" {
		return v
	}
	return instanceid.Label()
}

func handleExecPrepare(ctx context.Context, payload []byte) ([]byte, error) {
	var req secretexec.PrepareRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	if daemonpolicy.GrantIDFromContext(ctx) != "" {
		return nil, errSecretExecConfined
	}
	if len(req.Argv) == 0 || strings.TrimSpace(req.Argv[0]) == "" {
		return nil, errors.New("exec.prepare needs argv: a secret exec runs a program directly, never a shell string")
	}
	dir, err := daemonpolicy.ResolveDir(ctx, req.WorkingDir)
	if err != nil {
		return nil, err
	}
	if err := osutil.ValidateWorkingDir(dir); err != nil {
		return nil, err
	}

	resp, err := secretexec.Describe(ctx, req.Argv, dir)
	if err != nil {
		return nil, err
	}
	resp.Machine = machineDisplayName()
	if req.Keygen {
		pub, priv, err := secretexec.GenerateKey()
		if err != nil {
			return nil, fmt.Errorf("exec.prepare: generate key: %w", err)
		}
		id, err := execKeys.put(pub, priv)
		if err != nil {
			return nil, err
		}
		resp.ExecID = id
		resp.RecipientPublicKey = secretexec.EncodeKey(pub)
	}
	return json.Marshal(resp)
}

// =============================================================================
// Ephemeral keys
// =============================================================================

// execKeys holds the private keys exec.prepare made, each for one exec.
var execKeys = newExecKeyTable(time.Now)

type pendingExecKey struct {
	pub, priv *[32]byte
	expires   time.Time
}

type execKeyTable struct {
	mu   sync.Mutex
	now  func() time.Time
	keys map[string]pendingExecKey
}

func newExecKeyTable(now func() time.Time) *execKeyTable {
	return &execKeyTable{now: now, keys: map[string]pendingExecKey{}}
}

// put keeps priv for secretexec.KeyTTL under a new random exec id.
func (t *execKeyTable) put(pub, priv *[32]byte) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.sweepLocked()
	if len(t.keys) >= maxPendingExecKeys {
		zeroKey(priv)
		return "", fmt.Errorf("exec.prepare: %d secret execs are already waiting on this machine; try again in a minute", len(t.keys))
	}
	id := rand.Text()
	t.keys[id] = pendingExecKey{pub: pub, priv: priv, expires: t.now().Add(secretexec.KeyTTL)}
	return id, nil
}

// take removes the key for id and returns it, so it opens one exec's values
// once. The caller zeroes priv.
func (t *execKeyTable) take(id string) (pub, priv *[32]byte, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	k, ok := t.keys[id]
	delete(t.keys, id)
	if !ok {
		return nil, nil, errors.New("no key is waiting for this secret exec on this machine: it was already used, or the daemon restarted; approve again")
	}
	if !t.now().Before(k.expires) {
		zeroKey(k.priv)
		return nil, nil, errors.New("this secret exec's key expired before the command arrived; approve again")
	}
	return k.pub, k.priv, nil
}

func (t *execKeyTable) sweepLocked() {
	now := t.now()
	for id, k := range t.keys {
		if !now.Before(k.expires) {
			zeroKey(k.priv)
			delete(t.keys, id)
		}
	}
}

func zeroKey(k *[32]byte) {
	if k != nil {
		*k = [32]byte{}
	}
}

// =============================================================================
// exec.run with SecretEnv
// =============================================================================

// checkSecretExec refuses a secret exec before anything is opened: it must
// be argv, from the account's own caller, and still the command and script
// the person approved. The key is not taken, so a refusal here leaves it.
func checkSecretExec(ctx context.Context, req daemon.RunCommandRequest) error {
	se := req.SecretEnv
	if daemonpolicy.GrantIDFromContext(ctx) != "" {
		return errSecretExecConfined
	}
	if len(req.Argv) == 0 || strings.TrimSpace(req.Argv[0]) == "" {
		return errors.New("a command with secrets runs argv only, never a shell string")
	}
	if se.ExecID == "" {
		return errors.New("a command with secrets needs the exec id exec.prepare returned")
	}
	if len(se.Vars) == 0 {
		return errors.New("a command with secrets names no secret")
	}
	seen := make(map[string]bool, len(se.Vars))
	for _, v := range se.Vars {
		if err := secretexec.CheckEnvVar(v.EnvVar); err != nil {
			return err
		}
		if seen[v.EnvVar] {
			return fmt.Errorf("a command with secrets names %s twice", v.EnvVar)
		}
		seen[v.EnvVar] = true
	}
	if secretexec.ArgvDigest(req.Argv) != se.ArgvSHA256 {
		return errors.New("the command differs from the one approved: approve again")
	}
	files, err := secretexec.PreparedFiles(req.Argv, req.WorkingDir)
	if err != nil {
		return err
	}
	if secretexec.FilesDigest(files) != se.ScriptSHA256 {
		return errors.New("a file the command runs changed after approval: approve again")
	}
	return nil
}

// openedSecrets are one exec's values, opened.
type openedSecrets struct {
	env    []string // NAME=value, appended to the child's environment last
	names  []string // the environment variable names, for the audit
	values [][]byte
	masker *secretmask.Masker
	out    []*secretmask.Writer
}

// openSecretExec takes the exec's key and opens every value with it. Any
// failure zeroes what was opened; the key is spent either way.
func openSecretExec(se *secretexec.SealedSecretEnv) (*openedSecrets, error) {
	pub, priv, err := execKeys.take(se.ExecID)
	if err != nil {
		return nil, err
	}
	defer zeroKey(priv)
	o := &openedSecrets{}
	secrets := make([]secretmask.Secret, 0, len(se.Vars))
	for _, v := range se.Vars {
		value, err := secretexec.Open(pub, priv, v.Ref, v.Sealed)
		if err != nil {
			o.zero()
			return nil, err
		}
		o.values = append(o.values, value)
		o.names = append(o.names, v.EnvVar)
		o.env = append(o.env, v.EnvVar+"="+string(value))
		secrets = append(secrets, secretmask.Secret{Name: v.EnvVar, Value: value})
	}
	o.masker, err = secretmask.New(secrets)
	if err != nil {
		o.zero()
		return nil, err
	}
	return o, nil
}

// writer masks the values in what the child writes to dst.
func (o *openedSecrets) writer(dst io.Writer) io.Writer {
	w := o.masker.Writer(dst)
	o.out = append(o.out, w)
	return w
}

// flush closes the masking writers, writing what each still holds back. The
// child has exited and its output is all copied by then.
func (o *openedSecrets) flush() {
	for _, w := range o.out {
		_ = w.Close()
	}
	o.out = nil
}

func (o *openedSecrets) zero() {
	for _, v := range o.values {
		for i := range v {
			v[i] = 0
		}
	}
}

// secretExecAudit is the shell-audit.log line of one secret exec: the names
// of its secrets and how it ended, never a value. A nil one records nothing.
type secretExecAudit struct {
	entry shellaudit.Entry
}

func newSecretExecAudit(req daemon.RunCommandRequest) *secretExecAudit {
	names := make([]string, 0, len(req.SecretEnv.Vars))
	for _, v := range req.SecretEnv.Vars {
		names = append(names, v.EnvVar)
	}
	return &secretExecAudit{entry: shellaudit.Entry{
		Time:    time.Now(),
		ChatID:  req.ChatID,
		Thread:  req.ThreadID,
		Cwd:     req.WorkingDir,
		Command: argvCommandLine(req.Argv),
		Outcome: shellaudit.OutcomeError,
		Secrets: names,
	}}
}

func (a *secretExecAudit) refuse(reason string) {
	if a != nil {
		a.entry.Outcome, a.entry.Refusal = shellaudit.OutcomeRefused, reason
	}
}

func (a *secretExecAudit) finish(exitCode int, duration time.Duration, timedOut bool) {
	if a != nil {
		a.entry.Outcome, a.entry.ExitCode = shellaudit.OutcomeCompleted, &exitCode
		a.entry.DurationMs, a.entry.TimedOut = duration.Milliseconds(), timedOut
	}
}

func (a *secretExecAudit) record() {
	if a != nil {
		shellaudit.Default().Record(a.entry)
	}
}

// argvCommandLine is argv as a shell would read it, for the audit line.
func argvCommandLine(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		if a != "" && !strings.ContainsAny(a, " \t\n'\"\\$`;&|<>(){}[]*?!#~") {
			parts[i] = a
			continue
		}
		parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(parts, " ")
}

// errSecretExecBackground refuses exec.bg_start with secrets.
var errSecretExecBackground = errors.New("a command with secrets runs in the foreground only; it cannot be started in the background")
