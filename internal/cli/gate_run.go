package cli

// `forge gate run <name> -- <cmd>` — run any command and record its exit as a
// gate document.
//
// THE GAP THIS CLOSES. Every producer of a gate document was a forge verb
// (`lint --gate-json`, `ci verify-test-run --gate-json`, `build --gate-json`),
// so a check forge does not own — a simulation suite, a contract test in
// another language, a compliance script — could only reach `forge env deploy
// --gate` through a hand-written `name=sims,status=passed` that the pipeline
// had to compute from the command's exit code itself, and that nothing tied
// to the command that actually ran. `gate run` is that glue, once.
//
//	forge gate run sims -- python sims/run.py
//	forge env deploy prod v1 --gate .forge/gates/sims.json
//
// WHAT IT ATTESTS, AND WHAT IT DOES NOT. The document says: this argv was run
// from this CI run, exited with this status, in this much time. It does not
// say the command is hermetic, deterministic or meaningful — an `exit 0`
// script is a passing gate. The document carries the argv and the status as
// evidence precisely so a reader can judge that, rather than taking "passed"
// on trust. Required gates (forge.RequiredGates) make the NAME mandatory;
// what stands behind the name is the pipeline's to design.
//
// VERDICT. exit 0 is `passed`; a non-zero exit is `failed` (the command ran
// and said no); a command that never produced an exit status — not found, not
// executable, killed by a signal, over --timeout — is `error`, never
// `failed`: forge has no verdict from it, and asserting "the release is bad"
// from a missing interpreter is exactly the lie the `error` status exists to
// avoid.
//
// EXIT CODES. The command's own, so the CI step fails exactly as the check
// does:
//
//	0        the command exited 0 and the evidence was written (and recorded)
//	N        the command exited N
//	124      --timeout expired (GNU timeout's code); the command was stopped
//	126      the command could not be started (not executable, bad cwd, …)
//	127      the command was not found
//	128+S    the command was killed by signal S (POSIX; Windows has no
//	         signals: a killed process exits with the code it was given)
//	73       the command ran, but forge could not persist its evidence: the
//	         document could not be written, or --record could not record it
//
// 73 is forge's own failure and outranks the command's status, because the
// evidence is the point of the verb: a green step with no document would make
// the later `--gate` fail far from its cause. It is sysexits' EX_CANTCREAT,
// chosen because no check in the wild uses it; the message carries the
// command's own status either way. No code can be fully unambiguous, since
// the command's own status is passed through.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/pkg/release"
)

const (
	// exitGateRunEvidence: the command ran, forge could not persist its
	// evidence. See the header.
	exitGateRunEvidence = 73
	// exitGateRunTimedOut, exitGateRunNotExecutable and exitGateRunNotFound
	// follow GNU timeout / POSIX shell conventions, so a pipeline reading
	// them already knows what they mean.
	exitGateRunTimedOut      = 124
	exitGateRunNotExecutable = 126
	exitGateRunNotFound      = 127

	// gateRunKillGrace is how long a command that ignores the stop signal
	// gets after --timeout before it is killed.
	gateRunKillGrace = 10 * time.Second
)

// Bounds on what is copied into the gate document. A hosted backend caps a
// gate's details at 8 KiB, and a document the backend refuses is an
// unrecordable gate; the command line is the one unbounded input.
const (
	gateRunMaxArgs       = 64
	gateRunMaxArgBytes   = 256
	gateRunMaxSummaryLen = 200 // bytes
)

type gateRunOptions struct {
	out     string
	record  string
	timeout time.Duration
}

func newGateRunCmd() *cobra.Command {
	var opts gateRunOptions
	cmd := &cobra.Command{
		Use:          "run <name> [--out <file>] [--record <env>] [--timeout <d>] -- <command> [args...]",
		Short:        "Run any command and record its exit status as a gate document",
		SilenceUsage: true,
		Long: `Run a command and write its result as a gate document, ready for
` + "`forge env deploy <env> <version> --gate <file>`" + `. The check does not have to be
a forge verb — a simulation suite, a script, a test runner in another
language:

  forge gate run sims -- python sims/run.py
  forge env deploy prod v1.4.0 --gate .forge/gates/sims.json

With ` + "`forge.RequiredGates {names = [\"sims\"]}`" + ` on the env, that promote is
refused unless it carries a ` + "`sims`" + ` gate that passed.

The command is run directly, with no shell: pass ` + "`sh -c '…'`" + ` for shell syntax.
stdin, stdout and stderr are the command's own, and its working directory is
this one. forge's own lines go to stderr.

VERDICT
  exit 0                     passed
  exit non-zero              failed
  not started, signalled,    error — forge has no verdict from the command,
  or over --timeout          and "error" never reads as the release being bad

THE DOCUMENT is written to --out (default .forge/gates/<name>.json in the
project; a name with "/" nests, ":" becomes "_"). It carries the verdict, a
one-line summary ("python sims/run.py exited 1"), the CI run identity, the
command's window, and as details the argv, exit status and duration. It
attests that this command exited with this status — not that the command is
hermetic or tests anything. The argv is recorded VERBATIM (bounded in length):
pass secrets through the environment, never as arguments.

--record <env> also appends the gate to that environment's current promotion,
exactly as ` + "`forge gate record <env> --from <file>`" + ` would (a control-plane env;
see ` + "`forge gate record --help`" + `).

EXIT CODES — the command's own, so the CI step fails the way the check does:
  0      the command exited 0 and the evidence was written (and recorded)
  N      the command exited N
  124    --timeout expired; the command was stopped
  126    the command could not be started
  127    the command was not found
  128+S  the command was killed by signal S (not on Windows, where a killed
         process has an exit code, so it reads as that exit)
  73     the command ran, but forge could not persist its evidence (write the
         document, or --record it). It outranks the command's status; the
         message carries that status.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if cmd.ArgsLenAtDash() != 1 || len(args) < 2 || args[1] == "" {
				return fmt.Errorf("use: %s gate run <name> -- <command> [args...]", Name())
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runGateRun(cmd.Context(), args[0], args[1:], opts, gateRunIO{
				stdin: cmd.InOrStdin(), stdout: cmd.OutOrStdout(), stderr: cmd.ErrOrStderr(),
			})
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&opts.out, "out", "",
		"Where to write the gate document (default: .forge/gates/<name>.json in the project)")
	flags.StringVar(&opts.record, "record", "",
		"Also record the gate against `ENV`'s current promotion (as `forge gate record ENV --from <file>`)")
	flags.DurationVar(&opts.timeout, "timeout", 0,
		"Stop the command after this long and record an error (0 = no limit)")
	return cmd
}

type gateRunIO struct {
	stdin          io.Reader
	stdout, stderr io.Writer
}

// gateRunOutcome is what happened to the command, before it is judged.
type gateRunOutcome struct {
	// started is false when the command never ran.
	started  bool
	startErr error
	// exitCode is the command's own status, when it exited on its own.
	exitCode int
	// signal is the signal that killed the command, when one did.
	signal   syscall.Signal
	timedOut bool
	// waitErr is a failure to collect the command's status at all (a stdio
	// copy error): there is no verdict to judge.
	waitErr error
	start   time.Time
	finish  time.Time
}

func runGateRun(ctx context.Context, name string, argv []string, opts gateRunOptions, stdio gateRunIO) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := release.ValidateRequiredGateName(name); err != nil {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("gate run: %v", err)}
	}
	if opts.timeout < 0 {
		return exitCodeError{code: exitWrong, msg: "gate run: --timeout cannot be negative"}
	}
	out := opts.out
	if out == "" {
		var err error
		if out, err = defaultGateRunPath(projectDirForKCL(), name); err != nil {
			return exitCodeError{code: exitWrong, msg: fmt.Sprintf("gate run: %v", err)}
		}
	}

	outcome := runGateCommand(ctx, argv, opts.timeout, stdio)
	gate := gateFromRunOutcome(name, argv, outcome)
	status, exitCode := gate.Status, gateRunProcessExit(outcome)

	if err := writeGateRunDocument(out, gate); err != nil {
		return gateRunEvidenceError(name, exitCode, fmt.Errorf("write %s: %w", out, err))
	}
	if opts.record != "" {
		if err := recordGateRunDocument(ctx, opts.record, name, out); err != nil {
			return gateRunEvidenceError(name, exitCode, fmt.Errorf("record against %s: %w", opts.record, err))
		}
	}

	line := fmt.Sprintf("forge gate run %s: %s — %s (%s)", name, status, gate.Summary, out)
	if exitCode == 0 {
		fmt.Fprintln(stdio.stderr, line)
		return nil
	}
	// A verdict, not a forge failure: the exit code carries the command's own
	// status, so main prints the line without the "Error:" prefix.
	return exitCodeError{code: exitCode, msg: line, verdict: true}
}

// gateRunEvidenceError is exitGateRunEvidence: forge ran the command but
// could not keep its evidence.
func gateRunEvidenceError(name string, commandExit int, cause error) error {
	return exitCodeError{code: exitGateRunEvidence, msg: fmt.Sprintf(
		"gate run %s: the command ran (exit status %d) but its evidence was not kept: %v", name, commandExit, cause)}
}

// defaultGateRunPath is .forge/gates/<name>.json under the project. .forge/*
// is gitignored, which is right: a gate is one run's evidence, not source.
func defaultGateRunPath(projectDir, name string) (string, error) {
	parts := strings.Split(strings.ReplaceAll(name, ":", "_"), "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("gate name %q cannot name a file: it has an empty or dot segment; pass --out", name)
		}
	}
	return filepath.Join(append([]string{projectDir, ".forge", "gates"}, parts...)...) + ".json", nil
}

func writeGateRunDocument(path string, gate release.Gate) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeGateWithRun(path, gate)
}

// recordGateRunDocument records the document just written through the same
// path `forge gate record --from` takes, so what is recorded is by
// construction what was written.
func recordGateRunDocument(ctx context.Context, env, name, path string) error {
	var report gateRecordReport
	return recordGateInto(ctx, env, gateRecordOptions{from: path, name: name}, &report)
}

// gateRunProcessExit is the status forge exits with for an outcome.
func gateRunProcessExit(o gateRunOutcome) int {
	switch {
	case !o.started:
		if errors.Is(o.startErr, exec.ErrNotFound) || errors.Is(o.startErr, os.ErrNotExist) {
			return exitGateRunNotFound
		}
		return exitGateRunNotExecutable
	case o.timedOut:
		return exitGateRunTimedOut
	case o.waitErr != nil:
		return exitWrong
	case o.signal != 0:
		return 128 + int(o.signal)
	default:
		return o.exitCode
	}
}

// gateFromRunOutcome judges an outcome and builds the gate.
func gateFromRunOutcome(name string, argv []string, o gateRunOutcome) release.Gate {
	command := displayCommand(argv)
	details := map[string]any{"command": boundedArgv(argv)}
	if len(argv) > gateRunMaxArgs {
		details["argv_truncated"] = true
	}
	var status release.GateStatus
	var summary string

	switch {
	case !o.started:
		status = release.GateStatusError
		reason := "could not be started"
		if errors.Is(o.startErr, exec.ErrNotFound) || errors.Is(o.startErr, os.ErrNotExist) {
			reason = "was not found"
		}
		details["reason"] = "not_started"
		summary = fmt.Sprintf("%s %s", truncateRunes(command, gateRunMaxSummaryLen), reason)
	case o.timedOut:
		status = release.GateStatusError
		details["reason"], details["duration_ms"] = "timeout", o.finish.Sub(o.start).Milliseconds()
		summary = fmt.Sprintf("%s timed out and was stopped", truncateRunes(command, gateRunMaxSummaryLen))
	case o.waitErr != nil:
		status = release.GateStatusError
		details["reason"] = "wait_failed"
		summary = fmt.Sprintf("%s ended without a status forge could read: %v", truncateRunes(command, gateRunMaxSummaryLen), o.waitErr)
	case o.signal != 0:
		status = release.GateStatusError
		details["reason"], details["signal"] = "signal", o.signal.String()
		details["duration_ms"] = o.finish.Sub(o.start).Milliseconds()
		summary = fmt.Sprintf("%s was killed by signal %q", truncateRunes(command, gateRunMaxSummaryLen), o.signal.String())
	default:
		status = release.GateStatusPassed
		if o.exitCode != 0 {
			status = release.GateStatusFailed
		}
		details["exit_code"], details["duration_ms"] = o.exitCode, o.finish.Sub(o.start).Milliseconds()
		summary = fmt.Sprintf("%s exited %d", truncateRunes(command, gateRunMaxSummaryLen), o.exitCode)
	}

	finish := o.finish
	if finish.IsZero() {
		finish = o.start
	}
	return gateWindow(release.Gate{Name: name, Status: status, Summary: summary, Details: details}, o.start, finish)
}

// displayCommand is the command line as a person would read it. It is for
// display only — nothing parses it — so quoting is minimal: an argument with
// whitespace is quoted so `sh -c 'a b'` does not read as three words.
func displayCommand(argv []string) string {
	words := make([]string, 0, len(argv))
	for _, arg := range argv {
		if arg == "" || strings.ContainsAny(arg, " \t\n\"'") {
			arg = fmt.Sprintf("%q", arg)
		}
		words = append(words, arg)
	}
	return strings.Join(words, " ")
}

func boundedArgv(argv []string) []string {
	if len(argv) > gateRunMaxArgs {
		argv = argv[:gateRunMaxArgs]
	}
	bounded := make([]string, len(argv))
	for i, arg := range argv {
		bounded[i] = truncateRunes(arg, gateRunMaxArgBytes)
	}
	return bounded
}

// runGateCommand runs argv with the caller's stdio and classifies how it
// ended. Signals sent to forge are forwarded to the command, so a cancelled
// CI job stops the check instead of orphaning it.
func runGateCommand(ctx context.Context, argv []string, timeout time.Duration, stdio gateRunIO) gateRunOutcome {
	runCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	c := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	c.Stdin, c.Stdout, c.Stderr = stdio.stdin, stdio.stdout, stdio.stderr
	c.Cancel = func() error {
		if err := c.Process.Signal(syscall.SIGTERM); err != nil {
			return c.Process.Kill()
		}
		return nil
	}
	c.WaitDelay = gateRunKillGrace

	// Register before Start so a signal cannot kill only forge between
	// starting the command and installing the handler.
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)

	outcome := gateRunOutcome{start: time.Now()}
	if err := c.Start(); err != nil {
		outcome.startErr, outcome.finish = err, time.Now()
		return outcome
	}
	outcome.started = true

	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	var waitErr error
wait:
	for {
		select {
		case s := <-sigs:
			_ = c.Process.Signal(s)
		case waitErr = <-done:
			break wait
		}
	}
	outcome.finish = time.Now()

	// The deadline is judged from the context, not from the exit status: a
	// command that handles SIGTERM and exits 0 still ran out of time.
	if timeout > 0 && errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		outcome.timedOut = true
		return outcome
	}
	if waitErr == nil {
		return outcome
	}
	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) {
		outcome.waitErr = waitErr
		return outcome
	}
	if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		outcome.signal = ws.Signal()
		return outcome
	}
	outcome.exitCode = exitErr.ExitCode()
	if outcome.exitCode <= 0 {
		outcome.exitCode = 1
	}
	return outcome
}
