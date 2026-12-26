// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/reliant-labs/reliant/internal/gitutil"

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
	// maxPrepareDiff bounds the diff exec.prepare returns for the card.
	maxPrepareDiff = 16 << 10
	// maxPendingExecKeys bounds the keys waiting for their exec; a prepare
	// beyond it is refused rather than evicting a key an exec is about to use.
	maxPendingExecKeys = 64
	// prepareGitTimeout bounds each git command exec.prepare runs.
	prepareGitTimeout = 15 * time.Second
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
	// Admitted where the command will run, as exec.run is.
	releaseRecovery, err := beginRecoveryWorkIn(dir)
	if err != nil {
		return nil, err
	}
	defer releaseRecovery()
	if err := osutil.ValidateWorkingDir(dir); err != nil {
		return nil, err
	}

	resp, err := describeSecretExec(ctx, req.Argv, dir)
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

// describeSecretExec is what a card shows about argv run in dir.
func describeSecretExec(ctx context.Context, argv []string, dir string) (secretexec.PrepareResponse, error) {
	resp := secretexec.PrepareResponse{ArgvSHA256: secretexec.ArgvDigest(argv), Argv0Resolved: resolveArgv(0, argv[0], dir)}
	files, err := preparedFiles(argv, dir)
	if err != nil {
		return resp, err
	}
	resp.Files, resp.ScriptSHA256 = files, secretexec.FilesDigest(files)
	for _, f := range files {
		if ok, err := describeCheckout(ctx, f.Path, &resp); err != nil || ok {
			return resp, err
		}
	}
	return resp, nil
}

// resolveArgv is the path argv element i names from dir: a relative path is
// relative to dir, as the child resolves it after changing into dir; a bare
// argv[0] is looked up on this process's PATH, as os/exec looks it up. "" when
// it names nothing.
func resolveArgv(i int, arg, dir string) string {
	if strings.TrimSpace(arg) == "" {
		return ""
	}
	p := arg
	if i == 0 && !strings.ContainsAny(arg, `/\`) {
		found, err := exec.LookPath(arg)
		if err != nil {
			return ""
		}
		p = found
	} else if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return p
}

// secretExecInputs validates the interpreter grammar before classifying inputs.
// Unknown options are not guessed: they may consume or load executable files.
// Native programs retain their own operand semantics (including output paths).
func secretExecInputs(argv []string) (map[int]bool, error) {
	inputs := map[int]bool{0: true}
	if len(argv) == 0 {
		return nil, errors.New("secret exec needs argv")
	}
	name := filepath.Base(argv[0])
	// Launchers have their own executable-loading grammar. Do not approve
	// one as a native program and silently omit the program it launches.
	if name == "env" || name == "busybox" || name == "xargs" || name == "nice" || name == "nohup" || name == "timeout" || name == "sudo" || name == "doas" {
		return nil, fmt.Errorf("unsupported secret exec launcher %q", name)
	}
	python := name == "python" || name == "python2" || name == "python3"
	if strings.HasPrefix(name, "python") {
		version := strings.TrimPrefix(name, "python")
		python = version == "" || strings.Trim(version, "0123456789.") == ""
	}
	shell := name == "sh" || name == "bash" || name == "dash" || name == "zsh" || name == "ksh"
	node := name == "node" || name == "nodejs"
	if !python && !shell && !node {
		// These interpreters have loading grammars we do not yet validate.
		for _, prefix := range []string{"python", "node", "ruby", "perl", "lua", "php", "deno", "bun", "pypy"} {
			if strings.HasPrefix(name, prefix) {
				return nil, fmt.Errorf("unsupported secret exec interpreter %q", name)
			}
		}
		return inputs, nil
	}
	options := true
	for i := 1; i < len(argv); i++ {
		arg := argv[i]
		if options && arg == "--" {
			options = false
			continue
		}
		if options && strings.HasPrefix(arg, "-") {
			if node && (arg == "--require" || arg == "-r" || arg == "--import") {
				i++
				if i >= len(argv) || !strings.ContainsAny(argv[i], `/\\`) {
					return nil, errors.New("secret exec preload must name an explicit file path")
				}
				inputs[i] = true
				continue
			}
			if python && (arg == "-B" || arg == "-E" || arg == "-I" || arg == "-s" || arg == "-S" || arg == "-u") ||
				shell && (arg == "-e" || arg == "-u" || arg == "-x" || arg == "-eu") {
				continue
			}
			return nil, fmt.Errorf("unsupported secret exec interpreter option %q", arg)
		}
		if arg == "-" || arg == "" {
			return nil, errors.New("secret exec requires a script file, not stdin")
		}
		inputs[i] = true
		return inputs, nil
	}
	return nil, errors.New("secret exec interpreter requires a script file")
}

func resolvedSecretExecInputs(argv []string, dir string) (map[int]bool, error) {
	if len(argv) == 0 {
		return nil, errors.New("secret exec needs argv")
	}
	resolved, err := filepath.EvalSymlinks(resolveArgv(0, argv[0], dir))
	if err != nil {
		return nil, fmt.Errorf("resolve approved executable: %w", err)
	}
	classified := append([]string(nil), argv...)
	classified[0] = resolved
	inputs, err := secretExecInputs(classified)
	if err != nil {
		return nil, err
	}
	// Also validate the supplied name: an interpreter name pointing to a
	// different executable must not downgrade to native operand semantics.
	if _, err := secretExecInputs(argv); err != nil {
		return nil, err
	}
	return inputs, nil
}

// preparedFiles hashes the executable and any interpreter script in argv order.
func preparedFiles(argv []string, dir string) ([]secretexec.PreparedFile, error) {
	inputs, err := resolvedSecretExecInputs(argv, dir)
	if err != nil {
		return nil, err
	}
	var files []secretexec.PreparedFile
	for i, arg := range argv {
		if !inputs[i] {
			continue
		}
		path := resolveArgv(i, arg, dir)
		if path == "" {
			return nil, fmt.Errorf("cannot resolve approved input %q", arg)
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("approved input must be a readable regular file: %s", path)
		}
		sum, err := fileSHA256(path)
		if err != nil {
			return nil, err
		}
		files = append(files, secretexec.PreparedFile{ArgvIndex: i, Path: path, SHA256: sum})
	}
	return files, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // a file the approved command runs or reads, hashed to bind it to the card
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// describeCheckout fills the checkout fields for the file at path: HEAD,
// whether the file differs from it (or is untracked), and that diff, bounded.
// ok is false, and nothing is filled, for a file outside any checkout.
//
// Diffs are taken with no external diff driver and no textconv, so a
// checkout's own .gitattributes cannot make the card show something other
// than the bytes that run.
func describeCheckout(ctx context.Context, path string, resp *secretexec.PrepareResponse) (ok bool, err error) {
	dir, base := filepath.Dir(path), filepath.Base(path)
	if _, err := prepareGit(ctx, dir, nil, "rev-parse", "--show-toplevel"); err != nil {
		return false, nil
	}
	resp.InCheckout = true
	if head, err := prepareGit(ctx, dir, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err == nil {
		resp.Head = strings.TrimSpace(head)
	}
	_, untracked := prepareGit(ctx, dir, nil, "ls-files", "--error-unmatch", "--", base)

	diff := &boundedBuffer{limit: maxPrepareDiff}
	if untracked != nil || resp.Head == "" {
		// Nothing in HEAD to compare with: the whole file is the change.
		resp.Dirty = true
		if _, err := prepareGit(ctx, dir, diff, "diff", "--no-index", "--no-color", "--no-ext-diff", "--no-textconv", "--", os.DevNull, base); err != nil && exitCode(err) != 1 {
			return true, fmt.Errorf("exec.prepare: diff %s: %w", path, err)
		}
	} else {
		_, err := prepareGit(ctx, dir, diff, "diff", "--exit-code", "--no-color", "--no-ext-diff", "--no-textconv", "HEAD", "--", base)
		switch {
		case err == nil:
		case exitCode(err) == 1:
			resp.Dirty = true
		default:
			return true, fmt.Errorf("exec.prepare: diff %s: %w", path, err)
		}
	}
	if resp.Dirty {
		resp.Diff, resp.DiffTruncated = diff.text()
	}
	return true, nil
}

// prepareGit runs one read-only git command in dir. Output goes to out when
// set, else it is returned. Optional locks are off so it never takes
// index.lock from an agent's git command in the same checkout.
func prepareGit(ctx context.Context, dir string, out io.Writer, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, prepareGitTimeout)
	defer cancel()
	cmd := gitutil.Command(ctx, "", append([]string{"-C", dir, "-c", "core.fsmonitor=false"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_LITERAL_PATHSPECS=1", "GIT_PAGER=cat") //nolint:forbidigo // passes this process environment to a git child; not configuration
	var buf strings.Builder
	if out == nil {
		out = &buf
	}
	cmd.Stdout = out
	err := cmd.Run()
	return buf.String(), err
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// boundedBuffer keeps the first limit bytes written to it and counts the rest.
type boundedBuffer struct {
	limit     int
	buf       []byte
	truncated bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - len(b.buf); room > 0 {
		if len(p) > room {
			b.buf = append(b.buf, p[:room]...)
			b.truncated = true
		} else {
			b.buf = append(b.buf, p...)
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

// text is the kept bytes, cut back to a whole UTF-8 character when truncated.
func (b *boundedBuffer) text() (string, bool) {
	s := b.buf
	if b.truncated {
		// The last character starts at most UTFMax-1 bytes from the end;
		// drop it when the cut left it incomplete.
		for i := len(s) - 1; i >= 0 && i >= len(s)-utf8.UTFMax; i-- {
			if utf8.RuneStart(s[i]) {
				if !utf8.FullRune(s[i:]) {
					s = s[:i]
				}
				break
			}
		}
	}
	return string(s), b.truncated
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
	files, err := preparedFiles(req.Argv, req.WorkingDir)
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
