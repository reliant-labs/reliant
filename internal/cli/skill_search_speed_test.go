package cli

import "testing"

// An agent asked about a site's speed reached for Lighthouse because no forge
// skill answered the words it searched with. Each of these queries must put
// observability/site-speed first, so the agent reads forge's own real-user
// Core Web Vitals before it reaches for an outside tool. Search scores a path
// word 3 and a description or body word 1, which is why the skill's path
// carries "speed" and its description the rest.
func TestSkillSearchRoutesSpeedQuestionsToSiteSpeed(t *testing.T) {
	for _, q := range []string{
		"speed insights",
		"page speed",
		"site speed",
		"core web vitals",
		"web vitals",
		"lighthouse",
		"pagespeed",
		"LCP",
	} {
		results, err := searchSkills(q)
		if err != nil {
			t.Fatal(err)
		}
		if len(results) == 0 {
			t.Errorf("search %q: no skills", q)
			continue
		}
		if top := results[0]; top.Skill.Path != "observability/site-speed" {
			t.Errorf("search %q: first is %s (score %d), want observability/site-speed", q, top.Skill.Path, top.Score)
		}
	}
}
