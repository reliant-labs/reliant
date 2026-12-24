// Copyright (c) 2025 Reliant Labs
package workspacecreate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/worktreeerr"
)

type sent struct {
	cmd     string
	payload map[string]any
}

// fakeMachine answers worktree.create by placing the checkout under root.
type fakeMachine struct {
	mu       sync.Mutex
	sent     []sent
	root     string
	failRepo string // project_path suffix whose create returns Success=false
	// failWith is what the failing repo's create answers; the zero value is
	// the prod event, a base branch that does not exist.
	failWith *checkoutResponse
	// sendErr, when set, is what the failing repo's create returns instead
	// of an answer: the command never got one.
	sendErr error
	copyErr error
	// copyStale is the daemon's `stale` answer to worktree.copy_paths.
	copyStale map[string]string
	// absent are the paths worktree.validate_path answers not_found for.
	absent map[string]bool
}

func (f *fakeMachine) Send(_ context.Context, cmd string, payload, resp any, _ int32) error {
	b, _ := json.Marshal(payload)
	var p map[string]any
	_ = json.Unmarshal(b, &p)
	f.mu.Lock()
	f.sent = append(f.sent, sent{cmd, p})
	f.mu.Unlock()
	switch cmd {
	case "worktree.create":
		pp, _ := p["project_path"].(string)
		out := resp.(*checkoutResponse)
		if f.failRepo != "" && filepath.Base(pp) == f.failRepo {
			if f.sendErr != nil {
				return f.sendErr
			}
			if f.failWith != nil {
				*out = *f.failWith
				return nil
			}
			base, _ := p["base_branch"].(string)
			*out = checkoutResponse{
				Error:       "fatal: invalid reference: " + base,
				ErrorCode:   worktreeerr.BaseNotFound,
				ErrorDetail: base,
			}
			return nil
		}
		out.Success = true
		sub, _ := p["sub_path"].(string)
		out.WorktreePath = filepath.Join(f.root, sub)
		out.BaseBranch = "main"
	case "worktree.validate_path":
		path, _ := p["path"].(string)
		answer := map[string]any{"exists": !f.absent[path]}
		if f.absent[path] {
			answer["error"] = "not_found"
		}
		b, _ := json.Marshal(answer)
		return json.Unmarshal(b, resp)
	case "worktree.copy_paths":
		if f.copyErr != nil {
			return f.copyErr
		}
		b, _ := json.Marshal(map[string]any{"copied": p["paths"], "stale": f.copyStale})
		return json.Unmarshal(b, resp)
	}
	return nil
}

func (f *fakeMachine) cmds(name string) []sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []sent
	for _, s := range f.sent {
		if s.cmd == name {
			out = append(out, s)
		}
	}
	return out
}

type fakeStore struct {
	rows      map[string]db.Worktree
	updateErr error
	// teardown, when pending, refuses CreateWorktree as the repo does.
	teardown *db.CheckoutTeardown
}

func (s *fakeStore) SettleCheckoutTeardown(_ context.Context, id, state, detail string) (*db.CheckoutTeardown, error) {
	if s.teardown == nil || s.teardown.ID != id {
		return nil, fmt.Errorf("no teardown %s", id)
	}
	if s.teardown.State == db.CheckoutTeardownPending {
		s.teardown.State, s.teardown.Detail = state, detail
	}
	out := *s.teardown
	return &out, nil
}

func (s *fakeStore) CreateWorktree(_ context.Context, w *db.Worktree) error {
	if s.teardown != nil && s.teardown.State == db.CheckoutTeardownPending {
		return &db.CheckoutTeardownPendingError{Teardown: s.teardown}
	}
	if s.rows == nil {
		s.rows = map[string]db.Worktree{}
	}
	s.rows[w.ID] = *w
	return nil
}

func (s *fakeStore) ArchiveWorktree(_ context.Context, id string) error {
	w := s.rows[id]
	now := time.Now()
	w.DeletedAt = &now
	s.rows[id] = w
	return nil
}

func (s *fakeStore) GetLiveWorktreeByName(_ context.Context, projectID, name string) (*db.Worktree, error) {
	for _, w := range s.rows {
		if w.ProjectID == projectID && w.Name == name && w.DeletedAt == nil {
			w := w
			return &w, nil
		}
	}
	return nil, nil
}

func (s *fakeStore) ListWorktreesByBranch(_ context.Context, projectID, branch string) ([]*db.Worktree, error) {
	var out []*db.Worktree
	for _, w := range s.rows {
		if w.ProjectID == projectID && w.Branch == branch {
			w := w
			out = append(out, &w)
		}
	}
	return out, nil
}

func (s *fakeStore) UpdateWorktree(_ context.Context, w *db.Worktree) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	s.rows[w.ID] = *w
	return nil
}

func twoRepoReq() Request {
	return Request{
		// The project was created on another machine; the owner's checkout
		// is /proj, and every repo path must come from it.
		Project:  &db.Project{ID: "p1", Name: "demo", Path: "/Users/creator/demo"},
		Checkout: "/proj",
		Repos: []*core.Repo{
			{ID: "r1", Name: "a", RelativePath: "a"},
			{ID: "r2", Name: "b", RelativePath: "b"},
		},
		Name:          "feat",
		Branch:        "feat-x",
		OwnerDaemonID: "d1",
	}
}

func TestInsertThenFinishSuccess(t *testing.T) {
	st, m := &fakeStore{}, &fakeMachine{root: "/home/.reliant/worktrees/demo/feat-1234abcd"}
	req := twoRepoReq()
	req.CopyPaths = []string{".env"}

	wt, err := Insert(context.Background(), st, nil, req)
	require.NoError(t, err)
	assert.Equal(t, int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_CREATING), st.rows[wt.ID].Status)
	assert.Equal(t, "d1", *wt.DaemonID)

	require.NoError(t, Finish(context.Background(), st, m, req, wt))
	row := st.rows[wt.ID]
	assert.Equal(t, int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE), row.Status)
	assert.Equal(t, m.root, row.Path)
	assert.Equal(t, map[string]string{"r1": "main", "r2": "main"}, row.BaseBranches)

	creates := m.cmds("worktree.create")
	require.Len(t, creates, 2)
	for _, c := range creates {
		assert.Equal(t, wt.ID, c.payload["worktree_id"])
		assert.Contains(t, c.payload["workspace_id"], "demo")
	}
	cp := m.cmds("worktree.copy_paths")
	require.Len(t, cp, 1)
	assert.Equal(t, "/proj", cp[0].payload["source_root"])
	assert.Equal(t, m.root, cp[0].payload["dest_root"])
	assert.Empty(t, m.cmds("worktree.delete_directory"))
}

func TestInsertDefaultsBranch(t *testing.T) {
	req := twoRepoReq()
	req.Branch = ""
	wt, err := Insert(context.Background(), &fakeStore{}, nil, req)
	require.NoError(t, err)
	assert.Contains(t, wt.Branch, "worktree/feat-")
}

func TestFinishRepoFailureRollsBackEverything(t *testing.T) {
	st, m := &fakeStore{}, &fakeMachine{root: "/w/demo/feat-1", failRepo: "b"}
	req := twoRepoReq()
	wt, _ := Insert(context.Background(), st, nil, req)

	err := Finish(context.Background(), st, m, req, wt)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "doesn't exist in b")

	row := st.rows[wt.ID]
	assert.Equal(t, int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_FAILED), row.Status)
	assert.Empty(t, row.Path)

	var deleted []string
	for _, d := range m.cmds("worktree.delete_directory") {
		deleted = append(deleted, d.payload["worktree_path"].(string))
	}
	assert.ElementsMatch(t, []string{"/w/demo/feat-1/a", "/w/demo/feat-1"}, deleted)
}

func TestFinishForceDelegatesWithoutPrevalidationCleanup(t *testing.T) {
	st, m := &fakeStore{}, &fakeMachine{root: "/w/r"}
	req := twoRepoReq()
	req.Force = true
	wt, _ := Insert(context.Background(), st, nil, req)
	require.NoError(t, Finish(context.Background(), st, m, req, wt))
	require.Empty(t, m.cmds("worktree.force_cleanup"), "cleanup before daemon validation can destroy stale-head work")
	creates := m.cmds("worktree.create")
	require.Len(t, creates, 2)
	for _, c := range creates {
		assert.Equal(t, true, c.payload["force"])
	}
}

func TestFinishCopyFailureIsNonFatal(t *testing.T) {
	st, m := &fakeStore{}, &fakeMachine{root: "/w/r", copyErr: errors.New("boom")}
	req := twoRepoReq()
	req.CopyPaths = []string{".env"}
	req.CopySource = "/src/ws"
	wt, _ := Insert(context.Background(), st, nil, req)
	require.NoError(t, Finish(context.Background(), st, m, req, wt))
	assert.Equal(t, int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE), st.rows[wt.ID].Status)
	assert.Equal(t, "/src/ws", m.cmds("worktree.copy_paths")[0].payload["source_root"])
}

// A copied node_modules the daemon could not trust is reported back, in the
// order the paths were asked for, so the caller can tell the agent which
// install to run before its tests fail on stale packages.
func TestFinishWithReportPassesOnTheDaemonsStaleInstallNotes(t *testing.T) {
	st := &fakeStore{}
	m := &fakeMachine{root: "/w/r", copyStale: map[string]string{
		"b/web/node_modules": "b/web/node_modules may not match: run its install",
		"a/node_modules":     "a/node_modules may not match: run its install",
	}}
	req := twoRepoReq()
	req.CopyPaths = []string{".env", "a/node_modules", "b/web/node_modules"}
	wt, _ := Insert(context.Background(), st, nil, req)

	report, err := FinishWithReport(context.Background(), st, m, req, wt)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"a/node_modules may not match: run its install",
		"b/web/node_modules may not match: run its install",
	}, report.CopyNotes)
	assert.Equal(t, int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE), st.rows[wt.ID].Status, "a note never fails the workspace")
}

func TestFinishPerRepoBaseOverride(t *testing.T) {
	st, m := &fakeStore{}, &fakeMachine{root: "/w/r"}
	req := twoRepoReq()
	req.BaseBranch = "develop"
	req.BaseBranches = map[string]string{"r2": "master"}
	wt, _ := Insert(context.Background(), st, nil, req)
	require.NoError(t, Finish(context.Background(), st, m, req, wt))
	got := map[string]any{}
	for _, c := range m.cmds("worktree.create") {
		got[c.payload["sub_path"].(string)] = c.payload["base_branch"]
	}
	assert.Equal(t, map[string]any{"a": "develop", "b": "master"}, got)
}

func TestFinishRecordFailureRollsBack(t *testing.T) {
	st, m := &fakeStore{}, &fakeMachine{root: "/w/r"}
	req := twoRepoReq()
	wt, _ := Insert(context.Background(), st, nil, req)
	st.updateErr = errors.New("db down")
	err := Finish(context.Background(), st, m, req, wt)
	require.Error(t, err)
	assert.Len(t, m.cmds("worktree.delete_directory"), 3)
}

// Without the owner's checkout there is no repo to make a checkout from:
// the row settles FAILED with the reason instead of staying CREATING, and no
// command reaches the machine.
func TestFinishWithoutTheOwnersCheckoutFailsTheRow(t *testing.T) {
	st, m := &fakeStore{}, &fakeMachine{root: "/home/.reliant/worktrees/demo/feat-1234abcd"}
	req := twoRepoReq()
	req.Checkout = ""
	wt, err := Insert(context.Background(), st, nil, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := Finish(context.Background(), st, m, req, wt); err == nil {
		t.Fatal("Finish succeeded without a checkout")
	}
	if got := st.rows[wt.ID].Status; got != int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_FAILED) {
		t.Fatalf("status = %d, want FAILED", got)
	}
	if n := len(m.cmds("worktree.create")); n != 0 {
		t.Fatalf("%d worktree.create commands sent without a checkout", n)
	}
}
