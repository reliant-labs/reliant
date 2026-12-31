// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

const provenanceWorkflow = `name: release
triggers:
  - name: nightly
    schedule: {cron: "0 9 * * *"}
    prompt: release
entry: [a]
nodes:
  - id: a
    type: approval
    args: {title: ok}
`

const (
	provenancePath   = "control-plane/.reliant/workflows/release.yaml"
	provenanceCommit = "1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b"
)

// provenanceProject is a project whose workflows machine "cicd" synced from
// control-plane at main 1a2b3c4, with a scheduled activation of release's
// nightly on cicd and a webhook trigger running release there.
type provenanceProject struct {
	repo      *db.TestDB
	pins      catalogpin.Repo
	ctx       context.Context
	userID    string
	projectID string
	daemonID  string
	schedule  *core.Trigger
	webhook   *core.Trigger
}

func newProvenanceProject(t *testing.T) *provenanceProject {
	t.Helper()
	repo := db.NewTestRepo(t)
	ctx := context.Background()
	p := &provenanceProject{repo: repo, pins: catalogpintest.Repo(t, repo), ctx: ctx, userID: uuid.NewString(), daemonID: uuid.NewString()}
	p.projectID = "p-" + p.userID
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: p.projectID, UserID: p.userID, Name: "proj", Path: t.TempDir(), CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	host := "cicd"
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: p.daemonID, UserID: p.userID, Hostname: &host}))
	p.push(t, 1000, provenanceWorkflow)

	nightly := "nightly"
	cfg, _ := json.Marshal(core.ScheduleConfig{Cron: []string{"0 9 * * *"}})
	p.schedule = &core.Trigger{
		ID: uuid.NewString(), UserID: p.userID, ProjectID: p.projectID, Name: "Nightly release",
		Kind: core.TriggerKindSchedule, Enabled: true, Workflow: "release", WorkflowTrigger: &nightly,
		DaemonID: p.daemonID, Presets: map[string]string{}, Params: map[string]any{}, Config: cfg,
		CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, triggertest.Create(ctx, repo, p.schedule))
	p.webhook = &core.Trigger{
		ID: uuid.NewString(), UserID: p.userID, ProjectID: p.projectID, Name: "Release on push",
		Kind: core.TriggerKindWebhook, Enabled: true, Workflow: "release", Message: "release",
		// A filter this event never matches: a broken definition must be
		// refused, not reported as a filter miss.
		Filter:   `trigger.payload.ref == "refs/heads/never"`,
		DaemonID: p.daemonID, Presets: map[string]string{}, Params: map[string]any{}, Config: json.RawMessage(`{}`),
		CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, triggertest.Create(ctx, repo, p.webhook))
	return p
}

// push syncs release.yaml (as content) from cicd's control-plane checkout.
func (p *provenanceProject) push(t *testing.T, at int64, content string) {
	t.Helper()
	p.pushOn(t, at, content, "main")
}

// pushOn is push from a checkout of branch.
func (p *provenanceProject) pushOn(t *testing.T, at int64, content, branch string) {
	t.Helper()
	wj, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredWorkflow{{Slug: "release", Name: "release", RelativePath: provenancePath, YAMLContent: content}})
	require.NoError(t, err)
	sj, err := projectconfig.EncodeCatalogJSON([]projectconfig.SyncedRepoState{
		{Repo: "", Branch: "main", Commit: provenanceCommit, DefaultBranch: "main"},
		{Repo: "control-plane", Branch: branch, Commit: provenanceCommit, DefaultBranch: "main"},
	})
	require.NoError(t, err)
	db.HoldProjectOnMachineForTest(t, p.repo, p.projectID, p.daemonID)
	_, err = machinecatalog.NewFromORM(p.repo.ORM(), p.repo).SyncProjectConfigSnapshot(p.ctx, &db.ProjectConfigRecord{
		ProjectID: p.projectID, DaemonID: p.daemonID, ProjectWorkflowsJSON: wj, RepoStatesJSON: sj, PushedAt: time.UnixMilli(at).UTC(),
	}, false, nil)

	require.NoError(t, err)
}

func (p *provenanceProject) workflows() LaunchWorkflows {
	return LaunchWorkflows{Repo: p.pins, Pinner: p.pins}
}

func (p *provenanceProject) fire(t *testing.T, launcher *fakeLauncher) (*FireOutput, error) {
	t.Helper()
	return NewFirer(NewStores(p.repo), launcher).WithWorkflows(p.workflows()).Fire(p.ctx, FireRequest{
		TriggerID: p.schedule.ID, FireWorkflowID: "fire-" + uuid.NewString(), ScheduledAt: time.Now().UTC().Truncate(time.Second),
	})
}

// assertProvenance checks def names the file, machine, branch, commit and
// version that content is.
func (p *provenanceProject) assertProvenance(t *testing.T, def *core.TriggerEventDefinition, content string) {
	t.Helper()
	require.NotNil(t, def, "the firing records which definition it resolved")
	assert.Equal(t, "release", def.Workflow)
	assert.Equal(t, "project", def.Source)
	assert.Equal(t, provenancePath, def.Path)
	assert.Equal(t, p.daemonID, def.DaemonID)
	assert.Equal(t, "cicd", def.Machine)
	assert.Equal(t, "control-plane", def.Repo)
	assert.Equal(t, "main", def.Branch)
	assert.Equal(t, provenanceCommit, def.Commit)
	assert.False(t, def.Dirty)
	assert.Equal(t, projectconfig.DefinitionHash([]byte(content)), def.ContentHash)
}

// Every firing records the definition it resolved: which machine's copy of
// which file, at which branch and commit, and which version of it (the
// content hash). It rides on the launched event row and reads back from the
// store and the API.
func TestFiringRecordsTheDefinitionItResolved(t *testing.T) {
	p := newProvenanceProject(t)
	launcher := &fakeLauncher{}
	out, err := p.fire(t, launcher)
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), out.Outcome)
	calls := launcher.snapshot()
	require.Len(t, calls, 1)
	def := calls[0].Event.Definition
	p.assertProvenance(t, def, provenanceWorkflow)
	assert.Empty(t, def.Error)
	require.NotEmpty(t, def.CatalogPin, "the fire pinned the catalog it described")
	assert.Equal(t, def.CatalogPin, calls[0].Spec.CatalogPin, "and launches its run on that snapshot")
	assert.Equal(t, "machine cicd at "+provenancePath+" @ main 1a2b3c4, clean (sha256 "+def.ContentHash[:12]+")", def.Describe())

	// The row the launcher writes from it reads back with it.
	row := &core.TriggerEvent{
		ID: uuid.NewString(), TriggerID: &p.schedule.ID, UserID: p.userID, Kind: core.TriggerEventKindSchedule,
		DedupeKey: uuid.NewString(), OccurredAt: time.Now().UTC(), Payload: map[string]any{},
		Outcome: core.TriggerEventSkipped, Definition: def,
	}
	created, err := rowreads.Of(p.repo).CreateTriggerEvent(p.ctx, row)
	require.NoError(t, err)
	require.True(t, created)
	stored, err := rowreads.Of(p.repo).GetTriggerEventByDedupe(p.ctx, row.Kind, row.DedupeKey)
	require.NoError(t, err)
	assert.Equal(t, def, stored.Definition)
	wire, err := EventToProto(stored)
	require.NoError(t, err)
	assert.Equal(t, provenancePath, wire.GetDefinition().GetPath())
	assert.Equal(t, provenanceCommit, wire.GetDefinition().GetCommit())
	assert.Equal(t, def.ContentHash, wire.GetDefinition().GetContentHash())
	assert.Equal(t, def.Describe(), wire.GetDefinition().GetSummary())
}

// The newest version of the file does not parse, or parses and does not
// validate: the firing is refused and recorded as refused, naming the file,
// the error and the commit. It never launches, never reads as a skip, and
// never runs another version in its place.
func TestFiringAgainstABrokenDefinitionIsRefused(t *testing.T) {
	for name, content := range map[string]string{
		"does not parse":    "name: release\nentry: [a\n",
		"does not validate": strings.Replace(provenanceWorkflow, "entry: [a]", "entry: [b]", 1),
	} {
		t.Run(name, func(t *testing.T) {
			p := newProvenanceProject(t)
			p.push(t, 2000, content)

			launcher := &fakeLauncher{}
			out, err := p.fire(t, launcher)
			require.Error(t, err, "a refused fire is final, not retried")
			assert.Nil(t, out)
			assert.Empty(t, launcher.snapshot(), "nothing launched: no older version runs in its place")

			failed := core.TriggerEventFailed
			ev, err := store.GetLatestTriggerEvent(p.ctx, p.repo.ORM(), p.schedule.ID, &failed)
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(ev.OutcomeDetail, "refused: "), ev.OutcomeDetail)
			assert.Contains(t, ev.OutcomeDetail, provenancePath)
			assert.Contains(t, ev.OutcomeDetail, "main 1a2b3c4")
			p.assertProvenance(t, ev.Definition, content)
			assert.True(t, ev.Definition.Broken())
			if name == "does not parse" {
				assert.Contains(t, ev.Definition.Error, "does not parse")
			} else {
				assert.NotContains(t, ev.Definition.Error, "does not parse")
				assert.Contains(t, ev.Definition.Error, "unknown node 'b'")
			}
		})
	}
}

// An inbound event against a broken definition is recorded at intake as
// refused, with the definition, before its filter is read: a broken file
// never reads as "did not match". Its fire, if one is already pending, is
// refused the same way and stamped with what it re-read.
func TestInboundEventAgainstABrokenDefinitionIsRefused(t *testing.T) {
	p := newProvenanceProject(t)
	const broken = "name: release\nentry: [a\n"
	p.push(t, 2000, broken)

	starter := &recordingStarter{}
	intake := NewIntake(NewStores(p.repo), starter, "").WithWorkflows(p.workflows())
	res, err := intake.Accept(p.ctx, p.webhook, InboundEvent{
		Kind: core.TriggerEventKindWebhook, DedupeKey: p.webhook.ID + ":d1",
		Payload: map[string]any{"ref": "refs/heads/main"},
		Sender:  &core.TriggerSender{Kind: core.TriggerSenderKindWebhook, ID: "token", Verified: true},
	}, AcceptOptions{})
	require.NoError(t, err)
	assert.Equal(t, core.TriggerEventFailed, res.Outcome)
	assert.True(t, strings.HasPrefix(res.Detail, "refused: "), res.Detail)
	assert.Empty(t, starter.starts, "a refused event starts no fire")
	ev, err := rowreads.Of(p.repo).GetTriggerEventByDedupe(p.ctx, core.TriggerEventKindWebhook, p.webhook.ID+":d1")
	require.NoError(t, err)
	p.assertProvenance(t, ev.Definition, broken)

	// An event accepted while the file was valid fires after it broke.
	p.push(t, 3000, provenanceWorkflow)
	pending := &core.TriggerEvent{
		ID: uuid.NewString(), TriggerID: &p.webhook.ID, UserID: p.userID, Kind: core.TriggerEventKindWebhook,
		DedupeKey: p.webhook.ID + ":d2", OccurredAt: time.Now().UTC(), Payload: map[string]any{},
		Sender:  &core.TriggerSender{Kind: core.TriggerSenderKindWebhook, ID: "token", Verified: true},
		Outcome: core.TriggerEventPending, CreatedAt: time.Now().UTC(),
	}
	created, err := rowreads.Of(p.repo).CreateTriggerEvent(p.ctx, pending)
	require.NoError(t, err)
	require.True(t, created)
	p.push(t, 4000, broken)
	launcher := &fakeLauncher{}
	_, err = NewEventFirer(NewStores(p.repo), launcher).WithWorkflows(p.workflows()).Fire(p.ctx, EventFireInput{
		TriggerID: p.webhook.ID, Kind: core.TriggerEventKindWebhook, DedupeKey: pending.DedupeKey,
	})
	require.Error(t, err)
	assert.Empty(t, launcher.snapshot())
	settled, err := rowreads.Of(p.repo).GetTriggerEventByDedupe(p.ctx, core.TriggerEventKindWebhook, pending.DedupeKey)
	require.NoError(t, err)
	assert.Equal(t, core.TriggerEventFailed, settled.Outcome)
	assert.True(t, strings.HasPrefix(settled.OutcomeDetail, "refused: "), settled.OutcomeDetail)
	p.assertProvenance(t, settled.Definition, broken)
}

// The machine pushes the same bytes from another branch after the fire pinned
// its catalog: the definition is attributed from the snapshot (the branch it
// was pinned at), never from the machine's later push.
func TestPinnedDefinitionIsAttributedFromItsSnapshot(t *testing.T) {
	p := newProvenanceProject(t)
	pin, err := p.pins.PinProjectCatalog(p.ctx, db.CatalogPinScope{ProjectID: p.projectID, DaemonID: p.daemonID, UserID: p.userID})
	require.NoError(t, err)
	p.pushOn(t, 2000, provenanceWorkflow, "feat/x")

	def, err := LaunchWorkflows{Repo: p.pins, Pinner: p.pins, CatalogPin: pin}.TriggerDefinition(p.ctx, p.schedule)
	require.NoError(t, err)
	p.assertProvenance(t, def, provenanceWorkflow)
	assert.Equal(t, "main", def.Branch, "the snapshot's branch, not the later push's")
	assert.Equal(t, pin, def.CatalogPin)
}

// A fire launched against snapshot A (its chat committed, the start failed).
// The file is then pushed broken. The retry resumes the recorded launch: it
// reads its declaration in A and relaunches on A, instead of resolving the
// broken push and failing the run that was already admitted.
func TestResumedFireRelaunchesOnTheRecordedSnapshot(t *testing.T) {
	p := newProvenanceProject(t)
	first := &fakeLauncher{}
	req := FireRequest{TriggerID: p.schedule.ID, FireWorkflowID: "fire-" + uuid.NewString(), ScheduledAt: time.Now().UTC().Truncate(time.Second)}
	_, err := NewFirer(NewStores(p.repo), first).WithWorkflows(p.workflows()).Fire(p.ctx, req)
	require.NoError(t, err)
	recorded := first.snapshot()[0].Event
	require.NotEmpty(t, recorded.Definition.CatalogPin)
	// What the launcher committed before its Temporal start failed.
	row := &core.TriggerEvent{
		ID: uuid.NewString(), TriggerID: &p.schedule.ID, UserID: p.userID, Kind: core.TriggerEventKindSchedule,
		DedupeKey: req.FireWorkflowID, OccurredAt: req.ScheduledAt, Payload: recorded.Payload,
		Outcome: core.TriggerEventLaunched, Definition: recorded.Definition,
	}
	created, err := rowreads.Of(p.repo).CreateTriggerEvent(p.ctx, row)
	require.NoError(t, err)
	require.True(t, created)

	p.push(t, 2000, "name: release\nentry: [a\n")
	retry := &fakeLauncher{}
	_, err = NewFirer(NewStores(p.repo), retry).WithWorkflows(p.workflows()).Fire(p.ctx, req)
	require.NoError(t, err, "the resumed fire reads its recorded snapshot, not the broken push")
	calls := retry.snapshot()
	require.Len(t, calls, 1)
	assert.Equal(t, recorded.Definition.CatalogPin, calls[0].Spec.CatalogPin, "relaunched on the recorded snapshot")
	assert.Equal(t, recorded.Definition, calls[0].Event.Definition)
}

// A pool-bound trigger names no machine of its own; its runs read the pool's
// agreed catalog through the member bindPoolCatalog chose
// (Trigger.CatalogDaemonID). Its firing describes and pins that member's
// catalog, not the union, where another machine's newer copy of the file
// would win.
func TestPoolBoundFiringPinsTheAgreedMembersCatalog(t *testing.T) {
	p := newProvenanceProject(t)
	other, host := uuid.NewString(), "laptop"
	require.NoError(t, rowreads.Of(p.repo).UpsertDaemon(p.ctx, &db.Daemon{ID: other, UserID: p.userID, Hostname: &host}))
	newer := strings.Replace(provenanceWorkflow, "args: {title: ok}", "args: {title: newer}", 1)
	wj, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredWorkflow{{Slug: "release", Name: "release", RelativePath: provenancePath, YAMLContent: newer}})
	require.NoError(t, err)
	db.HoldProjectOnMachineForTest(t, p.repo, p.projectID, other)
	_, err = machinecatalog.NewFromORM(p.repo.ORM(), p.repo).SyncProjectConfigSnapshot(p.ctx, &db.ProjectConfigRecord{
		ProjectID: p.projectID, DaemonID: other, ProjectWorkflowsJSON: wj, PushedAt: time.UnixMilli(5000).UTC(),
	}, false, nil)

	require.NoError(t, err)

	bound := *p.schedule
	bound.DaemonID, bound.MachinePoolID, bound.CatalogDaemonID = "", "pool-1", p.daemonID
	def, err := p.workflows().FiringDefinition(p.ctx, &bound)
	require.NoError(t, err)
	p.assertProvenance(t, def, provenanceWorkflow)
	pinned, found, err := p.pins.GetPinnedProjectCatalog(p.ctx, def.CatalogPin)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, p.daemonID, pinned.DaemonID, "pinned from the agreed member, not the union")
}

// A firing pins through the Pinner its LaunchWorkflows declares, and only
// through it: a store that could pin is not asked for it by assertion.
func TestFiringPinsThroughItsDeclaredPinnerOnly(t *testing.T) {
	p := newProvenanceProject(t)

	unpinned, err := LaunchWorkflows{Repo: p.pins}.FiringDefinition(p.ctx, p.schedule)
	require.NoError(t, err)
	require.NotNil(t, unpinned)
	assert.Empty(t, unpinned.CatalogPin, "no Pinner: the live catalog is described and nothing is pinned")

	pinned, err := p.workflows().FiringDefinition(p.ctx, p.schedule)
	require.NoError(t, err)
	require.NotEmpty(t, pinned.CatalogPin, "the declared Pinner pins the catalog the firing decides against")
	_, found, err := p.pins.GetPinnedProjectCatalog(p.ctx, pinned.CatalogPin)
	require.NoError(t, err)
	assert.True(t, found)
}
