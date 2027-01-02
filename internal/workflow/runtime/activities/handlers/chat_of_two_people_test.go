// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/machinepreflight"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// A chat of one person's in a project of another's. The chat uses no machine
// there, and its owner is told why.

const otherPerson = "u-other"

// setProjectOwner makes projectID userID's, so that it and its chats are two
// people's.
func setProjectOwner(t *testing.T, repo rowreads.Repo, projectID, userID string) {
	t.Helper()
	_, err := repo.Bun().NewRaw(`UPDATE projects SET user_id = ? WHERE id = ?`, userID, projectID).Exec(context.Background())
	require.NoError(t, err)
}

// otherOwnsPrimaryOf makes chatID's project otherPerson's.
func otherOwnsPrimaryOf(t *testing.T, repo rowreads.Repo, chatID string) {
	t.Helper()
	chat, err := chatviews.Of(repo).GetChat(context.Background(), chatID)
	require.NoError(t, err)
	setProjectOwner(t, repo, chat.ProjectID, otherPerson)
}

// theirMachineHolds gives otherPerson a machine with projectID checked out.
func theirMachineHolds(t *testing.T, repo rowreads.Repo, projectID string) {
	t.Helper()
	ctx, id := context.Background(), "their-box-"+uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: id, UserID: otherPerson}))
	require.NoError(t, rowreads.Of(repo).UpsertProjectDaemon(ctx, projectID, id, t.TempDir(), nil))
}

// machineSpy is a router over machines that are up, recording every use of
// one with the person it was for.
type machineSpy struct {
	toolexec.DaemonRouter
	mu   sync.Mutex
	used []string
}

func (s *machineSpy) use(what, userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.used = append(s.used, what+" as "+userID)
}

func (s *machineSpy) uses() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.used)
}

func (s *machineSpy) IsDaemonOnline(_ context.Context, userID string, _ *toolexec.DaemonSelector) (bool, error) {
	s.use("online?", userID)
	return true, nil
}

func (s *machineSpy) EnsureAwake(_ context.Context, userID string, _ *toolexec.DaemonSelector) (string, error) {
	s.use("wake", userID)
	return "d1", nil
}

func (s *machineSpy) ResolveDaemonID(_ context.Context, userID string) (string, error) {
	s.use("resolve", userID)
	return "d1", nil
}

func (s *machineSpy) ResolveDaemonIDForSelector(_ context.Context, userID string, _ *toolexec.DaemonSelector) (string, error) {
	s.use("resolve", userID)
	return "d1", nil
}

func (s *machineSpy) SendDaemonCommand(_ context.Context, userID, command string, _ []byte, _ int32) ([]byte, error) {
	s.use(command, userID)
	return json.Marshal(machinepreflight.Result{OK: true})
}

func (s *machineSpy) SendDaemonCommandToDaemon(_ context.Context, userID, _, command string, _ []byte, _ int32) ([]byte, error) {
	s.use(command, userID)
	return json.Marshal(machinepreflight.Result{OK: true})
}

// The run ends with the reason before its machine is asked about or woken,
// and its message is not queued: no machine that connects would change that.
func TestChatOfTwoPeople_ThePreflightEndsTheRunUnqueued(t *testing.T) {
	t.Parallel()
	router := &waitFakeRouter{}
	router.online.Store(true)
	a, repo, chatID := newWaitFixture(t, false, router)
	otherOwnsPrimaryOf(t, repo.Repo, chatID)

	_, err := runPreflight(t, a, PreflightDaemonCheckInput{ChatID: chatID, WaitSeconds: 5})

	require.ErrorContains(t, err, authz.ErrChatNotProjectOwners.Error())
	assert.NotContains(t, err.Error(), queuedForMachineNote)
	assert.NotEqual(t, reliantv1.ChatActivity_CHAT_ACTIVITY_QUEUED_FOR_MACHINE, chatActivity(t, chatviews.Of(repo), chatID))
	assert.Zero(t, router.wakeCalls.Load())
}

// A chat that also has a project of its owner's still wakes its machine: each
// call is judged by its own project.
func TestChatOfTwoPeople_ThePreflightRunsForTheOtherProjects(t *testing.T) {
	t.Parallel()
	f := newMultiProjectChat(t)
	setProjectOwner(t, rowreads.WithRepo(f.h.Repo()), f.project, otherPerson)
	router := &machineSpy{}
	repo := rowreads.WithRepo(f.h.Repo())
	a := NewPreflightDaemonCheckActivity(&markerRepo{Repo: repo}, NewTriggerReads(f.h.Repo().ORM()), workspaceRowsOf(f.h.Repo()), toolexec.NewRemoteExecutor(router)).
		WithChatProjects(store.NewChatProjectExtStore(f.h.Repo().ORM()))

	out, err := runPreflight(t, a, PreflightDaemonCheckInput{ChatID: f.chat, WaitSeconds: 5})

	require.NoError(t, err)
	assert.True(t, out.DaemonAvailable)
	assert.Equal(t, []string{"online? as " + f.user}, router.uses())
}

// A node's machine check and the wake before a resumed step ask no machine.
func TestChatOfTwoPeople_ANodesMachineIsNeitherCheckedNorWoken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("machine preflight", func(t *testing.T) {
		t.Parallel()
		_, repo, chatID := newWaitFixture(t, false, &waitFakeRouter{})
		otherOwnsPrimaryOf(t, repo.Repo, chatID)
		router := &machineSpy{}
		act := NewMachinePreflightActivity(repo, NewTriggerReads(repo), workspaceRowsOf(repo.Repo), router)

		got, err := act.Execute(ctx, MachinePreflightInput{ChatID: chatID, WorkflowID: "wf", NodePath: "fix", Spec: machinepreflight.Spec{}.WithDefaults()})

		require.NoError(t, err)
		assert.True(t, got.Failed)
		assert.Equal(t, authz.ErrChatNotProjectOwners.Error(), got.Message)
		assert.Empty(t, router.uses())
	})

	t.Run("resume wake", func(t *testing.T) {
		t.Parallel()
		router := newRunWakeRouter()
		a, repo, chatID := newResumeWakeFixture(t, router)
		otherOwnsPrimaryOf(t, repo.Repo, chatID)

		out := runResumeWake(t, a, MachineResumeWakeInput{ChatID: chatID})

		assert.True(t, out.Ready, "the step runs, and says why it cannot")
		assert.Equal(t, authz.ErrChatNotProjectOwners.Error(), out.NotComing)
		assert.Zero(t, router.runWakes.Load())
		assert.Zero(t, router.wakeCalls.Load())
	})
}

// The requirements probe is a command on the machine: it is not sent.
func TestChatOfTwoPeople_TheRequirementsProbeIsNotSent(t *testing.T) {
	t.Parallel()
	machine := &fakeProbeMachine{}
	a := newRequirementsActivity(requirementsStore{chatOwner: otherPerson}, machine, nil)

	_, err := a.Execute(context.Background(), PreflightRequirementsInput{ChatID: "chat1", Tools: []string{"git"}})

	require.ErrorContains(t, err, authz.ErrChatNotProjectOwners.Error())
	assert.Empty(t, machine.ran)
}

// These tests' batches go through the workspace check before their calls, which
// an executor that cannot ask a machine about a directory would skip.
var _ workspaceEnsurer = (*daemonLikeExecutor)(nil)

// A chat with several projects loses the one, and works on in the others.
func TestChatOfTwoPeople_OnlyThatProjectsCallsAreRefused(t *testing.T) {
	t.Parallel()
	const inPrimary, inAPI = `{"command":"pwd"}`, `{"command":"pwd","project":"api"}`
	for name, tc := range map[string]struct {
		others          func(f *multiProjectChat) string
		refused, served string
	}{
		"the attached one": {func(f *multiProjectChat) string { return f.api.ID }, inAPI, inPrimary},
		"the primary":      {func(f *multiProjectChat) string { return f.project }, inPrimary, inAPI},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newMultiProjectChat(t)
			// The chat has no pin: its machine is resolved for the chat's owner.
			require.NoError(t, store.UpdateChatActiveDaemon(context.Background(), f.h.Repo().ORM(), f.chat, nil))
			repo := rowreads.WithRepo(f.h.Repo())
			// api is on both of the owner's machines, whichever is picked.
			require.NoError(t, rowreads.Of(f.h.Repo()).UpsertProjectDaemon(context.Background(), f.api.ID, testMachine, f.apiDir, nil))
			setProjectOwner(t, repo, tc.others(f), otherPerson)
			theirMachineHolds(t, repo, tc.others(f))

			result, _, req := f.call(t, tools.ShellToolName, tc.refused)
			assert.True(t, result.GetIsError())
			assert.Contains(t, result.GetContent(), authz.ErrChatNotProjectOwners.Error())
			assert.Nil(t, req, "nothing reaches a machine")

			result, _, req = f.call(t, tools.ShellToolName, tc.served)
			require.False(t, result.GetIsError(), result.GetContent())
			assert.Equal(t, f.user, req.UserID)
		})
	}
}

// The batch's workspace check is the primary's: refused there, a group chat's
// call runs only when it names another project.
func TestChatOfTwoPeople_AGroupChatRefusedItsPrimaryRunsOnlyCallsNamingAnother(t *testing.T) {
	t.Parallel()
	f, router := groupChat(t)
	repo := rowreads.WithRepo(f.h.Repo())
	setProjectOwner(t, repo, f.project, otherPerson)
	theirMachineHolds(t, repo, f.project)

	result, req := f.callWith(t, router, tools.ShellToolName, `{"command":"pwd","project":"api"}`)
	require.False(t, result.IsError, result.Content)
	require.NotNil(t, req)
	assert.Equal(t, f.user, req.UserID)
	assert.Equal(t, f.api.ID, req.ProjectID)
	assert.Equal(t, f.apiDir, req.WorktreePath)

	for _, input := range []string{`{"command":"pwd","project":"Test Project"}`, `{"command":"pwd"}`} {
		result, req := f.callWith(t, router, tools.ShellToolName, input)
		assert.True(t, result.IsError, input)
		assert.Contains(t, result.Content, authz.ErrChatNotProjectOwners.Error(), input)
		assert.Nil(t, req, "nothing reaches a machine: %s", input)
	}
	assert.Empty(t, router.sent(), "no folder is set up")
}

// A group chat's folder links each project's checkout or branch workspace but
// that one's, on a machine asked as the chat's owner.
func TestChatOfTwoPeople_AGroupChatsFolderLeavesThatProjectOut(t *testing.T) {
	t.Parallel()
	f, router := groupChat(t)
	branch := f.worktreeOf(t, f.api.ID, "api-branch", "reliant/api-branch", t.TempDir())
	_, err := store.BindChatBranch(context.Background(), f.h.Repo().ORM(), f.chat, f.api.ID, branch.ID, "")
	require.NoError(t, err)
	setProjectOwner(t, rowreads.WithRepo(f.h.Repo()), f.api.ID, otherPerson)

	result, req := f.callWith(t, router, tools.ShellToolName, `{"command":"ls"}`)

	require.False(t, result.IsError, result.Content)
	assert.Equal(t, f.user, req.UserID)
	sent := router.sent()
	require.Len(t, sent, 1)
	require.Len(t, sent[0].Links, 1)
	assert.Equal(t, f.primaryDir, sent[0].Links[0].Target)
}

// A run step ends as a failed command, once.
func TestChatOfTwoPeople_ARunStepFails(t *testing.T) {
	t.Parallel()
	machine := newFakeMachine()
	act, chatID := newRunStepOn(t, machine)
	repo, ok := act.repo.(rowreads.Repo)
	require.True(t, ok)
	chat, err := chatviews.Of(repo).GetChat(t.Context(), chatID)
	require.NoError(t, err)
	setProjectOwner(t, repo, chat.ProjectID, otherPerson)
	theirMachineHolds(t, repo, chat.ProjectID)

	out, err := runStepAttempt(t, act, chatID, 1, stepRequestID)

	require.NoError(t, err)
	assert.Equal(t, -1, out.ExitCode)
	assert.Equal(t, authz.ErrChatNotProjectOwners.Error(), out.Stderr)
	assert.Empty(t, machine.ran())
}

// The nodes that work on a checkout themselves, and the probe of a run's
// directory, ask no machine.
func TestChatOfTwoPeople_TheCheckoutNodesAskNoMachine(t *testing.T) {
	t.Parallel()

	t.Run("create and delete worktree", func(t *testing.T) {
		t.Parallel()
		f := newActivityPlacementFixture(t)
		chatID := f.chat(t, "")
		setProjectOwner(t, rowreads.WithRepo(f.repo), f.projectID, otherPerson)
		router := &machineSpy{}

		_, err := NewCreateWorktreeActivity(rowreads.WithRepo(f.repo), workspaceRowsOf(f.repo), router).Execute(context.Background(), ActivityInput{
			Runtime: RuntimeContext{ChatID: chatID},
			Node: &reliantv1.Node{Type: "create_worktree", Args: &reliantv1.Node_CreateWorktree{CreateWorktree: &reliantv1.CreateWorktreeArgs{
				Name: &reliantv1.CelString{Value: &reliantv1.CelString_Literal{Literal: "candidate"}},
			}}},
		})
		require.ErrorContains(t, err, authz.ErrChatNotProjectOwners.Error())

		_, err = NewDeleteWorktreeActivity(rowreads.WithRepo(f.repo), workspaceRowsOf(f.repo), router).
			Execute(context.Background(), DeleteWorktreeInput{ChatID: chatID, Name: "candidate"})
		require.ErrorContains(t, err, authz.ErrChatNotProjectOwners.Error())
		assert.Empty(t, router.uses())
	})

	t.Run("git publish", func(t *testing.T) {
		t.Parallel()
		f := newPublishActivityFixture(t)
		setProjectOwner(t, rowreads.WithRepo(f.repo), f.projectID, otherPerson)

		out, err := f.run(t, publishNode("autopilot/issue-12", 0, "autopilot/*"))

		require.NoError(t, err)
		assert.True(t, out.Refused)
		assert.Equal(t, authz.ErrChatNotProjectOwners.Error(), out.Refusal)
		assert.Empty(t, f.router.commands())
	})

	t.Run("greenfield probe", func(t *testing.T) {
		t.Parallel()
		run := newGreenfieldRun(t, false)
		otherOwnsPrimaryOf(t, rowreads.WithRepo(run.repo), run.input.ChatID)
		daemon := &codePresenceDaemon{}

		out, err := NewGreenfieldProbeActivity(rowreads.WithRepo(run.repo), daemon, run.writer).Execute(run.ctx, run.input)

		require.NoError(t, err)
		assert.Equal(t, GreenfieldOutcomeNoMachine, out.Outcome)
		assert.Zero(t, daemon.probes)
	})
}

// A turn's MCP tools come from the machine's servers: none is asked.
func TestChatOfTwoPeople_NoMachineIsAskedForMCPTools(t *testing.T) {
	t.Parallel()
	binder := runCallLLMWithOwners(t, []string{"mcp__chrome-devtools__new_page"}, otherPerson)
	assert.Empty(t, binder.commands)
}

// A member's message in a shared chat runs as the chat's owner, whoever sent
// it, so nothing here asks who did. A chat's own owner is not refused, a
// general chat included.
func TestChatOfOnePerson_MayUseItsMachine(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := setupTestRepo(t)
	userID, now := uuid.NewString(), time.Now().UTC()
	generalID, err := rowreads.Of(repo).EnsureGeneralChatProject(ctx, userID, "")
	require.NoError(t, err)
	chat := &db.Chat{ID: uuid.NewString(), UserID: userID, ProjectID: generalID, GeneralChat: true, NoMachine: true, CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, chat))
	project, err := rowreads.Of(repo).GetProject(ctx, generalID)
	require.NoError(t, err)

	assert.NoError(t, chatMayUseMachine(ctx, chat, project))
}
