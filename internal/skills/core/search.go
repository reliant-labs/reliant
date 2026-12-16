package core

import (
	"regexp"
	"sort"
	"strings"
)

// =============================================================================
// SKILL SEARCH SCORING
//
// This is a port of forge's `skill search` scorer (forge internal/cli/skill.go
// searchSkillsIn, forge#3710). forge does not export it from a pkg/ package, so
// reliant cannot import it; TestSearchSkillsMatchesForge pins this copy to
// scores and orders forge's own code produced over the same corpus. A change
// to forge's rules lands here in the same shape, and the golden is regenerated
// (testdata/forge_search/README.md).
//
// The skill tool scores forge's skills and reliant's own with it, so an agent
// in reliant and one running `reliant forge skill search` get the same ranking.
// =============================================================================

// SearchEntry is one skill as skill search sees it.
type SearchEntry struct {
	Path        string
	Name        string
	Description string
	// Keywords is the frontmatter `keywords:` list: the phrases a reader
	// types for the skill that its path and description do not say.
	Keywords []string
	Body     string
	// Migration marks a one-time migration note (forge's relevance:
	// migration): it ranks after every live skill unless the query asks
	// about an upgrade or names a segment of its path.
	Migration bool
}

// SearchResult is one matching entry: its index in the slice searched and
// its score.
type SearchResult struct {
	Index int
	Score int
	// Demoted ranks a migration note after every live skill. It never
	// changes Score.
	Demoted bool
}

// SearchSkills scores entries against query and returns the matches, best
// first.
//
// Each query word scores 3 when it appears in the skill's path, name or
// keywords (its identity), 1 more when it appears in the description and 1
// more in the body. A query that IS one of the skill's keyword phrases scores
// 3 more: the author declared that exact question.
//
// forge scores the raw SKILL.md as the body, frontmatter included, so a
// keyword always matches its body too. A rendered body drops the keywords
// (forge's renderer does since forge#3710), so they count toward the body
// here as well: the score is the same whichever form the body arrived in.
//
// Stop words ("a", "my", "how", ...) are dropped before scoring: matched as
// substrings they hit nearly every path and decided rankings by letters
// rather than meaning. A query of only stop words keeps them all.
//
// Migration notes rank after every live skill unless the query asks about an
// upgrade (a version, "upgrade", or a segment of the note's own path). Ties
// break by path.
func SearchSkills(entries []SearchEntry, query string) []SearchResult {
	queryWords := searchQueryWords(query)
	if len(queryWords) == 0 {
		return nil
	}
	phrase := strings.Join(strings.Fields(strings.ToLower(query)), " ")
	upgradeIntent := queryAsksAboutUpgrade(queryWords)

	var results []SearchResult
	for i, e := range entries {
		score := 0
		pathLower := strings.ToLower(e.Path)
		nameLower := strings.ToLower(e.Name)
		descLower := strings.ToLower(e.Description)
		keywordsLower := strings.ToLower(strings.Join(e.Keywords, "\n"))

		for _, word := range queryWords {
			if strings.Contains(pathLower, word) || strings.Contains(nameLower, word) || strings.Contains(keywordsLower, word) {
				score += 3
			}
			if strings.Contains(descLower, word) {
				score++
			}
		}
		for _, k := range e.Keywords {
			if strings.Join(strings.Fields(strings.ToLower(k)), " ") == phrase {
				score += 3
				break
			}
		}

		bodyLower := strings.ToLower(e.Body)
		for _, word := range queryWords {
			if strings.Contains(bodyLower, word) || strings.Contains(keywordsLower, word) {
				score++
			}
		}

		if score > 0 {
			demoted := e.Migration && !upgradeIntent && !queryNamesPathSegment(queryWords, pathLower)
			results = append(results, SearchResult{Index: i, Score: score, Demoted: demoted})
		}
	}

	sort.SliceStable(results, func(i, j int) bool {
		a, b := results[i], results[j]
		if a.Demoted != b.Demoted {
			return !a.Demoted
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return entries[a.Index].Path < entries[b.Index].Path
	})
	return results
}

// searchStopWords are dropped from a search query: words that carry no topic
// and, matched as substrings, hit nearly every skill. forge's list, verbatim.
var searchStopWords = map[string]bool{
	"a": true, "an": true, "and": true, "are": true, "as": true, "at": true, "be": true,
	"by": true, "can": true, "did": true, "do": true, "does": true, "for": true, "from": true,
	"how": true, "i": true, "if": true, "in": true, "is": true, "it": true, "me": true,
	"my": true, "of": true, "on": true, "or": true, "our": true, "should": true, "the": true,
	"this": true, "to": true, "use": true, "we": true, "what": true, "when": true, "where": true,
	"which": true, "why": true, "with": true, "you": true, "your": true,
}

// searchQueryWords is the lower-cased query split into words, stop words
// dropped unless nothing else is left.
func searchQueryWords(query string) []string {
	all := strings.Fields(strings.ToLower(query))
	var words []string
	for _, w := range all {
		if !searchStopWords[w] {
			words = append(words, w)
		}
	}
	if len(words) == 0 {
		return all
	}
	return words
}

// queryAsksAboutUpgrade reports whether a query is about crossing a forge
// version: it names a version ("v1.12.0", "1.12") or says upgrade.
func queryAsksAboutUpgrade(words []string) bool {
	for _, w := range words {
		if strings.HasPrefix(w, "upgrad") || strings.HasPrefix(w, "migrations/") || versionWord.MatchString(w) {
			return true
		}
	}
	return false
}

var versionWord = regexp.MustCompile(`^v?\d+\.\d+(\.\d+)?$`)

// queryNamesPathSegment reports whether a query word is a whole segment of
// the skill's path: "tests-capture" asks for migrations/v1.12.0/tests-capture
// by name.
func queryNamesPathSegment(words []string, pathLower string) bool {
	for _, seg := range strings.Split(pathLower, "/") {
		for _, w := range words {
			if w == seg {
				return true
			}
		}
	}
	return false
}
