// Copyright (c) 2025 Reliant Labs

// Package projectpurge deletes a project with a restore window (control-plane
// docs/design/unified-shell-and-projects.md §11.3, D18): scheduling hides the
// project and pauses its triggers, a restore undoes that until the purge
// begins, and a purge claims the project and runs its batches. The caller
// decides who may (authz.ProjectDelete); this records and executes it, over
// the store's project_schedule queries (internal/store/project_schedule.go).
// Handlers that held *db.Repo got these from its project_schedule methods.
package projectpurge

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Lease is how long a purge's claim holds a project without being renewed: the
// purge worker takes a project again only once its claim is older than this, so
// a purge that died part way (a replica that crashed) is resumed after it. A
// running purge renews its claim between batches (renewals), however long it
// takes; one transaction must fit in a lease.
const Lease = time.Hour

// renewals is how many times a purge renews its claim in a lease: every 5
// minutes in an hour. It learns of a claim it lost as often.
const renewals = 12

// EndGrace is how long past its deletion date a project waits for runs still
// executing their completion code. After it they are terminated, so that a
// finally handler that hangs does not hold up the deletion.
const EndGrace = 24 * time.Hour

// Result is what one pass of PurgeDueProjects did.
type Result struct {
	// Purged is how many projects it deleted; Failed how many it could not
	// (each is taken again once its claim's lease runs out, or at the next pass
	// if only its runs had not ended). One it lost to another purge is neither.
	Purged, Failed int
	// OrphansSwept is how many rows naming a gone project it removed.
	OrphansSwept int64
}

// Runs ends the runs of a project's chats before their rows go. *runs.Service
// satisfies it.
type Runs interface {
	// EndForDelete ends a chat's run and reports whether it was open. An error
	// is a run not known to have closed: core.ErrRunStillEnding for one that is
	// still executing its completion code.
	EndForDelete(ctx context.Context, chatID, workflowID string) (bool, error)
	// TerminateForDelete ends a run at once, its completion code included. An
	// error is a run not known to have closed.
	TerminateForDelete(ctx context.Context, workflowID string) error
}

// Service schedules, restores and purges projects.
type Service interface {
	// ScheduleProjectDeletion hides the project until deleteAfter, when the
	// purge worker deletes it, and pauses its enabled triggers, in one
	// transaction. A project already scheduled keeps its first date. The
	// returned trigger ids are the ones paused, whose schedules the caller
	// converges. decided is the project the caller's authority was decided
	// on; a project that moved org (or changed owner) since is
	// store.ErrOrgChanged, and nothing is written.
	ScheduleProjectDeletion(ctx context.Context, id, by string, deleteAfter time.Time, decided core.ProjectDecision) (core.ProjectDeletion, error)
	// RestoreProject cancels the project's scheduled deletion and turns back
	// on the triggers it paused, returning their ids. A project not scheduled
	// is a no-op; one whose purge began is core.ErrProjectPurgeStarted; one
	// that moved org since decided is store.ErrOrgChanged.
	RestoreProject(ctx context.Context, id string, decided core.ProjectDecision) ([]string, error)
	// ClaimProjectPurgeNow claims decided's owner's project for an immediate
	// purge, scheduled or not: under the owner's org lock and only while the
	// project is still decided's owner's and in decided's org (else
	// store.ErrOrgChanged). From the claim on the project is hidden, can no
	// longer be restored, and is due: PurgeClaimedProject runs its batches
	// with the claim returned. A purge of it already running stops at its
	// next renewal. A project that is missing or another user's is
	// core.ErrProjectNotFound.
	ClaimProjectPurgeNow(ctx context.Context, id string, decided core.ProjectDecision) (core.ProjectPurgeClaim, error)
	// PurgeClaimedProject runs the batches of a purge ClaimProjectPurgeNow
	// claimed: it ends the runs still open in the project, then deletes its
	// rows. It returns the ids of the triggers it deleted, whose schedules
	// the caller removes. A failure, a run it could not end included, leaves
	// the project hidden and its claim released, for the purge worker to
	// resume at its next pass; one that could not release it (the process
	// died) is resumed once the claim is older than Lease.
	// core.ErrProjectPurgeClaimLost is a purge another took over.
	PurgeClaimedProject(ctx context.Context, claim core.ProjectPurgeClaim) ([]string, error)
	// ListDeletedProjects lists the scheduled, restorable projects userID
	// owns or deleted, in org (nil: every org); includePurging adds userID's
	// own projects whose purge has begun.
	ListDeletedProjects(ctx context.Context, userID string, org *core.OrgScope, includePurging bool) ([]*core.Project, error)
	// PurgeDueProjects is one pass of the purge worker begun at now: it purges
	// up to limit projects whose scheduled deletion is due, each claimed for
	// lease first and held while its purge runs, its open runs ended before its
	// rows go, then sweeps up to limit rows per table that name a project that
	// is gone. A project that fails is logged and left for a later pass;
	// the error is only a pass that could not list what is due.
	PurgeDueProjects(ctx context.Context, now time.Time, lease time.Duration, limit int) (Result, error)
}

// Deps are the service's collaborators.
type Deps struct {
	DB orm.Context
	// Runs ends the project's open runs. Without it a purge of a project that
	// has any fails and deletes nothing.
	// forge:optional-dep
	Runs Runs
	// Now is the clock; New sets time.Now when it is nil.
	// forge:optional-dep
	Now func() time.Time
}

// New builds the service over deps.
func New(deps Deps) Service {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	return &service{db: deps.DB, runs: deps.Runs, now: deps.Now}
}
