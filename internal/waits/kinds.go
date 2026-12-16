// Copyright (c) 2026 Reliant Labs

package waits

import (
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/observability"
)

// KindOf is a stored condition's kind as wait_for names it ("github.pr",
// "time.at"; a time.after is stored as its time.at), or "unknown".
func KindOf(c *reliantv1.WaitCondition) string {
	switch c.GetKind().(type) {
	case *reliantv1.WaitCondition_GithubPullRequest:
		return KindGitHubPR
	case *reliantv1.WaitCondition_GithubPush:
		return KindGitHubPush
	case *reliantv1.WaitCondition_GithubChecks:
		return KindGitHubChecks
	case *reliantv1.WaitCondition_GithubTagContains:
		return KindGitHubTagContains
	case *reliantv1.WaitCondition_ReleaseContains:
		return KindReleaseContains
	case *reliantv1.WaitCondition_TimeAt:
		return KindTimeAt
	}
	return "unknown"
}

// KindOfField is the kind of the stored condition whose protojson kind
// field is field ("githubPullRequest"), or "unknown".
func KindOfField(field string) string {
	switch field {
	case "githubPullRequest":
		return KindGitHubPR
	case "githubPush":
		return KindGitHubPush
	case "githubChecks":
		return KindGitHubChecks
	case "githubTagContains":
		return KindGitHubTagContains
	case "releaseContains":
		return KindReleaseContains
	case "timeAt":
		return KindTimeAt
	}
	return "unknown"
}

// Kinds are every kind a stored condition can be, the label values the
// waits metrics take.
func Kinds() []string {
	return []string{KindGitHubPR, KindGitHubPush, KindGitHubChecks, KindGitHubTagContains, KindReleaseContains, KindTimeAt}
}

// recordRegistration counts one wait_for call under each kind it names:
// stored, met at once (also a resolution, from registration), the wait an
// earlier attempt stored, or refused. A refused call's kinds are the
// model's, so only a known kind is a label; anything else is "unknown".
func recordRegistration(req Request, res *CreateResult, err error) {
	result := "refused"
	var kinds []string
	switch {
	case err != nil || res == nil:
		for _, c := range req.Conditions {
			kinds = append(kinds, requestKind(c.Kind))
		}
	default:
		for _, c := range res.Conditions {
			kinds = append(kinds, KindOf(c))
		}
		switch {
		case res.Met:
			result = "met"
			observability.WaitsResolved.WithLabelValues(string(core.WaitOutcomeMet), SourceRegistration).Inc()
		case res.Created:
			result = "stored"
		default:
			result = "existing"
		}
	}
	if len(kinds) == 0 {
		kinds = []string{"unknown"}
	}
	for _, k := range kinds {
		observability.WaitsRegistered.WithLabelValues(k, result).Inc()
	}
}

// requestKind bounds a model-written kind to the known ones.
func requestKind(kind string) string {
	switch k := strings.ToLower(strings.TrimSpace(kind)); k {
	case KindTimeAfter:
		return KindTimeAt
	case KindGitHubPR, KindGitHubPush, KindGitHubChecks, KindGitHubTagContains, KindReleaseContains, KindTimeAt:
		return k
	}
	return "unknown"
}

// What decided a wait (the source label of reliant_waits_resolved_total).
const (
	// SourceEvent is a check an event's nudge brought forward.
	SourceEvent = "event"
	// SourcePoll is a scheduled check.
	SourcePoll = "poll"
	// SourceTime is a time condition, or the deadline.
	SourceTime = "time"
	// SourceRegistration is the conditions already holding at wait_for.
	SourceRegistration = "registration"
)
