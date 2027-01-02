// Copyright (c) 2025 Reliant Labs
package activities

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/projectpurge"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	wf "github.com/reliant-labs/reliant/internal/workflow"
)

// A run ends when its project is purged, whether it is working or paused, and
// its sub-agents with it.
func TestProjectPurgeEndsTheProjectsRuns(t *testing.T) {
	testkit.Slow(t, "runs a Temporal dev server")
	for _, paused := range []bool{false, true} {
		name := "working"
		if paused {
			name = "paused"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			r := newMsgRigFrom(t, twoSubagents, nil, msgTurn{text: "partial", hang: true}, msgTurn{text: "partial", hang: true})
			run := r.start()
			r.turnStarted(2)
			rows := rowreads.WithRepo(r.repo)
			if paused {
				r.signal(wf.SignalPause)
				r.waitText("partial")
				require.NoError(t, rows.UpdateWorkflowStatus(ctx, r.chat, db.Paused()))
			}
			chat, err := store.GetChatRow(ctx, r.repo.ORM(), r.chat)
			require.NoError(t, err)
			project, err := store.GetProject(ctx, r.repo.ORM(), chat.ProjectID)
			require.NoError(t, err)
			purges := projectpurge.New(projectpurge.Deps{DB: r.repo.ORM(), Runs: runs.New(runs.Deps{
				Repo: rows, Locks: locks.NewFromORM(r.repo.ORM()), Chats: rows, Resolver: questions.NewFromRepo(r.repo),
				Workflows: store.NewWorkflowExtStore(r.repo.ORM()), Questions: store.NewQuestionExtStore(r.repo.ORM()),
				Temporal: r.client, Pause: nil, Waits: nil,
			})})
			claim, err := purges.ClaimProjectPurgeNow(ctx, project.ID, project.Decision())
			require.NoError(t, err)

			_, err = purges.PurgeClaimedProject(ctx, claim)

			require.NoError(t, err)
			state, err := rtemporal.DescribeExecution(ctx, r.client, r.chat, run.GetRunID())
			require.NoError(t, err)
			require.Equal(t, enumspb.WORKFLOW_EXECUTION_STATUS_CANCELED, state.GetWorkflowExecutionInfo().GetStatus())
			for _, step := range state.GetPendingActivities() {
				// The run ends once one sub-agent has stopped. The notice that the
				// other's stream has ended may still be on its way then.
				if step.GetActivityType().GetName() == "EmitStreamFinalized" {
					continue
				}
				require.Equal(t, enumspb.PENDING_ACTIVITY_STATE_CANCEL_REQUESTED, step.GetState(), "a sub-agent's step that was still working is told to stop")
			}
			testkit.Eventually(t, "the last sub-agent's model call stops", func() bool {
				return r.turnCtx.Load().(context.Context).Err() != nil
			}, testkit.Within(30*time.Second))
			_, err = store.GetProject(ctx, r.repo.ORM(), project.ID)
			require.Error(t, err, "the project is gone")
		})
	}
}
