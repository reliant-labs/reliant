// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/webhook"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/waits"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
	waitscanner "github.com/reliant-labs/reliant/internal/waits/scanner"
)

// mergedPullReader is GitHub as the wait's owner reads it: repository 42's
// pull request 1234, merged.
type mergedPullReader struct {
	mu    sync.Mutex
	reads int
}

func (r *mergedPullReader) GetPull(_ context.Context, owner string, repoID int64, n int, _ string) (conditions.Pull, conditions.Meta, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads++
	if owner != "test-user" || repoID != 42 || n != 1234 {
		return conditions.Pull{}, conditions.Meta{}, conditions.ErrNoAccess
	}
	return conditions.Pull{Number: n, State: "closed", Merged: true, MergeCommitSHA: "3f9c2ab"}, conditions.Meta{}, nil
}

func (r *mergedPullReader) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reads
}

func (*mergedPullReader) GetRepo(context.Context, string, string) (conditions.Repo, error) {
	return conditions.Repo{}, errors.New("unused")
}

func (*mergedPullReader) ListReviews(context.Context, string, int64, int, string) ([]conditions.Review, conditions.Meta, error) {
	return nil, conditions.Meta{}, errors.New("unused")
}

func (*mergedPullReader) ListCheckSuites(context.Context, string, int64, string, string) ([]conditions.CheckSuite, conditions.Meta, error) {
	return nil, conditions.Meta{}, errors.New("unused")
}

func (*mergedPullReader) MatchingRefs(context.Context, string, int64, string, string) ([]conditions.Ref, conditions.Meta, error) {
	return nil, conditions.Meta{}, errors.New("unused")
}

func (*mergedPullReader) Compare(context.Context, string, int64, string, string) (conditions.CompareStatus, error) {
	return "", errors.New("unused")
}

// scanDeliverer is the chat service as the scanner's Deliverer, as
// internal/app wires it.
type scanDeliverer struct{ svc *Service }

func (d scanDeliverer) DeliverWaitResult(ctx context.Context, waitID string) (bool, error) {
	got, err := d.svc.DeliverWaitResult(ctx, waitID)
	return got != WaitNothingOwed && got != WaitCancelledArchived, err
}

// The whole path of a wait after wait_for: a GitHub delivery about the
// waited-on repository reaches the inbox relay's hook and nudges the wait
// due; the next scan reads the pull request as the chat's owner, resolves
// the wait met and delivers its result into the SAME chat — a wait-result
// message on the thread that waited, and the run that reads it started.
// Before the event, the wait is not due and nothing reads GitHub.
func TestWaitIntegration_DeliveryNudgeScanResultInTheChat(t *testing.T) {
	t.Parallel()

	f := newWaitFixture(t, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	waitStore := store.NewWaitExtStore(f.repo.ORM())
	backstop := time.Now().Add(15 * time.Minute)
	w, created, err := store.InsertWait(f.ctx, f.repo.ORM(), &core.Wait{
		ID: "w_" + uuid.NewString(), OrgID: "org-1", UserID: "test-user", ChatID: f.chatID, ThreadID: f.threadID,
		ToolCallID: "call-" + uuid.NewString(), Title: "PR reliant-labs/reliant#1234 merged", Mode: core.WaitModeAny,
		Conditions:  json.RawMessage(`[{"githubPullRequest":{"repository":"reliant-labs/reliant","repositoryId":"42","number":1234,"until":"UNTIL_MERGED"}}]`),
		ResumeNote:  "Rebase #1240 onto main.",
		Deadline:    time.Now().Add(72 * time.Hour),
		State:       core.WaitOpen,
		NextCheckAt: &backstop,
	}, []core.WaitWatch{{Provider: "github", Resource: "42", Family: "pull_request"}})
	require.NoError(t, err)
	require.True(t, created)

	gh := &mergedPullReader{}
	scan := waitscanner.New(waitscanner.Deps{Store: waitStore, GitHub: gh, Deliverer: scanDeliverer{f.svc}})

	res, err := scan.Scan(f.ctx)
	require.NoError(t, err)
	assert.Equal(t, waitscanner.Result{}, res, "not due before the event")
	assert.Zero(t, gh.count())

	// The inbox relay hands the stored delivery's events to its consumers.
	relayHook := webhook.Consumers(webhook.WaitsConsumer(waits.NewConsumer(waitStore)))
	require.NoError(t, relayHook.ConsumeDelivery(f.ctx, "github", "delivery-1", time.Now(), []webhook.Event{
		{Type: "pull_request.closed", AccountKey: "98765", ResourceKey: "42"},
	}))

	res, err = scan.Scan(f.ctx)
	require.NoError(t, err)
	assert.Equal(t, waitscanner.Result{Checked: 1, Resolved: 1, Delivered: 1}, res)
	assert.Equal(t, 1, gh.count())

	rows := f.mailbox(t)
	require.Len(t, rows, 1, "the result is queued on the thread that waited, for the started run to read")
	assert.Equal(t, core.AgentMessageKindWaitResult, rows[0].Kind)
	assert.Equal(t, waitResultMessageID(w.ID), rows[0].ID)
	assert.Equal(t, f.threadID, rows[0].ToThreadID)
	assert.Contains(t, rows[0].Body, "Wait resolved: PR reliant-labs/reliant#1234 merged")
	assert.NotContains(t, rows[0].Body, "3f9c2ab", "the evidence is the envelope's")
	assert.Contains(t, rows[0].Body, "Your note: Rebase #1240 onto main.")
	require.Len(t, f.temporal.runsStarted(), 1, "the closed run is followed by the one that reads it")

	got := f.wait(t, w.ID)
	assert.Equal(t, core.WaitDelivered, got.State)
	assert.Equal(t, core.WaitOutcomeMet, got.Outcome)

	// A replayed delivery and another scan change nothing.
	require.NoError(t, relayHook.ConsumeDelivery(f.ctx, "github", "delivery-1", time.Now(), []webhook.Event{
		{Type: "pull_request.closed", AccountKey: "98765", ResourceKey: "42"},
	}))
	res, err = scan.Scan(f.ctx)
	require.NoError(t, err)
	assert.Equal(t, waitscanner.Result{}, res)
	assert.Len(t, f.temporal.runsStarted(), 1)
	assert.Len(t, f.mailbox(t), 1)
}
