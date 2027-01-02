// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime/debug"
	"slices"
	"time"

	"go.temporal.io/sdk/activity"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/groupworkspace"
	"github.com/reliant-labs/reliant/internal/llm/tools"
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
// or a re-clone). Both send the same links and get the same path. An answer
// that there is no folder — a daemon older than the command, a file system
// without symlinks, a primary that cannot be linked — is logged and leaves the
// chat exactly as it was before the folder existed: in its primary's checkout.
// A machine that gives no answer for now changes nothing (turnGroupFolder).

// groupFolderTimeout bounds one ensure from a turn or a batch: the chat goes
// on without the folder rather than wait. A var so a test can shrink it.
var groupFolderTimeout = time.Duration(toolexec.GroupWorkspaceTimeoutMs) * time.Millisecond

const (
	// groupFolderRefusalWait is how long one ensure waits out a daemon that
	// refuses it while it finalizes a recovery. Short: every turn of a chat
	// on a daemon that refuses for minutes pays it.
	groupFolderRefusalWait = 3 * time.Second
	// groupFolderBatchWait is how long a batch made for the folder waits for
	// the machine to answer before its calls are refused, which costs a turn.
	// It outlasts most reconnects after a gateway rollout
	// (toolexec.DaemonReconnectGrace).
	groupFolderBatchWait  = time.Minute
	groupFolderRetryEvery = 500 * time.Millisecond
)

// folderClock is the time the folder's retries are made by. The zero value is
// the real clock; a test sets both to decide exactly when a wait ends.
type folderClock struct {
	now   func() time.Time
	sleep func(ctx context.Context, d time.Duration) error
}

// waitUntil returns wait, which pauses before another try and reports whether
// there is one: false once the pause would reach limit from now, or ctx ends.
func (c folderClock) waitUntil(limit time.Duration) (wait func(ctx context.Context) bool) {
	now, sleep := c.now, c.sleep
	if now == nil {
		now = time.Now
	}
	if sleep == nil {
		sleep = sleepCtx
	}
	giveUp := now().Add(limit)
	return func(ctx context.Context) bool {
		return now().Add(groupFolderRetryEvery).Before(giveUp) && sleep(ctx, groupFolderRetryEvery) == nil
	}
}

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
// already resolved by the caller. A project the chat may not use a machine for
// (authz.ChatMayUseMachine) has none.
func chatProjectCheckouts(ctx context.Context, r projectcheckout.Reader, router toolexec.DaemonRouter, chat *db.Chat, projects []chatProject, primary callCheckout, selector *toolexec.DaemonSelector) []callCheckout {
	out := make([]callCheckout, len(projects))
	for i, p := range projects {
		switch {
		case p.home:
			out[i] = primary
		case authz.ChatMayUseMachine(ctx, chat, p.project) == nil:
			out[i] = resolveCallCheckout(ctx, r, router, chat.UserID, p.project, selector, true)
		}
	}
	return out
}

// groupFolderAsk is the folder a turn or a batch needs: each project's entry
// name, in the chat's order (the primary first), and the links to ask for.
type groupFolderAsk struct {
	names []string
	req   groupworkspace.EnsureRequest
}

// groupFolderAskOf is chat's ask, nil when chat has no group folder.
func groupFolderAskOf(chat *db.Chat, projects []chatProject, checkouts []callCheckout) *groupFolderAsk {
	if !isGroupChat(chat) || len(projects) < 2 || len(checkouts) != len(projects) {
		return nil
	}
	members := make([]groupworkspace.Member, len(projects))
	for i, p := range projects {
		members[i] = groupworkspace.Member{ProjectID: p.project.ID, Name: p.project.Name, Checkout: folderTarget(p, checkouts[i])}
	}
	return &groupFolderAsk{
		names: groupworkspace.Names(members),
		req:   groupworkspace.EnsureRequest{ChatID: chat.ID, Links: groupworkspace.Links(members)},
	}
}

// ensureGroupFolder asks the machine selector reaches to make chat's folder
// hold a link to each project's checkout, and returns it — or nil, logged,
// when the chat is not a group chat or the machine answered that the folder
// cannot be its working directory, which leaves the chat in its primary's
// checkout. An error means the machine gave no answer for now
// (toolexec.GroupWorkspaceUnanswered): the folder is what it last was.
func ensureGroupFolder(ctx context.Context, clock folderClock, router toolexec.DaemonRouter, chat *db.Chat, userID string, selector *toolexec.DaemonSelector, projects []chatProject, checkouts []callCheckout) (*groupFolder, error) {
	ask := groupFolderAskOf(chat, projects, checkouts)
	if ask == nil || router == nil {
		return nil, nil
	}
	resp, err := sendGroupFolderEnsure(ctx, clock, router, userID, selector, ask.req)
	switch {
	case toolexec.GroupWorkspaceUnanswered(err):
		return nil, err
	case err != nil:
		logging.InfoContext(ctx, "[GroupFolder] The machine did not set up the group chat's folder; the chat works in its primary's checkout",
			"chatID", chat.ID, "error", err)
		return nil, nil
	case resp.Path == "" || !resp.Ready(ask.names[0]):
		logging.WarnContext(ctx, "[GroupFolder] The group chat's folder has no link to its primary; the chat works in its primary's checkout",
			"chatID", chat.ID, "path", resp.Path, "links", resp.Links)
		return nil, nil
	}
	folder := &groupFolder{path: resp.Path, names: ask.names, ready: make([]bool, len(ask.names))}
	for i, name := range ask.names {
		folder.ready[i] = resp.Ready(name)
	}
	return folder, nil
}

// sendGroupFolderEnsure is one bounded ensure, sent again for up to
// groupFolderRefusalWait while the daemon finalizes a recovery. The folder is
// something the chat can do without, so even a panic in the transport is an
// error here.
func sendGroupFolderEnsure(ctx context.Context, clock folderClock, router toolexec.DaemonRouter, userID string, selector *toolexec.DaemonSelector, req groupworkspace.EnsureRequest) (resp *groupworkspace.EnsureResponse, err error) {
	defer func() {
		if r := recover(); r != nil {
			logging.ErrorContext(ctx, "[GroupFolder] Group folder ensure panicked", "chatID", req.ChatID, "panic", fmt.Sprint(r), "stack", string(debug.Stack()))
			// An answer, not a silence: a panic that repeats must not hold
			// the chat up (toolexec.GroupWorkspaceUnanswered).
			resp, err = nil, toolexec.DaemonReportedFailure(groupworkspace.EnsureCommand, fmt.Sprintf("panicked: %v", r))
		}
	}()
	ensureCtx, cancel := context.WithTimeout(ctx, groupFolderTimeout)
	defer cancel()
	again := clock.waitUntil(groupFolderRefusalWait)
	for {
		resp, err = toolexec.EnsureGroupWorkspace(ensureCtx, router, userID, selector, req)
		if !toolexec.IsRecoveryFinalizing(err) || !again(ensureCtx) {
			return resp, err
		}
	}
}

// A TURN WHOSE MACHINE GIVES NO ANSWER STATES THE LAST ONE.
//
// The folder is in the working directory, the projects note and every tool's
// `project` text, all in front of the conversation: a turn that dropped it
// because the machine was busy for a moment rewrote the whole prompt cache,
// and the next turn rewrote it back. So each turn records the answer it
// stated in its output (CallLLMOutput.group_folder), which every worker can
// read back from step_executions, and a turn without an answer states the
// newest one for the same machine and links, whichever of the chat's threads
// it was given to: they share the folder. An answer that the folder cannot be
// made is recorded too, and stated the same way.
//
// Nothing runs on a remembered answer: the turn's calls carry the folder
// (ToolCallMsg.advertised_group_folder), and execute_tools runs them only once
// the machine confirms it (awaitAdvertisedFolder).

// turnGroupFolder is the folder this turn's prompt states, nil for the
// primary's checkout, and what to record about it (nil: nothing).
func (a *CallLLMActivity) turnGroupFolder(ctx context.Context, chat *db.Chat, userID string, selector *toolexec.DaemonSelector, daemonID string, projects []chatProject, checkouts []callCheckout) (*groupFolder, *reliantv1.GroupFolderStatement) {
	ask := groupFolderAskOf(chat, projects, checkouts)
	if ask == nil || a.machines == nil {
		return nil, nil
	}
	folder, err := ensureGroupFolder(ctx, a.folderClock, a.machines, chat, userID, selector, projects, checkouts)
	if err == nil {
		return folder, ask.statement(folder, daemonID)
	}
	last := a.lastGroupFolderStatement(ctx, chat.ID, recordedWorkflowID(ctx), daemonID, ask)
	logging.InfoContext(ctx, "[GroupFolder] The machine gave no answer about the group chat's folder; the turn states the last one",
		"chatID", chat.ID, "remembered", last != nil, "path", last.GetPath(), "error", err)
	return ask.folderOf(last), last
}

// statedGroupFolder is the folder an earlier turn's statement st gave, asking
// the machine nothing; nil when st is of other projects or links.
func statedGroupFolder(chat *db.Chat, projects []chatProject, checkouts []callCheckout, st *reliantv1.GroupFolderStatement) (*groupFolder, *reliantv1.GroupFolderStatement) {
	ask := groupFolderAskOf(chat, projects, checkouts)
	if ask == nil || st == nil || !ask.matches(st) {
		return nil, nil
	}
	return ask.folderOf(st), st
}

// groupFolderReadTimeout bounds one read of the recorded statements, which
// takes a fraction of a second on prod's largest chats with nothing cached.
const groupFolderReadTimeout = 2 * time.Second

// recordedWorkflowID is the workflow id this activity's step is recorded under
// (runtime's ActivityWrapper): its Temporal execution's. Not
// RuntimeContext.WorkflowID, which in a spawned sub-agent, running inside its
// chat's execution, names the sub-agent's own workflow, where no CallLLM step
// is ever recorded.
func recordedWorkflowID(ctx context.Context) string {
	if !activity.IsActivity(ctx) {
		return ""
	}
	return activity.GetInfo(ctx).WorkflowExecution.ID
}

// lastGroupFolderStatement is the newest recorded statement for ask on
// daemonID, nil when there is none.
//
// It is nil too when the read fails twice: the turn then goes ahead in its
// primary's checkout, as on a chat's first turn, rather than fail over a
// record that only saves money. Its calls carry no folder, so they run where
// its prompt says, and it records nothing, so the next turn without an answer
// still finds the statement this one could not read. The second read is there
// because what the first one had loaded stays cached.
func (a *CallLLMActivity) lastGroupFolderStatement(ctx context.Context, chatID, workflowID, daemonID string, ask *groupFolderAsk) *reliantv1.GroupFolderStatement {
	if a.groupFolders == nil || workflowID == "" || daemonID == "" {
		return nil
	}
	read := func() ([]string, error) {
		readCtx, cancel := context.WithTimeout(ctx, groupFolderReadTimeout)
		defer cancel()
		return a.groupFolders.RecentGroupFolderStatements(readCtx, workflowID)
	}
	recorded, err := read()
	if err != nil && ctx.Err() == nil {
		recorded, err = read()
	}
	if err != nil {
		logging.WarnContext(ctx, "[GroupFolder] Could not read what earlier turns stated; the turn works in its primary's checkout, which rewrites its prompt cache",
			"chatID", chatID, "error", err)
		return nil
	}
	for _, raw := range recorded {
		st := &reliantv1.GroupFolderStatement{}
		if json.Unmarshal([]byte(raw), st) == nil && st.GetDaemonId() == daemonID && ask.matches(st) {
			return st
		}
	}
	return nil
}

// statement records the machine's answer: folder, or nil for none. nil when
// the machine is not known, since no later turn could match it.
func (k *groupFolderAsk) statement(folder *groupFolder, daemonID string) *reliantv1.GroupFolderStatement {
	if daemonID == "" {
		return nil
	}
	st := &reliantv1.GroupFolderStatement{DaemonId: daemonID}
	ready := map[string]bool{}
	if folder != nil {
		st.Path = folder.path
		for i, name := range folder.names {
			ready[name] = folder.ready[i]
		}
	}
	for _, l := range k.req.Links {
		st.Links = append(st.Links, &reliantv1.GroupFolderLink{Name: l.Name, Target: l.Target, Ready: ready[l.Name]})
	}
	return st
}

// matches reports whether st answers the same links.
func (k *groupFolderAsk) matches(st *reliantv1.GroupFolderStatement) bool {
	return slices.EqualFunc(k.req.Links, st.GetLinks(), func(want groupworkspace.Link, got *reliantv1.GroupFolderLink) bool {
		return want.Name == got.GetName() && want.Target == got.GetTarget()
	})
}

// folderOf is the folder st states, nil for none.
func (k *groupFolderAsk) folderOf(st *reliantv1.GroupFolderStatement) *groupFolder {
	if st.GetPath() == "" {
		return nil
	}
	ready := make(map[string]bool, len(st.GetLinks()))
	for _, l := range st.GetLinks() {
		ready[l.GetName()] = l.GetReady()
	}
	folder := &groupFolder{path: st.GetPath(), names: k.names, ready: make([]bool, len(k.names))}
	for i, name := range k.names {
		folder.ready[i] = ready[name]
	}
	return folder
}

// ensureChatGroupFolder is ensureGroupFolder for a batch whose calls run in
// the chat's workspace of its primary (its branch workspace, or its main
// checkout, mainPath) on the machine selector names.
func (a *ExecuteToolsActivity) ensureChatGroupFolder(ctx context.Context, chat *db.Chat, project *db.Project, selector *toolexec.DaemonSelector, mainPath string) (*groupFolder, error) {
	if !isGroupChat(chat) || a.machines == nil || authz.ChatMayUseMachine(ctx, chat, project) != nil {
		return nil, nil
	}
	projects := chatProjects(ctx, a.chatProjects, a.rows, chat, project)
	if len(projects) < 2 {
		return nil, nil
	}
	daemonID, err := toolexec.ResolveDaemonIDForSelector(ctx, a.machines, chat.UserID, selector)
	if err != nil {
		if toolexec.GroupWorkspaceUnanswered(err) {
			return nil, err
		}
		return nil, nil
	}
	primary := callCheckout{main: projectcheckout.Target{Path: mainPath}, daemonID: daemonID}
	checkouts := chatProjectCheckouts(ctx, a.repo, a.machines, chat, projects, primary, selector)
	return ensureGroupFolder(ctx, a.folderClock, a.machines, chat, chat.UserID, selector, projects, checkouts)
}

// awaitAdvertisedFolder is ensureChatGroupFolder for a batch whose calls were
// made for the folder: they run nowhere else, so while the machine gives no
// answer it is asked again, for up to groupFolderBatchWait. A machine that is
// asleep or still starting is not waited for here: the refusal names its state,
// which the run's own wait for a machine acts on.
func (a *ExecuteToolsActivity) awaitAdvertisedFolder(ctx context.Context, chat *db.Chat, project *db.Project, selector *toolexec.DaemonSelector, mainPath string) (*groupFolder, error) {
	again := a.folderClock.waitUntil(groupFolderBatchWait)
	for {
		folder, err := a.ensureChatGroupFolder(ctx, chat, project, selector, mainPath)
		if err == nil || toolexec.IsDaemonPending(err) || !again(ctx) {
			return folder, err
		}
	}
}

// groupFolderGoneRefusal refuses a batch made for a folder the machine says it
// does not have (any more). Never replayed in the primary's checkout: the
// calls' relative paths were written for the folder.
const groupFolderGoneRefusal = "The group folder advertised for this turn is unavailable, so calls that start in it did not run. " +
	"Calls that name their `" + tools.ProjectParam + "` run in that project's workspace and are not affected: name it, or obtain a fresh turn with the current working directory before trying again. " +
	"Do not replay these relative-path calls against the primary checkout."

// groupFolderPendingRefusal refuses a batch made for the folder while the
// machine gives no answer about it. It carries the machine's state as err
// words it, which is how a run whose machine went away is paused
// (daemonoffline).
func groupFolderPendingRefusal(err error) string {
	return fmt.Sprintf("The machine could not confirm this chat's group folder, your working directory, so no machine tools ran in it: %v. "+
		"The folder has not moved. Call wait_for_machine, then retry these calls once it returns.", err)
}

// advertisedFolder is the group folder the batch's calls were made for, ""
// when they were made for none.
func advertisedFolder(calls []*reliantv1.ToolCallMsg) string {
	for _, call := range calls {
		if folder := call.GetAdvertisedGroupFolder(); folder != "" {
			return folder
		}
	}
	return ""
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
