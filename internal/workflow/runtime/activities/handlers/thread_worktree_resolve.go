// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/reliant-labs/reliant/internal/chatviews"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// resolveThreadWorktree turns the `worktree` a spawn asked for into the id of a
// workspace the new thread may work in. A refusal is the reason it may not,
// worded for the agent, with the usable names listed so it can correct itself.
//
// The row must exist, belong to the chat's project, be unarchived, and be
// ACTIVE: CREATING has no checkout yet and FAILED never will.
//
// A thread that already exists (spawn's agent_id resumption) is not rebound: a
// conversation that has been working in one workspace keeps it, so naming a
// different one is refused rather than silently moving the conversation.
func (a *CreateWorkflowWithThreadActivity) resolveThreadWorktree(ctx context.Context, input CreateWorkflowWithThreadInput) (id, refusal string, err error) {
	chat, err := chatviews.Of(a.repo).GetChat(ctx, input.ChatID)
	if err != nil {
		return "", "", fmt.Errorf("load chat %s: %w", input.ChatID, err)
	}

	row, refusal, handled, err := a.resolveChatProjectsThreadWorktree(ctx, chat, input)
	if !handled && err == nil {
		var active []*core.Worktree
		if active, err = a.activeWorktrees(ctx, chat.ProjectID); err == nil {
			row, refusal, err = a.lookupWorktree(ctx, chat.ProjectID, input.Worktree, active)
		}
	}
	if err != nil || refusal != "" {
		return "", refusal, err
	}

	if input.ThreadID != "" {
		existing, err := a.repo.GetThread(ctx, input.ThreadID)
		switch {
		case err == nil && existing != nil:
			bound := ""
			if existing.WorktreeID != nil {
				bound = *existing.WorktreeID
			}
			if bound == "" && chat.WorktreeID != nil {
				bound = *chat.WorktreeID
			}
			if bound != row.ID {
				return "", fmt.Sprintf("Cannot resume agent %s in worktree %q: that conversation is already bound to %s and is not moved between workspaces. "+
					"Resume it without the worktree parameter, or spawn a new agent for the other workspace.",
					input.ThreadID, row.Name, describeBinding(ctx, a.repo, bound)), nil
			}
		case err != nil && !svcerr.IsNotFound(err):
			return "", "", fmt.Errorf("load thread %s: %w", input.ThreadID, err)
		}
	}
	return row.ID, "", nil
}

// A SUB-AGENT CAN WORK IN ANY OF ITS CHAT'S PROJECTS' WORKTREES.
//
// A chat with several projects (started on a project group, or with projects
// attached) reaches each of them, so spawn(worktree: …) looks the name up in
// every one of its projects, the primary first, not the primary's alone. A
// name that more than one project has (a group chat's branch workspaces share
// theirs) is refused with each as `project/name`, and either form of
// qualifier picks one: spawn's `project`, or the worktree as `project/name`.
// In a chat of attachments an unqualified name the primary has is the
// primary's, as it was before spawn could reach an attached project. The
// thread is then at home in that project (threadHome): its working directory
// is that worktree, and its calls run in that project. A chat with one
// project looks in it alone.
//
// Only the chat's projects: a worktree of a project the chat does not have
// is refused, never adopted, and attaching the project is the user's call.

// resolveChatProjectsThreadWorktree is resolveThreadWorktree's lookup for a
// chat with several projects: the worktree, or the refusal, when handled;
// not handled for a chat with one project (or whose projects cannot be
// read), or a chat of attachments whose primary has the worktree, which look
// in the primary alone.
func (a *CreateWorkflowWithThreadActivity) resolveChatProjectsThreadWorktree(ctx context.Context, chat *db.Chat, input CreateWorkflowWithThreadInput) (*core.Worktree, string, bool, error) {
	if a.chatProjects == nil || a.projects == nil || chat == nil || chat.NoMachine {
		return nil, "", false, nil
	}
	primary, err := a.projects.GetProject(ctx, chat.ProjectID)
	if err != nil || primary == nil {
		return nil, "", false, nil
	}
	projects := chatProjects(ctx, a.chatProjects, projectRows{a.projects, a.repo}, chat, primary)
	if len(projects) < 2 {
		return nil, "", false, nil
	}
	ref := input.Worktree
	if qualifier := strings.TrimSpace(input.WorktreeProject); qualifier != "" {
		target, ok := findChatProject(projects, qualifier)
		if !ok {
			return nil, fmt.Sprintf("Cannot spawn in worktree %q: %q is not one of this chat's projects (%s). "+
				"To work in another project, ask the user to attach it to this chat in the Reliant UI.", ref, qualifier, strings.Join(quotedValues(projects), ", ")), true, nil
		}
		row, refusal, err := a.lookupInProject(ctx, target, ref)
		return row, refusal, true, err
	}
	if !isGroupChat(chat) {
		// A chat of attachments: the primary's own worktree of that name
		// or id wins, as before attachments were looked in.
		active, err := a.activeWorktrees(ctx, projects[0].project.ID)
		if err != nil {
			return nil, "", true, err
		}
		for _, w := range active {
			if w.ID == ref || w.Name == ref {
				return nil, "", false, nil
			}
		}
	}

	type hit struct {
		project chatProject
		index   int
		row     *core.Worktree
	}
	var hits []hit
	actives := make([][]*core.Worktree, len(projects))
	for i, p := range projects {
		active, err := a.activeWorktrees(ctx, p.project.ID)
		if err != nil {
			return nil, "", true, err
		}
		actives[i] = active
		for _, w := range active {
			if w.ID == ref {
				return w, "", true, nil
			}
			if w.Name == ref {
				hits = append(hits, hit{project: p, index: i, row: w})
			}
		}
	}
	switch {
	case len(hits) == 1:
		return hits[0].row, "", true, nil
	case len(hits) > 1:
		seen := map[string]bool{}
		choices := make([]string, 0, len(hits))
		for _, h := range hits {
			if !seen[h.project.project.ID] {
				seen[h.project.project.ID] = true
				choices = append(choices, fmt.Sprintf("%q", h.project.value+"/"+h.row.Name))
			}
		}
		if len(seen) == 1 {
			// Several of one project's: its own refusal names their ids.
			row, refusal, err := a.lookupWorktree(ctx, hits[0].project.project.ID, ref, actives[hits[0].index])
			return row, refusal, true, err
		}
		return nil, fmt.Sprintf("Cannot spawn in worktree %q: more than one of this chat's projects has an active worktree of that name: %s. "+
			"Name the one you mean: pass `%s` with the project, or the worktree as `project/name` (one of those listed).",
			ref, strings.Join(choices, ", "), tools.ProjectParam), true, nil
	}
	// `project/name`: the project's value (or id), a slash, its worktree.
	for _, p := range projects {
		for _, prefix := range []string{p.value, p.project.ID} {
			if name, ok := strings.CutPrefix(ref, prefix+"/"); ok && name != "" {
				row, refusal, err := a.lookupInProject(ctx, p, name)
				return row, refusal, true, err
			}
		}
	}
	var names []string
	for i, p := range projects {
		for _, w := range actives[i] {
			names = append(names, fmt.Sprintf("%q", p.value+"/"+w.Name))
		}
	}
	list := "none"
	if len(names) > 0 {
		list = strings.Join(names, ", ")
	}
	return nil, fmt.Sprintf("Cannot spawn in worktree %q: none of this chat's projects has an active worktree of that name or id. Active worktrees, as `project/name`: %s. "+
		"Create one with the worktree tool first (with `%s` for another project than the primary), or omit the worktree parameter.", ref, list, tools.ProjectParam), true, nil
}

// lookupInProject is lookupWorktree in one of a group chat's projects.
func (a *CreateWorkflowWithThreadActivity) lookupInProject(ctx context.Context, p chatProject, ref string) (*core.Worktree, string, error) {
	active, err := a.activeWorktrees(ctx, p.project.ID)
	if err != nil {
		return nil, "", err
	}
	return a.lookupWorktree(ctx, p.project.ID, ref, active)
}

func quotedValues(projects []chatProject) []string {
	out := make([]string, len(projects))
	for i, p := range projects {
		out[i] = fmt.Sprintf("%q", p.value)
	}
	return out
}

// projectRows is a projectReader over a project getter and a worktree reader.
type projectRows struct {
	projects ProjectGetter
	rows     interface {
		GetWorktree(ctx context.Context, id string) (*db.Worktree, error)
	}
}

func (r projectRows) GetProject(ctx context.Context, id string) (*db.Project, error) {
	return r.projects.GetProject(ctx, id)
}

func (r projectRows) GetWorktree(ctx context.Context, id string) (*db.Worktree, error) {
	return r.rows.GetWorktree(ctx, id)
}

func (a *CreateWorkflowWithThreadActivity) activeWorktrees(ctx context.Context, projectID string) ([]*core.Worktree, error) {
	status := int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE)
	rows, err := a.repo.ListWorktrees(ctx, core.WorktreeFilters{ProjectID: &projectID, Status: &status, Limit: 500})
	if err != nil {
		return nil, fmt.Errorf("list worktrees: %w", err)
	}
	return rows, nil
}

func (a *CreateWorkflowWithThreadActivity) lookupWorktree(ctx context.Context, projectID, ref string, active []*core.Worktree) (*core.Worktree, string, error) {
	var byName []*core.Worktree
	for _, w := range active {
		if w.ID == ref {
			return w, "", nil
		}
		if w.Name == ref {
			byName = append(byName, w)
		}
	}
	if len(byName) == 1 {
		return byName[0], "", nil
	}
	if len(byName) > 1 {
		ids := make([]string, len(byName))
		for i, w := range byName {
			ids[i] = w.ID
		}
		sort.Strings(ids)
		return nil, fmt.Sprintf("Several active worktrees are named %q (ids: %s). Pass the id of the one you mean as the worktree parameter.", ref, strings.Join(ids, ", ")), nil
	}

	// Not an active worktree of this project. Say why when it exists at all,
	// whether the agent named it by id or by name.
	all, err := a.repo.ListWorktrees(ctx, core.WorktreeFilters{ProjectID: &projectID, IncludeArchived: true, Limit: 500})
	if err != nil {
		return nil, "", fmt.Errorf("list worktrees: %w", err)
	}
	// Archived rows no longer hold their name, so several can share one with
	// a live row. Explain the live row if there is one, else the most recently
	// created archived one.
	sort.SliceStable(all, func(i, j int) bool {
		if li, lj := all[i].DeletedAt == nil, all[j].DeletedAt == nil; li != lj {
			return li
		}
		return all[i].CreatedAt.After(all[j].CreatedAt)
	})
	for _, w := range all {
		if w.ID != ref && w.Name != ref {
			continue
		}
		if w.DeletedAt != nil {
			return nil, notUsable(ref, "is archived", active), nil
		}
		return nil, notUsable(ref, worktreeStatusReason(w.Status), active), nil
	}
	// An id from another project is worth naming as such.
	if w, err := a.repo.GetWorktree(ctx, ref); err == nil && w != nil && w.ProjectID != projectID {
		return nil, notUsable(ref, "belongs to a different project", active), nil
	} else if err != nil && !errors.Is(err, core.ErrWorktreeNotFound) {
		return nil, "", fmt.Errorf("load worktree %s: %w", ref, err)
	}
	return nil, notUsable(ref, "does not exist in this project", active), nil
}

func worktreeStatusReason(status int32) string {
	switch reliantv1.WorktreeStatus(status) {
	case reliantv1.WorktreeStatus_WORKTREE_STATUS_CREATING:
		return "is still being created and has no checkout yet"
	case reliantv1.WorktreeStatus_WORKTREE_STATUS_FAILED:
		return "failed to be created"
	default:
		return fmt.Sprintf("is not active (status %s)", reliantv1.WorktreeStatus(status))
	}
}

func notUsable(ref, why string, active []*core.Worktree) string {
	names := make([]string, 0, len(active))
	for _, w := range active {
		names = append(names, fmt.Sprintf("%q", w.Name))
	}
	sort.Strings(names)
	list := "none"
	if len(names) > 0 {
		list = strings.Join(names, ", ")
	}
	return fmt.Sprintf("Cannot spawn in worktree %q: it %s. Active worktrees of this project: %s. "+
		"Create one with the worktree tool first, or omit the worktree parameter.", ref, why, list)
}

func describeBinding(ctx context.Context, repo BindingDescriber, worktreeID string) string {
	if worktreeID == "" {
		return "this chat's own workspace"
	}
	if w, err := repo.GetWorktree(ctx, worktreeID); err == nil && w != nil {
		return fmt.Sprintf("worktree %q", w.Name)
	}
	return "worktree " + worktreeID
}
