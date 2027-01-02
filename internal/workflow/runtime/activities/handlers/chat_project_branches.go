// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rctx"
	repopkg "github.com/reliant-labs/reliant/internal/repo"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workspacecreate"
)

// A GROUP CHAT WORKS ON A BRANCH PER PROJECT, MADE ON DEMAND.
//
// A chat started on a project group either works in its projects' main
// checkouts or WORKS ON BRANCHES: one of its projects has a branch workspace
// bound to the chat (worksOnBranches). Each binding is a worktree of that
// project: the primary's is chats.worktree_id, as for any chat; an attached
// project's is its chat_projects row's worktree_id
// (store.BindChatBranch). A chat comes to work on branches by starting in a
// branch workspace of its primary, or by the worktree tool's create with
// `project`, which binds the new worktree to the chat (bindCreatedWorktree).
//
// From then on the chat's edits (tools.EditsFiles) name their project, and the
// first edit in a project that has no branch workspace for the chat makes one
// (makeChatBranch) before the edit runs there: the same name and branch as the
// chat's other branch workspaces, from the project's default branch, on the
// machine the call runs on. So a pull request per repository covers only the
// repositories the chat changed, and each one's branch has the same name.
//
// The chat's group folder links each project's branch workspace in place of
// its main checkout (ensureGroupFolder sends the branch's path; the daemon's
// ensure repoints a link whose target changed, as it does for a project
// cloned elsewhere, so no daemon change is needed and every daemon that has
// the folder can do it). A project with no branch yet stays linked to its
// main checkout, which the prompt says. A machine that cannot make the folder
// leaves the chat as before the folder existed: every call names its
// project, and a call to a project runs in its branch workspace when it has
// one.
//
// A branch workspace whose directory went missing is recreated where it was,
// from its branch, before a call runs there; one that cannot be is reported,
// never replaced with a main checkout for an edit (chat_branch_repair.go).
//
// Only calls that name their project are routed by it, so a shell command
// cannot make a branch: one run in the folder runs wherever the folder's
// link for that project points, which is why the prompt tells the model to
// make a project's branch (an edit naming it, or the worktree tool) before
// running commands that change it.

// chatBranchCreateMax bounds making one branch workspace: a checkout per
// repository of the project, as the worktree tool allows.
const chatBranchCreateMax = 10 * time.Minute

// ChatBranchStore is what making and binding a chat's branch workspace of a
// project needs: the store a worktree is created through (the worktree
// tool's and create_worktree's) and the binding (store.BindChatBranch).
type ChatBranchStore interface {
	CreateWorktreeStore
	BindChatBranch(ctx context.Context, chatID, projectID, worktreeID, stale string) (string, error)
}

// ChatBranchBinder binds a chat's branch workspace of a project.
// store.ChatProjectExtStore satisfies it.
type ChatBranchBinder interface {
	BindChatBranch(ctx context.Context, chatID, projectID, worktreeID, stale string) (string, error)
}

// NewChatBranchStore is the ChatBranchStore over the store worktrees are
// created through and the binder.
func NewChatBranchStore(rows CreateWorktreeStore, binder ChatBranchBinder) ChatBranchStore {
	return chatBranchStore{CreateWorktreeStore: rows, binder: binder}
}

type chatBranchStore struct {
	CreateWorktreeStore
	binder ChatBranchBinder
}

func (s chatBranchStore) BindChatBranch(ctx context.Context, chatID, projectID, worktreeID, stale string) (string, error) {
	return s.binder.BindChatBranch(ctx, chatID, projectID, worktreeID, stale)
}

// WithChatBranches gives the activity what makes a group chat's branch
// workspaces on demand. Without it a group chat's edits run in the branch
// workspaces it has, and a project without one is refused an edit while the
// chat works on branches, with the reason.
func (a *ExecuteToolsActivity) WithChatBranches(s ChatBranchStore) *ExecuteToolsActivity {
	a.branches = s
	return a
}

// primaryBranch is a group chat's branch workspace of its primary: its
// worktree when that is a branch worktree, archived or not (the batch's
// workspace check brings an archived one back); nil for the main checkout,
// and for a chat that is not a group chat, whose worktree routes as it always
// did.
func primaryBranch(ctx context.Context, rows projectReader, chat *db.Chat) *db.Worktree {
	if rows == nil || !isGroupChat(chat) || chat.WorktreeID == nil || *chat.WorktreeID == "" {
		return nil
	}
	wt, err := rows.GetWorktree(ctx, *chat.WorktreeID)
	if err != nil || wt == nil || wt.IsMain || wt.Path == "" {
		return nil
	}
	return wt
}

// attachedBranch is chat's live branch workspace of the attached project cp;
// nil for its main checkout. An archived one (reclaimed while the chat sat
// idle) is no workspace: the chat's next edit there makes a new one.
func attachedBranch(ctx context.Context, rows projectReader, chat *db.Chat, cp *core.ChatProject) *db.Worktree {
	if !isGroupChat(chat) || cp.WorktreeID == nil || *cp.WorktreeID == "" {
		return nil
	}
	wt, err := rows.GetWorktree(ctx, *cp.WorktreeID)
	if err != nil || wt == nil || wt.IsMain || wt.Path == "" || wt.DeletedAt != nil || wt.ProjectID != cp.ProjectID {
		return nil
	}
	return wt
}

// worksOnBranches reports whether a group chat works on branches: one of its
// projects has a branch workspace for it.
func worksOnBranches(projects []chatProject) bool {
	for _, p := range projects {
		if p.branch != nil || p.branchBound {
			return true
		}
	}
	return false
}

// needsChatBranch reports whether the call is an edit in a group chat that
// works on branches, which runs in its project's branch workspace, made
// first when the project has none.
func needsChatBranch(tec *toolExecutionContext, projects []chatProject) bool {
	return isGroupChat(tec.chat) && tools.EditsFiles(tec.toolName) && worksOnBranches(projects)
}

// folderTarget is where p's entry in the group folder links: its branch
// workspace when the chat has one, else its main checkout on the machine
// (checkout). "" for a project the chat may not use a machine for.
func folderTarget(p chatProject, checkout callCheckout) string {
	if p.machineErr != nil {
		return ""
	}
	if p.branch != nil && p.branch.Path != "" {
		if owner := ptrValue(p.branch.DaemonID); owner != "" && owner != checkout.daemonID {
			return "" // Never expose a foreign branch or silently substitute main.
		}
		return p.branch.Path
	}
	return checkout.main.Path
}

// chatBranchLocks serializes making one chat's branch workspace of one
// project within this worker, so a batch's parallel edits make one. Across
// workers the binding decides (store.BindChatBranch): the loser archives its
// own and uses the winner's.
var chatBranchLocks sync.Map

func lockChatBranch(chatID, projectID string) func() {
	v, _ := chatBranchLocks.LoadOrStore(chatID+"\x00"+projectID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// chatBranchBinding is the chat's binding for target as it is in the
// database now: the live branch workspace (nil for none), and the id bound
// when that is not one (archived, or the main worktree), which a new binding
// replaces.
func (a *ExecuteToolsActivity) chatBranchBinding(ctx context.Context, chat *db.Chat, target chatProject) (*db.Worktree, string) {
	var id string
	if target.primary {
		current, err := chatviews.Of(a.repo).GetChat(ctx, chat.ID)
		if err == nil && current.WorktreeID != nil {
			id = *current.WorktreeID
		}
	} else if a.chatProjects != nil {
		attached, err := a.chatProjects.ListChatProjectsForChat(ctx, chat.ID)
		if err == nil {
			for _, cp := range attached {
				if cp != nil && cp.ProjectID == target.project.ID && cp.WorktreeID != nil {
					id = *cp.WorktreeID
				}
			}
		}
	}
	if id == "" {
		return nil, ""
	}
	wt, err := a.rows.GetWorktree(ctx, id)
	if err != nil || wt == nil || wt.IsMain || wt.Path == "" || wt.DeletedAt != nil {
		return nil, id
	}
	return wt, ""
}

// chatBranchName is the name and branch of the chat's new branch workspace of
// target: those of its other branch workspaces, the primary's first, so
// every repository the chat changes is on one branch name; else a name of
// the chat's own and a generated branch.
func chatBranchName(chat *db.Chat, projects []chatProject, target chatProject) (name, branch string) {
	for _, p := range projects {
		if p.branch != nil && p.project.ID != target.project.ID && p.branch.Name != "" {
			return p.branch.Name, p.branch.Branch
		}
	}
	return "chat-" + shortChatID(chat.ID), ""
}

func shortChatID(id string) string {
	id = strings.ReplaceAll(id, "-", "")
	if len(id) > 8 {
		id = id[:8]
	}
	return id
}

// makeChatBranch makes the chat's branch workspace of target on the machine
// checkout names, from target's checkout there, and binds it to the chat. It
// returns the workspace the call runs in (another call's, when that one bound
// first) and the note that tells the model, "" when it made none.
func (a *ExecuteToolsActivity) makeChatBranch(ctx context.Context, tec *toolExecutionContext, target chatProject, projects []chatProject, checkout callCheckout) (*db.Worktree, string, error) {
	if a.branches == nil || a.machines == nil {
		return nil, "", errors.New("branch workspaces cannot be made from here")
	}
	if checkout.main.Path == "" {
		if checkout.missing != nil {
			return nil, "", checkout.missing
		}
		return nil, "", errors.New("this chat's machine has no checkout of the project to branch from")
	}
	unlock := lockChatBranch(tec.chat.ID, target.project.ID)
	defer unlock()
	// Another call may have made it while this one waited.
	current, stale := a.chatBranchBinding(ctx, tec.chat, target)
	if current != nil {
		return current, "", nil
	}

	userID := tec.actingUserID()
	daemonID := checkout.daemonID
	if daemonID == "" {
		var err error
		if daemonID, err = toolexec.ResolveDaemonIDForSelector(ctx, a.machines, userID, tec.daemonSelector); err != nil {
			return nil, "", fmt.Errorf("resolve the chat's machine: %w", err)
		}
	}
	machine := daemonMachine{router: a.machines, userID: userID, daemonID: daemonID}
	repos, err := a.rows.ListReposByProject(ctx, target.project.ID)
	if err != nil {
		return nil, "", fmt.Errorf("list the project's repositories: %w", err)
	}
	if len(repos) == 0 {
		if repos, err = repopkg.AdoptFromDaemon(ctx, a.branches, repopkg.OnDaemon(a.machines, daemonID), userID, target.project, checkout.main.Path); err != nil {
			return nil, "", fmt.Errorf("could not check the project for git repositories: %w", err)
		}
	}
	if len(repos) == 0 {
		return nil, "", errors.New(repopkg.NoReposMessage(checkout.main.Path))
	}

	chatID := tec.chat.ID
	name, branch := chatBranchName(tec.chat, projects, target)
	req := workspacecreate.Request{
		Project:       target.project,
		Checkout:      checkout.main.Path,
		Repos:         repos,
		Name:          name,
		Branch:        branch,
		ChatID:        &chatID,
		OwnerDaemonID: daemonID,
	}
	wt, err := a.createChatBranch(ctx, machine, &req)
	if err != nil {
		return nil, "", err
	}

	bound, err := a.branches.BindChatBranch(ctx, chatID, target.project.ID, wt.ID, stale)
	if err != nil {
		a.discardChatBranch(ctx, userID, target.project, wt)
		return nil, "", fmt.Errorf("bind the branch workspace to the chat: %w", err)
	}
	if bound != wt.ID {
		// Another worker bound one first: that is the chat's.
		a.discardChatBranch(ctx, userID, target.project, wt)
		winner, err := a.rows.GetWorktree(ctx, bound)
		if err != nil {
			return nil, "", fmt.Errorf("read the chat's branch workspace: %w", err)
		}
		return winner, "", nil
	}
	logging.InfoContext(ctx, "[ChatBranches] Made the group chat's branch workspace of a project on its first edit",
		"chatID", chatID, "projectID", target.project.ID, "worktreeID", wt.ID, "branch", wt.Branch, "path", wt.Path)
	if target.primary {
		a.announceChatWorktree(ctx, tec.chat, wt)
	}
	return wt, chatBranchMadeNote(target, wt), nil
}

// chatUserUpdater writes a user update and, once it commits, sends it to the
// user's clients. rowreads.Repo has it (rowreads.Updates, chatupdates).
type chatUserUpdater interface {
	CreateUserUpdate(ctx context.Context, update *db.UserUpdate) error
}

// announceChatWorktree tells the chat owner's clients that the chat's
// worktree (chats.worktree_id) is now wt, bound mid-run: the
// CHAT_CONFIG_CHANGED with `worktree_id` that a chat's other moves send
// (MoveChatToProject), so an open chat's header and file tree follow it
// without a reload. Best effort, as every chat announcement is: the row is
// bound either way, and a reload reads it.
func (a *ExecuteToolsActivity) announceChatWorktree(ctx context.Context, chat *db.Chat, wt *db.Worktree) {
	updates, ok := a.repo.(chatUserUpdater)
	if !ok || chat == nil || wt == nil || chat.UserID == "" {
		return
	}
	data, err := json.Marshal(map[string]string{"chat_id": chat.ID, "worktree_id": wt.ID})
	if err != nil {
		return
	}
	projectID, worktreeID, chatID := chat.ProjectID, wt.ID, chat.ID
	if err := updates.CreateUserUpdate(ctx, &db.UserUpdate{
		UserID:     chat.UserID,
		ProjectID:  &projectID,
		WorktreeID: &worktreeID,
		ChatID:     &chatID,
		UpdateType: db.UserUpdateChatConfigChanged,
		EntityType: db.EntityTypeChat,
		EntityID:   chat.ID,
		Data:       data,
	}); err != nil {
		logging.WarnContext(ctx, "[ChatBranches] Could not announce the chat's new worktree", "chatID", chat.ID, "worktreeID", wt.ID, "error", err)
	}
}

// createChatBranch makes the workspace req describes, settled ACTIVE. A
// name a live worktree of the project already holds takes the chat's id as
// a suffix; a branch that cannot be had (held by another worktree, or a
// checkout of it refused) is replaced by a generated one.
func (a *ExecuteToolsActivity) createChatBranch(ctx context.Context, machine daemonMachine, req *workspacecreate.Request) (*db.Worktree, error) {
	wt, err := workspacecreate.Insert(ctx, a.branches, machine, *req)
	var held *workspacecreate.BranchHeldError
	if errors.Is(err, core.ErrWorktreeNameTaken) {
		req.Name = req.Name + "-" + shortChatID(ptrValue(req.ChatID))
		wt, err = workspacecreate.Insert(ctx, a.branches, machine, *req)
	}
	if errors.As(err, &held) && req.Branch != "" {
		req.Branch = ""
		wt, err = workspacecreate.Insert(ctx, a.branches, machine, *req)
	}
	if err != nil {
		return nil, fmt.Errorf("record the branch workspace: %w", err)
	}
	finishErr := a.finishChatBranch(ctx, machine, *req, wt)
	if finishErr != nil && req.Branch != "" {
		// The chat's branch name could not be checked out here (it exists
		// in the repository already, say): a generated branch can. The
		// failed attempt's row is replaced by the retry.
		logging.InfoContext(ctx, "[ChatBranches] The chat's branch could not be checked out in the project; retrying with a generated branch",
			"projectID", req.Project.ID, "branch", req.Branch, "error", finishErr)
		req.Branch = ""
		if wt, err = workspacecreate.Insert(ctx, a.branches, machine, *req); err != nil {
			return nil, fmt.Errorf("record the branch workspace: %w", err)
		}
		finishErr = a.finishChatBranch(ctx, machine, *req, wt)
	}
	if finishErr != nil {
		return nil, finishErr
	}
	return wt, nil
}

// finishChatBranch is workspacecreate.Finish on a context of its own: a
// half-made workspace must not be abandoned with the call's deadline.
func (a *ExecuteToolsActivity) finishChatBranch(ctx context.Context, machine daemonMachine, req workspacecreate.Request, wt *db.Worktree) error {
	createCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), chatBranchCreateMax)
	defer cancel()
	err := workspacecreate.Finish(createCtx, a.branches, machine, req, wt)
	a.announceWorktree(ctx, machine.userID, req.Project, wt.ID)
	return err
}

// discardChatBranch archives a workspace this call made and could not bind;
// the reclaim sweep removes its directory, which holds no work.
func (a *ExecuteToolsActivity) discardChatBranch(ctx context.Context, userID string, project *db.Project, wt *db.Worktree) {
	if err := a.branches.ArchiveWorktree(ctx, wt.ID); err != nil {
		logging.WarnContext(ctx, "[ChatBranches] Could not archive an unbound branch workspace", "worktreeID", wt.ID, "error", err)
		return
	}
	a.announceWorktree(ctx, userID, project, wt.ID)
}

// announceWorktree tells the owner's clients a worktree of project changed.
func (a *ExecuteToolsActivity) announceWorktree(ctx context.Context, userID string, project *db.Project, worktreeID string) {
	if a.updates == nil || project == nil {
		return
	}
	if err := a.updates.EmitUserRefetch(ctx, userID, db.RefetchWorktreeChanges, db.RefetchOpts{ProjectID: &project.ID, WorktreeID: &worktreeID}); err != nil {
		logging.WarnContext(ctx, "[ChatBranches] Could not announce the branch workspace", "worktreeID", worktreeID, "error", err)
	}
}

// chatBranchMadeNote tells the model an edit made its project's branch
// workspace, and where its edits go from now on.
func chatBranchMadeNote(target chatProject, wt *db.Worktree) string {
	return fmt.Sprintf("[Branch workspace made] This chat works on branches, one per project, so this first edit in %q made its branch workspace %q: branch `%s`, from the project's default branch, at %s. "+
		"This call ran there, and so do the project's calls from now on; the group folder links it in place of the project's main checkout, which is unchanged.\n\n",
		target.value, wt.Name, wt.Branch, wt.Path)
}

// chatBranchRefusal answers an edit whose project's branch workspace could
// not be made: nothing ran, and the project's main checkout was not touched.
func chatBranchRefusal(target chatProject, err error) string {
	return fmt.Sprintf("This chat works on branches, one per project, and this edit is the first in %q, so it needed that project's branch workspace, which could not be made: %v. "+
		"Nothing ran, and the project's main checkout was not changed. Retry once the cause is fixed, or make the branch workspace yourself with the worktree tool (action create, `%s` %q).",
		target.value, err, tools.ProjectParam, target.value)
}

// foreignBranchRefusal answers a call to a project whose branch workspace
// for the chat lives on another machine than the chat's.
func foreignBranchRefusal(target chatProject, wt *db.Worktree, owner, selected string) string {
	return fmt.Sprintf("This chat's branch workspace of %q, %q (branch `%s`), lives on machine %s, but this chat's tools run on machine %s, which does not have it. "+
		"Nothing ran. Retrying will not help: tell the user exactly this, and ask them to run this chat on %s.",
		target.value, wt.Name, wt.Branch, owner, selected, owner)
}

// groupRunPath is a run's path as a group chat's calls in its branch
// workspace of its primary read it. A run that began in the primary's main
// checkout keeps that path after an edit made the primary's branch workspace
// mid-run (primaryWorkspace); it now means the chat's workspace, which is the
// branch, so it is no path of its own. Any other run path is kept.
func groupRunPath(chat *db.Chat, runPath string, checkout callCheckout, branchPath string) string {
	// A run may still name the creation checkout or another machine's
	// checkout. Compare its resolved path, just as dispatch does.
	if isGroupChat(chat) && branchPath != "" && runPath != "" && samePath(checkout.path(runPath, branchPath), checkout.main.Path) {
		return ""
	}
	return runPath
}

// branchWorkspaceInfo is wt as the worktree a call runs in.
func branchWorkspaceInfo(wt *db.Worktree) *rctx.WorktreeInfo {
	return &rctx.WorktreeInfo{ID: wt.ID, Path: wt.Path, DaemonID: ptrValue(wt.DaemonID)}
}

// worktreeToolCreate is the name a worktree call creates, "" for any other
// action.
func worktreeToolCreate(input string) string {
	var in struct {
		Action string `json:"action"`
		Name   string `json:"name"`
	}
	if err := json.Unmarshal([]byte(input), &in); err != nil || in.Action != "create" {
		return ""
	}
	return in.Name
}

// bindCreatedWorktree makes the worktree a group chat's worktree call
// created with `project` (tec.branchTarget) the chat's branch workspace of
// that project, unless the chat has one there already, and says which in
// front of the result. The folder is relinked once it is bound.
func (a *ExecuteToolsActivity) bindCreatedWorktree(ctx context.Context, tec *toolExecutionContext, result message.ToolResult) message.ToolResult {
	target := tec.branchTarget
	name := worktreeToolCreate(tec.dispatchInput)
	if target == nil || result.IsError || name == "" || a.branches == nil {
		return result
	}
	wt, err := a.branches.GetLiveWorktreeByName(ctx, target.project.ID, name)
	if err != nil || wt == nil {
		logging.WarnContext(ctx, "[ChatBranches] Could not read the worktree the worktree tool created", "chatID", tec.chat.ID, "name", name, "error", err)
		return result
	}
	current, stale := a.chatBranchBinding(ctx, tec.chat, *target)
	if current != nil && batchBranchRepairsFrom(ctx).lostReason(current.ID) != "" {
		// Its directory is gone and could not be recreated this batch
		// (chat_branch_repair.go): the new worktree replaces it.
		stale = current.ID
	}
	bound, err := a.branches.BindChatBranch(ctx, tec.chat.ID, target.project.ID, wt.ID, stale)
	var note string
	switch {
	case err != nil:
		logging.WarnContext(ctx, "[ChatBranches] Could not bind the created worktree to the chat", "chatID", tec.chat.ID, "worktreeID", wt.ID, "error", err)
		note = fmt.Sprintf("[Not this chat's branch workspace] The worktree was created, but it could not be made this chat's branch workspace of %q (%v); the chat's calls to %q run where they did.\n\n", target.value, err, target.value)
	case bound == wt.ID:
		if target.primary {
			id := wt.ID
			tec.chat.WorktreeID = &id
			a.announceChatWorktree(ctx, tec.chat, wt)
		}
		note = fmt.Sprintf("[Branch workspace] %q is now this chat's branch workspace of %q (branch `%s`): the chat works on branches, one per project. "+
			"Its calls to %q run there, the group folder links it in place of the project's main checkout, and the first edit in each other project makes that project's branch workspace with the same branch name.\n\n",
			wt.Name, target.value, wt.Branch, target.value)
		if tec.relinkFolder != nil {
			tec.relinkFolder(ctx)
		}
	default:
		current := bound
		if row, err := a.rows.GetWorktree(ctx, bound); err == nil && row != nil {
			current = fmt.Sprintf("%q (branch `%s`)", row.Name, row.Branch)
		}
		note = fmt.Sprintf("[Not this chat's branch workspace] This chat's branch workspace of %q stays %s, so the chat's calls to %q keep running there; the new worktree is not the chat's.\n\n", target.value, current, target.value)
	}
	result.Content = note + result.Content
	return result
}
