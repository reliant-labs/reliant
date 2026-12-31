// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	controlplanev1 "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// standingFixture is a chat of "owner" in project p1 of org-a whose owner
// wrote the latest message, under mode.
type standingFixture struct {
	chat     *db.Chat
	chatErr  error
	settings []*db.Setting
	setErr   error
	author   string
	stamped  bool
	turnErr  error
	// notLast: the owner's turn is unchecked, or something else prompted
	// the chat after it.
	notLast bool
	lastErr error
}

func newStandingFixture(mode automationpolicy.ApprovalMode) *standingFixture {
	org := "org-a"
	return &standingFixture{
		chat:     &db.Chat{ID: "chat", UserID: "owner", ProjectID: "p1", OrgID: &org},
		settings: []*db.Setting{{Key: automationpolicy.ApprovalSettingKey, Value: string(mode)}},
		stamped:  true,
	}
}

func (f *standingFixture) decide(ctx context.Context, tool string, unattended bool, preview tools.ActivationPreview) *core.StandingApproval {
	repo := &MockExecuteToolsStore{
		GetChatFunc: func(context.Context, string) (*db.Chat, error) { return f.chat, f.chatErr },
		ListSettingsByKeyFunc: func(_ context.Context, user, _ string) ([]*db.Setting, error) {
			if user != "owner" {
				return nil, errors.New("read someone else's setting: " + user)
			}
			return f.settings, f.setErr
		},
		LatestHumanTurnAuthorFunc: func(context.Context, string) (string, bool, error) { return f.author, f.stamped, f.turnErr },
		OwnerPromptedLastFunc:     func(context.Context, string) (bool, error) { return !f.notLast, f.lastErr },
	}
	a := NewAutomationApprovalActivity(tools.NewToolsFactory(nil)).WithExecutionStore(repo, nil, nil)
	// As Execute says of a chat nothing launched.
	ctx = authz.WithNoLaunch(ctx, "a test asks for the chat itself")
	return a.standingApproval(ctx, types.AutomationApprovalInput{ChatID: "chat", ToolName: tool, Unattended: unattended}, preview)
}

var skippableTools = []string{
	tools.ToolRunWithSecrets, tools.ToolCreateWorkflow, tools.ToolEditWorkflow, tools.ToolWriteWorkflow,
	tools.ToolSendGtmEmail, tools.ToolManageChange, tools.ToolDeleteTrigger,
}

// Each card in each of the four modes: only skip_all answers it, naming the
// setting and whose it is, and never the connection card.
func TestStandingApprovalByModeAndTool(t *testing.T) {
	for _, mode := range []automationpolicy.ApprovalMode{automationpolicy.ApprovalAlways, automationpolicy.ApprovalOnCapabilityChange, automationpolicy.ApprovalNever, automationpolicy.ApprovalSkipAll} {
		for _, tool := range append([]string{tools.ToolProposeConnection, tools.ToolCreateTriggerActivation}, skippableTools...) {
			t.Run(string(mode)+" "+tool, func(t *testing.T) {
				got := newStandingFixture(mode).decide(context.Background(), tool, false, tools.ActivationPreview{})
				if mode != automationpolicy.ApprovalSkipAll || tool == tools.ToolProposeConnection || tool == tools.ToolCreateTriggerActivation {
					require.Nil(t, got, "the card is shown")
					return
				}
				require.Equal(t, &core.StandingApproval{Setting: "automation.approvals", Value: "skip_all", UserID: "owner"}, got)
			})
		}
	}
}

// Under skip_all the card is still shown when nobody is there, when someone
// else (or nobody that can be told) wrote the latest message, when the call
// always asks, and when anything it depends on is stricter or unreadable.
func TestStandingApprovalStillShowsTheCard(t *testing.T) {
	down := errors.New("down")
	p2 := "p2"
	for name, tc := range map[string]struct {
		change     func(*standingFixture)
		preview    tools.ActivationPreview
		unattended bool
		approved   bool
	}{
		"control: the owner's turn":        {approved: true},
		"the owner's turn, by id":          {change: func(f *standingFixture) { f.author = "owner" }, approved: true},
		"acts in the same org and project": {preview: tools.ActivationPreview{Projects: []string{"p1"}, Orgs: []string{"org-a"}}, approved: true},
		"unattended":                       {unattended: true},
		"a member's turn":                  {change: func(f *standingFixture) { f.author = "dana" }},
		"no human turn recorded":           {change: func(f *standingFixture) { f.stamped = false }},
		"the turn cannot be read":          {change: func(f *standingFixture) { f.turnErr = down }},
		"a machine wrote after the owner":  {change: func(f *standingFixture) { f.notLast = true }},
		"what followed cannot be read":     {change: func(f *standingFixture) { f.lastErr = down }},
		"an end user's chat":               {change: func(f *standingFixture) { id := "eu"; f.chat.EndUserID = &id }},
		"a card that always asks":          {preview: tools.ActivationPreview{AlwaysAsk: true}},
		"the chat cannot be read":          {change: func(f *standingFixture) { f.chatErr = down }},
		"the setting cannot be read":       {change: func(f *standingFixture) { f.setErr = down }},
		"the chat has no org":              {change: func(f *standingFixture) { f.chat.OrgID = nil }},
		"what it acts on has no known org": {preview: tools.ActivationPreview{Orgs: []string{""}}},
		"it acts in a stricter project": {change: func(f *standingFixture) {
			f.settings = append(f.settings, &db.Setting{Key: automationpolicy.ApprovalSettingKey, ProjectID: &p2, Value: "never"})
		}, preview: tools.ActivationPreview{Projects: []string{p2}}},
	} {
		for _, tool := range skippableTools {
			t.Run(name+" "+tool, func(t *testing.T) {
				f := newStandingFixture(automationpolicy.ApprovalSkipAll)
				if tc.change != nil {
					tc.change(f)
				}
				require.Equal(t, tc.approved, f.decide(context.Background(), tool, tc.unattended, tc.preview) != nil)
			})
		}
	}
}

// orgFloors answers a floor per org.
type orgFloors map[string]controlplanev1.AutomationApprovalFloor

func (o orgFloors) ResolveOrgPolicy(_ context.Context, org string) (accesstokenclient.OrgPolicy, error) {
	return accesstokenclient.OrgPolicy{Version: 1, Policy: &controlplanev1.OrgPolicy{Approvals: &controlplanev1.ApprovalsPolicy{
		Mode: controlplanev1.OrgPolicyMode_ORG_POLICY_MODE_ENFORCE, AutomationFloor: o[org]}}}, nil
}

// An organization's floor raises skip_all: the chat's org, and the org of
// what the call acts on.
func TestStandingApprovalOrgFloor(t *testing.T) {
	prev := orgpolicy.EnforcementOf(orgpolicy.PointApprovals)
	orgpolicy.SetProcessEnforcement(orgpolicy.PointApprovals, orgpolicy.EnforcementEnforce)
	t.Cleanup(func() { orgpolicy.SetProcessEnforcement(orgpolicy.PointApprovals, prev) })
	always := controlplanev1.AutomationApprovalFloor_AUTOMATION_APPROVAL_FLOOR_ALWAYS
	onChange := controlplanev1.AutomationApprovalFloor_AUTOMATION_APPROVAL_FLOOR_ON_CAPABILITY_CHANGE
	for name, tc := range map[string]struct {
		floors   orgFloors
		approved bool
	}{
		"no floor":                         {orgFloors{}, true},
		"the chat's org asks always":       {orgFloors{"org-a": always}, false},
		"the chat's org asks on widening":  {orgFloors{"org-a": onChange}, false},
		"the other org asks":               {orgFloors{"org-b": onChange}, false},
		"an org the call does not concern": {orgFloors{"org-c": always}, true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := orgpolicy.WithResolver(context.Background(), orgpolicy.New(tc.floors))
			got := newStandingFixture(automationpolicy.ApprovalSkipAll).decide(ctx, tools.ToolRunWithSecrets, false, tools.ActivationPreview{Orgs: []string{"org-b"}})
			require.Equal(t, tc.approved, got != nil)
		})
	}
}

// A standing approval is a row like any approved card's: approved, decided
// by the owner, naming the setting. It asks nobody (the chat stays read, with
// no card on its feed), a retry returns the same row, and the secret-exec
// ticket, which the database mints only for an approval the chat's owner
// gave, accepts it once.
func TestApprovalCreateRecordsAStandingApproval(t *testing.T) {
	testkit.Slow(t, "records approvals in pgtest's Postgres")
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	projectID, chatID, daemonID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.CreateTestProject(ctx, projectID, "owner")
	h.CreateTestChat(ctx, chatID, projectID, "owner")
	h.CreateTestWorkflow(ctx, uuid.NewString(), chatID)
	require.NoError(t, rowreads.Of(h.Repo()).UpsertDaemon(ctx, &db.Daemon{ID: daemonID, UserID: "owner"}))

	act := NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo())))
	in := ApprovalCreateInput{
		ChatID: chatID, StepID: "execute_tools", Title: "Run a command with 1 stored secret?",
		ToolCallID: "call", ToolName: tools.ToolRunWithSecrets,
		SecretUse:        &core.SecretUse{Argv: []string{"x"}, DaemonID: daemonID},
		StandingApproval: &core.StandingApproval{Setting: "automation.approvals", Value: "skip_all", UserID: "owner"},
	}
	var out, again ApprovalCreateOutput
	require.NoError(t, h.ExecuteActivity(act.Execute, in, &out))
	require.True(t, out.AlreadyResolved, "the run waits for nobody")
	require.Equal(t, "approved", out.Status)
	require.Equal(t, "skip_all", out.ActionTaken)
	// A retry has the first attempt's activity id: a fresh environment numbers
	// its activities from the start again.
	retry := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	retry.RegisterActivity(act.Execute)
	val, err := retry.ExecuteActivity(act.Execute, in)
	require.NoError(t, err)
	require.NoError(t, val.Get(&again))
	require.Equal(t, out, again, "a retry finds the row it wrote")

	row, err := store.GetApproval(ctx, h.Repo().ORM(), out.ApprovalID)
	require.NoError(t, err)
	require.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), row.Status)
	require.Equal(t, "owner", *row.DecidedBy)
	require.Equal(t, "skip_all", *row.ActionTaken)
	require.NotNil(t, row.ResolvedAt)
	require.Equal(t, in.StandingApproval, row.StandingApproval())
	require.NotNil(t, row.SecretUse(), "what was approved is on record")

	pending, err := store.ListPendingApprovalsByChat(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)
	require.Empty(t, pending)
	chat, err := store.GetChat(ctx, h.Repo().ORM(), chatID)
	require.NoError(t, err)
	require.False(t, chat.Unread)
	var updates int
	require.NoError(t, h.DB().QueryRowContext(ctx, `SELECT count(*) FROM chat_updates WHERE chat_id = $1 AND entity_id = $2`, chatID, out.ApprovalID).Scan(&updates))
	require.Zero(t, updates, "no card reaches the chat")

	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	mint := func(owner string) bool {
		ok, err := store.CreateSecretExecTicket(ctx, h.Repo().ORM(), core.SecretExecTicket{
			ID: uuid.NewString(), ApprovalID: out.ApprovalID, ChatID: chatID, ThreadID: chatID, OwnerUserID: owner, DaemonID: daemonID,
			RefsSHA256: digest, ArgvSHA256: digest, RecipientPublicKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
			ExpiresAt: row.ResolvedAt.Add(50_000_000_000),
		})
		require.NoError(t, err)
		return ok
	}
	require.False(t, mint("dana"))
	require.True(t, mint("owner"))
	require.False(t, mint("owner"), "one approval, one use")
}

// Whose turn it is comes from the chat's stored messages: the owner's
// message allows the skip, a member's ends it until the owner writes again.
func TestOwnerPromptedReadsTheLatestTurn(t *testing.T) {
	testkit.Slow(t, "reads message authors from pgtest's Postgres")
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := authz.WithNoLaunch(context.Background(), "a test asks for the chat itself")
	projectID, chatID := uuid.NewString(), uuid.NewString()
	h.CreateTestProject(ctx, projectID, "owner")
	h.CreateTestChat(ctx, chatID, projectID, "owner")
	reads := rowreads.WithRepo(h.Repo())
	chat, err := reads.GetChat(ctx, chatID)
	require.NoError(t, err)
	say := func(author db.MessageAuthor) {
		_, err := messagewrite.Over(h.Repo()).SaveMessageToThread(db.WithMessageAuthor(ctx, author), chatID, chatID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "go", nil, nil, nil)
		require.NoError(t, err)
	}
	require.False(t, ownerPrompted(ctx, reads, chat), "nobody has written")
	say(db.MessageAuthor{})
	require.False(t, ownerPrompted(ctx, reads, chat), "an unattributed message is nobody's")
	say(db.MessageAuthor{Name: "Alex", OwnerVerified: true})
	require.True(t, ownerPrompted(ctx, reads, chat))
	say(db.MessageAuthor{UserID: "dana", Name: "Dana"})
	require.False(t, ownerPrompted(ctx, reads, chat), "a member's turn")
	say(db.MessageAuthor{Name: "Alex", OwnerVerified: true})
	require.True(t, ownerPrompted(ctx, reads, chat))
	say(db.MessageAuthor{})
	require.False(t, ownerPrompted(ctx, reads, chat), "an unattributed message after the owner's is not the owner's turn")
	say(db.MessageAuthor{Name: "Alex", OwnerVerified: true})
	require.True(t, ownerPrompted(ctx, reads, chat), "the owner wrote again")
	say(db.MessageAuthor{Name: "Alex"})
	require.False(t, ownerPrompted(ctx, reads, chat), "an older API server puts the owner's name on a machine's send too")
}
