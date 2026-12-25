package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// forgeSearchFixture is testdata/forge_search/parity.json: a corpus of real
// forge skills and, for each query, the matches forge's own scorer returned
// over that corpus, in its order with its scores. README.md beside it says
// how it was made.
type forgeSearchFixture struct {
	Corpus []struct {
		Path        string   `json:"path"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Keywords    []string `json:"keywords"`
		Migration   bool     `json:"migration"`
		Body        string   `json:"body"`
	} `json:"corpus"`
	Golden map[string][]struct {
		Path  string `json:"path"`
		Score int    `json:"score"`
	} `json:"golden"`
}

type searchHit struct {
	Path  string
	Score int
}

func searchHits(entries []SearchEntry, query string) []searchHit {
	var out []searchHit
	for _, r := range SearchSkills(entries, query) {
		out = append(out, searchHit{entries[r.Index].Path, r.Score})
	}
	return out
}

// TestSearchSkillsMatchesForge pins this port to forge's scorer: every query
// of the fixture returns exactly the paths, scores and order forge returned
// over the same corpus.
func TestSearchSkillsMatchesForge(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "forge_search", "parity.json"))
	require.NoError(t, err)
	var fx forgeSearchFixture
	require.NoError(t, json.Unmarshal(raw, &fx))
	require.NotEmpty(t, fx.Golden)

	entries := make([]SearchEntry, len(fx.Corpus))
	for i, c := range fx.Corpus {
		entries[i] = SearchEntry{Path: c.Path, Name: c.Name, Description: c.Description, Keywords: c.Keywords, Body: c.Body, Migration: c.Migration}
	}
	for query, want := range fx.Golden {
		wantHits := make([]searchHit, len(want))
		for i, w := range want {
			wantHits[i] = searchHit{w.Path, w.Score}
		}
		assert.Equal(t, wantHits, searchHits(entries, query), "query %q", query)
	}
}

// The phrases sampled from forge#3710's inventory land on the skill its table
// expects, here as in forge.
func TestSearchSkillsForgeInventorySample(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "forge_search", "parity.json"))
	require.NoError(t, err)
	var fx forgeSearchFixture
	require.NoError(t, json.Unmarshal(raw, &fx))
	entries := make([]SearchEntry, len(fx.Corpus))
	for i, c := range fx.Corpus {
		entries[i] = SearchEntry{Path: c.Path, Name: c.Name, Description: c.Description, Keywords: c.Keywords, Body: c.Body, Migration: c.Migration}
	}
	for query, first := range map[string]string{
		"speed insights":    "observability/site-speed",
		"slow page loads":   "observability/site-speed",
		"google ranking":    "deploy/static-site/seo",
		"who uses my app":   "observability/product-analytics",
		"error tracking":    "observability/query/issues",
		"sentry":            "observability/query/issues",
		"tail logs":         "observability/query",
		"pprof":             "observability/profiles",
		"is my site down":   "observability/uptime",
		"cron monitoring":   "observability/heartbeats",
		"flaky tests":       "testing/flakes",
		"codecov":           "testing/code-coverage",
		"sbom":              "vuln",
		"rate limiting":     "api/rate-limit",
		"send email":        "deploy/email",
		"secret management": "secrets",
	} {
		hits := searchHits(entries, query)
		require.NotEmpty(t, hits, "query %q", query)
		assert.Equal(t, first, hits[0].Path, "query %q", query)
	}
}

func TestSearchSkillsKeywords(t *testing.T) {
	entries := []SearchEntry{
		{Path: "observability/uptime", Description: "Probe a URL.", Keywords: []string{"pingdom", "is my site down"}},
		{Path: "deploy/static-site", Description: "Ship a site that is never down."},
	}

	// A keyword word scores like a path word (3) and counts toward the body
	// (1), as in forge, where the raw SKILL.md carries it; the query being
	// a whole keyword phrase adds 3.
	assert.Equal(t, []searchHit{{"observability/uptime", 7}}, searchHits(entries, "pingdom"))

	// The phrase matches case- and space-insensitively, with its stop words
	// ("is", "my") in it, though they are not scored as words. "site" hits
	// uptime's keywords (3+1) and static-site's path and description (3+1);
	// "down" hits uptime's keywords (3+1) and static-site's description (1).
	assert.Equal(t, []searchHit{{"observability/uptime", 11}, {"deploy/static-site", 5}},
		searchHits(entries, "Is my  SITE down"))
}

func TestSearchSkillsStopWords(t *testing.T) {
	assert.Equal(t, []string{"add", "cron", "job"}, searchQueryWords("how do I add a cron job"))
	// A query of only stop words keeps them, so it still searches.
	assert.Equal(t, []string{"how", "do", "i"}, searchQueryWords("How do I"))
	assert.Nil(t, SearchSkills([]SearchEntry{{Path: "x"}}, "   "))
}

// A migration note ranks after every live skill, with its score unchanged,
// unless the query asks about an upgrade, names a version or names the note.
func TestSearchSkillsDemotesMigrationNotes(t *testing.T) {
	entries := []SearchEntry{
		{Path: "migrations/v9.12.0/tests-capture", Description: "record flaky tests, flaky lanes, tests capture", Migration: true},
		{Path: "zz-testing/flaky", Description: "flaky tests"},
	}
	for query, first := range map[string]string{
		"flaky tests":         "zz-testing/flaky",
		"upgrade flaky tests": "migrations/v9.12.0/tests-capture",
		"flaky tests v9.12.0": "migrations/v9.12.0/tests-capture",
		"tests-capture":       "migrations/v9.12.0/tests-capture",
	} {
		hits := searchHits(entries, query)
		require.NotEmpty(t, hits, "query %q", query)
		assert.Equal(t, first, hits[0].Path, "query %q", query)
	}
	for _, r := range SearchSkills(entries, "flaky tests") {
		assert.Equal(t, 5, r.Score, entries[r.Index].Path)
	}
}
