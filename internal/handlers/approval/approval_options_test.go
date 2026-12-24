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
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolinput"
)

// secretState is vendor request state: it must never reach a client.
const secretState = "mcp1.deadbeef.SECRET-VENDOR-STATE"

// googleCard is Google's approval elicitation as the card shows it.
var googleCard = &toolinput.InputRequired{
	Source:       toolinput.SourceVendor,
	Integration:  "google_drive",
	Tool:         "google_drive__delete_file",
	Key:          "approval_choice",
	Title:        "Delete a file?",
	BodyMarkdown: "Delete **Q3 plan.docx** from your Drive?",
	Options: []toolinput.Option{
		{Value: "ALLOW_ONCE", Label: "Allow once", Description: "Only this call"},
		{Value: "ALLOW_TOOL_ALWAYS", Label: "Always allow"},
		{Value: "DENY_ONCE", Label: "Deny", Denies: true},
	},
	RequestState: secretState,
}

// createCardApproval stores a pending tool-call approval whose metadata is
// what the workflow writes for ir's card, beside the run keys and, to prove
// they are never read, the request state under the keys a careless writer
// might use.
func createCardApproval(t *testing.T, repo *db.TestDB, chatID, workflowID string, ir *toolinput.InputRequired) string {
	t.Helper()
	metadata := map[string]any{
		"workflow_id":   workflowID,
		"run_id":        "run-1",
		"request_state": secretState,
	}
	for k, v := range toolinput.ApprovalMetadata(ir) {
		metadata[k] = v
	}
	for k, v := range toolinput.Encode(ir) {
		metadata[k] = v
	}
	raw, err := json.Marshal(metadata)
	require.NoError(t, err)
	m := string(raw)
	id := uuid.New().String()
	require.NoError(t, approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).CreateApproval(context.Background(), &db.Approval{
		ID:                 id,
		ChatID:             chatID,
		ApprovalType:       int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL),
		EntityID:           "call-" + id,
		Status:             int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING),
		Title:              ir.Title,
		TemporalWorkflowID: workflowID,
		Metadata:           &m,
		CreatedAt:          time.Now().UTC(),
	}))
	return id
}

func requireInvalidActionTaken(t *testing.T, err error) {
	t.Helper()
	require.Error(t, err)
	ce := svcerr.ToConnect(err)
	assert.Equal(t, connect.CodeInvalidArgument, ce.Code(), "err = %v", err)
	assert.Equal(t, ReasonInvalidActionTaken, ce.Meta().Get(svcerr.ReasonHeader))
	assert.NotContains(t, ce.Message(), secretState)
}

func requireStatus(t *testing.T, repo *db.TestDB, id string, want reliantv1.ApprovalStatus, wantAction string) {
	t.Helper()
	a, err := store.GetApproval(context.Background(), repo.ORM(), id)
	require.NoError(t, err)
	assert.Equal(t, int32(want), a.Status)
	if wantAction == "" {
		assert.Nil(t, a.ActionTaken)
		return
	}
	require.NotNil(t, a.ActionTaken)
	assert.Equal(t, wantAction, *a.ActionTaken)
}

func strPtr(s string) *string { return &s }

// An approval names the thread that raised it, where the calls it asks about
// wait; one with none leaves it unset.
func TestApprovalToProto_Thread(t *testing.T) {
	assert.Equal(t, "th-agent", approvalToProto(&db.Approval{ThreadID: strPtr("th-agent")}).GetThreadId())
	assert.Nil(t, approvalToProto(&db.Approval{}).ThreadId)
}

// ListApprovalsByChat shows a card's options and markdown body, in order and
// with their direction, and never the request state stored beside them.
func TestListApprovalsByChat_CardOptionsAndBody(t *testing.T) {
	service, repo := setupTestApprovalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	cardID := createCardApproval(t, repo, chatID, workflowID, googleCard)
	plainID := createTestApproval(t, repo, chatID, workflowID, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING))

	resp, err := service.ListApprovalsByChat(approvalTestCtx(), connect.NewRequest(&reliantv1.ListApprovalsByChatRequest{ChatId: chatID}))
	require.NoError(t, err)

	byID := map[string]*reliantv1.Approval{}
	for _, a := range resp.Msg.Approvals {
		byID[a.Id] = a
	}
	card := byID[cardID]
	require.NotNil(t, card)
	require.Len(t, card.Options, 3)
	assert.Equal(t, "ALLOW_ONCE", card.Options[0].Value)
	assert.Equal(t, "Allow once", card.Options[0].Label)
	assert.Equal(t, "Only this call", card.Options[0].GetDescription())
	assert.False(t, card.Options[0].Denies)
	assert.Equal(t, "ALLOW_TOOL_ALWAYS", card.Options[1].Value)
	assert.Nil(t, card.Options[1].Description, "an empty description is unset")
	assert.Equal(t, "DENY_ONCE", card.Options[2].Value)
	assert.True(t, card.Options[2].Denies)
	assert.Equal(t, googleCard.BodyMarkdown, card.GetBodyMarkdown())
	assert.Equal(t, workflowID, card.GetWorkflowId(), "the run keys are still read")

	plain := byID[plainID]
	require.NotNil(t, plain)
	assert.Empty(t, plain.Options, "an approval from before options has none")
	assert.Nil(t, plain.BodyMarkdown)

	wire, err := protojson.Marshal(resp.Msg)
	require.NoError(t, err)
	assert.NotContains(t, string(wire), secretState)
	assert.NotContains(t, string(wire), "request_state")
	assert.NotContains(t, string(wire), "requestState")
}

// A Reliant confirmation whose summary cuts the call's arguments short
// carries them in full as call_arguments; a card without them has none.
func TestListApprovalsByChat_CardCallArguments(t *testing.T) {
	service, repo := setupTestApprovalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	full := "{\n  \"name\": \"Launch\"\n}"
	confirmID := createCardApproval(t, repo, chatID, workflowID, &toolinput.InputRequired{
		Source: toolinput.SourceReliant, Integration: "ads", Tool: "ads__create_campaign", Key: "confirm",
		Title: "Ads: Create campaign", BodyMarkdown: "cut … (truncated)", RequestState: secretState, Arguments: full,
	})
	googleID := createCardApproval(t, repo, chatID, workflowID, googleCard)

	resp, err := service.ListApprovalsByChat(approvalTestCtx(), connect.NewRequest(&reliantv1.ListApprovalsByChatRequest{ChatId: chatID}))
	require.NoError(t, err)
	byID := map[string]*reliantv1.Approval{}
	for _, a := range resp.Msg.Approvals {
		byID[a.Id] = a
	}
	require.NotNil(t, byID[confirmID])
	assert.Equal(t, full, byID[confirmID].GetCallArguments())
	require.NotNil(t, byID[googleID])
	assert.Nil(t, byID[googleID].CallArguments)
}

// Metadata that is not a card (malformed, or a card-shaped key of the wrong
// type) leaves plain approve/deny, and the RPC still answers.
func TestListApprovalsByChat_UnreadableCardIsPlain(t *testing.T) {
	service, repo := setupTestApprovalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	for _, m := range []string{`not json`, `{"options":"ALLOW_ONCE","workflow_id":"w"}`} {
		require.NoError(t, approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)).CreateApproval(context.Background(), &db.Approval{
			ID: uuid.New().String(), ChatID: chatID, Title: "t", TemporalWorkflowID: workflowID,
			ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL), EntityID: uuid.New().String(),
			Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), Metadata: &m, CreatedAt: time.Now().UTC(),
		}))
	}
	resp, err := service.ListApprovalsByChat(approvalTestCtx(), connect.NewRequest(&reliantv1.ListApprovalsByChatRequest{ChatId: chatID}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.Approvals, 2)
	for _, a := range resp.Msg.Approvals {
		assert.Empty(t, a.Options)
		assert.Nil(t, a.BodyMarkdown)
	}
}

// Approve and Deny take only an option's value, sent with the RPC its denies
// flag names; with no value, the old approve/deny still decides.
func TestApproveDeny_ActionTakenAgainstOptions(t *testing.T) {
	approved := reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED
	denied := reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED
	pending := reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING
	cases := []struct {
		name       string
		approve    bool
		action     *string
		wantErr    bool
		wantStatus reliantv1.ApprovalStatus
		wantAction string
	}{
		{"approve with an allow value", true, strPtr("ALLOW_ONCE"), false, approved, "ALLOW_ONCE"},
		{"approve with a later allow value", true, strPtr("ALLOW_TOOL_ALWAYS"), false, approved, "ALLOW_TOOL_ALWAYS"},
		{"deny with a deny value", false, strPtr("DENY_ONCE"), false, denied, "DENY_ONCE"},
		{"approve with a deny value is refused", true, strPtr("DENY_ONCE"), true, pending, ""},
		{"deny with an allow value is refused", false, strPtr("ALLOW_ONCE"), true, pending, ""},
		{"approve with an unknown value is refused", true, strPtr("ALLOW_FOREVER"), true, pending, ""},
		{"deny with an unknown value is refused", false, strPtr("Cancel"), true, pending, ""},
		{"value matching is exact", true, strPtr("allow_once"), true, pending, ""},
		{"approve with no value (an old client)", true, nil, false, approved, ""},
		{"approve with an empty value (an old client)", true, strPtr(""), false, approved, ""},
		{"deny with no value declines", false, nil, false, denied, ""},
	}
	// One chat holds every case's approval: each case decides only its own.
	service, repo := setupTestApprovalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := createCardApproval(t, repo, chatID, workflowID, googleCard)

			var err error
			if tc.approve {
				_, err = service.Approve(approvalTestCtx(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: id, ActionTaken: tc.action}))
			} else {
				_, err = service.Deny(approvalTestCtx(), connect.NewRequest(&reliantv1.DenyRequest{RequestId: id, ActionTaken: tc.action}))
			}
			if tc.wantErr {
				requireInvalidActionTaken(t, err)
			} else {
				require.NoError(t, err)
			}
			requireStatus(t, repo, id, tc.wantStatus, tc.wantAction)
		})
	}
}

// An approval without options keeps action_taken as the free-form button it
// always was.
func TestApprove_NoOptionsKeepsFreeFormActionTaken(t *testing.T) {
	service, repo := setupTestApprovalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	id := createTestApproval(t, repo, chatID, workflowID, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING))

	_, err := service.Approve(approvalTestCtx(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: id, ActionTaken: strPtr("Deploy Now")}))
	require.NoError(t, err)
	requireStatus(t, repo, id, reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, "Deploy Now")
}

// The refusal names the values the RPC takes; when none of the options is
// sent with it, it says to send no value.
func TestCheckActionTaken_Messages(t *testing.T) {
	m, err := json.Marshal(toolinput.ApprovalMetadata(googleCard))
	require.NoError(t, err)
	ms := string(m)
	a := &db.Approval{Metadata: &ms}

	ce := svcerr.ToConnect(checkActionTaken(a, true, "NOPE"))
	assert.Contains(t, ce.Message(), "(ALLOW_ONCE, ALLOW_TOOL_ALWAYS)")
	ce = svcerr.ToConnect(checkActionTaken(a, false, "NOPE"))
	assert.Contains(t, ce.Message(), "(DENY_ONCE)")
	ce = svcerr.ToConnect(checkActionTaken(a, true, "DENY_ONCE"))
	assert.Contains(t, ce.Message(), "send it with Deny")
	ce = svcerr.ToConnect(checkActionTaken(a, false, "ALLOW_ONCE"))
	assert.Contains(t, ce.Message(), "send it with Approve")

	allowOnly, err := json.Marshal(map[string]any{"options": []any{map[string]any{"value": "OK", "label": "OK"}}})
	require.NoError(t, err)
	as := string(allowOnly)
	ce = svcerr.ToConnect(checkActionTaken(&db.Approval{Metadata: &as}, false, "NOPE"))
	assert.Contains(t, ce.Message(), "send no action_taken")
}

// A batch checks its value against every pending approval before writing:
// one approval the value does not fit refuses the whole batch.
func TestBatch_ActionTakenAgainstOptions(t *testing.T) {
	twoOption := &toolinput.InputRequired{
		Title: "Confirm?",
		Options: []toolinput.Option{
			{Value: "ALLOW_ONCE", Label: "Allow"},
			{Value: "DENY_ONCE", Label: "Deny", Denies: true},
		},
	}
	// One chat holds every case's approvals: each case decides only its own.
	service, repo := setupTestApprovalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)

	t.Run("approve: a value every card offers", func(t *testing.T) {
		a := createCardApproval(t, repo, chatID, workflowID, googleCard)
		b := createCardApproval(t, repo, chatID, workflowID, twoOption)
		resp, err := service.BatchApprove(approvalTestCtx(), connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{a, b}, ActionTaken: strPtr("ALLOW_ONCE")}))
		require.NoError(t, err)
		assert.Equal(t, int32(2), resp.Msg.Approved)
		requireStatus(t, repo, a, reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, "ALLOW_ONCE")
		requireStatus(t, repo, b, reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED, "ALLOW_ONCE")
	})

	t.Run("approve: a value one card lacks refuses the batch", func(t *testing.T) {
		a := createCardApproval(t, repo, chatID, workflowID, googleCard)
		b := createCardApproval(t, repo, chatID, workflowID, twoOption)
		_, err := service.BatchApprove(approvalTestCtx(), connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{a, b}, ActionTaken: strPtr("ALLOW_TOOL_ALWAYS")}))
		requireInvalidActionTaken(t, err)
		requireStatus(t, repo, a, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, "")
		requireStatus(t, repo, b, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, "")
	})

	t.Run("approve: a deny value is refused", func(t *testing.T) {
		a := createCardApproval(t, repo, chatID, workflowID, googleCard)
		_, err := service.BatchApprove(approvalTestCtx(), connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{a}, ActionTaken: strPtr("DENY_ONCE")}))
		requireInvalidActionTaken(t, err)
		requireStatus(t, repo, a, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, "")
	})

	t.Run("approve: no value approves cards and plain approvals alike", func(t *testing.T) {
		a := createCardApproval(t, repo, chatID, workflowID, googleCard)
		b := createTestApproval(t, repo, chatID, workflowID, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING))
		resp, err := service.BatchApprove(approvalTestCtx(), connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{a, b}}))
		require.NoError(t, err)
		assert.Equal(t, int32(2), resp.Msg.Approved)
	})

	t.Run("deny: a deny value", func(t *testing.T) {
		a := createCardApproval(t, repo, chatID, workflowID, googleCard)
		b := createCardApproval(t, repo, chatID, workflowID, twoOption)
		resp, err := service.BatchDeny(approvalTestCtx(), connect.NewRequest(&reliantv1.BatchDenyRequest{RequestIds: []string{a, b}, ActionTaken: strPtr("DENY_ONCE")}))
		require.NoError(t, err)
		assert.Equal(t, int32(2), resp.Msg.Denied)
		requireStatus(t, repo, a, reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED, "DENY_ONCE")
	})

	t.Run("deny: an allow value is refused", func(t *testing.T) {
		a := createCardApproval(t, repo, chatID, workflowID, googleCard)
		_, err := service.BatchDeny(approvalTestCtx(), connect.NewRequest(&reliantv1.BatchDenyRequest{RequestIds: []string{a}, ActionTaken: strPtr("ALLOW_ONCE")}))
		requireInvalidActionTaken(t, err)
		requireStatus(t, repo, a, reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING, "")
	})
}

// An approval already decided is reported as such whatever value was sent:
// the value is checked only against an approval still waiting for one.
func TestApprove_DecidedCardSaysSoBeforeCheckingTheValue(t *testing.T) {
	service, repo := setupTestApprovalService(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	id := createCardApproval(t, repo, chatID, workflowID, googleCard)
	_, err := service.Deny(approvalTestCtx(), connect.NewRequest(&reliantv1.DenyRequest{RequestId: id, ActionTaken: strPtr("DENY_ONCE")}))
	require.NoError(t, err)

	_, err = service.Approve(approvalTestCtx(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: id, ActionTaken: strPtr("NOPE")}))
	assert.Contains(t, notActionableErr(t, err), "already denied")
}
