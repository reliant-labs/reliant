package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/exitcode"
	"github.com/reliant-labs/forge/pkg/release"
)

// The commands under test are this test binary re-executed: portable, and it
// needs no interpreter on the machine. TestMain-free — the helper is an
// ordinary test that does nothing unless the environment asks it to act.
const gateRunHelperEnv = "FORGE_GATE_RUN_HELPER"

// TestGateRunHelperProcess is the child. Modes: "exit:<n>", "echo" (stdout +
// stderr lines, then copies stdin to stdout), "sleep", "ignoreterm", "kill".
func TestGateRunHelperProcess(t *testing.T) {
	mode := os.Getenv(gateRunHelperEnv)
	if mode == "" {
		t.Skip("child process of the gate run tests")
	}
	switch {
	case strings.HasPrefix(mode, "exit:"):
		n, _ := strconv.Atoi(strings.TrimPrefix(mode, "exit:"))
		os.Exit(n)
	case mode == "echo":
		os.Stdout.WriteString("to-stdout\n")
		os.Stderr.WriteString("to-stderr\n")
		var buf bytes.Buffer
		buf.ReadFrom(os.Stdin)
		os.Stdout.WriteString("stdin:" + buf.String())
		os.Exit(0)
	case mode == "sleep":
		time.Sleep(time.Minute)
		os.Exit(0)
	case mode == "kill":
		self, _ := os.FindProcess(os.Getpid())
		self.Kill()
		time.Sleep(time.Minute)
	}
	os.Exit(99)
}

// helperArgv is the argv that runs the helper in mode.
func helperArgv(t *testing.T, mode string) []string {
	t.Helper()
	t.Setenv(gateRunHelperEnv, mode)
	return []string{os.Args[0], "-test.run=^TestGateRunHelperProcess$"}
}

type gateRunResult struct {
	err            error
	stdout, stderr string
	gate           release.Gate
	path           string
}

// runGateRunForTest runs the verb and reads back the document it wrote
// through the parser that consumes it in production.
func runGateRunForTest(t *testing.T, name string, argv []string, opts gateRunOptions, stdin string) gateRunResult {
	t.Helper()
	if opts.out == "" {
		opts.out = filepath.Join(t.TempDir(), name+".json")
	}
	var stdout, stderr bytes.Buffer
	err := runGateRun(context.Background(), name, argv, opts, gateRunIO{
		stdin: strings.NewReader(stdin), stdout: &stdout, stderr: &stderr,
	})
	res := gateRunResult{err: err, stdout: stdout.String(), stderr: stderr.String(), path: opts.out}
	if _, statErr := os.Stat(opts.out); statErr == nil {
		res.gate = readGate(t, opts.out)
	}
	return res
}

func TestGateRun_ExitZeroIsPassedAndConsumable(t *testing.T) {
	res := runGateRunForTest(t, "sims", helperArgv(t, "exit:0"), gateRunOptions{}, "")
	if res.err != nil {
		t.Fatalf("a command that exited 0 must exit 0, got %v", res.err)
	}
	if res.gate.Name != "sims" || res.gate.Status != release.GateStatusPassed {
		t.Fatalf("gate = %+v, want sims passed", res.gate)
	}
	if !strings.HasSuffix(res.gate.Summary, "exited 0") {
		t.Errorf("summary = %q, want it to say the command exited 0", res.gate.Summary)
	}
	if res.gate.StartedAt == nil || res.gate.FinishedAt == nil {
		t.Errorf("the command's window must be stamped: %+v", res.gate)
	}
	if got := res.gate.Details["exit_code"]; got != float64(0) {
		t.Errorf("details.exit_code = %v, want 0", got)
	}
	if argv, _ := res.gate.Details["command"].([]any); len(argv) != 2 || argv[0] != os.Args[0] {
		t.Errorf("details.command = %v, want the argv that ran", res.gate.Details["command"])
	}

	// What `forge env deploy --gate <file>` parses, and what required_gates judges.
	promoted, err := parsePromoteGate(res.path)
	if err != nil {
		t.Fatalf("env deploy --gate cannot read the document: %v", err)
	}
	if v := release.JudgeRequiredGates([]string{"sims"}, []release.Gate{promoted}); len(v.Failed)+len(v.Missing) != 0 {
		t.Errorf("a passed gate must satisfy required_gates: %+v", v)
	}
}

func TestGateRun_NonZeroExitIsFailedAndPropagates(t *testing.T) {
	res := runGateRunForTest(t, "sims", helperArgv(t, "exit:3"), gateRunOptions{}, "")
	if got := exitcode.Of(res.err); got != 3 {
		t.Fatalf("exit code = %d (err %v), want the command's own 3", got, res.err)
	}
	if res.gate.Status != release.GateStatusFailed {
		t.Fatalf("status = %q, want failed", res.gate.Status)
	}
	if !strings.HasSuffix(res.gate.Summary, "exited 3") || res.gate.Details["exit_code"] != float64(3) {
		t.Errorf("summary %q / details %v should carry the exit status", res.gate.Summary, res.gate.Details)
	}
	if strings.Contains(exitcode.Line(res.err), "Error:") {
		t.Errorf("a check's verdict is not a forge failure: %q", exitcode.Line(res.err))
	}
	promoted, err := parsePromoteGate(res.path)
	if err != nil {
		t.Fatal(err)
	}
	if v := release.JudgeRequiredGates([]string{"sims"}, []release.Gate{promoted}); len(v.Failed) != 1 {
		t.Errorf("a failed gate must fail required_gates: %+v", v)
	}
}

// A command that never ran is `error`, not `failed`: forge has no verdict.
func TestGateRun_CommandNotFoundIsErrorNotFailed(t *testing.T) {
	res := runGateRunForTest(t, "sims", []string{"forge-gate-run-no-such-command"}, gateRunOptions{}, "")
	if got := exitcode.Of(res.err); got != 127 {
		t.Fatalf("exit code = %d (err %v), want 127", got, res.err)
	}
	if res.gate.Status != release.GateStatusError {
		t.Fatalf("status = %q, want error", res.gate.Status)
	}
	if !strings.Contains(res.gate.Summary, "was not found") || res.gate.Details["reason"] != "not_started" {
		t.Errorf("summary %q / details %v should say the command was not found", res.gate.Summary, res.gate.Details)
	}
}

// A directory cannot be started: POSIX's exec says so (EACCES), and that is
// 126. Windows' lookup reports a directory as not found instead, so there it
// is 127; reclassifying that would change gate run's exit contract, so this
// pins the POSIX case only.
func TestGateRun_NotExecutableIs126(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only: Windows' exec lookup reports a directory as not found (127), not as not executable")
	}
	dir := t.TempDir()
	res := runGateRunForTest(t, "sims", []string{dir}, gateRunOptions{}, "")
	if got := exitcode.Of(res.err); got != 126 || res.gate.Status != release.GateStatusError {
		t.Fatalf("exit %d, status %q (err %v); want 126 and error", got, res.gate.Status, res.err)
	}
}

func TestGateRun_TimeoutStopsTheCommandAndIsError(t *testing.T) {
	start := time.Now()
	res := runGateRunForTest(t, "sims", helperArgv(t, "sleep"), gateRunOptions{timeout: 300 * time.Millisecond}, "")
	if took := time.Since(start); took > 20*time.Second {
		t.Fatalf("the command was not stopped at the timeout (took %s)", took)
	}
	if got := exitcode.Of(res.err); got != 124 {
		t.Fatalf("exit code = %d (err %v), want 124", got, res.err)
	}
	if res.gate.Status != release.GateStatusError || res.gate.Details["reason"] != "timeout" {
		t.Errorf("gate = %+v, want error/timeout", res.gate)
	}
}

func TestGateRun_KilledBySignalIsErrorWith128PlusSignal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX-only: Windows has no signals; a killed process exits with the code TerminateProcess gave it, which reads as that exit")
	}
	res := runGateRunForTest(t, "sims", helperArgv(t, "kill"), gateRunOptions{}, "")
	if got := exitcode.Of(res.err); got != 137 {
		t.Fatalf("exit code = %d (err %v), want 128+SIGKILL", got, res.err)
	}
	if res.gate.Status != release.GateStatusError || res.gate.Details["reason"] != "signal" {
		t.Errorf("gate = %+v, want error/signal", res.gate)
	}
}

// stdio belongs to the command; forge's own line goes to stderr only.
func TestGateRun_StdioPassesThrough(t *testing.T) {
	res := runGateRunForTest(t, "sims", helperArgv(t, "echo"), gateRunOptions{}, "hello")
	if res.err != nil {
		t.Fatal(res.err)
	}
	if res.stdout != "to-stdout\nstdin:hello" {
		t.Errorf("stdout = %q: the command's stdout (and stdin) must pass through untouched", res.stdout)
	}
	if !strings.Contains(res.stderr, "to-stderr\n") || !strings.Contains(res.stderr, "forge gate run sims: passed") {
		t.Errorf("stderr = %q: want the command's stderr and forge's one-line verdict", res.stderr)
	}
}

// 73: the command ran and forge could not keep the evidence. It outranks the
// command's own status, and the message still carries that status.
func TestGateRun_UnwritableDocumentIsExit73(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	res := runGateRunForTest(t, "sims", helperArgv(t, "exit:0"),
		gateRunOptions{out: filepath.Join(blocker, "sims.json")}, "")
	if got := exitcode.Of(res.err); got != exitGateRunEvidence {
		t.Fatalf("exit code = %d (err %v), want %d", got, res.err, exitGateRunEvidence)
	}
	if !strings.Contains(res.err.Error(), "exit status 0") {
		t.Errorf("message %q should carry the command's own status", res.err)
	}
}

func TestGateRun_RefusesNamesNoGateCanCarry(t *testing.T) {
	for _, name := range []string{"has space", "", "required_gates", "approval_hook", "health_gate", "-lead"} {
		err := runGateRun(context.Background(), name, helperArgv(t, "exit:0"),
			gateRunOptions{out: filepath.Join(t.TempDir(), "g.json")}, gateRunIO{stdin: strings.NewReader(""), stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}})
		if exitcode.Of(err) != exitWrong {
			t.Errorf("name %q: err = %v, want a refusal (exit %d) before the command runs", name, err, exitWrong)
		}
	}
}

func TestGateRun_DefaultPathIsUnderDotForgeGates(t *testing.T) {
	cases := map[string]string{
		"sims":        filepath.Join("p", ".forge", "gates", "sims.json"),
		"e2e/smoke":   filepath.Join("p", ".forge", "gates", "e2e", "smoke.json"),
		"scan:images": filepath.Join("p", ".forge", "gates", "scan_images.json"),
	}
	for name, want := range cases {
		got, err := defaultGateRunPath("p", name)
		if err != nil || got != want {
			t.Errorf("defaultGateRunPath(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	for _, name := range []string{"a/../b", "a//b", "./a", "a/."} {
		if _, err := defaultGateRunPath("p", name); err == nil {
			t.Errorf("defaultGateRunPath(%q) must refuse a name that escapes or has empty segments", name)
		}
	}
}

// With no --out the document lands at .forge/gates/<name>.json, creating the
// directory, and `env deploy --gate <that path>` reads it.
func TestGateRun_DefaultOutIsWrittenAndConsumable(t *testing.T) {
	t.Chdir(t.TempDir())
	var stderr bytes.Buffer
	err := runGateRun(context.Background(), "sims", helperArgv(t, "exit:0"), gateRunOptions{},
		gateRunIO{stdin: strings.NewReader(""), stdout: &bytes.Buffer{}, stderr: &stderr})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(".forge", "gates", "sims.json")
	if _, err := parsePromoteGate(path); err != nil {
		t.Fatalf("default document %s is not consumable: %v", path, err)
	}
	if !strings.Contains(stderr.String(), path) {
		t.Errorf("stderr %q should say where the document went", stderr.String())
	}
}

// Everything after `--` is the command's; the verb needs the dash.
func TestGateRun_CobraRequiresTheCommandAfterDashDash(t *testing.T) {
	for _, args := range [][]string{{"sims"}, {"sims", "true"}, {"--", "true"}, {}} {
		cmd := newGateRunCmd()
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil {
			t.Errorf("args %v: want a usage error", args)
		}
	}
}

func TestGateRun_CobraPassesFlagsAfterDashDashToTheCommand(t *testing.T) {
	out := filepath.Join(t.TempDir(), "g.json")
	argv := helperArgv(t, "exit:0")
	cmd := newGateRunCmd()
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	// -test.run would be an unknown flag of `gate run` without the dash.
	cmd.SetArgs(append([]string{"sims", "--out", out, "--"}, argv...))
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("gate run: %v", err)
	}
	if readGate(t, out).Status != release.GateStatusPassed {
		t.Errorf("document at --out is not a passed gate")
	}
}

// Past both bounds, and within Windows' 32767-character command line, so the
// command still starts there.
func TestGateRun_LongCommandLinesStayBounded(t *testing.T) {
	argv := make([]string, 0, gateRunMaxArgs+10)
	argv = append(argv, os.Args[0], "-test.run=^TestGateRunHelperProcess$")
	for len(argv) < gateRunMaxArgs+10 {
		argv = append(argv, strings.Repeat("x", gateRunMaxArgBytes+100))
	}
	t.Setenv(gateRunHelperEnv, "exit:0")
	res := runGateRunForTest(t, "sims", argv, gateRunOptions{}, "")
	if res.err != nil {
		t.Fatal(res.err)
	}
	if len(res.gate.Summary) > gateRunMaxSummaryLen+len("… exited 0")+8 {
		t.Errorf("summary is %d bytes; it must stay one bounded line", len(res.gate.Summary))
	}
	recorded, _ := res.gate.Details["command"].([]any)
	if len(recorded) != gateRunMaxArgs || res.gate.Details["argv_truncated"] != true {
		t.Errorf("details.command has %d args, argv_truncated=%v", len(recorded), res.gate.Details["argv_truncated"])
	}
	for _, arg := range recorded {
		if s, _ := arg.(string); len(s) > gateRunMaxArgBytes+len("…") {
			t.Errorf("a recorded argument is %d bytes; each must stay bounded", len(s))
		}
	}
}

// --record goes through the same path as `forge gate record --from`: the gate
// lands on the env's current promotion.
func TestGateRun_RecordAppendsToTheCurrentPromotion(t *testing.T) {
	fake, _, current := gateFixture(t)
	res := runGateRunForTest(t, "sims", helperArgv(t, "exit:0"), gateRunOptions{record: "prod"}, "")
	if res.err != nil {
		t.Fatalf("gate run --record: %v", res.err)
	}
	if n := fake.callCount(procRecordGate); n != 1 {
		t.Fatalf("RecordGate called %d time(s), want 1", n)
	}
	gates, err := mustGates(t, current.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gates) != 1 || gates[0].Name != "sims" || gates[0].Status != release.GateStatusPassed {
		t.Fatalf("recorded gates = %+v, want sims passed", gates)
	}
}

// A failed check is still recorded (evidence reports bad news), and the verb
// still exits with the check's own status.
func TestGateRun_RecordsAFailedCheckAndStillFails(t *testing.T) {
	_, _, current := gateFixture(t)
	res := runGateRunForTest(t, "sims", helperArgv(t, "exit:5"), gateRunOptions{record: "prod"}, "")
	if got := exitcode.Of(res.err); got != 5 {
		t.Fatalf("exit code = %d (err %v), want 5", got, res.err)
	}
	gates, err := mustGates(t, current.ID)
	if err != nil || len(gates) != 1 || gates[0].Status != release.GateStatusFailed {
		t.Fatalf("recorded gates = %+v, %v; want sims failed", gates, err)
	}
}

func TestGateRun_UnrecordableIsExit73(t *testing.T) {
	useFailingGateBackend(t, gateBackend{}, context.DeadlineExceeded)
	res := runGateRunForTest(t, "sims", helperArgv(t, "exit:0"), gateRunOptions{record: "prod"}, "")
	if got := exitcode.Of(res.err); got != exitGateRunEvidence {
		t.Fatalf("exit code = %d (err %v), want %d", got, res.err, exitGateRunEvidence)
	}
	if _, err := os.Stat(res.path); err != nil {
		t.Errorf("the document must still be written when recording fails: %v", err)
	}
}
