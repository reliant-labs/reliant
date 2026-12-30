// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/automationcred"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinepreflight"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// tokenRouter is a machine nothing wakes, which records what credential each
// call that reaches for it could use.
type tokenRouter struct {
	*runWakeRouter
	creds automationcred.Service
	user  string
	got   []string
}

func (r *tokenRouter) use(ctx context.Context) {
	bearer, _ := r.creds.BearerFor(ctx, r.user, "d1")
	r.got = append(r.got, bearer)
}

func (r *tokenRouter) EnsureAwake(ctx context.Context, _ string, _ *toolexec.DaemonSelector) (string, error) {
	r.use(ctx)
	return "", errors.New("not reachable")
}

func (r *tokenRouter) WakeForRun(ctx context.Context, _ string, _ *toolexec.DaemonSelector) (toolexec.WakeResult, error) {
	r.use(ctx)
	return toolexec.WakeResult{}, errors.New("not reachable")
}

type oneToken struct{}

func (oneToken) GetAutomationToken(context.Context, string, string) (string, error) {
	return "stored", nil
}

// What launched a chat is read with the chat, in one read: a run a trigger
// launched reaches its machine with the stored token, and one that cannot
// fails instead of being queued as a person's message is. No second read can
// fail and make it a person's run.
func TestMachineChecks_ReadWhatLaunchedTheRunWithTheChat(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := db.NewTestRepo(t)
	t.Cleanup(func() { base.Close() })
	repo := rowreads.WithRepo(base)
	now := time.Now().UTC()

	for _, tc := range []struct {
		kind   core.TriggerEventKind
		bearer string
		queued bool
	}{
		{core.TriggerEventKindSchedule, "stored", false},
		{core.TriggerEventKindWebhook, "stored", false},
		{core.TriggerEventKindChatStart, "", true},
		{"", "", true}, // from before launches were recorded
	} {
		userID, projectID, chatID := "u-"+uuid.NewString(), uuid.NewString(), uuid.NewString()
		require.NoError(t, repo.CreateProject(ctx, &db.Project{ID: projectID, UserID: userID, Name: "p", Path: "/tmp/p", CreatedAt: now, UpdatedAt: now}))
		require.NoError(t, repo.CreateChat(ctx, &db.Chat{ID: chatID, UserID: userID, Title: "t", ProjectID: projectID, State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now}))
		if tc.kind != "" {
			created, err := repo.CreateTriggerEvent(ctx, &core.TriggerEvent{ID: uuid.NewString(), UserID: userID, Kind: tc.kind,
				DedupeKey: chatID, OccurredAt: now, Outcome: core.TriggerEventLaunched, ChatID: &chatID, CreatedAt: now})
			require.NoError(t, err)
			require.True(t, created)
		}
		router := func() *tokenRouter {
			return &tokenRouter{runWakeRouter: newRunWakeRouter(), creds: automationcred.New(automationcred.Deps{Keys: oneToken{}}), user: userID}
		}
		isQueued := func() (queued bool) {
			require.NoError(t, base.ORM().QueryRow(ctx, `SELECT queued_for_machine_at IS NOT NULL FROM chats WHERE id = $1`, chatID).Scan(&queued))
			return queued
		}

		t.Run("preflight/"+string(tc.kind), func(t *testing.T) {
			r := router()
			_, err := runPreflight(t, NewPreflightDaemonCheckActivity(repo, NewTriggerReads(repo), workspaceRowsOf(repo), toolexec.NewRemoteExecutor(r)), PreflightDaemonCheckInput{ChatID: chatID})
			require.Error(t, err)
			assert.Equal(t, []string{tc.bearer}, r.got)
			assert.Equal(t, tc.queued, isQueued())
		})
		t.Run("resume wake/"+string(tc.kind), func(t *testing.T) {
			r := router()
			out := runResumeWake(t, NewMachineResumeWakeActivity(repo, NewTriggerReads(repo), workspaceRowsOf(repo), toolexec.NewRemoteExecutor(r)), MachineResumeWakeInput{ChatID: chatID})
			assert.NotEmpty(t, out.NotComing)
			assert.Equal(t, []string{tc.bearer}, r.got)
		})
		t.Run("node preflight/"+string(tc.kind), func(t *testing.T) {
			r := &nodeTokenRouter{}
			r.creds, r.user = automationcred.New(automationcred.Deps{Keys: oneToken{}}), userID
			_, err := NewMachinePreflightActivity(repo, NewTriggerReads(repo), workspaceRowsOf(repo), r).Execute(ctx, MachinePreflightInput{ChatID: chatID, Spec: machinepreflight.Spec{}.WithDefaults()})
			require.Error(t, err)
			assert.Equal(t, []string{tc.bearer}, r.got)
		})
	}
}

// nodeTokenRouter is a connected machine that fails its check, recording the
// credential the check could use.
type nodeTokenRouter struct {
	preflightRouter
	creds automationcred.Service
	user  string
	got   []string
}

func (r *nodeTokenRouter) SendDaemonCommandToDaemon(ctx context.Context, _, daemonID, _ string, _ []byte, _ int32) ([]byte, error) {
	bearer, _ := r.creds.BearerFor(ctx, r.user, daemonID)
	r.got = append(r.got, bearer)
	return nil, errors.New("gateway round trip failed")
}
