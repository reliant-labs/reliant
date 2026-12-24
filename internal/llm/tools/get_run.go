// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rundiagnostics"
	"github.com/reliant-labs/reliant/internal/threads"
)

type GetRunParams struct {
	RunID string `json:"run_id" jsonschema:"required,description=The run id (chat id), from start_run or list_runs."`
}

const (
	GetRunToolName    = "get_run"
	getRunDescription = `Check on one top-level run: its state, title, workflow, when it was created and last active, an excerpt of the last thing its agent said, and a nodes section with per-attempt status, timing and errors. Command nodes include exit codes and redacted stdout/stderr tails (up to 50 lines each). The newest 200 attempts are shown; older attempts are explicitly marked omitted.

The state is the run's root workflow: pending, running, paused, completed, failed or cancelled. "completed" means the workflow reached its end, not that the work was right — read the excerpt. An ended run also has an outcome: succeeded, failed, failure_handled when it completed only because a node failed and its failure path ran, or skipped when it completed into a node that declares outcome: skipped (it chose not to do its work this time; not a failure). A live run blocked outside itself also says what it is waiting for (usage limit with when it retries, machine, or input) and how many of its threads are working.

Only runs the user owns can be inspected. To check on a sub-agent you spawned, use spawn_status.`

	// getRunExcerptLimit bounds the assistant excerpt in runes. It is a
	// glance, not a transcript: the human opens the chat for the rest.
	getRunExcerptLimit = 1500

	// getRunNodesTimeout bounds the read of the run's node attempts. On a run
	// with very many it can take minutes, and the answer without them (state,
	// failure, outcome, last message) is worth more than that wait.
	getRunNodesTimeout = 10 * time.Second
)

type getRunTool struct {
	repo      getRunStore
	workflows RunWorkflows
	threads   *threads.Service
}

// NewGetRunTool builds get_run. workflows reads a finished run's root
// workflow; nil reports that it cannot be read here.
func NewGetRunTool(repo getRunStore, workflows RunWorkflows) Tool {
	t := &getRunTool{repo: repo, workflows: workflows}
	if repo != nil {
		t.threads = threads.New(threads.Deps{Repo: repo})
	}
	return NewToolWrapper[GetRunParams, ToolResponse](t)
}

func (g *getRunTool) Name() string        { return GetRunToolName }
func (g *getRunTool) Description() string { return getRunDescription }

func (g *getRunTool) RequiresPermission(params GetRunParams) (bool, error) {
	return false, nil
}

// RunDetail is get_run's metadata.
type RunDetail struct {
	RunID     string `json:"run_id"`
	Title     string `json:"title"`
	Workflow  string `json:"workflow,omitempty"`
	ProjectID string `json:"project_id"`
	State     string `json:"state"`
	// Failure is why a failed run failed, as recorded on the run with its
	// status. For a run that failed before any node ran it is the only
	// account there is.
	Failure string `json:"failure,omitempty"`
	// Outcome is how an ended run ended for whoever judges whether it
	// worked: succeeded, failed, failure_handled — completed, but a node
	// in it failed and its failure path ran (reliant#2753) — or skipped —
	// completed into a declared outcome: skipped. Empty while it
	// runs, when it was cancelled, and for a run that ended before outcomes
	// were recorded.
	Outcome string `json:"outcome,omitempty"`
	// Waiting is what a live run is blocked on outside itself ("waiting for
	// usage limit", "waiting for machine", "needs input"); empty otherwise.
	Waiting             string `json:"waiting,omitempty"`
	UsageLimitProvider  string `json:"usage_limit_provider,omitempty"`
	UsageLimitRetriesAt string `json:"usage_limit_retries_at,omitempty"`
	// WorkingThreads is how many of the run's threads (root and sub-agents)
	// are doing work right now.
	WorkingThreads int                    `json:"working_threads,omitempty"`
	CreatedAt      string                 `json:"created_at"`
	LastActiveAt   string                 `json:"last_active_at"`
	LastMessage    string                 `json:"last_message,omitempty"`
	Nodes          []*pb.RunNodeExecution `json:"nodes"`
	NodesTruncated bool                   `json:"nodes_truncated,omitempty"`
	// NodesOmitted is set when reading the attempts took longer than
	// getRunNodesTimeout: Nodes is then empty whatever the run did, and says
	// nothing about whether a node ran or failed.
	NodesOmitted bool `json:"nodes_omitted,omitempty"`
}

func (g *getRunTool) Execute(rctx *rctx.ToolContext, params GetRunParams) (ToolResponse, error) {
	caller, errResp := resolveRunCaller(rctx, g.repo)
	if errResp != nil {
		return *errResp, nil
	}
	chat, errResp := resolveOwnedRun(rctx, g.repo, caller, params.RunID)
	if errResp != nil {
		return *errResp, nil
	}

	detail := RunDetail{
		RunID:        chat.ID,
		Title:        chat.Title,
		ProjectID:    chat.ProjectID,
		State:        runStateLabel(chat),
		CreatedAt:    formatRunTime(chat.CreatedAt),
		LastActiveAt: formatRunTime(chat.LastActive),
	}
	if chat.WorkflowName != nil {
		detail.Workflow = *chat.WorkflowName
	}
	if chat.Activity != nil {
		detail.Waiting = runWaitLabel(*chat.Activity)
	}
	if detail.Waiting == "waiting for usage limit" {
		detail.UsageLimitProvider = chat.UsageLimitProvider
		if chat.UsageLimitResumesAt != nil {
			detail.UsageLimitRetriesAt = formatRunTime(*chat.UsageLimitResumesAt)
		}
	}
	detail.WorkingThreads = chat.WorkingThreads

	// A run that has not started has no thread to read.
	if rootThread := chat.MainThreadID(); rootThread != "" {
		result, err := g.threads.LastAssistantMessage(rctx.Context, rootThread)
		if err != nil {
			return NewTextErrorResponse("Could not read the run's last message: " + err.Error()), nil
		}
		if result.Found {
			detail.LastMessage = excerpt(result.Content, getRunExcerptLimit)
		}
	}

	detail.Nodes = []*pb.RunNodeExecution{}
	if chat.WorkflowID != nil && *chat.WorkflowID != "" {
		if detail.State == "failed" || detail.State == "completed" {
			if g.workflows == nil {
				return NewTextErrorResponse("Could not read how the run ended: workflows are not available here"), nil
			}
			root, err := g.workflows.LoadWorkflow(rctx.Context, *chat.WorkflowID)
			if err != nil {
				return NewTextErrorResponse("Could not read how the run ended: " + err.Error()), nil
			}
			if root != nil && root.FailureDetail != nil && detail.State == "failed" {
				detail.Failure = *root.FailureDetail
			}
			if root != nil && root.RunOutcome != nil {
				detail.Outcome = *root.RunOutcome
			}
		}
		nodesCtx, cancel := context.WithTimeout(rctx.Context, getRunNodesTimeout)
		defer cancel()
		rows, err := g.repo.ListRunNodeExecutions(nodesCtx, *chat.WorkflowID, rundiagnostics.RecordLimit+1)
		// Only this read's own limit leaves the nodes out: a cancelled or
		// expired call, or any other database error, is still an error.
		if errors.Is(err, context.DeadlineExceeded) && nodesCtx.Err() != nil && rctx.Err() == nil {
			logging.WarnContext(rctx.Context, "get_run: node attempts left out, reading them took too long", "chat_id", chat.ID)
			detail.NodesOmitted = true
		} else if err != nil {
			return NewTextErrorResponse("Could not read the run's nodes: " + err.Error()), nil
		}
		detail.NodesTruncated = len(rows) > rundiagnostics.RecordLimit
		if detail.NodesTruncated {
			rows = rows[:rundiagnostics.RecordLimit]
		}
		detail.Nodes = rundiagnostics.Nodes(rows)
	}

	var sb strings.Builder
	title := detail.Title
	if title == "" {
		title = "(untitled)"
	}
	fmt.Fprintf(&sb, "Run %s: %s\n", detail.RunID, title)
	fmt.Fprintf(&sb, "State: %s\n", detail.State)
	if detail.State == "failed" {
		if detail.Failure != "" {
			fmt.Fprintf(&sb, "Failure: %s\n", detail.Failure)
		} else {
			sb.WriteString("Failure: no reason was recorded on the run.\n")
		}
	}
	switch detail.Outcome {
	case "":
	case core.RunOutcomeFailureHandled:
		sb.WriteString("Outcome: failure_handled: the run completed, but a node in it failed and its failure path ran.")
		if !detail.NodesOmitted {
			sb.WriteString(" Look for the failed node below.")
		}
		sb.WriteString("\n")
	case core.RunOutcomeSkipped:
		sb.WriteString("Outcome: skipped: the run completed into a node that declares outcome: skipped. It chose not to do its work this time and will be asked again; it is not a failure.\n")
	default:
		fmt.Fprintf(&sb, "Outcome: %s\n", detail.Outcome)
	}
	if detail.Waiting != "" {
		fmt.Fprintf(&sb, "Waiting: %s", detail.Waiting)
		if detail.UsageLimitProvider != "" {
			fmt.Fprintf(&sb, " (%s)", detail.UsageLimitProvider)
		}
		if detail.UsageLimitRetriesAt != "" {
			fmt.Fprintf(&sb, ", retries by itself at %s", detail.UsageLimitRetriesAt)
		}
		sb.WriteString(". It is live: control_run cancel stops it and every sub-agent in it.\n")
	}
	if detail.WorkingThreads > 0 {
		fmt.Fprintf(&sb, "Working threads: %d\n", detail.WorkingThreads)
	}
	fmt.Fprintf(&sb, "Workflow: %s\nProject: %s\nCreated: %s\nLast active: %s\n",
		detail.Workflow, detail.ProjectID, detail.CreatedAt, detail.LastActiveAt)
	if detail.LastMessage != "" {
		fmt.Fprintf(&sb, "\nLast assistant message:\n%s\n", detail.LastMessage)
	} else {
		sb.WriteString("\nNo assistant message yet.\n")
	}
	if detail.NodesOmitted {
		fmt.Fprintf(&sb, "\nNodes: left out, because reading them took longer than %s. This does not say whether any node ran or failed.\n", getRunNodesTimeout)
	} else {
		writeRunNodes(&sb, detail.Nodes, detail.NodesTruncated, detail.State == "failed", runIsLive(detail.State))
	}
	return WithResponseMetadata(NewTextResponse(sb.String()), detail), nil
}

// runIsLive reports whether a run in state may still record node attempts.
func runIsLive(state string) bool {
	return state == "pending" || state == "running" || state == "paused"
}

// releasedAttempt reports whether a node attempt was released while its
// command kept running (run_step.go's RunStepReleased): a retry reattaches to
// the command and records its own row only when the command finishes.
func releasedAttempt(n *pb.RunNodeExecution) bool {
	return n.Status == "failed" && strings.Contains(n.Error, "RunStepReleased")
}

// writeRunNodes lists the run's node attempts. A node attempt row is written
// only when the attempt finishes, so in a live run the retry of a released
// attempt has no row: without a line saying a retry is expected, the released
// attempt reads as the node's last word (bug report 709aa4d4: a 13-minute
// reattached deploy read as a lost result). The line states only that
// inference; a stalled retry and a healthy one read the same here.
func writeRunNodes(sb *strings.Builder, nodes []*pb.RunNodeExecution, truncated, failed, live bool) {
	sb.WriteString("\nNodes (newest attempts first):\n")
	newest := map[string]bool{} // node instances whose newest attempt has been listed
	switch {
	case len(nodes) == 0 && failed:
		sb.WriteString("None: the run failed before its first node ran (the Failure line says why).\n")
	case len(nodes) == 0:
		sb.WriteString("No recorded nodes yet.\n")
	}
	for _, n := range nodes {
		id := n.NodePath
		if id == "" {
			id = n.NodeId
		}
		key := n.WorkflowId + "\x00" + id
		if n.LoopIteration != nil {
			key += fmt.Sprintf("\x00%d", *n.LoopIteration)
		}
		if !newest[key] {
			newest[key] = true
			if live && releasedAttempt(n) {
				// Only what the rows establish: the attempt was released and the
				// run is live, so a retry is expected. Whether it has started,
				// reattached, or its command still runs is not recorded until
				// the retry finishes, so this line never claims it.
				fmt.Fprintf(sb, "- %s [retry expected] (workflow %s, attempt %d: attempt %d was released before its command's result came back and no newer attempt is recorded; whether the retry has started, reattached to the command, or the command is still running is unknown until that attempt finishes)\n",
					id, n.WorkflowId, n.Attempt+1, n.Attempt)
			}
		}
		fmt.Fprintf(sb, "- %s [%s] (workflow %s, attempt %d", id, n.Status, n.WorkflowId, n.Attempt)
		if n.LoopIteration != nil {
			fmt.Fprintf(sb, ", iteration %d", *n.LoopIteration)
		}
		if n.DurationMs != nil {
			fmt.Fprintf(sb, ", %d ms", *n.DurationMs)
		}
		if n.ExitCode != nil {
			fmt.Fprintf(sb, ", exit %d", *n.ExitCode)
		}
		sb.WriteString(")\n")
		if n.Error != "" {
			fmt.Fprintf(sb, "  Error: %s\n", n.Error)
		}
		if n.StdoutTail != "" {
			fmt.Fprintf(sb, "  stdout (tail):\n%s\n", n.StdoutTail)
		}
		if n.StderrTail != "" {
			fmt.Fprintf(sb, "  stderr (tail):\n%s\n", n.StderrTail)
		}
	}
	if truncated {
		sb.WriteString("Older node attempts omitted (response limit).\n")
	}
}

// excerpt cuts s to at most limit runes, saying so when it cut.
func excerpt(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	return string(runes[:limit]) + fmt.Sprintf("… [truncated, %d more characters]", len(runes)-limit)
}
