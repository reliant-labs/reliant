package skills

import (
	"regexp"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/skillcatalog"
)

// SearchEntry is one skill as [Search] scores it. It is its own type, not
// [Skill]: Skill stays comparable (a host may use it as a map key or compare
// it with ==), which a Keywords slice would break, and Search needs the body,
// which listing never reads.
type SearchEntry struct {
	// Path is the skill identifier (e.g. "db", "frontend/state").
	Path string
	// Name is the human-readable name from the SKILL.md frontmatter.
	Name string
	// Description is the one-line summary from the SKILL.md frontmatter.
	Description string
	// Keywords is the frontmatter `keywords:` list: the phrases a reader
	// types for the skill that its path and description do not say.
	Keywords []string
	// Body is the skill's text: the raw SKILL.md or a rendered body, with or
	// without frontmatter. Keywords count as body text whichever form it
	// is, so a body that dropped them scores as the raw SKILL.md does. ""
	// means the body could not be read, and scores nothing: not even the
	// keywords count as body text then.
	Body string
	// Relevance is [Skill.Relevance]: "" for a live skill, "migration" for
	// a one-time upgrade note, which ranks after every live skill unless
	// the query asks about an upgrade.
	Relevance string
}

// SearchResult is one entry that matched a [Search] query.
type SearchResult struct {
	// Index is the entry's position in the slice passed to Search.
	Index int
	// Score is the entry's relevance; higher is better.
	Score int
	// Demoted is true for a migration note ranked after every live skill.
	// It never changes Score.
	Demoted bool
}

// Search scores entries against query the way `forge skill search` does
// and returns the entries that match, best first. `forge skill search` calls
// it, so a host (reliant's skill tool) ranks skills exactly as forge does
// instead of porting its scorer.
//
// Each query word scores 3 when it appears in the skill's path, name or
// keywords (its identity), 1 more when it appears in the description and 1
// more in the body. A query that IS one of the skill's keyword phrases scores
// 3 more: the author declared that exact question.
//
// Stop words ("a", "my", "how", ...) are dropped before scoring: matched as
// substrings they hit nearly every path ("a" is in most of them) and decided
// rankings by letters rather than meaning. A query of only stop words keeps
// them all.
//
// One-time migration notes (Relevance "migration") rank after every live
// skill unless the query asks about an upgrade (a version, "upgrade", or a
// segment of the note's own path such as "tests-capture"): a versioned note
// that matches "flaky tests" in passing is history, and the live skill is
// what the reader can use today. Scores are unchanged; only the order is.
// Ties break by Path, then by position in entries.
func Search(entries []SearchEntry, query string) []SearchResult {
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

		if e.Body != "" {
			bodyLower := strings.ToLower(e.Body)
			for _, word := range queryWords {
				if strings.Contains(bodyLower, word) || strings.Contains(keywordsLower, word) {
					score++
				}
			}
		}

		if score > 0 {
			demoted := e.Relevance == string(skillcatalog.SkillRelevanceMigration) && !upgradeIntent && !queryNamesPathSegment(queryWords, pathLower)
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

// searchStopWords are dropped from a search query: words that carry no
// topic and, matched as substrings, hit nearly every skill.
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
