package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/testcapture"
	"github.com/reliant-labs/forge/internal/testflakes"
	"github.com/reliant-labs/forge/pkg/testreport"
)

// newTestCaptureCmd is `forge test capture`: run one lane's command unchanged
// and record it. Its contract is the exit status — the command's own —
// because it wraps every lane a project gates on: a capture that turned a red
// lane green, or a green one red, would be worse than no record. The one
// deliberate exception is a red that was only quarantined tests' failures,
// which the quarantine list says not to gate on (testcapture/quarantine.go).
func newTestCaptureCmd() *cobra.Command {
	var (
		run, lane, results, format, render, quarantine string
		noRecord                                       bool
	)
	cmd := &cobra.Command{
		Use:   "capture (--run <dir> --lane <name> [--results <file>] | --no-record) [--quarantine on|off] -- <command> [args...]",
		Short: "Run a test lane's command unchanged and record its results (plumbing)",
		Long: `Runs <command> exactly as given (no shell, stdin and environment passed
through, but for the test-cache variables below) and exits with its exit status: 128+n when signal n killed it, 127
when it was not found. Signals sent to capture are forwarded to it. The one
exception is a failure that was only quarantined tests' (below).

The command's stdout is read as a ` + "`go test -json`" + ` stream: each line is stored,
secret-scrubbed, in <run>/<lane>/results.json, and printed as the text ` + "`go test`" + `
prints (` + "`go test -v`" + `'s when the command passes -v; --render raw prints the
stream unchanged). A line that is not an event passes through verbatim, and a
stream with no events is stored as-is and recorded "results": "unparsed".

A lane whose runner writes a report file instead (JUnit XML, Vitest JSON)
names it with --results: stdout then passes through untouched and the file is
copied, scrubbed, into the lane directory after the command exits.

A lane with no test results (a linter, go vet, a build, tsc) passes
--format none: stdout passes through untouched, nothing is parsed, no results
file is stored, and capture.json records "format": "none", "results": "none".
Its verdict is its exit status; quarantine never applies to it.

The command sees FORGE_TEST_RUN (the run), FORGE_TEST_LANE and
FORGE_TEST_LANE_DIR (where its coverage goes: a -coverprofile, a GOCOVERDIR, a
Vitest reportsDirectory), and the lane directory exists before it starts.

Go's test cache stays sound and useful across runs (no -count=1 needed):
every command sees FORGE_TEST_NONCE, a fresh value per capture, which
testkit.Uncached reads so its package never replays a cached result. A
command that is ` + "`go test`" + ` does not inherit GITHUB_STEP_SUMMARY or CI_LOG_DIR,
the calling run's own paths, which would key a test that reads them on a
value no later run repeats. It also sees -pgo=off in GOFLAGS, unless GOFLAGS already
sets -pgo: a committed default.pgo would make it compile most dependencies twice. The packages forge.yaml's ci.test.uncached names
run with -count=1 in a second ` + "`go test`" + ` after the rest (same flags; a
-coverprofile of theirs goes beside the first, cover.uncached.out); a command
capture cannot split by package runs whole with -count=1, and one that sets
its own -count runs as given.
After it exits, <lane>/capture.json (forge.test.lane/v1) records the command,
its start, end and exit status, the results, the coverage files found, and
"resources": the CPU time (user and system) and peak RSS of the command and
every descendant it waited for (not a daemon it left running, nor a
container it started; no peak RSS on Windows).

Nothing about the record changes the exit status. An unwritable run, a full
disk or a bad --lane is a warning on stderr; the command runs regardless.
Without --run, FORGE_TEST_RUN is the run, else a new one is begun. With
FORGE_TESTS=off the command runs and nothing is recorded.

A quarantined test still runs and is recorded, and its failure does not fail
the lane. When the command fails and every failure in its ` + "`go test -json`" + `
stream is a test ci/quarantine/go/ names (a subtest's failure counts as its
top-level test's), capture exits 0 and prints, on stderr, one line per test:

  QUARANTINED FAIL <package> <Test> (owner <who>, expires <when>[, OVERDUE])

The record keeps the failure (results.json, and capture.json's exit_code; its
"quarantined" lists the forgiven tests), so flake scoring still sees it. The
judgment is conservative: a build failure, a package that failed with no
failing test, package-level output it cannot explain, a test that never
finished with nothing to say why, any panic or timeout, a cut-off stream, an
exit status other than 1 or a -failfast run keeps the command's status. A
panic or timeout is never forgiven, even in a quarantined test: it ends the
package's test binary, so the package's later tests did not run, and a skip
is not a pass. An overdue entry is still forgiven; ` + "`forge lint`" + `'s
quarantine-overdue rule reports it. --quarantine off (or
FORGE_TEST_QUARANTINE=off) judges nothing.

--no-record runs and prints the command the same way and records nothing (no
run, no lane; --lane is not needed): the inner loop, ` + "`task test:short`" + `, which
re-runs on every edit and whose results no report should count.

However it is run, a rendered stream ends with one line counting the tests
that skipped, and how many of them are testkit.Slow tests, which skip under
-short and run in the full tier. ` + "`go test`" + ` without -v prints a skipped test
nowhere, so without it a package whose slow tests all skipped shows the same
"ok" as one where they passed.`,
		Example: `  forge test capture --run "$RUN" --lane unit -- \
    go test -json -coverprofile="$RUN/unit/cover.out" ./...
  forge test capture --run "$RUN" --lane lint --format none -- golangci-lint run
  forge test capture --run "$RUN" --lane web --results web/junit.xml -- \
    npx vitest run --reporter=junit --outputFile=web/junit.xml
  forge test capture --no-record -- go test -short -json ./internal/foo/...`,
		Args:         cobra.MinimumNArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			root, _ := cmdutil.FindProjectRoot()
			dir, _ := cmdutil.ResolutionRoot()
			res := testcapture.Capture(cmd.Context(), testcapture.CaptureOptions{
				RunDir:   run,
				Lane:     lane,
				Results:  results,
				Format:   format,
				Render:   render,
				NoRecord: noRecord,
				Command:  args,
				Uncached: config.ReadTestUncached(root),
				Stdin:    cmd.InOrStdin(),
				Stdout:   cmd.OutOrStdout(),
				Stderr:   cmd.ErrOrStderr(),
				Begin: testcapture.BeginOptions{
					Dir:          dir,
					ProjectRoot:  root,
					ForgeVersion: buildinfo.Version(),
				},
				Quarantine: captureQuarantine(cmd.ErrOrStderr(), testRoot(), quarantine, results != "" || format == string(testreport.LaneFormatNone), os.Getenv),
			})
			return captureVerdict(res, lane, args)
		},
	}
	// Everything after the command name belongs to the command.
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().StringVar(&run, "run", "", "Run directory to record into (default: $FORGE_TEST_RUN, else a new run)")
	cmd.Flags().StringVar(&lane, "lane", "", "Lane name: letters, digits, '-' and '_' (e.g. unit, integration, web)")
	cmd.Flags().StringVar(&results, "results", "", "Report file the command writes (JUnit XML, Vitest JSON), copied into the lane after it exits")
	cmd.Flags().StringVar(&format, "format", "", "Format of --results: go-json, junit or vitest (default: detected); none: a lane with no test results (lint, vet, build), its stdout passed through")
	cmd.Flags().BoolVar(&noRecord, "no-record", false, "Run and print the command, record nothing (the inner loop: task test:short)")
	cmd.Flags().StringVar(&render, "render", testcapture.RenderAuto, "How a go test -json stream is printed: auto (verbose when the command passes -v), text, verbose or raw")
	cmd.Flags().StringVar(&quarantine, "quarantine", "on", "on: a failure that was only quarantined tests' (ci/quarantine/go/) exits 0; off: the command's status, always (also FORGE_TEST_QUARANTINE=off)")
	return cmd
}

// captureQuarantine is the quarantine list capture judges a failed stream
// against, or nil: --quarantine off, FORGE_TEST_QUARANTINE=off, a --results
// or --format none lane (its stdout is not a go test -json stream), or no
// ci/quarantine/go/.
// An unreadable entry is a warning and is left out: it forgives nothing.
func captureQuarantine(stderr io.Writer, root, mode string, results bool, getenv func(string) string) *testcapture.Quarantine {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "on", "":
	case "off":
		return nil
	default:
		fmt.Fprintf(stderr, "forge test capture: warning: --quarantine %q is not on or off; forgiving nothing\n", mode)
		return nil
	}
	if results || testcapture.QuarantineOff(getenv) {
		return nil
	}
	if root == "" {
		root = "." // no forge.yaml: the working directory, as quarantine add uses
	}
	if fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(testflakes.QuarantineDir), string(testreport.LangGo))); err != nil || !fi.IsDir() {
		return nil
	}
	entries, errs := testflakes.QuarantineList(root)
	for _, err := range errs {
		fmt.Fprintf(stderr, "forge test capture: warning: quarantine list: %v\n", err)
	}
	module, _ := testflakes.ModulePath(root)
	var tests []testcapture.QuarantinedTest
	for _, e := range entries {
		if e.Lang != testreport.LangGo {
			continue
		}
		pkg := e.ImportPath(module)
		if pkg == "" {
			fmt.Fprintf(stderr, "forge test capture: warning: %s names no package and there is no go.mod to place it; it forgives nothing\n", e.Path)
			continue
		}
		tests = append(tests, testcapture.QuarantinedTest{
			Package: pkg, Test: e.Test, Owner: e.Owner, Issue: e.Issue, Path: e.Path, ExpiresAt: e.ExpiresAt,
		})
	}
	return testcapture.NewQuarantine(tests)
}

// captureVerdict turns the command's exit status into capture's own.
func captureVerdict(res testcapture.CaptureResult, lane string, argv []string) error {
	if res.StartErr != nil {
		return exitCodeError{code: res.ExitCode, msg: res.StartErr.Error()}
	}
	if res.ExitCode == 0 {
		return nil
	}
	where := ""
	if res.LaneDir != "" {
		where = " (recorded in " + res.LaneDir + ")"
	}
	name := ""
	if l := strings.TrimSpace(lane); l != "" {
		name = "lane " + l + ": "
	}
	return exitCodeError{
		code:    res.ExitCode,
		msg:     fmt.Sprintf("forge test capture: %s%s exited with status %d%s", name, argv[0], res.ExitCode, where),
		verdict: true,
	}
}
