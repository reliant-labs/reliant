// Copyright (c) 2025 Reliant Labs
package writeledger

import (
	"strings"

	"github.com/reliant-labs/reliant/internal/integrations/provenance"
)

// plan is what one call intends, derived from its action and params BEFORE the
// request goes out: where it writes, and what its echo will look like.
type plan struct {
	scope       string
	target      string
	correlation provenance.Correlation
	// objectFrom says where the new object's id comes from in the response:
	// "number" (an issue or pull request is created), "id" (a comment, review
	// or reply), or "" (the write touches an existing object and creates none).
	objectFrom string
	scopeOnly  bool
}

// completion is the target, object id and url the response names. target is ""
// when the response changes nothing about it.
func (p plan) completion(data map[string]any) (target, objectID, url string) {
	url = provenance.IDString(data["html_url"])
	if url == "" {
		url = provenance.IDString(data["url"]) // Linear's
	}
	switch p.objectFrom {
	case "number":
		objectID = provenance.IDString(data["number"])
		if objectID != "" {
			target = provenance.TargetOf(p.scope, objectID)
		}
	case "id":
		objectID = provenance.IDString(data["id"])
	case "sha":
		objectID = provenance.IDString(data["sha"])
	case "commit_sha":
		// content.put's sha is the file's blob, not the pushed commit.
		objectID = provenance.IDString(data["commit_sha"])
		url = provenance.IDString(data["commit_url"])
	}
	return target, objectID, url
}

// planFor plans a call. GitHub and Linear writes carry a correlation: theirs
// are the webhook parsers that produce a matching echo. Any other integration
// still gets a ledger row, with its scope the integration itself.
func planFor(integration, action string, params map[string]any) plan {
	if integration == "linear" {
		if p, ok := planLinear(action, params); ok {
			return p
		}
	}
	if integration != "github" {
		scope := integration + ":"
		return plan{scope: scope, target: scope + action, scopeOnly: true}
	}
	owner := provenance.IDString(params["owner"])
	repo := provenance.IDString(params["repo"])
	if owner == "" || repo == "" {
		return plan{scope: "github:", target: "github:", scopeOnly: true}
	}
	scope := provenance.ScopeOf(owner + "/" + repo)
	p := plan{scope: scope, target: scope}
	onNumber := func(key string) { p.target = provenance.TargetOf(scope, provenance.IDString(params[key])) }

	switch action {
	case "ref.create", "content.put":
		branch := provenance.IDString(params["branch"])
		p.correlation = provenance.Correlation{
			ObjectKind: provenance.KindBranch, Events: []string{"push"}, Branch: branch,
		}
		if branch != "" {
			p.target = provenance.BranchTargetOf(scope, branch)
		}
		if action == "ref.create" {
			p.correlation.HeadSHA = provenance.IDString(params["sha"])
			p.objectFrom = "sha"
		} else {
			p.objectFrom = "commit_sha"
		}
	case "issue.create":
		p.correlation = provenance.Correlation{
			ObjectKind: provenance.KindIssue, Events: []string{"issues.opened"},
			BodySHA256: bodyDigest(params["body"]),
		}
		p.objectFrom = "number"
		addLabelsAndAssignees(&p, params, "issues")
	case "issue.comment":
		onNumber("issue_number")
		p.correlation = provenance.Correlation{
			ObjectKind: provenance.KindComment, Events: []string{"issue_comment.created"},
			BodySHA256: bodyDigest(params["body"]),
		}
		p.objectFrom = "id"
	case "issue.comment.update":
		p.correlation = provenance.Correlation{
			ObjectKind: provenance.KindComment, Events: []string{"issue_comment.edited"},
			BodySHA256: bodyDigest(params["body"]),
		}
	case "issue.labels.add":
		onNumber("issue_number")
		p.correlation = provenance.Correlation{
			ObjectKind: provenance.KindIssue, Label: provenance.IDString(params["label"]),
			Events: []string{"issues.labeled", "pull_request.labeled"},
		}
	case "issue.labels.remove":
		onNumber("issue_number")
		p.correlation = provenance.Correlation{
			ObjectKind: provenance.KindIssue, Label: provenance.IDString(params["label"]),
			Events: []string{"issues.unlabeled", "pull_request.unlabeled"},
		}
	case "issue.update":
		onNumber("issue_number")
		p.correlation = provenance.Correlation{ObjectKind: provenance.KindIssue, State: stateOf(params)}
		p.correlation.Events = issueUpdateEvents(params)
		addLabelsAndAssignees(&p, params, "issues")
	case "pr.create":
		head := provenance.IDString(params["head"])
		// A head of "fork:branch" names the branch after the colon.
		if _, after, ok := strings.Cut(head, ":"); ok {
			head = after
		}
		p.correlation = provenance.Correlation{
			ObjectKind: provenance.KindPullRequest, Events: []string{"pull_request.opened"},
			Branch: head, BodySHA256: bodyDigest(params["body"]),
		}
		p.objectFrom = "number"
	case "pr.update":
		onNumber("pull_number")
		p.correlation = provenance.Correlation{ObjectKind: provenance.KindPullRequest, State: stateOf(params)}
		switch p.correlation.State {
		case "closed":
			p.correlation.Events = []string{"pull_request.closed"}
		case "open":
			p.correlation.Events = []string{"pull_request.reopened"}
		}
	case "pr.merge":
		onNumber("pull_number")
		p.correlation = provenance.Correlation{ObjectKind: provenance.KindPullRequest}
		if provenance.IDString(params["action"]) == "merge" {
			p.correlation.Events = []string{"pull_request.closed"}
		}
	case "pr.review.create":
		onNumber("pull_number")
		p.correlation = provenance.Correlation{
			ObjectKind: provenance.KindReview, Events: []string{"pull_request_review.submitted"},
			BodySHA256: bodyDigest(params["body"]), ReviewState: reviewState(params["event"]),
			HeadSHA: provenance.IDString(params["commit_id"]),
		}
		p.objectFrom = "id"
	case "pr.review_comment.reply":
		onNumber("pull_number")
		p.correlation = provenance.Correlation{
			ObjectKind: provenance.KindReviewComment, Events: []string{"pull_request_review_comment.created"},
			BodySHA256: bodyDigest(params["body"]),
		}
		p.objectFrom = "id"
	case "workflow.dispatch":
		p.correlation = provenance.Correlation{
			ObjectKind: provenance.KindBranch, Events: []string{"workflow_run.completed"},
			Branch: provenance.IDString(params["ref"]),
		}
	}
	return p
}

// planLinear plans a native Linear write. Its scope is the issue UUID
// (provenance.LinearScope): the recorder resolves workspace-local identifiers
// before planning and sending the write, and chooses a new issue's UUID
// (params["id"]).
// ok is false for an action that makes no write an event can echo.
//
//   - issue.create echoes as issue.created, and issue.labeled once per label
//     it was created with. The created issue is recorded as the object, so
//     issue.created matches by id (exact); until the call returns, its scope
//     names that same id (intent).
//   - comment.create echoes as comment.created. Once the call returns, the
//     comment's id is recorded and only that id matches (exact); until then
//     the issue and the body's digest do (intent), so an echo that arrives
//     before the response is still recognised.
//   - issue.update echoes once per thing it set: issue.state_changed for
//     state_id, issue.labeled for each of add_label_ids, issue.assigned for
//     assignee_id. Each echo matches only on the value it reports, so a
//     person's other change to the same issue is never taken for ours. Its
//     object is the issue, which is not recorded: an id match on the issue
//     would take every change to it for ours.
func planLinear(action string, params map[string]any) (plan, bool) {
	ref := params["issue_id"]
	if action == "issue.create" {
		ref = params["id"]
	}
	scope := provenance.LinearScope(provenance.IDString(ref))
	if scope == "" {
		return plan{}, false
	}
	p := plan{scope: scope, target: scope}
	switch action {
	case "issue.create":
		c := provenance.Correlation{ObjectKind: provenance.KindIssue, Events: []string{"issue.created"}}
		if labels := stringList(params["label_ids"]); len(labels) > 0 {
			c.Labels = labels
			c.Events = append(c.Events, "issue.labeled")
		}
		p.correlation = c
		p.objectFrom = "id"
	case "comment.create":
		p.correlation = provenance.Correlation{
			ObjectKind: provenance.KindComment, Events: []string{"comment.created"},
			BodySHA256: bodyDigest(params["body"]),
		}
		p.objectFrom = "id"
	case "issue.update":
		c := provenance.Correlation{ObjectKind: provenance.KindIssue}
		if state := provenance.IDString(params["state_id"]); state != "" {
			c.State = state
			c.Events = append(c.Events, "issue.state_changed")
		}
		if labels := stringList(params["add_label_ids"]); len(labels) > 0 {
			c.Labels = labels
			c.Events = append(c.Events, "issue.labeled")
		}
		if assignee := provenance.IDString(params["assignee_id"]); assignee != "" {
			c.Assignees = []string{assignee}
			c.Events = append(c.Events, "issue.assigned")
		}
		p.correlation = c
	default:
		return plan{}, false
	}
	return p, true
}

func addLabelsAndAssignees(p *plan, params map[string]any, family string) {
	if labels := stringList(params["labels"]); len(labels) > 0 {
		p.correlation.Labels = labels
		p.correlation.Events = append(p.correlation.Events, family+".labeled", family+".unlabeled")
		if family == "issues" {
			p.correlation.Events = append(p.correlation.Events, "pull_request.labeled", "pull_request.unlabeled")
		}
	}
	if assignees := stringList(params["assignees"]); len(assignees) > 0 {
		p.correlation.Assignees = assignees
		p.correlation.Events = append(p.correlation.Events, "issues.assigned")
	}
}

// issueUpdateEvents are the events an issue.update's params can produce. A
// number that names a pull request produces the pull_request.* twin.
func issueUpdateEvents(params map[string]any) []string {
	var events []string
	switch stateOf(params) {
	case "closed":
		events = append(events, "issues.closed", "pull_request.closed")
	case "open":
		events = append(events, "issues.reopened", "pull_request.reopened")
	}
	if params["title"] != nil || params["body"] != nil {
		events = append(events, "issues.edited")
	}
	return events
}

func stateOf(params map[string]any) string {
	return strings.ToLower(strings.TrimSpace(provenance.IDString(params["state"])))
}

// reviewState is a review verdict as the webhook parser records it.
func reviewState(v any) string {
	switch strings.ToUpper(strings.TrimSpace(provenance.IDString(v))) {
	case "APPROVE":
		return "approved"
	case "REQUEST_CHANGES":
		return "changes_requested"
	default:
		return "commented"
	}
}

func bodyDigest(v any) string {
	s, ok := v.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return ""
	}
	return provenance.BodyDigest(s)
}

func stringList(v any) []string {
	items, _ := v.([]any)
	var out []string
	for _, it := range items {
		if s := strings.TrimSpace(provenance.IDString(it)); s != "" {
			out = append(out, s)
		}
	}
	if out == nil {
		if ss, ok := v.([]string); ok {
			for _, s := range ss {
				if s = strings.TrimSpace(s); s != "" {
					out = append(out, s)
				}
			}
		}
	}
	return out
}
