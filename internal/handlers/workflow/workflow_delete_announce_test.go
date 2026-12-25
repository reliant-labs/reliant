package workflow

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// undeletableDrafts refuses to delete a workflow, after its automations went.
type undeletableDrafts struct{ Drafts }

func (undeletableDrafts) DeleteWorkflowDraftBySlug(context.Context, string, string) error {
	return errors.New("db down")
}

func inboxAnnouncements(t *testing.T, repo *db.TestDB, user string) int {
	t.Helper()
	updates, err := store.UserUpdatesSince(context.Background(), repo.ORM(), user, 0, 1000)
	require.NoError(t, err)
	n := 0
	for _, u := range updates {
		if u.EntityID == string(core.RefetchInbox) {
			n++
		}
	}
	return n
}

// Deleting a workflow deletes its automations in one transaction: their owner
// is told once, after it commits, and not at all when the workflow's own
// delete fails.
func TestDeleteWorkflow_TellsTheInboxOnceItCommits(t *testing.T) {
	ctx, repo, base, projectID := saveTestSetup(t)
	const user = "test-user"
	created, err := base.CreateWorkflowDraft(ctx, connect.NewRequest(&reliantv1.CreateWorkflowDraftRequest{ProjectId: projectID, Title: "Pr review"}))
	require.NoError(t, err)
	var ids []string
	for _, name := range []string{"one", "two"} {
		now := time.Now().UTC()
		tr := &core.Trigger{ID: uuid.NewString(), UserID: user, ProjectID: projectID, Name: name, Kind: core.TriggerKindSchedule, Enabled: true,
			Workflow: created.Msg.Slug, Config: []byte(`{"cron":["0 9 * * *"],"timezone":"UTC"}`), CreatedAt: now, UpdatedAt: now}
		require.NoError(t, triggertest.Create(ctx, repo, tr))
		ids = append(ids, tr.ID)
	}
	deps := base.deps
	deps.Triggers = triggers.NewOwnerTriggers(repo, repo.UpdatePublisher())
	drafts := workflowdraftstest.New(t, repo)
	remove := func(d Drafts) error {
		deps.Drafts = d
		_, err := NewTestWorkflow(t, WithWorkflowDeps(deps)).DeleteWorkflow(ctx, connect.NewRequest(&reliantv1.DeleteWorkflowRequest{ProjectId: projectID, Name: created.Msg.Slug}))
		return err
	}
	before := inboxAnnouncements(t, repo, user)

	require.Error(t, remove(undeletableDrafts{drafts}))
	require.Equal(t, before, inboxAnnouncements(t, repo, user), "rolled back: nothing announced")
	for _, id := range ids {
		_, err := store.GetTrigger(ctx, repo.ORM(), id)
		require.NoError(t, err, "rolled back: the automation is still there")
	}

	require.NoError(t, remove(drafts))
	for _, id := range ids {
		_, err := store.GetTrigger(ctx, repo.ORM(), id)
		require.ErrorIs(t, err, core.ErrTriggerNotFound)
	}
	require.Equal(t, before+1, inboxAnnouncements(t, repo, user), "once for both automations")
}
