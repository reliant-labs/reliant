// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"runtime/debug"
	"time"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/groupworkspace"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/projectcheckout"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// A GROUP CHAT WORKS FROM ITS OWN FOLDER OF ITS PROJECTS.
//
// A chat started on a project group (chats.project_group_id) has a folder on
// its machine holding a link per project to that project's checkout there
// (internal/groupworkspace), so the projects sit side by side:
//
//	~/.reliant/group-workspaces/<chat-id>/{reliant,control-plane,landing}
//
// Its calls that would run in the primary's main checkout start there
// instead (toolexec.ToolRequest.GroupFolder; rctx.ToolContext.CallDir), and
// the prompt states the folder as the working directory. So do the calls of a
// chat that works on branches, in its primary's branch workspace: the folder
// then links each project's branch workspace in place of its main checkout
// (chat_project_branches.go). Everything else is as it was: a call with
// `project` runs in that project's workspace, `repo` names a repo of the
// project, and a thread's own workspace or a run's path is the primary's
// alone. A call that needs exactly one project — `repo`, code_context,
// prove_test, an edit in a chat that works on branches, any call in such a
// thread's or run's workspace — must name it (chat_project_routing.go,
// groupCallNeedsProject).
//
// Only the daemon can make the folder, and its path is the daemon's to say
// (its home), so each turn asks it (call_llm, for the prompt) and so does each
// batch before it runs (execute_tools, which also puts it back after a restart
// or a re-clone). Both send the same links and get the same path. Anything
// that fails — a daemon older than the command, one asleep, a file system
// without symlinks, a primary that cannot be linked — logs why and leaves the
// chat exactly as it was before the folder existed: in its primary's checkout.

// groupFolderTimeout bounds one ensure from a turn or a batch: the chat goes
// on without the folder rather than wait. A var so a test can shrink it.
var groupFolderTimeout = time.Duration(toolexec.GroupWorkspaceTimeoutMs) * time.Millisecond

// groupFolder is a group chat's folder on one machine, as its daemon made it.
type groupFolder struct {
	path string
	// names is each project's entry in the folder, in the chat's order (the
	// primary first); ready says which are there.
	names []string
	ready []bool
}

// isGroupChat reports whether chat was started on a project group, and so
// works from a group folder.
func isGroupChat(chat *db.Chat) bool {
	return chat != nil && !chat.NoMachine && chat.ProjectGroupID != nil && *chat.ProjectGroupID != ""
}

// chatProjectCheckouts is each of projects' main checkout on the machine
// selector reaches, in the chat's order; the home project's (homedAt: the
// primary, unless the turn's thread is at home in another) is primary,
// already resolved by the caller.
func chatProjectCheckouts(ctx context.Context, r projectcheckout.Reader, router toolexec.DaemonRouter, projects []chatProject, primary callCheckout, selector *toolexec.DaemonSelector) []callCheckout {
	out := make([]callCheckout, len(projects))
	for i, p := range projects {
		if p.home {
			out[i] = primary
			continue
		}
		out[i] = resolveCallCheckout(ctx, r, router, p.project, selector, true)
	}
	return out
}

// ensureGroupFolder asks the machine selector reaches to make chat's folder
// hold a link to each project's checkout, and returns it — or nil, logged,
// when the chat is not a group chat or the folder cannot be its working
// directory, which leaves the chat in its primary's checkout.
func ensureGroupFolder(ctx context.Context, router toolexec.DaemonRouter, chat *db.Chat, userID string, selector *toolexec.DaemonSelector, projects []chatProject, checkouts []callCheckout) *groupFolder {
	if !isGroupChat(chat) || router == nil || len(projects) < 2 || len(checkouts) != len(projects) {
		return nil
	}
	members := make([]groupworkspace.Member, len(projects))
	for i, p := range projects {
		members[i] = groupworkspace.Member{ProjectID: p.project.ID, Name: p.project.Name, Checkout: folderTarget(p, checkouts[i])}
	}
	names := groupworkspace.Names(members)
	req := groupworkspace.EnsureRequest{ChatID: chat.ID, Links: groupworkspace.Links(members)}

	resp, err := sendGroupFolderEnsure(ctx, router, userID, selector, req)
	switch {
	case err != nil:
		logging.InfoContext(ctx, "[GroupFolder] The machine did not set up the group chat's folder; the chat works in its primary's checkout",
			"chatID", chat.ID, "error", err)
		return nil
	case resp.Path == "" || !resp.Ready(names[0]):
		logging.WarnContext(ctx, "[GroupFolder] The group chat's folder has no link to its primary; the chat works in its primary's checkout",
			"chatID", chat.ID, "path", resp.Path, "links", resp.Links)
		return nil
	}
	folder := &groupFolder{path: resp.Path, names: names, ready: make([]bool, len(names))}
	for i, name := range names {
		folder.ready[i] = resp.Ready(name)
	}
	return folder
}

// sendGroupFolderEnsure is one bounded ensure. The folder is something the
// chat can do without, so even a panic in the transport is an error here.
func sendGroupFolderEnsure(ctx context.Context, router toolexec.DaemonRouter, userID string, selector *toolexec.DaemonSelector, req groupworkspace.EnsureRequest) (resp *groupworkspace.EnsureResponse, err error) {
	defer func() {
		if r := recover(); r != nil {
			logging.ErrorContext(ctx, "[GroupFolder] Group folder ensure panicked", "chatID", req.ChatID, "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			resp, err = nil, fmt.Errorf("group folder ensure panicked: %v", r)
		}
	}()
	ensureCtx, cancel := context.WithTimeout(ctx, groupFolderTimeout)
	defer cancel()
	return toolexec.EnsureGroupWorkspace(ensureCtx, router, userID, selector, req)
}

// ensureChatGroupFolder is ensureGroupFolder for a batch whose calls run in
// the chat's workspace of its primary (its branch workspace, or its main
// checkout, mainPath) on the machine selector names.
func (a *ExecuteToolsActivity) ensureChatGroupFolder(ctx context.Context, chat *db.Chat, project *db.Project, selector *toolexec.DaemonSelector, mainPath string) *groupFolder {
	if !isGroupChat(chat) || a.machines == nil {
		return nil
	}
	projects := chatProjects(ctx, a.chatProjects, a.rows, chat, project)
	if len(projects) < 2 {
		return nil
	}
	daemonID, err := toolexec.ResolveDaemonIDForSelector(ctx, a.machines, project.UserID, selector)
	if err != nil {
		return nil
	}
	primary := callCheckout{main: projectcheckout.Target{Path: mainPath}, daemonID: daemonID}
	checkouts := chatProjectCheckouts(ctx, a.repo, a.machines, projects, primary, selector)
	return ensureGroupFolder(ctx, a.machines, chat, project.UserID, selector, projects, checkouts)
}

// batchGroupFolderKey carries the batch's group folder (batchWorkspace's
// groupFolder) to each of its calls.
type batchGroupFolderKey struct{}

func withBatchGroupFolder(ctx context.Context, folder string) context.Context {
	if folder == "" {
		return ctx
	}
	return context.WithValue(ctx, batchGroupFolderKey{}, folder)
}

func batchGroupFolderFrom(ctx context.Context) string {
	folder, _ := ctx.Value(batchGroupFolderKey{}).(string)
	return folder
}

// callGroupFolder is where a routed call starts: the batch's group folder
// when the call runs in the chat's own workspace of its primary (its branch
// workspace, else its main checkout), "" anywhere else (a thread's own
// workspace, a run path, another project).
func callGroupFolder(ctx context.Context, tec *toolExecutionContext) string {
	folder := batchGroupFolderFrom(ctx)
	if folder == "" || tec.worktree == nil || !runsInChatWorkspace(tec) {
		return ""
	}
	return folder
}

// runsInChatWorkspace reports whether a call routed to the primary runs in
// the chat's own workspace of it — the chat's branch worktree, else the main
// checkout — rather than a thread's own workspace or a run path elsewhere.
func runsInChatWorkspace(tec *toolExecutionContext) bool {
	if tec.worktreeThreadBound {
		return false
	}
	root := tec.worktree.Path
	if root == "" {
		root = tec.checkout.main.Path
	}
	return root != "" && samePath(tec.checkout.path(tec.projectPathOverride, tec.worktree.Path), root)
}
