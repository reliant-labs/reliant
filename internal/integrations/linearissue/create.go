// Copyright (c) 2026 Reliant Labs

// Package linearissue is the Go half of linear/issue.create@1
// (catalog/linear/manifest.yaml): a create that makes at most one issue
// however many times the step's execution runs.
//
// Linear has no idempotency key, but IssueCreateInput.id lets the caller
// choose the issue's UUID. The id is derived from the step's write
// (CallSite.ExecutionKey), so every retry of it asks for the same issue, and
// so does the step when it is started again. That id is read before the create,
// so a retry finds what an earlier attempt made, and read again after a create
// that did not plainly succeed (a
// lost answer, or two attempts overlapping and Linear refusing the second).
// Nothing depends on what Linear answers to an id it already has: it does not
// document that.
//
// The id being known before the request goes out is also what lets the write
// ledger recognise the issue.created event that comes back (writeledger).
//
// Both requests go through httpaction's ExecutorCall.Do: authenticated,
// host-pinned, error-classified (the linear manifest's rules) and scrubbed
// exactly as every other Linear action.
//
// Importing the package registers the executor in httpaction.Executors().
//
// forge:outbound-io
//
// At most four requests to the linear manifest's base_url, as the call's
// connection, through the guarded runner's HTTP client.
package linearissue

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// Executor is the name the manifest writes after "go:".
const Executor = "linear.issue_create"

func init() {
	httpaction.Executors().MustRegister(Executor, run)
}

// idSpace is the namespace of the ids ID derives. Changing it would let a
// step retried across a deploy create a second issue.
var idSpace = uuid.MustParse("6b0f3d52-8f0a-4c55-9a53-0f4d2a9b7e11")

// ID is the id of the issue the execution executionKey creates, in the UUID
// v4 form Linear requires of a chosen id.
func ID(executionKey string) string {
	return uuid.NewHash(sha256.New(), idSpace, []byte(executionKey), 4).String()
}

const (
	createMutation = "mutation($i: IssueCreateInput!) { issueCreate(input: $i) { success issue { id identifier url } } }"
	readQuery      = "query($id: String!) { issue(id: $id) { id identifier url } }"
)

// optionalFields maps the action's optional params to IssueCreateInput's
// fields.
var optionalFields = map[string]string{
	"description": "description",
	"assignee_id": "assigneeId",
	"state_id":    "stateId",
	"label_ids":   "labelIds",
	"priority":    "priority",
	"project_id":  "projectId",
	"parent_id":   "parentId",
	"due_date":    "dueDate",
}

func run(ctx context.Context, call httpaction.ExecutorCall) (*httpaction.Result, error) {
	// A call with no execution to repeat (nothing retries it) still gets an
	// id, so a lost response is still read back.
	key := call.Site.ExecutionKey
	if key == "" {
		key = uuid.NewString()
	}
	id := ID(key)

	input := map[string]any{"id": id, "teamId": call.Params["team_id"], "title": call.Params["title"]}
	for param, field := range optionalFields {
		// A template that renders to nothing means the field is not set.
		switch v := call.Params[param].(type) {
		case nil:
		case string:
			if v != "" {
				input[field] = v
			}
		case []any:
			if len(v) != 0 {
				input[field] = v
			}
		default:
			input[field] = v
		}
	}

	errs, err := errorRules(call.Manifest)
	if err != nil {
		return nil, err
	}
	send := func(query string, variables map[string]any, selected string) (*httpaction.Result, error) {
		sub := &reliantv1.ActionSpec{
			Id: call.Action.GetId(),
			Request: &reliantv1.HttpRequestSpec{
				Method:   http.MethodPost,
				Path:     "/graphql",
				BodyExpr: "params.body",
				Errors:   errs,
			},
			Output: &reliantv1.OutputSpec{Select: selected},
		}
		// The body travels as a param, so nothing in a title or description
		// is ever read as a template.
		return call.Do(ctx, sub, map[string]any{"body": map[string]any{"query": query, "variables": variables}})
	}

	read := func(id string) (*httpaction.Result, error) {
		return send(readQuery, map[string]any{"id": id}, "response.data.issue")
	}

	// In a rolling deploy the attempt before may have run on a worker that keys
	// the id on the execution.
	if prior := call.Site.PriorExecutionKey; prior != "" && call.Site.Attempt > 1 {
		found, err := read(ID(prior))
		if err != nil || isIssue(found, nil) || found.Retryable {
			return found, err
		}
	}

	// An id Linear does not have is a refusal ("Entity not found"), so a
	// refusal goes on to the create. A look that could not be answered (no
	// response, a rate limit, a server error) sends nothing.
	found, readErr := read(id)
	if readErr != nil {
		return nil, readErr
	}
	if isIssue(found, nil) || found.Retryable {
		return found, nil
	}
	res, err := send(createMutation, map[string]any{"i": input}, "response.data.issueCreate.issue")
	if isIssue(res, err) {
		return res, nil
	}
	// A rate limit changed nothing and is waited out: the retry asks for the
	// same id, and finds an issue an earlier attempt made then.
	if isRateLimited(res, err) {
		return res, nil
	}
	found, readErr = read(id)
	if isIssue(found, readErr) {
		return found, nil
	}
	if err != nil {
		return nil, err
	}
	// The create was refused, as a taken id would be, and the read could not
	// say whether the issue exists: the read is the answer, or the refusal
	// would call the step failed for good. A create that may have happened (a
	// server error) keeps its own answer, so the write ledger still counts it.
	if !res.Retryable && readErr == nil && found.Retryable {
		return found, nil
	}
	if !res.IsError {
		return &httpaction.Result{Content: "Linear did not create the issue.", IsError: true, StatusCode: res.StatusCode}, nil
	}
	return res, nil
}

func isRateLimited(res *httpaction.Result, err error) bool {
	return err == nil && res.StatusCode == http.StatusTooManyRequests
}

// isIssue reports whether a request answered with an issue.
func isIssue(res *httpaction.Result, err error) bool {
	if err != nil || res == nil || res.IsError {
		return false
	}
	id, _ := res.Data["id"].(string)
	return id != ""
}

// errorRules are the linear manifest's own error rules, read from its
// declarative issue.get action: one source of how a Linear failure reads.
func errorRules(m *reliantv1.IntegrationManifest) ([]*reliantv1.ErrorRule, error) {
	for _, a := range m.GetActions() {
		if a.GetId() == "issue.get" {
			return a.GetRequest().GetErrors(), nil
		}
	}
	return nil, fmt.Errorf("%s: the manifest has no issue.get action to take Linear's error rules from", m.GetId())
}
