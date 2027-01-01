// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/chatviews"

	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// workspaceEnsurer is what a batch needs from the tool executor to recover the
// directory its calls run in: a way to ask the daemon that runs them (see
// toolexec.WorkspaceEnsureCommand). toolexec.RemoteExecutor has it; an
// executor without it skips recovery and runs the batch as it always did.
type workspaceEnsurer interface {
	EnsureWorkspace(ctx context.Context, userID string, selector *toolexec.DaemonSelector, req toolexec.WorkspaceEnsureRequest) (*toolexec.WorkspaceEnsureResponse, error)
}

// boundThreadReviver is the reviver of a worktree that a sub-agent thread is
// bound to; it also takes back a hand-made archive whose directory was left
// in place (store.ReviveArchivedWorktreeForBoundThread). store.WorktreeExtStore
// has it; a reviver without it revives only what ReviveArchivedWorktree does.
type boundThreadReviver interface {
	ReviveArchivedWorktreeForBoundThread(ctx context.Context, id string) (string, error)
}

// batchWorkspace is where a batch's calls run, as the daemon answered, and
// what the model has to be told about it.
type batchWorkspace struct {
	// path replaces the run's working directory for every call of the batch;
	// "" leaves it as it was.
	path string
	// note goes in front of the result of the batch's first call that touches
	// the machine (noteIndex); "" says nothing.
	note      string
	noteIndex int
	// blocked refuses machine calls without failing the conversation activity.
	blocked string
	// folderBlocked says blocked is about the group folder alone, which a
	// call naming its project never starts in: such a call runs.
	folderBlocked bool
	// groupFolder is the group chat's folder of its projects on the batch's
	// machine, where its calls in the primary's checkout start; "" for none.
	groupFolder string
	// recheck, set when blocked passes by itself (a clean-up the machine is
	// finalizing), asks the machine again: "" once the batch's calls may
	// run. wait_for_machine is let through with it (refusalFor) to wait
	// the block out instead of being refused with it.
	recheck tools.WorkspaceGate
}

// refusalFor is the refusal of one of the batch's calls: blocked, except for a
// wait_for_machine that can wait the block out (recheck), and for a call that
// names its project while only the group folder is in the way.
func (w batchWorkspace) refusalFor(call message.ToolCall) string {
	if w.recheck != nil && call.Name == tools.ToolWaitForMachine {
		return ""
	}
	if w.folderBlocked && namesProject(call) {
		return ""
	}
	return w.blocked
}

// callContext is ctx for the batch's call to the tool name: a
// wait_for_machine let through by refusalFor waits on recheck too.
func (w batchWorkspace) callContext(ctx context.Context, name string) context.Context {
	if w.recheck != nil && name == tools.ToolWaitForMachine {
		return tools.WithWorkspaceGate(ctx, w.recheck)
	}
	return ctx
}

// ensureBatchWorkspace checks — and, when it is gone, recovers — the directory
// a batch's calls are about to run in, ONCE, before any of them runs.
//
// This is the point a chat's working directory is resolved for its tools, and
// the only one that both knows what the directory should hold (the worktree's
// branch and repos are in the database) and can reach the machine it lives on.
// A worktree that vanished — deleted, GC'd, a detached volume — used to make
// every call fail before running ("working directory does not exist"), turn
// after turn, with nothing able to break the loop. Now the owning daemon
// recreates it from its branch, or names the project's main checkout, and the
// batch runs there. With neither on the machine, its machine calls are refused
// (missing_folder.go).
//
// Once per batch rather than per call: one round trip a turn, and the batch's
// parallel calls cannot race each other into two repairs. A batch that never
// touches the machine asks it nothing — that round trip could wake nothing,
// but would still be paid for no reason. Every failure (a machine that is
// asleep or too old to know the command) leaves the batch exactly as it was.
//
// advertised is the group folder the batch's calls were made for ("" for
// none): the batch waits for a machine that gives no answer about it, and is
// blocked when none comes (awaitAdvertisedFolder).
func (a *ExecuteToolsActivity) ensureBatchWorkspace(
	ctx context.Context,
	rtx *types.RuntimeContext,
	calls []message.ToolCall,
	skip func(message.ToolCall) bool,
	advertised string,
) batchWorkspace {
	out := batchWorkspace{noteIndex: -1}
	ensurer, ok := a.toolExecutor.(workspaceEnsurer)
	if !ok || rtx == nil || rtx.ChatID == "" {
		return out
	}
	for i, call := range calls {
		if !skip(call) && tools.NeedsMachine(call.Name) {
			out.noteIndex = i
			break
		}
	}
	if out.noteIndex < 0 {
		return out
	}

	chat, err := chatviews.Of(a.repo).GetChat(ctx, rtx.ChatID)
	if err != nil || chat.NoMachine || chat.ProjectID == "" {
		return out
	}
	project, err := a.rows.GetProject(ctx, chat.ProjectID)
	if err != nil || project == nil {
		return out
	}
	// The worktree the calls run in, as loadWorktreeInfo picks it: the
	// thread's own when a spawn gave it one, else the chat's.
	worktreeID, threadBound, err := effectiveWorktreeID(ctx, a.repo, chat, rtx.Thread)
	if err != nil {
		return out
	}
	var worktree *db.Worktree
	if worktreeID != nil && *worktreeID != "" {
		if wt, err := a.rows.GetWorktree(ctx, *worktreeID); err == nil {
			worktree = wt
		}
	}
	if threadBound && worktree != nil {
		// A group chat's thread at home in an attached project: its
		// worktree is checked, and recreated, as that project's.
		home, err := threadHome(ctx, a.rows, chat, project, worktree.ID)
		if err != nil {
			out.blocked = err.Error()
			return out
		}
		if home != nil {
			project = home
		}
	}
	// A chat that is working again in a worktree the sweep archived under it
	// (its work had landed and it had gone quiet) gets it back: the row is
	// made live before anything runs, and the repair below recreates the
	// checkout from its branch if it was removed.
	retire, revived := a.reviveWorktree(ctx, chat, project, worktree, threadBound)
	// A thread-bound workspace that cannot be loaded, or is still archived,
	// is refused call by call with the reason (loadWorktreeInfo); there is
	// nothing here to check.
	if worktree != nil && worktree.DeletedAt != nil {
		out.blocked = "This workspace is archived with preserved work. Restore it through the worktree recovery UI before running machine tools; branch-only recreation would omit saved dirty or untracked files."
		if threadBound {
			// A sub-agent cannot reach the recovery UI: say who can.
			out.blocked += fmt.Sprintf(" Your machine tools cannot run until then. Tell your parent (spawn_send to \"parent\"): the user can restore worktree %q from the Reliant UI, or your parent can spawn a new sub-agent in a fresh worktree from branch `%s`.", worktree.Name, worktree.Branch)
		}
		return out
	}
	if threadBound && worktree == nil {
		return out
	}
	// A thread bound to the project's MAIN worktree row (spawn(worktree:
	// "main")) is bound to the main checkout, which is each machine's own:
	// the row's path mirrors projects.path, the creating machine's. It runs,
	// and is checked, where any main-checkout call is.
	boundToMain := threadBound && worktree.IsMain
	if boundToMain {
		threadBound, worktree = false, nil
	}

	// The machine the calls are routed to (toolDaemonSelector, exactly as
	// the calls it precedes) and the project's checkout THERE: the check must
	// look at the disk they will run on, at that disk's path.
	worktreeDaemon := ""
	if worktree != nil && worktree.DaemonID != nil {
		worktreeDaemon = *worktree.DaemonID
	}
	selector := toolDaemonSelector(worktreeDaemon, threadBoundExplicit(threadBound, worktreeDaemon, chatDaemonSelector(chat, rtx.DaemonSelector)))
	inBranch := worktree != nil && !worktree.IsMain && worktree.Path != ""
	checkout := resolveCallCheckout(ctx, a.repo, a.machines, project, selector, !inBranch)
	if checkout.missing != nil {
		// Not a stuck run: every machine call of the batch answers with the
		// reason and the way out, and the next batch checks again.
		out.blocked = missingRefusal(checkout.missing)
		return out
	}
	if inBranch && worktreeDaemon != "" && checkout.daemonID != "" && checkout.daemonID != worktreeDaemon {
		// A selector the workflow or node configures keeps its precedence
		// (toolDaemonSelector), and here it named a machine that is not the
		// branch workspace's owner. The workspace exists on its owner alone:
		// running there would carry the owner's path to a disk without it,
		// and the ensure below would recreate the worktree on a machine that
		// does not own it — two diverging copies of one branch (#2085).
		// Nothing is sent; every machine call says why.
		logging.WarnContext(ctx, "[ExecuteTools] Selector routes a branch workspace's calls away from its owner; refused",
			"chatID", rtx.ChatID, "worktreeID", worktree.ID, "owner", worktreeDaemon, "selected", checkout.daemonID)
		out.blocked = foreignWorkspaceMachineRefusal(worktree, worktreeDaemon, checkout.daemonID)
		return out
	}
	selector = checkout.pin(selector)
	mainPath := checkout.main.Path

	// The directory the calls would run in: buildToolRequest's own priority,
	// where a thread-bound worktree beats the run's path. A group chat's run
	// that began in its primary's main checkout runs in the branch workspace
	// an edit made since (groupRunPath).
	runPath := rtx.ProjectPath
	if !threadBound {
		runPath = groupRunPath(chat, runPath, checkout, branchPath(worktree))
	}
	path := checkout.path(runPath, branchPath(worktree))
	switch {
	case threadBound:
		path = worktree.Path
	case boundToMain:
		// Not the path it inherited (the parent's, which may be a branch
		// workspace): the main checkout on this machine.
		path = mainPath
	}
	if path == "" {
		return out
	}
	if !threadBound && (rtx.ProjectPath != "" || boundToMain) && !samePath(path, rtx.ProjectPath) {
		// The run's path was rebased onto this machine's checkout (the chat
		// changed machine since it was computed): every call runs there.
		out.path = path
	}

	req := toolexec.WorkspaceEnsureRequest{Path: path, Audience: rtx.Thread}
	if req.Audience == "" {
		req.Audience = rtx.ChatID
	}
	// A thread-bound workspace never falls back to the main checkout: the
	// sub-agent's tools would write to the wrong branch there.
	if !threadBound && mainPath != "" && !samePath(path, mainPath) {
		req.FallbackPath = mainPath
	}
	// Only the chat's own worktree is recreated — a directory reliant made for
	// it, whose branch and repos are on record, from the owner's checkout.
	// The main checkout, and a run pointed somewhere else, only fall back.
	// A repo list that cannot be read leaves the request without a repair:
	// rebuilding a workspace from a guess at its layout is worse than
	// falling back.
	if inBranch && worktree.DeletedAt == nil && mainPath != "" && samePath(path, worktree.Path) {
		if repos, err := a.rows.ListReposByProject(ctx, project.ID); err == nil {
			req.Repair = true
			req.WorktreeID = worktree.ID
			req.Branch = worktree.Branch
			req.Repos = toolexec.WorkspaceReposOf(mainPath, repos)
			req.Retire = retire
		}
	}

	if retire != "" && req.Retire != retire {
		out.blocked = "Workspace cleanup retirement requires its repository layout. Retry once the project repositories are available; no machine tools ran."
		return out
	}

	resp, err := ensureWorkspace(ctx, ensurer, project.UserID, selector, req)
	unanswered := advertised != "" && toolexec.GroupWorkspaceUnanswered(err)
	if err != nil {
		logging.WarnContext(ctx, "[ExecuteTools] Could not check the batch's working directory",
			"chatID", rtx.ChatID, "path", path, "error", err)
	}
	// Before the clean-up's refusal, which offers waiting: no wait brings
	// these back.
	if err == nil && resp.Status == toolexec.WorkspaceFallback && threadBound {
		logging.WarnContext(ctx, "[ExecuteTools] Thread's worktree is missing and could not be recreated; its calls are refused",
			"chatID", rtx.ChatID, "thread", rtx.Thread, "path", path, "detail", resp.Detail)
		out.blocked = threadWorkspaceRefusal(worktree, daemonplacement.MachineName(ctx, a.repo, checkout.daemonID), resp.Detail)
		return out
	}
	if err == nil && resp.Status == toolexec.WorkspaceUnlinked && worktree != nil {
		logging.WarnContext(ctx, "[ExecuteTools] Batch's workspace lost its git repository; its machine calls are refused",
			"chatID", rtx.ChatID, "path", path, "mainCheckout", mainPath, "detail", resp.Detail)
		out.blocked = unlinkedWorkspaceRefusal(worktree, daemonplacement.MachineName(ctx, a.repo, checkout.daemonID), resp.Detail, !threadBound)
		return out
	}
	if err == nil && ranNowhere(resp, mainPath) {
		logging.WarnContext(ctx, "[ExecuteTools] Batch's folder and the project's main checkout are missing; its machine calls are refused",
			"chatID", rtx.ChatID, "path", path, "mainCheckout", mainPath, "answered", resp.Path, "detail", resp.Detail)
		missing := a.describeMissingFolder(ctx, project, checkout.daemonID, path, mainPath)
		if inBranch && samePath(path, worktree.Path) {
			missing.branch, missing.reason = worktree.Branch, resp.Detail
		}
		out.blocked = missingFolderRefusal(missing)
		return out
	}
	if out.blocked = retirementRefusal(path, retire, resp, err); out.blocked != "" {
		// Asked again with no audience: a notice the machine has for the
		// chat stays for the batch that runs the calls.
		again := req
		again.Audience = ""
		out.recheck = func(ctx context.Context) string {
			resp, err := ensureWorkspace(ctx, ensurer, project.UserID, selector, again)
			return retirementRefusal(path, retire, resp, err)
		}
		return out
	}
	if err != nil {
		if !unanswered {
			return out
		}
		// The calls start in the folder, and its link to this workspace is
		// ready only when the workspace is there: ask that instead.
		resp, revived = &toolexec.WorkspaceEnsureResponse{Status: toolexec.WorkspacePresent, Path: path}, false
	}
	if resp.Path != "" && !sameMachinePath(resp.Path, path) {
		out.path = resp.Path
	}
	out.note = workspaceNoticeText(resp.Notice)
	if isGroupChat(chat) && inBranch && !threadBound && resp.Status == toolexec.WorkspaceFallback {
		// A group chat's branch workspace of its primary that could not be
		// recreated: its edits are refused rather than made in the main
		// checkout the batch fell back to (chat_branch_repair.go).
		batchBranchRepairsFrom(ctx).settle(worktree.ID, "", strings.TrimSpace(resp.Detail))
	}
	if revived && (resp.Status == toolexec.WorkspacePresent || resp.Status == toolexec.WorkspaceRepaired) {
		out.note = revivedWorkspaceNote(worktree, resp.Status == toolexec.WorkspaceRepaired)
	}
	if resp.Status != toolexec.WorkspacePresent {
		logging.InfoContext(ctx, "[ExecuteTools] Batch working directory was missing",
			"chatID", rtx.ChatID, "status", resp.Status, "path", path, "runningIn", resp.Path, "detail", resp.Detail)
	}
	// A group chat whose calls run in its own workspace of its primary (its
	// main checkout, or its branch workspace when it works on branches)
	// starts them in its folder of every project's workspace, made (or put
	// back, after a restart or a re-clone) here, before they run. Anywhere
	// else — a thread's own workspace, a run path, a fallback — is the
	// primary's alone, as before.
	runningIn := path
	if resp.Path != "" {
		runningIn = resp.Path
	}
	chatRoot := mainPath
	if inBranch {
		chatRoot = worktree.Path
	}
	//
	// An incomplete workspace is there too (a nested checkout is missing),
	// and the turn's prompt stated the folder for it: without the folder
	// here, every call of every turn would be refused.
	inPlace := resp.Status == toolexec.WorkspacePresent || resp.Status == toolexec.WorkspaceRepaired || resp.Status == toolexec.WorkspaceIncomplete
	if !threadBound && !boundToMain && inPlace && samePath(runningIn, chatRoot) {
		// The folder links each attached project's branch workspace: put
		// back any that went missing first, so the links lead somewhere.
		// Not asked of a machine that just gave no answer: a call to such a
		// project checks its branch itself.
		if !unanswered {
			out.note += a.ensureAttachedBranches(ctx, chat, project, selector, checkout.daemonID, req.Audience)
		}
		ensure := a.ensureChatGroupFolder
		if advertised != "" {
			ensure = a.awaitAdvertisedFolder
		}
		folder, err := ensure(ctx, chat, project, selector, mainPath)
		if folder != nil {
			out.groupFolder = folder.path
		}
		if err != nil && advertised != "" {
			a.trackDaemonPending(ctx, rtx.ChatID, nil, err)
			out.blocked, out.folderBlocked = groupFolderPendingRefusal(err), true
			// Any answer ends the wait: the next turn states it.
			out.recheck = func(ctx context.Context) string {
				if _, err := a.ensureChatGroupFolder(ctx, chat, project, selector, mainPath); err != nil {
					return groupFolderPendingRefusal(err)
				}
				return ""
			}
		}
	}
	return out
}

// retirementRefusal is why the batch's machine calls may not run in path yet,
// given the machine's answer to its ensure (resp, err): the machine could not
// confirm that the clean-up fence of a revived workspace (retire) is retired,
// or its clean-up is still retiring. "" when they may run. Each says what is
// happening and that wait_for_machine waits it out: the old "could not be
// confirmed. Retry this operation shortly" named neither the workspace nor
// the cause, and agents retried into it for minutes (obs c282a641, d7206984).
func retirementRefusal(path, retire string, resp *toolexec.WorkspaceEnsureResponse, err error) string {
	const wait = " No machine tools ran. Call wait_for_machine, which waits until the workspace takes machine calls again. Retry once it returns."
	switch {
	case err != nil && retire == "":
		return ""
	case err != nil && toolexec.IsRecoveryFinalizing(err):
		return fmt.Sprintf("The machine is finishing a clean-up of this workspace (%s), or of a repository it is built from, and refuses new work there until that ends: usually seconds, longer while it removes a large checkout.", path) + wait
	case err != nil:
		return fmt.Sprintf("The machine could not confirm that the earlier clean-up of this workspace (%s) has stopped: %v.", path, err) + wait
	case resp == nil:
		return ""
	case resp.Status == toolexec.WorkspaceBlocked || (retire != "" && resp.Status != toolexec.WorkspacePresent && resp.Status != toolexec.WorkspaceRepaired):
		text := fmt.Sprintf("The machine is still retiring the earlier clean-up of this workspace (%s).", path)
		if detail := strings.TrimSpace(resp.Detail); detail != "" {
			text += " It says: " + detail + "."
		}
		return text + wait
	}
	return ""
}

// reviveWorktree makes the chat's archived worktree live again when the chat
// is about to work in it, and returns the archive fence the daemon must
// retire (see store.ReviveArchivedWorktree). It does so for a live chat's
// own worktree (or its thread's) that reliant made, that has a directory and
// branch on record and proven clean landed provenance, without saved work —
// and, for a sub-agent thread bound to it (threadBound), a worktree archived
// by hand whose directory was left in place (obs 0cea454a: a parent archived
// an idle sub-agent's worktree, resumed it, and every machine tool refused).
// The store rechecks eligibility under the row lock, including the canonical
// recovery catalog. Other archives require explicit recovery; machine calls
// are refused without ending the conversation. worktree is updated in place.
func (a *ExecuteToolsActivity) reviveWorktree(ctx context.Context, chat *db.Chat, project *db.Project, worktree *db.Worktree, threadBound bool) (string, bool) {
	if worktree == nil {
		return "", false
	}
	// Retirement is durable across batches, not just the batch that revived
	// the row. Only a positive daemon acknowledgement (the sweep) clears it.
	if worktree.DeletedAt == nil {
		if m := worktree.CleanupMetadata; m != nil {
			return m.RetireFence, false
		}
		return "", false
	}
	if a.reviver == nil || worktree.IsMain || worktree.Path == "" || worktree.Branch == "" || chat.State == db.ChatStateArchived {
		return "", false
	}
	m := worktree.CleanupMetadata
	automatic := m != nil && (m.ArchivedBecause == core.ArchivedBecauseLanded || m.ArchivedBecause == core.ArchivedBecauseRecoverableIdle)
	// A sub-agent resumed in a worktree archived by hand while it sat idle
	// (its parent's worktree delete, typically) gets it back too, while the
	// directory was left in place; the store decides under the row lock.
	bound, canBind := a.reviver.(boundThreadReviver)
	byHand := threadBound && canBind && (m == nil || (m.ArchivedBecause == "" && !m.DirectoryDeleted && !m.Forgotten))
	if (!automatic && !byHand) || (m != nil && len(m.SnapshotRefs) > 0) {
		return "", false
	}
	revive := a.reviver.ReviveArchivedWorktree
	if byHand {
		revive = bound.ReviveArchivedWorktreeForBoundThread
	}
	fence, err := revive(ctx, worktree.ID)
	if err != nil {
		logging.WarnContext(ctx, "[ExecuteTools] Could not bring back the chat's archived worktree", "chatID", chat.ID, "worktreeID", worktree.ID, "error", err)
		return "", false
	}
	worktree.DeletedAt = nil
	logging.InfoContext(ctx, "[ExecuteTools] Brought back the chat's archived worktree", "chatID", chat.ID, "worktreeID", worktree.ID, "path", worktree.Path)
	if a.updates != nil {
		if err := a.updates.EmitUserRefetch(ctx, project.UserID, db.RefetchWorktreeChanges, db.RefetchOpts{ProjectID: &project.ID, WorktreeID: &worktree.ID}); err != nil {
			logging.WarnContext(ctx, "[ExecuteTools] Could not announce the revived worktree", "worktreeID", worktree.ID, "error", err)
		}
	}
	return fence, true
}

// revivedWorkspaceNote tells the model its workspace was reclaimed while it
// sat idle and is back. recreated says the checkout had been removed and was
// rebuilt from the branch.
func revivedWorkspaceNote(worktree *db.Worktree, recreated bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[Workspace restored] This chat's workspace %s (branch `%s`) was archived while it sat idle", worktree.Path, worktree.Branch)
	switch m := worktree.CleanupMetadata; {
	case m != nil && m.ArchivedBecause == core.ArchivedBecauseLanded:
		b.WriteString(" after its work landed in its base branch")
	case m == nil || m.ArchivedBecause == "":
		b.WriteString(" (archived by hand, with the worktree tool's delete or from the Reliant UI)")
	}
	if recreated {
		fmt.Fprintf(&b, ", and its checkout was removed to free disk. It has been recreated from branch `%s`: committed work is intact.", worktree.Branch)
	} else {
		b.WriteString(". It is live again.")
	}
	b.WriteString(" Rebuildable files (node_modules, tool installs, build output, caches) may be gone: run the install or generate step before building." +
		" If the branch's work has merged, its base has moved on since: fetch it and start new work from it rather than from this branch.\n\n")
	return b.String()
}

// ensureWorkspace is one bounded ensure. The check is a pre-flight the batch
// can do without, so even a panic in the transport is turned into an error
// here rather than taking every call of the batch down with it.
func ensureWorkspace(ctx context.Context, ensurer workspaceEnsurer, userID string, selector *toolexec.DaemonSelector, req toolexec.WorkspaceEnsureRequest) (resp *toolexec.WorkspaceEnsureResponse, err error) {
	defer func() {
		if r := recover(); r != nil {
			logging.ErrorContext(ctx, "[ExecuteTools] Workspace check panicked", "path", req.Path, "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			resp, err = nil, fmt.Errorf("workspace check panicked: %v", r)
		}
	}()
	ensureCtx, cancel := context.WithTimeout(ctx, time.Duration(toolexec.WorkspaceEnsureTimeoutMs)*time.Millisecond)
	defer cancel()
	return ensurer.EnsureWorkspace(ensureCtx, userID, selector, req)
}

func samePath(a, b string) bool {
	return a != "" && b != "" && filepath.Clean(a) == filepath.Clean(b)
}

// foreignWorkspaceMachineRefusal is what every machine call of a batch
// answers when a configured selector routes a branch workspace's calls to a
// machine other than the workspace's owner.
func foreignWorkspaceMachineRefusal(worktree *db.Worktree, owner, selected string) string {
	return fmt.Sprintf("This chat's workspace %q (branch `%s`) lives on machine %s, but this workflow routes its tools to machine %s, which does not have it. "+
		"No machine tools ran, and the workspace was not recreated there. Retrying will not help: stop calling tools that need the machine, "+
		"tell the user exactly this, and ask them to run this chat on %s (or change the workflow's machine selector).",
		worktree.Name, worktree.Branch, owner, selected, owner)
}

// workspaceNoticeText words a workspace change for the model. It is what lets
// a conversation continue after its directory went away: the model learns
// where it is now, what was lost, and how the branch comes back — instead of
// a wall of identical errors it cannot act on.
func workspaceNoticeText(n *toolexec.WorkspaceNotice) string {
	if n == nil {
		return ""
	}
	subject := "This chat's working directory"
	branch := ""
	if n.Branch != "" {
		subject = "This chat's workspace"
		branch = fmt.Sprintf(" (branch `%s`)", n.Branch)
	}
	var b strings.Builder
	switch n.Kind {
	case toolexec.NoticeRepaired:
		if n.RestoredWork != "" {
			// The machine sweep reclaimed it while idle and kept a capture.
			fmt.Fprintf(&b, "[Workspace recreated] %s %s was reclaimed from disk while idle and has been recreated from branch `%s`%s; %s. "+
				"Build outputs and ignored files (node_modules, caches) are gone and must be rebuilt: check `git status` before relying on earlier results.",
				subject, n.WorkspacePath, n.Branch, checkoutList(n.Checkouts), strings.TrimSpace(n.RestoredWork))
			break
		}
		fmt.Fprintf(&b, "[Workspace recreated] %s %s had disappeared from disk, so it was recreated from branch `%s`%s. "+
			"Committed work on the branch is intact. Uncommitted changes, untracked files (.env and the like) and build outputs "+
			"that were in the old directory are gone: check `git status` and `git log` before relying on earlier results.",
			subject, n.WorkspacePath, n.Branch, checkoutList(n.Checkouts))
	case toolexec.NoticeFallback:
		fmt.Fprintf(&b, "[Workspace missing] %s %s%s no longer exists on this machine and could not be recreated", subject, n.WorkspacePath, branch)
		if n.Reason != "" {
			fmt.Fprintf(&b, ": %s", strings.TrimSpace(n.Reason))
		}
		fmt.Fprintf(&b, ". Instead, this call ran in %s.", describeFallback(n))
		b.WriteString(" Uncommitted work that was in the missing directory is lost unless it comes back.")
		if n.Branch != "" {
			fmt.Fprintf(&b, " To get the branch back: if `%s` was pushed, fetch it in the project's repositories; once it exists, "+
				"the user can choose \"Recreate workspace\" in the chat's menu to rebuild the workspace from it, "+
				"or \""+moveToMainMenuLabel+"\" to keep working where this call ran.", n.Branch)
		}
		fmt.Fprintf(&b, " Until then every call runs in %s.", n.RunningIn)
	case toolexec.NoticeIncomplete:
		fmt.Fprintf(&b, "[Workspace incomplete] %s %s%s ", subject, n.WorkspacePath, branch)
		gone := slices.DeleteFunc(slices.Clone(n.Checkouts), func(rel string) bool { return slices.Contains(n.Unlinked, rel) })
		if len(gone) > 0 {
			fmt.Fprintf(&b, "is missing %s, which could not be recreated", checkoutNames(gone))
		} else {
			b.WriteString("has checkouts that do not work")
		}
		if n.Reason != "" {
			fmt.Fprintf(&b, ": %s", strings.TrimSpace(n.Reason))
		}
		b.WriteString(". Calls still run in the workspace")
		if len(gone) > 0 {
			b.WriteString("; anything in the missing checkouts is unavailable")
		}
		b.WriteString("." + unlinkedCheckoutsText(n.Unlinked))
	case toolexec.NoticeRestored:
		fmt.Fprintf(&b, "[Workspace restored] %s %s is available again, and calls run there again.", subject, n.WorkspacePath)
		if n.PreviouslyRunningIn != "" && n.PreviouslyRunningIn != n.WorkspacePath { // the same: it was only incomplete
			fmt.Fprintf(&b, " Changes made while it was missing were made in %s and are not in this workspace.", n.PreviouslyRunningIn)
		}
	default:
		return ""
	}
	if n.Kind == toolexec.NoticeRepaired && len(n.Unlinked) > 0 {
		b.WriteString(unlinkedCheckoutsText(n.Unlinked))
		if reason := strings.TrimSpace(n.Reason); reason != "" {
			fmt.Fprintf(&b, " Reason: %s.", reason)
		}
	}
	b.WriteString("\n\n")
	return b.String()
}

// unlinkedCheckoutsText names the checkouts of a workspace that have lost
// their git repository while others work; "" for none.
func unlinkedCheckoutsText(rels []string) string {
	if len(rels) == 0 {
		return ""
	}
	return fmt.Sprintf(" These checkouts have lost their git repository: %s. Their files are there, but every git command in them fails. "+
		"Tell the user: if the project's folder was moved, they can choose the folder it is in now (Settings, Projects, \"%s\").", checkoutNames(rels), useFolderLabel)
}

// describeFallback says what the directory a call fell back to is: the
// project's main checkout, the only one a batch is moved to (ranNowhere).
func describeFallback(n *toolexec.WorkspaceNotice) string {
	s := fmt.Sprintf("the project's main checkout, %s, which other chats share", n.RunningIn)
	if n.Branch != "" {
		s += fmt.Sprintf(" and which is NOT on branch `%s` (check `git status` before changing anything there)", n.Branch)
	}
	return s
}

// branchPath is a branch worktree's directory, "" for none or the main one
// (whose row mirrors projects.path and is resolved per machine instead).
func branchPath(worktree *db.Worktree) string {
	if worktree == nil || worktree.IsMain {
		return ""
	}
	return worktree.Path
}

func checkoutList(rels []string) string {
	if len(rels) <= 1 && (len(rels) == 0 || rels[0] == "") {
		return ""
	}
	return " (" + checkoutNames(rels) + ")"
}

func checkoutNames(rels []string) string {
	names := make([]string, 0, len(rels))
	for _, r := range rels {
		if r == "" {
			r = "the root checkout"
		}
		names = append(names, r)
	}
	return strings.Join(names, ", ")
}
