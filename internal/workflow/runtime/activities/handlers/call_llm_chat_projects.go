// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"strings"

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
	// groupInBranch: a group chat in a branch workspace of its primary (the
	// chat's worktree, the thread's own, a run path): every call names its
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
	group := tools.GroupProjectParam{Accepted: values}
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
		if scope == notGroupChat {
			out[i] = tools.WithProjectParam(t, values, values[0])
		} else {
			out[i] = tools.WithGroupProjectParam(t, group)
		}
	}
	return out
}

// groupProjectRequired is the prompt's statement of where a group chat's call
// must name its project (groupCallNeedsProject), outside a branch workspace.
var groupProjectRequired = fmt.Sprintf("Name the project with `%s` only where a call needs exactly one: it is required with `repo` (a repo is inside one project) and on code_context and prove_test (they work in one project's tree), "+
	"and a call missing it there is refused with the projects to choose from.", tools.ProjectParam)

// chatProjectsNote is the system prompt's account of a chat with several
// projects: the `project` value of each, which is the primary, and where each
// is checked out on the machine the turn's tools run on (checkouts, in the
// chat's order; chatProjectCheckouts) — or that it is not, so the model knows
// before it calls. Next to each, its nested repos, which `repo` names once the
// project is chosen. A group chat working from its folder (folder non-nil) is
// told that its working directory is that folder, and each project's entry
// in it beside its checkout; every group chat is told where `project` is
// required (scope).
func (a *CallLLMActivity) chatProjectsNote(ctx context.Context, projects []chatProject, checkouts []callCheckout, folder *groupFolder, scope groupScope) string {
	var b strings.Builder
	switch {
	case folder != nil:
		primary := folder.names[0]
		fmt.Fprintf(&b, "This chat works across several projects, and your working directory above is the chat's group folder: it holds a link to each project's checkout, named as listed below, so the projects sit side by side (%s/README.md is the primary's README). "+
			"File, search and shell calls that omit `%s` start in the folder, and their relative paths resolve against it. "+
			"The entries are links: run git inside a project's folder (`cd %s && git status`), and let searches follow the links (`rg -L`, `find -L`, or name the folder: `rg pattern %s/`). "+
			"%s A call with `%s` runs in that project's checkout instead, and `repo` then names a repo inside that project. "+
			"The projects (by the `%s` value that names each), with their entry in the folder and their checkout:",
			primary, tools.ProjectParam, primary, primary, groupProjectRequired, tools.ProjectParam, tools.ProjectParam)
	case scope == groupInBranch:
		fmt.Fprintf(&b, "This chat works across several projects, and your working directory above is a branch workspace of the primary project alone. "+
			"So every file, search and shell call names the project it runs in with `%s`, and a call without it is refused with the projects to choose from: "+
			"the primary's calls run in this workspace, another project's in that project's main checkout, and `repo` then names a repo inside the project chosen. The projects (by the `%s` value that names each):",
			tools.ProjectParam, tools.ProjectParam)
	default:
		fmt.Fprintf(&b, "This chat works across several projects. File, search and shell tools take a `%s` parameter that picks the project a call runs in; omit it for the primary project, which your working directory above belongs to. "+
			"A call to another project runs in that project's main checkout, and `repo` then names a repo inside that project. ",
			tools.ProjectParam)
		if scope == groupInPrimary {
			b.WriteString(groupProjectRequired + " ")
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
		switch {
		case folder != nil && checkout.main.Path != "" && i < len(folder.ready) && folder.ready[i]:
			b.WriteString(": ./" + folder.names[i] + " -> " + checkout.main.Path)
		case folder != nil && checkout.main.Path != "":
			b.WriteString(": " + checkout.main.Path + " (not in the folder: reach it by this path or with `" + tools.ProjectParam + "`)")
		case p.primary:
			// The working directory above.
		case checkout.main.Path != "":
			b.WriteString(": " + checkout.main.Path)
		case checkout.missing != nil:
			b.WriteString(": not checked out on this chat's machine, so calls to it are refused until it is")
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
