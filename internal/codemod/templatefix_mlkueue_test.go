package codemod

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/mldiscover"
)

// The values ml discover proposed before v1.34.0, active and commented out,
// become today's TestedCharts values; enable = False is listed, not guessed.
func TestMLKueueWaitForPodsReadyFix(t *testing.T) {
	kueue, ok := mldiscover.TestedChartFor(mldiscover.KindKueue)
	if !ok {
		t.Fatal("no tested Kueue chart")
	}
	if strings.Contains(kueue.Values, "enable") {
		t.Fatalf("the tested Kueue values set enable again, which Kueue 0.21 refuses:\n%s", kueue.Values)
	}
	const oldLine = `waitForPodsReady = {enable = True, timeout = "10m", blockAdmission = False, requeuingStrategy = {timestamp = "Eviction", backoffLimitCount = 5}}`
	var newLine string
	for _, l := range strings.Split(kueue.Values, "\n") {
		if strings.Contains(l, "waitForPodsReady") {
			newLine = strings.TrimSpace(l)
		}
	}
	src := "queue = forge.Install {values = {\n                " + oldLine + "\n}}\n" +
		"    #             " + oldLine + "\n"
	want := "queue = forge.Install {values = {\n                " + newLine + "\n}}\n" +
		"    #             " + newLine + "\n"

	dir := t.TempDir()
	tfWrite(t, dir, "deploy/kcl/prod/ml.k", src)
	tfWrite(t, dir, "deploy/kcl/dev/ml.k", "waitForPodsReady = {enable = False, timeout = \"5m\"}\n")

	dry := runFix(t, dir, "ml-kueue-wait-for-pods-ready", false)
	if len(dry.Rewrites) != 1 || !strings.HasPrefix(dry.Rewrites[0], "deploy/kcl/prod/ml.k: ") {
		t.Fatalf("dry run rewrites = %v, want deploy/kcl/prod/ml.k", dry.Rewrites)
	}
	if len(dry.Next) != 1 || !strings.HasPrefix(dry.Next[0], "deploy/kcl/dev/ml.k: ") {
		t.Fatalf("dry run next = %v, want deploy/kcl/dev/ml.k listed", dry.Next)
	}
	if got := tfRead(t, dir, "deploy/kcl/prod/ml.k"); got != src {
		t.Fatalf("dry run wrote the file:\n%s", got)
	}

	runFix(t, dir, "ml-kueue-wait-for-pods-ready", true)
	if got := tfRead(t, dir, "deploy/kcl/prod/ml.k"); got != want {
		t.Fatalf("rewritten ml.k:\n%s\nwant:\n%s", got, want)
	}
	if again := runFix(t, dir, "ml-kueue-wait-for-pods-ready", true); len(again.Rewrites) != 0 {
		t.Fatalf("second run rewrote again: %v", again.Rewrites)
	}
}
