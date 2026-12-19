// Copyright (c) 2025 Reliant Labs

package reliantcloud_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// startRecorder records the fire workflows the intake starts: a pending
// event's fire is what launches its run.
type startRecorder struct {
	mu  sync.Mutex
	ids []string
}

func (s *startRecorder) ExecuteWorkflow(_ context.Context, o client.StartWorkflowOptions, _ any, _ ...any) (client.WorkflowRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ids = append(s.ids, o.ID)
	return nil, nil
}

func (s *startRecorder) started() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.ids...)
}

// e2ePollRepo is the stores with the owner's live reliant_cloud connection.
type e2ePollRepo struct {
	triggers.Stores
	conn *core.Connection
}

func (r e2ePollRepo) GetConnection(_ context.Context, userID, id string) (*core.Connection, error) {
	if id != r.conn.ID || userID != r.conn.UserID {
		return nil, core.ErrConnectionNotFound
	}
	return r.conn, nil
}

type onePoller struct{ p triggers.Poller }

func (o onePoller) Poller(integration string) (triggers.Poller, bool) {
	return o.p, integration == reliantcloud.ID
}

type tokenCreds struct{}

func (tokenCreds) ForTrigger(context.Context, string) (httpaction.Credential, error) {
	return staticCred{}, nil
}

// End to end through the real poll activity, intake and database, with only
// control-plane faked: a workflow on release.health_verdict filtered on
// `trigger.payload.data.verdict == "fail"` launches a run for a failed
// verdict, records a passing one SKIPPED, and resumes from its durable
// cursor after a restart without losing or repeating an event.
func TestPlatformVerdictFilterLaunchesOnFailAndSkipsPassEndToEnd(t *testing.T) {
	testkit.Slow(t, "boots the shared embedded Postgres and migrates it")
	repo := db.NewTestRepo(t)
	ctx := context.Background()
	r := newPlatformRig(t)

	userID := "user-" + uuid.NewString()
	now := time.Now().UTC()
	projectID := "proj-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{ID: projectID, UserID: userID, Name: "shop", Path: t.TempDir(), CreatedAt: now, UpdatedAt: now, LastActive: now}))
	conn := &core.Connection{ID: "conn_rc", OwnerKind: core.ConnectionOwnerUser, UserID: userID, IntegrationID: reliantcloud.ID,
		AuthKind: core.ConnectionAuthAPIKey, Name: "Reliant Cloud", Status: core.ConnectionStatusActive}
	require.NoError(t, db.TestConnections(t, repo).CreateConnection(ctx, conn, nil,
		core.ConnectionEvent{UserID: userID, Kind: core.ConnectionEventCreated, Actor: connections.ActorUser(userID)}))
	cfg, err := json.Marshal(core.IntegrationConfig{Integration: reliantcloud.ID, Events: []string{"release.health_verdict"},
		Match: map[string]string{"project": "shop", "environment": "prod"}})
	require.NoError(t, err)
	trigger := &core.Trigger{
		ID: "trg-" + uuid.NewString(), UserID: userID, ProjectID: projectID, Name: "prod verdict failed", Kind: core.TriggerKindIntegration,
		Enabled: true, Workflow: "builtin://agent", DaemonID: "d", Config: cfg, ConnectionID: &conn.ID,
		Filter: `trigger.payload.data.verdict == "fail"`, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, triggertest.Create(ctx, repo, trigger))

	stores := triggers.NewStores(repo)
	starter := &startRecorder{}
	activity := func() *triggers.TriggerPoller {
		return triggers.NewTriggerPoller(e2ePollRepo{Stores: stores, conn: conn}, onePoller{r.new()}, triggers.NewIntake(stores, starter, ""), tokenCreds{})
	}
	poll := func() *triggers.PollOutput {
		t.Helper()
		out, err := activity().Poll(ctx, triggers.PollInput{TriggerID: trigger.ID})
		require.NoError(t, err)
		require.False(t, out.Skipped, out.Reason)
		return out
	}

	r.log.verdict("shop", "prod", "api", "fail") // history: the baseline never fires it
	assert.True(t, poll().Baseline)

	fail := r.log.verdict("shop", "prod", "api", "fail")
	pass := r.log.verdict("shop", "prod", "api", "pass")
	r.log.verdict("shop", "staging", "api", "fail") // filtered by the control plane
	out := poll()
	assert.Equal(t, 2, out.Items)
	assert.Equal(t, 2, out.Accepted)

	event := func(e interface{ GetId() string }, typ string) *core.TriggerEvent {
		t.Helper()
		ev, err := stores.GetTriggerEventByDedupe(ctx, core.TriggerEventKindIntegration, trigger.ID+":"+typ+":"+e.GetId())
		require.NoError(t, err)
		return ev
	}
	launched := event(fail, "release.health_verdict")
	assert.Equal(t, core.TriggerEventPending, launched.Outcome, launched.OutcomeDetail)
	assert.Equal(t, []string{triggers.EventFireWorkflowID(launched.ID)}, starter.started(), "the failed verdict's fire launches its run")
	data := launched.Payload["data"].(map[string]any)
	assert.Equal(t, "fail", data["verdict"])
	assert.Equal(t, "release.health_verdict", launched.Payload["event"])
	assert.Equal(t, "prod", launched.Payload["attributes"].(map[string]any)["environment"])

	skipped := event(pass, "release.health_verdict")
	assert.Equal(t, core.TriggerEventSkipped, skipped.Outcome, "the passing verdict is filtered, and recorded so")

	// The cursor is durable: a restarted worker (a new activity and
	// poller) resumes from the registration, losing and repeating nothing.
	reg, err := stores.GetTriggerRegistration(ctx, trigger.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"v":1,"p":{},"e":"3"}`, reg.Cursor)
	again := r.log.verdict("shop", "prod", "api", "fail")
	out = poll()
	assert.Equal(t, 1, out.Accepted)
	assert.Equal(t, core.TriggerEventPending, event(again, "release.health_verdict").Outcome)
	assert.Len(t, starter.started(), 2)
	assert.Zero(t, poll().Accepted)
}
