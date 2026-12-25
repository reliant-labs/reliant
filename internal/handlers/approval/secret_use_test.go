// Copyright (c) 2025 Reliant Labs
package approval

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

func testSecretUse() core.SecretUse {
	return core.SecretUse{
		Secrets:     []core.SecretUseRef{{EnvVar: "CLOUDFLARE_API_TOKEN", Project: "reliant", Environment: "prod", EnvironmentID: "env-1", Name: "CLOUDFLARE_API_TOKEN", Version: 7, Protected: true, OrgName: "Reliant"}},
		Argv:        []string{"scripts/downloads-cdn.sh", "--apply"},
		WorkingDir:  "/src/reliant",
		MachineName: "laptop", DaemonID: "daemon-1",
		ArgvSHA256: "argv-digest", ScriptSHA256: "files-digest",
		Files: []core.SecretUseFile{{ArgvIndex: 0, Path: "/src/reliant/scripts/downloads-cdn.sh", SHA256: "aaaa"}},
		Head:  "abc123", Dirty: true, Diff: "+x", DiffTruncated: true,
		Credentials: "none", Destinations: []string{"api.cloudflare.com"}, Reason: "apply the CDN rules",
	}
}

// secretUseCard raises a secret-use card in chatID, as ApprovalCreate
// records one.
func secretUseCard(t *testing.T, repo *db.TestDB, chatID string) *db.Approval {
	t.Helper()
	meta, err := json.Marshal(map[string]any{
		core.ApprovalMetadataSecretUse: testSecretUse(),
		"options": []map[string]any{
			{"value": "run_once", "label": "Run once", "denies": false},
			{"value": "deny", "label": "Deny", "denies": true},
		},
		"body_markdown": "**Run this command?**",
	})
	require.NoError(t, err)
	m := string(meta)
	a := &db.Approval{ID: uuid.NewString(), ChatID: chatID, ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL),
		EntityID: "wf:" + uuid.NewString(), Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title: "Run a command on laptop with 1 stored secret?", Metadata: &m, CreatedAt: time.Now().UTC()}
	require.NoError(t, approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).CreateApproval(context.Background(), a))
	return a
}

// A secret-use card is approved on its own: a batch with it leaves every
// card pending and says why; alone, Run once approves it.
func TestBatchApproveLeavesASecretUseCardPending(t *testing.T) {
	svc, repo := setupTestApprovalService(t)
	ctx := approvalTestCtx()
	chatID, workflowID := createApprovalTestData(t, repo)
	card := secretUseCard(t, repo, chatID)
	other := createTestApproval(t, repo, chatID, workflowID, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING))

	_, err := svc.BatchApprove(ctx, connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{card.ID}}))
	require.NoError(t, err, "a batch of one is the card on its own")
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, statusOf(t, repo, card.ID))

	card = secretUseCard(t, repo, chatID)
	resp, err := svc.BatchApprove(ctx, connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{card.ID, other}}))
	require.NoError(t, err, "the rest of the batch is approved")
	assert.Equal(t, int32(1), resp.Msg.GetApproved())
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, statusOf(t, repo, card.ID), "the secret-use card is left for its own decision")
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, statusOf(t, repo, other))

	another := secretUseCard(t, repo, chatID)
	_, err = svc.BatchApprove(ctx, connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{card.ID, another.ID}}))
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "%v", err)
	reason, _ := svcerr.ReasonOf(err)
	assert.Equal(t, ReasonSecretUseApprovedAlone, reason)
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, statusOf(t, repo, card.ID))
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, statusOf(t, repo, another.ID))

	runOnce := "run_once"
	_, err = svc.Approve(ctx, connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID, ActionTaken: &runOnce}))
	require.NoError(t, err)
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, statusOf(t, repo, card.ID))
}

// Only a person decides one: the CLI's or an agent's token is refused even
// for the chat's owner, and nothing changes.
func TestSecretUseCardRefusesATokenDecider(t *testing.T) {
	svc, repo := setupTestApprovalService(t)
	chatID, _ := createApprovalTestData(t, repo)
	card := secretUseCard(t, repo, chatID)
	tokenCtx := auth.WithCredential(context.WithValue(context.Background(), auth.UserIDContextKey, "test-user"), auth.CredentialAccessToken)
	_, err := svc.Approve(tokenCtx, connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "%v", err)
	assert.Equal(t, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, statusOf(t, repo, card.ID))
}

// The card reaches clients typed, with Run once / Deny and the body.
func TestListApprovalsCarriesTheSecretUse(t *testing.T) {
	svc, repo := setupTestApprovalService(t)
	chatID, _ := createApprovalTestData(t, repo)
	card := secretUseCard(t, repo, chatID)
	resp, err := svc.ListApprovalsByChat(approvalTestCtx(), connect.NewRequest(&reliantv1.ListApprovalsByChatRequest{ChatId: chatID}))
	require.NoError(t, err)
	var got *reliantv1.Approval
	for _, a := range resp.Msg.GetApprovals() {
		if a.GetId() == card.ID {
			got = a
		}
	}
	require.NotNil(t, got)
	u := got.GetSecretUse()
	require.NotNil(t, u)
	assert.Equal(t, []string{"scripts/downloads-cdn.sh", "--apply"}, u.GetArgv())
	assert.Equal(t, "daemon-1", u.GetDaemonId())
	assert.Equal(t, "files-digest", u.GetScriptSha256())
	assert.Equal(t, []string{"api.cloudflare.com"}, u.GetDeclaredDestinations())
	require.Len(t, u.GetSecrets(), 1)
	assert.Equal(t, uint32(7), u.GetSecrets()[0].GetVersion())
	assert.True(t, u.GetSecrets()[0].GetProtected())
	require.Len(t, u.GetFiles(), 1)
	assert.Equal(t, "aaaa", u.GetFiles()[0].GetSha256())
	require.Len(t, got.GetOptions(), 2)
	assert.True(t, got.GetOptions()[1].GetDenies())
	assert.Equal(t, "**Run this command?**", got.GetBodyMarkdown())
}
