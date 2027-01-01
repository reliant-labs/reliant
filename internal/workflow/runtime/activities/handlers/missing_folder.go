// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"strings"

	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/ospath"
	"github.com/reliant-labs/reliant/internal/projectcheckout"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// CALLS RUN IN THEIR FOLDER, IN THE PROJECT'S MAIN CHECKOUT, OR NOT AT ALL.
//
// A folder that is gone from the machine and cannot be recreated moves its
// calls to the project's main checkout. When that is gone too, there is
// nowhere left that belongs to the project: a command run in the user's home
// directory reads and changes files nobody pointed the chat at. So each call
// that needs the machine is refused, with the folders, the machine and what
// the user can do; the rest of the batch and the conversation go on, and
// every batch asks the machine again, so the calls run once a folder is back.

// What the web app calls the ways out a refusal names;
// TestMissingFolderRefusal_NamesTheWebAppsLabels holds them to its source.
const (
	filesTabLabel       = "Files"
	cloneOntoLabel      = "Clone it onto"
	moveToMainMenuLabel = "Move to main checkout"
	useFolderLabel      = "Add machine · use a folder"
)

// missingFolder is a folder calls could not run in, on the machine that
// answered for it.
type missingFolder struct {
	// path is the folder; branch and reason are its branch and why it could
	// not be recreated, when it is the chat's branch workspace.
	path, branch, reason string
	// main is the project's main checkout, gone too: path itself, or "" when
	// the machine has none on record.
	main string
	// machine names the machine; elsewhere, the user's others recorded as
	// holding the project.
	machine   string
	elsewhere []string
	// cloneable: the project has a remote, so the web app offers to clone it.
	cloneable bool
}

// ranNowhere reports whether resp left calls without a folder of the
// project's: the machine named none, or, from a daemon that still falls back
// to the home directory, one that is not the main checkout.
func ranNowhere(resp *toolexec.WorkspaceEnsureResponse, mainPath string) bool {
	return resp != nil && resp.Status == toolexec.WorkspaceFallback && !sameMachinePath(resp.Path, mainPath)
}

// sameMachinePath is samePath for a path a machine answered with, in the
// convention of that machine.
func sameMachinePath(a, b string) bool {
	return a != "" && b != "" && ospath.Equal(a, b)
}

// describeMissingFolder fills in what a refusal says about project's folder at
// path on machine daemonID.
func (a *ExecuteToolsActivity) describeMissingFolder(ctx context.Context, project *db.Project, daemonID, path, mainPath string) missingFolder {
	m := missingFolder{path: path, main: mainPath, machine: daemonplacement.MachineName(ctx, a.repo, daemonID)}
	m.cloneable = project.RemoteURL != nil && strings.TrimSpace(*project.RemoteURL) != ""
	rows, err := a.repo.ListProjectDaemonsForProject(ctx, project.ID)
	if err != nil {
		logging.WarnContext(ctx, "[ExecuteTools] Could not read where else a project with a missing folder is", "projectID", project.ID, "error", err)
		return m
	}
	for _, id := range projectcheckout.InstalledElsewhere(ctx, a.repo, project.UserID, rows, daemonID) {
		m.elsewhere = append(m.elsewhere, daemonplacement.MachineName(ctx, a.repo, id))
	}
	return m
}

// facts says what is missing, and that nothing ran.
func (m missingFolder) facts() string {
	var b strings.Builder
	subject := "this chat's folder"
	branch := ""
	if m.branch != "" {
		subject, branch = "this chat's workspace", fmt.Sprintf(" (branch `%s`)", m.branch)
	}
	switch {
	case m.main == "":
		fmt.Fprintf(&b, "Nothing ran: %s, %s%s, does not exist on %s, and no main checkout of the project is recorded there.", subject, m.path, branch, m.machine)
	case sameMachinePath(m.path, m.main):
		fmt.Fprintf(&b, "Nothing ran: the project's folder, %s, does not exist on %s.", m.path, m.machine)
	default:
		fmt.Fprintf(&b, "Nothing ran: %s, %s%s, does not exist on %s, and neither does the project's main checkout, %s.", subject, m.path, branch, m.machine, m.main)
	}
	if reason := strings.TrimSuffix(strings.TrimSpace(m.reason), "."); m.branch != "" && reason != "" {
		fmt.Fprintf(&b, " The workspace could not be recreated: %s.", reason)
	}
	return b.String()
}

// waysOut is what the user can do, only what the app offers today: a chat
// whose machine is online cannot be moved to another, a new chat can start
// there.
func (m missingFolder) waysOut() string {
	folder := m.main
	if folder == "" {
		folder = m.path
	}
	ways := []string{fmt.Sprintf("put %s back on %s (it may be on a disk that is not mounted)", folder, m.machine)}
	if m.cloneable && m.main != "" {
		clone := fmt.Sprintf("clone the project again with the \"%s …\" button in the %s tab", cloneOntoLabel, filesTabLabel)
		if m.branch != "" {
			// The Files tab offers it for the main checkout alone.
			clone = fmt.Sprintf("choose \"%s\" in the chat's menu, then %s", moveToMainMenuLabel, clone)
		}
		ways = append(ways, clone)
	}
	if len(m.elsewhere) > 0 {
		ways = append(ways, fmt.Sprintf("start a new chat on %s, recorded as having the project", strings.Join(m.elsewhere, " or ")))
	}
	return "The user can " + strings.Join(ways, ", or ") + "."
}

// missingFolderRefusal answers every machine call of a batch whose folder is
// missing with no main checkout to run in instead.
func missingFolderRefusal(m missingFolder) string {
	return m.facts() + " " + m.waysOut() +
		" Each call checks again, so this chat's tools run as soon as the folder is there. Until then, stop calling tools that need the machine and do not work in another folder instead: " +
		"tell the user exactly this, or the agent that spawned you if one did."
}

// attachedFolderRefusal is missingFolderRefusal for a call to an attached
// project of the chat. The Files tab shows the chat's primary project, so its
// clone button is no way out here.
func attachedFolderRefusal(target chatProject, m missingFolder) string {
	again := ""
	if m.cloneable {
		again = ", for example by cloning its repository there again"
	}
	return fmt.Sprintf("Nothing ran: the folder of the attached project %q, %s, does not exist on %s. The user can put it back (it may be on a disk that is not mounted)%s. "+
		"Each call checks again. Until then, stop calling tools for %q and tell the user exactly this. Calls to the chat's other projects still run.",
		target.value, m.path, m.machine, again, target.value)
}

// threadWorkspaceRefusal answers every machine call of a sub-agent whose own
// worktree is gone for good. Its calls never move to another checkout, which
// is on another branch.
func threadWorkspaceRefusal(worktree *db.Worktree, machine, reason string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Nothing ran: your worktree %q, %s (branch `%s`), does not exist on %s and could not be recreated", worktree.Name, worktree.Path, worktree.Branch, machine)
	if reason = strings.TrimSuffix(strings.TrimSpace(reason), "."); reason != "" {
		fmt.Fprintf(&b, ": %s", reason)
	}
	fmt.Fprintf(&b, ". Stop calling tools that need the machine and report this to the agent that spawned you: it can spawn a new sub-agent in a new worktree, from branch `%s` if that still exists. "+
		"Each call checks again, so yours run if the worktree comes back.", worktree.Branch)
	return b.String()
}

// unlinkedWorkspaceRefusal answers every machine call in a workspace whose
// files are there but whose git repository is not: the project's folder was
// moved, and the machine could not link the workspace to where it is now.
// chatsOwn says it is the chat's own workspace, which its menu can leave.
func unlinkedWorkspaceRefusal(worktree *db.Worktree, machine, reason string, chatsOwn bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Nothing ran: the workspace %q, %s (branch `%s`) on %s, has lost its git repository", worktree.Name, worktree.Path, worktree.Branch, machine)
	if reason = strings.TrimSuffix(strings.TrimSpace(reason), "."); reason != "" {
		fmt.Fprintf(&b, ": %s", reason)
	}
	fmt.Fprintf(&b, ". The files in the workspace were left as they are. The user can put the project's folder back where it was, or, if it was moved, "+
		"choose the folder it is in now (Settings, Projects, \"%s\")", useFolderLabel)
	if chatsOwn {
		fmt.Fprintf(&b, ", or choose \"%s\" in the chat's menu to work in the project's folder without this workspace", moveToMainMenuLabel)
	}
	b.WriteString(". Each call checks again. Until then, stop calling tools that need this workspace and do not work in another folder instead: " +
		"tell the user exactly this, or the agent that spawned you if one did.")
	return b.String()
}

// attachedFolderMissing checks, once a batch, that an attached project's main
// checkout is on the machine, and returns the refusal when it is not. The
// batch's own check is of the primary's folder. A machine that gives no answer
// leaves the call as it was.
func (a *ExecuteToolsActivity) attachedFolderMissing(ctx context.Context, target chatProject, checkout callCheckout, selector *toolexec.DaemonSelector) string {
	ensurer, ok := a.toolExecutor.(workspaceEnsurer)
	if !ok || checkout.main.Path == "" {
		return ""
	}
	e := batchBranchRepairsFrom(ctx).entry("main:" + target.project.ID)
	e.once.Do(func() {
		resp, err := ensureWorkspace(ctx, ensurer, target.project.UserID, checkout.pin(selector), toolexec.WorkspaceEnsureRequest{Path: checkout.main.Path})
		if err != nil {
			logging.WarnContext(ctx, "[ExecuteTools] Could not check an attached project's folder", "projectID", target.project.ID, "path", checkout.main.Path, "error", err)
			return
		}
		if !ranNowhere(resp, checkout.main.Path) {
			return
		}
		logging.WarnContext(ctx, "[ExecuteTools] An attached project's folder is missing; its calls are refused", "projectID", target.project.ID, "path", checkout.main.Path)
		refusal := attachedFolderRefusal(target, a.describeMissingFolder(ctx, target.project, checkout.main.DaemonID, checkout.main.Path, checkout.main.Path))
		e.mu.Lock()
		e.blocked = refusal
		e.mu.Unlock()
	})
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.blocked
}
