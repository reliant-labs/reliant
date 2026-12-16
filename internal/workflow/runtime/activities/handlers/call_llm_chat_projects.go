// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// withChatProjectParam offers `project` on every tool of the turn that routes
// by project (tools.WithProjectParam), accepting the chat's projects. The
// capability set was recorded from the same array by name, which this does
// not change.
func withChatProjectParam(available []tools.Tool, projects []chatProject) []tools.Tool {
	values := projectValues(projects)
	out := make([]tools.Tool, len(available))
	for i, t := range available {
		out[i] = tools.WithProjectParam(t, values, values[0])
	}
	return out
}

// chatProjectsNote is the system prompt's account of a chat with several
// projects: the `project` value of each, which is the primary, and where each
// is checked out on the machine the turn's tools run on (checkouts, in the
// chat's order; chatProjectCheckouts) — or that it is not, so the model knows
// before it calls. Next to each, its nested repos, which `repo` names once the
// project is chosen. A group chat working from its folder (folder non-nil) is
// told that its working directory is that folder, and each project's entry
// in it beside its checkout.
func (a *CallLLMActivity) chatProjectsNote(ctx context.Context, projects []chatProject, checkouts []callCheckout, folder *groupFolder) string {
	var b strings.Builder
	if folder != nil {
		primary := folder.names[0]
		fmt.Fprintf(&b, "This chat works across several projects, and your working directory above is the chat's group folder: it holds a link to each project's checkout, named as listed below, so the projects sit side by side (%s/README.md is the primary's README). "+
			"File, search and shell calls that omit `%s` start in the folder, and their relative paths resolve against it; `repo` without `%s` names a repo of the primary. "+
			"The entries are links: run git inside a project's folder (`cd %s && git status`), and let searches follow the links (`rg -L`, `find -L`, or name the folder: `rg pattern %s/`). "+
			"code_context and prove_test without `%s` work in the primary. A call with `%s` runs in that project's checkout instead, and `repo` then names a repo inside that project. "+
			"The projects (by the `%s` value that names each), with their entry in the folder and their checkout:",
			primary, tools.ProjectParam, tools.ProjectParam, primary, primary, tools.ProjectParam, tools.ProjectParam, tools.ProjectParam)
	} else {
		fmt.Fprintf(&b, "This chat works across several projects. File, search and shell tools take a `%s` parameter that picks the project a call runs in; omit it for the primary project, which your working directory above belongs to. "+
			"A call to another project runs in that project's main checkout, and `repo` then names a repo inside that project. The projects (by the `%s` value that names each):",
			tools.ProjectParam, tools.ProjectParam)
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
