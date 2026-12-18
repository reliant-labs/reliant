package cli

// The run marks `forge test report --upload --event` and `forge ci gate
// --tests-event` take: what kind of run an upload records, so a main gate on
// a machine outside any CI provider is not recorded as a developer's local
// run.
//
// A mark goes up as RecordTestRun's asserted `event`, which the control plane
// keeps apart from its ci_event (output-only, filled from a verified GitHub
// OIDC token) and which ListTestRuns filters on (`forge test report --slow
// --event`). A control plane that predates the field drops it, so the mark
// also goes up as the fields every control plane takes: main, release and pr
// record the run with source CI (a gate's run, not a person's), and main also
// names the default branch when the run recorded none (a gate on a detached
// checkout records no branch, and the control plane scores flakes and reads
// the flake policy from default-branch runs only). local records it as a
// local run. The mark itself is said in the report's `upload.event` and on
// the upload's stderr line.

import (
	"context"
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/internal/testlocal"
)

// The run marks.
const (
	testEventMain    = "main"
	testEventRelease = "release"
	testEventPR      = "pr"
	testEventLocal   = "local"
)

// testEvents are the marks, in the order help names them.
var testEvents = []string{testEventMain, testEventRelease, testEventPR, testEventLocal}

// parseTestEvent checks a mark; "" is no mark.
func parseTestEvent(flag, v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return "", nil
	}
	for _, e := range testEvents {
		if v == e {
			return v, nil
		}
	}
	return "", fmt.Errorf("%s %q: use %s", flag, v, strings.Join(testEvents, ", "))
}

// testEventForGitHub is the mark a GitHub event name implies (the gate's
// --event): a push is main's, a pull request's or a merge group's is pr. Any
// other event implies none.
func testEventForGitHub(event string) string {
	name, _, _ := strings.Cut(strings.TrimSpace(event), ".")
	switch name {
	case "push":
		return testEventMain
	case "pull_request", "pull_request_target", "merge_group":
		return testEventPR
	}
	return ""
}

// testDefaultBranch is the name of root's default branch ("main"), "" when
// git cannot say. A seam: tests decide it.
var testDefaultBranch = func(ctx context.Context, root string) string {
	b := testlocal.DefaultBranch(ctx, testGit, root)
	return strings.TrimPrefix(b, "origin/")
}

// applyTestEvent marks one lane run's request as event says.
func applyTestEvent(req *wireRecordTestRunRequest, event, defaultBranch string) {
	req.Event = event
	switch event {
	case testEventMain, testEventRelease, testEventPR:
		req.Source = testSourceCI
		if event == testEventMain && req.Branch == "" {
			req.Branch = defaultBranch
		}
	case testEventLocal:
		// The caller says this is no CI job's run, whatever the
		// environment it was captured in looked like.
		req.Source, req.CI = testSourceLocal, nil
	}
}
