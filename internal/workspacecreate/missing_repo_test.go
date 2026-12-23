// Copyright (c) 2025 Reliant Labs
package workspacecreate

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// missingRepoMachine has no checkout of repo b. Its answer is the one the
// issue worker met on every run (control-plane#5794): no error code, only the
// daemon's attempt to seed a repository that is not there.
func missingRepoMachine() *fakeMachine {
	return &fakeMachine{root: "/w/demo/feat-1", failRepo: "b", absent: map[string]bool{"/proj/b/.git": true},
		failWith: &checkoutResponse{Error: "failed to seed initial commit: not a git repository: /proj/b"}}
}

func TestFinishSkipsARepoTheMachineDoesNotHave(t *testing.T) {
	st, m, req := &fakeStore{}, missingRepoMachine(), twoRepoReq()
	req.SkipMissingRepos = true
	wt, err := Insert(context.Background(), st, nil, req)
	require.NoError(t, err)

	report, err := FinishWithReport(context.Background(), st, m, req, wt)
	require.NoError(t, err)
	assert.Equal(t, []string{"b"}, report.MissingRepos)
	assert.Equal(t, int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE), st.rows[wt.ID].Status)
	assert.Equal(t, m.root, st.rows[wt.ID].Path)
	assert.Empty(t, m.cmds("worktree.delete_directory"), "the repos the machine has keep their checkouts")
}

// Everywhere the workspace cannot do without the repo, the failure names the
// missing checkout, never the seed, and is the user's to fix.
func TestFinishNamesTheMissingCheckout(t *testing.T) {
	for name, edit := range map[string]func(*Request, *fakeMachine){
		"the caller did not ask to skip": func(r *Request, _ *fakeMachine) { r.SkipMissingRepos = false },
		"the fetched repo":               func(r *Request, _ *fakeMachine) { r.FetchRepoID = "r2" },
		"a repo given a base":            func(r *Request, _ *fakeMachine) { r.BaseBranches = map[string]string{"r2": "main"} },
		"no repo at all is there":        func(r *Request, _ *fakeMachine) { r.Repos = r.Repos[1:] },
	} {
		t.Run(name, func(t *testing.T) {
			st, m, req := &fakeStore{}, missingRepoMachine(), twoRepoReq()
			req.SkipMissingRepos = true
			edit(&req, m)
			wt, err := Insert(context.Background(), st, nil, req)
			require.NoError(t, err)

			err = Finish(context.Background(), st, m, req, wt)
			var missing *RepoMissingError
			require.ErrorAs(t, err, &missing)
			assert.Equal(t, "/proj/b", missing.Path)
			assert.True(t, svcerr.IsUserError(err))
			assert.NotContains(t, err.Error(), "seed")
			row := st.rows[wt.ID]
			assert.Equal(t, int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_FAILED), row.Status)
			assert.Contains(t, row.FailureReason, "clone it at /proj/b")
		})
	}
}

// A repo that is there and failed for another reason is never skipped.
func TestFinishNeverSkipsARepoThatIsThere(t *testing.T) {
	st, m, req := &fakeStore{}, missingRepoMachine(), twoRepoReq()
	req.SkipMissingRepos, m.absent = true, nil
	wt, err := Insert(context.Background(), st, nil, req)
	require.NoError(t, err)

	err = Finish(context.Background(), st, m, req, wt)
	require.ErrorContains(t, err, "git worktree creation failed in b")
}
