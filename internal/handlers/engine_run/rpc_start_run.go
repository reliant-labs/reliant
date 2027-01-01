package engine_run

import (
	"context"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/engineadmission"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
)

// StartRun starts a workflow for the app, through reliant.v1's RunService
// (Runs.Start), then records Engine's own half of the run (engine_runs).
//
// The idempotency key is reliant.v1's (internal/runstart), bound to THIS
// request (runstart.Options.Keyed): a retry that differs only in end_user or
// metadata is refused like any other different request. A replay records
// again, which keeps the first record: so a start whose record write failed
// is repaired by its retry.
//
// A new run is admitted first (Deps.Admission, internal/engineadmission): an
// org with no Engine rate, or a wallet that cannot cover a node execution, is
// refused with the reason before anything is created. Admission is asked
// after the caller's access and the Engine switch (admit), and only for a
// start the idempotency key has not already bound (runstart.Options.Admit):
// a replay answers with the run it started, even if the wallet has since run
// dry.
func (s *Service) StartRun(
	ctx context.Context,
	req *connect.Request[pb.StartRunRequest],
) (*connect.Response[pb.StartRunResponse], error) {
	userID, orgID, err := s.admit(ctx)
	if err != nil {
		return nil, err
	}
	if err := validate(req.Msg); err != nil {
		return nil, err
	}

	// An end-user session token never starts a run (D4), and the
	// interceptor's end-user allowlist never admits this rpc; refuse it here
	// too, so the rule does not rest on one list.
	if _, bound := auth.EndUserID(ctx); bound {
		return nil, svcerr.WithReason(svcerr.PermissionDenied(
			"an end-user session token cannot start a run; the app's backend starts it with its app key"),
			auth.ReasonEndUserSessionNotAllowed)
	}
	// end_user names the app's own id for the person the run is for. It is
	// resolved to Reliant Engine's end-user principal in the app's org
	// (created on first use) and the run's chat is attributed to it; the run,
	// and every run in that chat, inherits it (workflows_inherit_chat_org).
	// That attribution is what an end-user session token is scoped by.
	var endUserID string
	if ext := req.Msg.GetEndUser(); ext != "" {
		eu, err := s.deps.EndUsers.Resolve(ctx, orgID, ext)
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to resolve end_user"))
		}
		endUserID = eu.ID
	}
	// Resolve mutable catalog and project state only in Prepare, after
	// idempotency replay/conflict resolution. A replay must not depend on
	// whether the published workflow is still available.
	start := &reliantv1.StartRunRequest{
		Workflow:       req.Msg.GetWorkflow(),
		Inputs:         req.Msg.GetInputs(),
		IdempotencyKey: req.Msg.IdempotencyKey,
	}
	opts := runstart.Options{
		Keyed:     req.Msg,
		DaemonID:  req.Msg.GetCompute().GetDaemonId(),
		EndUserID: endUserID,
		Prepare: func(ctx context.Context, opts runstart.Options) (runstart.Options, string, error) {
			plan, err := s.planStart(ctx, userID, orgID, req.Msg)
			if err != nil {
				return opts, "", err
			}
			opts.NoMachine, opts.ProjectID, opts.CatalogPin = plan.noMachine, plan.projectID, plan.catalogPin
			return opts, plan.workflow, nil
		},
		Admit: func(ctx context.Context) error {
			if err := s.deps.Admission.Admit(ctx, orgID); err != nil {
				return svcerr.Wrap(engineadmission.ServiceError(err))
			}
			return nil
		},
	}
	// The app's own runs are attributed to it for metering; a person with
	// Engine on starts runs as themselves.
	if auth.IsServiceAccount(ctx) {
		opts.EngineAppID = userID
	}
	run, err := s.deps.Runs.Start(ctx, start, opts)
	if err != nil {
		return nil, err
	}
	if run.GetId() == "" {
		return nil, svcerr.Internal("run was started but could not be read back")
	}

	rec := store.EngineRun{
		RunID:     run.GetId(),
		UserID:    userID,
		OrgID:     orgID,
		Workflow:  req.Msg.GetWorkflow(),
		EndUser:   req.Msg.GetEndUser(),
		Metadata:  req.Msg.GetMetadata(),
		CreatedAt: time.UnixMilli(run.GetCreatedAtMs()),
	}
	if run.GetCreatedAtMs() <= 0 {
		rec.CreatedAt = time.Now()
	}
	// The run exists whether or not the caller is still waiting: record it
	// regardless.
	if err := s.deps.Records.RecordEngineRun(context.WithoutCancel(ctx), rec); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("run was started but could not be recorded; retry with the same idempotency_key"))
	}
	view := store.EngineRunView{EngineRun: rec, EndUserID: endUserID}
	return connect.NewResponse(&pb.StartRunResponse{Run: runFromV1(run, &view)}), nil
}

// startPlan is how StartRun launches a request: the workflow ref and catalog
// pin it runs, whether it runs with no machine, and the project hosting it.
type startPlan struct {
	workflow   string
	catalogPin string
	noMachine  bool
	projectID  string
}

// planStart resolves msg's workflow and where it runs.
//
// A published workflow ("name", "name@v3", "name@label") resolves in the
// app's org to the version the run is pinned to (Deps.Catalog): the run
// starts the bundle's root and every load reads that version, so a later
// publish never changes a run already started. A builtin:// ref runs the
// builtin as it is.
//
// Compute: no_machine is refused (reason no_machine) for a version that
// needs a machine; an unset compute runs a version that needs none with no
// machine, because a headless app has no machine to wake. A builtin keeps
// reliant.v1's rule (an unset compute leaves it to the workflow). A run with
// end_user has no machine, builtin or published.
//
// Project: the request's project_id when it names one (StartChat decides
// whether the caller may write it), else, for an app key, the app's hidden
// app project, created on its first run (Deps.AppProjects); a person keeps
// reliant.v1's default (their most recently active project).
func (s *Service) planStart(ctx context.Context, userID, orgID string, msg *pb.StartRunRequest) (startPlan, error) {
	// A run for an end user has no machine. Refused here, after an
	// idempotency key has had its say.
	endUser := msg.GetEndUser() != ""
	if endUser && msg.GetCompute().GetDaemonId() != "" {
		return startPlan{}, svcerr.WithReason(svcerr.FailedPrecondition(
			"a run with end_user has no machine: leave compute unset or set no_machine"),
			errreason.NoMachine)
	}
	plan := startPlan{workflow: msg.GetWorkflow(), noMachine: msg.GetCompute().GetNoMachine() || endUser}
	if !strings.HasPrefix(plan.workflow, builtinScheme) {
		resolved, err := s.deps.Catalog.Resolve(ctx, userID, "", plan.workflow)
		if err != nil {
			return startPlan{}, svcerr.WrapOr(err, svcerr.Internal("failed to resolve the workflow"))
		}
		plan.workflow, plan.catalogPin = resolved.RootRef, resolved.CatalogPin
		needsMachine := len(resolved.MachineRequirements) > 0
		switch {
		case endUser && needsMachine:
			return startPlan{}, svcerr.WithReason(svcerr.FailedPrecondition(fmt.Sprintf(
				"workflow %s@v%d needs a machine (%s), and a run with end_user has none",
				resolved.Name, resolved.Version, strings.Join(resolved.MachineRequirements, ", "))),
				errreason.NoMachine)
		case plan.noMachine && needsMachine:
			return startPlan{}, svcerr.WithReason(svcerr.FailedPrecondition(fmt.Sprintf(
				"workflow %s@v%d needs a machine (%s); start it on one of the app's machines (compute.daemon_id)",
				resolved.Name, resolved.Version, strings.Join(resolved.MachineRequirements, ", "))),
				errreason.NoMachine)
		case msg.GetCompute().GetTarget() == nil && !needsMachine:
			plan.noMachine = true
		}
	}
	if msg.ProjectId != nil {
		plan.projectID = msg.GetProjectId()
		return plan, nil
	}
	if !auth.IsServiceAccount(ctx) {
		// A person with Engine on: reliant.v1's default project.
		return plan, nil
	}
	project, err := s.deps.AppProjects.EnsureEngineAppProject(ctx, userID, orgID)
	if err != nil {
		return startPlan{}, svcerr.WrapOr(err, svcerr.Internal("failed to prepare the app's project"))
	}
	plan.projectID = project.ID
	return plan, nil
}

// builtinScheme prefixes a builtin workflow ref, which bypasses the catalog.
const builtinScheme = "builtin://"
