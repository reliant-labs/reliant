// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// A CHAT'S TOOLS CAN RUN IN ANY OF ITS PROJECTS.
//
// A chat has a primary project (chats.project_id) and may have others
// attached (chat_projects). When it has more than one, call_llm offers the
// file, search and shell tools a `project` argument (tools.WithProjectParam)
// and lists the projects in the system prompt, and execute_tools routes each
// call (routeCallProject):
//
//   - `project` omitted, or naming the primary: exactly what a single-project
//     chat does — the chat's (or thread's) worktree, the run's path, the
//     primary's repos;
//   - naming an attached project: that project's MAIN checkout on the machine
//     the call runs on — or, in a group chat, the chat's branch workspace of
//     it when it has one (chat_project_branches.go) — and its repos; a
//     machine without the checkout refuses the call with the reason, and the
//     conversation carries on;
//   - naming anything else: an error listing the values it accepts.
//
// A chat started on a project group differs in one way: an omitted
// `project` is the group folder (chat_group_folder.go), not a choice of the
// primary, so a call that needs exactly one project must name it
// (groupCallNeedsProject). A sub-agent of a group chat spawned into a
// worktree of an attached project is at home there (homedAt, threadHome):
// that project is where its calls run as the primary's do above, and the
// primary is reached like any attached project.
//
// `project` is taken out of the input before dispatch, so the daemon — of any
// version — receives an ordinary single-project request. The recorded call
// keeps it, so the UI can show which project a call ran in.

// A GROUP CHAT'S CALL NAMES ITS PROJECT WHERE IT NEEDS EXACTLY ONE.
//
// The primary of a group chat is whichever member the server picked when the
// chat started; the person chose the group. So in a group chat, a call that
// omits `project` and would resolve something to the primary alone is
// refused, with the projects to pick from and why, and the conversation
// carries on. That is a call to a tool offered `project` (a routed tool whose
// `repo` the turn did not bind) that:
//
//   - works in one project's tree (code_context, prove_test:
//     tools.WorksInOneProject), which is never the folder;
//   - passes `repo`, which names a repo inside one project ("root"
//     included: the primary's root);
//   - is an edit while the chat works on branches (chat_project_branches.go):
//     the project it names is the one whose branch it changes;
//   - would run anywhere the folder does not stand in for: the thread's own
//     workspace (a sub-agent's, bound to main included), a run path, or the
//     chat's own workspace on a machine that could not make the folder. Each
//     is the primary's alone, so every call there names its project.
//
// Every other call omitting `project` starts in the folder — or, on a
// machine that could not make it, in the primary's main checkout, as the
// prompt then says. A shell command is not read for what it does: git in the
// folder either names its project's entry (`cd api && git status`,
// `git -C api …`) or runs at the folder's root, which is no repository, so
// git itself refuses; nothing lands in the primary unasked. A chat whose
// projects are attachments, not a group, routes exactly as before.

// ChatProjectLister reads the projects attached to a chat beside its primary,
// oldest first. store.ChatProjectExtStore satisfies it.
type ChatProjectLister interface {
	ListChatProjectsForChat(ctx context.Context, chatID string) ([]*core.ChatProject, error)
}

// projectReader reads a project row, and a worktree row for the chat's branch
// workspace of it.
type projectReader interface {
	GetProject(ctx context.Context, id string) (*db.Project, error)
	GetWorktree(ctx context.Context, id string) (*db.Worktree, error)
}

// chatProject is one of the projects a chat's tools can run in.
type chatProject struct {
	project *db.Project
	primary bool
	// value is what `project` names it by: its name, or its id when it has
	// no name or another of the chat's projects has the same one.
	value string
	// branch is the chat's branch workspace of the project
	// (chat_project_branches.go): the chat's worktree for the primary, its
	// chat_projects binding for an attached project; nil for the main
	// checkout. An attached project's is live; the primary's may be archived,
	// as the batch's workspace check brings it back (reviveWorktree).
	branch *db.Worktree
	// branchBound retains branch-mode intent even when the binding is archived.
	branchBound bool
	// home marks the project a call is at home in (homedAt): the primary,
	// unless the call's thread works in a worktree of another of the chat's
	// projects.
	home bool
	// machineErr is why the chat may not use a machine for the project
	// (authz.ChatMayUseMachine): it has no checkout and no entry to link.
	machineErr error
}

// homedAt marks the project homeID as the calls' home: the one an omitted
// `project` means, whose workspace a call naming it keeps, and whose
// checkout the caller resolved already. That is the primary, except for a
// thread bound to a worktree of an attached project (a group chat's
// spawn(worktree: …), threadHome), which is at home in that project and
// reaches the primary like any other. An id that is none of the chat's
// projects leaves the primary home.
func homedAt(projects []chatProject, homeID string) []chatProject {
	found := false
	for _, p := range projects {
		found = found || p.project.ID == homeID
	}
	if !found {
		return projects
	}
	for i := range projects {
		projects[i].home = projects[i].project.ID == homeID
	}
	return projects
}

// homeValue is the `project` value of the calls' home.
func homeValue(projects []chatProject) string {
	for _, p := range projects {
		if p.home {
			return p.value
		}
	}
	if len(projects) > 0 {
		return projects[0].value
	}
	return ""
}

// threadHome is the project a thread is at home in when it is bound to
// worktreeID, a worktree of one of the chat's projects other than the primary
// (resolveThreadWorktree resolves spawn(worktree: …) across them, in a group
// chat and in a chat of attachments alike); nil when that is the primary. A
// call there works in that project, so the chat's owner must be one who may
// work in it (authz.WriteProjectDenial); otherwise the error says why, and
// the thread works nowhere else in its place. A worktree or project that is
// gone is no home; one that could not be read is errThreadHomeUnchecked.
func threadHome(ctx context.Context, rows projectReader, chat *db.Chat, primary *db.Project, worktreeID string) (*db.Project, error) {
	if rows == nil || primary == nil || worktreeID == "" || chat == nil || chat.NoMachine {
		return nil, nil
	}
	wt, err := rows.GetWorktree(ctx, worktreeID)
	if err != nil && !svcerr.IsNotFound(err) {
		return nil, uncheckedThreadHome(err)
	}
	if err != nil || wt == nil || wt.ProjectID == "" || wt.ProjectID == primary.ID {
		return nil, nil
	}
	home, err := rows.GetProject(ctx, wt.ProjectID)
	if err != nil && !svcerr.IsNotFound(err) {
		return nil, uncheckedThreadHome(err)
	}
	if err != nil || home == nil {
		logging.WarnContext(ctx, "[ChatProjects] The project of a thread's worktree is gone; the thread works as the primary's", "chatID", chat.ID, "worktreeID", worktreeID, "error", err)
		return nil, nil
	}
	if err := authz.WriteProjectDenial(ctx, chat.UserID, home); err != nil {
		if errors.Is(err, authz.ErrMembershipUnavailable) {
			return nil, uncheckedThreadHome(err)
		}
		return nil, fmt.Errorf("the chat's owner has no confirmed access to the project of this agent's workspace, so its tools cannot run there: %w", err)
	}
	return home, nil
}

// errThreadHomeUnchecked: whose project a thread's workspace is, or whether
// the chat's owner may work there, could not be read. Nothing is decided: a
// model turn retries, and machine tools are refused until it can be read.
var errThreadHomeUnchecked = errors.New("could not check the project of this agent's workspace")

func uncheckedThreadHome(cause error) error {
	return fmt.Errorf("%w, so its tools cannot run there for now; this is temporary, try again shortly: %w", errThreadHomeUnchecked, cause)
}

// callProjects is the chat's projects as tec's call sees them: its primary
// first, and tec's project home (a thread at home in an attached project
// has tec.project set to it, and tec.chatPrimary to the chat's primary).
func (a *ExecuteToolsActivity) callProjects(ctx context.Context, tec *toolExecutionContext) []chatProject {
	primary := tec.project
	if tec.chatPrimary != nil {
		primary = tec.chatPrimary
	}
	return homedAt(chatProjects(ctx, a.chatProjects, a.rows, tec.chat, primary), tec.project.ID)
}

// chatProjects is the chat's projects, its primary first and then its
// attachments oldest first. A chat whose attachments cannot be read is its
// primary alone, as every chat was before attachments; an attachment whose
// project cannot be read is left out, and so is one that was deleted, until it
// is restored: the chat no longer lists it either. A call naming it is
// answered with the projects that are left.
func chatProjects(ctx context.Context, lister ChatProjectLister, projects projectReader, chat *db.Chat, primary *db.Project) []chatProject {
	out := []chatProject{{project: primary, primary: true, home: true, branch: primaryBranch(ctx, projects, chat)}}
	if lister != nil && projects != nil && chat != nil && !chat.NoMachine {
		attached, err := lister.ListChatProjectsForChat(ctx, chat.ID)
		if err != nil {
			logging.WarnContext(ctx, "[ChatProjects] Attached projects could not be read; the chat's tools reach its primary only", "chatID", chat.ID, "error", err)
		}
		for _, cp := range attached {
			if cp == nil || cp.ProjectID == "" || cp.ProjectID == primary.ID {
				continue
			}
			p, err := projects.GetProject(ctx, cp.ProjectID)
			if err != nil || p == nil {
				logging.WarnContext(ctx, "[ChatProjects] An attached project could not be read; left out", "chatID", chat.ID, "projectID", cp.ProjectID, "error", err)
				continue
			}
			if p.DeleteAfter != nil {
				continue
			}
			out = append(out, chatProject{project: p, branch: attachedBranch(ctx, projects, chat, cp), branchBound: isGroupChat(chat) && ptrValue(cp.WorktreeID) != ""})
		}
	}
	names := make(map[string]int, len(out))
	for i := range out {
		if chat != nil {
			out[i].machineErr = authz.ChatMayUseMachine(ctx, chat, out[i].project)
		}
	}
	for _, p := range out {
		names[p.project.Name]++
	}
	for i := range out {
		if name := out[i].project.Name; name != "" && names[name] == 1 && name != out[i].project.ID {
			out[i].value = name
		} else {
			out[i].value = out[i].project.ID
		}
	}
	return out
}

// projectValues is every value `project` accepts, in the chat's order.
func projectValues(projects []chatProject) []string {
	values := make([]string, len(projects))
	for i, p := range projects {
		values[i] = p.value
	}
	return values
}

// findChatProject is the project a `project` value names: the value it is
// offered under, else its id, else its name when no other has it.
func findChatProject(projects []chatProject, value string) (chatProject, bool) {
	value = strings.TrimSpace(value)
	for _, p := range projects {
		if p.value == value || p.project.ID == value {
			return p, true
		}
	}
	var found []chatProject
	for _, p := range projects {
		if p.project.Name == value {
			found = append(found, p)
		}
	}
	if len(found) == 1 {
		return found[0], true
	}
	return chatProject{}, false
}

// unknownProjectRefusal answers a call whose `project` names none of the
// chat's projects.
func unknownProjectRefusal(value string, projects []chatProject) string {
	quoted := make([]string, len(projects))
	for i, p := range projects {
		quoted[i] = fmt.Sprintf("%q", p.value)
		if p.primary {
			quoted[i] += " (the primary)"
		}
	}
	return fmt.Sprintf("%q is not one of this chat's projects, so the call was not run. `%s` accepts %s; omit it to run in the primary project. "+
		"A chat reaches only its own projects: to work in another (a repository beside this project, say), ask the user to attach that project to this chat in the Reliant UI, or to start the chat on a project group that holds it.",
		value, tools.ProjectParam, strings.Join(quoted, ", "))
}

// groupCallNeedsProject is why a group chat's call that omits `project` must
// name one (the rule above), or "" when it may omit it. onBranches says the
// chat works on branches (worksOnBranches), inFolder that the call starts in
// the chat's group folder (callGroupFolder).
func groupCallNeedsProject(tec *toolExecutionContext, onBranches, inFolder bool) string {
	if !isGroupChat(tec.chat) || !tools.RoutesByProject(tec.toolName) || slices.Contains(tec.boundParams, "repo") {
		// Not a group chat, or a call the turn offered no `project`.
		return ""
	}
	switch {
	case tools.WorksInOneProject(tec.toolName):
		return tec.toolName + " works in one project's tree"
	case callRepoArg(tec.dispatchInput) != "":
		return "`repo` names a repo inside one project"
	case onBranches && tools.EditsFiles(tec.toolName):
		return "this chat works on branches, one per project, and an edit names the project whose branch it changes (the project's first edit makes that branch)"
	case !inFolder && tec.worktreeThreadBound && tec.worktree != nil && tec.worktree.Path != "":
		return "this agent works in a workspace of one project, and a call without it would run there"
	case !inFolder && runsInBranchWorkspace(tec):
		return "this chat works in a branch workspace of its primary project, and a call without it would run there"
	}
	return ""
}

// callRepoArg is the call's `repo`, "" when it has none or one that is not
// a string (the tool's own decoder reports that).
func callRepoArg(input string) string {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(input), &fields); err != nil {
		return ""
	}
	var repo string
	if err := json.Unmarshal(fields["repo"], &repo); err != nil {
		return ""
	}
	return strings.TrimSpace(repo)
}

// runsInBranchWorkspace reports whether a call routed to the primary runs
// anywhere but its main checkout: the chat's branch worktree, the thread's
// own workspace, or a run path elsewhere. A machine without the checkout is
// not one: that call is refused for the checkout (missingRefusal).
func runsInBranchWorkspace(tec *toolExecutionContext) bool {
	if tec.worktreeThreadBound || (tec.worktree != nil && tec.worktree.Path != "") {
		return true
	}
	main := tec.checkout.main.Path
	return main != "" && !samePath(tec.checkout.path(tec.projectPathOverride, ""), main)
}

// projectRequiredRefusal answers a group chat's call that omitted `project`
// where it needs one (groupCallNeedsProject): why, and the values to retry
// with. "" when it may omit it, or the chat has one project to offer, which
// it then was not offered `project` for.
func (a *ExecuteToolsActivity) projectRequiredRefusal(ctx context.Context, tec *toolExecutionContext) string {
	if !isGroupChat(tec.chat) || !tools.RoutesByProject(tec.toolName) {
		return ""
	}
	projects := a.callProjects(ctx, tec)
	if len(projects) < 2 {
		return ""
	}
	why := groupCallNeedsProject(tec, worksOnBranches(projects), callGroupFolder(ctx, tec) != "")
	if why == "" {
		return ""
	}
	quoted := make([]string, len(projects))
	for i, p := range projects {
		quoted[i] = fmt.Sprintf("%q", p.value)
		if p.primary {
			quoted[i] += " (the primary)"
		}
	}
	return fmt.Sprintf("This group chat's call must name its project with `%s`, because %s, so the call was not run. Call it again with `%s` set to one of %s.",
		tools.ProjectParam, why, tools.ProjectParam, strings.Join(quoted, ", "))
}

// attachedMissingRefusal is what a call to an attached project answers when
// the machine it runs on has no checkout of that project: the reason and the
// way out, as missingRefusal says it for the primary. Only this project's
// calls stop; the chat's others run.
func attachedMissingRefusal(err error) string {
	return svcerr.ToConnect(err).Message() + ". Nothing ran. Retrying will not help: stop calling tools with this `" + tools.ProjectParam + "`, " +
		"tell the user exactly this, and ask them to clone the project onto this chat's machine or detach it from the chat. Calls to the chat's other projects still run."
}

// namesProject reports whether a call picks its project itself: a routable
// tool whose input carries a non-empty `project`.
func namesProject(call message.ToolCall) bool {
	if !tools.RoutesByProject(call.Name) {
		return false
	}
	value, _, present, err := tools.TakeProjectArg(call.Input)
	return present && (err != nil || strings.TrimSpace(value) != "")
}

// batchBlockedKey carries the batch's workspace refusal (batchWorkspace's
// blocked) to a call that named its project, to apply once it is routed.
type batchBlockedKey struct{}

func withBatchBlocked(ctx context.Context, blocked string) context.Context {
	return context.WithValue(ctx, batchBlockedKey{}, blocked)
}

func batchBlockedFrom(ctx context.Context) string {
	blocked, _ := ctx.Value(batchBlockedKey{}).(string)
	return blocked
}

// WithChatProjects gives the activity the reader of the projects attached to
// a chat. Without it every chat is its primary project alone.
func (a *ExecuteToolsActivity) WithChatProjects(l ChatProjectLister) *ExecuteToolsActivity {
	a.chatProjects = l
	return a
}

// routeCallProject is the ONE place that decides which of the chat's projects
// a call runs in, and so which checkout, on which machine, with which
// worktree and repos. It runs after the call's machine is chosen
// (tec.daemonSelector) and sets tec.checkout; for an attached project it also
// replaces tec's project, repos and worktree, and takes `project` out of the
// dispatched input either way. It returns the refusal when the call may not
// run (an unknown project, a group chat's call that must name one, a machine
// tool in a project the chat may not use a machine for, an edit
// whose project's branch workspace could not be made); a machine without the
// checkout is tec.checkout's missing, as for the primary.
//
// Per-project machines would change only this function. A group chat's
// branch workspaces per project (chat_project_branches.go) are
// attachedWorkspace's and primaryWorkspace's.
func (a *ExecuteToolsActivity) routeCallProject(ctx context.Context, tec *toolExecutionContext) (attached bool, refusal string) {
	defer func() {
		if refusal != "" || tec.chat.NoMachine {
			return
		}
		if tec.machineRefused == "" || attached {
			tec.machineRefused = machineRefusal(ctx, tec.chat, tec.project)
		}
		if tools.NeedsMachine(tec.toolName) {
			refusal = tec.machineRefused
		}
	}()
	resolved := resolveCallCheckout(ctx, a.repo, a.machines, tec.actingUserID(), tec.project, tec.daemonSelector, tec.worktree.Path == "")
	if !tec.worktreeThreadBound {
		tec.projectPathOverride = groupRunPath(tec.chat, tec.projectPathOverride, resolved, tec.worktree.Path)
	}
	primaryCheckout := func() callCheckout { return resolved }
	// The worktree tool takes `project` in every chat with several projects.
	worktreeTool := tools.WorktreeTakesProject(tec.toolName)
	if !tools.RoutesByProject(tec.toolName) && !worktreeTool {
		tec.checkout = primaryCheckout()
		return false, ""
	}
	value, rest, present, err := tools.TakeProjectArg(tec.dispatchInput)
	if !present {
		// Byte for byte what a single-project chat dispatches.
		tec.checkout = primaryCheckout()
		return false, a.projectRequiredRefusal(ctx, tec)
	}
	if err != nil {
		return false, err.Error()
	}
	tec.dispatchInput = rest
	if strings.TrimSpace(value) == "" {
		tec.checkout = primaryCheckout()
		return false, a.projectRequiredRefusal(ctx, tec)
	}
	if value == tec.project.ID && !isGroupChat(tec.chat) {
		tec.checkout = primaryCheckout()
		return false, ""
	}
	projects := a.callProjects(ctx, tec)
	target, ok := findChatProject(projects, value)
	if !ok {
		return false, unknownProjectRefusal(value, projects)
	}
	// Before a branch workspace is made for it, whatever the tool.
	if refusal := machineRefusal(ctx, tec.chat, target.project); refusal != "" {
		return false, refusal
	}
	primary := primaryCheckout()
	if isGroupChat(tec.chat) && tec.relinkFolder == nil && batchGroupFolderFrom(ctx) != "" {
		chat, project, selector, mainPath := tec.chat, tec.project, primary.pin(tec.daemonSelector), primary.main.Path
		tec.relinkFolder = func(ctx context.Context) {
			// Best effort: the next turn asks again.
			_, _ = a.ensureChatGroupFolder(ctx, chat, project, selector, mainPath)
		}
	}
	if worktreeTool && isGroupChat(tec.chat) {
		// Its worktrees are target's; in a group chat it binds the one it
		// creates (bindCreatedWorktree), never makes one itself. In a chat
		// of attachments the worktree is the project's alone.
		tec.branchTarget = &target
	}
	if target.home {
		// The primary, or the project the call's thread is at home in:
		// where the call already runs.
		tec.checkout = primary
		if blocked := batchBlockedFrom(ctx); blocked != "" && tools.NeedsMachine(tec.toolName) {
			// Before a branch workspace is made for it from a checkout the
			// batch could not run in.
			return false, blocked
		}
		return false, a.primaryWorkspace(ctx, tec, target, projects)
	}

	var blocked string
	tec.checkout, tec.worktree, blocked = a.attachedWorkspace(ctx, tec, target, projects, primary)
	if tec.chatPrimary == nil {
		tec.chatPrimary = tec.project
	}
	tec.project = target.project
	tec.worktreeThreadBound = false
	tec.projectPathOverride = ""
	tec.repos = nil
	if repos, err := a.rows.ListReposByProject(ctx, target.project.ID); err == nil {
		tec.repos = repos
	}
	return true, blocked
}

// primaryWorkspace is where a group chat's edit that names its primary runs
// when the chat works on branches: the primary's branch workspace, made
// first when the chat has none (the chat came to work on branches through
// another project). Anything else runs where tec already says: the chat's
// worktree, a thread's own workspace, a run path.
func (a *ExecuteToolsActivity) primaryWorkspace(ctx context.Context, tec *toolExecutionContext, target chatProject, projects []chatProject) string {
	if lost := batchBranchRepairsFrom(ctx).lostReason(tec.worktree.ID); lost != "" && tools.EditsFiles(tec.toolName) && !tec.worktreeThreadBound && target.branch != nil {
		// The batch fell back from the primary's missing branch workspace
		// to its main checkout: an edit is not made there.
		return lostBranchRefusal(target, target.branch, lost)
	}
	if !needsChatBranch(tec, projects) || runsInBranchWorkspace(tec) || tec.checkout.missing != nil {
		return ""
	}
	wt, note, err := a.makeChatBranch(ctx, tec, target, projects, tec.checkout)
	if err != nil {
		return chatBranchRefusal(target, err)
	}
	tec.worktree = branchWorkspaceInfo(wt)
	id := wt.ID
	tec.chat.WorktreeID = &id
	tec.projectPathOverride = groupRunPath(tec.chat, tec.projectPathOverride, tec.checkout, wt.Path)
	tec.checkout = resolveCallCheckout(ctx, a.repo, a.machines, tec.actingUserID(), tec.project, tec.checkout.pin(tec.daemonSelector), false)
	tec.note = note
	if note != "" && tec.relinkFolder != nil {
		tec.relinkFolder(ctx)
	}
	return ""
}

// attachedWorkspace is where a call naming a project other than the primary
// runs: its checkout on the machine the call would run on in the primary (the
// selector the primary's checkout pinned; one machine per chat for now), and
// the worktree it runs in there — in a group chat, the chat's branch
// workspace of the project when it has one, made first for an edit while
// the chat works on branches; else the project's MAIN checkout. A thread's
// own workspace and the run's path are the primary's alone. The refusal is
// for an edit whose branch workspace could not be made, or lives on another
// machine.
func (a *ExecuteToolsActivity) attachedWorkspace(ctx context.Context, tec *toolExecutionContext, target chatProject, projects []chatProject, primary callCheckout) (callCheckout, *rctx.WorktreeInfo, string) {
	main := resolveCallCheckout(ctx, a.repo, a.machines, tec.actingUserID(), target.project, primary.pin(tec.daemonSelector), true)
	branch := target.branch
	if branch != nil && branch.DeletedAt != nil {
		// The primary's binding, archived, reached from a thread at home in
		// another project: no workspace, as an attached one would be.
		branch = nil
	}
	if branch == nil && main.missing == nil && tools.NeedsMachine(tec.toolName) {
		if refusal := a.attachedFolderMissing(ctx, tec.actingUserID(), target, main, primary.pin(tec.daemonSelector)); refusal != "" {
			return main, &rctx.WorktreeInfo{}, refusal
		}
	}
	made := false
	if branch == nil && needsChatBranch(tec, projects) && main.missing == nil {
		wt, note, err := a.makeChatBranch(ctx, tec, target, projects, main)
		if err != nil {
			return main, &rctx.WorktreeInfo{}, chatBranchRefusal(target, err)
		}
		branch, tec.note, made = wt, note, true
		if note != "" && tec.relinkFolder != nil {
			tec.relinkFolder(ctx)
		}
	}
	if branch == nil {
		return main, &rctx.WorktreeInfo{}, ""
	}
	if owner := ptrValue(branch.DaemonID); owner != "" && main.daemonID != "" && owner != main.daemonID {
		return main, &rctx.WorktreeInfo{}, foreignBranchRefusal(target, branch, owner, main.daemonID)
	}
	if !made {
		// A binding's directory can be gone from disk: put back where it
		// was, from its branch, or the call refused (chat_branch_repair.go).
		audience := tec.thread
		if audience == "" {
			audience = tec.chat.ID
		}
		check := a.ensureChatBranch(ctx, branchCheck{userID: tec.actingUserID(), selector: main.pin(primary.pin(tec.daemonSelector)), project: target.project, wt: branch, mainPath: main.main.Path, audience: audience})
		switch {
		case check.lost != "" && tools.WorktreeTakesProject(tec.toolName):
			// The worktree tool acts on the project's worktrees from its
			// main checkout; its create replaces the lost binding.
			return main, &rctx.WorktreeInfo{}, ""
		case check.lost != "":
			return main, &rctx.WorktreeInfo{}, lostBranchRefusal(target, branch, check.lost)
		case check.blocked != "":
			return main, &rctx.WorktreeInfo{}, check.blocked
		}
		tec.note = check.takeNote() + tec.note
	}
	// A branch workspace runs without the main checkout.
	inBranch := main
	inBranch.missing = nil
	return inBranch, branchWorkspaceInfo(branch), ""
}
