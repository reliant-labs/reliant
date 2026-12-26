package cli

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/benefits"
)

// TestGlanceCommandsParse runs every glance line's command, every reason's
// show command, and every tier's start command, through the real command tree and its flag set: a
// glance or a reason tells an agent what to run to see the payoff, so a renamed verb or flag must fail here, not in front of a
// user.
func TestGlanceCommandsParse(t *testing.T) {
	reg, err := benefits.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, rs := range reg.Reasons {
		if rs.Show == "" {
			continue
		}
		root := newTestRootCmd(t)
		cmd, rest, err := root.Find(strings.Fields(rs.Show))
		if err != nil || cmd == root {
			t.Errorf("reason %s: `forge %s`: no such command (%v)", rs.ID, rs.Show, err)
			continue
		}
		if err := cmd.ParseFlags(rest); err != nil {
			t.Errorf("reason %s: `forge %s`: %v", rs.ID, rs.Show, err)
		}
	}
	// A rung's start command is the first thing an agent tells its user to
	// run on that rung (forge why --cloud, the tier page).
	for _, tr := range reg.Tiers {
		root := newTestRootCmd(t)
		cmd, rest, err := root.Find(strings.Fields(tr.Start))
		if err != nil || cmd == root {
			t.Errorf("tier %s: `forge %s`: no such command (%v)", tr.ID, tr.Start, err)
			continue
		}
		if err := cmd.ParseFlags(rest); err != nil {
			t.Errorf("tier %s: `forge %s`: %v", tr.ID, tr.Start, err)
		}
	}
	for audience, facts := range reg.Glance {
		for _, f := range facts {
			words := strings.Fields(f.Show)
			root := newTestRootCmd(t)
			cmd, rest, err := root.Find(words)
			if err != nil || cmd == root {
				t.Errorf("glance %s: `forge %s`: no such command (%v)", audience, f.Show, err)
				continue
			}
			if err := cmd.ParseFlags(rest); err != nil {
				t.Errorf("glance %s: `forge %s`: %v", audience, f.Show, err)
			}
		}
	}
}

// TestEntrySkillsOpenWithTheGlance pins that the skills an agent loads first
// render the glance near their top, before the procedure, and that the
// comparison they point at ships.
func TestEntrySkillsOpenWithTheGlance(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, name := range []string{"forge", "greenfield", "deploy", "deploy/static-site", "deploy/hosting"} {
		out, err := RenderSkillContentAt("", name, SkillAudienceAll, "forge")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		i := strings.Index(string(out), benefits.GlanceHeading)
		if i < 0 {
			t.Errorf("skill %s does not render the glance (%q)", name, benefits.GlanceHeading)
			continue
		}
		// "Near the top": before the skill's second `## ` heading.
		if before := strings.Count(string(out[:i]), "\n## "); before > 1 {
			t.Errorf("skill %s renders the glance after %d sections; it belongs at the top", name, before)
		}
	}
	out, err := RenderSkillContentAt("", "compare", SkillAudienceAll, "forge")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Where it does not fit", "No hosted operators", "per vCPU-hour", "No CPU, memory or storage is included", "reliantlabs.io/pricing"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("compare skill is missing %q", want)
		}
	}
}
