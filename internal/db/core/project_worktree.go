package core

import (
	"errors"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// ErrProjectNotFound is returned when no project matches the id and owner.
// Absent and not-owned are deliberately the same error. A store failure is
// never this error.
// ErrWorktreeNotFound is returned when no worktree matches the id. A store
// failure is never this error.
var ErrWorktreeNotFound = svcerr.NotFound("worktree")

// ErrWorktreeNameTaken is returned when a create or unarchive would give two
// live (unarchived) worktrees of one project the same name. Archived rows do
// not hold a name.
var ErrWorktreeNameTaken = svcerr.AlreadyExists("a live worktree already has this name")

// ErrProjectNotFound covers a missing project and one the caller may not see
// alike, so ids are not an oracle. A svcerr NotFound with its own sentence.
var ErrProjectNotFound = svcerr.WithMessage(svcerr.ErrNotFound, "project not found or access denied")

// Project represents a code repository.
//
// RemoteURL is the canonical git remote URL (e.g.
// "https://github.com/foo/bar.git") used to identify the project across
// daemons. Two clones of the same remote on different daemons collapse into
// one Project row; per-daemon checkout paths live in project_daemons. Nil for
// non-git projects, or projects whose remote has not yet been resolved.
type Project struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Path          string  `json:"path"`
	UserID        string  `json:"user_id"`
	Description   *string `json:"description,omitempty"`
	IsGitRepo     bool    `json:"is_git_repo"`
	DefaultBranch *string `json:"default_branch,omitempty"`
	RemoteURL     *string `json:"remote_url,omitempty"`
	// RemoteKey is RemoteURL reduced to the repository it names, computed by
	// the database (projects.remote_key, git_remote_key): on GitHub, GitLab
	// and Bitbucket the SSH and HTTPS forms share it; elsewhere only the same
	// server and path do. Read-only: nil when RemoteURL is unset or names no
	// server (a local path). Two of a user's projects
	// with one key are duplicates of one repository.
	RemoteKey *string `json:"remote_key,omitempty"`
	// IsForge is true when the project's repo root contains a forge.yaml.
	// Set by the project lifecycle when a clone / create happens; not lazily
	// recomputed on read. See [internal/skills/catalog/forge.go] for the
	// canonical detection check.
	IsForge bool `json:"is_forge"`
	// ForgeProjectName is forge's name for the project — the `name` key in
	// its forge.yaml — and the key the control plane files the project's
	// deploy environments under. Nil when never read (not a forge project, a
	// forge.yaml without a name, or no daemon has reported it yet). Written at
	// create from repo.discover and refreshed by ForgeService.GetTopology.
	ForgeProjectName *string `json:"forge_project_name,omitempty"`
	// OrgID is the organization (control-plane organizations.id) the
	// project belongs to, fixed at creation. nil: written before orgs, or no
	// org could be resolved; such a project is its UserID's alone, and the
	// first org-scoped list stamps it with their default org (internal/orgs).
	OrgID *string `json:"org_id,omitempty"`
	// Kind is nil for an ordinary project. ProjectKindEngineApp marks a
	// Reliant Engine app's hidden app project (projects.kind): no
	// repository, owned by the app's service account, hosting the runs it
	// starts without naming a project. No person's project list shows one
	// (store.ListProjects). Written only on insert.
	Kind       *string   `json:"kind,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	LastActive time.Time `json:"last_active"`
	// Visibility is who besides UserID may read the project; SharedAt when
	// it was shared (nil while private). Read by internal/authz only.
	Visibility Visibility `json:"visibility,omitempty"`
	SharedAt   *time.Time `json:"shared_at,omitempty"`
	// DeleteAfter is set while the project is scheduled for deletion: when
	// the purge may run. A scheduled project is hidden: internal/authz
	// treats it as absent, and every list leaves it out. DeletedBy is who
	// scheduled it; PurgeStartedAt when a purge claimed it, or last renewed
	// its claim: once set, the project cannot be restored.
	DeleteAfter    *time.Time `json:"delete_after,omitempty"`
	DeletedBy      *string    `json:"deleted_by,omitempty"`
	PurgeStartedAt *time.Time `json:"purge_started_at,omitempty"`
	// Tags are the project's key:value labels (projects.tags), normalized
	// (NormalizeProjectTags). A project group's tag rule selects by them.
	Tags []string `json:"tags,omitempty"`
	// NoCheckout marks a project with no checkout (projects.no_checkout):
	// on no machine, with a Path that names no folder. Its chats and runs
	// run with no machine; nothing makes a folder for it. Fixed at creation.
	NoCheckout bool `json:"no_checkout,omitempty"`
	// SystemGeneralChat identifies Reliant's private conversation backing project.
	SystemGeneralChat bool `json:"system_general_chat,omitempty"`
}

// ProjectDeleteWindow is how long a deleted project can be restored before
// it is purged (control-plane docs/design/unified-shell-and-projects.md D18).
const ProjectDeleteWindow = 7 * 24 * time.Hour

// TriggerPausedProjectDeleted is Trigger.PausedReason of a trigger paused
// because its project was scheduled for deletion. Restoring the project
// turns these, and only these, back on.
const TriggerPausedProjectDeleted = "project_deleted"

// ProjectDecision is the project as a caller's authority to delete, restore
// or purge it was decided on (ProjectDelete, internal/authz): its owner and
// its org.
// The write re-reads both under the owner's org lock, which a project move
// also takes, and refuses (store.ErrOrgChanged) when either changed: an admin
// of the org the project left must not act on it in the org it moved to.
type ProjectDecision struct {
	OwnerUserID string
	OrgID       *string
}

// Decision is p's ProjectDecision.
func (p *Project) Decision() ProjectDecision {
	return ProjectDecision{OwnerUserID: p.UserID, OrgID: p.OrgID}
}

// ProjectDeletion is the outcome of scheduling a project's deletion.
type ProjectDeletion struct {
	// DeleteAfter is when the purge may run: the first delete's date when
	// the project was already scheduled.
	DeleteAfter time.Time
	// AlreadyScheduled: the project was scheduled before this call, which
	// changed nothing.
	AlreadyScheduled bool
	// PausedTriggerIDs are the triggers this call paused.
	PausedTriggerIDs []string
}

// ErrProjectScheduledForDeletion refuses a write that would add to a project
// scheduled for deletion: a chat, workspace, run, or a trigger created in it,
// moved into it or turned on in it. The database refuses each of them, under
// a lock the deletion serializes with (migration
// 20261118103211_project_delete_write_admission).
var ErrProjectScheduledForDeletion = svcerr.FailedPrecondition("this project was deleted; restore it to work in it again")

// ProjectPurgeClaim is one purge's hold on a project: At, the
// purge_started_at it stamped, is what tells it from any other's.
type ProjectPurgeClaim struct {
	ProjectID string
	// OwnerUserID is the owner the purge deletes as.
	OwnerUserID string
	At          time.Time
}

// OpenRun is a run of a chat that has not ended: the chat's own, or its
// compaction.
type OpenRun struct {
	ChatID     string
	WorkflowID string
	// Historical marks an old terminal row. Account deletion checks these
	// through batched Temporal discovery, not per-row termination RPCs.
	Historical bool
}

// ErrRunStillEnding is a run that took the cancel ending it before its rows are
// deleted, and is still executing its completion code (a finally handler).
var ErrRunStillEnding = errors.New("the run is still ending")

// ErrProjectPurgeClaimLost stops a purge whose claim is no longer its own:
// another purge took the project, or it is gone, restored or another user's.
var ErrProjectPurgeClaimLost = errors.New("the purge's claim on the project is no longer its own")

// ErrProjectPurgeStarted refuses restoring a project whose purge has begun.
var ErrProjectPurgeStarted = svcerr.FailedPrecondition("this project is already being deleted, so it can no longer be restored")

// ProjectDaemon records that a daemon has a local clone of a project. A
// single Project may have rows for multiple daemons (desktop + cloud), each
// with its own checkout path. Backs the project/daemon picker.
type ProjectDaemon struct {
	ProjectID string `json:"project_id"`
	DaemonID  string `json:"daemon_id"`
	// Where the checkout lives — or WILL live, while InstallState is
	// ProjectInstallInstalling. A path here is not proof of a checkout.
	Path          string    `json:"path"`
	DefaultBranch *string   `json:"default_branch,omitempty"`
	ClonedAt      time.Time `json:"cloned_at"`
	// InstallState is how far the clone has got. Rows written before this
	// existed read as installed, which is accurate: the old flow only wrote
	// a row once a clone had completed.
	InstallState ProjectInstallState `json:"install_state"`
	// InstallError is why the clone failed; empty unless it did.
	InstallError string `json:"install_error,omitempty"`
	// InstallRequestID ties the row to a queued daemon command, so the
	// outcome notification — which carries no project id — can find it.
	InstallRequestID string `json:"install_request_id,omitempty"`
	// CloneStartedAt is when an installing clone could first run: when it
	// was queued, if its machine was connected then, else the machine's next
	// connect. Nil while it waits for a machine that has not connected since.
	// The connect reconcile's stuck-clone timeout counts from here, never
	// from ClonedAt (the queue time): a clone queued to a sleeping machine
	// only starts when the machine wakes.
	CloneStartedAt *time.Time `json:"clone_started_at,omitempty"`
	// VerifiedAt is when the machine last showed the checkout on its disk: a
	// completed clone, an attach, or a connect that found it. Nil when it
	// never has.
	VerifiedAt *time.Time `json:"verified_at,omitempty"`
}

// ProjectDaemonDetachment records that the user detached a project from a
// machine (DetachProjectFromDaemon): the folder stays on its disk, and
// nothing automatic records it there again — not the connect reconcile, the
// plain-folder heal, the checkout restore nor the machine's config watcher.
// Recording a checkout on the machine (attach, create, clone) deletes it.
type ProjectDaemonDetachment struct {
	ProjectID string `json:"project_id"`
	DaemonID  string `json:"daemon_id"`
	// Path is the checkout path the machine had when it was detached.
	Path       string    `json:"path"`
	DetachedAt time.Time `json:"detached_at"`
}

// ErrNothingToDetach is what a detach guard returns when the checkout is
// already gone (another detach got there first): the detach ends as a
// success, recording nothing.
var ErrNothingToDetach = errors.New("no checkout to detach")

// ProjectInstallState is how far a project's checkout has got on one daemon.
type ProjectInstallState string

const (
	// ProjectInstallInstalling means the clone is queued or running. A
	// daemon that is asleep or booting can hold one of these for a while.
	ProjectInstallInstalling ProjectInstallState = "installing"
	// ProjectInstallInstalled means the checkout exists.
	ProjectInstallInstalled ProjectInstallState = "installed"
	// ProjectInstallFailed means the clone ran and failed.
	ProjectInstallFailed ProjectInstallState = "failed"
)

// NestedRepoState is how far the clone of one nested repository of a
// project has got on one machine (project_daemon_repos).
type NestedRepoState string

const (
	// NestedRepoPending waits for the project root's clone to land.
	NestedRepoPending NestedRepoState = "pending"
	// NestedRepoCloning is claimed by a gateway that is cloning it.
	NestedRepoCloning NestedRepoState = "cloning"
	// NestedRepoInstalled is on the machine's disk.
	NestedRepoInstalled NestedRepoState = "installed"
	// NestedRepoFailed did not clone; Error says why.
	NestedRepoFailed NestedRepoState = "failed"
)

// Unsettled reports whether a clone of the repository is still to run or
// running.
func (s NestedRepoState) Unsettled() bool {
	return s == NestedRepoPending || s == NestedRepoCloning
}

// ProjectDaemonRepo is the clone of one nested repository of a project on
// one machine: a repository below the project root, cloned into its
// relative path once the root clone (the ProjectDaemon) has landed. The
// repository's name, path and remote are read from its Repo row.
type ProjectDaemonRepo struct {
	ProjectID string
	DaemonID  string
	RepoID    string
	// Name, RelativePath and RemoteURL are the Repo row's.
	Name           string
	RelativePath   string
	RemoteURL      string
	State          NestedRepoState
	Error          string
	StateChangedAt time.Time
	// LeaseUntil is until when the claim of the pass cloning it holds
	// (state cloning); nil otherwise.
	LeaseUntil *time.Time
}

// NestedRepoClaim is one nested repository a gateway pass claimed to clone.
type NestedRepoClaim struct {
	Repo *ProjectDaemonRepo
	// InsideFailed: a repository it sits in failed to clone. It must not be
	// cloned (its clone would create the parent's directory, and the parent
	// could never be cloned there again); the claimer settles it failed.
	InsideFailed bool
}

// CleanupMetadata tracks what became of an archived worktree's directory.
//
// DirectoryDeleted is the settled state: the daemon removed the directory (or
// found it already gone). Until then HeldReason, when set, says why the daemon
// declined to remove it on its own ("dirty", "unpushed", ...), so the storage
// inbox item can list it.
type CleanupMetadata struct {
	DirectoryDeleted bool `json:"directory_deleted"`
	BranchDeleted    bool `json:"branch_deleted"`
	// DeleteBranch asks for the branch to be deleted once the directory is
	// gone: git refuses to delete a branch that is checked out.
	DeleteBranch bool `json:"delete_branch,omitempty"`

	HeldReason string `json:"held_reason,omitempty"`
	HeldDetail string `json:"held_detail,omitempty"`
	// Cleaning is true while a user-confirmed clean-up is running for this
	// worktree. It only counts while CleaningUntil is in the future: the process
	// running it renews the deadline every minute, so one that died (a restart
	// mid-clean-up) stops counting within minutes instead of disabling Clean up
	// until the next sweep. CleaningBy names that process for diagnostics.
	Cleaning      bool       `json:"cleaning,omitempty"`
	CleaningBy    string     `json:"cleaning_by,omitempty"`
	CleaningUntil *time.Time `json:"cleaning_until,omitempty"`
	// RetireFence is set when an unarchive could not reach the machine to retire
	// that archive's fence. The sweep delivers it, and until it does the row is
	// treated as live and nothing is removed.
	RetireFence string `json:"retire_fence,omitempty"`
	// Rechecks counts consecutive checks that found the same hold; the sweep
	// backs off exponentially on it.
	Rechecks int `json:"rechecks,omitempty"`
	// Transient is the last outcome that was neither a removal nor a hold
	// (recently_active, stale): not shown to the user, but it makes the sweep
	// wait before asking again, and CheckedAt orders the queue so a row that
	// was just asked about goes behind the ones that were not.
	Transient string `json:"transient,omitempty"`
	// LockedAt is when the daemon last confirmed it holds the reliant lock on a
	// live worktree, so the sweep need not ask again for a day.
	LockedAt *time.Time `json:"locked_at,omitempty"`
	// SizeBytes is the held directory's size as last measured (a lower bound
	// for very large trees).
	SizeBytes int64 `json:"size_bytes,omitempty"`
	// SnapshotRefs are the local refs the user's work was saved to before the
	// directory was removed by a confirmed clean-up.
	SnapshotRefs []string   `json:"snapshot_refs,omitempty"`
	CheckedAt    *time.Time `json:"checked_at,omitempty"`
	// StrippedPaths and StrippedBytes record the regenerable files
	// (node_modules, build output, tool caches) the machine deleted from a
	// held directory while keeping its work; restoring it needs the install
	// or generate step run again. StrippedBytes is a lower bound, summed over
	// every pass.
	StrippedPaths []string `json:"stripped_paths,omitempty"`
	StrippedBytes int64    `json:"stripped_bytes,omitempty"`
	// LandedAt is when the daemon first reported a live worktree's work
	// landed (merged into its base branch, nothing else in it); cleared when
	// a later check finds new work. ArchivedBecause says why the sweep
	// archived a row on the user's behalf ("landed"); empty for an archive
	// the user made.
	LandedAt        *time.Time `json:"landed_at,omitempty"`
	ArchivedBecause string     `json:"archived_because,omitempty"`
	// NotReclaimable is why the daemon last found a quiet live worktree
	// neither landed nor recoverable (worktreereclaim.Result.NotReclaimable),
	// so a finished workspace that stays on disk says what holds it. Cleared
	// when an answer no longer carries one.
	NotReclaimable string `json:"not_reclaimable,omitempty"`
	// AbsentOn names the machines that, asked about an archived row with no
	// machine on record, answered that they do not have its folder. Once
	// every connected machine is on it the row may be forgotten
	// (worktreesweep.Forget). Cleared when a machine claims the row.
	AbsentOn []string `json:"absent_on,omitempty"`
	// LiveAbsent is, by machine, the last answer that the machine does not
	// have the folder of a LIVE worktree, so the sweep does not ask it again
	// on every pass (worktreesweep absent.go). It says nothing once the row is
	// archived: that is AbsentOn, which lets the row be forgotten. Cleared
	// when a machine finds the folder, or one is put back.
	LiveAbsent map[string]AbsentAnswer `json:"live_absent,omitempty"`
	// Forgotten says the user dropped the record of the folder of a row no
	// machine was on record for and none connected had: DirectoryDeleted is
	// set so nothing tracks it any more, but nothing was deleted.
	Forgotten bool `json:"forgotten,omitempty"`
	// ReclaimMarkID, ReclaimMarkedAt, ReclaimMarkUse and ReclaimMarkReason
	// are a live worktree's reclaim mark (worktreesweep mark.go): the sweep
	// found it quiet for the reclaim quiet period, had its daemon place the
	// tombstone carrying ReclaimMarkID, and archives it no sooner than the
	// grace period after ReclaimMarkedAt (the database's clock), only if the
	// tombstone still stands and nothing has happened in it since.
	// ReclaimMarkUse is the daemon's own last-use stamp right after it placed
	// the tombstone (its clock), the baseline later stamps are compared with;
	// ReclaimMarkReason is the ArchivedBecause the reclaim will record. An
	// archive under a mark keeps ReclaimMarkID, so the removal is sent with it
	// (worktreereclaim.Worktree.ReclaimMark). Cleared when the mark is
	// cancelled.
	ReclaimMarkID     string     `json:"reclaim_mark_id,omitempty"`
	ReclaimMarkedAt   *time.Time `json:"reclaim_marked_at,omitempty"`
	ReclaimMarkUse    *time.Time `json:"reclaim_mark_use,omitempty"`
	ReclaimMarkReason string     `json:"reclaim_mark_reason,omitempty"`
	// ReclaimApprovedAt is when the person chose "Reclaim now" for this mark
	// in the Inbox: the grace wait is skipped, and every other check of the
	// reclaim still applies (worktreesweep mark.go). Cleared with the mark.
	ReclaimApprovedAt *time.Time `json:"reclaim_approved_at,omitempty"`
}

// AbsentAnswer is one machine's answer that it does not have a live
// worktree's folder, with what was true of the row and the machine when it was
// asked: the answer stands only while all of it still is.
type AbsentAnswer struct {
	At time.Time `json:"at"`
	// Session is when the machine's connection that answered was made
	// (DaemonAttachment.AttachedAt); a reconnect has another.
	Session time.Time `json:"session"`
	// Generation is the row's ActivityGeneration, which every run started in
	// the worktree and every chat bound to it moves.
	Generation int64 `json:"generation"`
	// Owner is the machine on record for the row, "" for none.
	Owner string `json:"owner,omitempty"`
}

// Marked reports whether the worktree carries a reclaim mark.
func (m *CleanupMetadata) Marked() bool { return m != nil && m.ReclaimMarkID != "" }

// ArchivedBecauseLanded marks a worktree the sweep archived because its work
// had landed and its chats had gone quiet. Its chats stay live; the first
// tool batch one of them runs brings the worktree back.
const ArchivedBecauseLanded = "landed"

// ArchivedBecauseRecoverableIdle is automatic retirement of a complete clean
// pushed/merged workspace, not deletion of generated files beside unique work.
const ArchivedBecauseRecoverableIdle = "recoverable-idle"

// WorktreeRunActivity is what the chats working in a worktree say about it:
// whether any run is going (pending, active, or paused awaiting a resume) and
// when anything last happened in it. A chat works in a worktree when it is
// bound to it, or one of its threads is.
type WorktreeRunActivity struct {
	Running    bool
	LastActive time.Time
}

// BoundThreadRun is a thread bound to a worktree (threads.worktree_id: a
// sub-agent spawned into it) whose own latest run is live: pending, active,
// or paused awaiting a resume. A hand-made archive or removal of the worktree
// is refused while one exists (owner decision, 2026-11-27): the sub-agent is
// still working there. ThreadID is the agent_id spawn_stop takes.
type BoundThreadRun struct {
	ThreadID string
	// ThreadTitle is the sub-agent's title (spawn's title), "" when unset.
	ThreadTitle string
	// ChatID and ChatTitle are the chat the sub-agent belongs to: where a
	// person stops it (the Stop button on its row).
	ChatID     string
	ChatTitle  string
	WorkflowID string
	Status     WorkflowStatus
}

// CleaningNow reports whether a clean-up is genuinely running: flagged, and its
// deadline not yet passed.
func (m *CleanupMetadata) CleaningNow(now time.Time) bool {
	return m != nil && m.Cleaning && m.CleaningUntil != nil && now.Before(*m.CleaningUntil)
}

// ReclaimCandidate is a worktree row a daemon may still hold a directory for,
// with what the server needs to describe it to that daemon.
type ReclaimCandidate struct {
	Worktree    *Worktree
	OwnerUserID string
	ProjectPath string
}

// WorktreePath is the id and directory of one worktree row, and the project
// whose repos say where its checkouts sit under that directory.
type WorktreePath struct {
	ID        string
	Path      string
	ProjectID string
}

// HeldWorktree is an archived worktree the daemon declined to remove.
type HeldWorktree struct {
	Worktree    *Worktree
	ProjectName string
	ProjectPath string
}

// Worktree represents a workspace-level git worktree.
//
// In the multi-repo model, a Worktree spans the entire project workspace, not
// a single nested repo. Path points at a workspace directory (e.g.
// ~/.reliant/worktrees/<id>/) that contains N nested git-worktree checkouts —
// one per Repo, at <Path>/<repo.relative_path>/. There is intentionally no
// RepoID column: a chat operates at workspace root and uses the per-tool
// `repo` param to scope tool calls to a specific nested repo. The `repos`
// table tracks which repos belong to a project; the worktree row is the
// per-feature workspace identity.
//
// Branch is the creation-time branch — useful as a label for display and for
// archive cleanup, but NOT a source of truth for write operations. The user
// may check out a different branch in any nested repo via plain git, and a
// single Worktree row cannot represent N divergent branches anyway. All
// write paths (push, pull, create-PR) resolve the branch from HEAD on the
// resolved checkout dir at op time.
//
// BaseBranch is the legacy single base branch (single-repo projects use it as
// canonical). BaseBranches overrides on a per-repo basis for multi-repo
// workspaces, where repo A may default to `main` and repo B to
// `master`/`develop`. Lookup order at PR creation time:
//
//	worktree.BaseBranches[repo_id] -> worktree.BaseBranch -> daemon
//	auto-detect (gh -> git remote show -> main/master probe).
type Worktree struct {
	ID           string
	Name         string
	Path         string
	Branch       string
	BaseBranch   string
	BaseBranches map[string]string
	ProjectID    string
	ChatID       *string
	// DaemonID is the daemon that physically created and owns this worktree's
	// on-disk git checkouts (~/.reliant/worktrees/<id>/). Tool execution for a
	// worktree-bound chat must route to this daemon; the path exists nowhere
	// else. Nil for pre-existing rows and single-daemon setups, in which case
	// callers fall back to default daemon resolution.
	DaemonID *string
	Status   int32
	// IdempotencyKey de-duplicates retried creates. Creation is asynchronous,
	// so a client that loses the response cannot tell failure from a dropped
	// reply; without this the natural retry produces a second workspace.
	IdempotencyKey  *string
	IsMain          bool
	CreatedAt       time.Time
	UpdatedAt       time.Time
	LastActive      time.Time
	DeletedAt       *time.Time
	CleanupMetadata *CleanupMetadata `json:"cleanup_metadata,omitempty"`
	// FailureReason says, in words the user can act on, why creation failed
	// — set only with a FAILED status, and only for a reason that is the
	// user's to fix (internal/workspacecreate). Empty otherwise.
	FailureReason string
	// ActivityGeneration changes on every admitted server activity. Finalizing
	// rejects new admissions until the exact journal is reconciled/cancelled.
	ActivityGeneration   int64
	RecoveryFinalizingID *string
}

// Repo is a git repository nested inside a project.
//
// A project that is itself a git repo has one Repo with RelativePath == "".
// A project that contains N sibling repos has one Repo per sibling with
// RelativePath set to the sibling's path relative to the project root.
type Repo struct {
	ID           string    `json:"id"`
	ProjectID    string    `json:"project_id"`
	Name         string    `json:"name"`
	RelativePath string    `json:"relative_path"`
	RemoteURL    *string   `json:"remote_url,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	// ForgeAppsScannedAt is when a daemon last reported a complete scan of
	// the repo for forge apps (repo_forge_apps). nil is unknown, never "none".
	ForgeAppsScannedAt *time.Time `json:"forge_apps_scanned_at,omitempty"`
}

// RepoForgeApp is one forge app in a repo (repo_forge_apps): a forge.yaml,
// the directory it sits in and the `name` it declares.
type RepoForgeApp struct {
	RepoID string `json:"repo_id"`
	// Subpath is the forge.yaml's directory relative to the repo root,
	// "/"-separated; "" is the root.
	Subpath string `json:"subpath"`
	// Name is forge.yaml's `name`, the app's name in the project's org.
	Name string `json:"name"`
}

// ProjectHostedAppLink is a hosted app's owning link to a project
// (project_hosted_apps): the app (OrgID, AppName) belongs to ProjectID. Read
// only while valid, i.e. the project is in OrgID.
type ProjectHostedAppLink struct {
	ProjectID string
	OrgID     string
	AppName   string
	// HostedAppID is control-plane's app id; "" when the v1 route wrote it.
	HostedAppID string
	// LinkedBy is how: "checkout", "remote", "name" or "created".
	LinkedBy string
	// CreatedProject: the project was made for this app.
	CreatedProject bool
}

// ProjectFilters contains options for filtering projects.
// ProjectKindEngineApp is Project.Kind for a Reliant Engine app's hidden app
// project (dev-docs/design/reliant-engine.md §11, slice 1).
const ProjectKindEngineApp = "engine_app"

type ProjectFilters struct {
	UserID string
	// Org narrows the list to one organization; nil lists every project
	// UserID owns, in any org or none (every client before orgs).
	Org    *OrgScope
	Limit  int
	Offset int
	// All reads every matching project in one snapshot, ignoring Limit and Offset.
	All bool
}

// OrgScope narrows a list to one organization's rows.
type OrgScope struct {
	OrgID string
	// IncludeUnassigned also lists rows with no org yet: those written
	// before orgs, which belong to their owner's default org. Set only when
	// OrgID is the caller's default org.
	IncludeUnassigned bool
}

// Includes reports whether a row of org orgID (nil: none yet) is in the
// scope. A nil scope includes everything. For a list filtered in memory; a
// store query applies the same rule in SQL.
func (s *OrgScope) Includes(orgID *string) bool {
	if s == nil {
		return true
	}
	if orgID == nil {
		return s.IncludeUnassigned
	}
	return *orgID == s.OrgID
}

// WorktreeFilters contains options for filtering worktrees.
type WorktreeFilters struct {
	ProjectID *string
	ChatID    *string
	Status    *int32
	// DaemonID narrows to the workspaces owned by that machine.
	DaemonID *string
	// IncludeArchived adds archived rows after the live ones.
	IncludeArchived bool
	// ArchivedOnly lists only archived rows, most recently archived first.
	// It takes precedence over IncludeArchived.
	ArchivedOnly bool
	// MainOnly narrows to the project's main workspace.
	MainOnly bool
	Limit    int
	Offset   int
}
