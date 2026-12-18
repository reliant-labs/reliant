package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func searchPaths(skills []skillMeta, query string) []string {
	var out []string
	for _, r := range searchSkillsIn(skills, query) {
		out = append(out, r.Skill.Path)
	}
	return out
}

// A versioned migration note that mentions a topic in passing must not
// outrank the live skill for it: "flaky tests" landed on
// migrations/v1.12.0/tests-capture. The note still ranks first when the query
// asks about an upgrade, names a version, or names the note.
//
// The fixtures' paths name no shipped skill, so no body adds to their scores.
func TestSkillSearchRanksMigrationNotesAfterLiveSkills(t *testing.T) {
	skills := []skillMeta{
		{Path: "migrations/v9.12.0/tests-capture", Description: "record flaky tests, flaky lanes, tests capture", Relevance: SkillRelevanceMigration, Scope: SkillScopeProject},
		{Path: "zz-testing/flaky", Description: "flaky tests", Scope: SkillScopeProject},
	}
	for _, tc := range []struct {
		query string
		first string
	}{
		{"flaky tests", "zz-testing/flaky"},
		{"upgrade flaky tests", "migrations/v9.12.0/tests-capture"},
		{"flaky tests v9.12.0", "migrations/v9.12.0/tests-capture"},
		{"tests-capture", "migrations/v9.12.0/tests-capture"},
	} {
		got := searchPaths(skills, tc.query)
		if len(got) == 0 || got[0] != tc.first {
			t.Errorf("search %q = %v, want %s first", tc.query, got, tc.first)
		}
	}
	// Demotion reorders; it never changes a score. Both score 5 here, and the
	// note's path sorts first, so only the demotion puts the live skill ahead
	// ("zz-testing/flaky": a live path that sorts after "migrations/").
	for _, r := range searchSkillsIn(skills, "flaky tests") {
		if r.Score != 5 {
			t.Errorf("%s score = %d, want 5", r.Skill.Path, r.Score)
		}
	}
}

// Stop words matched as substrings hit nearly every path ("a" is in most),
// so they are dropped; a query of only stop words still searches.
func TestSkillQueryWordsDropsStopWords(t *testing.T) {
	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"how do I add a cron job", []string{"add", "cron", "job"}},
		{"Who uses my app", []string{"who", "uses", "app"}},
		{"a/b test", []string{"a/b", "test"}},
		{"the", []string{"the"}},
		{"   ", nil},
	} {
		if got := skillQueryWords(tc.query); !slices.Equal(got, tc.want) {
			t.Errorf("skillQueryWords(%q) = %q, want %q", tc.query, got, tc.want)
		}
	}
}

// A keyword is part of a skill's identity: a word in one scores like a word of
// the path, and a query that is one of the phrases scores once more.
func TestSkillSearchScoresKeywords(t *testing.T) {
	skills := []skillMeta{
		{Path: "zz-ci/extending", Description: "add a codecov step to a workflow", Scope: SkillScopeProject},
		{Path: "zz-testing/coverage", Description: "recorded coverage", Keywords: []string{"code coverage", "Codecov"}, Scope: SkillScopeProject},
	}
	results := searchSkillsIn(skills, "codecov")
	if len(results) != 2 || results[0].Skill.Path != "zz-testing/coverage" {
		t.Fatalf("search codecov = %v, want zz-testing/coverage first", searchPaths(skills, "codecov"))
	}
	// keyword word 3 + exact phrase 3; the description-only skill scores 1.
	if results[0].Score != 6 || results[1].Score != 1 {
		t.Errorf("scores = %d, %d, want 6 and 1", results[0].Score, results[1].Score)
	}
	if got := searchPaths(skills, "code coverage"); len(got) == 0 || got[0] != "zz-testing/coverage" {
		t.Errorf("search code coverage = %v, want zz-testing/coverage first", got)
	}
}

// keywords: parses as a YAML list, and still parses when a description with
// an unquoted ": " makes the block invalid YAML (38 shipped skills are), so a
// skill never loses its keywords to the line-splitter fallback.
func TestParseFrontmatterReadsKeywords(t *testing.T) {
	for name, src := range map[string]string{
		"yaml":     "---\nname: x\ndescription: Coverage reports.\nkeywords:\n  - code coverage\n  - \"codecov\"\n---\nbody\n",
		"fallback": "---\nname: x\ndescription: Coverage: reports, then more: words.\nkeywords:\n  - code coverage\n  - \"codecov\"\napplies: any\n---\nbody\n",
	} {
		t.Run(name, func(t *testing.T) {
			got := parseFrontmatter([]byte(src))
			if !slices.Equal(got.Keywords, []string{"code coverage", "codecov"}) {
				t.Errorf("keywords = %q", got.Keywords)
			}
			if name == "fallback" && got.Applies != SkillAppliesAny {
				t.Errorf("applies after the list = %q, want any", got.Applies)
			}
		})
	}
}

// --json carries keywords beside the other frontmatter fields, and omits the
// key for a skill that declares none, so existing readers see no change.
func TestSkillJSONCarriesKeywords(t *testing.T) {
	with, err := json.Marshal(toJSONSkill(skillMeta{Path: "a", Keywords: []string{"codecov"}}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(with), `"keywords":["codecov"]`) {
		t.Errorf("json = %s, want keywords", with)
	}
	without, err := json.Marshal(toJSONSkill(skillMeta{Path: "a"}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(without), "keywords") {
		t.Errorf("json = %s, want no keywords key", without)
	}
}

// keywords: is the search index's input, not reading material: `skill load`
// (and every harness rendering through RenderSkillContentAt) prints the skill
// without it, frontmatter still at byte 0, so it costs no delivery budget.
func TestSkillLoadOmitsKeywords(t *testing.T) {
	body, err := RenderSkillContentAt("", "testing/code-coverage", SkillAudienceAll, "forge")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.HasPrefix(text, "---\nname: testing/code-coverage\ndescription: ") {
		t.Errorf("rendered skill must open with its frontmatter, got:\n%.120s", text)
	}
	if strings.Contains(text, "keywords:") || strings.Contains(text, "  - codecov") {
		t.Errorf("rendered skill carries its keywords:\n%.600s", text)
	}
	if !strings.Contains(text, "\n---\n\n# Code coverage") {
		t.Errorf("rendered skill lost its body:\n%.600s", text)
	}
}
