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
