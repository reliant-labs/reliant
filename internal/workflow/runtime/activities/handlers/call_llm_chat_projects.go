// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// groupScope is where a turn's call that omits `project` runs, which the
// schema and the prompt say and execute_tools enforces (groupCallNeedsProject).
type groupScope int

const (
	// notGroupChat: a chat whose other projects are attachments. An omitted
	// `project` is the primary, as it always was.
	notGroupChat groupScope = iota
	// groupInFolder: a group chat working from its folder, where an omitted
	// `project` starts.
	groupInFolder
	// groupInPrimary: a group chat in its primary's main checkout on a
	// machine that could not make the folder; an omitted `project` runs in
	// that checkout.
	groupInPrimary
	// groupInBranch: a group chat in a branch workspace of its primary
	// without its folder (the thread's own, a run path, or the chat's own
	// on a machine that could not make the folder): every call names its
	// project.
	groupInBranch
)

// chatGroupScope is the turn's groupScope: folder is the group folder the
// turn works from (nil for none), inPrimaryMain whether its calls run in the
// primary's main checkout.
func chatGroupScope(chat *db.Chat, folder *groupFolder, inPrimaryMain bool) groupScope {
	switch {
	case !isGroupChat(chat):
		return notGroupChat
	case folder != nil:
		return groupInFolder
	case inPrimaryMain:
		return groupInPrimary
	default:
		return groupInBranch
	}
}

// withChatProjectParam offers `project` on every tool of the turn that routes
// by project (tools.WithProjectParam, or tools.WithGroupProjectParam in a
// group chat), accepting the chat's projects. The capability set was
// recorded from the same array by name, which this does not change.
func withChatProjectParam(available []tools.Tool, projects []chatProject, scope groupScope) []tools.Tool {
	values := projectValues(projects)
	group := tools.GroupProjectParam{Accepted: values, Branches: scope != notGroupChat && worksOnBranches(projects), Home: homeValue(projects)}
	switch scope {
	case groupInFolder:
		group.Omitted = "the chat's group folder (your working directory), which links every project's checkout"
	case groupInPrimary:
		group.Omitted = fmt.Sprintf("the primary project, %s (your working directory)", values[0])
	case groupInBranch:
		group.EveryCall = true
	}
	out := make([]tools.Tool, len(available))
	for i, t := range available {
		// spawn's `worktree` may be any of the chat's projects'
		// (resolveChatProjectsThreadWorktree), and the worktree tool takes
		// `project` to make one there.
		if scope == notGroupChat {
			out[i] = tools.WithSpawnProjectParam(tools.WithProjectParam(t, values, homeValue(projects)), values, false)
		} else {
			out[i] = tools.WithSpawnProjectParam(tools.WithGroupProjectParam(t, group), values, true)
		}
	}
	return out
}

// groupProjectRequired is the prompt's statement of where a group chat's call
// must name its project (groupCallNeedsProject), outside a branch workspace.
var groupProjectRequired = fmt.Sprintf("Name the project with `%s` only where a call needs exactly one: it is required with `repo` (a repo is inside one project) and on code_context and prove_test (they work in one project's tree), "+
	"and a call missing it there is refused with the projects to choose from.", tools.ProjectParam)

// groupBranchesNote is the prompt's account of a group chat's branch
// workspaces (chat_project_branches.go): onBranches says the chat works on
// branches, canWorktree that the turn can call the worktree tool.
func groupBranchesNote(onBranches, canWorktree bool) string {
	switch {
	case onBranches:
		return fmt.Sprintf("This chat works on branches, one per project, made on demand: an edit (write, edit, find_replace, move_code, save_attachment) names its project with `%s`, and runs in that project's branch workspace; "+
			"the first edit in a project that has none makes it, with the same branch name as the others, and links it into the folder in place of the project's main checkout, so a pull request covers only the repositories you changed. "+
			"A project without a branch workspace is still its main checkout: make its branch (an edit naming it, or the worktree tool's create with `%s`) before running commands that change it. ",
			tools.ProjectParam, tools.ProjectParam)
	case canWorktree:
		return fmt.Sprintf("Calls run in the projects' main checkouts. To work on branches instead, create one project's branch workspace with the worktree tool (action create, with `%s`): "+
			"the chat then works on branches, and the first edit in each other project makes that project's own, with the same branch name. ", tools.ProjectParam)
	}
	return ""
}

// chatProjectsNote is the system prompt's account of a chat with several
// projects: the `project` value of each, which is the primary, and where each
// is checked out on the machine the turn's tools run on (checkouts, in the
// chat's order; chatProjectCheckouts) — or that it is not, so the model knows
// before it calls. Next to each, its nested repos, which `repo` names once the
// project is chosen. A group chat working from its folder (folder non-nil) is
// told that its working directory is that folder, and each project's entry
// in it beside its checkout; every group chat is told where `project` is
// required (scope).
func (a *CallLLMActivity) chatProjectsNote(ctx context.Context, projects []chatProject, checkouts []callCheckout, folder *groupFolder, scope groupScope, canWorktree bool) string {
	var b strings.Builder
	onBranches := scope != notGroupChat && worksOnBranches(projects)
	switch {
	case folder != nil:
		primary := folder.names[0]
		fmt.Fprintf(&b, "This chat works across several projects, and your working directory above is the chat's group folder: it holds a link to each project's workspace, named as listed below, so the projects sit side by side (%s/README.md is the primary's README). "+
			"File, search and shell calls that omit `%s` start in the folder, and their relative paths resolve against it. "+
			"The entries are links: run git inside a project's folder (`cd %s && git status`), and let searches follow the links (`rg -L`, `find -L`, or name the folder: `rg pattern %s/`). "+
			"%s A call with `%s` runs in that project's workspace instead, and `repo` then names a repo inside that project. %s"+
			"The projects (by the `%s` value that names each), with their entry in the folder and the workspace it links:",
			primary, tools.ProjectParam, primary, primary, groupProjectRequired, tools.ProjectParam, groupBranchesNote(onBranches, canWorktree), tools.ProjectParam)
	case scope == groupInBranch && !projects[0].home:
		// A thread at home in another of the chat's projects (homedAt).
		home := homeValue(projects)
		fmt.Fprintf(&b, "This chat works across several projects, and your working directory above is a workspace of the project %s alone, where you were sent to work. "+
			"So every file, search and shell call names the project it runs in with `%s`, and a call without it is refused with the projects to choose from: "+
			"%s's calls run in this workspace, another project's in this chat's branch workspace of it (else its main checkout), and `repo` then names a repo inside the project chosen. ",
			home, tools.ProjectParam, home)
		if onBranches {
			b.WriteString(groupBranchesNote(true, canWorktree))
		}
		fmt.Fprintf(&b, "The projects (by the `%s` value that names each):", tools.ProjectParam)
	case scope == groupInBranch:
		fmt.Fprintf(&b, "This chat works across several projects, and your working directory above is a branch workspace of the primary project alone. "+
			"So every file, search and shell call names the project it runs in with `%s`, and a call without it is refused with the projects to choose from: "+
			"the primary's calls run in this workspace, another project's in this chat's branch workspace of it (else its main checkout), and `repo` then names a repo inside the project chosen. ",
			tools.ProjectParam)
		if onBranches {
			b.WriteString(groupBranchesNote(true, canWorktree))
		}
		fmt.Fprintf(&b, "The projects (by the `%s` value that names each):", tools.ProjectParam)

	default:
		if home := homeValue(projects); scope == notGroupChat && !projects[0].home {
			// A thread spawned into a worktree of an attached project.
			fmt.Fprintf(&b, "This chat works across several projects, and your working directory above is a workspace of the project %s, where you were sent to work. "+
				"File, search and shell tools take a `%s` parameter that picks the project a call runs in; omit it for %s, whose calls run in this workspace. "+
				"A call to another project runs in that project's main checkout, and `repo` then names a repo inside that project. ",
				home, tools.ProjectParam, home)
		} else {
			fmt.Fprintf(&b, "This chat works across several projects. File, search and shell tools take a `%s` parameter that picks the project a call runs in; omit it for the primary project, which your working directory above belongs to. "+
				"A call to another project runs in that project's main checkout, and `repo` then names a repo inside that project. ",
				tools.ProjectParam)
		}
		if scope == notGroupChat && canWorktree {
			fmt.Fprintf(&b, "To work on a branch of another project, create a worktree of it with the worktree tool (action create, with `%s`) and spawn a sub-agent in it with spawn(worktree=<name>, %s=<project>). ",
				tools.ProjectParam, tools.ProjectParam)
		}
		if scope == groupInPrimary {
			b.WriteString(groupProjectRequired + " " + groupBranchesNote(onBranches, canWorktree))
		}
		fmt.Fprintf(&b, "The projects (by the `%s` value that names each):", tools.ProjectParam)
	}
	for i, p := range projects {
		b.WriteString("\n- ")
		b.WriteString(p.value)
		var about []string
		if p.value != p.project.Name && p.project.Name != "" {
			about = append(about, fmt.Sprintf("project %q", p.project.Name))
		}
		if p.primary {
			about = append(about, "the primary")
		}
		if len(about) > 0 {
			b.WriteString(" (" + strings.Join(about, ", ") + ")")
		}
		var checkout callCheckout
		if i < len(checkouts) {
			checkout = checkouts[i]
		}
		target := folderTarget(p, checkout)
		switch {
		case errors.Is(p.machineErr, authz.ErrChatNotProjectOwners):
			b.WriteString(": this chat can't use a machine for it, so calls to it are refused")
		case folder != nil && target != "" && i < len(folder.ready) && folder.ready[i]:
			b.WriteString(": ./" + folder.names[i] + " -> " + target)
		case folder != nil && target != "":
			b.WriteString(": " + target + " (not in the folder: reach it by this path or with `" + tools.ProjectParam + "`)")
		case p.home:
			// The working directory above.
		case target != "":
			b.WriteString(": " + target)
		case checkout.missing != nil:
			b.WriteString(": not checked out on this chat's machine, so calls to it are refused until it is")
		}
		switch {
		case scope == notGroupChat, p.machineErr != nil:
		case p.branch != nil:
			b.WriteString(" (this chat's branch workspace, branch `" + p.branch.Branch + "`)")
		case onBranches && folder != nil && target != "":
			b.WriteString(" (main checkout: no branch workspace yet)")
		}
		if repos, err := a.repo.ListReposByProject(ctx, p.project.ID); err == nil && len(repos) > 1 {
			names := []string{"root"}
			for _, r := range repos {
				if r != nil && r.Name != "" {
					names = append(names, r.Name)
				}
			}
			b.WriteString("; repos: " + strings.Join(names, ", "))
		}
	}
	return b.String()
}
