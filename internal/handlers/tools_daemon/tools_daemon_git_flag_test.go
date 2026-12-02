// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// GetProject no longer asks a machine whether a checkout is a git project
// (reliant#3444): the machine says so in every config snapshot it pushes, and
// for a daemon older than that field the server asks it with
// project.check_git, off the receive loop.

// gitFlagFixture is one project held on one machine, and a connection whose
// daemon commands are answered by check (nil: none expected).
type gitFlagFixture struct {
	repo      *db.Repo
	svc       *Service
	conn      *daemonConnection
	userID    string
	projectID string
	path      string

	mu       sync.Mutex
	commands []string
}

func newGitFlagFixture(t *testing.T, storedIsGit bool, checkGitAnswer string) *gitFlagFixture {
	t.Helper()
	repo := db.NewTestRepo(t)
	svc := newTestService(rowreads.WithRepo(repo))
	t.Cleanup(svc.Close)
	ctx := context.Background()

	f := &gitFlagFixture{
		repo: repo, svc: svc,
		userID:    "user-gitflag-" + uuid.NewString(),
		projectID: uuid.NewString(),
		path:      "/tmp/gitflag-" + uuid.NewString(),
	}
	daemonID := uuid.NewString()
	now := time.Now().UTC()
	require.NoError(t, repo.UpsertDaemon(ctx, &db.Daemon{ID: daemonID, UserID: f.userID}))
	require.NoError(t, repo.CreateProject(ctx, &db.Project{
		ID: f.projectID, UserID: f.userID, Name: "gitflag", Path: f.path, IsGitRepo: storedIsGit,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	db.HoldProjectOnMachineForTest(t, repo, f.projectID, daemonID)

	f.conn = &daemonConnection{
		userID: f.userID, daemonID: daemonID,
		sendCh:          make(chan *reliantv1.ServerMessage, 8),
		done:            make(chan struct{}),
		pendingCommands: make(map[string]chan *reliantv1.DaemonCommandResponse),
	}
	t.Cleanup(func() { close(f.conn.done) })
	go func() {
		for {
			select {
			case <-f.conn.done:
				return
			case msg := <-f.conn.sendCh:
				cmd := msg.GetDaemonCommand()
				if cmd == nil {
					continue
				}
				f.mu.Lock()
				f.commands = append(f.commands, cmd.GetCommandType()+" "+string(cmd.GetPayload()))
				f.mu.Unlock()
				f.conn.pendingCommandsMu.Lock()
				ch, ok := f.conn.pendingCommands[cmd.GetRequestId()]
				delete(f.conn.pendingCommands, cmd.GetRequestId())
				f.conn.pendingCommandsMu.Unlock()
				if ok {
					ch <- &reliantv1.DaemonCommandResponse{
						RequestId: cmd.GetRequestId(), CommandType: cmd.GetCommandType(),
						Success: cmd.GetCommandType() == "project.check_git", Payload: []byte(checkGitAnswer),
					}
				}
			}
		}
	}()
	return f
}

func (f *gitFlagFixture) push(t *testing.T, ts int64, isGit *bool) {
	t.Helper()
	require.NoError(t, f.svc.persistProjectConfigSnapshot(context.Background(), f.conn, &reliantv1.ProjectConfigSnapshot{
		ProjectPath: f.path, ConfigVersion: "v", DaemonTimestampUnixMs: ts, IsGitRepo: isGit,
		// This fixture exercises git compatibility, not forge compatibility.
		ForgeProjectName: testStringPtr(""), ForgeApps: &reliantv1.SyncedForgeApps{},
	}, false))
}

func (f *gitFlagFixture) storedIsGit(t *testing.T) bool {
	t.Helper()
	p, err := f.repo.GetProjectWithUserCheck(context.Background(), f.projectID, f.userID)
	require.NoError(t, err)
	return p.IsGitRepo
}

func (f *gitFlagFixture) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.commands...)
}

func boolPtr(b bool) *bool { return &b }

func TestConfigSnapshot_ReportedGitFlagIsStored(t *testing.T) {
	f := newGitFlagFixture(t, true, "")

	// The .git went away: the snapshot says so, and the row follows.
	f.push(t, 2000, boolPtr(false))
	require.False(t, f.storedIsGit(t), "a snapshot reporting no git project must clear the stored flag")

	// A stale snapshot (older than the stored push) is not stored, so it
	// cannot flip the flag back.
	f.push(t, 1000, boolPtr(true))
	require.False(t, f.storedIsGit(t), "a stale snapshot must not change the flag")

	// `git init`: the next snapshot says so.
	f.push(t, 3000, boolPtr(true))
	require.True(t, f.storedIsGit(t), "a snapshot reporting a git project must set the stored flag")

	require.Empty(t, f.sent(), "a daemon that reports the flag is never asked for it")
}

// A daemon older than ProjectConfigSnapshot.is_git_repo sends none: the
// server asks it with project.check_git, as GetProject used to, so its
// projects keep an honest flag (the compatibility path).
func TestConfigSnapshot_OldDaemonIsAskedWithCheckGit(t *testing.T) {
	f := newGitFlagFixture(t, true, `{"is_git_repo":false}`)

	f.push(t, 2000, nil)

	require.Eventually(t, func() bool { return !f.storedIsGit(t) }, 5*time.Second, 10*time.Millisecond,
		"an old daemon's check_git answer must reach the stored flag")
	require.Equal(t, []string{`project.check_git {"path":"` + f.path + `"}`}, f.sent())
}

// A check that fails leaves the stored flag alone.
func TestConfigSnapshot_OldDaemonCheckFailureKeepsTheFlag(t *testing.T) {
	prev := checkGitTimeoutMs
	checkGitTimeoutMs = 50
	t.Cleanup(func() { checkGitTimeoutMs = prev })
	f := newGitFlagFixture(t, true, `not json`)

	f.push(t, 2000, nil)

	require.Eventually(t, func() bool { return len(f.sent()) == 1 }, 5*time.Second, 10*time.Millisecond)
	require.Never(t, func() bool { return !f.storedIsGit(t) }, 200*time.Millisecond, 20*time.Millisecond,
		"an unreadable check_git answer must not change the stored flag")
}
