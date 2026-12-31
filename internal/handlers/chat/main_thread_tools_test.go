// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/waits"
)

// Two tools are for a chat's main agent only: wait_for, and a save that says
// the person confirmed it. The threads here are made the way the product makes
// them (StartChat, BranchChat, and the threads service call that creates a
// child's thread), because a thread's origin does not say which one is main: a
// started chat's root is recorded as a node's and a branched chat's as a fork.

// addThread creates a thread inside chatID, below its root.
func (e *branchContinueEnv) addThread(t *testing.T, chatID string, mutate func(*threads.CreateWorkflowWithThreadOpts)) string {
	t.Helper()
	id := uuid.NewString()
	opts := threads.CreateWorkflowWithThreadOpts{
		Workflow: &db.Workflow{
			ID: id, ParentID: &chatID, ChatID: chatID, WorkflowName: "builtin://agent",
			Thread: id, Status: db.Active(), CreatedAt: time.Now().UTC(),
		},
		ThreadID: id,
		ChatID:   chatID,
	}
	mutate(&opts)
	_, thread, _, err := e.svc.threads.CreateWorkflowWithThread(e.ctx, opts)
	require.NoError(t, err)
	return thread.ID
}

// confirmedPositioning is the GTM service as far as a confirmed save goes.
type confirmedPositioning struct {
	tools.GTMService
	saved []gtm.UpdatePositioningInput
}

func (*confirmedPositioning) GetPositioning(context.Context, gtm.Actor) (gtm.Positioning, error) {
	return gtm.Positioning{Revision: 1, PositioningMD: "a person's"}, nil
}

func (s *confirmedPositioning) UpdatePositioning(_ context.Context, _ gtm.Actor, in gtm.UpdatePositioningInput) (gtm.Positioning, error) {
	s.saved = append(s.saved, in)
	return gtm.Positioning{Revision: 2, PositioningMD: in.PositioningMD}, nil
}

func TestMainAgentToolsKnowTheChatsMainThread(t *testing.T) {
	e := newBranchContinueEnv(t)
	branch, err := e.svc.BranchChat(e.ctx, connect.NewRequest(&reliantv1.BranchChatRequest{
		ChatId: e.sourceID, MessageId: e.lastMessageID(t),
	}))
	require.NoError(t, err)
	branchID := branch.Msg.GetChat().GetId()

	spawn := func(o *threads.CreateWorkflowWithThreadOpts) {
		o.ParentThread, o.Origin = &o.ChatID, db.ThreadOriginSpawn
	}
	fork := func(o *threads.CreateWorkflowWithThreadOpts) { o.ForkFromThread = &o.ChatID }
	node := func(o *threads.CreateWorkflowWithThreadOpts) { o.ParentThread = &o.ChatID }

	reads := rowreads.WithRepo(e.repo)
	waitSvc, err := waits.New(waits.Deps{
		Store:   store.NewWaitExtStore(e.repo.ORM()),
		Chats:   store.NewChatsWithActivityExtStore(e.repo.ORM()),
		Threads: store.NewThreadExtStore(e.repo.ORM()),
		// A time condition reads no GitHub.
		GitHub: &waits.MockGitHubReader{},
	})
	require.NoError(t, err)

	for _, tc := range []struct {
		name, chatID, threadID string
		origin                 db.ThreadOrigin
		main                   bool
	}{
		{"a started chat", e.sourceID, e.sourceID, db.ThreadOriginNode, true},
		{"a branched chat", branchID, branchID, db.ThreadOriginFork, true},
		{"a sub-agent", e.sourceID, e.addThread(t, e.sourceID, spawn), db.ThreadOriginSpawn, false},
		{"a fork inside the chat", e.sourceID, e.addThread(t, e.sourceID, fork), db.ThreadOriginFork, false},
		{"a workflow node's thread", e.sourceID, e.addThread(t, e.sourceID, node), db.ThreadOriginNode, false},
		{"a sub-agent in a branched chat", branchID, e.addThread(t, branchID, spawn), db.ThreadOriginSpawn, false},
		{"another chat's main thread", branchID, e.sourceID, db.ThreadOriginNode, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			thread, err := reads.GetThread(e.ctx, tc.threadID)
			require.NoError(t, err)
			require.Equal(t, tc.origin, thread.Origin, "the origin the product records")

			_, waitErr := waitSvc.Create(e.ctx, waits.CreateInput{
				ChatID: tc.chatID, ThreadID: tc.threadID, ToolCallID: uuid.NewString(),
				Request: waits.Request{Conditions: []waits.Condition{{Kind: waits.KindTimeAfter, Duration: "2h"}}, Timeout: "1d"},
			})

			positioning := &confirmedPositioning{}
			save := tools.NewSaveGtmPositioningTool(reads, positioning)
			resp, err := save.Run(rctx.NewToolContext(e.ctx, tc.chatID, tc.threadID, nil, nil), tools.ToolCall{
				ID: "call-1", Name: save.Name(), Input: `{"expected_revision":1,"positioning_md":"new","confirmed_by_person":true}`,
			})
			require.NoError(t, err)

			if tc.main {
				require.NoError(t, waitErr)
				require.False(t, resp.IsError, resp.Content)
				require.Len(t, positioning.saved, 1)
				assert.True(t, positioning.saved[0].ConfirmedByPerson)
				return
			}
			require.Error(t, waitErr)
			assert.True(t, resp.IsError)
			assert.Contains(t, resp.Content, "a sub-agent cannot have heard their yes")
			assert.Empty(t, positioning.saved, "nothing was written")
		})
	}
}
