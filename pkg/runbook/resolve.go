package runbook

import (
	"slices"
	"sort"
	"strings"
)

// Query is what a consumer knows when it wants pages: an alert that fired, a
// service, an issue, and the env it happened in. Every consumer (the console's
// alert and issue pages, forge obs, the on-call agent) asks this one query.
type Query struct {
	// Alert is an alert rule ID or name ("error-rate", "ServiceErrorRateHigh").
	Alert string `json:"alert,omitempty"`
	// Service is a service.name or a frontend's name.
	Service string `json:"service,omitempty"`
	// Issue is an issue ID or fingerprint, or a prefix of one of at least
	// MinIssuePrefix characters.
	Issue string `json:"issue,omitempty"`
	// Env narrows the result to pages that apply in it. Alone it selects
	// nothing.
	Env string `json:"env,omitempty"`
}

// Empty reports whether q selects nothing (no alert, service or issue).
func (q Query) Empty() bool {
	return strings.TrimSpace(q.Alert) == "" && strings.TrimSpace(q.Service) == "" && strings.TrimSpace(q.Issue) == ""
}

// Match is one page Resolve returned, and which of the query's keys it
// matched on.
type Match struct {
	Page Page `json:"page"`
	// On are the binding keys that matched: "alert", "service", "issue", in
	// that order.
	On []string `json:"on"`
}

// Resolve returns the pages that bind to q. A page matches when its binds
// match any of q's alert, service or issue, and, when both the page binds
// envs and q names an env, the env is one of them. Alert and service values
// match exactly; an issue matches exactly (ignoring case) or by a prefix of
// at least MinIssuePrefix characters either way.
//
// The most specific pages come first: those matching more of q's keys, then
// repo pages (reviewed by their PR) before hosted ones, a team's own page
// before a generated one, then by kind and name.
func Resolve(pages []Page, q Query) []Match {
	q.Alert, q.Service, q.Issue, q.Env = strings.TrimSpace(q.Alert), strings.TrimSpace(q.Service), strings.TrimSpace(q.Issue), strings.TrimSpace(q.Env)
	if q.Empty() {
		return nil
	}
	var out []Match
	for _, p := range pages {
		if q.Env != "" && len(p.Binds.Envs) > 0 && !slices.Contains(p.Binds.Envs, q.Env) {
			continue
		}
		var on []string
		if q.Alert != "" && slices.Contains(p.Binds.Alerts, q.Alert) {
			on = append(on, "alert")
		}
		if q.Service != "" && slices.Contains(p.Binds.Services, q.Service) {
			on = append(on, "service")
		}
		if q.Issue != "" && slices.ContainsFunc(p.Binds.Issues, func(b string) bool { return issueMatches(b, q.Issue) }) {
			on = append(on, "issue")
		}
		if len(on) > 0 {
			out = append(out, Match{Page: p, On: on})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if len(a.On) != len(b.On) {
			return len(a.On) > len(b.On)
		}
		if ra, rb := storeRank(a.Page.Store), storeRank(b.Page.Store); ra != rb {
			return ra < rb
		}
		if a.Page.Generated != b.Page.Generated {
			return !a.Page.Generated
		}
		if ra, rb := a.Page.Kind.rank(), b.Page.Kind.rank(); ra != rb {
			return ra < rb
		}
		return a.Page.Name < b.Page.Name
	})
	return out
}

// storeRank orders repo pages first. A hosted page's trust state will order
// reviewed hosted revisions among them once hosted pages exist.
func storeRank(s Store) int {
	if s == StoreHosted {
		return 1
	}
	return 0
}

// issueMatches reports whether a bound issue ID or fingerprint and a queried
// one name the same issue.
func issueMatches(bound, query string) bool {
	bound, query = strings.ToLower(bound), strings.ToLower(query)
	if bound == query {
		return true
	}
	if len(bound) >= MinIssuePrefix && strings.HasPrefix(query, bound) {
		return true
	}
	return len(query) >= MinIssuePrefix && strings.HasPrefix(bound, query)
}
