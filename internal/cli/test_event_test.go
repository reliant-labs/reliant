package cli

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/testreport"
)

// --event marks the uploaded runs with what RecordTestRun takes: main,
// release and pr are CI runs (main on the default branch when the run named
// none), local a local one whatever its capture saw; the mark is the report's
// upload.event.
func TestTestReportUploadEventMarksTheRuns(t *testing.T) {
	prev := testDefaultBranch
	testDefaultBranch = func(context.Context, string) string { return "main" }
	t.Cleanup(func() { testDefaultBranch = prev })

	for _, c := range []struct {
		event, runBranch string
		ci               bool
		source, branch   string
		sendsCI          bool
	}{
		{testEventMain, "", false, testSourceCI, "main", false},
		{testEventMain, "feat", false, testSourceCI, "feat", false},
		{testEventRelease, "", false, testSourceCI, "", false},
		{testEventPR, "feat", false, testSourceCI, "feat", false},
		{testEventLocal, "feat", true, testSourceLocal, "feat", false},
		{"", "feat", true, testSourceCI, "feat", true},
	} {
		t.Run(c.event+"/"+c.runBranch, func(t *testing.T) {
			fake := &fakeTestsService{features: []string{hostedTestFeatureResults}}
			trUploadProject(t, trStream("pass"), 0, fake, func(m *testreport.RunManifest) {
				m.Branch = c.runBranch
				if c.ci {
					m.CI = &testreport.ManifestCI{Provider: "github", RunID: "7", Event: "push"}
				}
			})
			args := []string{"--upload"}
			if c.event != "" {
				args = append(args, "--event", c.event)
			}
			rep, code := trReport(t, args...)
			if code != exitOK || rep.Upload == nil || rep.Upload.Status != testUploadOK || rep.Upload.Event != c.event {
				t.Fatalf("exit %d upload %+v", code, rep.Upload)
			}
			recs := fake.recorded()
			if len(recs) != 1 {
				t.Fatalf("%d RecordTestRun calls", len(recs))
			}
			b := recs[0]
			branch, _ := b["branch"].(string)
			_, sentCI := b["ci"]
			if b["source"] != c.source || branch != c.branch || sentCI != c.sendsCI {
				t.Errorf("source %v branch %q ci %v; want %s %q %v", b["source"], branch, sentCI, c.source, c.branch, c.sendsCI)
			}
			// The mark itself goes up as the run's asserted event, and
			// no event key at all for none.
			event, sentEvent := b["event"]
			if sentEvent != (c.event != "") || (sentEvent && event != c.event) {
				t.Errorf("event %v (sent %v); want %q", event, sentEvent, c.event)
			}
		})
	}

	trUploadProject(t, trStream("pass"), 0, &fakeTestsService{}, nil)
	if _, code := trRun(t, newTestReportCmd(), "--upload", "--event", "nightly"); code == exitOK {
		t.Error("an unknown --event was accepted")
	}
}

func TestTestUploadNoteNamesTheEvent(t *testing.T) {
	up := &testUpload{Upload: testreport.Upload{Status: testUploadOK, URL: "https://console.test/x", Event: testEventMain},
		Runs: []testUploadRun{{Status: testUploadOK}, {Status: testUploadPartial}}}
	if got, want := testUploadNoteAs(gateTestsVerb, up), "forge ci gate: uploaded 2 lane run(s) as main: https://console.test/x"; got != want {
		t.Errorf("note %q, want %q", got, want)
	}
	up.Event = ""
	if got, want := testUploadNote(up), "forge test report: uploaded 2 lane run(s): https://console.test/x"; got != want {
		t.Errorf("note %q, want %q (scripts read it)", got, want)
	}
}
