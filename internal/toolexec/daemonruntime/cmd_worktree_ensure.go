// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/worktreereclaim"
)

// =============================================================================
// worktree.ensure
// =============================================================================
//
// Runs before a batch of a chat's tools (and when the user asks for a repair):
// is the directory they are about to run in still there? A worktree directory
// can vanish from under the daemon — deleted by the user, a GC, a crash, a
// volume that detached — and every tool, shell and background process bound
// to it then failed before running, with no way out. So:
//
//   - present: nothing to do (a stat per checkout).
//   - present, but its repository was moved: link it to the repository again
//     (cmd_worktree_relink.go), or say why it cannot be; git fails there.
//   - missing, and a worktree reliant created: recreate it in place from its
//     branch, one checkout per nested repo, with the same code that restores
//     an archived workspace (recreateWorktree).
//   - missing, and not recreatable: name the project's main checkout, so the
//     call still runs.
//   - missing, and the main checkout is too: name no directory. Nothing runs
//     anywhere else, $HOME least of all: a command meant for a project's
//     folder does not belong in the user's own files.
//
// Every one of those changes is something the model must be told: it believes
// it is working in a directory that it is not. The daemon remembers the latest
// change per workspace and hands it to each audience (thread) once, so a
// branch of the chat — a new thread sharing the worktree — hears about a
// repair it did not trigger, and nobody hears it twice.

func init() {
	RegisterCommand(toolexec.WorkspaceEnsureCommand, handleWorktreeEnsure)
}

// workspaceNoticeTTL bounds how long a change is still reported to threads
// that have not run since it happened.
const workspaceNoticeTTL = 24 * time.Hour

// missingFolderTTL is how long a check that found a folder missing refuses
// writes under it. Every batch checks again before it runs, so it covers the
// calls that follow; a path the user reuses later is theirs to create.
const missingFolderTTL = 10 * time.Minute

var sharedWorkspaceEnsurer = newWorkspaceEnsurer()

func handleWorktreeEnsure(ctx context.Context, payload []byte) ([]byte, error) {
	var req toolexec.WorkspaceEnsureRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	return json.Marshal(sharedWorkspaceEnsurer.ensure(ctx, req))
}

type workspaceEnsurer struct {
	mu     sync.Mutex
	byPath map[string]*workspaceRecord
	// missing are the folders a check found gone with nowhere else to run,
	// and when: writes under them must not bring them back (missingFolder).
	missing map[string]time.Time
	now     func() time.Time
	// retire re-locks a revived worktree's checkouts as restored under the
	// archive fence it names (WorkspaceEnsureRequest.Retire).
	retire func(ctx context.Context, w worktreereclaim.Worktree) worktreereclaim.Result
}

func newWorkspaceEnsurer() *workspaceEnsurer {
	return &workspaceEnsurer{
		byPath:  map[string]*workspaceRecord{},
		missing: map[string]time.Time{},
		now:     time.Now,
		retire:  retireWithReclaimer,
	}
}

// retireWithReclaimer is the unarchive's re-lock (an ACTIVE reconcile that
// names the fence to retire), through the same reclaimer the sweep's
// removals use, so it waits for one in progress on this worktree and makes
// any not yet started refuse.
func retireWithReclaimer(ctx context.Context, w worktreereclaim.Worktree) worktreereclaim.Result {
	r, err := sharedWorktreeReclaimer()
	if err != nil {
		return worktreereclaim.Result{ID: w.ID, Outcome: worktreereclaim.OutcomeError, Error: err.Error()}
	}
	return r.Reconcile(ctx, worktreereclaim.Request{Worktrees: []worktreereclaim.Worktree{w}}).Results[0]
}

// retireFence requires positive retirement before observing or recreating the
// workspace. A deferred old remover can still delete a present directory.
func (e *workspaceEnsurer) retireFence(ctx context.Context, root string, req toolexec.WorkspaceEnsureRequest) bool {
	if req.Retire == "" {
		return true
	}
	if req.WorktreeID == "" || e.retire == nil {
		return false
	}
	w := worktreereclaim.Worktree{ID: req.WorktreeID, Path: root, State: worktreereclaim.StateActive, Retire: req.Retire}
	for _, repo := range req.Repos {
		w.Checkouts = append(w.Checkouts, worktreereclaim.Checkout{RepoPath: repo.RepoPath, Rel: repo.Rel})
	}
	switch res := e.retire(ctx, w); res.Outcome {
	case worktreereclaim.OutcomeLocked, worktreereclaim.OutcomeGone:
		return true
	default:
		logging.WarnContext(ctx, "worktree.ensure: could not retire a revived workspace's archive fence",
			"path", root, "worktree_id", req.WorktreeID, "outcome", res.Outcome, "reason", res.Reason, "detail", res.Detail, "error", res.Error)
		return false
	}
}

// workspaceRecord is what the daemon knows about one workspace directory. Its
// lock also serializes ensures of that directory: two threads of one chat (or
// a chat and its branch) run batches concurrently, and must not both recreate
// the same checkout.
type workspaceRecord struct {
	mu     sync.Mutex
	notice *toolexec.WorkspaceNotice
	told   map[string]bool
}

func (e *workspaceEnsurer) record(path string) *workspaceRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	rec := e.byPath[path]
	if rec == nil {
		rec = &workspaceRecord{}
		e.byPath[path] = rec
	}
	return rec
}

// announce replaces the workspace's latest change. Nobody has been told it.
func (r *workspaceRecord) announce(n toolexec.WorkspaceNotice) {
	r.notice = &n
	r.told = map[string]bool{}
}

// noticeFor hands the latest change to audience, once. An empty audience is
// told nothing and consumes nothing.
func (r *workspaceRecord) noticeFor(audience string, now time.Time) *toolexec.WorkspaceNotice {
	if r.notice == nil {
		return nil
	}
	if now.Sub(r.notice.At) > workspaceNoticeTTL {
		r.notice, r.told = nil, nil
		return nil
	}
	if audience == "" || r.told[audience] {
		return nil
	}
	r.told[audience] = true
	n := *r.notice
	return &n
}

func (e *workspaceEnsurer) ensure(ctx context.Context, req toolexec.WorkspaceEnsureRequest) toolexec.WorkspaceEnsureResponse {
	if req.Path == "" {
		return toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspacePresent}
	}
	root := filepath.Clean(req.Path)
	rec := e.record(root)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	now := e.now()
	if !e.retireFence(ctx, root, req) {
		return toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspaceBlocked, Detail: "workspace cleanup is still retiring; retry this operation shortly"}
	}

	checkouts := ensureCheckouts(req)
	unlinked, unlinkedReason := relinkCheckouts(ctx, root, checkouts)
	missing := missingCheckouts(root, checkouts)
	rootOK := osutil.ValidateWorkingDir(root) == nil

	if rootOK && len(missing) == 0 && len(unlinked) == 0 {
		// Back after a fallback or with its missing checkouts restored (a
		// volume re-attached, the user rebuilt it): calls run here again, and
		// whoever was moved elsewhere has to know.
		if prev := rec.notice; prev != nil && (prev.Kind == toolexec.NoticeFallback || prev.Kind == toolexec.NoticeIncomplete) {
			rec.announce(toolexec.WorkspaceNotice{
				Kind:                toolexec.NoticeRestored,
				WorkspacePath:       root,
				RunningIn:           root,
				PreviouslyRunningIn: prev.RunningIn,
				Branch:              req.Branch,
				At:                  now,
			})
		}
		return toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspacePresent, Path: root, Notice: rec.noticeFor(req.Audience, now)}
	}

	reason := "it is not a worktree reliant created, and only those are recreated"
	if req.Repair && len(checkouts) == 0 {
		reason = "no repositories were described to recreate it from"
	}
	if req.Repair && len(missing) > 0 {
		// Recreate exactly what is missing: when the root is gone that is
		// every checkout, but a single deleted nested repo is rebuilt alone.
		var ok bool
		var restored string
		if ok, reason, restored = repairWorkspace(ctx, root, req, missing); ok {
			// Gone retires the absent old checkout, but recreation's best-effort
			// locking is not proof. Require the restored lock before tool admission.
			if !e.retireFence(ctx, root, req) {
				return toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspaceBlocked, Detail: "workspace was recreated but its restored lock could not be confirmed; retry shortly"}
			}
			logging.InfoContext(ctx, "worktree.ensure: recreated a missing workspace from its branch",
				"path", root, "branch", req.Branch, "worktree_id", req.WorktreeID, "checkouts", checkoutRels(missing))
			rec.announce(toolexec.WorkspaceNotice{
				Kind:          toolexec.NoticeRepaired,
				WorkspacePath: root,
				RunningIn:     root,
				Branch:        req.Branch,
				Checkouts:     checkoutRels(missing),
				RestoredWork:  restored,
				Unlinked:      checkoutRels(unlinked),
				Reason:        unlinkedReason,
				At:            now,
			})
			return toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspaceRepaired, Path: root, Notice: rec.noticeFor(req.Audience, now)}
		}
	}

	if len(unlinked) > 0 {
		if len(missing) > 0 {
			unlinkedReason = reason + "; " + unlinkedReason
		}
		missing, reason = append(missing, unlinked...), unlinkedReason
		if len(missing) == len(checkouts) {
			// Its files are there, and git works in none of them.
			logging.WarnContext(ctx, "worktree.ensure: workspace lost its git repository and could not be linked to the project's; calls run nowhere",
				"path", root, "branch", req.Branch, "reason", reason)
			return toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspaceUnlinked, Path: root, Detail: reason}
		}
	}

	// Some checkouts are there: the workspace is still the right place to
	// run, only incomplete. Moving the chat elsewhere would cost it the ones
	// that survived.
	if rootOK && len(missing) < len(checkouts) {
		rels := checkoutRels(missing)
		prev := rec.notice
		news := prev == nil || prev.Kind != toolexec.NoticeIncomplete || !slices.Equal(prev.Checkouts, rels) || !slices.Equal(prev.Unlinked, checkoutRels(unlinked))
		if news {
			logging.WarnContext(ctx, "worktree.ensure: workspace is missing checkouts that could not be recreated",
				"path", root, "branch", req.Branch, "missing", rels, "without_repository", checkoutRels(unlinked), "reason", reason)
		}
		// Files without git look like a working checkout: said on every
		// batch, where a directory that is not there is said once.
		if news || len(unlinked) > 0 {
			rec.announce(toolexec.WorkspaceNotice{
				Kind:          toolexec.NoticeIncomplete,
				WorkspacePath: root,
				RunningIn:     root,
				Branch:        req.Branch,
				Checkouts:     rels,
				Unlinked:      checkoutRels(unlinked),
				Reason:        reason,
				At:            now,
			})
		}
		return toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspaceIncomplete, Path: root, Detail: reason, Notice: rec.noticeFor(req.Audience, now)}
	}

	dir := fallbackDir(req.FallbackPath, root)
	if dir == "" {
		// No notice: there is no change to report once, and a server that
		// predates this answer would word it as having run somewhere.
		if e.noteMissing(root, req.FallbackPath) {
			logging.WarnContext(ctx, "worktree.ensure: workspace is missing and there is no main checkout to run in; calls run nowhere",
				"path", root, "branch", req.Branch, "main_checkout", req.FallbackPath, "reason", reason)
		}
		return toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspaceFallback, Detail: reason}
	}
	if prev := rec.notice; prev == nil || prev.Kind != toolexec.NoticeFallback || prev.RunningIn != dir {
		logging.WarnContext(ctx, "worktree.ensure: workspace is missing and could not be recreated; running elsewhere",
			"path", root, "branch", req.Branch, "fallback", dir, "reason", reason)
		rec.announce(toolexec.WorkspaceNotice{
			Kind:          toolexec.NoticeFallback,
			WorkspacePath: root,
			RunningIn:     dir,
			Branch:        req.Branch,
			Reason:        reason,
			At:            now,
		})
	}
	return toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspaceFallback, Path: dir, Detail: reason, Notice: rec.noticeFor(req.Audience, now)}
}

// ensureCheckouts lists the checkouts a workspace is made of, parents before
// the repos nested inside them (a nested checkout lands inside its parent's,
// and git will not populate a parent into a directory that already exists).
// Nil when the request describes none, which means only the root is checked.
func ensureCheckouts(req toolexec.WorkspaceEnsureRequest) []toolexec.WorkspaceEnsureRepo {
	if !req.Repair {
		return nil
	}
	out := slices.Clone(req.Repos)
	slices.SortStableFunc(out, func(a, b toolexec.WorkspaceEnsureRepo) int {
		return relDepth(a.Rel) - relDepth(b.Rel)
	})
	return out
}

func relDepth(rel string) int {
	rel = strings.Trim(filepath.ToSlash(rel), "/")
	if rel == "" {
		return 0
	}
	return strings.Count(rel, "/") + 1
}

// missingCheckouts are those with no git checkout at their path. A directory
// without a .git in it is not a checkout: tools run there see nothing of the
// branch.
func missingCheckouts(root string, checkouts []toolexec.WorkspaceEnsureRepo) []toolexec.WorkspaceEnsureRepo {
	var missing []toolexec.WorkspaceEnsureRepo
	for _, c := range checkouts {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(c.Rel), ".git")); err != nil {
			missing = append(missing, c)
		}
	}
	return missing
}

func checkoutRels(checkouts []toolexec.WorkspaceEnsureRepo) []string {
	rels := make([]string, 0, len(checkouts))
	for _, c := range checkouts {
		rels = append(rels, filepath.ToSlash(c.Rel))
	}
	return rels
}

// repairWorkspace recreates the given checkouts of root from req.Branch, or
// says why it cannot. It refuses rather than guesses: a repository that is
// gone, or a directory where a checkout belongs that holds files of its own,
// is left exactly as it is. restored describes work put back from a reclaim
// capture (recreateWorktree), "" when there was none.
func repairWorkspace(ctx context.Context, root string, req toolexec.WorkspaceEnsureRequest, checkouts []toolexec.WorkspaceEnsureRepo) (ok bool, reason, restored string) {
	if req.Branch == "" {
		return false, "the workspace has no branch recorded", ""
	}
	repos := make([]worktreeRecreateRepo, 0, len(checkouts))
	for _, c := range checkouts {
		if _, err := os.Stat(filepath.Join(c.RepoPath, ".git")); err != nil {
			return false, fmt.Sprintf("the project's repository %s is missing on this machine", c.RepoPath), ""
		}
		dest := filepath.Join(root, filepath.FromSlash(c.Rel))
		// Where the checkout belongs there is a directory without one. Empty,
		// it is ours to replace; with files in it, it is somebody's.
		if entries, err := os.ReadDir(dest); err == nil {
			if len(entries) > 0 {
				return false, fmt.Sprintf("%s exists but is not a git checkout, and was left alone", dest), ""
			}
			if err := os.Remove(dest); err != nil {
				return false, fmt.Sprintf("could not clear the empty directory %s: %v", dest, err), ""
			}
		}
		repos = append(repos, worktreeRecreateRepo{RepoPath: c.RepoPath, Rel: c.Rel})
	}
	resp := recreateWorktree(ctx, worktreeRecreateRequest{
		WorktreePath: root,
		Branch:       req.Branch,
		WorktreeID:   req.WorktreeID,
		Fence:        req.Retire,
		Repos:        repos,
	})
	if !resp.Success {
		return false, resp.Error, ""
	}
	return true, "", resp.CaptureNote
}

// fallbackDir is where calls run when their workspace is gone: the project's
// main checkout, when it is a usable directory and not the missing workspace
// itself. "" is nowhere.
func fallbackDir(mainCheckout, missing string) string {
	if mainCheckout == "" {
		return ""
	}
	dir := filepath.Clean(mainCheckout)
	if dir == missing || osutil.ValidateWorkingDir(dir) != nil {
		return ""
	}
	return dir
}

// noteMissing remembers folders found gone with nowhere else to run, and
// reports whether any of them is news.
func (e *workspaceEnsurer) noteMissing(folders ...string) (news bool) {
	now := e.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, dir := range folders {
		if dir == "" {
			continue
		}
		dir = filepath.Clean(dir)
		if at, known := e.missing[dir]; !known || now.Sub(at) > missingFolderTTL {
			news = true
		}
		e.missing[dir] = now
	}
	return news
}

// missingFolder is the folder noteMissing remembers that path lies under and
// that is still gone, or "". The folder itself is not under it: making it
// again is how it comes back.
//
// The file tools name an absolute path, not the workspace it belongs to, and
// create the directories above a new file. A server that predates the empty
// answer sends their calls on, and a stray folder with one file in it would
// then pass for the project.
func (e *workspaceEnsurer) missingFolder(path string) string {
	path = filepath.Clean(path)
	now := e.now()
	e.mu.Lock()
	defer e.mu.Unlock()
	for dir, at := range e.missing {
		if now.Sub(at) > missingFolderTTL {
			delete(e.missing, dir)
			continue
		}
		if !strings.HasPrefix(path, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator)) {
			continue
		}
		if _, err := os.Stat(dir); err == nil {
			delete(e.missing, dir)
			continue
		}
		return dir
	}
	return ""
}

// refuseInMissingWorkspace refuses to create path when that would make a
// workspace folder that is missing (missingFolder).
func refuseInMissingWorkspace(path string) error {
	if dir := sharedWorkspaceEnsurer.missingFolder(path); dir != "" {
		return fmt.Errorf("the folder %s does not exist on this machine, so nothing was written to %s", dir, path)
	}
	return nil
}
