package run

import (
	"context"
	"errors"

	"github.com/reliant-labs/reliant/internal/launch"

	"github.com/reliant-labs/reliant/internal/authz"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
<<<<<<< HEAD
	"github.com/reliant-labs/reliant/internal/runstart"
	"google.golang.org/protobuf/proto"
=======
	"github.com/reliant-labs/reliant/internal/runlimit"
	"github.com/reliant-labs/reliant/internal/runstart"
>>>>>>> origin/main
)

// errRunNotReadBack is a run StartRun started but cannot read back: the start
// succeeded, so whatever the read hit is a server fault, never the caller's
// NotFound.
var errRunNotReadBack = svcerr.Internal("run was started but could not be read back")

// StartRun starts a workflow execution.
//
// Two paths, and which one runs depends only on whether a session was supplied:
//
//   - With a session, this is "run this workflow in that conversation", which is
//     what SendMessage does when the session has no live run.
//   - Without one, a session is created to host the run. That is a CONCESSION TO
//     TODAY'S SCHEMA, not the intended design: `workflows.chat_id` is NOT NULL,
//     so a run must belong to something. When the run container lands (see
//     research/ENGINE_SPLIT_PLAN.md) this branch stops creating a session and
//     the headless run becomes genuinely chatless.
//
// The message requirement is already gone at this layer: a caller may start a
// run with no messages at all, which StartChat and SendMessage both reject.
func (s *Service) StartRun(
	ctx context.Context,
	req *connect.Request[reliantv1.StartRunRequest],
) (*connect.Response[reliantv1.StartRunResponse], error) {
	userID := auth.MustGetUserID(ctx)

	if req.Msg.Workflow == "" {
		return nil, svcerr.InvalidArgument("workflow is required")
	}

	if req.Msg.IdempotencyKey != nil {
<<<<<<< HEAD
		return s.startIdempotent(ctx, userID, req.Msg, runstart.Options{})
	}
	return s.start(ctx, userID, req.Msg, runstart.Options{}, "", func(string) {})
}

// Start is StartRun for an in-process caller: reliant.engine.v1's
// EngineRunService.StartRun delegates here, so a run started through either
// API is started by the same code, with the same idempotency keys
// (internal/runstart) and the same ownership. NoMachine and DaemonID apply to
// a headless start only (no session_id).
func (s *Service) Start(ctx context.Context, msg *reliantv1.StartRunRequest, opts runstart.Options) (*reliantv1.Run, error) {
	userID := auth.MustGetUserID(ctx)
	if msg.GetWorkflow() == "" {
		return nil, svcerr.InvalidArgument("workflow is required")
	}
	if opts.NoMachine && opts.DaemonID != "" {
		return nil, svcerr.InvalidArgument("no_machine and daemon_id are mutually exclusive")
	}
	if msg.GetSessionId() != "" && (opts.NoMachine || opts.DaemonID != "") {
		return nil, svcerr.InvalidArgument("compute applies to a headless run only, not one in a session")
	}
	if msg.GetSessionId() != "" && opts.EndUserID != "" {
		return nil, svcerr.InvalidArgument("an end user is attributed to a headless run only, not one in a session")
	}
	if msg.GetSessionId() != "" && (opts.ProjectID != "" || opts.CatalogPin != "" || opts.EngineAppID != "") {
		return nil, svcerr.InvalidArgument("a project, published version or Engine app applies to a headless run only, not one in a session")
	}
	var (
		resp *connect.Response[reliantv1.StartRunResponse]
		err  error
	)
	if msg.IdempotencyKey != nil {
		resp, err = s.startIdempotent(ctx, userID, msg, opts)
	} else {
		resp, err = s.start(ctx, userID, msg, opts, "", func(string) {})
	}
	if err != nil {
		return nil, err
	}
	return resp.Msg.GetRun(), nil
}

// start runs whichever path the request takes, once opts.Admit (if any)
// admits it. clientMessageID, when set, is
// the client_message_id the start is delegated with; started is called with
// the run's id as soon as it is known, before the run is read back.
=======
		return s.startIdempotent(ctx, userID, req.Msg)
	}
	return s.start(ctx, userID, req.Msg, "", func(string) {})
}

// start runs whichever path the request takes. clientMessageID, when set, is
// the client_message_id the start is delegated with; started is called with
// the run's id as soon as it is known, before the run is read back.
//
// A service account's start is admitted by its run-start limits first
// (internal/runlimit): over one it is refused before anything is delegated.
// An admitted start binds its admission to the run it made, and gives it back
// when it failed before it delegated.
>>>>>>> origin/main
func (s *Service) start(
	ctx context.Context,
	userID string,
	msg *reliantv1.StartRunRequest,
<<<<<<< HEAD
	opts runstart.Options,
=======
>>>>>>> origin/main
	clientMessageID string,
	started func(runID string),
	delegating ...func(),
) (*connect.Response[reliantv1.StartRunResponse], error) {
<<<<<<< HEAD
	// A new start, never a replay (startIdempotent replays before it gets
	// here): the caller's admission decides it before anything is created.
	if opts.Admit != nil {
		if err := opts.Admit(ctx); err != nil {
			return nil, err
		}
	}
	if msg.SessionId != "" {
		return s.startInSession(ctx, userID, msg, clientMessageID, started, delegating...)
	}
	return s.startWithNewSession(ctx, userID, msg, opts, clientMessageID, started, delegating...)
=======
	admission, err := s.admitStart(ctx)
	if err != nil {
		return nil, err
	}
	bound := func(runID string) {
		if err := admission.Bind(ctx, runID); err != nil {
			s.deps.Logger.WarnContext(ctx, "failed to bind a service account's run start to its run", "run_id", runID, "error", err)
		}
		started(runID)
	}
	delegated := false
	notify := append(append([]func(){}, delegating...), func() { delegated = true })

	var resp *connect.Response[reliantv1.StartRunResponse]
	if msg.SessionId != "" {
		resp, err = s.startInSession(ctx, userID, msg, clientMessageID, bound, notify...)
	} else {
		resp, err = s.startWithNewSession(ctx, userID, msg, clientMessageID, bound, notify...)
	}
	// As with the idempotency key: only a failure before delegation proves
	// no run was started.
	if err != nil && !delegated {
		if relErr := admission.Release(ctx); relErr != nil {
			s.deps.Logger.WarnContext(ctx, "failed to release the run-start admission of a failed start", "error", relErr)
		}
	}
	return resp, err
}

// admitStart admits a start by its caller's run-start limits. Only a service
// account is limited; a server with no limiter refuses one rather than start
// it unlimited.
func (s *Service) admitStart(ctx context.Context) (*runlimit.Admission, error) {
	if s.deps.StartLimits == nil {
		if auth.IsServiceAccount(ctx) {
			return nil, svcerr.Unimplemented("run starts by a service account are not supported by this server")
		}
		return nil, nil
	}
	return s.deps.StartLimits.Admit(ctx)
>>>>>>> origin/main
}

// startIdempotent is a start the caller named with an idempotency_key
// (internal/runstart). The key decides first: a key bound to a run by the same
// request replays that run as it is now, one held by a different request or
// by a start still in flight is refused, and otherwise this call starts the
// run, delegating with the client_message_id the key's generation derives,
// and binds the key to it.
func (s *Service) startIdempotent(
	ctx context.Context,
	userID string,
	msg *reliantv1.StartRunRequest,
<<<<<<< HEAD
	opts runstart.Options,
=======
>>>>>>> origin/main
) (*connect.Response[reliantv1.StartRunResponse], error) {
	key := msg.GetIdempotencyKey()
	if key == "" {
		return nil, svcerr.InvalidArgument("idempotency_key must not be empty")
	}
	if s.deps.StartKeys == nil {
		// Never start it unkeyed: the caller asked for a promise.
		return nil, svcerr.Unimplemented("idempotency_key is not supported by this server")
	}
<<<<<<< HEAD
	var keyed proto.Message = msg
	if opts.Keyed != nil {
		keyed = opts.Keyed
	}
	claim, err := s.deps.StartKeys.Claim(ctx, userID, key, keyed)
=======
	claim, err := s.deps.StartKeys.Claim(ctx, userID, key, msg)
>>>>>>> origin/main
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to claim the idempotency key"))
	}
	switch claim.Outcome {
	case runstart.Replay:
		run, _, err := s.runOwnedBy(ctx, userID, claim.RunID)
		if err != nil {
			return nil, err
		}
		return connect.NewResponse(&reliantv1.StartRunResponse{Run: runToProto(run)}), nil
	case runstart.Conflict:
		return nil, runstart.ReusedError(claim.RunID)
	case runstart.InFlight:
		return nil, runstart.InFlightError()
	case runstart.Proceed:
	default:
		return nil, svcerr.Internal("failed to claim the idempotency key")
	}

	// The key's writes outlive the caller: a start whose caller went away
	// still started a run, or failed to, and its retry must see which.
	keyCtx := context.WithoutCancel(ctx)
<<<<<<< HEAD
	started := func(id string) {
=======
	accepted := false
	started := func(id string) {
		accepted = true
>>>>>>> origin/main
		// A failed write leaves the key leased: once the lease runs out, a
		// retry re-takes it under the same generation and the start's own
		// dedupe on the derived client_message_id answers with this run.
		if err := s.deps.StartKeys.Complete(keyCtx, userID, key, claim.Generation, id); err != nil {
			s.deps.Logger.WarnContext(ctx, "failed to bind the idempotency key to its run", "run_id", id, "error", err)
		}
	}
	delegated := false
<<<<<<< HEAD
	resp, err := s.start(ctx, userID, msg, opts, claim.ClientMessageID, started, func() { delegated = true })
	// Only local pre-delegation failures prove no start was accepted. Any
	// delegated error is uncertain and must retain the generation for recovery.
	if err != nil && !delegated {
=======
	resp, err := s.start(ctx, userID, msg, claim.ClientMessageID, started, func() { delegated = true })
	// Local failures and delegated validation refusals prove only this attempt
	// did not start. A recovery inherits uncertainty from the earlier attempt.
	var validation *launch.ValidationError
	refused := errors.As(err, &validation) || svcerr.Code(err) == connect.CodeInvalidArgument
	if err != nil && !claim.Recovering && !accepted && (!delegated || refused) {
>>>>>>> origin/main
		if relErr := s.deps.StartKeys.Release(keyCtx, userID, key, claim.Generation); relErr != nil {
			s.deps.Logger.WarnContext(ctx, "failed to release the idempotency key of a failed start", "error", relErr)
		}
	}
	return resp, err
}

// startInSession runs a workflow inside an existing session.
func (s *Service) startInSession(
	ctx context.Context,
	userID string,
	msg *reliantv1.StartRunRequest,
	clientMessageID string,
	started func(runID string),
	delegating ...func(),
) (*connect.Response[reliantv1.StartRunResponse], error) {
	chat, err := s.deps.ChatViews.GetChat(ctx, msg.SessionId)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to get session"))
	}
	if !authz.CanOwnChat(ctx, userID, chat) {
		return nil, svcerr.NotFound("session")
	}

	// A session that has never started (a branch) is started, not continued:
	// SendMessage rejects it.
	if chat.RootStatus.State == core.WorkflowStatePending {
		start := &reliantv1.StartChatRequest{
			ChatId:          &msg.SessionId,
			Workflow:        msg.Workflow,
			Messages:        msg.Messages,
			WorkflowParams:  msg.Inputs,
			SelectedPresets: msg.Presets,
		}
		if msg.Mode != "" {
			start.Mode = &msg.Mode
		}
		if clientMessageID != "" && len(msg.Messages) > 0 {
			start.ClientMessageId = &clientMessageID
		}
		for _, notify := range delegating {
			notify()
		}
		resp, err := s.deps.Chats.StartChat(ctx, connect.NewRequest(start))
		if err != nil {
			return nil, err
		}
		return s.respondWithRun(ctx, resp.Msg.WorkflowId, started)
	}

	send := &reliantv1.SendMessageRequest{
		ChatId:          msg.SessionId,
		Messages:        msg.Messages,
		WorkflowParams:  msg.Inputs,
		SelectedPresets: msg.Presets,
	}
	if msg.Mode != "" {
		send.Mode = &msg.Mode
	}
	if clientMessageID != "" && len(msg.Messages) > 0 {
		send.ClientMessageId = &clientMessageID
	}

	for _, notify := range delegating {
		notify()
	}
	resp, err := s.deps.Chats.SendMessage(ctx, connect.NewRequest(send))
	if err != nil {
		return nil, err
	}
	// The receipt identifies this send's run, even if a later send has
	// already advanced the session by the time we read the workflow.
	return s.respondWithRun(ctx, resp.Msg.WorkflowId, started)
}

// startWithNewSession creates a session to host a run.
//
// The project requirement is the honest edge of this API today. StartChat
// demands a project_id, so a caller who supplies none gets their default
// project rather than a failure — which keeps the headless path usable now and
// is exactly the coupling the run-container work removes.
func (s *Service) startWithNewSession(
	ctx context.Context,
	userID string,
	msg *reliantv1.StartRunRequest,
<<<<<<< HEAD
	opts runstart.Options,
=======
>>>>>>> origin/main
	clientMessageID string,
	started func(runID string),
	delegating ...func(),
) (*connect.Response[reliantv1.StartRunResponse], error) {
	// A caller that names the project (reliant.engine.v1's StartRun) hosts
	// the run there; StartChat decides whether the caller may.
	projectID := opts.ProjectID
	if projectID == "" {
		var err error
		if projectID, err = s.defaultProjectID(ctx, userID); err != nil {
			return nil, err
		}
	}

	create := &reliantv1.StartChatRequest{
		ProjectId:       projectID,
		Workflow:        msg.Workflow,
		Messages:        msg.Messages,
		WorkflowParams:  msg.Inputs,
		SelectedPresets: msg.Presets,
	}
	if msg.Mode != "" {
		create.Mode = &msg.Mode
	}
	if clientMessageID != "" && len(msg.Messages) > 0 {
		create.ClientMessageId = &clientMessageID
	}
<<<<<<< HEAD
	if opts.NoMachine {
		create.NoMachine = proto.Bool(true)
	}
	if opts.DaemonID != "" {
		create.DaemonId = &opts.DaemonID
	}

	// The end user rides the context, never the request: StartChatRequest is
	// public, and only an in-process caller that resolved the end user in its
	// own org may attribute a chat to one (runstart.WithEndUser).
	if opts.EndUserID != "" {
		ctx = runstart.WithEndUser(ctx, opts.EndUserID)
	}
	// The published version and the Engine app ride the context the same
	// way, for the same reason.
	ctx = runstart.WithCatalogPin(ctx, opts.CatalogPin)
	ctx = runstart.WithEngineApp(ctx, opts.EngineAppID)
=======

>>>>>>> origin/main
	for _, notify := range delegating {
		notify()
	}
	resp, err := s.deps.Chats.StartChat(ctx, connect.NewRequest(create))
	if err != nil {
		return nil, err
	}
	if resp.Msg.WorkflowId == "" {
		return nil, errRunNotReadBack
	}
	started(resp.Msg.WorkflowId)

	run, err := s.deps.Workflows.LoadWorkflow(ctx, resp.Msg.WorkflowId)
	if err != nil || run == nil {
		return nil, svcerr.WithCause(errRunNotReadBack, err)
	}
	return connect.NewResponse(&reliantv1.StartRunResponse{Run: runToProto(run)}), nil
}

// defaultProjectID resolves the project a headless run is hosted in.
//
// Most-recently-active wins. The choice barely matters and is deliberately not
// configurable, because it exists only to satisfy `chats.project_id NOT NULL`
// — a headless run does not belong to a project in any meaningful sense, and
// giving callers a knob here would make a temporary coupling look intentional.
// The branch disappears with the run container.
//
// Only a project the caller may still run work in hosts it: not one of an org
// they have left, nor of a credential's other org.
func (s *Service) defaultProjectID(ctx context.Context, userID string) (string, error) {
	projects, err := s.deps.Repo.ListProjects(ctx, db.ProjectFilters{UserID: userID, Limit: defaultProjectScan})
	if err != nil {
		return "", svcerr.WrapOr(err, svcerr.Internal("failed to list projects"))
	}
	for _, p := range projects {
		if authz.CanWriteProject(ctx, userID, p) {
			return p.ID, nil
		}
	}
	return "", svcerr.FailedPrecondition("no project available to host the run; supply session_id or create a project first")
}

// defaultProjectScan bounds how many of the caller's most recently active
// projects defaultProjectID reads to find one it may host a run in.
const defaultProjectScan = 200

// respondWithRun binds the delegated receipt before reading the run.
func (s *Service) respondWithRun(
	ctx context.Context,
	runID string,
	started func(runID string),
) (*connect.Response[reliantv1.StartRunResponse], error) {
	if runID == "" {
		return nil, errRunNotReadBack
	}
	started(runID)
	run, err := s.deps.Workflows.LoadWorkflow(ctx, runID)
	if err != nil || run == nil {
		return nil, svcerr.WithCause(errRunNotReadBack, err)
	}
	return connect.NewResponse(&reliantv1.StartRunResponse{Run: runToProto(run)}), nil
}
