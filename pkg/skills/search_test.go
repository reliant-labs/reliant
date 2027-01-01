package skills

import (
	"slices"
	"testing"
)

func searchPaths(entries []SearchEntry, query string) []string {
	var out []string
	for _, r := range Search(entries, query) {
		out = append(out, entries[r.Index].Path)
	}
	return out
}

// Path, name and keywords score 3 per query word, description and body 1
// each, and a query that is one of the keyword phrases 3 more.
func TestSearchScores(t *testing.T) {
	entries := []SearchEntry{
		{Path: "ci/extending", Description: "add a codecov step to a workflow"},
		{Path: "testing/coverage", Description: "recorded coverage", Keywords: []string{"code coverage", "Codecov"}},
		{Path: "unrelated", Description: "nothing", Body: "nothing here"},
	}
	got := Search(entries, "codecov")
	want := []SearchResult{{Index: 1, Score: 6}, {Index: 0, Score: 1}}
	if !slices.Equal(got, want) {
		t.Errorf("Search(codecov) = %+v, want %+v", got, want)
	}
	// A body adds 1 per word, and so does a keyword: a rendered body that
	// dropped its frontmatter scores as the raw SKILL.md does.
	raw := Search([]SearchEntry{{Path: "x", Keywords: []string{"codecov"}, Body: "---\nkeywords:\n  - codecov\n---\nbody\n"}}, "codecov")
	rendered := Search([]SearchEntry{{Path: "x", Keywords: []string{"codecov"}, Body: "---\n---\nbody\n"}}, "codecov")
	for name, got := range map[string][]SearchResult{"raw": raw, "rendered": rendered} {
		if len(got) != 1 || got[0].Score != 7 {
			t.Errorf("%s body = %+v, want one hit scoring 7", name, got)
		}
	}
	// An unread body ("") scores nothing, its keywords included.
	if got := Search([]SearchEntry{{Path: "x", Keywords: []string{"codecov"}}}, "codecov"); len(got) != 1 || got[0].Score != 6 {
		t.Errorf("unread body = %+v, want one hit scoring 6", got)
	}
	// The phrase matches case- and space-insensitively, stop words ("is",
	// "my") included, though they are not scored as words. "site" hits
	// uptime's keywords (3+1) and static-site's path and description (3+1);
	// "down" hits uptime's keywords (3+1) and static-site's description (1).
	sites := []SearchEntry{
		{Path: "observability/uptime", Description: "Probe a URL.", Keywords: []string{"pingdom", "is my site down"}, Body: "# Uptime"},
		{Path: "deploy/static-site", Description: "Ship a site that is never down.", Body: "# Static"},
	}
	if got := Search(sites, "Is my  SITE down"); !slices.Equal(got, []SearchResult{{Index: 0, Score: 11}, {Index: 1, Score: 5}}) {
		t.Errorf("Search(Is my SITE down) = %+v, want uptime 11, static-site 5", got)
	}
	if got := Search([]SearchEntry{{Path: "db", Name: "Database", Body: "Migrations"}}, "database migrations"); len(got) != 1 || got[0].Score != 4 {
		t.Errorf("name + body = %+v, want score 4", got)
	}
}

// A versioned migration note that mentions a topic in passing ranks after
// the live skill, unless the query asks about an upgrade, names a version or
// names the note. Demotion reorders; it never changes a score.
func TestSearchRanksMigrationNotesLast(t *testing.T) {
	entries := []SearchEntry{
		{Path: "migrations/v9.12.0/tests-capture", Description: "record flaky tests, flaky lanes, tests capture", Relevance: "migration"},
		{Path: "zz-testing/flaky", Description: "flaky tests"},
	}
	for _, tc := range []struct{ query, first string }{
		{"flaky tests", "zz-testing/flaky"},
		{"upgrade flaky tests", "migrations/v9.12.0/tests-capture"},
		{"flaky tests v9.12.0", "migrations/v9.12.0/tests-capture"},
		{"tests-capture", "migrations/v9.12.0/tests-capture"},
	} {
		if got := searchPaths(entries, tc.query); len(got) == 0 || got[0] != tc.first {
			t.Errorf("Search(%q) = %v, want %s first", tc.query, got, tc.first)
		}
	}
	for _, r := range Search(entries, "flaky tests") {
		if r.Score != 5 || r.Demoted != (r.Index == 0) {
			t.Errorf("%s = %+v, want score 5, demoted only for the note", entries[r.Index].Path, r)
		}
	}
}

// Ties break by path; nothing matching returns nil.
func TestSearchOrdersTiesByPath(t *testing.T) {
	entries := []SearchEntry{{Path: "b/cron"}, {Path: "a/cron"}, {Path: "c"}}
	if got := searchPaths(entries, "cron"); !slices.Equal(got, []string{"a/cron", "b/cron"}) {
		t.Errorf("Search(cron) = %v", got)
	}
	if got := Search(entries, "nothing"); got != nil {
		t.Errorf("Search(nothing) = %+v, want nil", got)
	}
	if got := Search(entries, "   "); got != nil {
		t.Errorf("Search(blank) = %+v, want nil", got)
	}
}

// Stop words matched as substrings hit nearly every path ("a" is in most),
// so they are dropped; a query of only stop words still searches.
func TestSearchQueryWordsDropsStopWords(t *testing.T) {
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
		if got := searchQueryWords(tc.query); !slices.Equal(got, tc.want) {
			t.Errorf("searchQueryWords(%q) = %q, want %q", tc.query, got, tc.want)
		}
	}
}
