// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	pev1 "github.com/reliant-labs/reliant/gen/controlplane/services/platform_events/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// verdictEvent is a release.health_verdict platform event as control-plane
// records it.
func verdictEvent(id, env, verdict string, at time.Time) *pev1.PlatformEvent {
	return &pev1.PlatformEvent{
		Id: id, Cursor: id, Type: "release.health_verdict", OrgId: "org-acme", Project: "shop", Workload: "api",
		OccurredAt:  timestamppb.New(at),
		Environment: &pev1.PlatformEventEnvironment{Id: "env-" + env, Name: env, Kind: "persistent"},
		Release:     &pev1.PlatformEventRelease{Id: "rel-7", Version: "v1.7.44"},
		Subject:     &pev1.PlatformEventSubject{Kind: "release", Id: "rel-7", Label: "v1.7.44"},
		Payload:     &pev1.PlatformEvent_ReleaseHealthVerdict{ReleaseHealthVerdict: &pev1.ReleaseHealthVerdictEvent{Verdict: verdict}},
	}
}

// recentVerdicts are three verdicts, oldest first, as the poller hands them
// over: through reliantcloud.PlatformItems, the conversion a poll makes.
func recentVerdicts() []triggers.PollItem {
	at := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	return reliantcloud.PlatformItems([]*pev1.PlatformEvent{
		verdictEvent("e1", "prod", "fail", at),
		verdictEvent("e2", "staging", "fail", at.Add(time.Minute)),
		verdictEvent("e3", "prod", "pass", at.Add(2*time.Minute)),
	})
}

// recentCall is what the preview asked the source for.
type recentCall struct {
	userID, connectionID string
	cfg                  core.IntegrationConfig
	limit                int
}

// setupMatchPreview is a trigger env whose preview judges with the real
// intake over the test database, reading items from a scripted source.
func setupMatchPreview(t *testing.T, items []triggers.PollItem) (*triggerTestEnv, *[]recentCall) {
	t.Helper()
	env := setupTriggerTest(t)
	var calls []recentCall
	env.configure(t, func(d *Deps) {
		d.Matches = triggers.NewIntake(triggers.NewStores(env.repo), nil, "")
		d.RecentEvents = &StubRecentEvents{RecentEventsFunc: func(_ context.Context, userID, connectionID string, cfg core.IntegrationConfig, limit int) (*triggers.RecentEventsResult, error) {
			calls = append(calls, recentCall{userID, connectionID, cfg, limit})
			return &triggers.RecentEventsResult{Items: items, Complete: true}, nil
		}}
	})
	return env, &calls
}

func verdictSource() *reliantv1.IntegrationSource {
	return &reliantv1.IntegrationSource{
		Integration: reliantcloud.ID, Events: []string{"release.health_verdict"},
		Match: map[string]string{"environment": "prod"},
	}
}

// A trigger being written is judged against the recent events with the
// live intake's own routing and filter: what would start a run, and why
// each of the others would not.
func TestPreviewTriggerMatchesJudgesADraft(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with round trips to pgtest's Postgres")
	t.Parallel()
	env, calls := setupMatchPreview(t, recentVerdicts())
	conn := env.createConnection(t, env.userID, reliantcloud.ID, "org-acme", core.ConnectionStatusActive)

	resp, err := env.svc.PreviewTriggerMatches(env.ctx, connect.NewRequest(&reliantv1.PreviewTriggerMatchesRequest{
		Source: verdictSource(), Filter: `trigger.payload.data.verdict == "fail"`, ProjectId: env.projectID,
	}))
	require.NoError(t, err)
	out := resp.Msg
	assert.Empty(t, out.GetUnavailable())
	assert.Empty(t, out.GetFilterProblems())
	assert.EqualValues(t, 1, out.GetMatched())
	assert.True(t, out.GetComplete())

	require.Len(t, *calls, 1)
	assert.Equal(t, recentCall{env.userID, conn.ID, core.IntegrationConfig{Integration: reliantcloud.ID, Events: []string{"release.health_verdict"}, Match: map[string]string{"environment": "prod"}}, defaultMatchSample},
		(*calls)[0], "read as the caller, through their own connection, 50 by default")

	require.Len(t, out.GetEvents(), 3)
	pass, staging, fail := out.GetEvents()[0], out.GetEvents()[1], out.GetEvents()[2]
	assert.Equal(t, "release.health_verdict:e3", pass.GetDeliveryId(), "newest first")
	assert.Equal(t, reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_SKIPPED, pass.GetOutcome())
	assert.Equal(t, reliantv1.TriggerMatchStage_TRIGGER_MATCH_STAGE_FILTER, pass.GetStage())
	assert.Contains(t, pass.GetReason(), "filter did not match")

	assert.Equal(t, reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_UNSPECIFIED, staging.GetOutcome(), "never routed: a poll records nothing")
	assert.Equal(t, reliantv1.TriggerMatchStage_TRIGGER_MATCH_STAGE_MATCH, staging.GetStage())
	assert.Equal(t, `environment is "staging", not "prod"`, staging.GetReason())
	assert.Nil(t, staging.GetPayload())

	assert.Equal(t, reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_LAUNCHED, fail.GetOutcome())
	assert.Equal(t, reliantv1.TriggerMatchStage_TRIGGER_MATCH_STAGE_UNSPECIFIED, fail.GetStage())
	assert.Equal(t, "prod", fail.GetAttributes()["environment"])
	data := fail.GetPayload().AsMap()["data"].(map[string]any)
	assert.Equal(t, "fail", data["verdict"], "the payload the filter read, as a delivery carries it")
	assert.Nil(t, fail.Recorded, "a draft has no history")
}

// A filter that reads a field the selected events do not declare is
// reported before any event is read, from the generated payload schema.
func TestPreviewTriggerMatchesTypeChecksTheFilter(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with round trips to pgtest's Postgres")
	t.Parallel()
	env, _ := setupMatchPreview(t, recentVerdicts())
	env.createConnection(t, env.userID, reliantcloud.ID, "org-acme", core.ConnectionStatusActive)

	resp, err := env.svc.PreviewTriggerMatches(env.ctx, connect.NewRequest(&reliantv1.PreviewTriggerMatchesRequest{
		Source: verdictSource(), Filter: `trigger.payload.data.verdikt == "fail"`,
	}))
	require.NoError(t, err)
	require.NotEmpty(t, resp.Msg.GetFilterProblems())
	assert.Contains(t, resp.Msg.GetFilterProblems()[0], "verdikt")
	assert.Zero(t, resp.Msg.GetMatched(), "the filter cannot evaluate, as a delivery's could not")

	bad, err := env.svc.PreviewTriggerMatches(env.ctx, connect.NewRequest(&reliantv1.PreviewTriggerMatchesRequest{
		Source: verdictSource(), Filter: `trigger.payload.data.verdict ==`,
	}))
	require.NoError(t, err)
	require.Len(t, bad.Msg.GetFilterProblems(), 1, "a filter that does not compile says so")
}

// With no connection there is nothing to read the events with: the
// preview says how to fix it, and still type-checks the filter.
func TestPreviewTriggerMatchesWithoutAConnection(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with round trips to pgtest's Postgres")
	t.Parallel()
	env, calls := setupMatchPreview(t, recentVerdicts())

	resp, err := env.svc.PreviewTriggerMatches(env.ctx, connect.NewRequest(&reliantv1.PreviewTriggerMatchesRequest{
		Source: verdictSource(), Filter: `trigger.payload.data.nope`,
	}))
	require.NoError(t, err)
	assert.Contains(t, resp.Msg.GetUnavailable(), "Connect Reliant Cloud")
	assert.Empty(t, resp.Msg.GetEvents())
	assert.NotEmpty(t, resp.Msg.GetFilterProblems())
	assert.Empty(t, *calls, "nothing is read without the caller's connection")
}

// A stored trigger's preview carries, for each event, what the trigger
// actually recorded when it received it: its events view.
func TestPreviewTriggerMatchesJoinsWhatAStoredTriggerRecorded(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with round trips to pgtest's Postgres")
	t.Parallel()
	items := recentVerdicts()
	env, _ := setupMatchPreview(t, items)
	ctx := context.Background()
	conn := env.createConnection(t, env.userID, reliantcloud.ID, "org-acme", core.ConnectionStatusActive)

	cfg, err := json.Marshal(core.IntegrationConfig{Integration: reliantcloud.ID, Events: []string{"release.health_verdict"}, Match: map[string]string{"environment": "prod"}})
	require.NoError(t, err)
	now := time.Now().UTC()
	stored := &core.Trigger{
		ID: uuid.NewString(), UserID: env.userID, ProjectID: env.projectID, Name: "prod verdicts",
		Kind: core.TriggerKindIntegration, Enabled: true, Workflow: "builtin://agent", Message: "Look into it.",
		DaemonID: env.daemonID, Config: cfg, Filter: `trigger.payload.data.verdict == "fail"`,
		ConnectionID: &conn.ID, ActingIdentity: core.ActingIdentityOwner, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, env.repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		return store.NewTriggerWritesExtStore(env.repo.ORM()).CreateTriggerInOrg(ctx, stored)
	}))
	// The poll recorded e1 (and, say, a rate limit skipped it).
	eventID := uuid.NewString()
	_, err = store.InsertTriggerEventIfAbsent(ctx, env.repo.ORM(), &core.TriggerEvent{
		ID: eventID, TriggerID: &stored.ID, UserID: env.userID, Kind: core.TriggerEventKindIntegration,
		DedupeKey: stored.ID + ":" + items[0].ID, OccurredAt: items[0].OccurredAt,
		Payload: map[string]any{"delivery_id": items[0].ID}, Outcome: core.TriggerEventSkipped, OutcomeDetail: "rate limited",
		Sender: &core.TriggerSender{Kind: core.TriggerSenderKindWebhook, ID: reliantcloud.ID, Verified: true}, CreatedAt: now,
	})
	require.NoError(t, err)

	resp, err := env.svc.PreviewTriggerMatches(env.ctx, connect.NewRequest(&reliantv1.PreviewTriggerMatchesRequest{TriggerId: &stored.ID}))
	require.NoError(t, err)
	require.Len(t, resp.Msg.GetEvents(), 3)
	byID := map[string]*reliantv1.TriggerMatch{}
	for _, m := range resp.Msg.GetEvents() {
		byID[m.GetDeliveryId()] = m
	}
	e1 := byID[items[0].ID]
	require.NotNil(t, e1.Recorded, "what the trigger did with the event it received")
	assert.Equal(t, reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_SKIPPED, e1.Recorded.GetOutcome())
	assert.Equal(t, "rate limited", e1.Recorded.GetOutcomeDetail())
	assert.Equal(t, reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_LAUNCHED, e1.GetOutcome(), "beside what its definition decides now")
	assert.Nil(t, byID[items[1].ID].Recorded)
	assert.Nil(t, byID[items[2].ID].Recorded)

	// An edit is previewed over the stored trigger before it is saved.
	edited, err := env.svc.PreviewTriggerMatches(env.ctx, connect.NewRequest(&reliantv1.PreviewTriggerMatchesRequest{
		TriggerId: &stored.ID, Source: verdictSource(), Filter: `trigger.payload.data.verdict == "pass"`,
	}))
	require.NoError(t, err)
	assert.EqualValues(t, 1, edited.Msg.GetMatched())
	assert.Equal(t, items[2].ID, edited.Msg.GetEvents()[0].GetDeliveryId())
	assert.Equal(t, reliantv1.TriggerEventOutcome_TRIGGER_EVENT_OUTCOME_LAUNCHED, edited.Msg.GetEvents()[0].GetOutcome())

	// It still does once the chat the event launched is deleted.
	chatID := uuid.NewString()
	require.NoError(t, rowreads.Of(env.repo).CreateChat(ctx, &core.Chat{ID: chatID, UserID: env.userID, ProjectID: env.projectID, Title: "run", CreatedAt: now, UpdatedAt: now, LastActive: now}))
	require.NoError(t, store.UpdateTriggerEventOutcome(ctx, env.repo.ORM(), eventID, core.TriggerEventLaunched, "", &chatID))
	require.NoError(t, store.RemoveChat(ctx, env.repo.ORM(), chatID))
	resp, err = env.svc.PreviewTriggerMatches(env.ctx, connect.NewRequest(&reliantv1.PreviewTriggerMatchesRequest{TriggerId: &stored.ID}))
	require.NoError(t, err)
	for _, m := range resp.Msg.GetEvents() {
		assert.Equal(t, m.GetDeliveryId() == items[0].ID, m.Recorded != nil, m.GetDeliveryId())
	}
}

// Another user's trigger is NotFound, exactly like a missing one.
func TestPreviewTriggerMatchesOfAnotherUsersTriggerIsNotFound(t *testing.T) {
	testkit.Slow(t, "a DB-backed trigger handler test with round trips to pgtest's Postgres")
	t.Parallel()
	env, _ := setupMatchPreview(t, recentVerdicts())
	missing := uuid.NewString()
	_, err := env.svc.PreviewTriggerMatches(env.ctx, connect.NewRequest(&reliantv1.PreviewTriggerMatchesRequest{TriggerId: &missing}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))

	_, err = env.svc.PreviewTriggerMatches(env.ctx, connect.NewRequest(&reliantv1.PreviewTriggerMatchesRequest{}))
	assert.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "a source or a trigger is required")
}
