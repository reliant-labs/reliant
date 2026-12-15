package main

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// TestSDKReplaceGatesTheReleaseRecord: the `sdk-replace` job
// (scripts/check-sdk-replace.sh: go.mod keeps
// `replace github.com/reliant-labs/reliant/sdk/go => ./sdk/go`) is a release
// blocker. reliant#4463, #4474 and #4485 each merged a main without that line,
// and nothing failed until the next public-proto PR failed forge generate. So
// on a push to main, `release-record` must wait for the job and must refuse to
// assemble and publish the record (`scripts/release-gate.sh assemble`, which
// pushes refs/notes/release-gate) unless it succeeded: release:tag then
// refuses the commit. This runs the job's real guard script from ci.yml
// against synthetic `needs` documents, as TestPlaywrightFailsClosedInAggregation
// does for the path lanes.
func TestSDKReplaceGatesTheReleaseRecord(t *testing.T) {
	requireShellTools(t)
	wf := loadCIWorkflow(t)

	sr := wf.job(t, "sdk-replace")
	if sr.If != "" {
		t.Errorf("sdk-replace has if=%q: it must run on every event, a push to main included", sr.If)
	}
	if _, st := sr.step(t, "sdk-replace", "go.mod replaces the Go SDK with ./sdk/go"); !strings.Contains(st.Run, "scripts/check-sdk-replace.sh") || st.ContinueOnError != nil {
		t.Errorf("sdk-replace's step must run scripts/check-sdk-replace.sh and fail the job: run=%q continue-on-error=%v", st.Run, st.ContinueOnError)
	}
	for _, j := range []string{"release-record", "ci-result"} {
		if !slices.Contains(wf.job(t, j).needs(), "sdk-replace") {
			t.Errorf("%s does not `needs: sdk-replace`: a main that lost the Go SDK replace would not stop it", j)
		}
	}

	rr := wf.job(t, "release-record")
	guardIdx, guard := rr.step(t, "release-record", "The path lanes passed")
	assembleIdx, assemble := rr.step(t, "release-record", "Assemble the record")
	if !strings.Contains(assemble.Run, "release-gate.sh assemble") {
		t.Fatalf("harness: %q no longer runs release-gate.sh assemble (which writes and publishes the record); point this test at the step that does", assemble.Name)
	}
	if guardIdx >= assembleIdx {
		t.Errorf("the guard (step %d) must run before the record is assembled and published (step %d)", guardIdx, assembleIdx)
	}
	if guard.If != "" || guard.ContinueOnError != nil {
		t.Errorf("the guard must be unconditional and fatal, has if=%q continue-on-error=%v", guard.If, guard.ContinueOnError)
	}
	for i, st := range rr.Steps {
		if i < guardIdx && (strings.Contains(st.Run, "release-gate.sh") || strings.Contains(st.Run, "git push")) {
			t.Errorf("step %d (%q) writes or publishes before the guard runs", i, st.Name)
		}
	}

	green := map[string]string{
		"lanes": "success", "release-gate": "success", "playwright": "success",
		"electron-package": "success", "sdk-replace": "success",
	}
	run := func(t *testing.T, results map[string]string) (bool, string) {
		t.Helper()
		return ciShell(t, guard.Run, map[string]string{"RESULTS": needsJSON(results)})
	}
	if ok, out := run(t, green); !ok {
		t.Fatalf("harness: the guard fails with every need green, so the cases below prove nothing:\n%s", out)
	}
	for _, bad := range []string{"failure", "cancelled", "skipped", ""} {
		name := bad
		if name == "" {
			name = "missing"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := maps.Clone(green)
			if bad == "" {
				delete(r, "sdk-replace")
			} else {
				r["sdk-replace"] = bad
			}
			ok, out := run(t, r)
			if ok {
				t.Fatalf("sdk-replace %s: the release record would be assembled and published", name)
			}
			if !strings.Contains(out, "sdk-replace: "+name) {
				t.Errorf("sdk-replace %s: the guard failed without naming the job:\n%s", name, out)
			}
		})
	}
}
