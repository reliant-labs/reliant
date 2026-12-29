// Copyright (c) 2025 Reliant Labs
package worktree_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	worktree "github.com/reliant-labs/reliant/internal/handlers/worktree"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// The polled git reads ask the machine about the directory
// (worktree.validate_path) only when the git command failed (gitReadOnDisk): a
// read that answers costs one round trip, and a read that fails reports a
// missing directory as before.

// readRouter answers worktree commands with fn, for both send paths.
func readRouter(fn func(ctx context.Context, commandType string, payload []byte) ([]byte, error)) *worktree.StubRouter {
	send := func(ctx context.Context, _, commandType string, payload []byte, _ int32) ([]byte, error) {
		return fn(ctx, commandType, payload)
	}
	return &worktree.StubRouter{
		SendDaemonCommandFunc: send,
		SendDaemonCommandToDaemonFunc: func(ctx context.Context, userID, _, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
			return send(ctx, userID, commandType, payload, timeoutMs)
		},
	}
}

func readService(t *testing.T, store *worktree.MockRepository, router *worktree.StubRouter) *worktree.Service {
	t.Helper()
	return worktree.NewTestWorktree(t, worktree.WithWorktreeDeps(worktree.WithReadRoles(worktree.Deps{Locks: &worktree.MockRunControlLocks{}, Repo: store, Router: router})))
}

func singleRepoStore(t *testing.T) *worktree.MockRepository {
	store := ownedWorktreeRepo(t)
	store.ListReposByProjectFunc = func(context.Context, string) ([]*core.Repo, error) {
		return []*core.Repo{{ID: "r-1", Name: "app"}}, nil
	}
	return store
}

// gitReads calls each read-only git rpc on one worktree, with an answer its
// command gives for a checkout that is there.
var gitReads = []struct {
	command, answer string
	call            func(*worktree.Service, context.Context) error
}{
	{"worktree.git_changes", `{"branch":"feature","total_files":1}`, func(s *worktree.Service, ctx context.Context) error {
		_, err := s.GetWorktreeChanges(ctx, connect.NewRequest(&reliantv1.GetWorktreeChangesRequest{WorktreeId: ownWorktreeID}))
		return err
	}},
	{"worktree.git_status", `{"branch":"feature","status":"clean"}`, func(s *worktree.Service, ctx context.Context) error {
		_, err := s.GetWorktreeGitStatus(ctx, connect.NewRequest(&reliantv1.GetWorktreeGitStatusRequest{WorktreeId: ownWorktreeID}))
		return err
	}},
	{"worktree.git_commits", `{"current_branch":"feature"}`, func(s *worktree.Service, ctx context.Context) error {
		_, err := s.GetWorktreeCommits(ctx, connect.NewRequest(&reliantv1.GetWorktreeCommitsRequest{WorktreeId: ownWorktreeID}))
		return err
	}},
	{"worktree.get_pr", `{"exists":false}`, func(s *worktree.Service, ctx context.Context) error {
		_, err := s.GetWorktreePR(ctx, connect.NewRequest(&reliantv1.GetWorktreePRRequest{WorktreeId: ownWorktreeID}))
		return err
	}},
	{"worktree.git_status", `{"branch":"feature","status":"clean"}`, func(s *worktree.Service, ctx context.Context) error {
		_, err := s.ListWorktreeRepoStatuses(ctx, connect.NewRequest(&reliantv1.ListWorktreeRepoStatusesRequest{WorktreeId: ownWorktreeID}))
		return err
	}},
}

// recordingRouter is readRouter that also returns the commands it was sent.
func recordingRouter(fn func(commandType string) ([]byte, error)) (*worktree.StubRouter, func() []string) {
	var mu sync.Mutex
	var sent []string
	router := readRouter(func(_ context.Context, commandType string, _ []byte) ([]byte, error) {
		mu.Lock()
		sent = append(sent, commandType)
		mu.Unlock()
		return fn(commandType)
	})
	return router, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(sent)
	}
}

func TestGitReadThatAnswersIsOneRoundTrip(t *testing.T) {
	t.Parallel()
	for _, read := range gitReads {
		router, sent := recordingRouter(func(string) ([]byte, error) { return []byte(read.answer), nil })
		require.NoError(t, read.call(readService(t, singleRepoStore(t), router), worktree.AuthedContext(t)), read.command)
		assert.Equal(t, []string{read.command}, sent())
	}
}

// A machine that let the read time out is not asked a second time, which
// would wait out a second budget.
func TestGitReadAsksASilentMachineOnce(t *testing.T) {
	t.Parallel()
	for _, read := range gitReads {
		router, sent := recordingRouter(func(commandType string) ([]byte, error) {
			return nil, fmt.Errorf("daemon command %q timed out: %w", commandType, toolexec.ErrDaemonTimeout)
		})
		// GetWorktreeCommits and ListWorktreeRepoStatuses answer without the
		// machine: what counts here is what it was asked.
		_ = read.call(readService(t, singleRepoStore(t), router), worktree.AuthedContext(t))
		assert.Equal(t, []string{read.command}, sent())
	}
}

// Every read of a directory that is gone says so, however its command answers
// for one.
func TestEveryGitReadOfAMissingDirectoryReportsTheDirectory(t *testing.T) {
	t.Parallel()
	answers := map[string]string{
		"worktree.validate_path": `{"exists":false,"error":"not_found"}`,
		"worktree.git_changes":   `{"error":"failed to get git status"}`,
		"worktree.git_status":    `{"status":"clean","error":"failed to get git status"}`,
		"worktree.git_commits":   `{"commits":null}`,
		"worktree.get_pr":        `{"exists":false,"error":"failed to resolve current branch"}`,
	}
	for _, read := range gitReads {
		router, _ := recordingRouter(func(commandType string) ([]byte, error) { return []byte(answers[commandType]), nil })
		err := read.call(readService(t, singleRepoStore(t), router), worktree.AuthedContext(t))
		require.Error(t, err, read.command)
		assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%s: err = %v", read.command, err)
		assert.Contains(t, svcerr.ToConnect(err).Message(), "worktree directory does not exist", read.command)
	}
}

// A worktree with no directory recorded reaches no machine: git given an empty
// directory runs in the daemon's own.
func TestGitReadOfAWorktreeWithoutAPathSendsNothing(t *testing.T) {
	t.Parallel()
	for _, read := range gitReads {
		store := singleRepoStore(t)
		get := store.GetWorktreeFunc
		store.GetWorktreeFunc = func(ctx context.Context, id string) (*db.Worktree, error) {
			w, err := get(ctx, id)
			if w != nil {
				w.Path = ""
			}
			return w, err
		}
		router, sent := recordingRouter(func(string) ([]byte, error) { return []byte(read.answer), nil })
		err := read.call(readService(t, store, router), worktree.AuthedContext(t))
		assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%s: err = %v", read.command, err)
		assert.Empty(t, sent(), read.command)
	}
}

func TestGitReadOfAMissingDirectoryReportsTheDirectory(t *testing.T) {
	t.Parallel()
	router := readRouter(func(_ context.Context, commandType string, _ []byte) ([]byte, error) {
		switch commandType {
		case "worktree.validate_path":
			return json.Marshal(map[string]any{"exists": false, "error": "not_found"})
		case "worktree.git_changes":
			return json.Marshal(map[string]any{"error": "fatal: not a git repository"})
		}
		return nil, fmt.Errorf("unexpected command %s", commandType)
	})
	_, err := readService(t, singleRepoStore(t), router).GetWorktreeChanges(worktree.AuthedContext(t),
		connect.NewRequest(&reliantv1.GetWorktreeChangesRequest{WorktreeId: ownWorktreeID}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "err = %v", err)
	assert.Contains(t, svcerr.ToConnect(err).Message(), "worktree directory does not exist")
}

func TestGitReadFailureWithTheDirectoryPresentIsTheReadsOwn(t *testing.T) {
	t.Parallel()
	router := readRouter(func(_ context.Context, commandType string, _ []byte) ([]byte, error) {
		switch commandType {
		case "worktree.validate_path":
			return json.Marshal(map[string]any{"exists": true})
		case "worktree.git_changes":
			return json.Marshal(map[string]any{"error": "fatal: bad revision"})
		}
		return nil, fmt.Errorf("unexpected command %s", commandType)
	})
	_, err := readService(t, singleRepoStore(t), router).GetWorktreeChanges(worktree.AuthedContext(t),
		connect.NewRequest(&reliantv1.GetWorktreeChangesRequest{WorktreeId: ownWorktreeID}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInternal, svcerr.Code(err), "err = %v", err)
	assert.Contains(t, svcerr.ToConnect(err).Message(), "bad revision")
}

func TestGitReadOfAnArchivedWorktreeSendsNothing(t *testing.T) {
	t.Parallel()
	store := singleRepoStore(t)
	get := store.GetWorktreeFunc
	store.GetWorktreeFunc = func(ctx context.Context, id string) (*db.Worktree, error) {
		w, err := get(ctx, id)
		if w != nil {
			at := time.Now()
			w.DeletedAt = &at
		}
		return w, err
	}
	router := readRouter(func(_ context.Context, commandType string, _ []byte) ([]byte, error) {
		return nil, fmt.Errorf("unexpected command %s", commandType)
	})
	_, err := readService(t, store, router).GetWorktreeGitStatus(worktree.AuthedContext(t),
		connect.NewRequest(&reliantv1.GetWorktreeGitStatusRequest{WorktreeId: ownWorktreeID}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "err = %v", err)
	assert.Contains(t, svcerr.ToConnect(err).Message(), "archived")
}

func TestGitCommitsWithTheDirectoryPresentAnswerEmptyWhenTheSendFails(t *testing.T) {
	t.Parallel()
	router := readRouter(func(_ context.Context, commandType string, _ []byte) ([]byte, error) {
		switch commandType {
		case "worktree.validate_path":
			return json.Marshal(map[string]any{"exists": true})
		case "worktree.git_commits":
			return nil, errors.New("git log failed")
		}
		return nil, fmt.Errorf("unexpected command %s", commandType)
	})
	resp, err := readService(t, singleRepoStore(t), router).GetWorktreeCommits(worktree.AuthedContext(t),
		connect.NewRequest(&reliantv1.GetWorktreeCommitsRequest{WorktreeId: ownWorktreeID}))
	require.NoError(t, err)
	assert.Empty(t, resp.Msg.GetCommits())
}

func TestRepoStatusesAskEveryRepoAtOnce(t *testing.T) {
	t.Parallel()
	store := ownedWorktreeRepo(t)
	repos := []*core.Repo{
		{ID: "r-1", Name: "a", RelativePath: "a"},
		{ID: "r-2", Name: "b", RelativePath: "b"},
		{ID: "r-3", Name: "c", RelativePath: "c"},
	}
	store.ListReposByProjectFunc = func(context.Context, string) ([]*core.Repo, error) { return repos, nil }
	// Every git_status waits until all three were sent.
	var all sync.WaitGroup
	all.Add(len(repos))
	router := readRouter(func(_ context.Context, commandType string, payload []byte) ([]byte, error) {
		switch commandType {
		case "worktree.validate_path":
			return json.Marshal(map[string]any{"exists": true})
		case "worktree.git_status":
		default:
			return nil, fmt.Errorf("unexpected command %s", commandType)
		}
		all.Done()
		done := make(chan struct{})
		go func() { all.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			return nil, errors.New("the repos were asked one after the other")
		}
		var req map[string]string
		_ = json.Unmarshal(payload, &req)
		return json.Marshal(map[string]any{"branch": req["worktree_path"]})
	})
	resp, err := readService(t, store, router).ListWorktreeRepoStatuses(worktree.AuthedContext(t),
		connect.NewRequest(&reliantv1.ListWorktreeRepoStatusesRequest{WorktreeId: ownWorktreeID}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.GetStatuses(), 3)
	for i, st := range resp.Msg.GetStatuses() {
		assert.Equal(t, repos[i].ID, st.GetRepoId(), "rows keep the repos' order")
		assert.Empty(t, st.GetError())
		assert.Equal(t, "/work/.reliant/worktrees/w-1/"+repos[i].RelativePath, st.GetCurrentBranch())
	}
}

func TestRepoStatusesOfAMissingDirectoryReportTheDirectory(t *testing.T) {
	t.Parallel()
	store := ownedWorktreeRepo(t)
	store.ListReposByProjectFunc = func(context.Context, string) ([]*core.Repo, error) {
		return []*core.Repo{{ID: "r-1", Name: "a", RelativePath: "a"}}, nil
	}
	router := readRouter(func(_ context.Context, commandType string, _ []byte) ([]byte, error) {
		switch commandType {
		case "worktree.validate_path":
			return json.Marshal(map[string]any{"exists": false, "error": "not_found"})
		case "worktree.git_status":
			return json.Marshal(map[string]any{"error": "no such directory"})
		}
		return nil, fmt.Errorf("unexpected command %s", commandType)
	})
	_, err := readService(t, store, router).ListWorktreeRepoStatuses(worktree.AuthedContext(t),
		connect.NewRequest(&reliantv1.ListWorktreeRepoStatusesRequest{WorktreeId: ownWorktreeID}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "err = %v", err)
}

func TestRepoStatusesKeepAOneRepoFailureInItsRow(t *testing.T) {
	t.Parallel()
	store := ownedWorktreeRepo(t)
	store.ListReposByProjectFunc = func(context.Context, string) ([]*core.Repo, error) {
		return []*core.Repo{{ID: "r-1", Name: "a", RelativePath: "a"}, {ID: "r-2", Name: "b", RelativePath: "b"}}, nil
	}
	router := readRouter(func(_ context.Context, commandType string, payload []byte) ([]byte, error) {
		switch commandType {
		case "worktree.validate_path":
			return json.Marshal(map[string]any{"exists": true})
		case "worktree.git_status":
			var req map[string]string
			_ = json.Unmarshal(payload, &req)
			if req["worktree_path"] == "/work/.reliant/worktrees/w-1/b" {
				return json.Marshal(map[string]any{"error": "not a git repository"})
			}
			return json.Marshal(map[string]any{"branch": "feature"})
		}
		return nil, fmt.Errorf("unexpected command %s", commandType)
	})
	resp, err := readService(t, store, router).ListWorktreeRepoStatuses(worktree.AuthedContext(t),
		connect.NewRequest(&reliantv1.ListWorktreeRepoStatusesRequest{WorktreeId: ownWorktreeID}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.GetStatuses(), 2)
	assert.Empty(t, resp.Msg.GetStatuses()[0].GetError())
	assert.Equal(t, "not a git repository", resp.Msg.GetStatuses()[1].GetError())
}
