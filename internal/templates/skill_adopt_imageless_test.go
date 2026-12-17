package templates_test

import (
	"strings"
	"testing"
)

// TestAdoptPlaybooksKnowImagelessDeploysAndHeartbeats pins the adopt
// playbooks to what ships. They were written before forge.OnExternal could
// ship a release's file (an .ipa, a functions bundle) in an env with no
// image, before forge.platforms.supabase / testflight / googleplay, and before
// forge.Heartbeat, and they went on telling agents that forge "cannot drive"
// those deploys and that a missed pg_cron run "goes unnoticed" — so an agent
// adopting a native app on Supabase stopped at rung 1.
func TestAdoptPlaybooksKnowImagelessDeploysAndHeartbeats(t *testing.T) {
	t.Parallel()
	skills := shippedSkills(t)
	stale := []string{
		"refuses a release that names no container image",
		"refuses a release with no container image",
		"there is no check-in primitive",
		"forge has no check-in",
		"no check-in or heartbeat",
		"goes unnoticed",
		"Google Play has no preset",
	}
	want := map[string][]string{
		"forge/adopt/any-stack/SKILL.md":                        {"forge.Heartbeat", "Platform presets"},
		"forge/adopt/supabase/SKILL.md":                         {"forge.platforms.supabase.Functions", "forge.Heartbeat", "--yes"},
		"forge/adopt/mobile-app/SKILL.md":                       {"forge.platforms.testflight.Upload", "forge.platforms.googleplay.Upload"},
		"forge/adopt/data-ml-jobs/SKILL.md":                     {"forge.Heartbeat"},
		"forge/observability/instrument/supabase-edge/SKILL.md": {"forge.Heartbeat"},
	}
	for rel, needles := range want {
		body, ok := skills[rel]
		if !ok {
			t.Fatalf("skills/%s is not shipped", rel)
		}
		for _, s := range stale {
			if strings.Contains(body, s) {
				t.Errorf("%s still says %q", rel, s)
			}
		}
		for _, n := range needles {
			if !strings.Contains(body, n) {
				t.Errorf("%s does not name %q", rel, n)
			}
		}
	}
}
