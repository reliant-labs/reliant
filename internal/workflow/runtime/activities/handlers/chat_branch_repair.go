// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// A GROUP CHAT'S BRANCH WORKSPACE THAT WENT MISSING IS PUT BACK WHERE IT WAS.
//
// A branch workspace's directory can vanish under a live binding: deleted by
// hand, a clean-up, a volume that detached. The chat's own worktree (its
// primary's branch workspace) has always been checked, and recreated, before
// a batch runs (ensureBatchWorkspace). An attached project's was not, so every
// call naming that project failed in a directory that did not exist. Now it
// is checked the same way, with the same daemon command (worktree.ensure with
// Repair, toolexec.WorkspaceEnsureCommand): the checkout is recreated AT THE
// SAME PATH FROM THE SAME BRANCH (the local branch, else its one
// remote-tracking ref), with whatever a reclaim capture kept put back. The
// binding, the branch name the chat's projects share, the folder's link and
// any pull request of the branch stay as they were.
//
// The alternative, dropping the binding so the project's next edit makes a
// fresh branch workspace, was rejected: it would fork the project's work onto
// a new branch while the old one still exists (a pull request open on it, its
// commits not on the new one), silently, and a directory that comes back (a
// volume re-attached) would be left bound to nothing.
//
// When the checkout cannot be recreated (its branch is gone everywhere, the
// project's checkout is missing on the machine), an edit never falls back to
// a main checkout: every call naming the attached project is refused with the
// reason and the way out (lostBranchRefusal), and so is an edit naming the
// primary, whose other calls keep the batch's fallback and its notice. The
// way out is the branch coming back (fetched again: the next call recreates
// the checkout) or the worktree tool's create with `project`, which replaces
// a binding known to be lost (bindCreatedWorktree).

// branchRepairs is what one batch learned about its chat's branch
// workspaces, by worktree id: each is checked once a batch, whichever of the
// batch's calls (or its pre-flight) gets there first.
type branchRepairs struct {
	mu   sync.Mutex
	byID map[string]*branchRepair
}

// branchRepair is one branch workspace as the batch found it.
type branchRepair struct {
	once sync.Once

	mu sync.Mutex
	// note is what the model is told about the workspace (recreated,
	// restored, incomplete), handed out once (takeNote).
	note string
	// lost is why the workspace is missing and could not be recreated; ""
	// when calls can run in it.
	lost string
	// blocked is why calls may not run in it yet (a clean-up the machine is
	// still retiring, a repository that was moved); the workspace itself is
	// there, so it never makes the binding replaceable.
	blocked string
}

func newBranchRepairs() *branchRepairs {
	return &branchRepairs{byID: map[string]*branchRepair{}}
}

func (r *branchRepairs) entry(id string) *branchRepair {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.byID[id]
	if !ok {
		e = &branchRepair{}
		r.byID[id] = e
	}
	return e
}

// settle records what the batch found about worktree id, unless it was
// checked already.
func (r *branchRepairs) settle(id, note, lost string) {
	e := r.entry(id)
	e.once.Do(func() { e.note, e.lost = note, lost })
}

// lostReason is why worktree id is lost, "" when the batch did not find it
// lost (or never looked).
func (r *branchRepairs) lostReason(id string) string {
	if r == nil || id == "" {
		return ""
	}
	r.mu.Lock()
	e, ok := r.byID[id]
	r.mu.Unlock()
	if !ok {
		return ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lost
}

// takeNote is the workspace's note the first time it is asked for, then "".
func (e *branchRepair) takeNote() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	note := e.note
	e.note = ""
	return note
}

type batchBranchRepairsKey struct{}

// withBatchBranchRepairs gives a batch's calls one record of its branch
// workspaces.
func withBatchBranchRepairs(ctx context.Context, r *branchRepairs) context.Context {
	return context.WithValue(ctx, batchBranchRepairsKey{}, r)
}

// batchBranchRepairsFrom is the batch's record; a call outside a batch (a
// test, a preview) gets one of its own.
func batchBranchRepairsFrom(ctx context.Context) *branchRepairs {
	if r, ok := ctx.Value(batchBranchRepairsKey{}).(*branchRepairs); ok && r != nil {
		return r
	}
	return newBranchRepairs()
}

// branchCheck is one branch workspace to check: wt, a worktree of project,
// on the machine selector names, where project's checkout is mainPath (""
// when it has none there, which leaves nothing to recreate it from).
type branchCheck struct {
	userID   string
	selector *toolexec.DaemonSelector
	project  *db.Project
	wt       *db.Worktree
	mainPath string
	audience string
}

// ensureChatBranch checks c's workspace once a batch, and recreates it when
// it is gone (the rule above). An executor that cannot ask the machine, and a
// machine that does not answer, leave the call as it was.
func (a *ExecuteToolsActivity) ensureChatBranch(ctx context.Context, c branchCheck) *branchRepair {
	e := batchBranchRepairsFrom(ctx).entry(c.wt.ID)
	e.once.Do(func() {
		note, lost, blocked := a.checkChatBranch(ctx, c)
		e.mu.Lock()
		e.note, e.lost, e.blocked = note, lost, blocked
		e.mu.Unlock()
	})
	return e
}

func (a *ExecuteToolsActivity) checkChatBranch(ctx context.Context, c branchCheck) (note, lost, blocked string) {
	ensurer, ok := a.toolExecutor.(workspaceEnsurer)
	if !ok || c.wt == nil || c.wt.Path == "" {
		return "", "", ""
	}
	// No FallbackPath: a branch workspace that cannot be recreated is
	// reported, never swapped for its project's main checkout.
	req := toolexec.WorkspaceEnsureRequest{Path: c.wt.Path, Audience: c.audience}
	if c.mainPath != "" && c.project != nil {
		// A repo list that cannot be read leaves it unrepaired, as the
		// batch's own check does: rebuilding from a guess at the layout is
		// worse than saying it is gone.
		if repos, err := a.rows.ListReposByProject(ctx, c.project.ID); err == nil {
			req.Repair = true
			req.WorktreeID = c.wt.ID
			req.Branch = c.wt.Branch
			req.Repos = toolexec.WorkspaceReposOf(c.mainPath, repos)
			if m := c.wt.CleanupMetadata; m != nil {
				req.Retire = m.RetireFence
			}
		}
	}
	resp, err := ensureWorkspace(ctx, ensurer, c.userID, c.selector, req)
	if err == nil && resp.Status == toolexec.WorkspaceUnlinked {
		logging.WarnContext(ctx, "[ChatBranches] A branch workspace of the chat lost its git repository; its calls are refused",
			"worktreeID", c.wt.ID, "path", c.wt.Path, "detail", resp.Detail)
		machine := daemonplacement.MachineName(ctx, a.repo, ptrValue(c.wt.DaemonID))
		return "", "", unlinkedWorkspaceRefusal(c.wt, machine, resp.Detail, false)
	}
	if blocked = retirementRefusal(c.wt.Path, req.Retire, resp, err); blocked != "" {
		return "", "", blocked
	}
	if err != nil {
		logging.WarnContext(ctx, "[ChatBranches] Could not check a branch workspace of the chat", "worktreeID", c.wt.ID, "path", c.wt.Path, "error", err)
		return "", "", ""
	}
	if resp.Status == toolexec.WorkspaceFallback {
		reason := strings.TrimSpace(resp.Detail)
		if reason == "" && resp.Notice != nil {
			reason = strings.TrimSpace(resp.Notice.Reason)
		}
		if reason == "" {
			reason = "no reason was given"
		}
		logging.WarnContext(ctx, "[ChatBranches] A branch workspace of the chat is missing and could not be recreated",
			"worktreeID", c.wt.ID, "path", c.wt.Path, "branch", c.wt.Branch, "reason", reason)
		return "", reason, ""
	}
	if resp.Status != toolexec.WorkspacePresent {
		logging.InfoContext(ctx, "[ChatBranches] A branch workspace of the chat was missing", "worktreeID", c.wt.ID, "status", resp.Status, "path", c.wt.Path)
	}
	return workspaceNoticeText(resp.Notice), "", ""
}

// ensureAttachedBranches checks, before a batch runs in a group chat's
// folder, each attached project's branch workspace on the batch's machine
// (daemonID), so the folder's links lead somewhere. It returns what the model
// is told about them.
func (a *ExecuteToolsActivity) ensureAttachedBranches(ctx context.Context, chat *db.Chat, primary *db.Project, selector *toolexec.DaemonSelector, daemonID, audience string) string {
	if !isGroupChat(chat) {
		return ""
	}
	var notes strings.Builder
	for _, p := range chatProjects(ctx, a.chatProjects, a.rows, chat, primary) {
		if p.primary || p.branch == nil {
			continue
		}
		if owner := ptrValue(p.branch.DaemonID); owner != "" && daemonID != "" && owner != daemonID {
			continue // Another machine's: never checked, or recreated, here.
		}
		checkout := resolveCallCheckout(ctx, a.repo, a.machines, p.project, selector, true)
		e := a.ensureChatBranch(ctx, branchCheck{userID: p.project.UserID, selector: checkout.pin(selector), project: p.project, wt: p.branch, mainPath: checkout.main.Path, audience: audience})
		notes.WriteString(e.takeNote())
		if e.lost != "" {
			notes.WriteString(lostBranchNote(p, e.lost))
		}
	}
	return notes.String()
}

// lostBranchNote tells the model, before any call names the project, that
// its branch workspace is gone.
func lostBranchNote(p chatProject, reason string) string {
	return fmt.Sprintf("[Branch workspace missing] This chat's branch workspace of %q, %s (branch `%s`), no longer exists on this machine and could not be recreated: %s. "+
		"Calls naming %q are refused until it is back; its link in the group folder leads nowhere.\n\n",
		p.value, p.branch.Path, p.branch.Branch, reason, p.value)
}

// lostBranchRefusal answers a call to a project whose branch workspace is
// missing and could not be recreated: nothing ran, and the project's main
// checkout was not used in its place.
func lostBranchRefusal(target chatProject, wt *db.Worktree, reason string) string {
	return fmt.Sprintf("This chat's branch workspace of %q, %q at %s (branch `%s`), is missing from this machine and could not be recreated from its branch: %s. "+
		"Nothing ran, and the project's main checkout was not used in its place. "+
		"If the branch still exists somewhere (pushed, or on another machine), fetch it into the project's checkout here and call again: the workspace is then recreated from it. "+
		"Otherwise make a new branch workspace with the worktree tool (action create, `%s` %q), which replaces this one, and tell the user the old branch's uncommitted work is lost.",
		target.value, wt.Name, wt.Path, wt.Branch, reason, tools.ProjectParam, target.value)
}
