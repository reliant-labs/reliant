// Copyright (c) 2025 Reliant Labs
//
// Package agentruns lets an agent start and manage OTHER top-level runs the
// same user owns. It is the implementation behind the start_run, control_run
// and send_to_run tools, which declare the narrow interfaces this package
// satisfies (internal/llm/tools cannot import the launcher or the run service:
// both depend on it).
//
// It adds no run logic of its own. Starting goes through launch.Launcher, the
// one door every run starts through, with the trigger event recorded as
// agent.start_run so lineage and idempotency live in trigger_events. Pausing,
// resuming, cancelling and messaging go through the run API (RunService),
// which owns the ordering rules — cancel tools before pausing, resume a paused
// run when a message arrives, never start a run from a message.
//
//forge:exclude-contract: adapter that satisfies the consumer-declared RunStarter, RunLifecycle and RunMessenger interfaces in internal/llm/tools; wiring, not a service
package agentruns

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/daemonchoice"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/capacitywake"
)

// Launcher is the one launch call start_run makes.
type Launcher interface {
	Launch(ctx context.Context, ev launch.Event, spec launch.Spec) (*launch.Result, error)
}

// RunAPI is the slice of the run service the lifecycle and messaging tools
// use. It is satisfied by *run.Service (internal/handlers/run), whose
// handlers authorize the caller from the request context — so each call below
// runs as the run's owner, never as whoever happens to be on the worker.
type RunAPI interface {
	PauseRun(context.Context, *connect.Request[reliantv1.PauseRunRequest]) (*connect.Response[reliantv1.PauseRunResponse], error)
	ResumeRun(context.Context, *connect.Request[reliantv1.ResumeRunRequest]) (*connect.Response[reliantv1.ResumeRunResponse], error)
	CancelRun(context.Context, *connect.Request[reliantv1.CancelRunRequest]) (*connect.Response[reliantv1.CancelRunResponse], error)
	SignalRun(context.Context, *connect.Request[reliantv1.SignalRunRequest]) (*connect.Response[reliantv1.SignalRunResponse], error)
}

// Runs implements tools.RunStarter, tools.RunLifecycle and tools.RunMessenger.
type Runs struct {
	launcher Launcher
	api      RunAPI
	// machines checks a machine start_run names (machine_id): nil refuses
	// every such choice, never skips the check.
	machines daemonchoice.Reader
	// stopped lists a run's stopped sub-agents, for a delivery's receipt. Nil
	// leaves them out of it.
	stopped StoppedAgents
	now     func() time.Time
}

// StoppedAgents lists the sub-agents of a chat that stopped on a failure.
// store.ToolCallExtStore satisfies it.
type StoppedAgents interface {
	ListStoppedSpawnAgents(ctx context.Context, chatID string) ([]*core.StoppedSpawnAgent, error)
}

var (
	_ tools.RunStarter   = (*Runs)(nil)
	_ tools.RunLifecycle = (*Runs)(nil)
	_ tools.RunMessenger = (*Runs)(nil)
)

// New builds the adapter. Either dependency may be nil when a process has no
// use for that half; calling the missing half then returns an error rather
// than panicking.
func New(launcher Launcher, api RunAPI) *Runs {
	return &Runs{launcher: launcher, api: api, now: func() time.Time { return time.Now().UTC() }}
}

// WithMachines lets StartRun place a run on a machine the agent names, after
// checking it the way StartChat checks a chosen daemon (daemonchoice).
func (r *Runs) WithMachines(machines daemonchoice.Reader) *Runs {
	r.machines = machines
	return r
}

// WithStoppedAgents lets a delivery's receipt say how many of the run's
// sub-agents are stopped and stay so.
func (r *Runs) WithStoppedAgents(stopped StoppedAgents) *Runs {
	r.stopped = stopped
	return r
}

// asOwner returns ctx carrying userID the way the auth middleware would, so a
// handler's auth.MustGetUserID resolves to the run's owner.
func asOwner(ctx context.Context, userID string) context.Context {
	return context.WithValue(ctx, auth.UserIDContextKey, userID)
}

// StartRun launches a new top-level run owned by req.OwnerUserID.
//
// The run is NOT unattended: it belongs to a human who can watch it and answer
// it. Unattended runs are a trigger concept — no human is watching — and an
// agent-started run is not that.
func (r *Runs) StartRun(ctx context.Context, req tools.StartRunRequest) (tools.StartedRun, error) {
	if r.launcher == nil {
		return tools.StartedRun{}, errors.New("no launcher is configured")
	}

	params, err := toParams(req.Inputs)
	if err != nil {
		return tools.StartedRun{}, fmt.Errorf("inputs: %w", err)
	}

	daemonID := req.DaemonID
	if req.MachineID != "" {
		// The same rule StartChat and SetChatDaemon apply to a chosen
		// machine: the owner's, and one the project is installed on.
		if req.NoMachine {
			return tools.StartedRun{}, errors.New("a run started from a chat with no machine cannot name one")
		}
		if r.machines == nil {
			return tools.StartedRun{}, errors.New("choosing a machine is not available here: omit machine_id")
		}
		if err := daemonchoice.Validate(ctx, r.machines, req.OwnerUserID, req.ProjectID, req.MachineID); err != nil {
			return tools.StartedRun{}, fmt.Errorf("machine %s: %w", req.MachineID, err)
		}
		daemonID = req.MachineID
	}

	spec := launch.Spec{
		OwnerUserID: req.OwnerUserID,
		OrgID:       req.OrgID,
		ProjectID:   req.ProjectID,
		Workflow:    req.Workflow,
		Presets:     req.Presets,
		DaemonID:    daemonID,
		NoMachine:   req.NoMachine,
		Params:      params,
		Messages: []launch.SeedMessage{{
			Role:    reliantv1.MessageRole_MESSAGE_ROLE_USER,
			Content: req.Message,
		}},
		Unattended:  false,
		EndUserID:   ptr.StringIfNotEmpty(req.EndUserID),
		EngineAppID: ptr.StringIfNotEmpty(req.EngineAppID),
	}
	// Never a generated title: an agent's message is an instruction to the
	// run ("Run the X workflow …"), and a title made from it says only that.
	title := req.Title
	if title == "" {
		title = launch.RunTitle(req.Workflow, req.Message, r.now())
	}
	spec.Title = &title
	// A cloud-daemon chat's first run resolves its daemon with the owner's
	// JWT. The tool runs on the worker, where there is no request to take it
	// from, so use the process's cached copy when it has one; without it the
	// run still starts and works against a local daemon.
	if jwt, ok := auth.SessionFor(ctx, req.OwnerUserID); ok {
		spec.UserJWT = jwt
	}

	payload := map[string]any{"parent_chat_id": req.ParentChatID}
	if req.EndUserRun {
		runevents.WriteEndUserMark(payload, runevents.EndUserMark{Marked: true, EndUserID: req.EndUserRunOf})
	}
	result, err := r.launcher.Launch(ctx, launch.Event{
		Kind:       core.TriggerEventKindAgentStartRun,
		DedupeKey:  req.DedupeKey,
		OccurredAt: r.now(),
		Payload:    payload,
	}, spec)
	if err != nil {
		var already *launch.AlreadyLaunchedError
		if errors.As(err, &already) && already.ChatDeleted {
			return tools.StartedRun{}, tools.ErrStartedRunDeleted
		}
		if errors.As(err, &already) && already.ChatID != "" {
			return tools.StartedRun{ChatID: already.ChatID, AlreadyStarted: true}, nil
		}
		var internal *launch.InternalError
		if errors.As(err, &internal) {
			// start_run quotes this error to the model, and the cause can
			// quote the database.
			logging.WarnContext(ctx, "agent-started run could not be launched", "parent_chat_id", req.ParentChatID, "error", err)
			return tools.StartedRun{}, svcerr.WithCause(errors.New(internal.Reason), err)
		}
		return tools.StartedRun{}, err
	}
	return tools.StartedRun{ChatID: result.Chat.ID, RunID: result.RunID}, nil
}

// PauseRun parks the run. It goes through RunService, which cancels in-flight
// tool calls before the pause lands.
func (r *Runs) PauseRun(ctx context.Context, userID, chatID string) error {
	if r.api == nil {
		return errors.New("no run service is configured")
	}
	_, err := r.api.PauseRun(asOwner(ctx, userID), connect.NewRequest(&reliantv1.PauseRunRequest{RunId: chatID}))
	return err
}

// ResumeRun continues a paused or interrupted run.
func (r *Runs) ResumeRun(ctx context.Context, userID, chatID string) (tools.RunResumeResult, error) {
	if r.api == nil {
		return tools.RunResumeResult{}, errors.New("no run service is configured")
	}
	// ResumeRun is the human's Resume. The mark on the context says a run asked
	// instead, for the one thing that differs: who a run that is just ending
	// goes on as (handlers/chat resumeWholeChat).
	resp, err := r.api.ResumeRun(capacitywake.WithResumeByRun(asOwner(ctx, userID)), connect.NewRequest(&reliantv1.ResumeRunRequest{RunId: chatID}))
	if err != nil {
		return tools.RunResumeResult{}, err
	}
	return tools.RunResumeResult{Resumed: resp.Msg.Success, Detail: resp.Msg.Message}, nil
}

// CancelRun hard-stops the run.
func (r *Runs) CancelRun(ctx context.Context, userID, chatID string) error {
	if r.api == nil {
		return errors.New("no run service is configured")
	}
	_, err := r.api.CancelRun(asOwner(ctx, userID), connect.NewRequest(&reliantv1.CancelRunRequest{RunId: chatID}))
	return err
}

// DeliverToRun saves a message for a live run and wakes it, with
// RunService.SignalRun's semantics: only a live run receives anything, and a
// run that is not live reports Delivered=false rather than being started.
// thread names the run's thread the message is for; "" lets the run choose
// the thread its one running agent reads. A live run with no agent running
// reports Delivered=false with NotDeliveredReason; one with several running
// in parallel and no thread named is an error that lists them.
func (r *Runs) DeliverToRun(ctx context.Context, userID, chatID, thread, message string, from tools.RunSender) (tools.RunDelivery, error) {
	if r.api == nil {
		return tools.RunDelivery{}, errors.New("no run service is configured")
	}
	// SignalRun is the human's send path. The origin on the context makes the
	// message the sending run's wherever that path saves, queues or acts on it
	// (handlers/chat chat_send_from_run.go); a context value, not a request
	// field, so no client can claim to be a run.
	ctx = db.WithMessageOrigin(asOwner(ctx, userID), db.MessageOrigin{
		ThreadID: from.ThreadID,
		Kind:     core.AgentMessageKindRunMessage,
		Subject:  from.Subject,
	})
	resp, err := r.api.SignalRun(ctx, connect.NewRequest(&reliantv1.SignalRunRequest{
		RunId:  chatID,
		Thread: thread,
		Messages: []*reliantv1.InputMessage{{
			Role:    reliantv1.MessageRole_MESSAGE_ROLE_USER,
			Content: message,
		}},
	}))
	if err != nil {
		return tools.RunDelivery{}, err
	}
	delivery := tools.RunDelivery{Delivered: resp.Msg.Delivered}
	if !resp.Msg.Delivered {
		// The field, else the header: a server older than the field sends
		// only the header.
		delivery.NotDeliveredReason = resp.Msg.NotDeliveredReason
		if delivery.NotDeliveredReason == "" {
			delivery.NotDeliveredReason = resp.Header().Get(errreason.NotDeliveredHeader)
		}
	}
	if len(resp.Msg.MessageIds) > 0 {
		delivery.MessageID = resp.Msg.MessageIds[0]
	}
	if delivery.Delivered && r.stopped != nil {
		stopped, err := r.stopped.ListStoppedSpawnAgents(ctx, chatID)
		if err != nil {
			// The message is delivered; only this part of the receipt is not.
			logging.WarnContext(ctx, "Could not read a messaged run's stopped sub-agents", "chatID", chatID, "error", err)
		}
		delivery.StoppedSubAgents = len(stopped)
	}
	return delivery, nil
}

// toParams converts a tool call's JSON inputs to the launcher's param values.
func toParams(inputs map[string]any) (map[string]*structpb.Value, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	params := make(map[string]*structpb.Value, len(inputs))
	for name, value := range inputs {
		converted, err := structpb.NewValue(value)
		if err != nil {
			return nil, fmt.Errorf("%q: %w", name, err)
		}
		params[name] = converted
	}
	return params, nil
}
