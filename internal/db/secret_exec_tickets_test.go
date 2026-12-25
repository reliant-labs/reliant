package db

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/stretchr/testify/require"
)

const secretExecOwner = "test-user"

// secretExecFixture is a chat owned by test-user with an approved tool-call
// approval and one of the owner's daemons, and the ticket that approval may mint.
func secretExecFixture(t *testing.T) (*TestDB, core.SecretExecTicket) {
	t.Helper()
	repo, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	chatID := seedChatForRun(t, repo, ctx, secretExecOwner)
	threadID := uuid.NewString()
	approvalID := uuid.NewString()
	daemonID := uuid.NewString()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := repo.ORM().Bun().NewRaw(q, args...).Exec(ctx)
		require.NoError(t, err)
	}
	exec(`INSERT INTO approvals (id, chat_id, approval_type, entity_id, status, title, created_at, resolved_at)
		VALUES (?, ?, 3, ?, 2, 'Run with secrets', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`, approvalID, chatID, uuid.NewString())
	exec(`INSERT INTO daemons (id, user_id) VALUES (?, ?)`, daemonID, secretExecOwner)
	return repo, core.SecretExecTicket{
		ID: uuid.NewString(), ApprovalID: approvalID, ChatID: chatID, ThreadID: threadID,
		OwnerUserID: secretExecOwner, DaemonID: daemonID,
		RefsSHA256: strings.Repeat("a", 64), ArgvSHA256: strings.Repeat("b", 64), ScriptSHA256: strings.Repeat("c", 64),
		RecipientPublicKey: strings.Repeat("A", 43) + "=", ExpiresAt: time.Now().UTC().Add(45 * time.Second),
	}
}

func TestSecretExecTicketSingleUse(t *testing.T) {
	repo, ticket := secretExecFixture(t)
	ctx := context.Background()
	issued, err := store.SecretExecTicketIssued(ctx, repo.ORM(), ticket.ApprovalID)
	require.NoError(t, err)
	require.False(t, issued)
	ok, err := store.CreateSecretExecTicket(ctx, repo.ORM(), ticket)
	require.NoError(t, err)
	require.True(t, ok)

	// A digest mismatch is refused and does not consume the ticket.
	got, err := store.RedeemSecretExecTicket(ctx, repo.ORM(), ticket.ID, strings.Repeat("d", 64), ticket.ArgvSHA256)
	require.NoError(t, err)
	require.Nil(t, got, "foreign refs digest")
	got, err = store.RedeemSecretExecTicket(ctx, repo.ORM(), ticket.ID, ticket.RefsSHA256, strings.Repeat("d", 64))
	require.NoError(t, err)
	require.Nil(t, got, "foreign argv digest")

	// Racing redeemers on another Repo: exactly one gets the authority.
	replica, err := orm.NewClientWithDB(repo.DB(), "postgres")
	require.NoError(t, err)
	var wg sync.WaitGroup
	var success atomic.Int32
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := store.RedeemSecretExecTicket(ctx, replica, ticket.ID, ticket.RefsSHA256, ticket.ArgvSHA256)
			require.NoError(t, err)
			if got != nil {
				success.Add(1)
				require.Equal(t, secretExecOwner, got.OwnerUserID)
				require.Equal(t, ticket.ApprovalID, got.ApprovalID)
				require.Equal(t, ticket.ChatID, got.ChatID)
				require.Equal(t, ticket.ThreadID, got.ThreadID)
				require.Equal(t, ticket.DaemonID, got.DaemonID)
				require.Equal(t, ticket.ScriptSHA256, got.ScriptSHA256)
				require.Equal(t, ticket.RecipientPublicKey, got.RecipientPublicKey)
				require.NotNil(t, got.RedeemedAt)
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 1, success.Load())

	// The approval is spent: no second ticket, even after redemption.
	issued, err = store.SecretExecTicketIssued(ctx, repo.ORM(), ticket.ApprovalID)
	require.NoError(t, err)
	require.True(t, issued)
	ticket.ID = uuid.NewString()
	ok, err = store.CreateSecretExecTicket(ctx, repo.ORM(), ticket)
	require.NoError(t, err)
	require.False(t, ok, "UNIQUE approval_id")
}

// Every authority the ticket stands for is checked again when it is
// redeemed: a ticket minted while valid is refused once any of it changes.
func TestSecretExecTicketRedeemRechecksAuthority(t *testing.T) {
	testkit.Slow(t, "a fresh pgtest database per case")
	for _, kind := range []string{"denied", "pending", "workflow-step", "decided-by-other", "engine-decision", "foreign-thread", "archived", "end-user-chat", "chat-owner-changed", "daemon-not-owners", "expired", "approver-is-the-owner"} {
		t.Run(kind, func(t *testing.T) {
			repo, ticket := secretExecFixture(t)
			ctx := context.Background()
			ok, err := store.CreateSecretExecTicket(ctx, repo.ORM(), ticket)
			require.NoError(t, err)
			require.True(t, ok)
			exec := func(q string, args ...any) {
				t.Helper()
				_, err := repo.ORM().Bun().NewRaw(q, args...).Exec(ctx)
				require.NoError(t, err)
			}
			switch kind {
			case "denied":
				exec("UPDATE approvals SET status=3 WHERE id=?", ticket.ApprovalID)
			case "pending":
				exec("UPDATE approvals SET status=1, resolved_at=NULL WHERE id=?", ticket.ApprovalID)
			case "workflow-step":
				exec("UPDATE approvals SET approval_type=2 WHERE id=?", ticket.ApprovalID)
			case "decided-by-other":
				exec("UPDATE approvals SET decided_by='someone-else' WHERE id=?", ticket.ApprovalID)
			case "engine-decision":
				exec(`UPDATE approvals SET metadata='{"engine_decision":{"end_user_id":"eu"}}' WHERE id=?`, ticket.ApprovalID)
			case "foreign-thread":
				threadOf(t, repo, ticket)
			case "archived":
				exec("UPDATE chats SET state=3 WHERE id=?", ticket.ChatID)
			case "end-user-chat":
				exec("INSERT INTO engine_end_users (id, org_id, external_id) VALUES ('eu', 'org-1', 'customer-eu')")
				exec("UPDATE chats SET end_user_id='eu' WHERE id=?", ticket.ChatID)
			case "chat-owner-changed":
				exec("UPDATE chats SET user_id='foreign' WHERE id=?", ticket.ChatID)
			case "daemon-not-owners":
				exec("UPDATE daemons SET user_id='foreign' WHERE id=?", ticket.DaemonID)
			case "expired":
				exec("UPDATE secret_exec_tickets SET created_at=CURRENT_TIMESTAMP-INTERVAL '1 minute', expires_at=CURRENT_TIMESTAMP-INTERVAL '1 second' WHERE id=?", ticket.ID)
			case "approver-is-the-owner":
				exec("UPDATE approvals SET decided_by=? WHERE id=?", secretExecOwner, ticket.ApprovalID)
			}
			got, err := store.RedeemSecretExecTicket(ctx, repo.ORM(), ticket.ID, ticket.RefsSHA256, ticket.ArgvSHA256)
			require.NoError(t, err)
			if kind == "approver-is-the-owner" {
				require.NotNil(t, got, "the owner recorded by name is the owner")
				return
			}
			require.Nil(t, got)
		})
	}
}

// The mint refuses what the redeem would, and a ticket that would outlive a
// minute or is already expired.
func TestSecretExecTicketMintRefusals(t *testing.T) {
	testkit.Slow(t, "a fresh pgtest database per case")
	for _, kind := range []string{"pending", "denied", "decided-by-other", "engine-decision", "archived", "foreign-daemon", "unknown-daemon", "wrong-owner", "wrong-chat", "expired", "too-long", "foreign-thread"} {
		t.Run(kind, func(t *testing.T) {
			repo, ticket := secretExecFixture(t)
			ctx := context.Background()
			exec := func(q string, args ...any) {
				t.Helper()
				_, err := repo.ORM().Bun().NewRaw(q, args...).Exec(ctx)
				require.NoError(t, err)
			}
			switch kind {
			case "pending":
				exec("UPDATE approvals SET status=1, resolved_at=NULL WHERE id=?", ticket.ApprovalID)
			case "denied":
				exec("UPDATE approvals SET status=3 WHERE id=?", ticket.ApprovalID)
			case "decided-by-other":
				exec("UPDATE approvals SET decided_by='someone-else' WHERE id=?", ticket.ApprovalID)
			case "engine-decision":
				exec(`UPDATE approvals SET metadata='{"engine_decision":{}}' WHERE id=?`, ticket.ApprovalID)
			case "archived":
				exec("UPDATE chats SET state=3 WHERE id=?", ticket.ChatID)
			case "foreign-daemon":
				exec("UPDATE daemons SET user_id='foreign' WHERE id=?", ticket.DaemonID)
			case "unknown-daemon":
				ticket.DaemonID = uuid.NewString()
			case "wrong-owner":
				ticket.OwnerUserID = "foreign"
			case "wrong-chat":
				ticket.ChatID = seedChatForRun(t, repo, ctx, secretExecOwner)
			case "expired":
				ticket.ExpiresAt = time.Now().Add(-time.Second)
			case "too-long":
				ticket.ExpiresAt = time.Now().Add(2 * time.Minute)
			case "foreign-thread":
				threadOf(t, repo, ticket)
			}
			ok, err := store.CreateSecretExecTicket(ctx, repo.ORM(), ticket)
			require.NoError(t, err)
			require.False(t, ok)
			issued, err := store.SecretExecTicketIssued(ctx, repo.ORM(), ticket.ApprovalID)
			require.NoError(t, err)
			require.False(t, issued, "a refused mint does not spend the approval")
		})
	}
}

// threadOf attributes the approval to a real thread other than the ticket's.
func threadOf(t *testing.T, repo *TestDB, ticket core.SecretExecTicket) {
	t.Helper()
	ctx := context.Background()
	other := uuid.NewString()
	_, err := repo.ORM().Bun().NewRaw(`INSERT INTO threads (id, chat_id, created_at, origin) VALUES (?, ?, CURRENT_TIMESTAMP, 'spawn')`, other, ticket.ChatID).Exec(ctx)
	require.NoError(t, err)
	_, err = repo.ORM().Bun().NewRaw(`UPDATE approvals SET thread_id=? WHERE id=?`, other, ticket.ApprovalID).Exec(ctx)
	require.NoError(t, err)
}
