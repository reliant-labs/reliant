// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db"

	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The reconciler binds PendingApprovals to Repo.ORM() once, then reads with
// Repo.RunTx's callback context. The retained pool handle must join that
// transaction, not read the committed approval from a separate connection.
func TestPendingApprovalsJoinsRepositoryTransaction(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedChatThread(t, env, "chat-approval-tx", "thread-approval-tx")
	pending := store.NewApprovalExtStore(env.Repo.ORM())
	approval := &core.Approval{
		ID: "approval-tx", ChatID: "chat-approval-tx", EntityID: "event-tx",
		ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP),
		Status:       int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title:        "deploy?", CreatedAt: time.Now().UTC(),
	}
	if err := approvalwrite.NewFromRepo(env.Repo, db.ChatActivity(env.Repo)).CreateApproval(ctx, approval); err != nil {
		t.Fatal(err)
	}

	assertPending := func(ctx context.Context, want int) {
		t.Helper()
		rows, err := pending.ListPendingApprovalsByChat(ctx, approval.ChatID)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != want {
			t.Fatalf("pending approvals = %d, want %d", len(rows), want)
		}
		if want == 1 && rows[0].ID != approval.ID {
			t.Fatalf("pending approval = %s, want %s", rows[0].ID, approval.ID)
		}
	}
	assertPending(ctx, 1)
	rollback := errors.New("roll back approval resolution")
	err := env.Repo.RunTx(ctx, orm.Serializable, func(txCtx context.Context) error {
		if err := approvalwrite.NewFromRepo(env.Repo, db.ChatActivity(env.Repo)).UpdateApprovalStatus(txCtx, approval.ID,
			int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), nil, nil, nil); err != nil {
			return err
		}
		// Same injected store, two contexts: only the transaction sees its
		// uncommitted resolution. This fails if the store uses the pool.
		assertPending(txCtx, 0)
		assertPending(ctx, 1)
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("RunTx = %v, want rollback", err)
	}
	assertPending(ctx, 1)
}
