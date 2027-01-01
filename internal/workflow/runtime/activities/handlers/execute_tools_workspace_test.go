// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/toolexec"
)

const (
	noticeProject   = "/home/workspace/projects/reliant-labs"
	noticeWorkspace = "/home/workspace/.reliant/worktrees/reliant-labs/errors-5972f1d1"
)

// Fallback to the main checkout: the model is told it is no longer on its
// branch, in a checkout other chats share, and how the branch comes back.
func TestWorkspaceNoticeText_FallbackToMainCheckout(t *testing.T) {
	t.Parallel()

	text := workspaceNoticeText(&toolexec.WorkspaceNotice{
		Kind: toolexec.NoticeFallback, WorkspacePath: noticeWorkspace, RunningIn: noticeProject,
		Branch: "fix/errors", Reason: "branch 'fix/errors' no longer exists in " + noticeProject + "/reliant",
	})

	assert.Contains(t, text, noticeWorkspace)
	assert.Contains(t, text, "no longer exists in "+noticeProject+"/reliant")
	assert.Contains(t, text, "Instead, this call ran in the project's main checkout, "+noticeProject)
	assert.Contains(t, text, "NOT on branch `fix/errors`")
	assert.Contains(t, text, "Recreate workspace")
	assert.Contains(t, text, "Move to main checkout")
	assert.Contains(t, text, "Until then every call runs in "+noticeProject+".")
}

// Checkouts without git are named as such, apart from those that are missing,
// and also beside one that was recreated.
func TestWorkspaceNoticeText_NamesCheckoutsThatLostTheirRepository(t *testing.T) {
	t.Parallel()
	const lost = "have lost their git repository: web. "
	notice := toolexec.WorkspaceNotice{Kind: toolexec.NoticeIncomplete, WorkspacePath: noticeWorkspace, Checkouts: []string{"web"}, Unlinked: []string{"web"}, Reason: "no record of it"}

	text := workspaceNoticeText(&notice)
	assert.Contains(t, text, lost)
	assert.Contains(t, text, "no record of it")
	assert.Contains(t, text, useFolderLabel)
	assert.NotContains(t, text, "missing")

	notice.Checkouts = []string{"api", "web"}
	text = workspaceNoticeText(&notice)
	assert.Contains(t, text, "is missing api, which could not be recreated")
	assert.Contains(t, text, lost)

	notice.Kind, notice.Checkouts = toolexec.NoticeRepaired, []string{"api"}
	text = workspaceNoticeText(&notice)
	assert.Contains(t, text, "[Workspace recreated]")
	assert.Contains(t, text, lost)
	assert.Contains(t, text, "no record of it")

	// Whole again: its calls ran there all along.
	text = workspaceNoticeText(&toolexec.WorkspaceNotice{Kind: toolexec.NoticeRestored, WorkspacePath: noticeWorkspace, RunningIn: noticeWorkspace, PreviouslyRunningIn: noticeWorkspace})
	assert.Contains(t, text, "available again")
	assert.NotContains(t, text, "not in this workspace")

	// A daemon that predates the field names missing checkouts only.
	notice = toolexec.WorkspaceNotice{Kind: toolexec.NoticeIncomplete, WorkspacePath: noticeWorkspace, Checkouts: []string{"web"}}
	text = workspaceNoticeText(&notice)
	assert.Contains(t, text, "is missing web, which could not be recreated")
	assert.NotContains(t, text, "git repository")
}

func TestWorkspaceNoticeText_RepairedNamesTheBranchAndWhatWasLost(t *testing.T) {
	t.Parallel()

	text := workspaceNoticeText(&toolexec.WorkspaceNotice{
		Kind: toolexec.NoticeRepaired, WorkspacePath: noticeWorkspace, RunningIn: noticeWorkspace,
		Branch: "fix/errors", Checkouts: []string{"control-plane", "forge", "reliant"},
	})

	assert.Contains(t, text, "recreated from branch `fix/errors` (control-plane, forge, reliant)")
	assert.Contains(t, text, "Uncommitted changes")
}

func TestWorkspaceNoticeText_NothingToSay(t *testing.T) {
	t.Parallel()

	assert.Empty(t, workspaceNoticeText(nil))
	assert.Empty(t, workspaceNoticeText(&toolexec.WorkspaceNotice{Kind: "something-new"}))
}
