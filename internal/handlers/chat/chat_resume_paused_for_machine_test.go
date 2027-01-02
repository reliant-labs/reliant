// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
)

// countingPause records resumes and, like PauseService, marks the run running.
type countingPause struct {
	resetPause
	resumeErr error
	rmu       sync.Mutex
	resumes   int
}

func (p *countingPause) ResumeWorkflow(ctx context.Context, workflowID, _ string, _ map[string]interface{}) error {
	if p.resumeErr != nil {
		return p.resumeErr
	}
	p.rmu.Lock()
	p.resumes++
	p.rmu.Unlock()
	return rowreads.StatusesOf(p.repo).UpdateWorkflowStatus(ctx, workflowID, db.Active())
}

func (p *countingPause) resumeCount() int {
	p.rmu.Lock()
	defer p.rmu.Unlock()
	return p.resumes
}

type pausedFixture struct {
	continueFixture
	pause *countingPause
}

// newPausedFixture is a chat whose root run is PAUSED in the database and
// parked in Temporal.
func newPausedFixture(t *testing.T) pausedFixture {
	t.Helper()
	f := newContinueFixture(t, true)
	require.NoError(t, rowreads.StatusesOf(f.repo).UpdateWorkflowStatus(f.ctx, f.chatID, db.Paused()))
	pause := &countingPause{resetPause: resetPause{repo: f.repo, replays: true}}
	f.temporal.status = 1 // RUNNING
	f.svc = &Service{deps: Deps{Writer: messagewrite.Over(f.repo), Repo: catalogpintest.Repo(t, f.repo), Projects: projectaccesstest.For(f.repo), Workflows: store.NewWorkflowExtStore(f.repo.ORM()), Worktrees: store.NewWorktreeExtStore(f.repo.ORM()), ProjectRows: store.NewProjectExtStore(f.repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(f.repo.ORM()), Questions: store.NewQuestionExtStore(f.repo.ORM()), Spawns: store.NewToolCallExtStore(f.repo.ORM()), Selections: store.NewChatSelectionExtStore(f.repo.ORM()), Messages: store.NewMessageExtStore(f.repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(f.repo.ORM()), Senders: store.NewThreadExtStore(f.repo.ORM()), Temporal: f.temporal, Mailbox: agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(f.repo.ORM()), Announcer: chatupdates.Over(f.repo)}), AgentMessages: store.NewAgentMessageExtStore(f.repo.ORM())}, runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(f.repo), Locks: locks.NewFromORM(f.repo.ORM()), Resolver: questions.NewFromRepo(f.repo), Chats: store.NewChatsWithActivityExtStore(f.repo.ORM()), Workflows: store.NewWorkflowExtStore(f.repo.ORM()), Questions: store.NewQuestionExtStore(f.repo.ORM()), Temporal: f.temporal, Pause: pause})}
	return pausedFixture{continueFixture: f, pause: pause}
}

func (f pausedFixture) markBreakerPause(t *testing.T) {
	t.Helper()
	changed, err := store.SetChatPausedForMachine(f.ctx, f.repo.ORM(), f.chatID, true)
	require.NoError(t, err)
	require.True(t, changed)
}

func (f pausedFixture) isMarked(t *testing.T) bool {
	t.Helper()
	paused, err := store.ListChatsPausedForMachine(f.ctx, f.repo.ORM(), "", 100)
	require.NoError(t, err)
	for _, c := range paused {
		if c.ChatID == f.chatID {
			return true
		}
	}
	return false
}

func (f pausedFixture) systemNotes(t *testing.T) int {
	t.Helper()
	return f.systemNotesSaying(t, machineBackNote)
}

func (f pausedFixture) systemNotesSaying(t *testing.T, text string) int {
	t.Helper()
	n := 0
	msgs, err := rowreads.Of(f.repo).ListMessages(f.ctx, f.chatID, db.MessageListOptions{})
	require.NoError(t, err)
	for _, m := range msgs {
		if m.Role != reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM {
			continue
		}
		blocks, err := rowreads.Of(f.repo).ListContentBlocks(f.ctx, m.ID)
		require.NoError(t, err)
		for _, b := range blocks {
			if b.Content != nil && *b.Content == text {
				n++
			}
		}
	}
	return n
}

// A chat the breaker paused is resumed when its machine is back, and the agent
// is told. However many deliverers race for it, it resumes once.
func TestResumePausedForMachine_ResumesOnceAndTellsTheAgent(t *testing.T) {
	t.Parallel()

	f := newPausedFixture(t)
	f.markBreakerPause(t)

	var wg sync.WaitGroup
	var mu sync.Mutex
	resumed := 0
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := f.svc.ResumePausedForMachine(f.ctx, f.chatID)
			assert.NoError(t, err)
			if ok {
				mu.Lock()
				resumed++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	assert.Equal(t, 1, resumed)
	assert.Equal(t, 1, f.pause.resumeCount())
	assert.Equal(t, 1, f.systemNotes(t), "the agent is told once that its machine is back")
	assert.False(t, f.isMarked(t))
}

func TestResumePausedForMachine_NoticeWriteFailureDoesNotPreventResume(t *testing.T) {
	t.Parallel()
	f := newPausedFixture(t)
	f.markBreakerPause(t)
	called := false
	f.svc.deps.Writer = &MockMessageWriter{SaveMessageToThreadFunc: func(ctx context.Context, chatID, thread string, role int32, content string, workflowID *string, attachments []string, style *int32) (*core.Message, error) {
		called = true
		assert.Equal(t, f.ctx, ctx)
		assert.Equal(t, f.chatID, chatID)
		assert.Equal(t, f.chatID, thread)
		assert.Equal(t, int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), role)
		assert.Equal(t, machineBackNote, content)
		require.NotNil(t, workflowID)
		assert.Equal(t, f.chatID, *workflowID)
		assert.Nil(t, attachments)
		require.NotNil(t, style)
		assert.Equal(t, int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN), *style)
		assert.Zero(t, f.pause.resumeCount(), "notice precedes resume")
		return nil, errors.New("write failed")
	}}
	ok, err := f.svc.ResumePausedForMachine(f.ctx, f.chatID)
	require.NoError(t, err)
	assert.True(t, ok)
	assert.True(t, called)
	assert.Equal(t, 1, f.pause.resumeCount())
}

// A chat the user paused carries no mark: a machine connecting leaves it alone.
func TestResumePausedForMachine_UserPausedChatStaysPaused(t *testing.T) {
	t.Parallel()

	f := newPausedFixture(t)

	ok, err := f.svc.ResumePausedForMachine(f.ctx, f.chatID)

	require.NoError(t, err)
	assert.False(t, ok)
	assert.Zero(t, f.pause.resumeCount())
	assert.Zero(t, f.systemNotes(t))
	wf, err := store.LoadWorkflow(f.ctx, f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	assert.Equal(t, db.Paused(), wf.Status)
}

// The user retried before the machine came back: the run is no longer paused,
// so a stale mark is dropped and nothing is resumed.
func TestResumePausedForMachine_AlreadyResumedByTheUserDropsTheMark(t *testing.T) {
	t.Parallel()

	f := newPausedFixture(t)
	f.markBreakerPause(t)
	require.NoError(t, rowreads.StatusesOf(f.repo).UpdateWorkflowStatus(f.ctx, f.chatID, db.Active()))

	ok, err := f.svc.ResumePausedForMachine(f.ctx, f.chatID)

	require.NoError(t, err)
	assert.False(t, ok)
	assert.Zero(t, f.pause.resumeCount())
	assert.False(t, f.isMarked(t))
}

// A resume that fails leaves the chat marked, so the next connect or the sweep
// tries again rather than stranding it.
func TestResumePausedForMachine_FailedResumeKeepsTheMark(t *testing.T) {
	t.Parallel()

	f := newPausedFixture(t)
	f.markBreakerPause(t)
	f.pause.resumeErr = errors.New("temporal unavailable")

	ok, err := f.svc.ResumePausedForMachine(f.ctx, f.chatID)

	require.Error(t, err)
	assert.False(t, ok)
	assert.True(t, f.isMarked(t))
}

// A chat whose owner doesn't own its project stays paused. It is not marked
// again for the next connect to try, and it is told why, once.
func TestResumePausedForMachine_NotInAProjectOfAnotherPerson(t *testing.T) {
	t.Parallel()
	f := newPausedFixture(t)
	f.markBreakerPause(t)
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE projects SET user_id = 'u-other' WHERE id = (SELECT project_id FROM chats WHERE id = ?)`, f.chatID).Exec(f.ctx)
	require.NoError(t, err)

	for range 2 {
		ok, err := f.svc.ResumePausedForMachine(f.ctx, f.chatID)
		require.NoError(t, err)
		assert.False(t, ok)
	}

	assert.False(t, f.isMarked(t))
	assert.Zero(t, f.pause.resumeCount())
	assert.Zero(t, f.systemNotes(t), "the agent is not told its machine is back")
	assert.Equal(t, 1, f.systemNotesSaying(t, authz.ErrChatNotProjectOwners.Error()))
}
