// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// The run-management tools (start_run, list_runs, get_run, control_run,
// send_to_run) act on detached, top-level runs — chats — that the calling
// chat's user owns. That is a different object from a sub-agent: a sub-agent is
// a goroutine inside the caller's own execution and is managed with spawn_*;
// a run is its own chat with its own root workflow, visible to the human in
// the sidebar.
//
// A tool has no business knowing what a launcher or a workflow engine is, and
// the packages that implement these (internal/launch, internal/runs) depend on
// this one, so the tools take narrow interfaces declared here and the wiring
// (internal/app's api and worker providers) supplies the implementation. A
// nil implementation is valid: the daemon runtime has no Temporal connection,
// and each tool then says it is unavailable rather than pretending.

// RunStarter launches a new top-level run.
type RunStarter interface {
	StartRun(ctx context.Context, req StartRunRequest) (StartedRun, error)
}

// StartRunRequest is what start_run asks the launcher for. The owner is always
// explicit: the tool derives it from the calling chat, never from a parameter.
type StartRunRequest struct {
	OwnerUserID string
	ProjectID   string
	Workflow    string
	Message     string
	Inputs      map[string]any
	Presets     map[string]string
	Title       string
	// DaemonID is the daemon the new run executes its tools on. start_run
	// inherits the calling chat's active daemon, the same way a trigger pins
	// the daemon it names: the run must land on the user's machine the caller
	// is already using, not on whichever daemon the runtime would pick.
	DaemonID string
	// MachineID is a machine the agent named (start_run's machine_id). It
	// replaces DaemonID once the starter has checked that the owner may run
	// the project there; "" keeps the caller's.
	MachineID string
	// NoMachine is inherited from a calling chat that has no machine, for
	// the same reason: start_run must not be the door through which a run
	// with no machine reaches one (research/DAEMONLESS_RUNS.md).
	NoMachine bool

	// ParentChatID is the chat whose agent is starting this run. It is
	// recorded on the launch event, and the fork-bomb guard walks it.
	ParentChatID string
	// OrgID is the calling chat's org: a run an agent starts spends the
	// same org's money, so it may start only in a project of that org (or
	// one with none). Empty when the calling chat has no org.
	OrgID string
	// EndUserID and EngineAppID are the calling chat's, set only when it acts
	// for an Engine end user: the run its agent starts acts for the same end
	// user and app.
	EndUserID   string
	EngineAppID string
	// EndUserRun is set when the calling chat's run was started from an end
	// user's run: the new run carries the same mark. EndUserRunOf is that
	// end user, when there is exactly one.
	EndUserRun   bool
	EndUserRunOf string
	// DedupeKey makes the launch idempotent: the same key never launches
	// twice, so a retried tool call attaches to the run it already started.
	DedupeKey string
}

// StartedRun is the run that exists after a StartRun call.
type StartedRun struct {
	ChatID string
	// RunID is the Temporal run id; empty when the launch had already
	// happened and this call only attached to it.
	RunID string
	// AlreadyStarted reports that DedupeKey had launched before this call.
	AlreadyStarted bool
}

// RunLifecycle is the pause/resume/cancel machinery for an existing run. The
// tool checks ownership before calling it; userID is the run's owner, passed so
// the implementation can act as them.
type RunLifecycle interface {
	PauseRun(ctx context.Context, userID, chatID string) error
	ResumeRun(ctx context.Context, userID, chatID string) (RunResumeResult, error)
	CancelRun(ctx context.Context, userID, chatID string) error
}

// RunResumeResult is what a resume attempt settled as.
type RunResumeResult struct {
	// Resumed reports the run is executing again.
	Resumed bool
	// Detail explains a run that could not be resumed in place.
	Detail string
}

// RunMessenger delivers a message to a run that is already going. It must
// never start a run: a run that is not live reports Delivered=false.
type RunMessenger interface {
	// thread names the run's thread the message is for (its id, or the node
	// of an agent running in it); "" lets the run choose its one running
	// agent, and refuses, listing them, when several run in parallel.
	DeliverToRun(ctx context.Context, userID, chatID, thread, message string, from RunSender) (RunDelivery, error)
}

// RunSender names the run a delivered message comes from, so the target
// stores and shows it as that run's message rather than as its user's.
type RunSender struct {
	// ThreadID is the sending run's main thread.
	ThreadID string
	// Subject is the sender's one-line summary of the message, "" for none.
	Subject string
}

// RunDelivery is what a delivery did. It never claims more than happened: a
// saved message is not a read message.
type RunDelivery struct {
	// Delivered is true when the message was durably saved for the run's
	// thread. False means the run was not live and nothing was written.
	Delivered bool
	// MessageID identifies the saved message. For a run that is executing it
	// is the queued mailbox row the thread's next turn delivers, not yet a
	// row of its history.
	MessageID string
	// NotDeliveredReason says why a live run did not take the message
	// (errreason.RunNoListeningAgent: no agent is running in it). "" when it
	// was delivered, or the run was not live.
	NotDeliveredReason string
	// StoppedSubAgents is how many of the run's sub-agents are stopped on a
	// failure. The message resumed none of them. Set on a delivery only, and
	// 0 when it could not be read.
	StoppedSubAgents int
}

// Limits on agents starting agents. An agent that can start a run that can
// start a run is a fork bomb with a billing meter attached, so lineage depth
// and the number of simultaneously live agent-started runs are both capped.
const (
	// MaxAgentStartRunDepth is how many start_run links may chain below a
	// human-started run. A human-started run has depth 0; a run it starts with
	// start_run has depth 1; a run THAT starts one has depth 2; and so on. A
	// run at depth MaxAgentStartRunDepth may not start another.
	MaxAgentStartRunDepth = 3

	// MaxConcurrentAgentStartedRuns bounds how many agent-started runs one
	// user may have live (pending, active or paused) at once, across every
	// chain. It is a user-wide cap rather than per-chain because the cost is
	// the user's, not the chain's.
	MaxConcurrentAgentStartedRuns = 10
)

// runStateLabel renders a chat's root-run state for these tools. A chat with
// no root workflow row yet (an unstarted branch) reads as pending: both mean
// "has not started".
func runStateLabel(chat *db.Chat) string {
	if chat.RootStatus.State == core.WorkflowStateUnspecified {
		return "pending"
	}
	return chat.RootStatus.Label()
}

// runWaitLabel names what a live run is blocked on, from its chat's derived
// activity (chats_with_activity), or "" when it is not blocked on anything
// outside itself. The root state alone reads "running" for a run parked on a
// usage limit for hours, which is not what an agent deciding whether to cancel
// it needs to know.
func runWaitLabel(activity int) string {
	switch pb.ChatActivity(activity) {
	case pb.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_USAGE_LIMIT:
		return "waiting for usage limit"
	case pb.ChatActivity_CHAT_ACTIVITY_WAITING_FOR_DAEMON:
		return "waiting for machine"
	case pb.ChatActivity_CHAT_ACTIVITY_AWAITING_INPUT:
		return "needs input"
	}
	return ""
}

// queuedForMachine reports a run that has not started because its machine is
// down, and starts when the machine connects. Its root state reads "failed":
// the attempt that waited for the machine did fail.
func queuedForMachine(chat *db.Chat) bool {
	return chat.Activity != nil && pb.ChatActivity(*chat.Activity) == pb.ChatActivity_CHAT_ACTIVITY_QUEUED_FOR_MACHINE
}

func formatRunTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// runCaller is the chat a run-management tool is executing in.
type runCaller struct {
	chat   *db.Chat
	userID string
}

// resolveRunCaller loads the calling chat, whose UserID is the identity every
// run-management tool acts as. The owner is never a parameter: a model must not
// be able to name someone else's account.
func resolveRunCaller(rctx *rctx.ToolContext, repo runCallerStore) (*runCaller, *ToolResponse) {
	if repo == nil {
		resp := NewTextErrorResponse("This tool requires a database connection and is not available in daemon-only mode")
		return nil, &resp
	}
	if rctx.ChatID == "" {
		resp := NewTextErrorResponse("Chat context required")
		return nil, &resp
	}
	chat, err := repo.GetChat(rctx.Context, rctx.ChatID)
	if err != nil || chat == nil {
		resp := NewTextErrorResponse("Could not resolve the calling chat: " + errText(err))
		return nil, &resp
	}
	return &runCaller{chat: chat, userID: chat.UserID}, nil
}

// resolveOwnedRun loads the run runID and verifies the caller's user owns it.
//
// A run that does not exist and a run someone else owns produce the SAME
// response, so the tool cannot be used to probe for other users' chat ids.
func resolveOwnedRun(rctx *rctx.ToolContext, repo runCallerStore, caller *runCaller, runID string) (*db.Chat, *ToolResponse) {
	return resolveRunWhere(rctx, repo, caller, runID, authz.CanOwnChat[*db.Chat], nil)
}

// resolveRunToStop is resolveOwnedRun for pausing or cancelling a run, which
// its owner can always do (authz.CanStopOwnChat).
func resolveRunToStop(rctx *rctx.ToolContext, repo runCallerStore, caller *runCaller, runID string) (*db.Chat, *ToolResponse) {
	return resolveRunWhere(rctx, repo, caller, runID, authz.CanStopOwnChat[*db.Chat], nil)
}

// resolveRunWhere loads the run runID when may allows the caller's user its
// chat. started, when not nil, also lets a limited run reach a run its chat
// started itself.
func resolveRunWhere(rctx *rctx.ToolContext, repo runCallerStore, caller *runCaller, runID string,
	may func(context.Context, string, *db.Chat) bool, started runevents.LaunchEvents,
) (*db.Chat, *ToolResponse) {
	notFound := func() (*db.Chat, *ToolResponse) {
		resp := NewTextErrorResponse(fmt.Sprintf("Run %q not found. list_runs shows the runs you can manage.", runID))
		return nil, &resp
	}
	if strings.TrimSpace(runID) == "" {
		resp := NewTextErrorResponse("run_id is required")
		return nil, &resp
	}
	chat, err := repo.GetChat(rctx.Context, runID)
	if err != nil {
		// The store reports a missing chat as an ordinary error. Only that
		// reads as "not found"; anything else is a failure the caller should
		// not mistake for absence.
		if strings.Contains(err.Error(), "chat not found") {
			return notFound()
		}
		resp := NewTextErrorResponse("Could not look up the run: " + err.Error())
		return nil, &resp
	}
	// Asked first: nothing more is read about a chat the caller may not have.
	if !may(rctx.Context, caller.userID, chat) {
		return notFound()
	}
	// An end user's run has that end user's runs alone: what the caller may do
	// with a chat is not enough.
	limit, err := callerLimit(rctx.Context, caller.chat)
	if err != nil {
		resp := NewTextErrorResponse("Could not look up the run: " + err.Error())
		return nil, &resp
	}
	if limit.Limited && (limit.EndUserID == "" || authz.ChatEndUser(chat) != limit.EndUserID) {
		var own bool
		if started != nil {
			if own, err = startedByChat(rctx.Context, started, caller.chat.ID, chat.ID); err != nil {
				logging.WarnContext(rctx.Context, "could not read whether the calling chat started the run", "chat_id", caller.chat.ID, "run_id", chat.ID, "error", err)
				resp := NewTextErrorResponse("Could not look up the run: whether this chat started it could not be read; try again.")
				return nil, &resp
			}
		}
		if !own {
			return notFound()
		}
	}
	return chat, nil
}

// rejectSelfTarget stops an agent managing the run it is executing in. Pausing
// or cancelling yourself ends the work mid-call, and messaging yourself just
// loops; your own children are managed with spawn_*.
func rejectSelfTarget(rctx *rctx.ToolContext, runID, verb string) *ToolResponse {
	if runID != rctx.ChatID {
		return nil
	}
	resp := NewTextErrorResponse(fmt.Sprintf(
		"run_id %q is the run you are executing in, and an agent may not %s its own run. "+
			"To manage sub-agents you spawned, use spawn_status, spawn_send and spawn_stop.", runID, verb))
	return &resp
}

func errText(err error) string {
	if err == nil {
		return "chat not found"
	}
	return err.Error()
}
