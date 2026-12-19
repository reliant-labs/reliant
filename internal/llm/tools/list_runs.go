// Copyright (c) 2025 Reliant Labs
package tools

import (
	"fmt"
	"strings"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rctx"
)

type ListRunsParams struct {
	ProjectID string `json:"project_id,omitempty" jsonschema:"description=Only runs in this project. Defaults to every project you own."`
	State     string `json:"state,omitempty" jsonschema:"enum=pending,enum=running,enum=paused,enum=completed,enum=failed,enum=cancelled,description=Only runs whose root workflow is in this state."`
	Limit     int    `json:"limit,omitempty" jsonschema:"description=Maximum runs to return, most recently active first (default 20, max 100)."`
}

const (
	ListRunsToolName    = "list_runs"
	listRunsDescription = `List the user's recent top-level runs (chats), most recently active first, with the state of each run's root workflow.

These are detached runs — the ones start_run creates and the ones the user starts themselves — not your own sub-agents (spawn_status lists those). Archived chats are not shown.

Each entry has the run id (use it with get_run, control_run and send_to_run), title, workflow, project and state: pending, running, paused, completed, failed or cancelled. The run you are executing in is marked.`

	listRunsDefaultLimit = 20
	listRunsMaxLimit     = 100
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

// RunSummary is one run in list_runs' metadata.
type RunSummary struct {
	RunID        string `json:"run_id"`
	Title        string `json:"title"`
	Workflow     string `json:"workflow,omitempty"`
	ProjectID    string `json:"project_id"`
	State        string `json:"state"`
	Waiting      string `json:"waiting,omitempty"`
	LastActiveAt string `json:"last_active_at"`
	Current      bool   `json:"current,omitempty"`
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

	filters := db.RunListFilters{UserID: caller.userID, ByLastActive: true, Limit: limit}
	if params.ProjectID != "" {
		projectID := params.ProjectID
		filters.ProjectID = &projectID
	}
	if state != "" {
		filters.DisplayStates = runStateDisplayStates[state]
	}

	runs, _, err := l.repo.ListRuns(rctx.Context, filters)
	if err != nil {
		return NewTextErrorResponse("Could not list runs: " + err.Error()), nil
	}

	summaries := make([]RunSummary, 0, len(runs))
	for _, run := range runs {
		summaries = append(summaries, RunSummary{
			RunID:        run.ChatID,
			Title:        run.Title,
			Workflow:     run.WorkflowName,
			ProjectID:    run.ProjectID,
			State:        runListStateLabel(run),
			Waiting:      runWaitLabel(run.Activity),
			LastActiveAt: formatRunTime(run.LastActive),
			Current:      run.ChatID == rctx.ChatID,
		})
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
		fmt.Fprintf(&sb, "- %s  [%s]  %s  workflow=%s  project=%s  active=%s%s\n",
			run.RunID, state, title, run.Workflow, run.ProjectID, run.LastActiveAt, marker)
	}
	return WithResponseMetadata(NewTextResponse(sb.String()), ListRunsResponseMetadata{Runs: summaries}), nil
}
