package cli

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cigate"
	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/exitcode"
	"github.com/reliant-labs/forge/internal/testcapture"
	"github.com/reliant-labs/forge/pkg/testreport"
)

func TestGateUploadFlags(t *testing.T) {
	for _, c := range []struct {
		flags       gateFlags
		flag, event string
	}{
		{gateFlags{}, uploadAuto, ""},
		{gateFlags{uploadTests: uploadRequired}, uploadRequired, ""},
		{gateFlags{noUploadTests: true}, uploadOff, ""},
		// The tier's GitHub event implies the mark...
		{gateFlags{event: "push"}, uploadAuto, testEventMain},
		{gateFlags{event: "pull_request.synchronize"}, uploadAuto, testEventPR},
		{gateFlags{event: "merge_group"}, uploadAuto, testEventPR},
		{gateFlags{event: "schedule"}, uploadAuto, ""},
		// ...and --tests-event says it outright.
		{gateFlags{event: "push", testsEvent: "Release"}, uploadAuto, testEventRelease},
	} {
		flag, event, err := gateUploadFlags(c.flags)
		if err != nil || flag != c.flag || event != c.event {
			t.Errorf("gateUploadFlags(%+v) = %q, %q, %v; want %q, %q", c.flags, flag, event, err, c.flag, c.event)
		}
	}
	if _, _, err := gateUploadFlags(gateFlags{uploadTests: uploadOn, noUploadTests: true}); err == nil {
		t.Error("--upload-tests with --no-upload-tests must be refused")
	}
	if _, _, err := gateUploadFlags(gateFlags{testsEvent: "nightly"}); err == nil || !strings.Contains(err.Error(), "main, release, pr, local") {
		t.Errorf("an unknown mark must name the valid ones, got %v", err)
	}
}

// gateUploadYAML's fake-unit writes a go test lane into the run the gate
// exports to its test rows, as `task test`'s `forge test capture` does
// (nothing when the gate exports none); records-nothing is a test row that
// records nothing; elsewhere, of another lane, fails if it is given a run.
const gateUploadYAML = `name: shop
module_path: example.com/shop
ci:
  gate:
    extra_checks:
      - name: fake-unit
        lane: test
        command: [sh, -c, "[ -n \"$FORGE_TEST_RUN\" ] || exit 0; mkdir -p \"$FORGE_TEST_RUN/unit\" && cp \"$SRC/results.json\" \"$SRC/capture.json\" \"$FORGE_TEST_RUN/unit/\""]
        env: {SRC: "__SRC__"}
      - name: records-nothing
        lane: test
        command: [sh, -c, "true"]
      - name: elsewhere
        lane: fake
        command: [sh, -c, "[ -z \"$FORGE_TEST_RUN\" ]"]
`

// gateUploadProject is a committed project (on a detached HEAD, so its runs
// record no branch) whose gate is gateUploadYAML, in CI, uploading to fake.
func gateUploadProject(t *testing.T, fake *fakeTestsService) string {
	t.Helper()
	covBRequireTool(t, "sh")
	covBRequireTool(t, "git")
	src := t.TempDir()
	trWrite(t, filepath.Join(src, "results.json"), trStream("pass"))
	trJSON(t, filepath.Join(src, "capture.json"), testreport.LaneManifest{
		Schema: testreport.LaneManifestSchema, Lane: "unit", Format: testreport.LaneFormatGoJSON,
		Results: testreport.LaneResultsParsed, ResultsFile: "results.json", Coverage: []testreport.LaneCoverageInput{},
	})
	dir := t.TempDir()
	// Slashes: in the double-quoted YAML string a Windows path's backslashes
	// would be escapes.
	mustWriteFile(t, filepath.Join(dir, "forge.yaml"), strings.ReplaceAll(gateUploadYAML, "__SRC__", filepath.ToSlash(src)))
	mustWriteFile(t, filepath.Join(dir, ".gitignore"), ".forge/\n")
	gitInit(t, dir)
	mustGit(t, dir, "checkout", "-q", "--detach")
	if err := cmdutil.SetProjectDir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmdutil.SetProjectDir("") })
	t.Chdir(dir)
	t.Setenv(cigate.CacheDirEnv, t.TempDir())
	t.Setenv("CI_LOG_DIR", filepath.Join(t.TempDir(), "logs"))
	for _, e := range []string{cigate.OnlyEnv, cigate.SkipEnv, cigate.FullEnv, cigate.BaseEnv, cigate.NoCacheEnv, "CI_REPORT", "GITHUB_STEP_SUMMARY", "GITHUB_ACTIONS", testcapture.EnvRun, testcapture.EnvTests} {
		t.Setenv(e, "")
	}

	trNoControlPlane(t)
	testUploadInCI = func() bool { return true }
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	isolatedCredentials(t)
	t.Setenv(cloud.DefaultTokenEnv, "rlat_test")
	t.Setenv(cloud.ConsoleURLEnv, "https://console.test")
	withProjectName(t, "shop")
	testUploadControlPlane = func(context.Context) (*cloud.Declaration, error) {
		return &cloud.Declaration{Endpoint: srv.URL}, nil
	}
	prevBranch, prevGit := testDefaultBranch, testGit
	testDefaultBranch = func(context.Context, string) string { return "main" }
	testGit = func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		return cmd.Output()
	}
	t.Cleanup(func() { testDefaultBranch, testGit = prevBranch, prevGit })
	return dir
}

func gateUploadDoc(t *testing.T, stdout string) cigate.Document {
	t.Helper()
	var doc cigate.Document
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("stdout is not one document: %v\n%s", err, stdout)
	}
	return doc
}

// The gate's test rows record into one run the gate begins, and in CI the
// gate uploads it with the mark --tests-event gives: a main gate's run is a
// CI run on the default branch, though it ran on a detached checkout outside
// any CI provider.
func TestCIGateUploadsTheRunItsTestRowsRecorded(t *testing.T) {
	fake := &fakeTestsService{features: []string{hostedTestFeatureResults}}
	dir := gateUploadProject(t, fake)

	stdout, stderr, err := covBRunGate(t, "test", "--only", "fake-unit", "--tests-event", "main", "--json")
	if err != nil {
		t.Fatalf("gate: %v\n%s", err, stderr)
	}
	doc := gateUploadDoc(t, stdout)
	if doc.TestsUpload == nil || doc.TestsUpload.Status != testUploadOK || doc.TestsUpload.Event != testEventMain {
		t.Fatalf("tests_upload %+v\n%s", doc.TestsUpload, stderr)
	}
	if !strings.Contains(stderr, "forge ci gate: uploaded 1 lane run(s) as main") {
		t.Errorf("no upload line after the table:\n%s", stderr)
	}
	recs := fake.recorded()
	if len(recs) != 1 {
		t.Fatalf("%d RecordTestRun calls, want the one lane", len(recs))
	}
	b := recs[0]
	head, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{
		"project": "shop", "lane": "unit", "source": testSourceCI, "branch": "main", "gitCommit": strings.TrimSpace(string(head)),
	} {
		if b[k] != want {
			t.Errorf("%s = %v, want %v", k, b[k], want)
		}
	}
	// The one run the gate began holds the lane the check recorded.
	runs, err := os.ReadDir(testreport.RunsRoot(dir))
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs %v, %v: want the gate's one run", runs, err)
	}
	if _, err := os.Stat(filepath.Join(testreport.RunsRoot(dir), runs[0].Name(), "unit", testreport.LaneManifestFile)); err != nil {
		t.Errorf("the check did not record into the gate's run: %v", err)
	}

	// The same tree again: the cache answers the check, nothing runs, and
	// the gate removes the run nothing recorded into, so it never becomes
	// the newest run `forge test report` reads.
	stdout, stderr, err = covBRunGate(t, "test", "--only", "fake-unit", "--tests-event", "main", "--json")
	if err != nil {
		t.Fatalf("second gate: %v\n%s", err, stderr)
	}
	doc = gateUploadDoc(t, stdout)
	if !doc.Checks[0].Cached {
		t.Fatalf("the second gate's check was not cached (a run directory in the env must not change its key): %+v", doc.Checks[0])
	}
	if doc.TestsUpload == nil || doc.TestsUpload.Status != testUploadSkipped || !strings.Contains(doc.TestsUpload.Error, "nothing to upload") {
		t.Errorf("tests_upload %+v", doc.TestsUpload)
	}
	if runs, _ := os.ReadDir(testreport.RunsRoot(dir)); len(runs) != 1 {
		t.Errorf("%d runs: the empty run was not removed", len(runs))
	}
	if len(fake.recorded()) != 1 {
		t.Errorf("a gate that recorded nothing uploaded something")
	}
}

// A gate whose rows record nothing has nothing to upload, which even
// --upload-tests=required does not count; a required upload the control
// plane cannot take fails the gate with exit 4, and outside CI nothing is
// uploaded unless asked.
func TestCIGateTestUploadExitCodes(t *testing.T) {
	fake := &fakeTestsService{}
	gateUploadProject(t, fake)

	if _, stderr, err := covBRunGate(t, "test", "--only", "records-nothing", "--upload-tests=required"); err != nil {
		t.Fatalf("a gate with nothing recorded failed a required upload: %v\n%s", err, stderr)
	}

	stdout, stderr, err := covBRunGate(t, "test", "--only", "fake-unit", "--upload-tests=required", "--json")
	if exitcode.Of(err) != exitRefused {
		t.Fatalf("a required upload the control plane cannot take: exit %d (%v), want 4\n%s", exitcode.Of(err), err, stderr)
	}
	doc := gateUploadDoc(t, stdout)
	if doc.ExitCode != exitRefused || doc.Verdict != cigate.VerdictPass || doc.TestsUpload == nil || doc.TestsUpload.Status != testUploadSkipped {
		t.Errorf("document exit %d verdict %s upload %+v", doc.ExitCode, doc.Verdict, doc.TestsUpload)
	}

	// A check of another lane is no test row: it gets no run to record
	// into (its command fails if it sees one).
	if _, stderr, err := covBRunGate(t, "fake", "--no-cache"); err != nil {
		t.Fatalf("a check outside the test lanes saw the gate's run: %v\n%s", err, stderr)
	}

	testUploadInCI = func() bool { return false }
	stdout, stderr, err = covBRunGate(t, "test", "--only", "fake-unit", "--no-cache", "--json")
	if err != nil {
		t.Fatalf("gate: %v\n%s", err, stderr)
	}
	if doc := gateUploadDoc(t, stdout); doc.TestsUpload != nil {
		t.Errorf("a local gate uploaded unasked: %+v", doc.TestsUpload)
	}
	if !strings.Contains(stderr, "tests upload: off outside CI") {
		t.Errorf("a local gate must say its upload is off:\n%s", stderr)
	}
}
