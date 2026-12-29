package cli

import (
	"testing"

	"github.com/reliant-labs/forge/internal/config"
)

// Shared verdicts are off unless a flag or forge.yaml turns them on; a flag
// wins over the config block, and publishing implies reading.
func TestGateSharing(t *testing.T) {
	block := &config.CIGateSharedVerdicts{Remote: "upstream", Ref: "refs/notes/v", Publish: true}
	for _, tc := range []struct {
		name  string
		cfg   *config.CIGateSharedVerdicts
		flags gateFlags
		want  gateSharingPlan
	}{
		{"default off", nil, gateFlags{}, gateSharingPlan{remote: "origin"}},
		{"bare flag", nil, gateFlags{sharedVerdicts: sharedVerdictsDefault}, gateSharingPlan{on: true, remote: "origin", from: "--shared-verdicts"}},
		{"flag names a remote", nil, gateFlags{sharedVerdicts: "mirror"}, gateSharingPlan{on: true, remote: "mirror", from: "--shared-verdicts"}},
		{"publish implies read", nil, gateFlags{publishVerdicts: true}, gateSharingPlan{on: true, publish: true, remote: "origin", from: "--publish-verdicts"}},
		{"config block", block, gateFlags{}, gateSharingPlan{on: true, publish: true, remote: "upstream", ref: "refs/notes/v", from: "forge.yaml ci.gate.shared_verdicts"}},
		{"bare flag keeps the configured remote", block, gateFlags{sharedVerdicts: sharedVerdictsDefault}, gateSharingPlan{on: true, publish: true, remote: "upstream", ref: "refs/notes/v", from: "--shared-verdicts"}},
		{"off overrides the config", block, gateFlags{sharedVerdicts: "off"}, gateSharingPlan{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.ProjectConfig{}
			cfg.CI.Gate.SharedVerdicts = tc.cfg
			if got := gateSharing(cfg, tc.flags); got != tc.want {
				t.Fatalf("gateSharing = %+v, want %+v", got, tc.want)
			}
		})
	}
}
