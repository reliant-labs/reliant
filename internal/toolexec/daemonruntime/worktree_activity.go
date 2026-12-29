// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/gitpublish"
	"github.com/reliant-labs/reliant/internal/groupworkspace"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

// errRecoveryAdmission is the refusal of work while a worktree's recovery
// finalizes. Its text is the wire contract the server classifies it by, so it
// is toolexec's sentinel itself.
var errRecoveryAdmission = toolexec.ErrRecoveryFinalizing

// This gate is daemon-process scoped (commands and stream input share it).
// Every admission names its scope (admissionScope). An unknown scope conflicts
// with any finalization, so only work whose schema names neither a path nor a
// working directory is admitted that way. Only trusted handler code can obtain
// an exemption; payloads cannot supply one.
var recoveryAdmissions = recoveryAdmission{work: map[uint64]admissionScope{}, leases: map[uint64]*WorktreeRecoveryLease{}, managedUse: managedRecoveryUse, processUse: worktreereclaim.CheckProcessUse}

type recoveryAdmission struct {
	mu     sync.Mutex
	next   uint64
	work   map[uint64]admissionScope
	leases map[uint64]*WorktreeRecoveryLease
	// managedUse continues admission after a start command returns: it vetoes
	// a lease while a managed background process or terminal session runs
	// inside one of the leased paths. It samples the registries afresh, so a
	// process's whole lifetime counts, not just its start command. Managed
	// work last active before staleBefore (non-zero) does not veto.
	managedUse func(leased []string, staleBefore time.Time) error
	// processUse inspects every live process's cwd, executable, open and
	// mapped files. nil means worktreereclaim.CheckProcessUse.
	processUse func(context.Context, []string) error
	// now is the gate's clock; nil means time.Now.
	now func() time.Time
	// staleLogged names the admitted work already logged as stale.
	staleLogged map[uint64]bool
}

func (g *recoveryAdmission) clock() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

// admissionScope is what one admitted piece of daemon work may touch.
type admissionScope struct {
	// owner is an unforgeable capability for this live admission.
	owner *admissionOwner
	// started is when the work was admitted.
	started time.Time
	// paths are canonical. Empty means unknown, which conflicts with every
	// lease.
	paths []string
	// inside says only work at or inside a leased path conflicts, not work
	// on one of its ancestors. It is set for work that RUNS in its paths
	// (a command, a tool call, terminal input), and for work that reads, or
	// writes the single entry at, the path it names (insideOnlyCommand).
	//
	// A shell started in an ancestor ($HOME, /) or a sibling is elsewhere on
	// the machine and must not hold the worktree (owner decision,
	// 2026-11-08). Whatever it does under the worktree before a lease check
	// (a cd, an open file) is seen by process inspection there; what bounds
	// what it does after one is the retirement itself (see
	// managedRecoveryUse), not that check. A read cannot lose a worktree's
	// data, and a write to one entry cannot reach a worktree below it.
	inside bool
}

func (s admissionScope) conflicts(leased []string) bool {
	if !s.inside {
		return admissionConflict(s.paths, leased)
	}
	if len(s.paths) == 0 || len(leased) == 0 {
		return true
	}
	for _, dir := range s.paths {
		for _, root := range leased {
			if admissionWithin(root, dir) {
				return true
			}
		}
	}
	return false
}

// cwdScope is the scope of work running in dir. Empty dir is the daemon's own
// working directory, which a child started with no Dir inherits. An error means
// where it runs cannot be established.
func cwdScope(dir string) (admissionScope, error) {
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return admissionScope{}, err
		}
		dir = wd
	}
	p, err := canonicalAdmissionPath(dir)
	if err != nil {
		return admissionScope{}, err
	}
	return admissionScope{paths: []string{p}, inside: true}, nil
}

// cwdsScope is the scope of work running in every one of dirs (terminal
// input reaches each process of the terminal's session). An error, or no
// dirs, means where it runs cannot be established.
func cwdsScope(dirs []string) (admissionScope, error) {
	if len(dirs) == 0 {
		return admissionScope{}, errors.New("no working directories")
	}
	paths := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		p, err := canonicalAdmissionPath(dir)
		if err != nil {
			return admissionScope{}, err
		}
		paths = append(paths, p)
	}
	return admissionScope{paths: paths, inside: true}, nil
}

type WorktreeRecoveryLease struct {
	gate     *recoveryAdmission
	id       uint64
	paths    []string
	deadline time.Time
	// staleBefore, when set, is the cutoff before which admitted and
	// managed work no longer holds the leased paths (AcquireIdleRecovery).
	staleBefore   time.Time
	released      bool // gate.mu
	expiredLogged bool // gate.mu
}

// AcquireWorktreeRecovery excludes overlapping new work for a short final
// recheck/quarantine/removal window, NOT capture or network publication. Managed
// sessions/processes are checked afresh, including detached executions whose
// initial daemon command has already returned. Restart destroys all leases.
func AcquireWorktreeRecovery(ctx context.Context, paths []string) (*WorktreeRecoveryLease, error) {
	return acquireChecked(ctx, paths, time.Time{})
}

// AcquireIdleRecovery is AcquireWorktreeRecovery for the idle reclaim
// (internal/idlereclaim), whose paths it already found unused for days: daemon
// work admitted more than staleAfter ago, and a managed background process or
// terminal session with no activity for staleAfter, no longer hold them. Such
// work is stuck, not working: a command handler that never returned, a
// process of a chat whose run is stuck "running" (the background reaper never
// stops those). What it still does is seen anyway: a live process with its
// cwd or a file in the paths fails every Check, and a file it writes there
// restarts the idle reclaim's clock. New work is refused while the lease is
// held, as for any lease. staleAfter <= 0 is AcquireWorktreeRecovery.
func AcquireIdleRecovery(ctx context.Context, paths []string, staleAfter time.Duration) (*WorktreeRecoveryLease, error) {
	var staleBefore time.Time
	if staleAfter > 0 {
		staleBefore = recoveryAdmissions.clock().Add(-staleAfter)
	}
	return acquireChecked(ctx, paths, staleBefore)
}

func acquireChecked(ctx context.Context, paths []string, staleBefore time.Time) (*WorktreeRecoveryLease, error) {
	own, _ := ctx.Value(ownAdmissionKey{}).(*admissionOwner)
	lease, err := recoveryAdmissions.acquireFor(paths, staleBefore, own)
	if err != nil {
		return nil, err
	}
	if err = lease.Check(ctx); err != nil {
		lease.Release()
		return nil, err
	}
	return lease, nil
}
func canonicalAdmissionPath(path string) (string, error) {
	if path == "" {
		return "", errors.New("empty admission path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	// Resolve existing ancestors too: a future child of a symlinked parent
	// must conflict with a lease on its canonical destination.
	cur := abs
	var tail []string
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// admissionWithin reports whether path is root or inside it.
func admissionWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
func admissionOverlap(a, b string) bool {
	return admissionWithin(a, b) || admissionWithin(b, a)
}
func admissionConflict(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	for _, x := range a {
		for _, y := range b {
			if admissionOverlap(x, y) {
				return true
			}
		}
	}
	return false
}

// begin admits work that names the paths it touches (nil: unknown).
func (g *recoveryAdmission) begin(paths []string) (func(), error) {
	canonical := make([]string, 0, len(paths))
	for _, path := range paths {
		p, err := canonicalAdmissionPath(path)
		if err != nil {
			return nil, err
		}
		canonical = append(canonical, p)
	}
	_, release, err := g.admit(admissionScope{paths: canonical})
	return release, err
}

// beginID is begin that also returns the admission's capability, which a
// lease taken by that live admitted work can exempt (acquireFor). inside is
// admissionScope.inside.
func (g *recoveryAdmission) beginID(paths []string, inside bool) (*admissionOwner, func(), error) {
	canonical := make([]string, 0, len(paths))
	for _, path := range paths {
		p, err := canonicalAdmissionPath(path)
		if err != nil {
			return nil, nil, err
		}
		canonical = append(canonical, p)
	}
	// No paths is unknown scope, which conflicts with every lease whatever
	// inside says (admissionScope.conflicts).
	return g.admit(admissionScope{paths: canonical, inside: inside && len(canonical) > 0})
}

// beginIn admits work that runs in dir: a command, a tool call, a background
// process or a terminal. A dir whose location cannot be established is
// admitted as unknown, which keeps every finalization out while it runs.
func (g *recoveryAdmission) beginIn(dir string) (func(), error) {
	scope, err := cwdScope(dir)
	if err != nil {
		scope = admissionScope{}
	}
	_, release, err := g.admit(scope)
	return release, err
}

type admissionOwner struct {
	gate *recoveryAdmission
	id   uint64
}

// beginInDirs admits work that runs in every one of dirs (terminal input). A
// set of directories that cannot be established is admitted as unknown.
func (g *recoveryAdmission) beginInDirs(dirs []string) (func(), error) {
	scope, err := cwdsScope(dirs)
	if err != nil {
		scope = admissionScope{}
	}
	_, release, err := g.admit(scope)
	return release, err
}

// expiredLeaseGrace is how long past its deadline a lease that was never
// released still refuses new work. Its holder can no longer pass a Check
// (which fails after the deadline), and every destructive step runs right
// after one, so past the grace the lease protects nothing: what holds it is a
// stuck holder, and refusing work for it would refuse it until the daemon
// restarts.
const expiredLeaseGrace = time.Minute

// refuses reports whether the lease still refuses new work. Called with
// g.mu held.
func (g *recoveryAdmission) refuses(lease *WorktreeRecoveryLease) bool {
	if time.Now().Before(lease.deadline.Add(expiredLeaseGrace)) {
		return true
	}
	if !lease.expiredLogged {
		lease.expiredLogged = true
		logging.Warn("[recovery] A recovery lease outlived its deadline unreleased; it no longer refuses new work",
			"deadline", lease.deadline, "leased", lease.paths)
	}
	return false
}

func (g *recoveryAdmission) admit(scope admissionScope) (*admissionOwner, func(), error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, lease := range g.leases {
		if g.refuses(lease) && scope.conflicts(lease.paths) {
			return nil, nil, errRecoveryAdmission
		}
	}
	g.next++
	id := g.next
	scope.owner = &admissionOwner{gate: g, id: id}
	scope.started = g.clock()
	g.work[id] = scope
	var once sync.Once
	return scope.owner, func() {
		once.Do(func() { g.mu.Lock(); delete(g.work, id); delete(g.staleLogged, id); g.mu.Unlock() })
	}, nil
}

// logStale names, once, admitted work an idle lease passed over because it
// was admitted before the stale cutoff: a handler that has not returned in
// days is a defect worth finding. Called with g.mu held.
func (g *recoveryAdmission) logStale(id uint64, work admissionScope, leased []string) {
	if g.staleLogged[id] {
		return
	}
	if g.staleLogged == nil {
		g.staleLogged = map[uint64]bool{}
	}
	g.staleLogged[id] = true
	logging.Warn("[recovery] Daemon work admitted long ago no longer holds an idle path",
		"admitted", work.started, "age", g.clock().Sub(work.started).Round(time.Minute),
		"work_paths", work.paths, "inside", work.inside, "leased", leased)
}
func (g *recoveryAdmission) acquire(paths []string) (*WorktreeRecoveryLease, error) {
	return g.acquireSince(paths, time.Time{})
}

// acquireSince is acquire where work admitted, or managed work last active,
// before staleBefore (non-zero) does not hold the paths.
func (g *recoveryAdmission) acquireSince(paths []string, staleBefore time.Time) (*WorktreeRecoveryLease, error) {
	return g.acquireFor(paths, staleBefore, nil)
}

// acquireFor is acquireSince for a lease taken by admitted work itself: its
// own live admission, own (nil: none), does not hold the paths against it.
// Every other admitted work still does. An ended or foreign capability fails
// closed, even when no other work currently holds the paths.
func (g *recoveryAdmission) acquireFor(paths []string, staleBefore time.Time, own *admissionOwner) (*WorktreeRecoveryLease, error) {
	if len(paths) == 0 {
		return nil, errors.New("recovery paths required")
	}
	canonical := make([]string, 0, len(paths))
	for _, path := range paths {
		p, err := canonicalAdmissionPath(path)
		if err != nil {
			return nil, err
		}
		canonical = append(canonical, p)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if own != nil && (own.gate != g || g.work[own.id].owner != own) {
		return nil, errors.New("recovery admission owner expired or invalid")
	}
	for id, work := range g.work {
		if (own != nil && work.owner == own) || !work.conflicts(canonical) {
			continue
		}
		if !staleBefore.IsZero() && work.started.Before(staleBefore) {
			g.logStale(id, work, canonical)
			continue
		}
		return nil, errors.New("workspace has active daemon work")
	}
	if g.managedUse != nil {
		if err := g.managedUse(canonical, staleBefore); err != nil {
			return nil, err
		}
	}
	for _, lease := range g.leases {
		if admissionConflict(canonical, lease.paths) {
			return nil, errRecoveryAdmission
		}
	}
	g.next++
	lease := &WorktreeRecoveryLease{gate: g, id: g.next, paths: canonical, deadline: time.Now().Add(2 * time.Minute), staleBefore: staleBefore}
	g.leases[lease.id] = lease
	return lease, nil
}

// managedRecoveryUse vetoes a lease for the whole lifetime of a managed
// background process or terminal session started inside a leased path. Start
// and creation admission (beginIn) stays held until registry publication,
// closing the handoff race; registry completion releases the veto without a
// poller.
//
// One started anywhere else does NOT veto (owner decision, 2026-11-08; bug
// c4a30cf1). This used to refuse while ANY managed process or terminal was open
// on the machine, on the grounds that a shell can sleep outside a workspace and
// later open an absolute path inside it. An agent machine always has one, so no
// archived worktree ever freed its disk. A shell that has since moved into the
// worktree, or holds a file there, is seen by process inspection, which every
// Check runs right after this.
//
// A Check is point-in-time, for managed and unmanaged processes alike. What
// bounds a process that comes in after one is the retirement
// (worktreereclaim.retireWorkspace), and the bound is reachability, not an
// atomic test-and-unlink (none exists): the checkout is moved to a fresh,
// random quarantine path before the checks that authorize deletion, so its
// original path no longer exists to cd into or open; a full Check — every
// process's cwd, open and mapped files — runs again immediately before EACH
// unlink; and a process with no reference into the tree at that Check can get
// one only by naming the fresh quarantine path, or from a process that had
// one, which that Check saw. Changes that land before an entry's deletion
// boundary also stop it, with the remaining files and the git pointer kept
// (TestRetirementTreeChangeBeforeTheDeletionBoundaryStopsDeletion). A process
// that opens the quarantine path by name between a Check and the next unlink
// is not fenced; it never was for any process on the machine, managed or not,
// so scoping managed work to its own directory does not widen it.
//
// Residual risk (owner-accepted, 2026-11-08, question bccdb4da: "Land it now,
// race documented"): a process that writes into the random quarantine path
// between the last Check and the unlink loses that write. Main has the same
// window for every unmanaged process. A daemon without root cannot fence it
// (fanotify FAN_OPEN_PERM needs CAP_SYS_ADMIN; so does a mount-namespace
// barrier). Capture-before-delete, in the all-worktrees reclaim redesign,
// makes such a write recoverable rather than closing the window.
func managedRecoveryUse(leased []string, staleBefore time.Time) error {
	return managedUseIn(leased, managedWorkSnapshot(), staleBefore)
}

// managedWork is one running background process or open terminal session, the
// directory it was started in ("" = the daemon's own), and when it last
// showed life (zero: unknown, never stale).
type managedWork struct {
	kind, dir string
	last      time.Time
}

func managedWorkSnapshot() []managedWork {
	var work []managedWork
	bm := shell.GetBackgroundManager()
	for _, p := range bm.GetAllProcesses() {
		if p.StatusSafe() == "running" {
			// Its last output or agent use; its start when it has no
			// activity clock (one recovered from a previous daemon).
			last := bm.ReapOutlook(p).LastActive
			if last.IsZero() || last.Unix() <= 0 {
				last = p.StartTime
			}
			work = append(work, managedWork{kind: "background process", dir: p.WorkingDir, last: last})
		}
	}
	if tm := terminalManager(); tm != nil {
		for _, s := range tm.ListSessions() {
			work = append(work, managedWork{kind: "terminal session", dir: s.WorkingDir, last: s.LastActiveAt()})
		}
	}
	return work
}

// managedUseIn is the managed-use veto over work. Work last active before
// staleBefore (non-zero) does not veto: what such a process still does in the
// paths is seen by process inspection.
func managedUseIn(leased []string, work []managedWork, staleBefore time.Time) error {
	for _, w := range work {
		if !staleBefore.IsZero() && !w.last.IsZero() && w.last.Before(staleBefore) {
			continue
		}
		scope, err := cwdScope(w.dir)
		if err != nil {
			// Where it runs cannot be established, so it may run here.
			return fmt.Errorf("managed %s has an unknown working directory: %w", w.kind, err)
		}
		if scope.conflicts(leased) {
			return fmt.Errorf("a managed %s was started in this workspace", w.kind)
		}
	}
	return nil
}

// Check must run immediately before each destructive action and after parking.
// Callers include BOTH original and quarantine paths when acquiring the lease.
func (l *WorktreeRecoveryLease) Check(ctx context.Context) error {
	l.gate.mu.Lock()
	valid := !l.released && l.gate.leases[l.id] == l && time.Now().Before(l.deadline)
	l.gate.mu.Unlock()
	if !valid {
		return errors.New("recovery admission expired or released")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.gate.managedUse != nil {
		if err := l.gate.managedUse(l.paths, l.staleBefore); err != nil {
			return err
		}
	}
	// No broad PID exclusions, including our own: an fd/cwd we hold under a
	// recovery root is use too. Inspection uncertainty (an unreadable /proc)
	// is not a safe idle result: it holds the worktree.
	inspect := l.gate.processUse
	if inspect == nil {
		inspect = worktreereclaim.CheckProcessUse
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := inspect(probeCtx, l.paths); err != nil {
		return err
	}
	l.gate.mu.Lock()
	defer l.gate.mu.Unlock()
	if l.released || l.gate.leases[l.id] != l || !time.Now().Before(l.deadline) {
		return errors.New("recovery admission expired or released during inspection")
	}
	return nil
}
func (l *WorktreeRecoveryLease) Release() {
	if l == nil {
		return
	}
	l.gate.mu.Lock()
	defer l.gate.mu.Unlock()
	delete(l.gate.leases, l.id)
	l.released = true
}
func recoveryLifecycleCommand(name string) bool {
	switch name {
	case "worktree.recovery_finalize", "worktree.reconcile", worktreereclaim.MarkCommand, worktreereclaim.UnmarkCommand:
		// Trusted reclamation acquires scoped admission itself for shedding or
		// finalization. Ordinary admission here would veto its own lease.
		// Reclaimer path/row locks serialize other lifecycle mutations.
		return true
	default:
		return false
	}
}

// selfAdmittedCommand names the commands whose handler takes its own
// admission, scoped to the working directory it resolves (beginRecoveryWorkIn)
// and held until the process or session it starts is in its registry.
// Admitting them here as well would add an unknown-scope admission that vetoes
// every finalization on the machine for as long as the command runs.
//
// exec.prepare only reads: the files the command names, and git in the first
// one's checkout. With unknown scope it was refused while ANY worktree on the
// machine finalized a recovery, so a run_with_secrets the person had just
// approved failed (prod 2026-12-24).
func selfAdmittedCommand(name string) bool {
	switch name {
	case "exec.run", "exec.bg_start", "terminal.create", secretexec.CommandPrepare:
		return true
	default:
		return false
	}
}

// processRegistryReadCommand names the commands that only read the daemon's
// in-memory background-process registry: its list, each process's status and
// its captured output. They open no file and start nothing, so no worktree
// finalization can conflict with them, and they need no admission. Admitted
// with unknown scope like any unscoped command, they were refused while ANY
// worktree on the machine finalized a recovery: 256 of 370 exec.bg_list
// commands in prod over three days (2026-11-28 to 12-01), so the web's
// process panel (BackgroundService/ListProcesses) mostly failed to load on a
// machine whose reclaim sweep was busy. bg_kill and bg_touch act on
// processes and stay admitted.
func processRegistryReadCommand(name string) bool {
	switch name {
	case "exec.bg_list", "exec.bg_status", "exec.bg_output":
		return true
	default:
		return false
	}
}

// homeDirCommand names skills.get_home_dir, which answers $HOME and opens no
// file, so no worktree finalization can conflict with it and it needs no
// admission. The file viewer asks it first for every "~/..." path
// (file_system's resolveForView): admitted with unknown scope, viewing a file
// in the home directory failed with the recovery refusal for as long as any
// reclaim on the machine held a lease, which on a machine short of disk is
// most of the time (2026-12-21, a screenshot in a chat's scratch directory).
func homeDirCommand(name string) bool {
	return name == "skills.get_home_dir"
}

// settlesOwnWorkspaceCommand names the commands whose handler, while admitted,
// takes recovery leases of its own over the workspace it puts back:
// worktree.ensure and worktree.recreate settle what an interrupted reclaim
// parked beside a checkout before recreating it (Reclaimer.SettleParkedFor),
// under a lease over the parked copy and the checkout's path. Their own
// admission, which covers that workspace (workspaceRebuildScope), refused that
// lease every time ("daemon work is running in it: workspace has active daemon
// work"), so the settle never ran and the workspace stayed incomplete until a
// sweep pass got to it (obs eeb11814, ef9e81b4). Their context carries their
// admission (ownAdmissionKey), which such a lease does not count against them.
func settlesOwnWorkspaceCommand(name string) bool {
	switch name {
	case toolexec.WorkspaceEnsureCommand, "worktree.recreate":
		return true
	default:
		return false
	}
}

// insideOnlyCommand names the commands that read what is at or under the
// path they name, write the single entry at it, or run in it (an MCP server's
// start or tool call), and so conflict only with a lease at or above that
// path, not with a lease on a worktree inside it (admissionScope.inside). A
// read loses no data: at worst a walk lists a
// directory mid-removal, and an open descriptor it holds at a Check makes
// the finalization keep the worktree. A write to one file or one directory
// entry cannot reach a worktree below it. Scoped by overlap like a deletion,
// listing or downloading $HOME or a project folder was refused for as long as
// the reclaim sweep finalized any worktree under it, which on a machine short
// of disk is nearly all the time (2026-12-17, report 77e49968).
//
// Not here, so still refused while a worktree inside their path finalizes:
// fs.delete and fs.copy (whole trees), fs.find_replace (unknown scope: matched
// symlinks can write outside its base), and the upload commands (a session's
// commit writes somewhere under its root).
func insideOnlyCommand(name string) bool {
	switch name {
	case "fs.read_file", "fs.read_binary_file", "fs.pdf_page_count", "fs.read_pdf_pages", "fs.stat", "fs.list_dir",
		"fs.preview_info", "fs.get_tree", "fs.search", "fs.glob", fsListFilesCommand, fsListMachineDirCommand,
		daemon.ReadRangeCommand, daemon.ArchivePrepareCommand, daemon.ArchiveStatusCommand, daemon.ArchiveReadCommand,
		daemon.ArchiveReleaseCommand,
		"fs.write_file", "fs.write_binary_file", "fs.create_binary_file", "fs.patch_file", "fs.mkdir",
		"skills.read_file", "skills.read_skill_assets",
		"mcp.ensure_loaded", "mcp.server_status", "mcp.list_tools", "mcp.call_tool",
		groupworkspace.EnsureCommand, groupworkspace.RemoveCommand:
		return true
	default:
		return false
	}
}

// ownAdmissionKey is the context key of the admission a
// settlesOwnWorkspaceCommand runs under (a capability for a live admission).
type ownAdmissionKey struct{}

// Only schemas whose complete path scope is known are inferred; the rest are
// unknown and refused conservatively during the short finalization window
// only. Exec and terminals are scoped to where they run by their handlers.
// The context returned is the one the handler runs with.
func beginRecoveryCommand(ctx context.Context, name string, payload []byte) (context.Context, func(), error) {
	if usesPathsCommand(name) {
		noteWorktreeUse(string(payload))
	}
	if recoveryLifecycleCommand(name) || selfAdmittedCommand(name) || processRegistryReadCommand(name) || homeDirCommand(name) {
		return ctx, func() {}, nil
	}
	paths := recoveryCommandPaths(name, payload)
	if len(paths) == 0 {
		paths = homeListingPaths(ctx, name, payload)
	}
	id, release, err := recoveryAdmissions.beginID(paths, insideOnlyCommand(name))
	if err != nil {
		return ctx, nil, err
	}
	if settlesOwnWorkspaceCommand(name) {
		ctx = context.WithValue(ctx, ownAdmissionKey{}, id)
	}
	return ctx, release, nil
}

// homeListingPaths is the scope of a directory listing that names no path: the
// home directory, which is what its handler then lists. The project picker
// opens that way, and admitted with unknown scope it was refused while ANY
// worktree on the machine finalized a recovery, and called the machine offline
// (prod 2026-12-23). nil (unknown) for any other command, a payload that does
// not parse, and a confined caller, whose absent path means its grant instead
// (handleFSListDir).
func homeListingPaths(ctx context.Context, name string, payload []byte) []string {
	if name != "fs.list_dir" && name != fsListMachineDirCommand {
		return nil
	}
	var req struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(payload, &req) != nil || req.Path != "" || daemonpolicy.FromContext(ctx) != nil {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return []string{home}
}

// recoveryCommandPaths is the complete path scope of a command, inferred from
// its payload; nil when it is not known, which conflicts with every lease.
// A payload that does not parse, or names no path, stays unknown (fail closed).
func recoveryCommandPaths(name string, payload []byte) []string {
	var paths []string
	if name == "git.clone" {
		// A clone writes only its destination and the staging siblings named
		// after it (cloneAtomically), so it is scoped there. Unscoped, the
		// restore of a pool member's checkout onto a fresh path was refused
		// for as long as the reclaim sweep finalized ANY worktree on the
		// machine, and the checkout was recorded failed (prod 2026-11-28,
		// obs 53175624). No path: the handler picks a default, so unknown.
		var req gitCloneRequest
		if json.Unmarshal(payload, &req) == nil && strings.TrimSpace(req.Path) != "" {
			paths = []string{req.Path}
		}
		return paths
	}
	if name == "worktree.create" {
		// It writes the new checkout (worktreeCreatePath, under its
		// workspace's root) and the repository it is added from: a fetch,
		// a seed commit, the branch and the linked worktree's registration,
		// all in that repository's checkout and git directories
		// (gitCheckoutScope). Unscoped, creating a workspace was refused for
		// as long as the reclaim sweep finalized ANY worktree on the
		// machine, and on a busy machine gave up after minutes (obs
		// 2144bc07: "busy finalizing another workspace's removal for over
		// 2m30s"). A payload whose paths cannot be told stays unknown.
		var req struct {
			ProjectPath string `json:"project_path"`
			WorkspaceID string `json:"workspace_id"`
			SubPath     string `json:"sub_path"`
		}
		if json.Unmarshal(payload, &req) != nil || req.WorkspaceID == "" {
			return nil
		}
		dest, err := worktreeCreatePath(req.WorkspaceID, req.SubPath)
		if err != nil {
			return nil
		}
		repo := gitCheckoutScope(req.ProjectPath)
		if repo == nil {
			return nil
		}
		return append([]string{dest}, repo...)
	}
	if name == toolexec.WorkspaceEnsureCommand || name == "worktree.recreate" {
		return workspaceRebuildScope(name, payload)
	}
	if name == groupworkspace.EnsureCommand || name == groupworkspace.RemoveCommand {
		return groupWorkspaceScope(name, payload)
	}
	if field, ok := singleCheckoutCommandField[name]; ok {
		// It runs git (or gh) in the one checkout it names and writes there
		// and into that checkout's git directories (a linked worktree's own
		// and the repository's common one, which lives in another checkout),
		// so it is scoped to all three. Unscoped, a publish was refused for
		// as long as the reclaim sweep finalized ANY worktree on the machine:
		// ~7h of pr-workflow publishes on a pool member after a daemon
		// restart (prod 2026-11-29). A checkout whose git directories cannot
		// be told stays unknown.
		var req map[string]json.RawMessage
		var checkout string
		if json.Unmarshal(payload, &req) == nil && json.Unmarshal(req[field], &checkout) == nil {
			return gitCheckoutScope(checkout)
		}
		return nil
	}
	if name == WorktreeReclaimDecideCommand || name == WorktreeReclaimApproveCommand {
		// It writes only the reclaim's own state (approvals.json), never a
		// worktree: scoped there, it never waits on a reclaim in progress.
		// The approve command's removal runs after it answers, under a
		// recovery lease of its own (Reclaimer.Acquire), like any pass.
		if dir, err := reclaimStateDir(); err == nil {
			paths = []string{dir}
		}
	}
	if strings.HasPrefix(name, "fs.") {
		var req struct {
			Path        string `json:"path"`
			Source      string `json:"source"`
			Destination string `json:"destination"`
			Root        string `json:"root"`
		}
		if json.Unmarshal(payload, &req) == nil {
			switch name {
			case "fs.read_file", "fs.read_binary_file", "fs.pdf_page_count", "fs.read_pdf_pages", "fs.write_file", "fs.write_binary_file", "fs.create_binary_file", "fs.patch_file", "fs.stat", "fs.list_dir", fsListFilesCommand, fsListMachineDirCommand, "fs.mkdir", "fs.delete", "fs.get_tree",
				"fs.preview_info", daemon.UploadBeginCommand, daemon.ReadRangeCommand, daemon.ArchivePrepareCommand:
				if req.Path != "" {
					paths = []string{req.Path}
				}
			case "fs.copy":
				// It reads Source and writes Destination, both whole trees.
				if req.Source != "" && req.Destination != "" {
					paths = []string{req.Source, req.Destination}
				}
			case "fs.find_replace":
				// Matched file symlinks are followed when writing, so the
				// base directory does not bound its targets. Stay unknown.
			case "fs.search", "fs.glob":
				// They walk opts.base_dir. Without one they walk the
				// daemon's working directory, or a confined caller's
				// grant, which admission cannot tell: unknown. A relative
				// base is resolved by the handler, so it is unknown too.
				var opts struct {
					Opts struct {
						BaseDir string `json:"base_dir"`
					} `json:"opts"`
				}
				if json.Unmarshal(payload, &opts) == nil && filepath.IsAbs(opts.Opts.BaseDir) {
					paths = []string{opts.Opts.BaseDir}
				}
			case daemon.UploadChunkCommand, daemon.UploadCommitCommand, daemon.UploadAbortCommand, daemon.UploadStatusCommand,
				daemon.ArchiveStatusCommand, daemon.ArchiveReadCommand, daemon.ArchiveReleaseCommand,
				daemon.UserUploadBeginCommand:
				// A session is bound to the workspace root it was begun
				// for (its handlers refuse any other), and the only place
				// it writes outside the staging directory is the commit's
				// destination, inside that root. A folder archive is bound
				// to its root the same way, and its commands touch only
				// the archive directory. A user upload's session is also
				// bound to its root; its file goes to the uploads folder,
				// which no worktree recovery touches.
				if req.Root != "" {
					paths = []string{req.Root}
				}
			}
		}
	}
	switch name {
	case "skills.read_file", "skills.read_skill_assets":
		// They read one skill file, or one skill's directory.
		var req struct {
			Path     string `json:"path"`
			SkillDir string `json:"skill_dir"`
		}
		if json.Unmarshal(payload, &req) == nil {
			p := req.Path
			if name == "skills.read_skill_assets" {
				p = req.SkillDir
			}
			if filepath.IsAbs(p) {
				paths = []string{p}
			}
		}
	case "mcp.ensure_loaded", "mcp.server_status", "mcp.list_tools", "mcp.call_tool":
		// What an agent's turn asks of the project's MCP servers. They read
		// the MCP config of the project and of the repositories nested in
		// it, and start or ask servers, which run like a command does: a
		// server working elsewhere is seen by process inspection, not here
		// (admissionScope.inside). Unscoped, an agent's tool list failed to
		// load for as long as the reclaim sweep finalized ANY worktree on
		// the machine. No absolute project: unknown.
		var req struct {
			ProjectPath string `json:"project_path"`
		}
		if json.Unmarshal(payload, &req) == nil {
			if p := strings.TrimSpace(req.ProjectPath); filepath.IsAbs(p) {
				paths = []string{p}
			}
		}
	case "repo.discover", "project.check_git", "project.check_init_status", "project.init_files":
		// These read (repo.discover, check_git, check_init_status) or write
		// (init_files: reliant.md and .reliant/) under their path only. An
		// empty path or an unparsable payload stays unknown, which is
		// refused during any lease. Without this scope a reclaim sweep
		// refused every connect-time discover on the machine, whatever path
		// it named.
		var req struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(payload, &req) == nil && req.Path != "" {
			paths = []string{req.Path}
		}
	}
	return paths
}

// workspaceRebuildScope is the complete path scope of worktree.ensure and
// worktree.recreate: the workspace they check or rebuild, and — when they may
// rebuild it or re-lock its checkouts (ensure's Repair or Retire; a recreate
// always) — every repository its checkouts are added from, through
// gitCheckoutScope (git worktree add, its branch and its lock all write the
// repository's git directories). What a reclaim parked beside the workspace is
// settled under a lease of their own (settlesOwnWorkspaceCommand). ensure's
// FallbackPath is only stat'ed, never written or run in: the calls that run
// there are admitted by where they run (exec.run).
//
// Admitted with unknown scope, an ensure was refused while ANY worktree on the
// machine was being finalized — and a reclaim holds its lease through a whole
// removal, renewed every leaseRenewAfter, worktree after worktree. A chat
// whose revived worktree carries a retire fence cannot run a machine tool
// without that ensure, so on a machine with hundreds of worktrees every tool,
// wait_for_machine included, was refused for minutes at a time ("Workspace
// cleanup retirement could not be confirmed"; 1297 refusals in 50 min across
// 17 chats in prod on 2026-12-10, obs c282a641, d7206984). nil (unknown) when
// the payload names no absolute workspace, or a repository whose git
// directories cannot be told.
func workspaceRebuildScope(name string, payload []byte) []string {
	var root string
	var repos []string
	writesRepos := true
	if name == toolexec.WorkspaceEnsureCommand {
		var req toolexec.WorkspaceEnsureRequest
		if json.Unmarshal(payload, &req) != nil {
			return nil
		}
		root, writesRepos = req.Path, req.Repair || req.Retire != ""
		for _, r := range req.Repos {
			repos = append(repos, r.RepoPath)
		}
	} else {
		var req worktreeRecreateRequest
		if json.Unmarshal(payload, &req) != nil {
			return nil
		}
		root = req.WorktreePath
		for _, r := range req.Repos {
			repos = append(repos, r.RepoPath)
		}
		if len(req.Repos) == 0 {
			repos = []string{req.ProjectPath}
		}
	}
	if root == "" || !filepath.IsAbs(root) {
		return nil
	}
	paths := []string{root}
	if !writesRepos {
		return paths
	}
	for _, repo := range repos {
		scope := gitCheckoutScope(repo)
		if scope == nil {
			return nil
		}
		paths = append(paths, scope...)
	}
	return paths
}

// groupWorkspaceScope is the complete path scope of group_workspace.ensure and
// group_workspace.remove. Both write link entries in the chat's folder alone;
// a removed link is never followed. ensure's sweep of other chats' idle
// folders removes links the same way, and no finalization leases a group
// folder.
//
// ensure also stats each link's target, so the targets are in its scope,
// inside only (insideOnlyCommand): one finalized at or above refuses it. A
// link made then would lead into a checkout that is being moved away, and
// report it ready to a chat whose calls would start in it. A worktree
// finalized below a target is not touched by a stat of the target.
//
// Admitted with unknown scope, the ensure every group chat's turn makes was
// refused while ANY worktree on the machine was finalized, and each refusal
// moved the chat's prompt to its primary's checkout and back, rewriting the
// whole prompt cache twice (prod 2026-12-24). A target that is not absolute,
// or cannot be resolved, is left out: ensure makes no link to it. nil
// (unknown) when the payload names no valid chat.
func groupWorkspaceScope(name string, payload []byte) []string {
	var req groupworkspace.EnsureRequest // a RemoveRequest is its chat alone
	if json.Unmarshal(payload, &req) != nil || !groupworkspace.ValidChatID(req.ChatID) {
		return nil
	}
	root, err := sharedGroupWorkspaces.root()
	if err != nil {
		return nil
	}
	paths := []string{filepath.Join(root, req.ChatID)}
	if name == groupworkspace.RemoveCommand {
		return paths
	}
	for _, l := range req.Links {
		target := strings.TrimSpace(l.Target)
		if !filepath.IsAbs(target) {
			continue
		}
		if _, err := canonicalAdmissionPath(target); err != nil {
			continue
		}
		paths = append(paths, target)
	}
	return paths
}

// singleCheckoutCommandField names the commands that run git (or gh) in
// exactly one checkout, and the payload field that names it. Each is admitted
// by gitCheckoutScope of that checkout, so a recovery lease elsewhere on the
// machine does not refuse it. A command that touches several checkouts, or
// deletes one (git.remove, git.reclone), is not here and stays unknown.
var singleCheckoutCommandField = map[string]string{
	gitpublish.CommandPrepare:     "worktree",
	gitpublish.CommandPush:        "worktree",
	"git.pull":                    "path",
	"project.git_info":            "path",
	"project.git_branches":        "path",
	"project.git_changes":         "path",
	"worktree.git_status":         "worktree_path",
	"worktree.git_changes":        "worktree_path",
	"worktree.git_commits":        "worktree_path",
	"worktree.stage":              "worktree_path",
	"worktree.unstage":            "worktree_path",
	"worktree.commit":             "worktree_path",
	"worktree.push":               "worktree_path",
	"worktree.pull":               "worktree_path",
	"worktree.revert":             "worktree_path",
	"worktree.get_pr":             "worktree_path",
	"worktree.create_pr":          "worktree_path",
	"worktree.get_default_branch": "repo_path",
	"worktree.delete_branch":      "project_path",
}

// gitCheckoutScope is the complete path scope of git work in the checkout at
// worktree: the checkout, and the git directories outside it that the work
// writes (a linked worktree's administrative directory and the repository's
// common directory, both in the main checkout's .git). nil, which is unknown,
// when worktree is not an absolute checkout root or its .git cannot be read.
// The paths are read from the .git file and the commondir file, as git reads
// them; nothing is run.
func gitCheckoutScope(worktree string) []string {
	if worktree == "" || !filepath.IsAbs(worktree) {
		return nil
	}
	// Git follows checkout and metadata aliases. Resolve both before
	// bounding its writes: .git can point outside the checkout entirely.
	worktree, err := filepath.EvalSymlinks(worktree)
	if err != nil {
		return nil
	}
	dotGit, err := filepath.EvalSymlinks(filepath.Join(worktree, ".git"))
	if err != nil {
		return nil
	}
	fi, err := os.Lstat(dotGit)
	if err != nil {
		return nil
	}
	if fi.IsDir() {
		return []string{worktree, dotGit}
	}
	if !fi.Mode().IsRegular() {
		return nil
	}
	data, err := os.ReadFile(dotGit)
	if err != nil {
		return nil
	}
	gitDir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if gitDir = strings.TrimSpace(gitDir); !ok || gitDir == "" {
		return nil
	}
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(worktree, gitDir)
	}
	gitDir, err = filepath.EvalSymlinks(gitDir)
	if err != nil {
		return nil
	}
	data, err = os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		// A .git file may name a linked worktree's admin directory;
		// without commondir its shared metadata scope is unknown.
		return nil
	}
	common := strings.TrimSpace(string(data))
	if common == "" {
		return nil
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(gitDir, common)
	}
	common, err = filepath.EvalSymlinks(common)
	if err != nil {
		return nil
	}
	return []string{worktree, gitDir, common}
}

// beginRecoveryWorkIn admits work that runs in dir ("" = the daemon's own
// working directory): it conflicts only with a finalization of a worktree dir
// is inside.
func beginRecoveryWorkIn(dir string) (func(), error) { return recoveryAdmissions.beginIn(dir) }

// beginTerminalInput admits input written to the terminal whose session sid
// leads (0: unknown). Input reaches whatever the processes reading it do: the
// shell may have cd'd since it started, and the input itself may cd. It is
// first admitted with an unknown scope, which costs nothing and holds every
// finalization off for the instant of the write. Only when a finalization
// refuses that is it admitted where the session's processes run, like a
// shell tool call (beginRecoveryWorkIn): input to a shell in $HOME is not
// refused while a worktree elsewhere is being retired. Admitted machine-wide
// always, every keystroke was refused for as long as the reclaim sweep
// finalized any worktree on the machine (2026-12-17, report 77e49968).
func beginTerminalInput(sid int) (func(), error) {
	return recoveryAdmissions.beginTerminalInput(sid, sessionCwds)
}

func (g *recoveryAdmission) beginTerminalInput(sid int, cwds func(int) ([]string, bool)) (func(), error) {
	release, err := g.begin(nil)
	if !errors.Is(err, errRecoveryAdmission) || sid <= 0 {
		return release, err
	}
	dirs, ok := cwds(sid)
	if !ok {
		return nil, err
	}
	return g.beginInDirs(dirs)
}

// Shared daemon observer, lazily constructed from the daemon's private data
// directory. The caller owns Start and cancellation for each workspace.
// Paths never leave the daemon, and persisted records contain only hashes.
func NewWorktreeActivityObserver(dataDir string) (*worktreereclaim.ActivityObserver, error) {
	if dataDir == "" {
		return nil, fmt.Errorf("daemon data directory required")
	}
	return worktreereclaim.NewActivityObserver(filepath.Join(dataDir, "worktree-activity.json"), time.Now)
}
