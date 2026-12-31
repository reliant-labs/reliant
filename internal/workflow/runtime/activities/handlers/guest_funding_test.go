// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/orgfunding"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// The call that answers a chat member is the owner's call: the same account,
// under the same order, lease and provider pick (control-plane
// docs/design/chat-collaboration.md §5.3). These run the activities over a
// real chat whose turns are stamped as the send paths stamp them.

var (
	chatOwnerAuthor = db.MessageAuthor{Name: "Alex"}
	chatGuestAuthor = db.MessageAuthor{UserID: "dana", Name: "Dana"}
)

// withScopedDrivers is withAvailableDrivers under the loader's scope rule
// these tests turn on: an org-funded-only scope holds no personal account and
// no seat (drivers personalCandidate).
func withScopedDrivers(t *testing.T, accts ...models.AccountConfig) {
	t.Helper()
	orig := lookupAvailableDrivers
	lookupAvailableDrivers = func(_ context.Context, scope drivers.Scope) (models.AvailableDrivers, error) {
		if !scope.OrgFundedOnly() {
			return tiered(accts...), nil
		}
		var org []models.AccountConfig
		for _, a := range accts {
			if a.Funding == models.FundingOrgKey || a.Funding == models.FundingOrgWallet {
				org = append(org, a)
			}
		}
		return tiered(org...), nil
	}
	t.Cleanup(func() { lookupAvailableDrivers = orig })
}

func myClaude(id string) models.AccountConfig {
	return personal(claudeAccount(id, id+"@me.com", 0))
}

func acmeSeat(id string) models.AccountConfig {
	a := claudeAccount(id, id+"@acme.com", 0)
	a.Tier, a.Funding, a.AttributedOrgID = models.TierFirst, models.FundingOrgSeat, fundOrg
	return a
}

// sharedChat is u1's chat in fundOrg that a member may write into, its calls
// made by the real activities over env's accounts.
type sharedChat struct {
	h        *IdempotencyTestHelper
	env      *fundingEnv
	chat     *db.Chat
	activity *CallLLMActivity
}

// newSharedChat opens the chat.
func newSharedChat(t *testing.T) *sharedChat {
	t.Helper()
	testkit.Slow(t, "runs the call activities over a chat in pgtest's Postgres")
	h := NewIdempotencyTestHelper(t)
	t.Cleanup(h.Cleanup)
	ctx := context.Background()
	now := time.Now().UTC()
	org := fundOrg
	project := h.CreateTestProject(ctx, "project-"+uuid.NewString(), "u1")
	chat := &db.Chat{ID: uuid.NewString(), ProjectID: project.ID, UserID: "u1", OrgID: &org, Title: "shared",
		CreatedAt: now, UpdatedAt: now, LastActive: now}
	require.NoError(t, rowreads.Of(h.Repo()).CreateChat(ctx, chat))
	env := newFundingEnv(t, "", "")
	c := &sharedChat{h: h, env: env, chat: chat,
		activity: NewCallLLMActivity(CallLLMDeps{Store: catalogpintest.Repo(t, h.Repo()), Mailbox: store.NewAgentMessageExtStore(h.Repo().ORM()),
			Threads:        threads.New(threads.Deps{Repo: rowreads.WithRepo(h.Repo()), Messages: store.NewMessageExtStore(h.Repo().ORM()), Senders: store.NewThreadExtStore(h.Repo().ORM())}),
			Spawns:         store.NewToolCallExtStore(h.Repo().ORM()),
			ConfigProvider: &staticConfigProvider{}, Triggers: NewTriggerReads(h.Repo().ORM()),
		}).WithAccountRouting(env.routing)}
	c.thread(t, chat.ID)
	return c
}

func (c *sharedChat) thread(t *testing.T, id string) {
	t.Helper()
	ctx := context.Background()
	c.h.CreateTestThread(ctx, c.chat.ID, id)
	_, err := store.InsertContextWindow(ctx, c.h.Repo().ORM(), &db.ContextWindow{ID: uuid.NewString(), ThreadID: id, CreatedAt: time.Now().UTC()})
	require.NoError(t, err)
}

// say saves a human turn into the chat's root thread, as author's send does.
func (c *sharedChat) say(t *testing.T, author db.MessageAuthor, text string) {
	t.Helper()
	ctx := db.WithMessageAuthor(context.Background(), author)
	_, err := messagewrite.Over(c.h.Repo()).SaveMessageToThread(ctx, c.chat.ID, c.chat.ID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), text, nil, nil, nil)
	require.NoError(t, err)
}

// launchByOrgOnlyTrigger records the chat as a scheduled fire of an org_only
// automation.
func (c *sharedChat) launchByOrgOnlyTrigger(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	config, err := json.Marshal(core.ScheduleConfig{Cron: []string{"0 9 * * 1-5"}, Timezone: "UTC", Overlap: core.ScheduleOverlapSkip})
	require.NoError(t, err)
	id, now := "trigger-"+uuid.NewString(), time.Now().UTC()
	require.NoError(t, triggertest.Create(ctx, c.h.Repo(), &core.Trigger{
		ID: id, UserID: c.chat.UserID, ProjectID: c.chat.ProjectID, OrgID: c.chat.OrgID, Name: "nightly", Kind: core.TriggerKindSchedule,
		Enabled: true, Workflow: "builtin://agent", Config: config, CreatedAt: now, UpdatedAt: now,
		UnattendedFunding: core.UnattendedFundingOrgOnly,
	}))
	created, err := rowreads.Of(c.h.Repo()).CreateTriggerEvent(ctx, &core.TriggerEvent{
		ID: uuid.NewString(), TriggerID: &id, UserID: c.chat.UserID, Kind: core.TriggerEventKindSchedule, DedupeKey: "fire-" + c.chat.ID,
		OccurredAt: now, Payload: map[string]any{}, Outcome: core.TriggerEventLaunched, ChatID: &c.chat.ID, CreatedAt: now,
	})
	require.NoError(t, err)
	require.True(t, created)
}

// outcome is what one call did: the account that served it, or why none did.
type callOutcome struct{ account, refused string }

func (c *sharedChat) call(t *testing.T, thread, model string, descendant bool) callOutcome {
	t.Helper()
	input := callLLMInput(c.chat.ID, thread, model)
	input.Runtime.Descendant = descendant
	var out CallLLMOutput
	if err := c.h.ExecuteActivity(c.activity.Execute, input, &out); err != nil {
		return callOutcome{refused: err.Error()}
	}
	return callOutcome{account: out.ProviderAccountId}
}

// compaction is the account a compaction of the root thread was served by.
func (c *sharedChat) compaction(t *testing.T, model string) callOutcome {
	t.Helper()
	a := newTestCompact(t, c.h, nil)
	a.requests.WithAccountRouting(c.env.routing)
	a.requests.triggers = NewTriggerReads(c.h.Repo().ORM())
	built := len(c.env.built)
	var got callOutcome
	runInActivity(t, c.h, func(ctx context.Context) error {
		history := []message.Message{{Role: message.User, Parts: []message.ContentPart{message.TextContent{Text: "hello"}}}}
		_, _, err := a.summarize(ctx, c.chat, c.chat.ID, RuntimeContext{ChatID: c.chat.ID, Thread: c.chat.ID},
			turnOn(&reliantv1.ModelSelector{Id: model}), history)
		if err != nil {
			got.refused = err.Error()
		}
		return nil
	})
	if len(c.env.built) > built {
		got.account = c.env.built[len(c.env.built)-1]
	}
	return got
}

func TestGuestTurn_UsesTheAccountTheOwnersTurnUses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		accts []models.AccountConfig
		model string
		setup func(c *sharedChat)
		want  string
	}{
		{
			name: "a personal account under personal_first", accts: []models.AccountConfig{acmeKey("acme-key"), myClaude("my-claude")},
			model: routeModel, want: "my-claude",
			setup: func(c *sharedChat) { c.env.store.chatOrder[c.chat.ID] = string(orgfunding.OrderPersonalFirst) },
		},
		{
			name: "a live personal-funding lease", accts: []models.AccountConfig{acmeKey("acme-key"), myCodex("my-codex")},
			model: "gpt-5.6-sol", want: "my-codex",
			setup: func(c *sharedChat) {
				until := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
				c.env.store.rows[c.chat.ID] = &core.PersonalFunding{ChatID: c.chat.ID, UserID: "u1", OrgID: fundOrg,
					State: core.PersonalFundingUsePersonal, Reason: core.PersonalFundingUnserved, Model: "gpt-5.6-sol", LeaseUntil: &until, Announced: true}
			},
		},
		{
			name: "a provider the owner picked", accts: []models.AccountConfig{acmeKey("acme-key"), myCodex("my-codex")},
			model: "gpt-5.6-sol", want: "my-codex",
			setup: func(c *sharedChat) {
				c.env.store.personPick = map[string][2]string{c.chat.ID: {fundOrg, "codex"}}
			},
		},
		{
			name: "the org's key", accts: []models.AccountConfig{acmeKey("acme-key"), myClaude("my-claude")},
			model: routeModel, want: "acme-key",
		},
		{
			name: "an org-paid seat", accts: []models.AccountConfig{acmeSeat("acme-seat"), myClaude("my-claude")},
			model: routeModel, want: "acme-seat",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withScopedDrivers(t, tc.accts...)
			c := newSharedChat(t)
			if tc.setup != nil {
				tc.setup(c)
			}
			sub := uuid.NewString()
			c.thread(t, sub)
			c.h.CreateTestUserMessage(context.Background(), c.chat.ID, sub)

			c.say(t, chatOwnerAuthor, "go ahead")
			ownerRoot := c.call(t, c.chat.ID, tc.model, false)
			ownerSub := c.call(t, sub, tc.model, true)
			ownerCompaction := c.compaction(t, tc.model)
			require.Equal(t, callOutcome{account: tc.want}, ownerRoot, "the owner's own turn")

			c.say(t, chatGuestAuthor, "also check the docs")
			assert.Equal(t, ownerRoot, c.call(t, c.chat.ID, tc.model, false), "the guest's turn")
			assert.Equal(t, ownerSub, c.call(t, sub, tc.model, true), "a sub-agent in the guest's turn")
			assert.Equal(t, ownerCompaction, c.compaction(t, tc.model), "a compaction in the guest's turn")
		})
	}
}

// A guest's turn that would move from the org's accounts to the owner's asks
// the owner, as the owner's own turn does, and waits; the owner's answer
// serves it. Only the owner can answer (provider_account
// TestPersonalFundingQuestion_ReadAndAnswer).
func TestGuestTurn_AMoveToThePersonalAccountAsksTheOwner(t *testing.T) {
	withScopedDrivers(t, acmeKey("acme-key"), myClaude("my-claude"))
	c := newSharedChat(t)
	c.env.routing.Store.(*routerFake).bench("acme-key", time.Now().Add(time.Hour), "five_hour")
	c.say(t, chatOwnerAuthor, "go ahead")
	c.say(t, chatGuestAuthor, "also check the docs")

	got := c.call(t, c.chat.ID, routeModel, false)
	assert.Contains(t, got.refused, "usage limit", "the guest's turn waits")
	assert.NotContains(t, c.env.built, "my-claude", "the owner's account is not spent unasked")
	q := c.env.store.row(c.chat.ID)
	require.NotNil(t, q, "the question is asked")
	assert.Equal(t, core.PersonalFundingAsked, q.State)
	assert.Equal(t, "u1", q.UserID, "of the chat's owner")

	until := time.Now().Add(time.Hour)
	q.State, q.LeaseUntil = core.PersonalFundingUsePersonal, &until
	c.env.store.rows[c.chat.ID] = q
	assert.Equal(t, callOutcome{account: "my-claude"}, c.call(t, c.chat.ID, routeModel, false), "once the owner says yes")
}

// A guest's message does not make an org_only automation's chat attended, and
// the chat stays on the org's accounts: no personal order reaches it, and with
// the org's limited it waits without asking.
func TestGuestTurn_AnOrgOnlyAutomationsChatStaysOrgOnly(t *testing.T) {
	withScopedDrivers(t, acmeKey("acme-key"), myClaude("my-claude"))
	c := newSharedChat(t)
	c.launchByOrgOnlyTrigger(t)
	c.env.store.chatOrder[c.chat.ID] = string(orgfunding.OrderPersonalFirst)
	c.say(t, chatGuestAuthor, "also check the docs")

	ctx := context.Background()
	reads := rowreads.WithRepo(c.h.Repo())
	chat, err := reads.GetChat(ctx, c.chat.ID)
	require.NoError(t, err)
	who := chatAttendance(ctx, reads, NewTriggerReads(c.h.Repo().ORM()), chat)
	assert.False(t, who.attended, "a guest's message is no turn of the owner's")
	assert.False(t, who.anySource)

	assert.Equal(t, callOutcome{account: "acme-key"}, c.call(t, c.chat.ID, routeModel, false))
	c.env.routing.Store.(*routerFake).bench("acme-key", time.Now().Add(time.Hour), "five_hour")
	assert.NotEmpty(t, c.call(t, c.chat.ID, routeModel, false).refused, "it waits for the org")
	assert.NotContains(t, c.env.built, "my-claude")
	assert.Nil(t, c.env.store.row(c.chat.ID), "and asks nothing")
}
