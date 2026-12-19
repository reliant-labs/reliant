package cli

import "testing"

// DORA questions must reach observability/dora, which leads with
// `forge obs dora`, before an agent counts releases by hand. Search scores a
// substring of the path 3, so a phrase whose words hide in other skills'
// paths ("rate" in generated-orm, "time" in time-buckets) cannot be pinned
// here; these are the ones the path and description decide.
func TestSkillSearchRoutesDoraQuestionsToDora(t *testing.T) {
	for _, q := range []string{
		"dora",
		"dora metrics",
		"deployment frequency",
		"mttr",
	} {
		results, err := searchSkills(q)
		if err != nil {
			t.Fatal(err)
		}
		if len(results) == 0 {
			t.Errorf("search %q: no skills", q)
			continue
		}
		if top := results[0]; top.Skill.Path != "observability/dora" {
			t.Errorf("search %q: first is %s (score %d), want observability/dora", q, top.Skill.Path, top.Score)
		}
	}
}
