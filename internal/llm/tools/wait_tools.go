// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/actingidentity"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/waits"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

// wait_for, list_waits and cancel_wait park a chat on a condition outside it
// (a pull request merged, checks finished, a tag containing a commit, a time)
// and resume the same chat with the result (design: wait_for). They are the
// alternative to polling: a sleep loop, a watcher shell, a status tool called
// again and again, or a sub-agent kept alive to watch. The tools only
// register, list and cancel waits through waits.Service; checking them and
// delivering the <wait_result> message happen in the worker's scanner.
//
// All three are feature-gated (featuregate.Wait, feature_gated.go): to a
// caller not entitled they do not exist. list_waits and cancel_wait are
// handed to every agent wait_for is offered to (capabilities.go, structural
// tools).

const (
	ToolWaitFor    = names.ToolWaitFor
	ToolListWaits  = names.ToolListWaits
	ToolCancelWait = names.ToolCancelWait
)

// WaitService registers, lists and cancels a chat's waits; waits.Service
// satisfies it. Optional on the factory: nil makes the wait tools report
// that waiting is unavailable here.
type WaitService interface {
	Create(ctx context.Context, in waits.CreateInput) (*waits.CreateResult, error)
	Cancel(ctx context.Context, in waits.CancelInput) (*core.Wait, error)
	List(ctx context.Context, f core.WaitListFilter) ([]*core.Wait, error)
}

// waitsUnavailable is every wait tool's answer where no WaitService is wired
// (the daemon runtime, a worker without the waits domain).
const waitsUnavailable = "Waiting is not available in this runtime."

const waitForDescription = `Park this chat until something outside it happens, then resume this same chat with the result: a pull request merges or gets a label or review, its checks finish, a push or tag lands, a released tag contains a commit, or a time passes.

Use wait_for INSTEAD of polling. Never sleep in a shell loop, never leave gh pr checks --watch (or any watcher) running under shell_wait, never call a status tool again and again to see whether something changed, and never keep a sub-agent alive just to watch. Those burn turns and machine time; wait_for costs nothing while it waits.

How it works:
- Call wait_for, then END YOUR TURN. Nothing runs while the chat waits, and its machine may suspend.
- When the conditions hold (mode "any", the default: any one; "all": every one) or the timeout passes, this chat resumes with a <wait_result> message: met or timed_out, what was observed (merge commit, tag, check conclusion) and your resume_note. Write resume_note as an instruction to yourself: what to do next, and why.
- If the conditions already hold, the result says state "met" at once: carry on, no wait.
- Conditions are read-only checks made with the chat owner's GitHub account. Waiting changes nothing anywhere.

Conditions (kind, then its fields):
- github.pr: repo ("owner/name"), number, until: merged | closed (a merge counts) | labeled (with label) | review (with review_state: approved | changes_requested | any)
- github.checks: repo, sha or pr, conclusion: success | failure | completed (the default: every check suite finished)
- github.push: repo, ref: a glob on the full ref ("refs/heads/main", "refs/tags/v1.*"): a matching ref appears or moves
- github.tag_contains: repo, commit or pr (a pull request means its merge commit), tag: a glob on the tag name (default "*"): some matching tag contains the commit
- time.at: at (RFC 3339); time.after: duration ("90m", "6h", "2d")
A condition on an app's deployed release (release.contains) is coming later. Until then, where releases are tagged when they ship, github.tag_contains on the release tags answers "is my change released".

timeout is required ("6h", "3d"; 14 days at most by default). A chat has at most 5 open waits: list_waits shows them, and cancel_wait cancels one you no longer need. Only the chat's main agent can wait; a sub-agent reports back to its parent instead.

Examples:
- A pull request merged: {"conditions": [{"kind": "github.pr", "repo": "acme/api", "number": 1234, "until": "merged"}], "timeout": "3d", "resume_note": "Rebase #1240 onto main and re-run the migration test."}
- A commit in a production release (prod releases are tagged v*): {"conditions": [{"kind": "github.tag_contains", "repo": "acme/api", "pr": 1234, "tag": "v*"}], "timeout": "2d", "resume_note": "Check the fix in prod, then close issue #88."}`

const listWaitsDescription = `List this chat's waits (wait_for): the open ones by default, or every one with state "all". For each: its wait_id, title, state (open, resolved, delivered or cancelled), outcome once decided (met, timed_out, cancelled or failed), its conditions, deadline and resume_note.

Call it before wait_for when you may be waiting on the same thing already, and before you finish, to cancel a wait you no longer need (cancel_wait).`

const cancelWaitDescription = `Cancel an open wait of this chat (wait_for), for instance because you no longer need its result or want to wait on something else. Nothing is delivered for a cancelled wait: no <wait_result> arrives for it. Find wait ids with list_waits.`

// WaitForCondition is one condition of a wait_for call. kind decides which
// fields apply; waits.Request validates them.
type WaitForCondition struct {
	Kind        string `json:"kind" jsonschema:"required,enum=github.pr,enum=github.checks,enum=github.push,enum=github.tag_contains,enum=time.at,enum=time.after,description=What to wait for. Each kind takes its own fields: see the tool description."`
	Repo        string `json:"repo,omitempty" jsonschema:"description=github.*: the repository as owner/name."`
	Number      int    `json:"number,omitempty" jsonschema:"description=github.pr: the pull request number."`
	Until       string `json:"until,omitempty" jsonschema:"enum=merged,enum=closed,enum=labeled,enum=review,description=github.pr: what the pull request must reach. closed includes merged."`
	Label       string `json:"label,omitempty" jsonschema:"description=github.pr with until labeled: the label it must carry."`
	ReviewState string `json:"review_state,omitempty" jsonschema:"enum=approved,enum=changes_requested,enum=any,description=github.pr with until review: the review to wait for (any: any review submitted from now on)."`
	Ref         string `json:"ref,omitempty" jsonschema:"description=github.push: a glob on the full ref (refs/heads/main or refs/tags/v1.*)."`
	SHA         string `json:"sha,omitempty" jsonschema:"description=github.checks: the commit whose checks to wait for (or pr)."`
	PR          int    `json:"pr,omitempty" jsonschema:"description=github.checks: a pull request whose head's checks to wait for. github.tag_contains: a pull request whose merge commit a tag must contain."`
	Conclusion  string `json:"conclusion,omitempty" jsonschema:"enum=success,enum=failure,enum=completed,description=github.checks: success (all passed)\\, failure (any failed) or completed (all finished; the default)."`
	Commit      string `json:"commit,omitempty" jsonschema:"description=github.tag_contains: the commit a tag must contain (or pr)."`
	Tag         string `json:"tag,omitempty" jsonschema:"description=github.tag_contains: a glob on the tag name (v* by your release convention; default *)."`
	At          string `json:"at,omitempty" jsonschema:"description=time.at: when\\, in RFC 3339 (2026-12-18T09:00:00Z)."`
	Duration    string `json:"duration,omitempty" jsonschema:"description=time.after: how long from now (90m\\, 6h\\, 2d)."`
}

// WaitForParams is wait_for's input.
type WaitForParams struct {
	Conditions []WaitForCondition `json:"conditions" jsonschema:"required,description=1 to 10 conditions\\, combined by mode."`
	Mode       string             `json:"mode,omitempty" jsonschema:"enum=any,enum=all,description=any (the default): resume when any one condition holds. all: when every one holds."`
	Timeout    string             `json:"timeout" jsonschema:"required,description=How long to wait at most before resuming with timed_out: a duration such as 90m\\, 6h or 3d (at least 1m; 14d at most by default)."`
	ResumeNote string             `json:"resume_note,omitempty" jsonschema:"description=Your instruction to yourself for when this chat resumes: what to do next and why (4 KiB at most). Shown back in the <wait_result> message."`
	Title      string             `json:"title,omitempty" jsonschema:"description=A short label for the wait shown to the user (120 characters at most); generated from the conditions when omitted."`
}

// WaitConditionStatus is one condition of a wait as a wait tool reports it.
type WaitConditionStatus struct {
	Index int `json:"index"`
	// Summary is the condition in words ("PR acme/api#12 merged").
	Summary string `json:"summary"`
	// Met is whether the condition held when last checked.
	Met bool `json:"met"`
	// Evidence is what was observed (a merge commit, a tag, a conclusion).
	Evidence map[string]string `json:"evidence,omitempty"`
	// Condition is the condition as normalized and stored (protojson).
	Condition json.RawMessage `json:"condition,omitempty"`
}

// WaitForOutput is wait_for's result.
type WaitForOutput struct {
	// WaitID is the stored wait; empty when the conditions already held.
	WaitID string `json:"wait_id,omitempty"`
	// State is "open" while waiting, "met" when the conditions already
	// held (nothing was stored), or a retried call's stored wait's state.
	State      string                `json:"state"`
	Mode       string                `json:"mode"`
	Title      string                `json:"title,omitempty"`
	Deadline   string                `json:"deadline,omitempty"`
	Conditions []WaitConditionStatus `json:"conditions"`
	// Met lists the conditions that hold, when State is "met".
	Met     []WaitConditionStatus `json:"met,omitempty"`
	Message string                `json:"message"`
}

// ListWaitsParams is list_waits' input.
type ListWaitsParams struct {
	State string `json:"state,omitempty" jsonschema:"enum=open,enum=all,description=open (the default): only waits still waiting. all: every wait of this chat\\, newest first."`
}

// WaitSummary is one wait in list_waits' result.
type WaitSummary struct {
	WaitID     string                `json:"wait_id"`
	Title      string                `json:"title"`
	State      string                `json:"state"`
	Outcome    string                `json:"outcome,omitempty"`
	Mode       string                `json:"mode"`
	Conditions []WaitConditionStatus `json:"conditions"`
	Deadline   string                `json:"deadline"`
	CreatedAt  string                `json:"created_at"`
	ResumeNote string                `json:"resume_note,omitempty"`
}

// ListWaitsOutput is list_waits' result.
type ListWaitsOutput struct {
	Waits []WaitSummary `json:"waits"`
}

// CancelWaitParams is cancel_wait's input.
type CancelWaitParams struct {
	WaitID string `json:"wait_id" jsonschema:"required,description=The wait to cancel: a wait_id from wait_for or list_waits."`
	Reason string `json:"reason,omitempty" jsonschema:"description=Why it is no longer needed; kept on the wait and shown to the user."`
}

// CancelWaitOutput is cancel_wait's result.
type CancelWaitOutput struct {
	WaitID  string `json:"wait_id"`
	State   string `json:"state"`
	Message string `json:"message"`
}

// WaitFor registers a wait for the calling chat.
func (f *ToolsFactory) WaitFor() Tool {
	return NewToolWrapper[WaitForParams, ToolResponse](&waitForTool{waits: f.waits()})
}

// ListWaits lists the calling chat's waits.
func (f *ToolsFactory) ListWaits() Tool {
	return NewToolWrapper[ListWaitsParams, ToolResponse](&listWaitsTool{waits: f.waits()})
}

// CancelWait cancels an open wait of the calling chat.
func (f *ToolsFactory) CancelWait() Tool {
	return NewToolWrapper[CancelWaitParams, ToolResponse](&cancelWaitTool{waits: f.waits()})
}

func (f *ToolsFactory) waits() WaitService {
	if f.opts == nil || f.opts.Waits == nil {
		return nil
	}
	return f.opts.Waits
}

type waitForTool struct{ waits WaitService }

func (t *waitForTool) Name() string        { return ToolWaitFor }
func (t *waitForTool) Description() string { return waitForDescription }

// RequiresPermission is false: a wait only reads, as the chat's owner.
func (t *waitForTool) RequiresPermission(WaitForParams) (bool, error) { return false, nil }

func (t *waitForTool) Execute(rc *rctx.ToolContext, params WaitForParams) (ToolResponse, error) {
	if t.waits == nil {
		return NewTextErrorResponse(waitsUnavailable), nil
	}
	if rc.ChatID == "" || rc.Thread == "" {
		return NewTextErrorResponse("Thread context required"), nil
	}
	toolCallID := currentToolCallID(rc)
	if toolCallID == "" {
		// The tool call is the wait's idempotency key: without it a retried
		// call would park the chat twice.
		return NewTextErrorResponse("wait_for needs its tool call id, and this call has none; it cannot wait here."), nil
	}
	who := actingidentity.From(rc.Context)
	res, err := t.waits.Create(rc.Context, waits.CreateInput{
		ChatID:         rc.ChatID,
		ThreadID:       rc.Thread,
		ToolCallID:     toolCallID,
		Request:        waitRequest(params),
		ActingIdentity: who.Kind,
		Automation:     who.Automation,
		Unattended:     automationpolicy.From(rc.Context).Unattended,
	})
	if err != nil {
		return waitErrorResponse("Could not wait", err), nil
	}
	return waitJSONResponse(waitForOutput(res)), nil
}

func waitRequest(p WaitForParams) waits.Request {
	req := waits.Request{Mode: p.Mode, Timeout: p.Timeout, ResumeNote: p.ResumeNote, Title: p.Title}
	for _, c := range p.Conditions {
		req.Conditions = append(req.Conditions, waits.Condition{
			Kind: c.Kind, Repo: c.Repo, Number: c.Number, Until: c.Until, Label: c.Label,
			ReviewState: c.ReviewState, Ref: c.Ref, SHA: c.SHA, PR: c.PR, Conclusion: c.Conclusion,
			Commit: c.Commit, Tag: c.Tag, At: c.At, Duration: c.Duration,
		})
	}
	return req
}

func waitForOutput(res *waits.CreateResult) WaitForOutput {
	out := WaitForOutput{
		Mode:       string(res.Mode),
		Conditions: conditionStatuses(res.Conditions, res.States),
	}
	if !res.Deadline.IsZero() {
		out.Deadline = formatWaitTime(res.Deadline)
	}
	if res.Met {
		out.State = "met"
		for _, c := range out.Conditions {
			if c.Met {
				out.Met = append(out.Met, c)
			}
		}
		out.Message = "Already satisfied: nothing to wait for. Continue."
		return out
	}
	w := res.Wait
	out.WaitID, out.State, out.Title = w.ID, string(w.State), w.Title
	switch w.State {
	case core.WaitOpen:
		out.Message = "Waiting. End your turn now: this chat resumes with a <wait_result> message when the " +
			"condition holds or at the deadline. Do not poll."
		if !res.Created {
			out.Message = "This call already registered this wait. " + out.Message
		}
	case core.WaitCancelled:
		out.Message = "This call's wait was registered earlier and has been cancelled since."
	default:
		out.Message = fmt.Sprintf("This call's wait was registered earlier and is already decided (%s); "+
			"its <wait_result> message is or will be in this chat.", w.Outcome)
	}
	return out
}

type listWaitsTool struct{ waits WaitService }

func (t *listWaitsTool) Name() string        { return ToolListWaits }
func (t *listWaitsTool) Description() string { return listWaitsDescription }
func (t *listWaitsTool) RequiresPermission(ListWaitsParams) (bool, error) {
	return false, nil
}

func (t *listWaitsTool) Execute(rc *rctx.ToolContext, params ListWaitsParams) (ToolResponse, error) {
	if t.waits == nil {
		return NewTextErrorResponse(waitsUnavailable), nil
	}
	if rc.ChatID == "" {
		return NewTextErrorResponse("Chat context required"), nil
	}
	filter := core.WaitListFilter{ChatID: rc.ChatID}
	switch strings.ToLower(strings.TrimSpace(params.State)) {
	case "", "open":
		filter.States = []core.WaitState{core.WaitOpen}
	case "all":
	default:
		return NewTextErrorResponse(fmt.Sprintf("state must be \"open\" or \"all\", not %q", params.State)), nil
	}
	rows, err := t.waits.List(rc.Context, filter)
	if err != nil {
		return waitErrorResponse("Could not list waits", err), nil
	}
	out := ListWaitsOutput{Waits: make([]WaitSummary, 0, len(rows))}
	for _, w := range rows {
		out.Waits = append(out.Waits, waitSummary(w))
	}
	return waitJSONResponse(out), nil
}

func waitSummary(w *core.Wait) WaitSummary {
	s := WaitSummary{
		WaitID:     w.ID,
		Title:      w.Title,
		State:      string(w.State),
		Outcome:    string(w.Outcome),
		Mode:       string(w.Mode),
		Conditions: []WaitConditionStatus{},
		Deadline:   formatWaitTime(w.Deadline),
		CreatedAt:  formatWaitTime(w.CreatedAt),
		ResumeNote: w.ResumeNote,
	}
	leaves, err := conditions.UnmarshalConditions(w.Conditions)
	if err != nil {
		logging.Warn("list_waits: could not read a wait's conditions", "waitID", w.ID, "error", err)
		return s
	}
	states, err := conditions.UnmarshalStates(w.LeafState, len(leaves))
	if err != nil {
		states = nil
	}
	s.Conditions = conditionStatuses(leaves, states)
	return s
}

type cancelWaitTool struct{ waits WaitService }

func (t *cancelWaitTool) Name() string        { return ToolCancelWait }
func (t *cancelWaitTool) Description() string { return cancelWaitDescription }
func (t *cancelWaitTool) RequiresPermission(CancelWaitParams) (bool, error) {
	return false, nil
}

func (t *cancelWaitTool) Execute(rc *rctx.ToolContext, params CancelWaitParams) (ToolResponse, error) {
	if t.waits == nil {
		return NewTextErrorResponse(waitsUnavailable), nil
	}
	if rc.ChatID == "" {
		return NewTextErrorResponse("Chat context required"), nil
	}
	id := strings.TrimSpace(params.WaitID)
	if id == "" {
		return NewTextErrorResponse("wait_id is required; list_waits shows this chat's waits"), nil
	}
	// ChatID scopes the cancel to this chat: another chat's wait reads as
	// no such wait.
	w, err := t.waits.Cancel(rc.Context, waits.CancelInput{WaitID: id, ChatID: rc.ChatID, By: "agent", Reason: params.Reason})
	if err != nil {
		if svcerr.IsNotFound(err) {
			return NewTextErrorResponse(fmt.Sprintf("This chat has no wait %s; list_waits shows its waits.", id)), nil
		}
		return waitErrorResponse("Could not cancel the wait", err), nil
	}
	return waitJSONResponse(CancelWaitOutput{
		WaitID:  w.ID,
		State:   string(w.State),
		Message: "Cancelled. No <wait_result> will arrive for it.",
	}), nil
}

// conditionStatuses pairs each condition with its last state (states may be
// shorter, or nil, before a first evaluation).
func conditionStatuses(leaves []*reliantv1.WaitCondition, states []conditions.LeafState) []WaitConditionStatus {
	out := make([]WaitConditionStatus, 0, len(leaves))
	for i, leaf := range leaves {
		s := WaitConditionStatus{Index: i, Summary: waits.Describe(leaf)}
		if raw, err := conditions.MarshalConditions([]*reliantv1.WaitCondition{leaf}); err == nil {
			var one []json.RawMessage
			if json.Unmarshal(raw, &one) == nil && len(one) == 1 {
				s.Condition = one[0]
			}
		}
		if i < len(states) {
			s.Met, s.Evidence = states[i].Met, states[i].Evidence
		}
		out = append(out, s)
	}
	return out
}

func formatWaitTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// waitJSONResponse is a wait tool's result: the output as JSON, for the
// model to read and as the response's metadata.
func waitJSONResponse(out any) ToolResponse {
	body, err := json.Marshal(out)
	if err != nil {
		return NewTextErrorResponse("Could not encode the result: " + err.Error())
	}
	return WithResponseMetadata(NewTextResponse(string(body)), out)
}

// waitErrorResponse words a waits.Service refusal for the model. The
// service writes its refusals for the agent (a condition it must fix, a cap,
// a sub-agent); an internal failure is logged and said without its detail.
func waitErrorResponse(what string, err error) ToolResponse {
	switch svcerr.Code(err) {
	case connect.CodeInternal, connect.CodeUnknown, connect.CodeDataLoss:
		logging.Error("wait tool failed", "error", err)
		return NewTextErrorResponse(what + ": an internal error. Try again shortly.")
	}
	return NewTextErrorResponse(what + ": " + svcerr.ToConnect(err).Message())
}
