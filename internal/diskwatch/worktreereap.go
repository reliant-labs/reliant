// Copyright (c) 2025 Reliant Labs

package diskwatch

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

// The worktree reap: the daemon reclaims the git worktrees nobody registered
// with Reliant.
//
// Reliant's own sweep (worktreesweep, worktreereclaim) only ever sees the
// worktree rows in its database. Agents also run plain `git worktree add`
// (into /tmp, ~/src/..., or straight under ~/.reliant/worktrees), and those
// checkouts, each with its own node_modules and build output, are never
// reclaimed by anything: on one machine they were most of 1,126 registered
// worktrees when its disk reached 96%.
//
// Every such worktree is still registered in its repository's `git worktree
// list`, and the repositories are the ones Reliant's own workspaces were made
// from, so the daemon finds them through the worktree root: each checkout
// there names its repository's git dir. For each repository it runs forge's
// worktree reaper, `<this binary> forge machine storage worktrees --repo <r> --apply
// --reliant-managed`, which removes a linked worktree only when it is
// unlocked, clean, holds no ignored file that is not rebuildable output, has
// had no activity for 24h (any file in it, build output included), has no
// nested repository or commits only it can reach, has its HEAD on a remote,
// and no process uses it; it moves the worktree aside and re-checks it before
// `git worktree remove` (never --force, never a branch deletion).
//
// --reliant-managed lets it judge the agent-made checkouts under the worktree
// root too. Reliant's own checkouts are protected there by their lock: the
// sweep locks every live and archived one (worktreereclaim.LockReason), and
// forge holds every locked worktree. One the sweep has not locked yet is at
// worst recreated from its branch by worktree.ensure on its chat's next tool
// call, since forge only removes what is clean, pushed and idle.
//
// Forge does not know the scratch directories (~/.reliant/scratch), where a
// .keep file keeps everything and a worktree is promised two days. So while it
// runs over a repository, the worktrees there are locked too
// (worktreereclaim.GuardReap): all of them where the idle reclaim
// (internal/idlereclaim), which knows both rules, removes them itself, else
// those a .keep file keeps. A repository whose worktrees cannot be locked is
// not reaped.
//
// It rides the storage reaper's schedule and single-flight
// (RELIANT_STORAGE_REAPER), at its own slower cadence: one pass runs git over
// every worktree of every repository. It never runs without the reaper.
//
// The daemon's in-process sweep (WorktreeSweep, worktreereclaim.SweepMachine)
// rides the same schedule. It reaches every linked worktree on the machine,
// captures each into a local ref before deleting it, and holds the daemon's
// admission lease, which this subprocess cannot. Its mode
// (RELIANT_WORKTREE_RECLAIM) decides what runs: on, the sweep alone; dry-run,
// the sweep's report and then this reap as before; off, this reap alone.
//
// Mode on is the one setting that does not need the storage reaper: where
// RELIANT_STORAGE_REAPER leaves the reaper off (a person's own machine, by
// default), RunReaper still runs the sweep on this schedule, in the same
// single-flight, and no other worktree work (reaper.go, runReaperOff). Dry-run and off
// keep riding the reaper, so no machine starts a pass, or an Inbox item, that
// it did not have before; and forge's subprocess reap only ever runs with the
// reaper.

const (
	// WorktreeReapInterval is how often the worktree reap runs.
	WorktreeReapInterval = 6 * time.Hour
	// WorktreeReapPressureInterval is how soon it repeats while a watched
	// volume is under pressure.
	WorktreeReapPressureInterval = 30 * time.Minute
	// worktreeReapRepoWall bounds one repository's pass, for a wedged child.
	worktreeReapRepoWall = 30 * time.Minute
	// reapLocksErrEvery is how often the same failure to clear a killed
	// pass's locks is logged.
	reapLocksErrEvery = time.Hour
	// worktreeRootDepth bounds the discovery walk: a Reliant workspace is
	// <root>/<project>/<name>-<id>/<repo>; agent checkouts sit higher.
	worktreeRootDepth = 4
	// worktreeRootMaxEntries bounds the directories discovery visits.
	worktreeRootMaxEntries = 20_000
)

// worktreeReapRunner reaps one repository's worktrees and returns once it has
// exited; like reaperRunner, a non-zero exit is a result, not an error. The
// process it starts inherits lock (worktreereclaim.ReapGuard.LockFile).
type worktreeReapRunner func(ctx context.Context, repo string, lock *os.File) (reaperRun, error)

// worktreeReapState is the worktree reap's state on a Watcher.
type worktreeReapState struct {
	run worktreeReapRunner
	// guarded by Watcher.mu
	last  time.Time
	sweep WorktreeSweep
	// lastApproval is when the last approved-only sweep started.
	lastApproval time.Time
	// scratchReclaimed: the idle reclaim removes scratch worktrees here.
	scratchReclaimed bool
	// locksCleared: no killed pass's locks are left to clear
	// (reapLocksTick).
	locksCleared bool
	// locksErr is the last failure to clear them that was logged, at
	// locksErrAt (reapLocksErrDue).
	locksErr   string
	locksErrAt time.Time
}

// WorktreeSweep is the daemon's in-process, machine-wide worktree reclaim
// (worktreereclaim.SweepMachine: every linked worktree on the machine,
// captured into a local ref before it is deleted). It rides this reap's
// schedule and single-flight. In mode on it REPLACES the forge subprocess
// below for worktrees: two deleters with different fences must never run
// side by side. In dry-run it only reports, and the forge reap runs as
// before. Off, or no Run, leaves the forge reap exactly as it was.
type WorktreeSweep struct {
	// Mode is "off", "dry-run" or "on".
	Mode string
	// Run runs one pass. approvedOnly is a pass over just the worktrees a
	// person has approved since the last one.
	Run func(ctx context.Context, trigger string, pressure, approvedOnly bool)
	// ApprovalsSince reports whether an approval was recorded after since.
	ApprovalsSince func(since time.Time) bool
}

// ConfigureWorktreeSweep installs the in-process worktree reclaim. Call
// before RunReaper. Nil-safe.
func (w *Watcher) ConfigureWorktreeSweep(s WorktreeSweep) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.worktreeReap.sweep = s
	w.mu.Unlock()
}

// ConfigureScratchReclaim says whether the idle reclaim removes the worktrees
// in scratch directories on this daemon. The reap then leaves every one of
// them to it, else only those a .keep file keeps. Call before RunReaper.
// Nil-safe.
func (w *Watcher) ConfigureScratchReclaim(removes bool) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.worktreeReap.scratchReclaimed = removes
	w.mu.Unlock()
}

// reapScope is what a worktree reap must leave alone.
func (w *Watcher) reapScope() worktreereclaim.ReapScope {
	w.mu.Lock()
	defer w.mu.Unlock()
	return worktreereclaim.ReapScope{
		ScratchRoot: filepath.Join(w.env.Home, ".reliant", "scratch"),
		StateDir:    filepath.Join(w.env.Home, ".reliant", "reclaim"),
		KeptOnly:    !w.worktreeReap.scratchReclaimed,
	}
}

// reapLocksTick unlocks the worktrees a killed daemon's reap left locked. It
// runs on every poll, whatever the modes, until none is left: that daemon's
// forge may still be running, and its locks stay until it has ended.
func (w *Watcher) reapLocksTick(ctx context.Context) {
	w.mu.Lock()
	done := w.worktreeReap.locksCleared
	w.mu.Unlock()
	if done || w.env.Home == "" {
		return
	}
	cleared, pending, err := worktreereclaim.ClearReapLocks(w.reapScope().StateDir)
	if cleared > 0 {
		logging.InfoContext(ctx, "[diskwatch] Unlocked worktrees an interrupted worktree reap had left locked", "worktrees", cleared)
	}
	if w.reapLocksErrDue(err) {
		logging.WarnContext(ctx, "[diskwatch] Could not unlock the worktrees of an interrupted worktree reap; trying again", "error", err)
	}
	w.setReapLocksCleared(pending == 0)
}

// reapLocksErrDue reports whether reapLocksTick should log err: when it is not
// the one logged last, else once per reapLocksErrEvery. The tick tries again
// on every poll, for as long as a repository cannot be read.
func (w *Watcher) reapLocksErrDue(err error) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err == nil {
		w.worktreeReap.locksErr = ""
		return false
	}
	now := w.now()
	if err.Error() == w.worktreeReap.locksErr && now.Sub(w.worktreeReap.locksErrAt) < reapLocksErrEvery {
		return false
	}
	w.worktreeReap.locksErr, w.worktreeReap.locksErrAt = err.Error(), now
	return true
}

func (w *Watcher) setReapLocksCleared(cleared bool) {
	w.mu.Lock()
	w.worktreeReap.locksCleared = cleared
	w.mu.Unlock()
}

func (w *Watcher) worktreeSweep() WorktreeSweep {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.worktreeReap.sweep
}

// worktreeApprovalTick runs an approved-only sweep when a person approved a
// worktree since the last one, so a decision is acted on within a minute,
// not at the next 6h pass. Only in mode on; dry-run reports approvals in its
// scheduled passes.
func (w *Watcher) worktreeApprovalTick(ctx context.Context, pressure bool) bool {
	s := w.worktreeSweep()
	if s.Run == nil || s.Mode != "on" || s.ApprovalsSince == nil {
		return false
	}
	w.mu.Lock()
	since := w.worktreeReap.lastApproval
	w.mu.Unlock()
	if !s.ApprovalsSince(since) || !w.tryAcquireReaper() {
		return false
	}
	defer w.releaseReaper()
	w.mu.Lock()
	w.worktreeReap.lastApproval = w.now()
	w.mu.Unlock()
	s.Run(ctx, "approval", pressure, true)
	return true
}

// worktreeReapCommandArgs is the argument list after the binary.
func worktreeReapCommandArgs(repo string) []string {
	return []string{"forge", "machine", "storage", "worktrees", "--repo", repo, "--apply", "--reliant-managed"}
}

// execWorktreeReap runs `<this binary> forge machine storage worktrees ...` for repo.
func execWorktreeReap(ctx context.Context, repo string, lock *os.File) (reaperRun, error) {
	if testing.Testing() {
		return reaperRun{}, errReaperUnderTest
	}
	self, err := os.Executable()
	if err != nil {
		return reaperRun{}, fmt.Errorf("resolve own executable: %w", err)
	}
	return runReaperProcess(ctx, self, worktreeReapCommandArgs(repo), lock)
}

// worktreeReapDue reports whether a worktree reap should run now.
func (w *Watcher) worktreeReapDue(now time.Time, pressure bool) bool {
	interval := WorktreeReapInterval
	if pressure {
		interval = WorktreeReapPressureInterval
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.worktreeReap.last.IsZero() || now.Sub(w.worktreeReap.last) >= interval
}

// worktreePressure reports whether a volume holding the home directory or the
// worktree root, where worktrees live, is under pressure.
func (w *Watcher) worktreePressure() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.valid {
		return false
	}
	for _, v := range w.vols {
		if w.pressure[v.key] && (v.has(RoleWorktrees) || v.has(RoleHome)) {
			return true
		}
	}
	return false
}

// worktreeReapTick runs a worktree reap if one is due and no reaper pass is
// running. It reports whether it reaped any repository.
func (w *Watcher) worktreeReapTick(ctx context.Context) bool {
	return w.worktreeTick(ctx, true)
}

// worktreeTick is worktreeReapTick; forgeReap false runs the in-process sweep
// alone, for a daemon whose storage reaper is off (worktreeSweepRunsAlone).
func (w *Watcher) worktreeTick(ctx context.Context, forgeReap bool) bool {
	pressure := w.worktreePressure()
	if !w.worktreeReapDue(w.now(), pressure) {
		return w.worktreeApprovalTick(ctx, pressure)
	}
	if !w.tryAcquireReaper() {
		return false
	}
	defer w.releaseReaper()
	trigger := "scheduled"
	if pressure {
		trigger = "pressure"
	}
	return w.worktreeReapPass(ctx, trigger, forgeReap) > 0
}

// worktreeSweepRunsAlone reports whether the in-process sweep is scheduled
// even with the storage reaper off: only in mode on, the one mode a person
// sets to have worktrees reclaimed. The default, dry-run, keeps riding the
// reaper (see the header).
func (w *Watcher) worktreeSweepRunsAlone() bool {
	s := w.worktreeSweep()
	return s.Run != nil && s.Mode == "on"
}

// worktreeReapPass reaps the worktrees of every repository the worktree root
// leads to, and returns how many repositories it ran over. The caller holds
// the reaper single-flight. forgeReap false runs only the in-process sweep. A
// failure is a WARN line: a failed clean-up must not take the daemon down.
func (w *Watcher) worktreeReapPass(ctx context.Context, trigger string, forgeReap bool) (reaped int) {
	defer func() {
		if r := recover(); r != nil {
			logging.WarnContext(ctx, "[diskwatch] Worktree reap panicked", "trigger", trigger, "panic", fmt.Sprint(r))
		}
	}()
	w.mu.Lock()
	w.worktreeReap.last = w.now()
	w.mu.Unlock()

	if s := w.worktreeSweep(); s.Run != nil && s.Mode != "off" && s.Mode != "" {
		s.Run(ctx, trigger, trigger == "pressure", false)
		if s.Mode == "on" || !forgeReap {
			return 1 // the sweep is this machine's only worktree deleter
		}
	}
	if !forgeReap {
		return 0
	}

	var repos []string
	for _, t := range w.targetList() {
		if t.Kind == KindWorktrees {
			repos = append(repos, worktreeRepos(t.Path)...)
		}
	}
	if len(repos) == 0 {
		return 0
	}
	logging.InfoContext(ctx, "[diskwatch] Worktree reap starting", "trigger", trigger, "repos", repos)
	for _, repo := range repos {
		if ctx.Err() != nil {
			return reaped
		}
		if w.reapRepo(ctx, repo) {
			reaped++
		}
	}
	return reaped
}

// reapRepo reaps one repository's worktrees with those the reap must leave
// alone locked, and reports whether it ran.
func (w *Watcher) reapRepo(ctx context.Context, repo string) bool {
	guard, err := worktreereclaim.GuardReap(repo, w.reapScope())
	if errors.Is(err, worktreereclaim.ErrReapRunning) {
		logging.InfoContext(ctx, "[diskwatch] Worktree reap skipped: another clean-up of the repository is running", "repo", repo)
		return false
	}
	if err != nil {
		logging.WarnContext(ctx, "[diskwatch] Worktree reap skipped: the scratch worktrees could not be locked", "repo", repo, "error", err)
		w.setReapLocksCleared(false)
		return false
	}
	defer func() {
		if err := guard.Release(); err != nil {
			logging.WarnContext(ctx, "[diskwatch] Could not unlock the scratch worktrees after the worktree reap; trying again", "repo", repo, "error", err)
			w.setReapLocksCleared(false)
		}
	}()

	began := time.Now()
	rctx, cancel := context.WithTimeout(ctx, worktreeReapRepoWall)
	defer cancel()
	run, err := w.worktreeReap.run(rctx, repo, guard.LockFile())
	attrs := []any{"repo", repo, "removed", strings.Count(run.Stdout, "removed worktree: "), "locked", guard.Locked(), "duration", time.Since(began).Round(time.Second)}
	switch {
	case err != nil:
		logging.WarnContext(ctx, "[diskwatch] Worktree reap failed", append(attrs, "error", err, "stderr", run.Stderr)...)
	case run.ExitCode != 0:
		logging.WarnContext(ctx, "[diskwatch] Worktree reap exited non-zero", append(attrs, "exit_code", run.ExitCode, "stderr", run.Stderr)...)
	default:
		logging.InfoContext(ctx, "[diskwatch] Worktree reap finished", attrs...)
	}
	return true
}

// worktreeRepos is the main checkout of every repository a linked worktree
// under root belongs to, sorted. It reads each checkout's `.git` file
// ("gitdir: <common>/worktrees/<name>") and its admin dir's commondir; it
// never runs git and never descends into a checkout.
func worktreeRepos(root string) []string {
	root = filepath.Clean(root)
	seen := map[string]bool{}
	entries := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		entries++
		if err != nil || entries > worktreeRootMaxEntries {
			if entries > worktreeRootMaxEntries {
				return fs.SkipAll
			}
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if p != root && (d.Name() == "node_modules" || d.Name() == ".git") {
			return fs.SkipDir
		}
		if repo := linkedWorktreeRepo(p); repo != "" {
			seen[repo] = true
			return fs.SkipDir
		}
		if rel, rerr := filepath.Rel(root, p); rerr == nil && rel != "." && strings.Count(rel, string(filepath.Separator)) >= worktreeRootDepth-1 {
			return fs.SkipDir
		}
		return nil
	})
	repos := make([]string, 0, len(seen))
	for r := range seen {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	return repos
}

// linkedWorktreeRepo is the main checkout of the repository dir is a linked
// worktree of, or "" when dir is not one (no .git file, a bare repository, a
// gitdir that does not resolve).
func linkedWorktreeRepo(dir string) string {
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(b))
	if !strings.HasPrefix(line, "gitdir:") {
		return ""
	}
	admin := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if !filepath.IsAbs(admin) {
		admin = filepath.Join(dir, admin)
	}
	common := filepath.Dir(filepath.Dir(admin)) // <common>/worktrees/<name>
	if c, err := os.ReadFile(filepath.Join(admin, "commondir")); err == nil {
		common = strings.TrimSpace(string(c))
		if !filepath.IsAbs(common) {
			common = filepath.Join(admin, common)
		}
	}
	common = filepath.Clean(common)
	if filepath.Base(common) != ".git" {
		return "" // a bare or separate git dir: no main checkout to run from
	}
	repo := filepath.Dir(common)
	if fi, err := os.Stat(common); err != nil || !fi.IsDir() {
		return ""
	}
	if real, err := filepath.EvalSymlinks(repo); err == nil {
		repo = real
	}
	return repo
}
