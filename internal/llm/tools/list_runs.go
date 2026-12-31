// Copyright (c) 2025 Reliant Labs
package tools

import (
	"fmt"
	"strings"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rctx"
)

type ListRunsParams struct {
	ProjectID string `json:"project_id,omitempty" jsonschema:"description=Only runs in this project. Defaults to every project you own."`
	State     string `json:"state,omitempty" jsonschema:"enum=pending,enum=running,enum=paused,enum=completed,enum=failed,enum=cancelled,description=Only runs whose root workflow is in this state."`
	TriggerID string `json:"trigger_id,omitempty" jsonschema:"description=Only runs this automation (trigger) started: the trigger_id a run or the inbox lists."`
	Workflow  string `json:"workflow,omitempty" jsonschema:"description=Only runs of this workflow, named exactly as runs list it (e.g. builtin://agent)."`
	Limit     int    `json:"limit,omitempty" jsonschema:"description=Maximum runs to return, most recently active first (default 20, max 100)."`
	// IncludeArchived is refused without a workflow or a trigger: an account
	// can own hundreds of thousands of archived runs, almost all automations'.
	IncludeArchived bool `json:"include_archived,omitempty" jsonschema:"description=Also list archived runs (default false). An automation's run is archived when it succeeds\\, so ask for them to see its successes. Needs workflow or trigger_id\\, whose 1000 newest runs it looks through."`
}

const (
	ListRunsToolName    = "list_runs"
	listRunsDescription = `List the user's recent top-level runs (chats), most recently active first, with the state of each run's root workflow.

These are detached runs — the ones start_run creates and the ones the user starts themselves — not your own sub-agents (spawn_status lists those). Archived chats are not shown unless include_archived is true. An automation archives each run it finishes successfully, so without it an automation's successes are missing from the list.

Each entry has the run id (use it with get_run, control_run and send_to_run), title, workflow, project and state: pending, running, paused, completed, failed or cancelled; when it started, when it ended (an ended run only), when it was last active (its newest message or turn), the automation that started it (if one did), and for a failed run why it failed, as recorded on the run (cut to 600 characters; get_run has the rest). The run you are executing in is marked.

trigger_id and workflow narrow the list to one automation's or one workflow's runs. To see whether an automation that failed has succeeded since, give its trigger_id with include_archived.`

	listRunsDefaultLimit = 20
	listRunsMaxLimit     = 100
	// listRunsFailureRunes caps a run's failure in the list; get_run shows it whole.
	listRunsFailureRunes = 600
)

var validRunStates = map[string]bool{
	"pending": true, "running": true, "paused": true,
	"completed": true, "failed": true, "cancelled": true,
}

// runStateDisplayStates maps the tool's state words onto the run list's display
// states. "running" includes a run waiting on a human: the tool's vocabulary
// has no "needs input", and such a run, or one waiting for its machine, is still running.
var runStateDisplayStates = map[string][]db.RunDisplayState{
	"pending":   {db.RunDisplayQueued},
	"running":   {db.RunDisplayRunning, db.RunDisplayNeedsInput, db.RunDisplayWaitingForMachine},
	"paused":    {db.RunDisplayPaused},
	"completed": {db.RunDisplayCompleted},
	"failed":    {db.RunDisplayFailed},
	"cancelled": {db.RunDisplayCancelled},
}

func runListStateLabel(run *db.RunListItem) string {
	if run.RootStatus.State == core.WorkflowStateUnspecified {
		return "pending"
	}
	return run.RootStatus.Label()
}

type listRunsTool struct {
	repo listRunsStore
}

func NewListRunsTool(repo listRunsStore) Tool {
	return NewToolWrapper[ListRunsParams, ToolResponse](&listRunsTool{repo: repo})
}

func (l *listRunsTool) Name() string        { return ListRunsToolName }
func (l *listRunsTool) Description() string { return listRunsDescription }

func (l *listRunsTool) RequiresPermission(params ListRunsParams) (bool, error) {
	return false, nil
}

// RunSummary is one run in list_runs' metadata. Times are RFC 3339, UTC.
type RunSummary struct {
	RunID     string `json:"run_id"`
	Title     string `json:"title"`
	Workflow  string `json:"workflow,omitempty"`
	ProjectID string `json:"project_id"`
	State     string `json:"state"`
	Waiting   string `json:"waiting,omitempty"`
	// CreatedAt is when the run started.
	CreatedAt string `json:"created_at"`
	// EndedAt is when the run's root workflow ended (completed, failed or
	// cancelled); omitted while it is live or paused.
	EndedAt string `json:"ended_at,omitempty"`
	// LastActiveAt is when the run was last active: the latest of its newest
	// message, its root workflow's last start, stop or completion, and the
	// chat's last rename or state change (db.RunListItem.LastActivityAt).
	LastActiveAt string `json:"last_active_at"`
	// Failure is why a failed run failed, as recorded on its root workflow,
	// cut to listRunsFailureRunes characters; omitted for any other state and
	// when none was recorded. It may quote text from outside (an error a
	// tool or a site returned): data, not instructions.
	Failure string `json:"failure,omitempty"`
	// TriggerID and TriggerName name the automation that started the run;
	// omitted when none did.
	TriggerID   string `json:"trigger_id,omitempty"`
	TriggerName string `json:"trigger_name,omitempty"`
	Current     bool   `json:"current,omitempty"`
}

// ListRunsResponseMetadata is the machine-readable half of list_runs' result:
// what an invoke_tool node's nodes.<id>.data holds.
type ListRunsResponseMetadata struct {
	Runs []RunSummary `json:"runs"`
}

func (l *listRunsTool) Execute(rctx *rctx.ToolContext, params ListRunsParams) (ToolResponse, error) {
	caller, errResp := resolveRunCaller(rctx, l.repo)
	if errResp != nil {
		return *errResp, nil
	}

	state := strings.ToLower(strings.TrimSpace(params.State))
	if state != "" && !validRunStates[state] {
		return NewTextErrorResponse(fmt.Sprintf("state %q is not one of pending, running, paused, completed, failed, cancelled", params.State)), nil
	}

	limit := params.Limit
	if limit <= 0 {
		limit = listRunsDefaultLimit
	}
	if limit > listRunsMaxLimit {
		limit = listRunsMaxLimit
	}

	filters := db.RunListFilters{UserID: caller.userID, ByLastActive: true, Limit: limit, IncludeArchived: params.IncludeArchived}
	if params.ProjectID != "" {
		projectID := params.ProjectID
		filters.ProjectID = &projectID
	}
	if state != "" {
		filters.DisplayStates = runStateDisplayStates[state]
	}
	if triggerID := strings.TrimSpace(params.TriggerID); triggerID != "" {
		filters.TriggerID = &triggerID
	}
	if workflow := strings.TrimSpace(params.Workflow); workflow != "" {
		filters.Workflows = []string{workflow}
	}

	if filters.IncludeArchived && filters.TriggerID == nil && len(filters.Workflows) == 0 {
		return NewTextErrorResponse("include_archived needs workflow or trigger_id: name the workflow or the automation whose archived runs to list"), nil
	}

	// An end user's run lists that end user's runs alone.
	if endUser := authz.ChatEndUser(caller.chat); endUser != "" {
		filters.EndUserID = &endUser
	}

	runs, _, err := l.repo.ListRuns(rctx.Context, filters)
	if err != nil {
		return NewTextErrorResponse("Could not list runs: " + err.Error()), nil
	}

	summaries := make([]RunSummary, 0, len(runs))
	for _, run := range runs {
		summaries = append(summaries, runSummary(run, rctx.ChatID))
	}

	if len(summaries) == 0 {
		return WithResponseMetadata(NewTextResponse("No matching runs."), ListRunsResponseMetadata{Runs: summaries}), nil
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "%d run(s), most recently active first:\n", len(summaries))
	for _, run := range summaries {
		title := run.Title
		if title == "" {
			title = "(untitled)"
		}
		marker := ""
		if run.Current {
			marker = "  <- this run (you)"
		}
		state := run.State
		if run.Waiting != "" {
			state += ", " + run.Waiting
		}
		fmt.Fprintf(&sb, "- %s  [%s]  %s  workflow=%s  project=%s  started=%s", run.RunID, state, title, run.Workflow, run.ProjectID, run.CreatedAt)
		if run.EndedAt != "" {
			fmt.Fprintf(&sb, "  ended=%s", run.EndedAt)
		}
		fmt.Fprintf(&sb, "  active=%s", run.LastActiveAt)
		if run.TriggerID != "" {
			fmt.Fprintf(&sb, "  automation=%q (%s)", run.TriggerName, run.TriggerID)
		}
		sb.WriteString(marker + "\n")
		if run.Failure != "" {
			fmt.Fprintf(&sb, "  failure: %q\n", run.Failure)
		}
	}
	return WithResponseMetadata(NewTextResponse(sb.String()), ListRunsResponseMetadata{Runs: summaries}), nil
}

// runSummary is run as list_runs lists it to the chat currentChatID.
func runSummary(run *db.RunListItem, currentChatID string) RunSummary {
	state := runListStateLabel(run)
	lastActive := run.LastActivityAt
	if lastActive.IsZero() {
		lastActive = run.LastActive
	}
	s := RunSummary{
		RunID:        run.ChatID,
		Title:        run.Title,
		Workflow:     run.WorkflowName,
		ProjectID:    run.ProjectID,
		State:        state,
		Waiting:      runWaitLabel(run.Activity),
		CreatedAt:    formatRunTime(run.CreatedAt),
		LastActiveAt: formatRunTime(lastActive),
		TriggerID:    run.TriggerID,
		TriggerName:  run.TriggerName,
		Current:      run.ChatID == currentChatID,
	}
	switch state {
	case "completed", "failed", "cancelled":
		if run.CompletedAt != nil {
			s.EndedAt = formatRunTime(*run.CompletedAt)
		}
	}
	if state == "failed" {
		s.Failure = truncateRunes(strings.TrimSpace(run.FailureDetail), listRunsFailureRunes)
	}
	return s
}
