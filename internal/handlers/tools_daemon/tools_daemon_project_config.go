package tools_daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/gitremote"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/ospath"
	cfgpkg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/projectfacts"
)

func (s *Service) handleProjectDiscovery(ctx context.Context, conn *daemonConnection, discovery *reliantv1.ProjectDiscovery) error {
	if discovery == nil {
		return nil
	}

	paths := make([]string, 0, len(discovery.Projects))
	projectsByPath := make(map[string]*reliantv1.DiscoveredProject, len(discovery.Projects))
	seen := make(map[string]struct{})
	for _, p := range discovery.Projects {
		if p == nil {
			continue
		}
		path := normalizeProjectPath(p.Path)
		if path == "" {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		paths = append(paths, path)
		projectsByPath[path] = p
	}
	sort.Strings(paths)

	daemon, err := s.deps.Repo.GetDaemon(ctx, conn.daemonID)
	if err != nil {
		logging.DebugContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Project discovery ignored for unknown daemon", "daemonID", conn.daemonID)
		return nil
	}

	projectPathsJSON, err := jsonStringSlicePtr(paths)
	if err != nil {
		return fmt.Errorf("failed to encode discovered project paths: %w", err)
	}
	daemon.ProjectPaths = projectPathsJSON
	if err := s.deps.Repo.UpsertDaemon(ctx, daemon); err != nil {
		return err
	}

	for _, path := range paths {
		discovered := projectsByPath[path]
		// One unresolvable path must not abandon the rest of the daemon's
		// projects, so this logs and moves on rather than returning.
		if _, err := s.ensureOwnedProjectForPath(ctx, conn, path, discovered); errors.Is(err, errProjectDetached) {
			continue
		} else if err != nil {
			logging.ErrorContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Skipped discovered project that could not be resolved",
				"error", err, "projectPath", path, "daemonID", conn.daemonID, "userID", conn.userID)
			continue
		}

		if sendErr := s.sendLoadAndWatchProjectConfig(ctx, conn, path, true); sendErr != nil {
			logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Failed requesting config load/watch for discovered project",
				"error", sendErr,
				"projectPath", path,
				"daemonID", conn.daemonID,
			)
		}
	}

	return nil
}

func (s *Service) handleLoadProjectConfigsResponse(ctx context.Context, conn *daemonConnection, resp *reliantv1.LoadProjectConfigsResponse) error {
	if resp == nil {
		return nil
	}
	if strings.TrimSpace(resp.Error) != "" {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Daemon returned load_project_configs error",
			"requestID", resp.RequestId,
			"error", resp.Error,
			"daemonID", conn.daemonID,
		)
		return nil
	}
	if resp.Snapshot == nil {
		return nil
	}

	return s.persistProjectConfigSnapshot(ctx, conn, resp.Snapshot, true)
}

func (s *Service) handleFileSystemChanged(ctx context.Context, conn *daemonConnection, msg *reliantv1.FileSystemChanged) error {
	if msg == nil {
		return nil
	}

	projectPath := normalizeProjectPath(msg.ProjectPath)
	if projectPath == "" {
		return nil
	}

	// Scoped by user: `projects` is UNIQUE on (org, user_id, path), so a path-only
	// lookup can return another user's row for the same directory and this
	// would emit a refetch naming a project the connected user cannot see.
	// And by the machine's org: the same path may be a project in each of
	// the user's orgs, and this machine holds only its own org's.
	scope, _, err := s.machineProjectScope(ctx, conn)
	if err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" could not tell which organization's projects the machine holds; ignoring a filesystem change",
			"error", err, "daemonID", conn.daemonID, "path", projectPath)
		return nil
	}
	// What the machine had on record before this change is settled below. A
	// failed read leaves none, and the lookups fall back.
	checkouts, err := s.deps.Installs.ListProjectDaemonsForDaemon(ctx, conn.daemonID)
	if err != nil {
		logging.WarnContext(ctx, "could not read the machine's checkouts; finding a changed project by its creation path",
			"error", err, "daemon_id", conn.daemonID)
	}
	project := s.projectForAnnouncedPath(ctx, conn, projectPath, scope, checkouts)
	if project == nil {
		return nil // project might not exist yet, that's fine
	}

	// The checkout's nested repositories are cloned into it now that its
	// root is there, and the row is settled when they are
	// (tools_daemon_nested_clone.go), not here.
	// A checkout with nested repositories that all settled is settled from
	// them: failed when one did not clone, so a repeated announcement never
	// turns a checkout missing one into installed. A failed read settles
	// nothing: the next connect does.
	nested, err := s.deps.Installs.ListProjectDaemonReposForPair(ctx, project.ID, conn.daemonID)
	if err != nil {
		logging.WarnContext(ctx, "could not read a checkout's nested repositories; not settling it (the next connect does)",
			"error", err, "project_id", project.ID, "daemon_id", conn.daemonID)
		return nil
	}
	if hasUnsettledNestedRepos(nested) {
		s.cloneNestedReposAsync(ctx, conn, project.ID, projectPath, func(context.Context) (bool, error) { return true, nil })
		return s.deps.Refetch.EmitUserRefetch(ctx, conn.userID, db.RefetchFileTree, db.RefetchOpts{
			ProjectID: &project.ID,
		})
	}
	if nestedFailureReason(nested) != "" {
		settleNestedCheckout(ctx, nestedCloneAdapter{s.deps.Repo, s.deps.Installs}, project.ID, conn.daemonID, nested, scope)
		return s.deps.Refetch.EmitUserRefetch(ctx, conn.userID, db.RefetchFileTree, db.RefetchOpts{
			ProjectID: &project.ID,
		})
	}

	// A clone dispatched by CreateProjectFromRepo left a project_daemons row
	// in "installing". This announcement is the daemon saying the directory
	// now exists, so the row is settled here.
	//
	// Matched by (project, daemon) rather than by request id: unlike the
	// failure path, FileSystemChanged carries no request id — only the path
	// — and the path is exactly what the queued row recorded. The project
	// was found in the machine's scope above, but that read is not the
	// write: the org is re-read under the project's row lock, so a move out
	// of the machine's org that landed since settles nothing here.
	installed, err := s.deps.Repo.MarkProjectDaemonInstalledInScope(ctx, project.ID, conn.daemonID, scope)
	if err != nil {
		logging.WarnContext(ctx, "could not settle queued clone after filesystem change",
			"error", err, "project_id", project.ID, "daemon_id", conn.daemonID)
	} else if installed && !wasInstalled(checkouts, project.ID) {
		// The clone just SUCCEEDED on this daemon, which means forge.yaml is
		// on its disk right now. Read the project's forge name here rather
		// than waiting for someone to open the Forge tab with a daemon
		// online — see forge_name_learn.go for why that wait was the bug.
		//
		// Only then: this message also arrives for every burst of file
		// changes in an installed checkout, and a name changed there comes
		// with the config sync the daemon runs beside the file watcher
		// (recordSnapshotForgeFacts).
		s.learnForgeNameForProject(ctx, conn, project, projectPath)
	}

	return s.deps.Refetch.EmitUserRefetch(ctx, conn.userID, core.RefetchFileTree, core.RefetchOpts{
		ProjectID: &project.ID,
	})
}

// projectForAnnouncedPath is the user's project whose checkout on this
// machine is at path, in the machine's scope, or nil.
//
// The machine's own checkout row is read first: a project set up on a second
// machine lives at that machine's path (a Linux host's, for a project added
// on a Mac), which is not the project's creation path, so a lookup by
// projects.path alone never found it and its clone sat installing until a
// connect's stale-clone pass. The creation path is the fallback, for a
// checkout this machine has no row for yet. checkouts is the machine's rows.
func (s *Service) projectForAnnouncedPath(ctx context.Context, conn *daemonConnection, path string, scope *core.OrgScope, checkouts []*core.ProjectDaemon) *db.Project {
	for _, row := range checkouts {
		if row == nil || normalizeProjectPath(row.Path) != path {
			continue
		}
		project, err := s.deps.Access.GetProjectWithUserCheck(ctx, row.ProjectID, conn.userID)
		if err == nil && project != nil && scope.Includes(project.OrgID) {
			return project
		}
	}
	project, err := s.deps.Projects.GetProjectByPathAndUserInScope(ctx, path, conn.userID, scope)
	if err != nil {
		return nil
	}
	return project
}

// wasInstalled reports whether checkouts, a machine's rows, has the project's
// checkout installed.
func wasInstalled(checkouts []*core.ProjectDaemon, projectID string) bool {
	return slices.ContainsFunc(checkouts, func(row *core.ProjectDaemon) bool {
		return row != nil && row.ProjectID == projectID && row.InstallState == core.ProjectInstallInstalled
	})
}

// learnForgeNameForProject reads forge.yaml's `name` off the daemon that just
// finished a clone and persists it on the project row.
//
// Dispatched onto its own goroutine, NOT awaited: this runs on the
// connection's inbound state worker, and waiting on a daemon round trip there
// would stall every other state message from this daemon until the command
// returned or timed out (see forge_name_learn.go). The settle it follows is
// already committed, so nothing depends on the answer.
//
// conn.done bounds the goroutine: a daemon that disconnects mid-read releases
// it rather than leaving it parked on a response that can no longer arrive.
//
// path is where the daemon announced the checkout: its path ON THAT MACHINE,
// which is the one to read forge.yaml at.
func (s *Service) learnForgeNameForProject(ctx context.Context, conn *daemonConnection, project *db.Project, path string) {
	s.readForgeFactsAsync(ctx, conn, project, path, 0)
}

// readForgeFactsAsync is learnForgeNameForProject with the forge-app refresh
// skipped while every repo had a complete scan within appsStaleAfter (0
// always asks; projectfacts.RefreshForgeApps).
func (s *Service) readForgeFactsAsync(ctx context.Context, conn *daemonConnection, project *db.Project, path string, appsStaleAfter time.Duration) {
	if conn == nil || project == nil {
		return
	}
	go func() {
		// Deliberately detached from the message's ctx, which is scoped to
		// handling one DaemonMessage and is cancelled as soon as this
		// handler returns. Bounded by the command timeout and by conn.done.
		readCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		defer cancel()
		go func() {
			select {
			case <-conn.done:
				cancel()
			case <-readCtx.Done():
			}
		}()
		s.readForgeFacts(readCtx, conn, project, path, appsStaleAfter)
	}()
}

func (s *Service) readForgeFacts(ctx context.Context, conn *daemonConnection, project *db.Project, path string, appsStaleAfter time.Duration) {
	sender := connCommandSender{svc: s, conn: conn}
	projectfacts.LearnForgeName(ctx, sender,
		s.deps.Repo, conn.userID, conn.daemonID, project.ID, path)
	projectfacts.RefreshForgeApps(ctx, sender,
		s.deps.Repo, conn.userID, conn.daemonID, project.ID, path, appsStaleAfter)
}

// connCommandSender adapts one daemon CONNECTION to the ForgeNameReader that
// projectfacts.LearnForgeName declares.
//
// It targets the connection directly rather than resolving the user's default
// daemon: the checkout exists on the machine that just cloned it, and a user
// with two daemons would otherwise have forge.yaml read off the wrong disk.
type connCommandSender struct {
	svc  *Service
	conn *daemonConnection
}

func (c connCommandSender) SendDaemonCommandToDaemon(
	ctx context.Context, _, _, commandType string, payload []byte, timeoutMs int32,
) ([]byte, error) {
	resp, err := c.svc.sendCommandToConn(ctx, c.conn, &reliantv1.DaemonCommandRequest{
		RequestId:   uuid.NewString(),
		CommandType: commandType,
		Payload:     payload,
		TimeoutMs:   timeoutMs,
	})
	if err != nil {
		return nil, err
	}
	if !resp.GetSuccess() {
		msg := strings.TrimSpace(resp.GetErrorMessage())
		if msg == "" {
			msg = "the daemon reported no reason"
		}
		return nil, fmt.Errorf("daemon command %s: %s", commandType, msg)
	}
	return resp.GetPayload(), nil
}

// cloneFailureReason keeps the stored reason bounded and non-empty. The
// daemon's message is user-safe by contract, but a clone that failed with no
// message at all must still read as failed rather than as a blank.
func cloneFailureReason(message string) string {
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return "the clone failed, but the machine reported no reason"
	}
	const maxReason = 500
	if len(trimmed) > maxReason {
		return trimmed[:maxReason]
	}
	return trimmed
}

// handleDaemonCommandFailed persists a DaemonCommandFailed announcement as a
// USER_UPDATE_TYPE_NOTIFICATION row. This is the only outcome signal for a
// command dispatched with no live RPC waiter (control-plane's fire-and-forget
// CloneRepo enqueues onto DAEMON_PENDING_COMMANDS and returns immediately —
// see gitcredential.svc.Clone) — the DaemonCommandResponse the daemon also
// sends has nowhere to go, since no pendingCommands channel was ever
// registered for a request id the API server never issued synchronously.
// Writing it to user_updates makes it replay to the client on reconnect,
// same as the success path in handleFileSystemChanged.
func (s *Service) handleDaemonCommandFailed(ctx context.Context, conn *daemonConnection, msg *reliantv1.DaemonCommandFailed) error {
	if msg == nil {
		return nil
	}

	// A clone dispatched by CreateProjectFromRepo has a project_daemons row
	// sitting in "installing". Resolve it here, or the project stays in that
	// state forever and the user is left watching a spinner for a clone that
	// already failed. Best-effort: the notification below is what the client
	// actually reacts to, and must be written either way.
	if msg.CommandType == "git.clone" && msg.RequestId != "" {
		if err := s.deps.Installs.ResolveQueuedProjectDaemon(ctx, msg.RequestId, cloneFailureReason(msg.ErrorMessage)); err != nil {
			logging.WarnContext(ctx, "could not mark queued clone failed",
				"error", err, "request_id", msg.RequestId)
		}
	}

	data, err := json.Marshal(map[string]string{
		"reason":       "daemon_command_failed",
		"command_type": msg.CommandType,
		"request_id":   msg.RequestId,
		"error":        msg.ErrorMessage,
	})
	if err != nil {
		return fmt.Errorf("marshaling daemon command failure notification: %w", err)
	}

	return s.deps.Repo.CreateUserUpdate(ctx, &db.UserUpdate{
		UserID:     conn.userID,
		UpdateType: db.UserUpdateNotification,
		EntityType: db.EntityTypeSystem,
		EntityID:   msg.CommandType,
		Data:       data,
	})
}

func (s *Service) handleProjectConfigDelta(ctx context.Context, conn *daemonConnection, delta *reliantv1.ProjectConfigDelta) error {
	if delta == nil {
		return nil
	}

	projectPath := normalizeProjectPath(delta.ProjectPath)
	if projectPath == "" {
		return nil
	}

	project, err := s.ensureOwnedProjectForPath(ctx, conn, projectPath, nil)
	if errors.Is(err, errProjectPathDismissed) || errors.Is(err, errNotAnImplicitProject) {
		s.unwatchDismissedPath(conn, projectPath)
		return nil
	}
	if errors.Is(err, errProjectDetached) {
		return nil
	}
	if err != nil {
		return err
	}

	applyUpdate, err := s.shouldApplyProjectConfigUpdate(ctx, project.ID, conn.daemonID, delta.DaemonTimestampUnixMs)
	if err != nil {
		return err
	}
	if !applyUpdate {
		return nil
	}

	if snapshot := delta.SnapshotIfCompacted; snapshot != nil {
		if snapshot.ProjectPath == "" {
			snapshot.ProjectPath = projectPath
		}
		return s.persistProjectConfigSnapshot(ctx, conn, snapshot, false)
	}

	return s.SendLoadProjectConfigs(ctx, conn.userID, conn.daemonID, projectPath, uuid.New().String())
}

// daemonRuntimeTypeFromLabels extracts the daemon's runtime/sandbox type
// ("kata", "gvisor", ...) from its registration labels. Returns nil when the
// label is absent or empty (local/unknown daemons), so it persists as NULL.
func daemonRuntimeTypeFromLabels(labels map[string]string) *string {
	rt := strings.TrimSpace(labels[cfgpkg.DaemonRuntimeTypeLabelKey])
	if rt == "" {
		return nil
	}
	return &rt
}

func (s *Service) persistProjectConfigSnapshot(ctx context.Context, conn *daemonConnection, snapshot *reliantv1.ProjectConfigSnapshot, force bool) error {
	if snapshot == nil {
		return nil
	}

	projectPath := normalizeProjectPath(snapshot.ProjectPath)
	if projectPath == "" {
		return nil
	}

	project, err := s.ensureOwnedProjectForPath(ctx, conn, projectPath, nil)
	if errors.Is(err, errProjectPathDismissed) || errors.Is(err, errNotAnImplicitProject) {
		s.unwatchDismissedPath(conn, projectPath)
	}
	if errors.Is(err, errProjectDetached) {
		logging.DebugContext(ctx, "[ToolsDaemon] Dropped a config snapshot of a project detached from this machine",
			"projectPath", projectPath, "daemonID", conn.daemonID)
		return nil
	}
	if err != nil {
		// Dropping a snapshot is NOT recoverable by waiting: runProjectWatcher
		// suppresses any delta whose content hash matches the last one it SENT,
		// so the daemon will not re-offer this snapshot until the files on disk
		// change or it reconnects. Everything downstream (skills, MCP, memory)
		// therefore stays empty indefinitely. Log it as the data loss it is —
		// the previous "project not found for path" wording sent debugging
		// after a missing row when the row existed and was merely unresolvable.
		logging.ErrorContext(ctx, "[ToolsDaemon] Dropped project config snapshot — no project resolvable for this daemon's user",
			"error", err,
			"projectPath", projectPath,
			"daemonID", conn.daemonID,
			"userID", conn.userID)
		return err
	}

	record := &db.ProjectConfigRecord{
		ProjectID:            project.ID,
		DaemonID:             conn.daemonID,
		UserConfigYAML:       bytesToStringPtr(snapshot.UserConfigYaml),
		ProjectConfigYAML:    bytesToStringPtr(snapshot.ProjectConfigYaml),
		LocalConfigYAML:      bytesToStringPtr(snapshot.LocalConfigYaml),
		GlobalMemoryMD:       bytesToStringPtr(snapshot.GlobalMemoryMd),
		ProjectMemoryMD:      bytesToStringPtr(snapshot.ProjectMemoryMd),
		MCPConfigs:           flattenMCPConfigs(snapshot.McpConfigs),
		ProjectWorkflowsJSON: flattenIndexedWorkflows(snapshot.Workflows),
		ProjectPresetsJSON:   flattenIndexedPresets(snapshot.Presets),
		ProjectScenariosJSON: flattenIndexedScenarios(snapshot.Scenarios),
		ProjectSkillsJSON:    flattenIndexedSkills(snapshot.Skills),
		RepoMemoriesJSON:     flattenRepoMemories(snapshot.RepoMemoriesMd),
		RuntimeType:          daemonRuntimeTypeFromLabels(conn.labels),
		RepoStatesJSON:       flattenRepoStates(snapshot.RepoStates),
		PushedAt:             daemonTimestampToTime(snapshot.DaemonTimestampUnixMs),
	}

	// The workflows and presets replace this machine's catalog only; the
	// record carries their union over every machine (SyncProjectConfigSnapshot),
	// so a machine without a checkout cannot erase another machine's. Unless
	// forced, a snapshot no newer than this machine's last push is dropped
	// there, under the same lock that writes it. So is one of a project that
	// left the machine's scope, or lost its checkout record on the machine
	// (a detach, the machine-org cleanup), since it was resolved above: the
	// store re-decides both under the project's locks.
	scope, _, err := s.machineProjectScope(ctx, conn)
	if err != nil {
		return err
	}
	stored, err := s.deps.Catalogs.SyncProjectConfigSnapshot(ctx, record, force, scope)
	if err == nil && !stored {
		logging.DebugContext(ctx, "[ToolsDaemon] Config snapshot not stored: stale, or the project is no longer held on this machine",
			"projectID", project.ID, "daemonID", conn.daemonID)
	}
	if err == nil && stored {
		s.recordSnapshotForgeFacts(ctx, conn, project, projectPath, snapshot)
		// The checkout's git flag rides on the snapshot (tools_daemon_git_flag.go).
		s.reconcileSnapshotGitRepo(ctx, conn, project, projectPath, snapshot)
		// So do the machine's memory files (tools_daemon_file_memories.go).
		s.importSnapshotFileMemories(ctx, conn, project, snapshot)
	}
	return err
}

// ensureOwnedProjectForPath resolves the connected daemon's project row for a
// path, creating it when the daemon has discovered a directory this user has no
// project for yet.
//
// The lookup MUST be scoped by user. `projects` is UNIQUE on (org, user_id, path),
// NOT on path — the same directory legitimately carries one row per user, and a
// path-only `SELECT ... WHERE path = $1` then returns an arbitrary one of them.
// Signing in under a second identity (e.g. dev session -> GitHub OAuth) is
// enough to produce the collision on a single developer's machine.
//
// The failure that motivated this was silent and total: the path-only lookup
// returned the OTHER user's row, the ownership check below rejected it, and the
// caller logged "project not found for path" and DROPPED the snapshot — for a
// project that existed and was created 200ms earlier. The seed row that
// CreateProject writes (all columns NULL) therefore stayed empty forever, so
// every CallLLM against that project saw a 0-entry skill catalog and failed
// preload with "the project config snapshot has not filled yet; retrying" — a
// message that promises a transient condition the pipeline could never clear.
// Both rejections below return an ERROR rather than (nil, nil). A (nil, nil)
// return is what made the incident above silent: it obliged every caller to
// invent its own meaning for a nil project, and two of the three chose to
// return nil and move on, so a rejected path produced a dropped snapshot and
// one Warn line nobody was looking for. An error cannot be ignored by
// accident. Neither branch is reachable in normal operation — all three
// callers pass a path through normalizeProjectPath first — so making them
// loud costs nothing and turns a protocol violation into a visible failure.
func (s *Service) ensureOwnedProjectForPath(ctx context.Context, conn *daemonConnection, path string, discovered *reliantv1.DiscoveredProject) (*db.Project, error) {
	// ospath, not filepath: this path names a directory on the DAEMON, which
	// may be Windows while this server is Linux. Under filepath.IsAbs every
	// `C:\...` path was judged relative, so a Windows daemon hit exactly the
	// silent-drop path described above on every snapshot it ever sent.
	if !ospath.IsAbs(path) {
		return nil, fmt.Errorf("daemon reported a non-absolute project path %q", path)
	}
	if conn == nil || strings.TrimSpace(conn.userID) == "" {
		return nil, fmt.Errorf("cannot resolve project %q: the daemon connection carries no user", path)
	}

	// The machine's own checkouts come first. projects.path is where a
	// project was CREATED, on whichever machine created it; a machine whose
	// checkout of it is elsewhere (cloned or attached at another path) pushes
	// that path, and looked up by creation path alone it read as a brand-new
	// project — a duplicate of one the machine already holds.
	//
	// The whole resolution (the machine's detachments, its checkout at the
	// path, the creation-path lookup and the project created on a miss) runs
	// under the machine's checkout lock, which DetachProjectFromDaemon takes
	// too, so it sees a detach whole or not at all. Read without it, a detach
	// committing between the detachment read and the checkout read (deleting
	// the checkout, recording the detachment) left both reads empty, and a
	// checkout at a path other than projects.path then read as a brand-new
	// project: the detached folder came back as a duplicate, under an ID the
	// per-project detachment checks downstream cannot recognize.
	var (
		project    *db.Project
		unrecorded bool
	)
	resolve := func(ctx context.Context) error {
		var err error
		project, unrecorded, err = s.resolveProjectForPath(ctx, conn, path, discovered)
		return err
	}
	var err error
	if strings.TrimSpace(conn.daemonID) == "" {
		err = resolve(ctx)
	} else {
		err = s.deps.Checkouts.WithMachineCheckoutsLocked(ctx, conn.daemonID, resolve)
	}
	var lost *lostProjectCreateError
	if errors.As(err, &lost) {
		// The lost race with a concurrent create (UNIQUE (org, user_id, path)):
		// the failed insert rolled the locked transaction back, and re-reading
		// our own row is what makes it idempotent rather than fatal. Read back
		// scoped for the same reason the first lookup is: an unscoped read can
		// hand us a DIFFERENT user's row for this path.
		scope, _, scopeErr := s.machineProjectScope(ctx, conn)
		if scopeErr != nil {
			return nil, fmt.Errorf("failed to create discovered project %s: %w", path, lost.err)
		}
		project, err = s.deps.Projects.GetProjectByPathAndUserInScope(ctx, path, conn.userID, scope)
		remote := discoveredRemote(discovered)
		otherCode := err == nil && holdsOtherCode(project, remote)
		if err != nil || otherCode {
			// Or the winner was another machine's discovery of the same
			// repository at its own path, whose remote_url this create's
			// collided with: this folder joins it, as it would have had the
			// winner committed first.
			project, err = s.joinLostRepositoryRace(ctx, conn, remote, scope)
		}
		if otherCode && err == nil && project == nil {
			return nil, errProjectPathOtherRepository
		}
		if err != nil || project == nil {
			return nil, fmt.Errorf("failed to create discovered project %s: %w", path, lost.err)
		}
		// The winner is usually another machine's discovery of the same
		// folder, which recorded only its own checkout: this machine holds
		// the project too, and is recorded below like any it found, so its
		// config snapshots are stored without waiting for a reconnect.
		held, err := s.machineHoldsProject(ctx, conn, project.ID)
		if err != nil {
			return nil, err
		}
		unrecorded = !held
	} else if err != nil {
		return nil, err
	}

	// The machine that reported it holds it, at this path: its own
	// project_daemons row, which every chat in the project resolves its
	// directory from, and without which its config snapshots are not stored
	// (SyncProjectConfigSnapshot). That is a project the resolution just
	// created, or an existing one of the machine's org found by its creation
	// path that the machine has no record of — the folder appeared after the
	// connect reconcile ran. Without it the project would have no checkout,
	// and no synced config, on record until the machine next connected.
	// Recorded after the locked resolution committed: it takes the project's
	// catalog lock, which is never taken under the machine's. Through
	// RecordObservedProjectDaemonInScope, so it keeps that write's guards: a
	// detach that committed since (the resolution refused one it saw), a
	// move out of the machine's org or a deletion schedule records nothing.
	if unrecorded && strings.TrimSpace(conn.daemonID) != "" {
		scope, _, scopeErr := s.machineProjectScope(ctx, conn)
		if scopeErr != nil {
			return nil, scopeErr
		}
		if _, err := s.deps.Repo.RecordObservedProjectDaemonInScope(ctx, project.ID, conn.daemonID, path, nil, scope); err != nil {
			logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Failed to record the discovering machine's checkout; reconcile will heal it",
				"error", err, "projectID", project.ID, "daemonID", conn.daemonID)
		}
	}

	// Reconcile the cached git flag against what daemon discovery actually
	// observed on disk (bidirectional; see projectfacts.ReconcileGitRepo).
	if discovered != nil && project != nil {
		if updateErr := projectfacts.ReconcileGitRepo(ctx, s.deps.Repo, project, discovered.IsGitRepo); updateErr != nil {
			logging.WarnContext(ctx, "ensureOwnedProjectForPath: failed to update git status", "error", updateErr, "projectID", project.ID)
		}
	}

	return project, nil
}

// lostProjectCreateError is resolveProjectForPath's answer when its insert
// of a discovered project failed, most likely a concurrent create of the
// same (org, user_id, path): returned from the locked transaction, it rolls it
// back, so the caller can re-read the row on a fresh connection.
type lostProjectCreateError struct{ err error }

func (e *lostProjectCreateError) Error() string { return e.err.Error() }
func (e *lostProjectCreateError) Unwrap() error { return e.err }

// resolveProjectForPath is ensureOwnedProjectForPath's resolution, with ctx
// carrying the machine's checkout lock when the connection names a machine:
// the machine's detachments, then its own checkout at path, then the user's
// project created at path, then a new project for it. unrecorded reports a
// project the machine has no checkout record of: the one created, or the
// user's project found by its creation path that the machine has none of.
//
// A creation path match is not taken when the machine has no record of the
// project and reports the folder as another repository's (holdsOtherCode): the
// folder may still join the project of its own repository, and otherwise is
// nobody's (errProjectPathOtherRepository).
//
// Every match, and the project created, is in the machine's org (scope; its
// owner's default org's when the machine's org is not known): the same path
// may be a project in each of the user's orgs, and a machine holds only its
// own org's. The scope, and with it the owner's live membership of the
// machine's org, is decided here, inside the locked transaction the create
// runs in: an owner who left the org resolves and creates nothing
// (authz.ErrMachineOwnerNotMember).
func (s *Service) resolveProjectForPath(ctx context.Context, conn *daemonConnection, path string, discovered *reliantv1.DiscoveredProject) (*db.Project, bool, error) {
	scope, _, err := s.machineProjectScope(ctx, conn)
	if err != nil {
		return nil, false, err
	}
	detached, err := s.detachedProjects(ctx, conn.daemonID)
	if err != nil {
		return nil, false, err
	}
	// The machine's checkout at path wins over a detachment recorded at the
	// same path: the user can detach project A from a folder and then attach
	// project B to it, and A's detachment must not drop B's reports. A pair
	// never has both a checkout and a detachment (recording one clears the
	// other), so a checkout here is never one the user detached.
	if own, err := s.machineCheckoutAt(ctx, conn, path, scope); err != nil {
		return nil, false, err
	} else if own != nil {
		return own, false, nil
	}
	if detached.path(path) {
		return nil, false, errProjectDetached
	}

	// The repository the folder is a checkout of, "" when the daemon did
	// not say: a snapshot or delta, or a daemon older than
	// DiscoveredProject.remote_url.
	remote := discoveredRemote(discovered)

	project, err := s.deps.Projects.GetProjectByPathAndUserInScope(ctx, path, conn.userID, scope)
	if err == nil && project != nil && detached.project(project.ID) {
		// Found by its creation path, but the user detached it from this
		// machine (at another path, or this one).
		return nil, false, errProjectDetached
	}
	// The path is taken by a project whose repository this folder is not:
	// no project can be created here (UNIQUE (org, user_id, path)).
	pathTaken := false
	if err == nil {
		held, err := s.machineHoldsProject(ctx, conn, project.ID)
		if err != nil {
			return nil, false, err
		}
		if held || !holdsOtherCode(project, remote) {
			return project, !held, nil
		}
		logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" A discovered folder at a project's path is a checkout of another repository; not taking it for the project's",
			"projectID", project.ID, "daemonID", conn.daemonID, "projectPath", path,
			"projectRemote", gitremote.Redacted(deref(project.RemoteURL)), "folderRemote", gitremote.Redacted(remote))
		pathTaken = true
	} else if !isNotFoundErr(err) {
		return nil, false, err
	}

	// Past here the folder is no project of the user's yet, and what follows
	// makes it one: joined to a project of its repository as this machine's
	// checkout, or created. Neither happens for a folder Reliant, an agent
	// or a tool made for itself (scratch, worktrees, caches, temp, the home
	// directory): an agent's clone in its scratch directory is not the
	// machine's checkout of the project, and not a project of its own.
	if reason := implicitProjectRefusal(path); reason != "" {
		logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Not making a reported folder a project: it is "+reason,
			"projectPath", path, "daemonID", conn.daemonID, "userID", conn.userID)
		return nil, false, errNotAnImplicitProject
	}

	// A checkout of a repository the user already has as a project — on
	// another machine, at another path — is that project, here: the
	// machine's checkout of it is recorded at this path (unrecorded), and no
	// second project is made. Matched by repository (projects.remote_key),
	// so the SSH form one machine reports and the HTTPS form another does
	// are one repository. A daemon older than DiscoveredProject.remote_url
	// reports none, and its folder is resolved by path alone, as before.
	var remoteClaimed bool
	if remote != "" {
		joined, claimed, err := s.repositoryProjectToJoin(ctx, conn, remote, scope, detached)
		if err != nil {
			return nil, false, err
		}
		if joined != nil {
			return joined, true, nil
		}
		remoteClaimed = claimed
	}
	if pathTaken {
		return nil, false, errProjectPathOtherRepository
	}

	// A folder whose project the user deleted stays theirs to recreate:
	// the machine keeps reporting it (its config watcher, its working
	// directory), and read as new it would bring the project back.
	if dismissed, err := s.pathDismissed(ctx, conn, path, scope); err != nil {
		return nil, false, err
	} else if dismissed {
		return nil, false, errProjectPathDismissed
	}

	// ospath.Base, not filepath.Base: on a Linux server the latter returns
	// `C:\Users\sean\src\proj` whole, so a Windows daemon's discovered
	// project would be named after its entire path.
	name := ospath.Base(path)
	isGitRepo := false
	if discovered != nil {
		if strings.TrimSpace(discovered.Name) != "" {
			name = strings.TrimSpace(discovered.Name)
		}
		isGitRepo = discovered.IsGitRepo
	}

	now := time.Now().UTC()
	if err := s.deps.Repo.CreateProject(ctx, &db.Project{
		ID:        uuid.New().String(),
		UserID:    conn.userID,
		Name:      name,
		Path:      path,
		IsGitRepo: isGitRepo,
		// The machine's org, when known: the project the machine reported
		// is one of its org's. Unknown, no org, as before (the backfill
		// stamps the owner's default later).
		OrgID: daemonStringPtrOrNil(conn.orgID),
		// The repository, so the next machine that reports a checkout of
		// it joins this project (above).
		RemoteURL:  s.newProjectRemote(ctx, conn, remote, remoteClaimed),
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}); err != nil {
		return nil, false, &lostProjectCreateError{err: err}
	}
	// Read back scoped for the same reason the first lookup is: an unscoped
	// read-back can hand us a DIFFERENT user's row for this path.
	project, err = s.deps.Projects.GetProjectByPathAndUserInScope(ctx, path, conn.userID, scope)
	if err != nil {
		return nil, false, err
	}
	// Every project has its main worktree from birth (ListWorktrees no
	// longer creates it as it reads). Best effort: the project stands.
	if err := s.deps.Repo.EnsureMainWorktree(ctx, project.ID); err != nil {
		logging.WarnContext(ctx, "failed to create the discovered project's main worktree", "error", err, "project_id", project.ID)
	}
	return project, true, nil
}

// errProjectPathDismissed is resolveProjectForPath's answer for a folder
// whose project the user deleted (project_path_dismissals): like a detached
// one, nothing is recorded for it, and the config watcher still reporting it
// is told to stop.
var errProjectPathDismissed = fmt.Errorf("the project at this path was deleted: %w", errProjectDetached)

// errProjectPathOtherRepository is resolveProjectForPath's answer for a
// folder at a project's path that is a checkout of another repository, which
// this machine has no project to join for. Quiet, like a detached one: nothing
// is recorded for it and it is not watched.
var errProjectPathOtherRepository = fmt.Errorf("the folder at this project's path is another repository: %w", errProjectDetached)

// holdsOtherCode reports whether a folder whose origin is remote is definitely
// not a checkout of project's repository. Only for a checkout not yet on
// record: an existing one is never judged by its remote.
func holdsOtherCode(project *db.Project, remote string) bool {
	return project != nil && gitremote.DifferentRepository(deref(project.RemoteURL), remote)
}

// pathDismissed reports whether the connection's user deleted a project at
// path in the org a project created for it would be in: the machine's, or
// the scope's when the machine's is not known.
func (s *Service) pathDismissed(ctx context.Context, conn *daemonConnection, path string, scope *core.OrgScope) (bool, error) {
	if s.deps.Dismissals == nil {
		return false, nil
	}
	keys := []string{strings.TrimSpace(conn.orgID)}
	if scope != nil && scope.OrgID != keys[0] {
		keys = append(keys, scope.OrgID)
	}
	return s.deps.Dismissals.ProjectPathDismissed(ctx, conn.userID, keys, path)
}

// unwatchDismissedPath tells the machine to stop watching the config of a
// folder whose project the user deleted, or one that never becomes a project
// implicitly (errNotAnImplicitProject), so it stops reporting it. Best
// effort: the gateway ignores its reports either way.
func (s *Service) unwatchDismissedPath(conn *daemonConnection, path string) {
	msg := &reliantv1.ServerMessage{Message: &reliantv1.ServerMessage_UnwatchProjectConfigs{
		UnwatchProjectConfigs: &reliantv1.UnwatchProjectConfigsRequest{ProjectPath: path},
	}}
	if err := s.sendToConn(conn, msg); err != nil {
		logging.Debug(LOG_PREFIX_TOOLS_DAEMON+" Could not unwatch a deleted project's folder", "error", err, "projectPath", path, "daemonID", conn.daemonID)
	}
}

// discoveredRemote is the git remote a daemon reported for a discovered
// folder, "" for none (or a daemon that predates the field).
func discoveredRemote(discovered *reliantv1.DiscoveredProject) string {
	if discovered == nil {
		return ""
	}
	return strings.TrimSpace(gitremote.StripCredentials(discovered.GetRemoteUrl()))
}

// repositoryProjectToJoin is the user's project, in scope, of the repository
// remote names (any form of its remote: projects.remote_key), when the
// connected machine's folder may join it as the machine's checkout of it.
// claimed reports that the user has a project of the repository at all, so a
// folder that may not join it is not given its remote either (newProjectRemote).
//
// It never joins — the folder falls back to the path rules, as before the key
// existed — when:
//   - the connection names no machine: there is no checkout to record;
//   - the machine already holds the project (at another path: one machine
//     holds one checkout of a project, and recording this folder would move
//     that checkout);
//   - the user detached the project from this machine: joining would undo it;
//   - the project is scheduled for deletion.
//
// Existing projects are never merged here, even when several match (a user's
// duplicates from before the key): the oldest is joined, the rest are the
// user's to merge.
func (s *Service) repositoryProjectToJoin(ctx context.Context, conn *daemonConnection, remote string, scope *core.OrgScope, detached machineDetachments) (*db.Project, bool, error) {
	project, err := s.deps.Projects.GetProjectByRemoteKeyAndUserInScope(ctx, remote, conn.userID, scope)
	if isNotFoundErr(err) || (err == nil && project == nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if strings.TrimSpace(conn.daemonID) == "" || detached.project(project.ID) || project.DeleteAfter != nil {
		return nil, true, nil
	}
	held, err := s.machineHoldsProject(ctx, conn, project.ID)
	if err != nil {
		return nil, false, err
	}
	if held {
		return nil, true, nil
	}
	logging.InfoContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" A discovered folder is a checkout of an existing project's repository; recording it as the machine's checkout",
		"projectID", project.ID, "daemonID", conn.daemonID, "remote", gitremote.Redacted(remote))
	return project, true, nil
}

// joinLostRepositoryRace is repositoryProjectToJoin for a create that lost a
// race (ensureOwnedProjectForPath): nil when there is no remote, or no
// project of it this machine may join.
func (s *Service) joinLostRepositoryRace(ctx context.Context, conn *daemonConnection, remote string, scope *core.OrgScope) (*db.Project, error) {
	if remote == "" {
		return nil, nil
	}
	detached, err := s.detachedProjects(ctx, conn.daemonID)
	if err != nil {
		return nil, err
	}
	project, _, err := s.repositoryProjectToJoin(ctx, conn, remote, scope, detached)
	return project, err
}

// newProjectRemote is the remote_url of a project created for a discovered
// folder: its remote, unless the user already has a project of the
// repository (claimed: the folder could not join it, so it stays a project
// of its own without the repository's identity, as before the key) or of
// that exact remote string in the org it is created in (the
// projects_org_user_remote_url_key index would refuse the row; a remote
// naming no host has no key, so only this check sees it). nil for none.
func (s *Service) newProjectRemote(ctx context.Context, conn *daemonConnection, remote string, claimed bool) *string {
	if remote == "" || claimed {
		return nil
	}
	var bucket *core.OrgScope // no org: every org's, as backfillProjectRemoteURL
	if conn.orgID != "" {
		bucket = &core.OrgScope{OrgID: conn.orgID}
	}
	if _, err := s.deps.Projects.GetProjectByRemoteURLAndUserInScope(ctx, remote, conn.userID, bucket); !isNotFoundErr(err) {
		return nil // taken, or unknown: the project is still made, without it
	}
	return &remote
}

// errProjectDetached is ensureOwnedProjectForPath's answer for a path, or a
// project, the user detached from the reporting machine: its discovery,
// snapshots and deltas are dropped, quietly — the folder is still on the
// machine's disk by design (DetachProjectFromDaemon), and its watcher runs
// until the machine reconnects without being asked to watch it.
var errProjectDetached = errors.New("project detached from this machine")

// machineDetachments is what the user detached from one machine.
type machineDetachments struct {
	projects map[string]bool
	paths    map[string]bool
}

func (d machineDetachments) project(id string) bool { return d.projects[id] }
func (d machineDetachments) path(p string) bool     { return d.paths[ospath.Clean(p)] }

// detachedProjects reads the machine's detachments; none for a connection
// that names no machine.
func (s *Service) detachedProjects(ctx context.Context, daemonID string) (machineDetachments, error) {
	out := machineDetachments{projects: map[string]bool{}, paths: map[string]bool{}}
	if strings.TrimSpace(daemonID) == "" {
		return out, nil
	}
	rows, err := s.deps.Checkouts.ListProjectDaemonDetachmentsForDaemon(ctx, daemonID)
	if err != nil {
		return out, err
	}
	for _, d := range rows {
		out.projects[d.ProjectID] = true
		out.paths[ospath.Clean(d.Path)] = true
	}
	return out, nil
}

// errMachineOrgUnresolved refuses org-sensitive work on a connection whose
// machine's org could not be read at connect (daemonConnection.orgUnresolved):
// matched as "no org", it would reach every org's projects. The next connect
// tries again.
var errMachineOrgUnresolved = errors.New("the machine's organization could not be read at connect; nothing org-sensitive runs on this connection")

// machineProjectScope is the scope of the projects the connected machine
// holds (authz.MachineScopeFor): its org's, or its owner's default org's when
// its org is not known; known reports which. A connection whose machine's
// org could not be read is errMachineOrgUnresolved.
//
// A machine of a known org holds that org's projects only while its owner is
// a live member of it, asked now (authz.MachineScopeFor), never kept from the
// connect: a machine stays connected after its owner leaves the org, and then
// it is authz.ErrMachineOwnerNotMember here — no scope at all, so nothing it
// reports creates, finds or records a project. Every caller asks it where it
// is about to act; resolveProjectForPath asks it inside the transaction its
// create runs in.
func (s *Service) machineProjectScope(ctx context.Context, conn *daemonConnection) (*core.OrgScope, bool, error) {
	if conn.orgUnresolved {
		return nil, false, errMachineOrgUnresolved
	}
	return authz.MachineScopeFor(ctx, conn.userID, conn.orgID)
}

// machineHoldsProject reports whether the connected machine has a checkout
// record of the project, at any path and in any install state.
func (s *Service) machineHoldsProject(ctx context.Context, conn *daemonConnection, projectID string) (bool, error) {
	if strings.TrimSpace(conn.daemonID) == "" {
		return false, nil
	}
	rows, err := s.deps.Installs.ListProjectDaemonsForDaemon(ctx, conn.daemonID)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row != nil && row.ProjectID == projectID {
			return true, nil
		}
	}
	return false, nil
}

// machineCheckoutAt is the user's project in scope whose checkout on the
// connected machine is recorded at path, nil when none is. Another org's
// project recorded there (before machines kept to their org; the reconcile
// detaches it) is not the machine's.
func (s *Service) machineCheckoutAt(ctx context.Context, conn *daemonConnection, path string, scope *core.OrgScope) (*db.Project, error) {
	if strings.TrimSpace(conn.daemonID) == "" {
		return nil, nil
	}
	rows, err := s.deps.Installs.ListProjectDaemonsForDaemon(ctx, conn.daemonID)
	if err != nil {
		return nil, err
	}
	want := ospath.Clean(path)
	for _, row := range rows {
		if row == nil || ospath.Clean(row.Path) != want {
			continue
		}
		project, err := s.deps.Access.GetProjectWithUserCheck(ctx, row.ProjectID, conn.userID)
		if err == nil && project != nil && scope.Includes(project.OrgID) {
			return project, nil
		}
	}
	return nil, nil
}

// shouldApplyProjectConfigUpdate drops a delta older than the last push from
// the SAME machine. It is judged per machine because each machine's watcher
// sends only when its own content changes: another machine's later push (or
// clock) must not drop this one's. It reads the one timestamp, never the
// whole record, which carries every skill body the daemon indexed — 18 MB in
// prod.
func (s *Service) shouldApplyProjectConfigUpdate(ctx context.Context, projectID, daemonID string, daemonTSUnixMs int64) (bool, error) {
	if daemonTSUnixMs <= 0 {
		return true, nil
	}

	pushedAt, err := s.deps.Catalogs.GetProjectMachineCatalogPushedAt(ctx, projectID, daemonID)
	if err != nil {
		if svcerr.IsNotFound(err) {
			return true, nil
		}
		return false, err
	}

	existingTSUnixMs := pushedAt.UTC().UnixMilli()
	if existingTSUnixMs <= 0 {
		return true, nil
	}
	if daemonTSUnixMs <= existingTSUnixMs {
		return false, nil
	}
	return true, nil
}

func daemonTimestampToTime(unixMs int64) time.Time {
	if unixMs <= 0 {
		return time.Now().UTC()
	}
	return time.UnixMilli(unixMs).UTC()
}

func flattenMCPConfigs(mcpConfigs map[string][]byte) *string {
	if len(mcpConfigs) == 0 {
		return nil
	}
	flat := make(map[string]string, 3)
	for _, scope := range []string{"user", "project", "local"} {
		payload, ok := mcpConfigs[scope]
		if !ok || len(payload) == 0 {
			continue
		}
		flat[scope] = string(payload)
	}
	if len(flat) == 0 {
		return nil
	}
	encoded, err := json.Marshal(flat)
	if err != nil {
		return nil
	}
	value := string(encoded)
	return &value
}

type storedWorkflowJSON struct {
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	RelativePath string `json:"relative_path,omitempty"`
	YAMLContent  string `json:"yaml_content"`
	ContentHash  string `json:"content_hash"`
}

type storedPresetJSON struct {
	Name         string `json:"name"`
	RelativePath string `json:"relative_path,omitempty"`
	YAMLContent  string `json:"yaml_content"`
	ContentHash  string `json:"content_hash"`
}

type storedScenarioJSON struct {
	WorkflowSlug string `json:"workflow_slug"`
	Name         string `json:"name"`
	YAMLContent  string `json:"yaml_content"`
	ContentHash  string `json:"content_hash"`
}

func flattenIndexedWorkflows(workflows []*reliantv1.IndexedWorkflow) *string {
	if len(workflows) == 0 {
		return nil
	}
	items := make([]storedWorkflowJSON, 0, len(workflows))
	for _, w := range workflows {
		items = append(items, storedWorkflowJSON{
			Slug:         w.Slug,
			Name:         w.Name,
			RelativePath: w.RelativePath,
			YAMLContent:  string(w.YamlContent),
			ContentHash:  w.ContentHash,
		})
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return nil
	}
	value := string(encoded)
	return &value
}

func flattenIndexedPresets(presets []*reliantv1.IndexedPreset) *string {
	if len(presets) == 0 {
		return nil
	}
	items := make([]storedPresetJSON, 0, len(presets))
	for _, p := range presets {
		items = append(items, storedPresetJSON{
			Name:         p.Name,
			RelativePath: p.RelativePath,
			YAMLContent:  string(p.YamlContent),
			ContentHash:  p.ContentHash,
		})
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return nil
	}
	value := string(encoded)
	return &value
}

func flattenIndexedScenarios(scenarios []*reliantv1.IndexedScenario) *string {
	if len(scenarios) == 0 {
		return nil
	}
	items := make([]storedScenarioJSON, 0, len(scenarios))
	for _, s := range scenarios {
		items = append(items, storedScenarioJSON{
			WorkflowSlug: s.WorkflowSlug,
			Name:         s.Name,
			YAMLContent:  string(s.YamlContent),
			ContentHash:  s.ContentHash,
		})
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return nil
	}
	value := string(encoded)
	return &value
}

// flattenIndexedSkills converts the proto skills snapshot into the JSON blob
// stored in project_configs.project_skills_json. The JSON shape matches
// config.StoredSkill so StoredConfigProvider can deserialize identically.
func flattenIndexedSkills(skills []*reliantv1.IndexedSkill) *string {
	if len(skills) == 0 {
		return nil
	}
	items := make([]cfgpkg.StoredSkill, 0, len(skills))
	for _, s := range skills {
		if s == nil {
			continue
		}
		var userInvocable *bool
		switch s.UserInvocable {
		case "true":
			v := true
			userInvocable = &v
		case "false":
			v := false
			userInvocable = &v
		}
		items = append(items, cfgpkg.StoredSkill{
			SkillPath:              s.SkillPath,
			Name:                   s.Name,
			Description:            s.Description,
			Scope:                  s.Scope,
			Body:                   s.Body,
			AllowedTools:           s.AllowedTools,
			Metadata:               s.Metadata,
			HasChildren:            s.HasChildren,
			DisableModelInvocation: s.DisableModelInvocation,
			UserInvocable:          userInvocable,
			ArgumentHint:           s.ArgumentHint,
			Paths:                  s.Paths,
			ContentHash:            s.ContentHash,
			Source:                 s.Source,
			Keywords:               s.Keywords,
		})
	}
	if len(items) == 0 {
		return nil
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return nil
	}
	value := string(encoded)
	return &value
}

// flattenRepoMemories converts the proto repo memories map into a JSON string
// for DB storage.
func flattenRepoMemories(memories map[string][]byte) *string {
	if len(memories) == 0 {
		return nil
	}
	strMap := make(map[string]string, len(memories))
	for k, v := range memories {
		strMap[k] = string(v)
	}
	encoded, err := json.Marshal(strMap)
	if err != nil {
		return nil
	}
	s := string(encoded)
	return &s
}

func (s *Service) sendLoadAndWatchProjectConfig(ctx context.Context, conn *daemonConnection, projectPath string, includeInitial bool) error {
	if conn == nil {
		return nil
	}
	if err := s.SendLoadProjectConfigs(ctx, conn.userID, conn.daemonID, projectPath, uuid.New().String()); err != nil {
		return err
	}
	return s.SendWatchProjectConfigs(ctx, conn.userID, conn.daemonID, projectPath, includeInitial)
}

// SendLoadProjectConfigs requests a full snapshot load for a project path on
// one named daemon.
func (s *Service) SendLoadProjectConfigs(_ context.Context, userID, daemonID string, projectPath string, requestID string) error {
	projectPath = normalizeProjectPath(projectPath)
	if projectPath == "" {
		return nil
	}
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		requestID = uuid.New().String()
	}

	msg := &reliantv1.ServerMessage{
		Message: &reliantv1.ServerMessage_LoadProjectConfigs{
			LoadProjectConfigs: &reliantv1.LoadProjectConfigsRequest{
				ProjectPath: projectPath,
				RequestId:   requestID,
			},
		},
	}
	return s.sendToDaemon(userID, daemonID, msg)
}

// SendWatchProjectConfigs subscribes daemon-side watchers for project config changes.
func (s *Service) SendWatchProjectConfigs(_ context.Context, userID, daemonID string, projectPath string, includeInitial bool) error {
	projectPath = normalizeProjectPath(projectPath)
	if projectPath == "" {
		return nil
	}

	msg := &reliantv1.ServerMessage{
		Message: &reliantv1.ServerMessage_WatchProjectConfigs{
			WatchProjectConfigs: &reliantv1.WatchProjectConfigsRequest{
				ProjectPath:    projectPath,
				IncludeInitial: includeInitial,
			},
		},
	}
	return s.sendToDaemon(userID, daemonID, msg)
}

// SendUnwatchProjectConfigs unsubscribes daemon-side watchers for project config changes.
func (s *Service) SendUnwatchProjectConfigs(userID, daemonID string, projectPath string) error {
	projectPath = normalizeProjectPath(projectPath)
	if projectPath == "" {
		return nil
	}

	msg := &reliantv1.ServerMessage{
		Message: &reliantv1.ServerMessage_UnwatchProjectConfigs{
			UnwatchProjectConfigs: &reliantv1.UnwatchProjectConfigsRequest{ProjectPath: projectPath},
		},
	}
	return s.sendToDaemon(userID, daemonID, msg)
}

func bytesToStringPtr(value []byte) *string {
	if len(value) == 0 {
		return nil
	}
	v := string(value)
	return &v
}

// flattenRepoStates is the snapshot's git state per repo as stored on the
// machine's catalog row (config.SyncedRepoState); nil from a daemon that does
// not report it.
func flattenRepoStates(states []*reliantv1.SyncedRepoState) *string {
	items := make([]cfgpkg.SyncedRepoState, 0, len(states))
	for _, s := range states {
		if s == nil {
			continue
		}
		items = append(items, cfgpkg.SyncedRepoState{
			Repo:          s.GetRepo(),
			Branch:        s.GetBranch(),
			Commit:        s.GetCommitSha(),
			Dirty:         s.GetDirty(),
			DefaultBranch: s.GetDefaultBranch(),
			Error:         s.GetError(),
		})
	}
	encoded, err := cfgpkg.EncodeCatalogJSON(items)
	if err != nil {
		return nil
	}
	return encoded
}
