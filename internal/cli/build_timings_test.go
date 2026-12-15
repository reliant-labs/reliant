package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

// c3cf37f0: a standalone `forge env build --release` printed no stage times,
// so its record phase (static sites, SBOMs, vuln scan, ledger, bundle) could
// not be profiled from its output. It now prints the same stage table
// `forge env up` does, to stderr.
func TestEnvBuildTimings_PrintsEveryStageNested(t *testing.T) {
	t.Setenv("FORGE_BUILD_TIMINGS", "")
	var errOut bytes.Buffer
	ctx, finish := withEnvBuildTimings(context.Background(), false, &errOut)
	_ = timedStep(ctx, "record", func(ctx context.Context) error {
		_ = timedStep(ctx, "static-sites", func(context.Context) error { return nil })
		return timedStep(ctx, "cut", func(ctx context.Context) error {
			_ = timedStep(ctx, "sbom", func(context.Context) error { return nil })
			_ = timedStep(ctx, "vuln-scan", func(context.Context) error { return nil })
			return timedStep(ctx, "ledger", func(context.Context) error { return errors.New("ledger refused") })
		})
	})
	finish(errors.New("cut failed"))

	out := errOut.String()
	if !strings.Contains(out, "[build] timings — failed in") {
		t.Fatalf("no table header in %q", out)
	}
	for _, row := range []string{"record", "  static-sites", "  cut", "    sbom", "    vuln-scan", "    ledger"} {
		if !strings.Contains(out, "\n  "+row+" ") {
			t.Errorf("table has no %q row:\n%s", row, out)
		}
	}
	if !strings.Contains(out, "failed\n") {
		t.Errorf("the failed stage is not marked failed:\n%s", out)
	}
}

func TestEnvBuildTimings_RecordsNothingWhereItShouldNot(t *testing.T) {
	t.Run("FORGE_BUILD_TIMINGS=0", func(t *testing.T) {
		t.Setenv("FORGE_BUILD_TIMINGS", "0")
		assertNoBuildTimings(context.Background(), t, false)
	})
	t.Run("--plan", func(t *testing.T) {
		t.Setenv("FORGE_BUILD_TIMINGS", "")
		assertNoBuildTimings(context.Background(), t, true)
	})
	t.Run("under forge env up, whose recorder owns the spans", func(t *testing.T) {
		t.Setenv("FORGE_BUILD_TIMINGS", "")
		up := newUpTimings(nil)
		assertNoBuildTimings(withUpTimings(context.Background(), up), t, false)
		if _, phases := up.finish(); len(phases) != 1 || phases[0].Name != "cut" {
			t.Errorf("env up's recorder got %+v, want the build's cut span", phases)
		}
	})
}

func assertNoBuildTimings(parent context.Context, t *testing.T, plan bool) {
	t.Helper()
	var errOut bytes.Buffer
	ctx, finish := withEnvBuildTimings(parent, plan, &errOut)
	_ = timedStep(ctx, "cut", func(context.Context) error { return nil })
	finish(nil)
	if errOut.Len() != 0 {
		t.Errorf("printed a build timings table: %q", errOut.String())
	}
}
