package project

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/projectpurge"
)

// PurgeProjectNow deletes a project at once and for good, scheduled for
// deletion or not: what DeleteProject did before the restore window
// (project_delete.go). Only its owner may, naming it.
//
// The request decides and claims: the claim re-checks the owner's authority
// and makes the project hidden and unrestorable before this returns, and the
// machine fan-out runs after it, so both are answered here. Ending the
// project's open runs, and then the batches that delete its rows, run after
// the response, detached from the request (startPurge): a project with large
// chats takes longer than a request may run, and a batch cut off by the
// request's deadline rolls back.
func (s *Service) PurgeProjectNow(
	ctx context.Context,
	req *connect.Request[pb.PurgeProjectNowRequest],
) (*connect.Response[pb.PurgeProjectNowResponse], error) {
	userID := auth.MustGetUserID(ctx)
	project, authority, err := s.deletableProject(ctx, userID, req.Msg.GetProjectId(), "delete")
	if err != nil {
		return nil, err
	}
	if authority != authz.ProjectDeleteOwner {
		return nil, svcerr.PermissionDenied("only the project's owner can delete it immediately; deleting it with DeleteProject purges it once its restore window ends")
	}
	if strings.TrimSpace(req.Msg.GetConfirmName()) != project.Name {
		return nil, svcerr.InvalidArgument(fmt.Sprintf("confirm_name must be the project's name, %q, to delete it immediately", project.Name))
	}
	var checkouts []*core.ProjectDaemon
	if req.Msg.GetRemoveFromMachines() {
		// Read before the purge, which takes the rows that name the
		// checkouts; removed once the claim re-checked this authority under
		// the owner's org lock.
		if checkouts, err = s.deps.Repo.ListProjectDaemonsForProject(ctx, project.ID); err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list the project's machines"))
		}
	}
	// Its apps, read before the purge takes its repos.
	appsReq, hasApps, err := s.appDeletionRequest(ctx, project, userID, fmt.Sprintf("project-purge:%s:%d", project.ID, s.now().Unix()))
	if err != nil {
		return nil, err
	}
	claim, err := s.deps.Purges.ClaimProjectPurgeNow(ctx, project.ID, project.Decision())
	if err != nil {
		if svcerr.IsNotFound(err) {
			return nil, core.ErrProjectNotFound
		}
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to delete project"))
	}
	var removals []*pb.ProjectMachineRemoval
	if req.Msg.GetRemoveFromMachines() {
		removals = s.removeFromMachines(ctx, userID, project, checkouts)
	}
	// The claim transaction recorded durable app intent before repos can
	// disappear. Inline failure leaves that intent for the retry worker.
	apps := appsKeptForCredential(ctx, appsReq.Apps)
	if hasApps && s.deps.AppDeletions != nil && apps == nil {
		results, err := s.deps.AppDeletions.PurgeNow(ctx, appsReq)
		if err != nil {
			logging.WarnContext(ctx, "[project] could not record the purge of the project's apps; they keep their grace", "project_id", project.ID, "error", err)
		}
		apps = appDeletionsToProto(results)
	}
	// Before the purge takes the links of the apps that stay.
	s.rehomeKeptApps(ctx, project.ID, userID, apps)
	s.startPurge(ctx, claim)
	return connect.NewResponse(&pb.PurgeProjectNowResponse{MachineRemovals: removals, AppDeletions: apps}), nil
}

// purgeNowBudget bounds an immediate purge's detached batches on the API
// server. A project that needs longer is the purge worker's to finish: a purge
// the budget stops releases its claim, and the worker's next pass takes it.
const purgeNowBudget = projectpurge.Lease - 10*time.Minute

// startPurge runs the purge PurgeProjectNow claimed, detached
// from the request: auth values and tracing carry over, cancellation does
// not, and purgeNowBudget bounds it. The triggers it deleted have their
// schedules converged once it finishes. A purge that fails leaves the project
// hidden, and the purge worker resumes it at its next pass, or, when a shutdown
// stopped it, once the claim's lease has passed; so a failure is only logged.
// s.purges tracks the run, for the tests to wait on.
func (s *Service) startPurge(ctx context.Context, claim core.ProjectPurgeClaim) {
	bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), purgeNowBudget)
	s.purges.Add(1)
	go func() {
		defer s.purges.Done()
		defer cancel()
		triggers, err := s.deps.Purges.PurgeClaimedProject(bg, claim)
		if errors.Is(err, core.ErrProjectPurgeClaimLost) {
			logging.WarnContext(bg, "[project] an immediate purge lost its claim and stopped; whoever holds the project now decides it",
				"project_id", claim.ProjectID, "error", err)
			return
		}
		if err != nil {
			logging.WarnContext(bg, "[project] an immediate purge stopped part way; the project stays hidden, and the purge worker finishes it",
				"project_id", claim.ProjectID, "error", err)
			return
		}
		s.convergeTriggerSchedules(bg, triggers)
		logging.InfoContext(bg, "[project] purged a project at its owner's request", "project_id", claim.ProjectID, "triggers", len(triggers))
	}()
}
