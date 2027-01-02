// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// The on-call and runbook-ingest built-ins moved from `webhook: {source:
// alerting}` to Reliant Cloud platform events. Their old triggers stay
// declared, deprecated with replaced_by, so every activation made of them
// keeps firing; the Upgrader moves each onto the replacement, in place, once
// it can follow it. These run the real built-ins through it.

// builtinWorkflows resolves builtin:// refs from the embedded built-ins.
type builtinWorkflows struct{}

func (builtinWorkflows) ResolveRunWorkflow(_ context.Context, _, ref, _ string) (*reliantv1.Workflow, error) {
	data, err := builtin.BuiltinWorkflowsFS.ReadFile(ref[len("builtin://"):] + ".yaml")
	if err != nil {
		return nil, err
	}
	return wfyaml.ParseWorkflow(data)
}

// upgradeStore holds activations, projects and connections in memory, and
// applies an upgrade only while the row still activates its old trigger, as
// store.UpgradeTriggerActivation does.
type upgradeStore struct {
	triggers    map[string]*core.Trigger
	projects    map[string]*core.Project
	connections map[string][]*core.Connection
	// linked are the apps linked to each project.
	linked map[string][]string
	writes int
}

func (s *upgradeStore) OrgAppProject(context.Context, string, string) (string, error) {
	return "", nil
}

func (s *upgradeStore) ListRepoForgeAppsByProject(context.Context, string) ([]core.RepoForgeApp, error) {
	return nil, nil
}

func (s *upgradeStore) ListProjectHostedAppLinks(_ context.Context, projectIDs []string) ([]core.ProjectHostedAppLink, error) {
	var out []core.ProjectHostedAppLink
	for _, id := range projectIDs {
		for _, app := range s.linked[id] {
			out = append(out, core.ProjectHostedAppLink{ProjectID: id, AppName: app})
		}
	}
	return out, nil
}

func (s *upgradeStore) ListAllWorkflowTriggerActivations(context.Context) ([]*core.Trigger, error) {
	out := make([]*core.Trigger, 0, len(s.triggers))
	for _, t := range s.triggers {
		c := *t
		out = append(out, &c)
	}
	return out, nil
}

func (s *upgradeStore) GetProject(_ context.Context, id string) (*core.Project, error) {
	return s.projects[id], nil
}

func (s *upgradeStore) ListUserConnections(_ context.Context, userID, integrationID string) ([]*core.Connection, error) {
	var out []*core.Connection
	for _, c := range s.connections[userID] {
		if c.IntegrationID == integrationID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *upgradeStore) UpgradeTriggerActivation(_ context.Context, id, from string, up core.TriggerUpgrade) (bool, error) {
	t := s.triggers[id]
	if t == nil || t.WorkflowTrigger == nil || *t.WorkflowTrigger != from {
		return false, nil
	}
	s.writes++
	name := up.WorkflowTrigger
	t.WorkflowTrigger, t.Kind, t.Config, t.Filter, t.Params = &name, up.Kind, up.Projection.Config, up.Projection.Filter, up.Params
	t.ConnectionID = nil
	if up.ConnectionID != "" {
		conn := up.ConnectionID
		t.ConnectionID = &conn
	}
	return true, nil
}

// reachIf verifies exactly the connections it names.
type reachIf map[string]bool

func (r reachIf) Reaches(_ context.Context, _ string, conn *core.Connection, _ core.IntegrationConfig) (bool, error) {
	return r[conn.ID], nil
}

type recordingSyncer struct {
	synced   []string
	failOnce bool
}

func (s *recordingSyncer) Sync(_ context.Context, id string) error {
	s.synced = append(s.synced, id)
	if s.failOnce {
		s.failOnce = false
		return errors.New("schedule backend unavailable")
	}
	return nil
}

func TestUpgrader_RetriesScheduleOnLaterPassWithoutRestart(t *testing.T) {
	store := newUpgradeStore(oncallActivation("t1", "alertmanager"))
	syncer := &recordingSyncer{failOnce: true}
	u := NewUpgrader(store, builtinWorkflows{}, syncer, map[string]IntegrationReach{"reliant_cloud": reachIf{"c1": true}})
	first, err := u.UpgradeAll(context.Background())
	require.Error(t, err)
	require.Equal(t, 1, first.Upgraded)
	require.Equal(t, "platform-events", *store.triggers["t1"].WorkflowTrigger)
	second, err := u.UpgradeAll(context.Background())
	require.NoError(t, err)
	require.Zero(t, second.Upgraded)
	require.Equal(t, []string{"t1", "t1"}, syncer.synced)
	require.Equal(t, 1, store.writes)
}

func oncallActivation(id, trigger string) *core.Trigger {
	return &core.Trigger{
		ID: id, UserID: "u1", ProjectID: "p1", Workflow: "builtin://autopilot-oncall", Enabled: true,
		Kind: core.TriggerKindWebhook, WorkflowTrigger: ptrTo(trigger),
		Config: json.RawMessage(`{"source":"alerting"}`),
		Params: map[string]any{"service_repos": map[string]any{"api": "acme/shop"}},
	}
}

func newUpgradeStore(triggers ...*core.Trigger) *upgradeStore {
	s := &upgradeStore{
		triggers:    map[string]*core.Trigger{},
		projects:    map[string]*core.Project{"p1": {ID: "p1", ForgeProjectName: ptrTo("shop")}},
		connections: map[string][]*core.Connection{"u1": {{ID: "c1", UserID: "u1", IntegrationID: "reliant_cloud", Status: core.ConnectionStatusActive}}},
	}
	for _, t := range triggers {
		s.triggers[t.ID] = t
	}
	return s
}

func TestUpgrader_MovesTheOnCallActivationOntoPlatformEventsInPlace(t *testing.T) {
	store := newUpgradeStore(oncallActivation("t1", "alertmanager"))
	syncer := &recordingSyncer{}
	u := NewUpgrader(store, builtinWorkflows{}, syncer, map[string]IntegrationReach{"reliant_cloud": reachIf{"c1": true}})

	report, err := u.UpgradeAll(context.Background())
	require.NoError(t, err)
	assert.Equal(t, UpgradeReport{Deprecated: 1, Upgraded: 1}, report)

	got := store.triggers["t1"]
	assert.Equal(t, "platform-events", *got.WorkflowTrigger)
	assert.Equal(t, core.TriggerKindIntegration, got.Kind)
	assert.True(t, got.Enabled, "the move keeps the activation's state")
	require.NotNil(t, got.ConnectionID)
	assert.Equal(t, "c1", *got.ConnectionID)
	assert.Equal(t, []any{"shop"}, got.Params["forge_projects"], "the project's forge project is what it follows")
	assert.Equal(t, map[string]any{"api": "acme/shop"}, got.Params["service_repos"], "the activation's own settings are kept")
	assert.Equal(t, []string{"t1"}, syncer.synced, "the poll schedule converges at once")

	// The moved row is a valid activation of the replacement, routing the
	// project's alerts and issues and nothing else.
	decl, err := ResolveDeclaration(context.Background(), builtinWorkflows{}, got)
	require.NoError(t, err)
	var cfg core.IntegrationConfig
	require.NoError(t, json.Unmarshal(got.Config, &cfg))
	assert.Equal(t, "reliant_cloud", cfg.Integration)
	assert.True(t, IntegrationEventMatches(cfg, "alert.firing", map[string]string{"project": "shop"}))
	assert.True(t, IntegrationEventMatches(cfg, "issue.regressed", map[string]string{"project": "shop"}))
	assert.False(t, IntegrationEventMatches(cfg, "alert.firing", map[string]string{"project": "blog"}))
	assert.Equal(t, decl.Filter, got.Filter)

	// Idempotent: a second pass finds nothing deprecated and writes nothing.
	report, err = u.UpgradeAll(context.Background())
	require.NoError(t, err)
	assert.Equal(t, UpgradeReport{}, report)
	assert.Equal(t, 1, store.writes)
}

func TestUpgrader_MovesTheRunbookIngestActivation(t *testing.T) {
	act := oncallActivation("t2", "issue-resolved")
	act.Workflow = "builtin://autopilot-runbook-ingest"
	act.Params = map[string]any{}
	store := newUpgradeStore(act)
	u := NewUpgrader(store, builtinWorkflows{}, nil, map[string]IntegrationReach{"reliant_cloud": reachIf{"c1": true}})

	report, err := u.UpgradeAll(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, report.Upgraded)
	assert.Equal(t, "platform-issue-resolved", *store.triggers["t2"].WorkflowTrigger)
}

// Where the activation cannot follow its replacement it stays as it is,
// firing on the deprecated trigger: never moved onto a source that would hear
// nothing.
func TestUpgrader_KeepsWhatCannotFollow(t *testing.T) {
	for name, tc := range map[string]struct {
		edit  func(*upgradeStore)
		reach map[string]IntegrationReach
	}{
		"no Reliant Cloud connection (self-hosted)": {
			edit:  func(s *upgradeStore) { s.connections = nil },
			reach: map[string]IntegrationReach{"reliant_cloud": reachIf{"c1": true}},
		},
		"a connection not verified to read alerts (a pasted token, or one without obs:read)": {
			reach: map[string]IntegrationReach{"reliant_cloud": reachIf{}},
		},
		"a connection that is not active": {
			edit:  func(s *upgradeStore) { s.connections["u1"][0].Status = core.ConnectionStatusNeedsReauth },
			reach: map[string]IntegrationReach{"reliant_cloud": reachIf{"c1": true}},
		},
		"another person's connection": {
			edit: func(s *upgradeStore) {
				s.connections = map[string][]*core.Connection{"u2": {{ID: "c1", UserID: "u2", IntegrationID: "reliant_cloud", Status: core.ConnectionStatusActive}}}
			},
			reach: map[string]IntegrationReach{"reliant_cloud": reachIf{"c1": true}},
		},
		"a deployment that cannot verify reliant_cloud connections": {
			reach: nil,
		},
		"a project with no forge project to follow": {
			edit:  func(s *upgradeStore) { s.projects["p1"].ForgeProjectName = nil },
			reach: map[string]IntegrationReach{"reliant_cloud": reachIf{"c1": true}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := newUpgradeStore(oncallActivation("t1", "alertmanager"))
			if tc.edit != nil {
				tc.edit(store)
			}
			u := NewUpgrader(store, builtinWorkflows{}, nil, tc.reach)
			report, err := u.UpgradeAll(context.Background())
			require.NoError(t, err)
			assert.Equal(t, UpgradeReport{Deprecated: 1, Kept: 1}, report)
			got := store.triggers["t1"]
			assert.Equal(t, "alertmanager", *got.WorkflowTrigger)
			assert.Equal(t, core.TriggerKindWebhook, got.Kind)
			assert.Zero(t, store.writes)

			// And it still resolves: kept is never BROKEN.
			_, err = ResolveDeclaration(context.Background(), builtinWorkflows{}, got)
			require.NoError(t, err)
		})
	}
}

// A setup that already activates the replacement keeps its old activation
// where it is: a second activation of one trigger would run every event twice.
func TestUpgrader_NeverDuplicatesTheReplacement(t *testing.T) {
	moved := oncallActivation("t0", "platform-events")
	moved.Kind = core.TriggerKindIntegration
	store := newUpgradeStore(oncallActivation("t1", "alertmanager"), moved)
	u := NewUpgrader(store, builtinWorkflows{}, nil, map[string]IntegrationReach{"reliant_cloud": reachIf{"c1": true}})
	report, err := u.UpgradeAll(context.Background())
	require.NoError(t, err)
	assert.Equal(t, UpgradeReport{Deprecated: 1, Kept: 1}, report)
	assert.Equal(t, "alertmanager", *store.triggers["t1"].WorkflowTrigger)
}

// A forge project the activation already follows is kept, not replaced by
// the project's.
func TestUpgrader_KeepsTheProjectsTheActivationFollows(t *testing.T) {
	act := oncallActivation("t1", "alertmanager")
	act.Params["forge_projects"] = []any{"shop", "shop-admin"}
	store := newUpgradeStore(act)
	u := NewUpgrader(store, builtinWorkflows{}, nil, map[string]IntegrationReach{"reliant_cloud": reachIf{"c1": true}})
	_, err := u.UpgradeAll(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []any{"shop", "shop-admin"}, store.triggers["t1"].Params["forge_projects"])
}

// Of several verified connections, the owner's default is chosen.
func TestUpgrader_PrefersTheDefaultConnection(t *testing.T) {
	store := newUpgradeStore(oncallActivation("t1", "alertmanager"))
	store.connections["u1"] = append(store.connections["u1"],
		&core.Connection{ID: "c2", UserID: "u1", IntegrationID: "reliant_cloud", Status: core.ConnectionStatusActive, IsDefault: true})
	u := NewUpgrader(store, builtinWorkflows{}, nil, map[string]IntegrationReach{"reliant_cloud": reachIf{"c1": true, "c2": true}})
	_, err := u.UpgradeAll(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "c2", *store.triggers["t1"].ConnectionID)
}

// A row re-activated between the read and the write (another replica's pass,
// or a person) wins: the conditional write reports it and nothing is synced.
func TestUpgrader_LosesARaceQuietly(t *testing.T) {
	store := newUpgradeStore(oncallActivation("t1", "alertmanager"))
	raced := &racingStore{upgradeStore: store}
	syncer := &recordingSyncer{}
	u := NewUpgrader(raced, builtinWorkflows{}, syncer, map[string]IntegrationReach{"reliant_cloud": reachIf{"c1": true}})
	report, err := u.UpgradeAll(context.Background())
	require.NoError(t, err)
	assert.Zero(t, report.Upgraded)
	assert.Empty(t, syncer.synced)
}

type racingStore struct{ *upgradeStore }

func (racingStore) UpgradeTriggerActivation(context.Context, string, string, core.TriggerUpgrade) (bool, error) {
	return false, nil
}

// A failure to verify a connection moves nothing this pass and is reported.
func TestUpgrader_VerificationErrorIsReported(t *testing.T) {
	store := newUpgradeStore(oncallActivation("t1", "alertmanager"))
	u := NewUpgrader(store, builtinWorkflows{}, nil, map[string]IntegrationReach{"reliant_cloud": failingReach{}})
	_, err := u.UpgradeAll(context.Background())
	require.Error(t, err)
	assert.Equal(t, "alertmanager", *store.triggers["t1"].WorkflowTrigger)
}

type failingReach struct{}

func (failingReach) Reaches(context.Context, string, *core.Connection, core.IntegrationConfig) (bool, error) {
	return false, errors.New("token authority unavailable")
}

// A project with no forge name is followed by its only app. With several, none
// is picked and not all are followed: the activation stays where it is.
func TestUpgrader_FollowsTheOnlyLinkedAppAndNeverOneOfSeveral(t *testing.T) {
	for name, tc := range map[string]struct {
		apps []string
		want UpgradeReport
	}{
		"one linked app":      {apps: []string{"shop"}, want: UpgradeReport{Deprecated: 1, Upgraded: 1}},
		"several linked apps": {apps: []string{"shop", "shop-admin"}, want: UpgradeReport{Deprecated: 1, Kept: 1}},
	} {
		t.Run(name, func(t *testing.T) {
			store := newUpgradeStore(oncallActivation("t1", "alertmanager"))
			store.projects["p1"].ForgeProjectName = nil
			store.linked = map[string][]string{"p1": tc.apps}
			u := NewUpgrader(store, builtinWorkflows{}, nil, map[string]IntegrationReach{"reliant_cloud": reachIf{"c1": true}})
			report, err := u.UpgradeAll(context.Background())
			require.NoError(t, err)
			require.Equal(t, tc.want, report)
			if tc.want.Upgraded == 0 {
				require.Zero(t, store.writes)
				return
			}
			require.Equal(t, []any{"shop"}, store.triggers["t1"].Params["forge_projects"])
		})
	}
}
