package cli

import (
	"context"
	"testing"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/pkg/release"
)

func TestDeployUntilServingFlag(t *testing.T) {
	var flags promoteCmdFlags
	cmd := &cobra.Command{}
	registerPromoteFlags(cmd, &flags)
	if flags.untilServing {
		t.Fatal("serving-only wait must be opt-in")
	}
	if err := cmd.ParseFlags([]string{"--until-serving"}); err != nil {
		t.Fatal(err)
	}
	if !flags.untilServing {
		t.Fatal("--until-serving was not parsed")
	}
	if err := validatePromoteFollow(promoteFollowOptions{NoWait: true, UntilServing: true}); err == nil {
		t.Fatal("serving-only wait with no wait must be refused")
	}
}

func TestDeployServingThresholdOptIn(t *testing.T) {
	for _, serving := range []bool{false, true} {
		for _, path := range []string{"hosted", "hub", "snapshot"} {
			t.Run(path+map[bool]string{false: "/default", true: "/serving"}[serving], func(t *testing.T) {
				var wait capturedWait
				wait.install(t)
				follow := promoteFollowOptions{UntilServing: serving}
				switch path {
				case "hosted":
					_, store := hostedPromoteFixture(t, "v1")
					if _, err := runHostedPromote(t, store, "v2", promoteOptions{Follow: &follow}); err != nil {
						t.Fatal(err)
					}
				case "hub":
					if err := followHubConverged(context.Background(), "prod", promotePlan{}, nil, follow); err != nil {
						t.Fatal(err)
					}
				case "snapshot":
					bindings, _ := selfManagedFixture()
					ledger := envLedger{Hosted: true, Units: hubUnitsIf(true), Bindings: bindings}
					if err := executeSnapshotPromotion(context.Background(), release.Release{Version: "v2"}, ledger, promoteOptions{Follow: &follow}, release.Plan{}, "p-1", &release.BundleRecord{}, &release.Snapshot{Environment: "prod"}); err != nil {
						t.Fatal(err)
					}
				}
				if len(wait.calls) != 1 {
					t.Fatalf("wait calls = %d, want 1", len(wait.calls))
				}
				if wait.calls[0].UntilServing != serving {
					t.Fatalf("UntilServing = %v, want %v", wait.calls[0].UntilServing, serving)
				}
			})
		}
	}
}
