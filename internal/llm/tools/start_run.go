// Copyright (c) 2025 Reliant Labs
package tools

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/ctxkeys"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

type StartRunParams struct {
	Workflow  string            `json:"workflow" jsonschema:"required,description=Workflow to run, e.g. builtin://agent or a project workflow slug. list_workflows shows what is available."`
	Message   string            `json:"message" jsonschema:"required,description=The task for the new run. It is the first user message the run sees."`
	ProjectID string            `json:"project_id,omitempty" jsonschema:"description=Project to run in. Defaults to the project of the run you are executing in."`
	Inputs    map[string]any    `json:"inputs,omitempty" jsonschema:"description=Workflow input parameters, keyed by input name."`
	Presets   map[string]string `json:"presets,omitempty" jsonschema:"description=Preset selections, keyed by preset slot."`
	Title     string            `json:"title,omitempty" jsonschema:"description=Title for the new run: a few words naming its subject. When omitted it is '<workflow> · <first line of message>'."`
	MachineID string            `json:"machine_id,omitempty" jsonschema:"description=Id of one of the user's machines to run on\\, from list_machines. Never guess one. The project must be on that machine. Defaults to the machine the run you are executing in is on."`
	DedupeKey string            `json:"dedupe_key,omitempty" jsonschema:"description=Names this start\\, at most 200 characters. A later start_run from the same chat with the same key starts nothing: it returns the run the first one started\\, with already_started true\\, whatever else it asks for. Omit to start a new run on every call."`
}

// maxStartRunDedupeKeyLen bounds start_run's dedupe_key, in characters.
const maxStartRunDedupeKeyLen = 200

const (
	StartRunToolName    = "start_run"
	startRunDescription = `Start a NEW top-level run — a separate chat the user can open and watch — and return immediately with its ids.

This is not a sub-agent. A sub-agent (the agent tool) runs inside YOUR execution and reports back to you; a run started here is detached: it has its own chat, its own workflow and its own lifetime, and it keeps going whether or not you do. Use it for standing or parallel work that should outlive this conversation. Use the agent tool for work you need the answer to.

The run belongs to the user, who can see it in the sidebar and stop it. It is NOT unattended: if it asks a question, it waits for the human.

RETURNS the new chat id (also its run id for list_runs, get_run, control_run and send_to_run). The run is started, not finished — check on it with get_run.

Calling this again with the same tool call (a retry) attaches to the run already started instead of starting a second one. To attach across different calls, pass dedupe_key: every start_run from this chat with that key returns the first run it started (already_started: true) and changes nothing about it, for as long as that run's chat exists. Once that chat has been deleted for good, a repeat returns an error and starts nothing.

MACHINE: the run executes on the machine you are executing on, unless machine_id names another of the user's machines (list_machines lists them).

LIMITS: an agent-started run may start further runs, but only 3 levels deep, and the user may have at most 10 agent-started runs live at once. Past either limit this fails; finish or cancel something first.`
)

// ErrStartedRunDeleted refuses a repeat of a start whose run's chat was deleted
// for good since.
var ErrStartedRunDeleted = errors.New("this start was already done, and the chat of the run it started has since been deleted. Nothing was started. To start a new run, call start_run again with another dedupe_key, or with none")

type startRunTool struct {
	repo     startRunStore
	launched LaunchedRunCounter
	starter  RunStarter
}

func NewStartRunTool(repo startRunStore, launched LaunchedRunCounter, starter RunStarter) Tool {
	return NewToolWrapper[StartRunParams, ToolResponse](&startRunTool{repo: repo, launched: launched, starter: starter})
}

func (s *startRunTool) Name() string        { return StartRunToolName }
func (s *startRunTool) Description() string { return startRunDescription }

func (s *startRunTool) RequiresPermission(params StartRunParams) (bool, error) {
	return false, nil
}

// StartRunResponseMetadata is the machine-readable half of start_run's result.
type StartRunResponseMetadata struct {
	RunID          string `json:"run_id"`
	ChatID         string `json:"chat_id"`
	TemporalRunID  string `json:"temporal_run_id,omitempty"`
	AlreadyStarted bool   `json:"already_started,omitempty"`
}

func (s *startRunTool) Execute(rctx *rctx.ToolContext, params StartRunParams) (ToolResponse, error) {
	caller, errResp := resolveRunCaller(rctx, s.repo)
	if errResp != nil {
		return *errResp, nil
	}
	if s.starter == nil || s.launched == nil {
		return NewTextErrorResponse("Starting a run is not available in this runtime."), nil
	}
	if strings.TrimSpace(params.Workflow) == "" {
		return NewTextErrorResponse("workflow is required"), nil
	}
	if strings.TrimSpace(params.Message) == "" {
		return NewTextErrorResponse("message is required"), nil
	}
	machineID := strings.TrimSpace(params.MachineID)
	if machineID != "" && caller.chat.NoMachine {
		// start_run must not be the door through which a run with no
		// machine reaches one (research/DAEMONLESS_RUNS.md).
		return NewTextErrorResponse("This run has no machine, so a run it starts cannot have one either: omit machine_id."), nil
	}

	projectID := params.ProjectID
	if projectID == "" {
		projectID = caller.chat.ProjectID
	}

	dedupeKey, errResp := startRunDedupeKey(rctx, params.DedupeKey)
	if errResp != nil {
		return *errResp, nil
	}

	// A retry of a start that already happened is answered from the event
	// row, BEFORE the caps: a retry must not be refused for the very run it
	// is trying to report.
	if existing, err := s.repo.GetTriggerEventByDedupe(rctx.Context, core.TriggerEventKindAgentStartRun, dedupeKey); err == nil {
		if existing.ChatID != nil && *existing.ChatID != "" {
			return startedRunResponse(StartedRun{ChatID: *existing.ChatID, AlreadyStarted: true}), nil
		}
		if existing.Outcome == core.TriggerEventLaunched {
			return NewTextErrorResponse("Could not start the run: " + ErrStartedRunDeleted.Error()), nil
		}
	} else if !errors.Is(err, core.ErrTriggerEventNotFound) {
		return NewTextErrorResponse("Could not check for an earlier start: " + err.Error()), nil
	}

	depth, err := agentStartRunDepth(rctx, s.launched, rctx.ChatID)
	if err != nil {
		return NewTextErrorResponse("Could not determine how deeply this run was started: " + err.Error()), nil
	}
	if depth >= MaxAgentStartRunDepth {
		return NewTextErrorResponse(fmt.Sprintf(
			"Refusing to start a run: this run was itself started by an agent %d level(s) deep, and the limit is %d. "+
				"Agents starting agents is capped so a mistake cannot fan out without bound. "+
				"Do the work in this run, or ask the user to start the next one.", depth, MaxAgentStartRunDepth)), nil
	}

	// The count and the launch are not one transaction, so concurrent starts
	// can overshoot the cap by the number racing. That is acceptable for a
	// cost guard; it is not a security boundary.
	if caller.userID == "" {
		return NewTextErrorResponse("Could not count live agent-started runs: user ID cannot be empty"), nil
	}
	live, err := s.launched.CountLiveLaunchedRuns(rctx.Context, caller.userID, core.TriggerEventKindAgentStartRun)
	if err != nil {
		return NewTextErrorResponse("Could not count live agent-started runs: " + err.Error()), nil
	}
	if live >= MaxConcurrentAgentStartedRuns {
		return NewTextErrorResponse(fmt.Sprintf(
			"Refusing to start a run: %d agent-started runs are already live (pending, running or paused) and the limit is %d. "+
				"Use list_runs to see them, then wait for some to finish or cancel one with control_run.",
			live, MaxConcurrentAgentStartedRuns)), nil
	}

	mark, _, err := runevents.RunEndUserMark(rctx.Context, s.launched, s.repo, rctx.ChatID)
	if err != nil {
		logging.WarnContext(rctx.Context, "[StartRun] could not read how the calling run was launched", "chat_id", rctx.ChatID, "error", err)
		return NewTextErrorResponse("Could not start the run: whether this run was started from an end user's run could not be read; try again."), nil
	}

	// The app's id is on the chat's row alone, and only an end user's run
	// needs it: the app's own runs start theirs as before.
	var engineAppID string
	if authz.ChatEndUser(caller.chat) != "" {
		row, err := s.repo.GetChatRow(rctx.Context, caller.chat.ID)
		if err != nil {
			return NewTextErrorResponse("Could not start the run: " + err.Error()), nil
		}
		engineAppID = ptr.From(row.EngineAppID)
	}
	started, err := s.starter.StartRun(rctx.Context, StartRunRequest{
		OwnerUserID:  caller.userID,
		ProjectID:    projectID,
		Workflow:     params.Workflow,
		Message:      params.Message,
		Inputs:       params.Inputs,
		Presets:      params.Presets,
		Title:        params.Title,
		DaemonID:     callerDaemonID(caller.chat),
		MachineID:    machineID,
		NoMachine:    caller.chat.NoMachine,
		ParentChatID: rctx.ChatID,
		OrgID:        ptr.From(caller.chat.OrgID),
		EndUserID:    authz.ChatEndUser(caller.chat),
		EngineAppID:  engineAppID,
		EndUserRun:   mark.Marked,
		EndUserRunOf: mark.EndUserID,
		DedupeKey:    dedupeKey,
	})
	if err != nil {
		return NewTextErrorResponse("Could not start the run: " + err.Error()), nil
	}
	return startedRunResponse(started), nil
}

// startRunDedupeKey is the identity of this start in trigger_events. Without
// a caller's key it is the tool call id, so a retried ExecuteTools activity
// re-issuing the SAME call lands on the same row. The calling chat is part of
// both forms: tool call ids are minted by the model and unique only within a
// conversation, and a caller's key names a start of that chat's. A chat id is
// a UUID, so the "key:" prefix keeps the two apart whatever a key or a call id
// says.
func startRunDedupeKey(rctx *rctx.ToolContext, key string) (string, *ToolResponse) {
	if key = strings.TrimSpace(key); key != "" {
		if utf8.RuneCountInString(key) > maxStartRunDedupeKeyLen {
			resp := NewTextErrorResponse(fmt.Sprintf("dedupe_key is too long: at most %d characters", maxStartRunDedupeKeyLen))
			return "", &resp
		}
		return "key:" + rctx.ChatID + ":" + key, nil
	}
	toolCallID := currentToolCallID(rctx)
	if toolCallID == "" {
		// No stable identity to dedupe on; the launch still records lineage.
		toolCallID = uuid.NewString()
	}
	return rctx.ChatID + ":" + toolCallID, nil
}

func startedRunResponse(run StartedRun) ToolResponse {
	var text string
	if run.AlreadyStarted {
		text = fmt.Sprintf("This start was already done: the run is %s (this call attached to it; nothing new was started). "+
			"Check it with get_run(run_id=%q).", run.ChatID, run.ChatID)
	} else {
		text = fmt.Sprintf("Started run %s. It is running now, detached from you — it has not finished. "+
			"Check on it with get_run(run_id=%q); list_runs shows all your runs.", run.ChatID, run.ChatID)
	}
	return WithResponseMetadata(NewTextResponse(text), StartRunResponseMetadata{
		RunID:          run.ChatID,
		ChatID:         run.ChatID,
		TemporalRunID:  run.RunID,
		AlreadyStarted: run.AlreadyStarted,
	})
}

// currentToolCallID is the id of the tool call being executed, which the tool
// wrapper records on the context before invoking Execute.
func currentToolCallID(rctx *rctx.ToolContext) string {
	if tc, ok := rctx.Value(ctxkeys.ToolCallContextKey).(*ctxkeys.ToolCallContext); ok && tc != nil {
		return tc.CurrentToolCallID
	}
	return ""
}

// agentStartRunDepth counts how many agent.start_run links sit above chatID:
// 0 for a run a human started, 1 for a run a human's run started, and so on.
// It walks parent_chat_id through trigger_events.
//
// The walk is bounded by MaxAgentStartRunDepth+1 steps rather than trusting the
// data to be acyclic, so a corrupt lineage reports "too deep" instead of
// looping.
func agentStartRunDepth(rctx *rctx.ToolContext, repo LaunchedRunCounter, chatID string) (int, error) {
	depth := 0
	current := chatID
	for depth <= MaxAgentStartRunDepth {
		event, err := repo.GetTriggerEventByChat(rctx.Context, core.TriggerEventKindAgentStartRun, current)
		if errors.Is(err, core.ErrTriggerEventNotFound) {
			return depth, nil
		}
		if err != nil {
			return 0, err
		}
		parent, _ := event.Payload["parent_chat_id"].(string)
		depth++
		if parent == "" {
			return depth, nil
		}
		current = parent
	}
	return depth, nil
}

// callerDaemonID is the daemon the calling chat is bound to, or "" when it has
// none (daemon selection is then left to the runtime, as for any chat).
func callerDaemonID(chat *db.Chat) string {
	if chat.ActiveDaemonID == nil {
		return ""
	}
	return *chat.ActiveDaemonID
}
