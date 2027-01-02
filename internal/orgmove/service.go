// yours: scaffolded once, never touched again — forge will not overwrite this file
// Service implementation; canonical pattern in `forge agent skill load service-layer`.
package orgmove

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// Deps holds dependencies for the orgmove package.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config
	// Store is the move ledger and reliant's transaction.
	Store Store
	// ControlPlane is control-plane's half of the move.
	ControlPlane ControlPlane
	// Projects names the moved project in the audit record.
	Projects Projects
	// Announcer tells the owner's clients, in the commit's transaction.
	Announcer Announcer
	// Triggers turns the triggers the move paused back on.
	Triggers Triggers
	// Members counts the target org's live members, which re-stamp the moved
	// triggers' unattended funding. Nil: the count is unknown (any).
	Members Members
}

// Details a move ends aborted with (project_org_moves.detail), beyond
// control-plane's refusal reasons, which are recorded as it gives them.
const (
	// DetailProjectBusy: work started in the project before the commit.
	DetailProjectBusy = "project_busy"
	// DetailOrgChanged: the project is no longer in the move's source org.
	DetailOrgChanged = "org_changed"
	// DetailProjectGone: the project was deleted.
	DetailProjectGone = "project_gone"
	// DetailTargetHasProject: the owner already has a project at the same
	// path, or of the same repository, in the target org (projects are
	// unique per org, user and path or repository).
	DetailTargetHasProject = "target_has_project"
	// DetailPipelineEnrolled: a repository of the project is enrolled in
	// the pipeline with a mode other than off; unenroll first (G1).
	DetailPipelineEnrolled = core.ReasonProjectPipelineEnrolled
	// DetailOwnsHostedApp: the project owns a hosted app, which cannot
	// move with it.
	DetailOwnsHostedApp = core.ReasonProjectOwnsHostedApp
	// DetailOtherOwners: the project has a second owner, who would lose it.
	DetailOtherOwners = core.ReasonProjectHasOtherOwners
	// DetailControlPlaneUnavailable: this deployment's control plane cannot
	// take a move (no service, or no identity to call it with).
	DetailControlPlaneUnavailable = "control_plane_unavailable"
)

type service struct {
	deps Deps
}

// New creates a new orgmove service instance.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.Store == nil || deps.ControlPlane == nil || deps.Triggers == nil || deps.Projects == nil || deps.Announcer == nil {
		return nil, fmt.Errorf("orgmove: Store, ControlPlane, Projects, Announcer and Triggers are required")
	}
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	return &service{deps: deps}, nil
}

func step(m *core.ProjectOrgMove) controlplane.ProjectOrgMoveStep {
	return controlplane.ProjectOrgMoveStep{MoveID: m.ID, ProjectID: m.ProjectID, FromOrgID: m.FromOrgID, ToOrgID: m.ToOrgID}
}

// refusal is control-plane's permanent answer, and the detail to record for
// it; ok false for an outage, which is retried.
func refusal(err error) (string, bool) {
	if errors.Is(err, controlplane.ErrProjectOrgMoveUnsupported) {
		return DetailControlPlaneUnavailable, true
	}
	var refused *controlplane.ProjectOrgMoveError
	if errors.As(err, &refused) && refused.Permanent() {
		if refused.Reason != "" {
			return refused.Reason, true
		}
		return refused.Code, true
	}
	return "", false
}

func (s *service) Prepare(ctx context.Context, moveID string) (Outcome, error) {
	m, err := s.deps.Store.GetProjectOrgMove(ctx, moveID)
	if err != nil {
		return Outcome{}, err
	}
	switch m.State {
	case core.ProjectOrgMoveStatePreparing:
	case core.ProjectOrgMoveStateAborting, core.ProjectOrgMoveStateAborted:
		return Outcome{Abort: true, Detail: m.Detail}, nil
	default: // prepared, or further along: a repeated step
		return Outcome{}, nil
	}
	revoked, err := s.deps.ControlPlane.PrepareProjectOrgMove(ctx, step(m), m.ActorUserID)
	if err != nil {
		if detail, ok := refusal(err); ok {
			return Outcome{Abort: true, Detail: detail}, nil
		}
		return Outcome{}, fmt.Errorf("prepare the move at control-plane: %w", err)
	}
	counts := m.Counts
	counts.SecretEntriesRevoked = revoked
	if _, err := s.deps.Store.TransitionProjectOrgMove(ctx, moveID,
		[]core.ProjectOrgMoveState{core.ProjectOrgMoveStatePreparing}, core.ProjectOrgMoveStatePrepared, "", &counts); err != nil {
		if errors.Is(err, core.ErrProjectOrgMoveState) {
			return s.Prepare(ctx, moveID) // another attempt advanced it; decide on where it is
		}
		return Outcome{}, err
	}
	return Outcome{}, nil
}

func (s *service) Commit(ctx context.Context, moveID string) (Outcome, error) {
	commit := core.ProjectOrgMoveCommit{MoveID: moveID}
	if s.deps.Members != nil {
		// The moved triggers are re-stamped from the target org's shape
		// (org-provider-accounts §11.3), asked as the project's owner, before
		// the transaction: a failed read is retried, never stamped as "any".
		m, err := s.deps.Store.GetProjectOrgMove(ctx, moveID)
		if err != nil {
			return Outcome{}, err
		}
		n, known, err := s.deps.Members.LiveMembersFresh(ctx, m.OwnerUserID, m.ToOrgID)
		if err != nil {
			return Outcome{}, fmt.Errorf("count the target org's members: %w", err)
		}
		commit.TargetLiveMembers, commit.TargetLiveMembersKnown = n, known
	}
	res, err := s.deps.Store.CommitProjectOrgMove(ctx, commit, func(ctx context.Context, res *core.ProjectOrgMoveResult) error {
		return s.deps.Announcer.AnnounceProjectMoved(ctx, res.Move.OwnerUserID, res.Move.ProjectID)
	})
	switch {
	case err == nil:
		return Outcome{}, nil
	case errors.Is(err, core.ErrProjectNotQuiescent):
		detail := DetailProjectBusy
		if res != nil && res.Blockers != nil {
			b := res.Blockers
			detail = fmt.Sprintf("%s: %d chats, %d runs and %d background processes were running", DetailProjectBusy, b.ChatsTotal, b.LiveRuns, b.BackgroundProcesses)
		}
		return Outcome{Abort: true, Detail: detail}, nil
	case errors.Is(err, store.ErrOrgChanged):
		return Outcome{Abort: true, Detail: DetailOrgChanged}, nil
	case errors.Is(err, core.ErrProjectNotFound):
		return Outcome{Abort: true, Detail: DetailProjectGone}, nil
	case errors.Is(err, store.ErrOrgMoveTargetHasProject):
		return Outcome{Abort: true, Detail: DetailTargetHasProject}, nil
	case errors.Is(err, core.ErrProjectPipelineEnrolled):
		return Outcome{Abort: true, Detail: DetailPipelineEnrolled}, nil
	case errors.Is(err, core.ErrProjectOwnsHostedApp):
		return Outcome{Abort: true, Detail: DetailOwnsHostedApp}, nil
	case errors.Is(err, core.ErrProjectHasOtherOwners):
		return Outcome{Abort: true, Detail: DetailOtherOwners}, nil
	case errors.Is(err, core.ErrProjectOrgMoveState):
		m, getErr := s.deps.Store.GetProjectOrgMove(ctx, moveID)
		if getErr != nil {
			return Outcome{}, getErr
		}
		if m.State == core.ProjectOrgMoveStateAborting || m.State == core.ProjectOrgMoveStateAborted {
			return Outcome{Abort: true, Detail: m.Detail}, nil
		}
		return Outcome{}, fmt.Errorf("commit a move in state %s: %w", m.State, err)
	default:
		return Outcome{}, fmt.Errorf("commit the move: %w", err)
	}
}

func (s *service) Abort(ctx context.Context, moveID, detail string) (bool, error) {
	m, err := s.deps.Store.GetProjectOrgMove(ctx, moveID)
	if err != nil {
		return false, err
	}
	switch m.State {
	case core.ProjectOrgMoveStateAborted:
		return true, nil
	case core.ProjectOrgMoveStateMoved, core.ProjectOrgMoveStateCompleted:
		return false, nil
	case core.ProjectOrgMoveStateAborting:
		detail = m.Detail
	default:
		if m, err = s.deps.Store.TransitionProjectOrgMove(ctx, moveID,
			[]core.ProjectOrgMoveState{core.ProjectOrgMoveStatePreparing, core.ProjectOrgMoveStatePrepared},
			core.ProjectOrgMoveStateAborting, detail, nil); err != nil {
			if errors.Is(err, core.ErrProjectOrgMoveState) {
				return s.Abort(ctx, moveID, detail)
			}
			return false, err
		}
	}
	if err := s.deps.ControlPlane.AbortProjectOrgMove(ctx, step(m)); err != nil {
		reason, permanent := refusal(err)
		if !permanent {
			return false, fmt.Errorf("restore the source org's secret access: %w", err)
		}
		// Nothing more to restore: no service (Prepare revoked nothing), or
		// a refusal no retry changes, which an operator must look at.
		s.deps.Logger.ErrorContext(ctx, "control-plane refused to abort a project move; recording it aborted",
			"move_id", moveID, "reason", reason, "error", err)
	}
	if _, err := s.deps.Store.TransitionProjectOrgMove(ctx, moveID,
		[]core.ProjectOrgMoveState{core.ProjectOrgMoveStateAborting}, core.ProjectOrgMoveStateAborted, detail, nil); err != nil &&
		!errors.Is(err, core.ErrProjectOrgMoveState) {
		return false, err
	}
	return true, nil
}

// countsWire is a move's counts as control-plane records them.
func countsWire(c core.ProjectOrgMoveCounts) map[string]int64 {
	return map[string]int64{
		"chats": int64(c.Chats), "runs": int64(c.Runs), "triggers": int64(c.Triggers),
		"triggers_paused": int64(c.TriggersPaused), "shares_cleared": int64(c.SharesCleared),
		"bindings_cleared": int64(c.BindingsCleared), "secret_entries_revoked": int64(c.SecretEntriesRevoked),
	}
}

func (s *service) Record(ctx context.Context, moveID string) error {
	m, err := s.deps.Store.GetProjectOrgMove(ctx, moveID)
	if err != nil {
		return err
	}
	if m.State != core.ProjectOrgMoveStateMoved && m.State != core.ProjectOrgMoveStateCompleted {
		return nil
	}
	name := m.ProjectID
	if p, err := s.deps.Projects.GetProject(ctx, m.ProjectID); err == nil && p != nil && p.Name != "" {
		name = p.Name
	}
	if err := s.deps.ControlPlane.RecordProjectOrgMove(ctx, step(m), name, countsWire(m.Counts)); err != nil {
		reason, permanent := refusal(err)
		if !permanent {
			return fmt.Errorf("record the move at control-plane: %w", err)
		}
		// The move committed; the audit events cannot be written. Rolls
		// forward, loudly.
		s.deps.Logger.ErrorContext(ctx, "control-plane refused to record a committed project move",
			"move_id", moveID, "reason", reason, "error", err)
	}
	return nil
}

func (s *service) ResumeTriggers(ctx context.Context, moveID string) error {
	m, err := s.deps.Store.GetProjectOrgMove(ctx, moveID)
	if err != nil {
		return err
	}
	if m.State != core.ProjectOrgMoveStateMoved {
		return nil
	}
	paused, err := s.deps.Store.ListProjectTriggersPausedBy(ctx, m.ProjectID, core.TriggerPausedOrgMove)
	if err != nil {
		return err
	}
	// Every trigger is tried, so one outage does not hold the others paused;
	// an error keeps the move "moved" and the step is retried, reading the
	// triggers again. A trigger that stays paused for its owner to fix is not
	// an error.
	var retry []error
	for _, t := range paused {
		resumed, why, err := s.deps.Triggers.ResumeAfterOrgMove(ctx, t)
		switch {
		case err != nil:
			retry = append(retry, fmt.Errorf("trigger %s: %w", t.ID, err))
		case !resumed:
			s.deps.Logger.InfoContext(ctx, "a moved trigger stays paused", "move_id", moveID, "trigger_id", t.ID, "why", why)
		}
	}
	// What this move turned back on, this attempt or an earlier one, from the
	// triggers' history: each converges its schedule (again, harmlessly, on a
	// retry), and the count is the history's, not this attempt's.
	resumed, err := s.deps.Store.ListProjectTriggersResumedSince(ctx, m.ProjectID, m.CreatedAt)
	if err != nil {
		return err
	}
	for _, t := range resumed {
		if err := s.deps.Triggers.SyncAfterOrgMove(ctx, t); err != nil {
			retry = append(retry, fmt.Errorf("trigger %s: %w", t.ID, err))
		}
	}
	if len(retry) > 0 {
		return fmt.Errorf("turn the moved triggers back on: %w", errors.Join(retry...))
	}
	// What stays paused: those that did not check out, and those whose
	// binding to the source org's connection the commit cleared.
	stayed := 0
	for _, reason := range []string{core.TriggerPausedOrgMove, core.TriggerPausedOrgMoveSetup} {
		left, err := s.deps.Store.ListProjectTriggersPausedBy(ctx, m.ProjectID, reason)
		if err != nil {
			return err
		}
		stayed += len(left)
	}
	counts := m.Counts
	counts.TriggersReenabled = len(resumed)
	detail := ""
	if stayed > 0 {
		detail = fmt.Sprintf("%d triggers stay paused until they are set up in the target organization", stayed)
	}
	if _, err := s.deps.Store.TransitionProjectOrgMove(ctx, moveID,
		[]core.ProjectOrgMoveState{core.ProjectOrgMoveStateMoved}, core.ProjectOrgMoveStateCompleted, detail, &counts); err != nil &&
		!errors.Is(err, core.ErrProjectOrgMoveState) {
		return err
	}
	return nil
}
