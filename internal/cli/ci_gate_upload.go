package cli

// `forge ci gate`'s test upload: the runs its test rows recorded (unit-tests
// runs `task test`, integration-tests `task test:integration`, and both
// record through `forge test capture`) go to the project's control plane
// through `forge test report --upload`'s path, when tests.upload says so (on
// in CI by default) or --upload-tests asks. Every gate run then leaves its
// results, timings and coverage where the flake sweep and `forge test report
// --slow` read them, with no upload step of its own.
//
// The rows record into ONE run the gate begins, exported to them as
// FORGE_TEST_RUN (the way `forge test run` groups its lanes), so what is
// uploaded is exactly what this gate ran: never another process's run in the
// same checkout. Only the test and integration rows get it (not the flake
// gate, whose -count=3 lane stays its own run), as an environment the verdict
// cache does not key on (cigate.WithTestRun), so a fresh run directory never
// misses the cache. A row the cache answered runs nothing and records nothing; a run no
// row recorded a lane in is removed, so it never becomes the newest run
// `forge test report` reads.
//
// Like the report's upload, it NEVER BLOCKS: an upload that cannot happen,
// or fails, is one line after the table and the document's tests_upload.
// Only --upload-tests=required makes it count (exit 4, below a failed
// check's 1), and a gate whose rows recorded nothing has nothing to upload,
// which is not counted.

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/testcapture"
	"github.com/reliant-labs/forge/internal/testlocal"
	"github.com/reliant-labs/forge/pkg/testreport"
)

// gateTestsVerb names the gate on its upload's lines.
const gateTestsVerb = "forge ci gate"

// gateTestsUpload is one gate's test upload.
type gateTestsUpload struct {
	flag, event string
	// dir is the run the test rows record into; "" when nothing records.
	dir string
	// owned: the gate began the run (it did not come from FORGE_TEST_RUN).
	owned bool
	// skipped is why nothing is uploaded, decided before the gate ran.
	skipped string
	// result is the outcome, once finished.
	result *testreport.Upload
}

// gateUploadFlags resolves --upload-tests / --no-upload-tests and the run
// mark: --tests-event, else what the gate's GitHub --event implies.
func gateUploadFlags(flags gateFlags) (flag, event string, err error) {
	flag = flags.uploadTests
	if flags.noUploadTests {
		if flag != uploadAuto {
			return "", "", fmt.Errorf("--upload-tests and --no-upload-tests disagree; pass one")
		}
		flag = uploadOff
	}
	event, err = parseTestEvent("--tests-event", flags.testsEvent)
	if err != nil {
		return "", "", err
	}
	if event == "" {
		event = testEventForGitHub(flags.event)
	}
	return flag, event, nil
}

// beginGateTestsUpload decides whether this gate uploads its test runs, and
// when it does, begins the run the test rows record into. nil is no upload,
// said in one line on out unless tests.upload is never and nothing asked.
func beginGateTestsUpload(ctx context.Context, out io.Writer, root string, cfg *config.ProjectConfig, flags gateFlags) (*gateTestsUpload, error) {
	flag, event, err := gateUploadFlags(flags)
	if err != nil {
		return nil, err
	}
	want, why := testUploadWanted(flag, cfg.Tests.Upload, testUploadInCI())
	switch {
	case why != "":
		return &gateTestsUpload{flag: flag, event: event, skipped: why}, nil
	case !want:
		if flag != uploadOff && cfg.Tests.Upload != config.TestsUploadNever {
			fmt.Fprintln(out, "tests upload: off outside CI (--upload-tests, or forge.yaml tests.upload: always, uploads the runs the test rows record)")
		}
		return nil, nil
	}
	u := &gateTestsUpload{flag: flag, event: event}
	if testcapture.Off(os.Getenv) {
		u.skipped = testcapture.EnvTests + "=off: the test rows record nothing"
		return u, nil
	}
	if dir := strings.TrimSpace(os.Getenv(testcapture.EnvRun)); dir != "" {
		// A caller grouping lanes already (`forge test run`): the rows
		// join its run, which stays the caller's.
		u.dir = dir
		return u, nil
	}
	res := testcapture.Begin(ctx, testcapture.BeginOptions{Dir: root, ProjectRoot: root, ForgeVersion: buildinfo.Version()})
	if !res.Recording {
		u.skipped = "could not begin a test run to record into: " + strings.Join(res.Warnings, "; ")
		return u, nil
	}
	u.dir, u.owned = res.Dir, true
	return u, nil
}

// env is the variable the test rows get so their lanes record into the
// run; "" when they record into none of the gate's.
func (u *gateTestsUpload) env() string {
	if u == nil || u.dir == "" {
		return ""
	}
	return testcapture.EnvRun + "=" + u.dir
}

// finish uploads the run's lanes, writing the outcome's line to out. Its
// error is a required upload that did not happen.
func (u *gateTestsUpload) finish(ctx context.Context, out io.Writer, root string) error {
	if u == nil {
		return nil
	}
	skip := func(why string, counts bool) error {
		u.result = &testreport.Upload{Status: testUploadSkipped, Error: why, Event: u.event}
		fmt.Fprintln(out, testUploadNoteAs(gateTestsVerb, &testUpload{Upload: *u.result}))
		if counts && u.flag == uploadRequired {
			return verdictErr(exitRefused, "tests upload required, and it did not happen: "+why)
		}
		return nil
	}
	if u.skipped != "" {
		return skip(u.skipped, true)
	}
	run, err := testlocal.Open(u.dir)
	if err != nil {
		return skip("cannot read the test run "+u.dir+": "+err.Error(), true)
	}
	if len(run.Lanes) == 0 {
		if u.owned {
			_ = os.RemoveAll(u.dir)
		}
		return skip("no test row recorded a lane (cached, deferred, skipped or not selected): nothing to upload", false)
	}
	all, _, err := testlocal.List(root)
	if err != nil {
		all = []*testlocal.Run{run}
	}
	a, err := testlocal.Assemble(ctx, testlocal.Options{ProjectRoot: root, Runs: []*testlocal.Run{run}, AllRuns: all, Git: testGit})
	if err != nil {
		up := &testUpload{Upload: testreport.Upload{Status: testUploadFailed, Error: "cannot read the run's lanes: " + firstLine(err.Error()), Event: u.event}}
		u.result = &up.Upload
		fmt.Fprintln(out, testUploadNoteAs(gateTestsVerb, up))
		if u.flag == uploadRequired {
			return verdictErr(exitRefused, "tests upload required, and it did not happen: "+up.Error)
		}
		return nil
	}
	rep := a.Report("")
	if err := applyTestUpload(ctx, out, rep, u.flag, testUploadInput{root: root, runs: []*testlocal.Run{run}, a: a, event: u.event, verb: gateTestsVerb}); err != nil {
		return err
	}
	u.result = rep.Upload
	if u.result != nil && u.result.Status != testUploadOK && u.flag == uploadRequired {
		return verdictErr(exitRefused, "tests upload required, and it did not happen: "+u.result.Error)
	}
	return nil
}
