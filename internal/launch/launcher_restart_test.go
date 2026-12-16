// Copyright (c) 2025 Reliant Labs
package launch

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/store"
)

func threadTexts(t *testing.T, ctx context.Context, repo *db.Repo, chatID string) []string {
	t.Helper()
	rootThread := chatID
	messages, err := repo.ListMessages(ctx, chatID, db.MessageListOptions{Thread: &rootThread, Limit: 50})
	require.NoError(t, err)
	texts := make([]string, 0, len(messages))
	for _, message := range messages {
		texts = append(texts, messageText(t, ctx, repo, message.ID))
	}
	return texts
}

func chatStartSpec(t *testing.T, chatID, workflow, text string) (Event, Spec) {
	t.Helper()
	return Event{Kind: core.TriggerEventKindChatStart, DedupeKey: chatID}, Spec{
		OwnerUserID: launchTestUserID, ChatID: chatID, Workflow: workflow,
		Params: mockModelParams(t), Messages: userSeed(text),
	}
}

// M-A: the first start commits and then Temporal fails, leaving a recorded
// pending chat. The user's next send carries DIFFERENT content and a workflow
// switch. It is a new turn, not a retry: the message must land, the switch must
// apply, and the run must start as the rows say.
func TestLaunchPendingNewTurnAfterFailedStartAppliesMessageAndSwitch(t *testing.T) {
	repo, ctx, projectID, mainWorktreeID := launchFixture(t)
	starter := &fakeStarter{failRootStarts: 1}
	launcher, _ := newTestLauncher(t, rowreads.WithRepo(repo), starter)
	chatID := pendingBranch(t, repo, ctx, projectID, mainWorktreeID)

	ev, spec := chatStartSpec(t, chatID, "builtin://agent", "first")
	_, err := launcher.Launch(ctx, ev, spec)
	require.ErrorIs(t, err, ErrInternal, "the first start's Temporal call fails")

	ev, spec = chatStartSpec(t, chatID, "builtin://structured-agent", "second")
	result, err := launcher.Launch(ctx, ev, spec)
	require.NoError(t, err)
	assert.Equal(t, chatID, result.Chat.ID)

	assert.Equal(t, []string{"first", "second"}, threadTexts(t, ctx, repo, chatID),
		"the second send's message must not be dropped")

	chat, err := store.GetChat(ctx, repo.ORM(), chatID)
	require.NoError(t, err)
	assert.Equal(t, "builtin://structured-agent", *chat.WorkflowName)
	root, err := store.LoadWorkflow(ctx, repo.ORM(), chatID)
	require.NoError(t, err)
	assert.Equal(t, "builtin://structured-agent", root.WorkflowName)

	started := starter.lastRootInput(t)
	assert.Equal(t, "builtin://structured-agent", started.WorkflowName,
		"the run must start as the workflow the chat row holds")
}

// A true retry (same content) after a failed start is idempotent: one event,
// one copy of the message, the run started from what was persisted.
func TestLaunchPendingTrueRetryIsIdempotent(t *testing.T) {
	repo, ctx, projectID, mainWorktreeID := launchFixture(t)
	starter := &fakeStarter{failRootStarts: 1}
	launcher, _ := newTestLauncher(t, rowreads.WithRepo(repo), starter)
	chatID := pendingBranch(t, repo, ctx, projectID, mainWorktreeID)

	ev, spec := chatStartSpec(t, chatID, "builtin://structured-agent", "only once")
	_, err := launcher.Launch(ctx, ev, spec)
	require.ErrorIs(t, err, ErrInternal)

	result, err := launcher.Launch(ctx, ev, spec)
	require.NoError(t, err)
	assert.Equal(t, []string{"only once"}, threadTexts(t, ctx, repo, chatID))
	assert.Equal(t, result.EventID, eventsFor(t, ctx, repo, chatID).ID)
	assert.Equal(t, "builtin://structured-agent", starter.lastRootInput(t).WorkflowName)

	root, err := store.LoadWorkflow(ctx, repo.ORM(), chatID)
	require.NoError(t, err)
	assert.Equal(t, db.Active(), root.Status)
}

// A scheduled fire retried after its trigger was edited must start the run it
// recorded, not one built from the edited definition: the rows say workflow A,
// so initialData must never be built for workflow B.
func TestLaunchScheduleRetryStartsFromPersistedWorkflow(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	starter := &fakeStarter{failRootStarts: 1}
	launcher, _ := newTestLauncher(t, rowreads.WithRepo(repo), starter)

	chatID := uuid.NewString()
	ev := Event{Kind: core.TriggerEventKindSchedule, DedupeKey: "fire-" + chatID}
	spec := Spec{
		OwnerUserID: launchTestUserID, ProjectID: projectID, NewChatID: chatID,
		Workflow: "builtin://agent", Params: mockModelParams(t), Messages: userSeed("scheduled"),
	}
	_, err := launcher.Launch(ctx, ev, spec)
	require.ErrorIs(t, err, ErrInternal)

	edited := spec
	edited.Workflow = "builtin://structured-agent"
	_, err = launcher.Launch(ctx, ev, edited)
	require.NoError(t, err)

	assert.Equal(t, "builtin://agent", starter.lastRootInput(t).WorkflowName)
	chat, err := store.GetChat(ctx, repo.ORM(), chatID)
	require.NoError(t, err)
	assert.Equal(t, "builtin://agent", *chat.WorkflowName)
	assert.Equal(t, []string{"scheduled"}, threadTexts(t, ctx, repo, chatID))
}

// Two tabs sending the same pending branch at once. Whatever the interleaving,
// every call that reports success has its message on the thread, a call that
// lost reports ErrNotPending, and the chat ends active with one root event.
func TestLaunchPendingConcurrentStartsDoNotLoseMessages(t *testing.T) {
	repo, ctx, projectID, mainWorktreeID := launchFixture(t)
	starter := &fakeStarter{}
	launcher, _ := newTestLauncher(t, rowreads.WithRepo(repo), starter)
	chatID := pendingBranch(t, repo, ctx, projectID, mainWorktreeID)

	texts := []string{"from tab one", "from tab two"}
	errs := make([]error, len(texts))
	var wg sync.WaitGroup
	for i, text := range texts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ev, spec := chatStartSpec(t, chatID, "builtin://agent", text)
			_, errs[i] = launcher.Launch(ctx, ev, spec)
		}()
	}
	wg.Wait()

	saved := threadTexts(t, ctx, repo, chatID)
	succeeded := 0
	for i, err := range errs {
		if err == nil {
			succeeded++
			assert.Contains(t, saved, texts[i], "a successful start must have its message saved")
			continue
		}
		assert.True(t, errors.Is(err, ErrNotPending) || errors.Is(err, ErrAlreadyLaunched),
			"the losing start must report it came too late, got %v", err)
	}
	require.GreaterOrEqual(t, succeeded, 1, "one of the two starts must win")

	root, err := store.LoadWorkflow(ctx, repo.ORM(), chatID)
	require.NoError(t, err)
	assert.Equal(t, db.Active(), root.Status)
	assert.NotNil(t, eventsFor(t, ctx, repo, chatID))
}

// failingLookups makes the named reads fail the way a database outage does,
// over a real *db.Repo.
type failingLookups struct {
	*db.Repo
	catalogreads.Catalog
	rowreads.Reads
	rowreads.Drafts
	failProject  bool
	failChat     bool
	failWorkflow bool
}

func (r *failingLookups) GetProjectWithUserCheck(ctx context.Context, id, userID string) (*db.Project, error) {
	if r.failProject {
		return nil, errors.New("connection reset by peer")
	}
	return projectaccesstest.For(r.Repo).GetProjectWithUserCheck(ctx, id, userID)
}

func (r *failingLookups) GetChat(ctx context.Context, id string) (*db.Chat, error) {
	if r.failChat {
		return nil, errors.New("connection reset by peer")
	}
	return store.GetChat(ctx, r.ORM(), id)
}

func (r *failingLookups) GetUsableWorkflowBySlug(ctx context.Context, userID, slug string) (*core.WorkflowDraft, error) {
	if r.failWorkflow {
		return nil, errors.New("connection reset by peer")
	}
	return r.Repo.GetUsableWorkflowBySlug(ctx, userID, slug)
}

// M1: a database error on a lookup is not "not found" and not "invalid": the
// fire path treats those as final and records the fire as lost.
func TestLaunchStoreFailuresStayRetryable(t *testing.T) {
	repo, ctx, projectID, mainWorktreeID := launchFixture(t)

	cases := []struct {
		name  string
		repo  *failingLookups
		spec  func(t *testing.T) (Event, Spec)
		isNot []error
	}{
		{
			name: "project lookup on a new chat",
			repo: &failingLookups{Repo: repo, Catalog: catalogreads.Over(repo.ORM()), Reads: rowreads.Of(repo), Drafts: rowreads.DraftsOf(repo), failProject: true},
			spec: func(t *testing.T) (Event, Spec) {
				return Event{Kind: core.TriggerEventKindSchedule, DedupeKey: "k-" + uuid.NewString()}, Spec{
					OwnerUserID: launchTestUserID, ProjectID: projectID, Workflow: "builtin://agent",
					Params: mockModelParams(t), Messages: userSeed("hi"),
				}
			},
		},
		{
			name: "chat lookup on a pending start",
			repo: &failingLookups{Repo: repo, Catalog: catalogreads.Over(repo.ORM()), Reads: rowreads.Of(repo), Drafts: rowreads.DraftsOf(repo), failChat: true},
			spec: func(t *testing.T) (Event, Spec) {
				chatID := pendingBranch(t, repo, ctx, projectID, mainWorktreeID)
				return chatStartSpec(t, chatID, "builtin://agent", "hi")
			},
		},
		{
			name: "workflow draft lookup",
			repo: &failingLookups{Repo: repo, Catalog: catalogreads.Over(repo.ORM()), Reads: rowreads.Of(repo), Drafts: rowreads.DraftsOf(repo), failWorkflow: true},
			spec: func(t *testing.T) (Event, Spec) {
				return Event{Kind: core.TriggerEventKindSchedule, DedupeKey: "k-" + uuid.NewString()}, Spec{
					OwnerUserID: launchTestUserID, ProjectID: projectID, Workflow: "my-custom-workflow",
					Params: mockModelParams(t), Messages: userSeed("hi"),
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			starter := &fakeStarter{}
			launcher, _ := newTestLauncher(t, tc.repo, starter)
			ev, spec := tc.spec(t)
			_, err := launcher.Launch(ctx, ev, spec)
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrInternal, "a store failure is retryable")
			assert.NotErrorIs(t, err, ErrNotFound)
			var validation *ValidationError
			assert.False(t, errors.As(err, &validation), "a store failure is not a validation verdict")
			assert.Empty(t, starter.startedIDs())
		})
	}
}

// The other side of M1: a project that really is absent is final.
func TestLaunchMissingProjectIsNotFound(t *testing.T) {
	repo, ctx, _, _ := launchFixture(t)
	launcher, _ := newTestLauncher(t, rowreads.WithRepo(repo), &fakeStarter{})
	_, err := launcher.Launch(ctx, Event{Kind: core.TriggerEventKindSchedule, DedupeKey: "k-" + uuid.NewString()}, Spec{
		OwnerUserID: launchTestUserID, ProjectID: "no-such-project", Workflow: "builtin://agent",
		Params: mockModelParams(t), Messages: userSeed("hi"),
	})
	require.ErrorIs(t, err, ErrNotFound)
}

// A duplicate of an event whose run has ALREADY started is "already launched",
// not "use SendMessage". This forces the ordering the concurrent launch test
// only hits one run in ten: the winner has started Temporal before the loser
// reaches the existing chat. The loser targets the chat (Spec.ChatID) with the
// same (kind, dedupe key).
func TestLaunchDuplicateOfStartedEventIsAlreadyLaunched(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	starter := &fakeStarter{}
	launcher, _ := newTestLauncher(t, rowreads.WithRepo(repo), starter)

	chatID := uuid.NewString()
	ev := Event{Kind: core.TriggerEventKindSchedule, DedupeKey: "fire-" + chatID}
	spec := Spec{
		OwnerUserID: launchTestUserID, ProjectID: projectID, NewChatID: chatID,
		Workflow: "builtin://agent", Params: mockModelParams(t), Messages: userSeed("hello"),
	}
	_, err := launcher.Launch(ctx, ev, spec)
	require.NoError(t, err)
	root, err := store.LoadWorkflow(ctx, repo.ORM(), chatID)
	require.NoError(t, err)
	require.Equal(t, db.Active(), root.Status, "the winner has started")

	loser := spec
	loser.NewChatID = ""
	loser.ChatID = chatID
	loser.ProjectID = ""
	_, err = launcher.Launch(ctx, ev, loser)
	require.ErrorIs(t, err, ErrAlreadyLaunched)
	assert.NotErrorIs(t, err, ErrNotPending)
	assert.Len(t, starter.startedIDs(), 1, "the duplicate must not start Temporal again")
}

// A workflow that exists but is still a draft is a verdict, not a store
// failure: it must stay a final validation error that names the draft.
func TestLaunchDraftWorkflowStaysAValidationError(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	now := time.Now().UTC()
	require.NoError(t, workflowdraftstest.New(t, repo).CreateWorkflowDraft(ctx, &db.WorkflowDraft{
		ID: uuid.NewString(), UserID: launchTestUserID, Name: "still-draft", Slug: "still-draft",
		Definition: "name: still-draft\nentry: [echo]\nnodes:\n  - id: echo\n    type: run\n    command: \"echo hi\"\n",
		Status:     db.WorkflowDraftStatusDraft, CreatedAt: now, UpdatedAt: now, Version: 1,
	}))
	launcher, _ := newTestLauncher(t, rowreads.WithRepo(repo), &fakeStarter{})

	_, err := launcher.Launch(ctx, Event{Kind: core.TriggerEventKindSchedule, DedupeKey: "k-" + uuid.NewString()}, Spec{
		OwnerUserID: launchTestUserID, ProjectID: projectID, Workflow: "still-draft",
		Params: mockModelParams(t), Messages: userSeed("hi"),
	})
	var validation *ValidationError
	require.ErrorAs(t, err, &validation)
	assert.Contains(t, validation.Reason, "is a draft")
	assert.NotErrorIs(t, err, ErrInternal)
}

// A trigger's launch committed its chat and event against catalog snapshot
// A, then the Temporal start failed. A push lands, and the retry's caller
// resolves (and pins) the new catalog B. The recorded launch restarts on A:
// the event names A's definition, and the run must execute A.
func TestLaunchRetryRestartsOnTheRecordedCatalogPin(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	starter := &fakeStarter{failRootStarts: 1}
	launcher, _ := newTestLauncher(t, rowreads.WithRepo(repo), starter)
	pinA, err := repo.PinProjectCatalog(ctx, db.CatalogPinScope{ProjectID: projectID, UserID: launchTestUserID})
	require.NoError(t, err)

	chatID := uuid.NewString()
	ev := Event{
		Kind: core.TriggerEventKindSchedule, DedupeKey: "fire-" + chatID,
		Definition: &core.TriggerEventDefinition{Workflow: "builtin://agent", Source: "builtin", CatalogPin: pinA},
	}
	spec := Spec{
		OwnerUserID: launchTestUserID, ProjectID: projectID, NewChatID: chatID,
		Workflow: "builtin://agent", Params: mockModelParams(t), Messages: userSeed("scheduled"),
		CatalogPin: pinA,
	}
	_, err = launcher.Launch(ctx, ev, spec)
	require.ErrorIs(t, err, ErrInternal)

	retry := spec
	retry.CatalogPin = "b-" + pinA // what a retry resolving the live catalog after a push would pin
	_, err = launcher.Launch(ctx, ev, retry)
	require.NoError(t, err)
	root := starter.lastRootInput(t)
	require.NotNil(t, root.ExecContext)
	assert.Equal(t, pinA, root.ExecContext.CatalogPin, "the recorded launch restarts on the snapshot its event names")
}
