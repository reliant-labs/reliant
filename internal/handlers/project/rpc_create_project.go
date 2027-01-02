package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/daemonerr"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/gitref"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/ospath"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/projectfacts"
)

// CreateProject creates a new project
func (s *Service) CreateProject(
	ctx context.Context,
	req *connect.Request[reliantv1.CreateProjectRequest],
) (*connect.Response[reliantv1.CreateProjectResponse], error) {
	userID := auth.MustGetUserID(ctx)

	if req.Msg.GetNoCheckout() {
		return s.createNoCheckoutProject(ctx, userID, req.Msg)
	}

	if req.Msg.Name == "" || req.Msg.Path == "" {
		return nil, svcerr.InvalidArgument("name and path are required")
	}

	// ospath, not filepath: the path names a directory on the user's DAEMON,
	// which may run on Windows while this server runs on Linux. filepath.IsAbs
	// compiles to the host's rules and judges every `C:\...` path relative.
	if req.Msg.Path != "" && !ospath.IsAbs(req.Msg.Path) {
		return nil, svcerr.InvalidArgument(fmt.Sprintf("project path must be absolute, got: %q", req.Msg.Path))
	}

	// The org is decided before anything touches a machine, so a request
	// naming an org the caller is not in changes nothing.
	orgID, err := s.actingOrg(ctx, userID, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}

	// "Already a project" is asked in one org: the request's. Projects are
	// unique per (org, user, path), so a folder that is a project in another
	// of the caller's orgs is a new project here.
	scope, err := s.orgScope(ctx, userID, orgID)
	if err != nil {
		return nil, err
	}

	// pinned is the machine the request names (daemon_id); "" is today's
	// default resolution. A named machine is resolved, and an existing
	// project attached, before anything below (findOrAttachOn).
	pinned := req.Msg.GetDaemonId()
	// target is the machine every command of this create runs on: the named
	// one, or the one default resolution picks, resolved and authorized
	// against the org the request acts in BEFORE any command is sent
	// (resolveCreateTarget). A machine of another org is refused here, with
	// nothing run on it and nothing queued.
	target, err := s.resolveCreateTarget(ctx, userID, pinned, orgID)
	if err != nil {
		return nil, err
	}
	if pinned != "" {
		if scope == nil {
			// The request acts in no org: the machine's keeps the find
			// half from attaching another org's project to it.
			if scope, err = s.machineScope(ctx, userID, target.machine); err != nil {
				return nil, err
			}
		}
		resp, err := s.findOrAttachOn(ctx, userID, pinned, req.Msg.Path, scope)
		if err != nil || resp != nil {
			return resp, err
		}
	}
	// send runs a command on the validated target, pinned to it. With no
	// target (no machine could be resolved), a request acting in an org runs
	// nothing: default routing could reach a machine of another org.
	send := func(commandType string, payload, resp any) error {
		switch {
		case target.id != "":
			return s.sendToDaemon(ctx, userID, target.id, commandType, payload, resp)
		case orgID != nil:
			return errNoValidatedMachine
		}
		return s.sendProjectDaemonCommand(ctx, userID, commandType, payload, resp)
	}
	// queue holds a command for whichever of the user's machines connects
	// next, which cannot be authorized against the org beforehand: only a
	// request acting in no org (no orgs here) queues. Otherwise the folder is
	// made by the machine's own connect-time heal (ensureProjectDirsOnDaemon),
	// which runs only on a machine of the project's org.
	queue := func(commandType string, payload any) {
		if orgID != nil {
			logging.InfoContext(ctx, "Not queueing a project command for the next machine to connect: it could be another organization's",
				"command", commandType, "path", req.Msg.Path, "org_id", *orgID)
			return
		}
		payloadBytes, marshalErr := json.Marshal(payload)
		if marshalErr != nil {
			logging.WarnContext(ctx, "Failed to marshal a project command for enqueue", "error", marshalErr, "command", commandType, "path", req.Msg.Path)
		} else if n, enqErr := s.enqueueDaemonCommand(ctx, userID, commandType, payloadBytes); enqErr != nil {
			logging.WarnContext(ctx, "Failed to enqueue a project command for the daemon", "error", enqErr, "command", commandType, "path", req.Msg.Path)
		} else {
			logging.InfoContext(ctx, "Queued a project command on DAEMON_PENDING_COMMANDS", "command", commandType, "path", req.Msg.Path, "daemons", n)
		}
	}

	// Check if project already exists for this user and path, in the org
	// the request acts in. Path-only lookups are nondeterministic in
	// multi-user setups (the projects table allows the same path under
	// different user_ids), so scope the check; projects are unique per
	// (org, user, path), so scope it to the org too.
	//
	// AlreadyExists is the "find" half of find-or-create: every --project-path
	// resolution lands here on the second and later runs. A row is not a
	// directory, so before handing the caller an id to bind a run to, confirm
	// the directory the row names is still there.
	if existing, err := s.deps.Lookups.GetProjectByPathAndUserInScope(ctx, req.Msg.Path, userID, scope); pinned == "" && err == nil && existing != nil {
		if err := reusableProject(ctx, userID, existing); err != nil {
			return nil, err
		}
		// The row was found BY this path, so the path asked about is the
		// one the caller named — on the machine the request runs on.
		machine := s.requestMachine(ctx, userID, existing.ID, req.Msg.Path)
		if verr := s.verifyProjectDirectoryExists(ctx, userID, existing.ID, req.Msg.Path, machine); verr != nil {
			return nil, verr
		}
		return nil, svcerr.AlreadyExists("a project already exists at this path" + inOrg(existing))
	}

	// Ensure the project directory exists on the daemon. The cloud
	// workspace pod ships with an empty /home/workspace/projects/, and
	// repo.discover / project.init_files below silently no-op when their
	// target path is missing, leaving the DB row pointing at a phantom
	// directory. MkdirAll is idempotent so this is safe for repeat opens.
	//
	// The onboarding flow races daemon provisioning by ~10s: CreateDaemon
	// fires first, then CreateProject hits this code before the workspace
	// pod has registered. The synchronous mkdir fails with "no daemon
	// connected" in that window. To heal it, queue the same command on the
	// DAEMON_PENDING_COMMANDS JetStream so the gateway dispatches it the
	// moment the daemon's bidi stream comes up.
	//
	// The target was resolved up front (resolveCreateTarget) so, when the
	// synchronous mkdir below succeeds (proving the connected daemon
	// actually ran it), we can record a project_daemons row against the SAME
	// daemon the command was pinned to. No target means no daemon is
	// reachable right now: the mkdir falls through to the pending-command
	// path (queue), and the reconcile-on-connect flow writes the row later.
	// daemonConnected is set only when the synchronous mkdir succeeds. That
	// is the authoritative signal a live daemon handled the command — a
	// resolved id alone can come from a stale DB fallback. We gate the
	// project_daemons row write on this so a phantom row is never recorded.
	daemonConnected := false
	mkdirPayload := map[string]string{"path": req.Msg.Path}
	if err := send("fs.mkdir", mkdirPayload, nil); err != nil {
		if pinned != "" {
			// The user picked this machine and its folder: queueing the
			// mkdir for whichever machine connects next is not what they
			// asked for. Nothing is recorded yet.
			return nil, daemonerr.Error("create the project's folder on "+s.machineName(ctx, pinned), err)
		}
		logging.WarnContext(ctx, "Failed to mkdir project path via daemon; enqueueing for delivery on next connect", "error", err, "path", req.Msg.Path)
		queue("fs.mkdir", mkdirPayload)
	} else {
		daemonConnected = true
	}

	// Discover nested git repos under the project path. A project may
	// contain 0..N repos (a docs folder is a valid project with zero).
	// IsGitRepo is derived from "any repos discovered". If the daemon is
	// unreachable, project creation still succeeds with zero repos —
	// repos can be added later via AddRepo.
	var discoverResp struct {
		Discovered       []discoveredRepo `json:"discovered"`
		HasForge         bool             `json:"has_forge"`
		ForgeProjectName string           `json:"forge_project_name"`
		Truncated        bool             `json:"truncated"`
		TruncatedReason  string           `json:"truncated_reason"`
	}
	// forge_apps: the same walk reports every forge app in each repo, which
	// is recorded once the repos are (projectfacts.RecordForgeApps). A daemon
	// older than that walk ignores it and reports none: unknown.
	var discoverRaw json.RawMessage
	if err := send("repo.discover", map[string]interface{}{"path": req.Msg.Path, "forge_apps": true}, &discoverRaw); err != nil {
		logging.WarnContext(ctx, "Failed to discover repos via daemon, project will start with zero repos", "error", err, "path", req.Msg.Path)
	} else if err := json.Unmarshal(discoverRaw, &discoverResp); err != nil {
		logging.WarnContext(ctx, "Could not read the daemon's repo discovery, project will start with zero repos", "error", err, "path", req.Msg.Path)
	} else if discoverResp.Truncated {
		// The repos found are registered; the rest are adopted the first time
		// a workspace needs them (repo.AdoptFromDaemon), which says so if its
		// own scan is cut short too.
		logging.WarnContext(ctx, "Repo discovery scanned part of the new project", "reason", discoverResp.TruncatedReason,
			"found", len(discoverResp.Discovered), "path", req.Msg.Path)
	}
	isGitRepo := len(discoverResp.Discovered) > 0

	// A folder that is a checkout of one of the user's projects (its root
	// remote, in any form: projectOfRepository) is that project here, not a
	// new one: the same rule CreateProjectFromRepo applies
	// (existingProjectForRepo). On a named machine, as before; with no
	// machine named, on the machine that just answered repo.discover (the
	// folder is there), which a second machine's copy of a repository used
	// to turn into a second project. A request that reached no machine read
	// no remote, and creates by path, as before.
	if machine := attachTarget(pinned, target.id, daemonConnected); machine != "" {
		if root, ok := rootRepo(discoverResp.Discovered); ok {
			if existing := s.projectOfRepository(ctx, root.RemoteURL, userID, scope); existing != nil {
				if err := reusableProject(ctx, userID, existing); err != nil {
					return nil, err
				}
				return s.attachExisting(ctx, userID, machine, existing, req.Msg.Path)
			}
		}
	}

	// Set defaults. Normalize + validate the caller-supplied branch so an
	// untrimmed or invalid value (e.g. "main " with a trailing space) is
	// never persisted or handed to git init.
	defaultBranch := "main"
	if req.Msg.DefaultBranch != nil {
		defaultBranch = gitref.NormalizeBranchName(*req.Msg.DefaultBranch)
		if err := gitref.ValidateBranchName(defaultBranch); err != nil {
			// The validator's sentence names the branch and the rule it broke.
			return nil, svcerr.InvalidArgument(err.Error())
		}
	}

	// Auto-initialize a brand-new EMPTY project as a git repo so the user
	// isn't nagged by the "Initialize Git" popup on a fresh project (the
	// popup keys solely off is_git_repo, i.e. ".git exists"). Bare `git init`
	// with NO initial commit: the popup only needs .git, and a fresh cloud
	// workspace pod has no git identity for a commit. OnlyIfEmpty gates it on
	// the daemon so an existing non-empty folder (e.g. a local dir the user
	// opened) is left untouched and still prompts. Best-effort + idempotent
	// (the daemon refuses if .git already exists); if the daemon isn't
	// connected yet (the onboarding provisioning race), enqueue it after the
	// queued fs.mkdir so it runs FIFO once the daemon's stream comes up.
	if !isGitRepo {
		gitInitPayload := struct {
			Path              string   `json:"path"`
			InitialBranch     string   `json:"initial_branch"`
			GitignorePatterns []string `json:"gitignore_patterns"`
			InitialCommit     bool     `json:"initial_commit"`
			OnlyIfEmpty       bool     `json:"only_if_empty"`
		}{
			Path:          req.Msg.Path,
			InitialBranch: defaultBranch,
			InitialCommit: false,
			OnlyIfEmpty:   true,
		}
		var gitInitResp struct {
			Success bool   `json:"success"`
			Error   string `json:"error,omitempty"`
		}
		if err := send("project.init_git_repo", gitInitPayload, &gitInitResp); err != nil {
			logging.WarnContext(ctx, "Failed to auto git-init project via daemon; enqueueing for delivery on next connect", "error", err, "path", req.Msg.Path)
			if pinned != "" {
				// The queue delivers to whichever machine connects next,
				// not to the one named; the user is offered "Initialize
				// Git" instead.
				logging.InfoContext(ctx, "Not queueing git-init: the project is on a named machine", "daemonID", pinned)
			} else {
				queue("project.init_git_repo", gitInitPayload)
			}
		} else if gitInitResp.Success {
			isGitRepo = true
			// Register the freshly initialized root repo. Discovery ran
			// BEFORE init (empty dir -> zero results), so without this the
			// persist loop below records nothing and worktree creation
			// refuses with "project has no git repos" despite .git existing.
			discoverResp.Discovered = append(discoverResp.Discovered,
				discoveredRepo{RelativePath: "", Name: req.Msg.Name})
		} else {
			logging.InfoContext(ctx, "Auto git-init skipped (non-empty dir or precondition)", "reason", gitInitResp.Error, "path", req.Msg.Path)
		}
	}

	// Derive the project's canonical remote URL from the root repo (the
	// discovered repo at RelativePath == "" or "."). For a single-repo
	// project this is the repo's git remote; multi-repo workspaces fall
	// back to whichever repo sits at the project root, if any. NULL when
	// no root remote is resolvable (non-git or daemon offline).
	var projectRemoteURL *string
	for _, found := range discoverResp.Discovered {
		rel := strings.TrimSpace(found.RelativePath)
		if (rel == "" || rel == ".") && found.RemoteURL != "" {
			rurl := found.RemoteURL
			projectRemoteURL = &rurl
			break
		}
	}
	// A remote another project already holds verbatim, that did not match it
	// by repository above, names no server (a local path): kept, it would
	// only collide with that project's key.
	projectRemoteURL = s.freeRemoteURL(ctx, projectRemoteURL, userID, orgID)

	// forge's name for the project is the join key to its control-plane
	// environments; NULL until a daemon reads one (GetTopology backfills).
	var forgeProjectName *string
	if name := strings.TrimSpace(discoverResp.ForgeProjectName); discoverResp.HasForge && name != "" {
		forgeProjectName = &name
	}

	now := time.Now().UTC()
	project := &db.Project{
		ID:               uuid.New().String(),
		UserID:           userID,
		Name:             req.Msg.Name,
		Path:             req.Msg.Path,
		Description:      req.Msg.Description,
		IsGitRepo:        isGitRepo,
		DefaultBranch:    &defaultBranch,
		RemoteURL:        projectRemoteURL,
		IsForge:          discoverResp.HasForge,
		ForgeProjectName: forgeProjectName,
		OrgID:            orgID,
		CreatedAt:        now,
		UpdatedAt:        now,
		LastActive:       now,
	}

	if err := s.deps.Repo.CreateProject(ctx, project); err != nil {
		// Race-window safety: if a concurrent request inserted the same
		// (org, user_id, path) key after our check above, the DB rejects with a
		// UNIQUE violation. Surface that as AlreadyExists so the client can
		// open the existing project instead of seeing an opaque Internal.
		if strings.Contains(err.Error(), "UNIQUE constraint") || strings.Contains(err.Error(), "duplicate key") {
			logging.InfoContext(ctx, "Project already exists at path (unique constraint)", "userID", userID, "path", req.Msg.Path)
			return nil, svcerr.AlreadyExists("a project already exists at this path" + inOrg(project))
		}
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to create project"))
	}

	// Record which daemon this project was provisioned on so the picker can
	// mark it immediately openable without waiting for a daemon reconnect.
	// Only write when a live daemon actually handled the mkdir above AND we
	// resolved its id — a resolved-but-unreachable daemon (mkdir enqueued
	// for later) is the "pending" case, where the reconcile-on-connect flow
	// creates the row once the daemon comes up. A failure here is logged but
	// never fails creation; the reconcile path heals it.
	if daemonConnected && target.id != "" {
		resolvedDaemonID := target.id
		if err := s.deps.Repo.UpsertProjectDaemon(ctx, project.ID, resolvedDaemonID, project.Path, project.DefaultBranch); err != nil {
			logging.WarnContext(ctx, "Failed to record project_daemons row at creation; reconcile will heal it",
				"error", err, "project_id", project.ID, "daemon_id", resolvedDaemonID, "path", project.Path)
		} else {
			logging.InfoContext(ctx, "Recorded project_daemons row at creation",
				"project_id", project.ID, "daemon_id", resolvedDaemonID, "path", project.Path)
		}
	}

	// Persist discovered repos. Failures here are logged but don't fail
	// project creation — the project is still usable, repos can be added
	// later, and re-running discovery will pick them up.
	for _, found := range discoverResp.Discovered {
		repoName := found.Name
		if repoName == "" {
			repoName = filepath.Base(found.RelativePath)
			if repoName == "" || repoName == "." {
				repoName = req.Msg.Name
			}
		}
		var remoteURL *string
		if found.RemoteURL != "" {
			rurl := found.RemoteURL
			remoteURL = &rurl
		}
		repoRecord := &core.Repo{
			ID:           uuid.New().String(),
			ProjectID:    project.ID,
			Name:         repoName,
			RelativePath: found.RelativePath,
			RemoteURL:    remoteURL,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		if err := s.deps.Repo.CreateRepo(ctx, repoRecord); err != nil {
			logging.WarnContext(ctx, "Failed to persist discovered repo", "error", err, "project_id", project.ID, "relative_path", found.RelativePath)
		}
	}

	// Every forge app in the repos just recorded, from the same walk.
	if scan, ok := projectfacts.ParseForgeApps(discoverRaw); ok {
		projectfacts.RecordForgeApps(ctx, s.deps.Repo, project.ID, scan)
	}

	// Create reliant.md with default instructions if it doesn't exist (via daemon)
	var initFilesResp struct {
		CreatedReliantMD  bool   `json:"created_reliant_md"`
		CreatedReliantDir bool   `json:"created_reliant_dir"`
		Error             string `json:"error,omitempty"`
	}
	initPayload := map[string]string{
		"path":            req.Msg.Path,
		"default_content": defaultProjectReliantMD,
	}
	if err := send("project.init_files", initPayload, &initFilesResp); err != nil {
		logging.WarnContext(ctx, "Failed to initialize project files via daemon", "error", err, "path", req.Msg.Path)
	} else if initFilesResp.Error != "" {
		logging.WarnContext(ctx, "Failed to initialize project files", "error", initFilesResp.Error, "path", req.Msg.Path)
	}

	// In multi-repo projects, also init .reliant/ in each nested repo so
	// downstream config loaders find the standard layout. Repo-level
	// reliant.md is intentionally not created (opt-in via skip_reliant_md).
	// The repo at RelativePath == "" shares the project-root .reliant/.
	for _, found := range discoverResp.Discovered {
		rel := strings.TrimSpace(found.RelativePath)
		if rel == "" || rel == "." {
			continue
		}
		repoPath := filepath.Join(req.Msg.Path, rel)
		var repoInitResp struct {
			Error string `json:"error,omitempty"`
		}
		repoInitPayload := map[string]interface{}{
			"path":            repoPath,
			"skip_reliant_md": true,
		}
		if err := send("project.init_files", repoInitPayload, &repoInitResp); err != nil {
			logging.WarnContext(ctx, "Failed to initialize repo files via daemon", "error", err, "path", repoPath)
		} else if repoInitResp.Error != "" {
			logging.WarnContext(ctx, "Failed to initialize repo files", "error", repoInitResp.Error, "path", repoPath)
		}
	}

	// Create main worktree for this project
	mainWorktree := &db.Worktree{
		ID:         uuid.New().String(),
		Name:       defaultBranch,
		Path:       req.Msg.Path,
		Branch:     defaultBranch,
		BaseBranch: defaultBranch,
		ProjectID:  project.ID,
		ChatID:     nil,
		Status:     int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE),
		IsMain:     true,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
		DeletedAt:  nil,
	}

	if err := s.deps.Repo.CreateWorktree(ctx, mainWorktree); err != nil {
		logging.ErrorContext(ctx, "Failed to create main worktree", "error", err, "project_id", project.ID)
		// Don't fail the entire project creation if main worktree fails
	}

	// Seed an empty project_configs row so workflows can start immediately
	// without waiting for the daemon to sync. The daemon will overwrite this
	// with real config data via ON CONFLICT ... DO UPDATE when it syncs.
	seedRecord := &db.ProjectConfigRecord{
		ProjectID: project.ID,
		DaemonID:  projectconfig.SeedDaemonID,
	}
	if err := s.deps.ProjectConfigs.UpsertProjectConfigRecord(ctx, seedRecord); err != nil {
		logging.ErrorContext(ctx, "Failed to seed project config record", "error", err, "project_id", project.ID)
	}

	// Tell the daemon to load real configs for this project path.
	// This is fire-and-forget — the seed row above ensures the workflow
	// can start even if the daemon hasn't responded yet.
	if target.id != "" {
		s.syncConfigOn(ctx, userID, target.id, project.ID, req.Msg.Path)
	} else if s.deps.Router != nil && orgID == nil {
		if err := s.deps.Router.SendLoadProjectConfigs(ctx, userID, req.Msg.Path, uuid.New().String()); err != nil {
			logging.WarnContext(ctx, "Failed to request daemon config load for new project",
				"error", err,
				"project_id", project.ID,
				"path", req.Msg.Path,
			)
		}
		// Set up a watcher so config changes are pushed continuously.
		// Without this, projects created after daemon startup never receive
		// config snapshots — only the one-shot load above fires (and may
		// silently fail if the daemon hasn't indexed the path yet).
		if err := s.deps.Router.SendWatchProjectConfigs(ctx, userID, req.Msg.Path, true); err != nil {
			logging.WarnContext(ctx, "Failed to request daemon config watch for new project",
				"error", err,
				"project_id", project.ID,
				"path", req.Msg.Path,
			)
		}
	}

	resp := &reliantv1.CreateProjectResponse{Project: s.projectToProto(project)}
	if pinned != "" {
		// The path the caller named on this machine (the project row was just
		// made from it): the checkout it records.
		resp.ProjectDaemon = s.checkoutProto(ctx, justRecorded(project.ID, pinned, req.Msg.Path, project.DefaultBranch))
	}
	return connect.NewResponse(resp), nil
}

// findOrAttachOn is CreateProject's find half on a named machine (daemon_id).
// It returns a response when the folder is an existing project — attached to
// it, when the project is not on the machine yet — an error when the request
// must stop, and (nil, nil) when a new project is to be created.
//
// "Existing" is decided as today, by path, extended to the named machine:
//   - a folder that is already a project's checkout on this machine is
//     AlreadyExists, as a path that is a project's is today (after the same
//     check that its directory is still there);
//   - a folder at the creation path of one of the user's projects is that
//     project. The connect reconcile already reads it so — any machine with a
//     directory at a project's creation path is recorded as holding it — so
//     attaching it here only does now what the next connect would. A project
//     already on this machine at another path is AlreadyExists: one machine
//     holds one checkout of a project.
//
// The third rule, a git checkout of a project's remote, needs the folder's
// remote, which repo.discover reads in CreateProject itself.
//
// Every match is a project in scope (the request's org, else the machine's;
// nil, every org's, when neither is known): projects are unique per (org,
// user, path), and a machine holds its own org's projects only. The caller
// has already resolved the machine as the caller's (ownedMachine).
func (s *Service) findOrAttachOn(ctx context.Context, userID, daemonID, path string, scope *core.OrgScope) (*connect.Response[reliantv1.CreateProjectResponse], error) {
	if here, err := s.projectAtPathOn(ctx, userID, daemonID, path, scope); err != nil {
		return nil, err
	} else if here != nil {
		if verr := s.verifyProjectDirectoryExists(ctx, userID, here.ID, path, daemonID); verr != nil {
			return nil, verr
		}
		// The project may have been created at another path, on another
		// machine, so the caller is told its id.
		return nil, svcerr.WithMetadata(
			svcerr.AlreadyExists(fmt.Sprintf("a project already exists at this path: %q on %s%s", here.Name, s.machineName(ctx, daemonID), inOrg(here))),
			errreason.ExistingProjectIDHeader, here.ID)
	}
	existing, err := s.deps.Lookups.GetProjectByPathAndUserInScope(ctx, path, userID, scope)
	if err != nil || existing == nil {
		return nil, nil
	}
	if err := reusableProject(ctx, userID, existing); err != nil {
		return nil, err
	}
	// Attaching a found project never creates its folder: an empty
	// directory dressed as the project is the phantom
	// verifyProjectDirectoryExists refuses.
	if err := s.requireFolder(ctx, userID, daemonID, path); err != nil {
		return nil, err
	}
	return s.attachExisting(ctx, userID, daemonID, existing, path)
}

// attachTarget is the machine a CreateProject may attach an existing project
// on: the named one, else the default machine that ran the create's commands
// (connected: its fs.mkdir succeeded), else none ("").
func attachTarget(pinned, resolved string, connected bool) string {
	if pinned != "" {
		return pinned
	}
	if connected {
		return resolved
	}
	return ""
}

// errNoValidatedMachine is a create's command when no machine could be
// resolved for a request acting in an org: default routing could reach a
// machine of another org, so nothing is sent (CreateProject's send).
var errNoValidatedMachine = errors.New("no machine of the request's organization is reachable")

// createTarget is the machine a create's commands run on (id "" for none
// reachable) and its registry row (nil when it has none: a machine of no
// known org).
type createTarget struct {
	id      string
	machine *db.Daemon
}

// resolveCreateTarget resolves the machine a create runs every command on —
// the named one (pinned, which must be the caller's), else default
// resolution's — and refuses it, before any command, when it holds another
// org's projects than the org the request acts in (requireMachineInOrg; its
// owner's default org's when its own is not known). A named machine that
// cannot be read is NotFound (ownedMachine); default resolution that finds
// no machine is no target, not an error; a resolved machine whose row cannot
// be read (other than missing) is the request's failure, never skipped.
func (s *Service) resolveCreateTarget(ctx context.Context, userID, pinned string, orgID *string) (createTarget, error) {
	if pinned != "" {
		machine, err := s.ownedMachine(ctx, userID, pinned)
		if err != nil {
			return createTarget{}, err
		}
		if err := s.requireMachineInOrg(ctx, userID, machine, orgID); err != nil {
			return createTarget{}, err
		}
		return createTarget{id: pinned, machine: machine}, nil
	}
	id, err := s.resolveDaemonID(ctx, userID)
	if err != nil || id == "" {
		logging.InfoContext(ctx, "No daemon resolvable for new project; will rely on pending-command + reconcile", "error", err)
		return createTarget{}, nil
	}
	machine, err := s.deps.Machines.GetDaemon(ctx, id)
	switch {
	case err != nil && !svcerr.IsNotFound(err):
		return createTarget{}, svcerr.WrapOr(err, svcerr.Internal("failed to read the machine the project would be created on"))
	case err != nil:
		machine = nil // no registry row: a machine of no known org
	case !authz.CanWriteMachine(ctx, userID, machine):
		return createTarget{}, svcerr.NotFound("machine")
	}
	if err := s.requireMachineInOrg(ctx, userID, machine, orgID); err != nil {
		return createTarget{}, err
	}
	return createTarget{id: id, machine: machine}, nil
}

// reusableProject refuses a find-or-create's found project that the caller
// may no longer act in (an org they have left, a credential's other org). It
// still holds its (org, user_id, path) and (org, user_id, remote_url) keys, so a new
// project cannot take them either: AlreadyExists, naming nothing of it.
//
// A project of the caller's that is scheduled for deletion holds them too,
// until it is purged: it is hidden, so it is not found, and the caller is
// told how to free the path (FailedPrecondition, ReasonProjectScheduledForDeletion).
func reusableProject(ctx context.Context, userID string, existing *db.Project) error {
	if authz.CanWriteProject(ctx, userID, existing) {
		return nil
	}
	if existing.DeleteAfter != nil && ownsDeleted(ctx, userID, existing) {
		return svcerr.WithReason(svcerr.FailedPrecondition(fmt.Sprintf(
			"you deleted the project %q that uses this path or repository; it can be restored until %s. Restore it ('reliant project restore %s'), or delete it for good ('reliant project delete --now %s'), to add it again",
			existing.Name, existing.DeleteAfter.UTC().Format("2006-01-02 15:04 MST"), existing.ID, existing.ID)), ReasonProjectScheduledForDeletion)
	}
	return svcerr.AlreadyExists("a project you can no longer access already uses this path or repository")
}

// attachExisting records the folder at path on the machine as existing's
// checkout there (CreateProject with daemon_id found the project), unless the
// project is already on that machine.
func (s *Service) attachExisting(ctx context.Context, userID, daemonID string, existing *db.Project, path string) (*connect.Response[reliantv1.CreateProjectResponse], error) {
	prior, err := s.checkoutOn(ctx, existing.ID, daemonID)
	if err != nil {
		return nil, err
	}
	if prior != nil {
		return nil, svcerr.WithMetadata(svcerr.WithMetadata(svcerr.WithReason(
			svcerr.AlreadyExists(fmt.Sprintf("a project already exists for this folder: %q is on %s at %s",
				existing.Name, s.machineName(ctx, daemonID), prior.Path)),
			errreason.ProjectCheckedOutElsewhere), errreason.ExistingProjectIDHeader, existing.ID),
			errreason.ResolvedDaemonIDHeader, daemonID)
	}
	if err := s.recordCheckout(ctx, userID, daemonID, existing, path, existing.DefaultBranch); err != nil {
		return nil, err
	}
	projectfacts.LearnForgeName(ctx, s.deps.Router, s.deps.Repo, userID, daemonID, existing.ID, path)
	projectfacts.RefreshForgeApps(ctx, s.deps.Router, s.deps.Repo, userID, daemonID, existing.ID, path, 0)
	return connect.NewResponse(&reliantv1.CreateProjectResponse{
		Project:       s.projectToProto(existing),
		ProjectDaemon: s.checkoutProto(ctx, justRecorded(existing.ID, daemonID, path, existing.DefaultBranch)),
		Attached:      true,
	}), nil
}

// noCheckoutPathPrefix starts the path of every project with no checkout:
// the project's id under it, so the path is unique per project (projects are
// unique per org, user and path) and says what it is wherever it is shown.
// It names no folder, and nothing makes one (projects.no_checkout).
const noCheckoutPathPrefix = "/reliant/no-checkout/"

// createNoCheckoutProject is CreateProject with no_checkout: a project that
// lives only in Reliant. No machine is asked anything. It writes the project
// row (no_checkout, not a git repository, no remote), its main worktree (the
// checkout a no-machine chat binds to) and the seed config row, as a
// machine-made project gets, so its chats, runs and automations start at once
// with no machine.
func (s *Service) createNoCheckoutProject(ctx context.Context, userID string, msg *reliantv1.CreateProjectRequest) (*connect.Response[reliantv1.CreateProjectResponse], error) {
	name := strings.TrimSpace(msg.GetName())
	switch {
	case name == "":
		return nil, svcerr.InvalidArgument("name is required")
	case msg.GetPath() != "":
		return nil, svcerr.InvalidArgument("a project with no checkout has no folder: leave path empty")
	case msg.GetDaemonId() != "":
		return nil, svcerr.InvalidArgument("a project with no checkout is on no machine: leave daemon_id unset")
	}
	orgID, err := s.actingOrg(ctx, userID, msg.GetOrgId())
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	id := uuid.New().String()
	defaultBranch := "main"
	if b := strings.TrimSpace(msg.GetDefaultBranch()); b != "" {
		defaultBranch = b
	}
	// Named by the project's id, never a folder: nothing is sent anywhere.
	path := noCheckoutPathPrefix + id
	project := &db.Project{
		ID:            id,
		UserID:        userID,
		Name:          name,
		Path:          path,
		Description:   msg.Description,
		IsGitRepo:     false,
		DefaultBranch: &defaultBranch,
		OrgID:         orgID,
		NoCheckout:    true,
		CreatedAt:     now,
		UpdatedAt:     now,
		LastActive:    now,
	}
	if err := s.deps.Repo.CreateProject(ctx, project); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to create project"))
	}

	// The main worktree is where every no-machine chat binds
	// (launch.ResolveChatWorktreeID): without it no chat can start here.
	mainWorktree := &db.Worktree{
		ID:         uuid.New().String(),
		Name:       defaultBranch,
		Path:       path,
		Branch:     defaultBranch,
		BaseBranch: defaultBranch,
		ProjectID:  project.ID,
		Status:     int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE),
		IsMain:     true,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}
	if err := s.deps.Repo.CreateWorktree(ctx, mainWorktree); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to create the project's main worktree"))
	}
	// The seed config row lets workflows start with no machine to sync
	// one; with no checkout, it is the project's config for good.
	if err := s.deps.ProjectConfigs.UpsertProjectConfigRecord(ctx, &db.ProjectConfigRecord{ProjectID: project.ID, DaemonID: projectconfig.SeedDaemonID}); err != nil {
		logging.ErrorContext(ctx, "Failed to seed project config record", "error", err, "project_id", project.ID)
	}
	logging.InfoContext(ctx, "Created a project with no checkout", "project_id", project.ID, "user_id", userID)
	return connect.NewResponse(&reliantv1.CreateProjectResponse{Project: s.projectToProto(project)}), nil
}
