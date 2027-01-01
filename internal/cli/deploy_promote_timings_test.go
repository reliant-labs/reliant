package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/phasehook"
)

func TestDeployJSONDispatchCarriesTimings(t *testing.T) {
	if testing.Short() {
		t.Skip("drives deploy build/cut and promotion orchestration; runs in task test")
	}
	for _, versioned := range []bool{false, true} {
		for _, refused := range []bool{false, true} {
			name := "no-version"
			if versioned {
				name = "named-release"
			}
			if refused {
				name += "/failed-follow"
			}
			t.Run(name, func(t *testing.T) {
				dir := deployAllProject(t)
				t.Chdir(dir)
				t.Setenv("FORGE_DEPLOY_TIMINGS", "0")
				builds := stubDeployBuild(t, dir, map[string]string{"api": sha("1")})
				ledger := testLedger(t, dir)
				f := deployCmdFlags{jsonOut: true}
				f.promote.yes = true
				f.promote.run.None = true
				if versioned {
					r := ociRelease("v1.2.3", map[string]string{"api": sha("1")})
					r.SetProvenance(deployTestProvenance())
					if _, err := ledger.Releases.Cut(context.Background(), r); err != nil {
						t.Fatal(err)
					}
					f.promote.version = r.Version
				}
				followErr := errors.New("fixture follow-through refusal")
				old := runPromoteClientDeploy
				runPromoteClientDeploy = func(ctx context.Context, _ string, opts deployOptions) error {
					if opts.preflightOnly {
						return nil
					}
					_, span := phasehook.Start(ctx, "fixture-follow")
					span.End(nil)
					if refused {
						return followErr
					}
					return nil
				}
				t.Cleanup(func() { runPromoteClientDeploy = old })
				var err error
				out := captureStdout(t, func() { err = dispatchDeployCmd(context.Background(), "prod", f) })
				if refused {
					if err == nil || !strings.Contains(err.Error(), followErr.Error()) {
						t.Fatalf("want follow refusal, got %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				requireOneJSONDocument(t, out)
				var doc promotePlan
				if err := json.Unmarshal([]byte(out), &doc); err != nil {
					t.Fatal(err)
				}
				if doc.AttemptID == "" || !doc.Applied {
					t.Fatalf("missing attempt or promotion: %s", out)
				}
				found := false
				timed := map[string]bool{}
				for _, phase := range doc.Phases {
					timed[phase.Name] = true
					if strings.HasSuffix(phase.Name, "/fixture-follow") {
						found = true
					}
				}
				for _, name := range []string{"rollback-floors", "pgo-check", "hosted-platforms", "change-set", "vulnerabilities", "convergence"} {
					if !timed["promote/"+name] {
						t.Errorf("the promote stage does not time %s: %v", name, timed)
					}
				}
				if !found {
					t.Fatalf("missing late follow-through timing: %s", out)
				}
				if versioned && len(*builds) != 0 || !versioned && len(*builds) != 1 {
					t.Fatalf("wrong dispatch: versioned=%v builds=%d", versioned, len(*builds))
				}
			})
		}
	}
}
