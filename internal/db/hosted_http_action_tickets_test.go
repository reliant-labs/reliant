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
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/stretchr/testify/require"
)

func ticketFixture(t *testing.T) (*TestDB, core.HostedHTTPActionTicket) {
	t.Helper()
	repo, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	chatID := seedChatForRun(t, repo, ctx, "test-user")
	runID := uuid.NewString()
	owner := "test-user"
	require.NoError(t, workflowWrites(repo).CreateWorkflow(ctx, &Workflow{ID: runID, ChatID: chatID, WorkflowName: "trader-bot", Thread: runID, Status: Active(), CreatedAt: time.Now(), OwnerUserID: &owner}))
	return repo, core.HostedHTTPActionTicket{ID: uuid.NewString(), WorkflowID: runID, TemporalRunID: uuid.NewString(), ActivityID: "scheduled-action-42", NodeID: "fixed-http-node", GrantID: "approved-grant", RequestSHA256: strings.Repeat("a", 64), ExpiresAt: time.Now().UTC().Add(45 * time.Second)}
}

func TestHostedHTTPActionTicketDurableSingleUse(t *testing.T) {
	repo, ticket := ticketFixture(t)
	ctx := context.Background()
	ok, err := store.CreateHostedHTTPActionTicket(ctx, repo.ORM(), ticket)
	require.NoError(t, err)
	require.True(t, ok)
	// Foreign grant/digest denials cannot burn the legitimate claim.
	got, err := store.RedeemHostedHTTPActionTicket(ctx, repo.ORM(), ticket.ID, "foreign", ticket.RequestSHA256)
	require.NoError(t, err)
	require.Nil(t, got)
	got, err = store.RedeemHostedHTTPActionTicket(ctx, repo.ORM(), ticket.ID, ticket.GrantID, strings.Repeat("b", 64))
	require.NoError(t, err)
	require.Nil(t, got)
	// A different Repo (API replica) sees the same durable ticket. Every racer
	// hits the actual conditional UPDATE; exactly one receives authority.
	replica, err := orm.NewClientWithDB(repo.DB(), "postgres")
	require.NoError(t, err)
	var wg sync.WaitGroup
	var success atomic.Int32
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := store.RedeemHostedHTTPActionTicket(ctx, replica, ticket.ID, ticket.GrantID, ticket.RequestSHA256)
			require.NoError(t, err)
			if got != nil {
				success.Add(1)
				require.Equal(t, "test-user", got.OwnerUserID)
				require.Equal(t, "test-project", got.ProjectID)
				require.Equal(t, "trader-bot", got.WorkflowName)
				require.Equal(t, ticket.NodeID, got.NodeID)
				require.NotNil(t, got.RedeemedAt)
			}
		}()
	}
	wg.Wait()
	require.EqualValues(t, 1, success.Load())
	// A Temporal retry must not mint again even after consumption.
	ticket.ID = uuid.NewString()
	ok, err = store.CreateHostedHTTPActionTicket(ctx, repo.ORM(), ticket)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestHostedHTTPActionTicketCurrentAuthority(t *testing.T) {
	for _, kind := range []string{"inactive-at-issue", "stopped-before-redeem", "owner-changed", "project-owner-changed", "name-changed", "expired", "expired-issue", "too-long", "legacy-owner"} {
		t.Run(kind, func(t *testing.T) {
			repo, ticket := ticketFixture(t)
			ctx := context.Background()
			switch kind {
			case "inactive-at-issue":
				_, err := repo.ORM().Bun().NewRaw("UPDATE workflows SET state=3 WHERE id=?", ticket.WorkflowID).Exec(ctx)
				require.NoError(t, err)
			case "expired-issue":
				ticket.ExpiresAt = time.Now().Add(-time.Second)
			case "too-long":
				ticket.ExpiresAt = time.Now().Add(2 * time.Minute)
			case "legacy-owner":
				_, err := repo.ORM().Bun().NewRaw("UPDATE workflows SET owner_user_id=NULL WHERE id=?", ticket.WorkflowID).Exec(ctx)
				require.NoError(t, err)
			}
			ok, err := store.CreateHostedHTTPActionTicket(ctx, repo.ORM(), ticket)
			require.NoError(t, err)
			if kind == "inactive-at-issue" || kind == "expired-issue" || kind == "too-long" || kind == "legacy-owner" {
				require.False(t, ok)
				return
			}
			require.True(t, ok)
			switch kind {
			case "stopped-before-redeem":
				_, err = repo.ORM().Bun().NewRaw("UPDATE workflows SET state=3 WHERE id=?", ticket.WorkflowID).Exec(ctx)
			case "owner-changed":
				_, err = repo.ORM().Bun().NewRaw("UPDATE workflows SET owner_user_id='foreign' WHERE id=?", ticket.WorkflowID).Exec(ctx)
			case "project-owner-changed":
				_, err = repo.ORM().Bun().NewRaw("UPDATE projects SET user_id='foreign' WHERE id='test-project'").Exec(ctx)
			case "name-changed":
				_, err = repo.ORM().Bun().NewRaw("UPDATE workflows SET workflow_name='other' WHERE id=?", ticket.WorkflowID).Exec(ctx)
			case "expired":
				_, err = repo.ORM().Bun().NewRaw("UPDATE hosted_http_action_tickets SET created_at=CURRENT_TIMESTAMP-INTERVAL '1 minute',expires_at=CURRENT_TIMESTAMP-INTERVAL '1 second' WHERE id=?", ticket.ID).Exec(ctx)
			}
			require.NoError(t, err)
			got, err := store.RedeemHostedHTTPActionTicket(ctx, repo.ORM(), ticket.ID, ticket.GrantID, ticket.RequestSHA256)
			require.NoError(t, err)
			require.Nil(t, got)
		})
	}
}

// The access-list path issues tickets with no grant id. The ticket still binds
// the digest, and a grant id offered at redemption does not match it.
func TestHostedHTTPActionTicketWithoutGrant(t *testing.T) {
	repo, ticket := ticketFixture(t)
	ticket.GrantID = ""
	ctx := context.Background()
	ok, err := store.CreateHostedHTTPActionTicket(ctx, repo.ORM(), ticket)
	require.NoError(t, err)
	require.True(t, ok)

	got, err := store.RedeemHostedHTTPActionTicket(ctx, repo.ORM(), ticket.ID, "approved-grant", ticket.RequestSHA256)
	require.NoError(t, err)
	require.Nil(t, got, "a grant id cannot redeem a grant-less ticket")
	got, err = store.RedeemHostedHTTPActionTicket(ctx, repo.ORM(), ticket.ID, "", strings.Repeat("b", 64))
	require.NoError(t, err)
	require.Nil(t, got, "a different request digest cannot redeem it")

	got, err = store.RedeemHostedHTTPActionTicket(ctx, repo.ORM(), ticket.ID, "", ticket.RequestSHA256)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, "test-user", got.OwnerUserID)
	require.Equal(t, "trader-bot", got.WorkflowName)
	require.Equal(t, ticket.NodeID, got.NodeID)
	require.Empty(t, got.GrantID)

	again, err := store.RedeemHostedHTTPActionTicket(ctx, repo.ORM(), ticket.ID, "", ticket.RequestSHA256)
	require.NoError(t, err)
	require.Nil(t, again, "one use")
}

// A run's definition provenance is its root's recorded source: a child run
// reads the root above it, a source recorded before shadowing was recorded
// says the shadow is unknown, and a run with no source says nothing.
func TestRunDefinitionProvenanceReadsTheRootsRecordedSource(t *testing.T) {
	repo, ticket := ticketFixture(t)
	ctx := context.Background()
	rootID := ticket.WorkflowID

	got, err := store.GetRunDefinitionProvenance(ctx, repo.ORM(), rootID)
	require.NoError(t, err)
	require.False(t, got.Recorded, "a run that recorded no source")

	got, err = store.GetRunDefinitionProvenance(ctx, repo.ORM(), uuid.NewString())
	require.NoError(t, err)
	require.False(t, got.Recorded, "an unknown run")

	record := func(src string) {
		t.Helper()
		_, err := repo.ORM().Bun().NewRaw(`UPDATE workflows SET workflow_source_json = ? WHERE id = ?`, src, rootID).Exec(ctx)
		require.NoError(t, err)
	}
	record(`{"kind":"machine","root":{"ref":"trader-bot","source":"project","shadowed":"your account workflow \"trader-bot\""}}`)
	got, err = store.GetRunDefinitionProvenance(ctx, repo.ORM(), rootID)
	require.NoError(t, err)
	require.Equal(t, &core.RunDefinitionProvenance{Recorded: true, Ref: "trader-bot", Source: "project", ShadowKnown: true, Shadowed: `your account workflow "trader-bot"`}, got)

	record(`{"kind":"machine","root":{"ref":"trader-bot","source":"project","shadowed":""}}`)
	got, err = store.GetRunDefinitionProvenance(ctx, repo.ORM(), rootID)
	require.NoError(t, err)
	require.Equal(t, &core.RunDefinitionProvenance{Recorded: true, Ref: "trader-bot", Source: "project", ShadowKnown: true}, got)

	record(`{"kind":"machine","root":{"ref":"trader-bot","source":"project"}}`)
	got, err = store.GetRunDefinitionProvenance(ctx, repo.ORM(), rootID)
	require.NoError(t, err)
	require.Equal(t, &core.RunDefinitionProvenance{Recorded: true, Ref: "trader-bot", Source: "project"}, got, "recorded before shadowing was: unknown, not empty")

	record(`not json`)
	got, err = store.GetRunDefinitionProvenance(ctx, repo.ORM(), rootID)
	require.NoError(t, err)
	require.False(t, got.Recorded, "an unreadable record is no record")

	// A workflow a run started reads the root above it.
	record(`{"kind":"machine","root":{"ref":"trader-bot","source":"project","shadowed":"the shadow"}}`)
	childID := uuid.NewString()
	owner := "test-user"
	require.NoError(t, workflowWrites(repo).CreateWorkflow(ctx, &Workflow{ID: childID, ParentID: &rootID, ChatID: chatIDOfRun(t, repo, rootID), WorkflowName: "child", Thread: childID, Status: Active(), CreatedAt: time.Now(), OwnerUserID: &owner}))
	got, err = store.GetRunDefinitionProvenance(ctx, repo.ORM(), childID)
	require.NoError(t, err)
	require.Equal(t, "the shadow", got.Shadowed)
}

func chatIDOfRun(t *testing.T, repo *TestDB, runID string) string {
	t.Helper()
	var chatID string
	require.NoError(t, repo.ORM().Bun().NewRaw(`SELECT chat_id FROM workflows WHERE id = ?`, runID).Scan(context.Background(), &chatID))
	return chatID
}

// shadowed_children is set-only: it can be set before the run records any
// source, it survives the root recording its source again (a continue-as-new
// successor), and the provenance reads it even when the root never recorded.
func TestShadowedChildrenIsSetOnlyAndSurvivesARootRecord(t *testing.T) {
	repo, ticket := ticketFixture(t)
	ctx := context.Background()
	runID := ticket.WorkflowID
	provenance := func() *core.RunDefinitionProvenance {
		t.Helper()
		got, err := store.GetRunDefinitionProvenance(ctx, repo.ORM(), runID)
		require.NoError(t, err)
		return got
	}

	require.Error(t, store.MarkWorkflowShadowedChildren(ctx, repo.ORM(), uuid.NewString()), "a run with no row cannot record it")

	require.NoError(t, store.MarkWorkflowShadowedChildren(ctx, repo.ORM(), runID))
	got := provenance()
	require.True(t, got.ShadowedChildren)
	require.False(t, got.Recorded, "no root source yet")

	root := RunWorkflowSource{Kind: RunSourceMachine, Root: RunRootDefinition{Ref: "trader-bot", Source: "user", Shadowed: new(string)}}
	changed, err := recordRunSource(ctx, repo, runID, root)
	require.NoError(t, err)
	require.True(t, changed)
	got = provenance()
	require.True(t, got.Recorded)
	require.True(t, got.ShadowedChildren, "recording the root keeps what a child load found")
	stored, err := readRunSource(ctx, repo, runID)
	require.NoError(t, err)
	require.Equal(t, "trader-bot", stored.Root.Ref)
	require.True(t, stored.ShadowedChildren)

	changed, err = recordRunSource(ctx, repo, runID, root)
	require.NoError(t, err)
	require.False(t, changed, "the same root again changes nothing")
	require.NoError(t, store.MarkWorkflowShadowedChildren(ctx, repo.ORM(), runID), "marking twice is fine")
	require.True(t, provenance().ShadowedChildren)

	_, err = recordRunSource(ctx, repo, runID, RunWorkflowSource{Kind: RunSourceUnion, Root: RunRootDefinition{Ref: "x", Source: "user"}})
	require.NoError(t, err)
	require.True(t, provenance().ShadowedChildren, "a root record never clears it")
}
