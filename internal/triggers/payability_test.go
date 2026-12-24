// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

func TestModelSelectorDecodesValue(t *testing.T) {
	selector, ok := modelSelector(map[string]any{"id": "claude-4.6-opus", "tags": []any{"fast"}})
	require.True(t, ok)
	assert.Equal(t, "claude-4.6-opus", string(selector.ID))
	assert.Equal(t, []string{"fast"}, selector.Tags)
	_, ok = modelSelector(map[string]any{"id": 123})
	assert.False(t, ok)
}

type recordingNotices struct {
	mu   sync.Mutex
	keys map[string]*core.InboxNotice
}

func (n *recordingNotices) InsertInboxNotice(_ context.Context, notice *core.InboxNotice) (string, bool, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.keys == nil {
		n.keys = map[string]*core.InboxNotice{}
	}
	if old, ok := n.keys[notice.DedupeKey]; ok {
		return old.ID, false, nil
	}
	n.keys[notice.DedupeKey] = notice
	return notice.ID, true, nil
}

type noPrefs struct{ rows []*core.Setting }

func (p noPrefs) ListSettingsByKey(context.Context, string, string) ([]*core.Setting, error) {
	return p.rows, nil
}

// sources is the owner's accounts, and how often they were read.
type sources struct {
	drivers []models.DriverID
	orgGave bool
	err     error
	reads   int
	scopes  []drivers.Scope
}

func (s *sources) lookup(_ context.Context, scope drivers.Scope) (models.AvailableDrivers, error) {
	s.reads++
	s.scopes = append(s.scopes, scope)
	out := models.AvailableDrivers{Drivers: map[models.DriverID]models.DriverConfig{}, OrgGave: s.orgGave}
	for _, id := range s.drivers {
		out.Drivers[id] = models.DriverConfig{DriverID: id, APIKey: "key", Enabled: true}
	}
	return out, s.err
}

// A workflow with two model inputs of different providers, one in a group.
const twoModels = `name: nightly-report
title: Nightly report
inputs:
  model:
    type: model
    default: {id: claude-4.6-opus}
  review:
    type: group
    inputs:
      model:
        type: model
        default: {id: gpt-5.5}
entry: done
nodes:
  - id: done
    run: "true"
`

const noModels = `name: sync-labels
inputs:
  depth:
    type: integer
    default: 2
entry: done
nodes:
  - id: done
    run: "true"
`

// A model written on a node is not an input: it is the run's to resolve.
const literalOnNode = `name: fixed-model
entry: think
nodes:
  - id: think
    type: call_llm
    args:
      model: {id: claude-4.6-opus}
`

type yamlWorkflow struct {
	t    *testing.T
	yaml string
}

func (w yamlWorkflow) ResolveRunWorkflow(context.Context, string, string, string) (*reliantv1.Workflow, error) {
	wf, err := wfyaml.ParseWorkflow([]byte(w.yaml))
	require.NoError(w.t, err)
	return wf, nil
}

type payCase struct {
	repo     *fakeRepo
	trigger  *core.Trigger
	launcher *fakeLauncher
	notices  *recordingNotices
	sources  *sources
	firer    *Firer
	ctx      context.Context
}

func newPayCase(t *testing.T, workflow string, has *sources, mutate func(*core.Trigger)) *payCase {
	require.NoError(t, models.InitGlobalRegistryWithUserConfig(nil))
	c := &payCase{repo: newFakeRepo(), launcher: &fakeLauncher{}, notices: &recordingNotices{}, sources: has, ctx: context.Background()}
	c.trigger = testTrigger(t, func(tr *core.Trigger, _ *core.ScheduleConfig) {
		tr.Name = "report"
		tr.Workflow = "nightly-report"
		tr.Presets = nil
		tr.Params = nil
		if mutate != nil {
			mutate(tr)
		}
	})
	c.repo.triggers[c.trigger.ID] = c.trigger
	c.firer = NewFirer(c.repo, c.launcher).
		WithWorkflows(yamlWorkflow{t: t, yaml: workflow}).
		WithPayabilityCheck(has.lookup, noPrefs{}, c.notices)
	return c
}

func (c *payCase) fire(t *testing.T, slot string, manual bool) *FireOutput {
	req := fireReq(c.trigger.ID)
	req.FireWorkflowID += slot
	req.Manual = manual
	out, err := c.firer.Fire(c.ctx, req)
	require.NoError(t, err)
	return out
}

// A scheduled run none of whose models the owner can pay for is skipped with
// one line on the firing and one Inbox notice a week, never launched to fail.
func TestFireSkipsARunNobodyCanPayFor(t *testing.T) {
	c := newPayCase(t, twoModels, &sources{}, nil)

	out := c.fire(t, "", false)
	assert.Equal(t, string(core.TriggerEventSkipped), out.Outcome)
	assert.Empty(t, c.launcher.snapshot())
	events := c.repo.eventsFor(c.trigger.ID)
	require.Len(t, events, 1)
	assert.Contains(t, events[0].OutcomeDetail, "none of your AI accounts or Reliant credit can run Nightly report")
	assert.Contains(t, events[0].OutcomeDetail, "claude-4.6-opus or gpt-5.5")
	assert.NotContains(t, events[0].OutcomeDetail, "\n")
	assert.Equal(t, "UTC", events[0].Payload["timezone"])
	assert.Equal(t, 1, c.sources.reads, "one account lookup, however many model inputs")

	require.Len(t, c.notices.keys, 1)
	for _, n := range c.notices.keys {
		assert.Equal(t, "Nightly report was skipped", n.Title)
		assert.Equal(t, "nightly-report", n.WorkflowName)
		assert.Equal(t, "/settings/ai", n.Link)
		assert.Equal(t, events[0].OutcomeDetail, n.BodyMD)
	}

	c.fire(t, "-next", false)
	assert.Len(t, c.notices.keys, 1, "a second skip in the week tells nobody again")

	c.firer.payable.now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
	c.fire(t, "-next-week", false)
	assert.Len(t, c.notices.keys, 2)
}

const declaredDaily = `name: nightly-report
title: Nightly report
inputs:
  model:
    type: model
    default: {id: claude-4.6-opus}
triggers:
  - name: daily
    schedule: {cron: ["0 9 * * *"]}
%sentry: done
nodes:
  - id: done
    run: "true"
`

// An org_only automation somebody set up reaches the launcher, which pauses it
// and tells the org's admins. One Reliant turned on (enabled_by_default) is
// skipped instead, stays enabled, and runs once the org can pay.
func TestOrgOnlyFiringOfADefaultActivationIsSkipped(t *testing.T) {
	activation := func(tr *core.Trigger) {
		name, org := "daily", "org-1"
		tr.WorkflowTrigger, tr.OrgID = &name, &org
		tr.UnattendedFunding = core.UnattendedFundingOrgOnly
	}
	// The creator is a live member of the org: a fire asks before it launches.
	member := authz.WithMembership(context.Background(), memberOf("org-1"))

	chosen := newPayCase(t, fmt.Sprintf(declaredDaily, ""), &sources{}, activation)
	chosen.ctx = member
	assert.Equal(t, string(core.TriggerEventLaunched), chosen.fire(t, "", false).Outcome)
	require.Len(t, chosen.launcher.snapshot(), 1)
	assert.True(t, chosen.launcher.snapshot()[0].Spec.OrgAccountsOnly)
	assert.Zero(t, chosen.sources.reads)
	assert.Empty(t, chosen.notices.keys)

	has := &sources{}
	c := newPayCase(t, fmt.Sprintf(declaredDaily, "    enabled_by_default: true\n"), has, activation)
	c.ctx = member
	for _, slot := range []string{"", "-next"} {
		assert.Equal(t, string(core.TriggerEventSkipped), c.fire(t, slot, false).Outcome)
	}
	assert.Empty(t, c.launcher.snapshot())
	assert.True(t, c.trigger.Enabled)
	assert.Zero(t, c.repo.pauses)
	require.Len(t, c.notices.keys, 1)
	for _, n := range c.notices.keys {
		assert.Contains(t, n.BodyMD, "your organization has no AI account that can run Nightly report")
	}
	require.NotEmpty(t, has.scopes)
	assert.True(t, has.scopes[0].OrgFundedOnly(), "judged by the org's sources alone")

	has.drivers = []models.DriverID{"anthropic"}
	assert.Equal(t, string(core.TriggerEventLaunched), c.fire(t, "-funded", false).Outcome)
	assert.Len(t, c.launcher.snapshot(), 1)

	// The launcher refuses an org-held run when any model is unservable, so
	// one servable model of two is not enough for this one.
	two := strings.Replace(twoModels, "entry: done", "triggers:\n  - name: daily\n    schedule: {cron: [\"0 9 * * *\"]}\n    enabled_by_default: true\nentry: done", 1)
	partly := newPayCase(t, two, &sources{drivers: []models.DriverID{"openai"}, orgGave: true}, activation)
	partly.ctx = member
	assert.Equal(t, string(core.TriggerEventSkipped), partly.fire(t, "", false).Outcome)
	assert.Empty(t, partly.launcher.snapshot())
}

// One servable model of two leaves the run to decide: a workflow may tolerate
// a failed step.
func TestFireRunsWhenOneModelCanBeServed(t *testing.T) {
	c := newPayCase(t, twoModels, &sources{drivers: []models.DriverID{"openai"}}, nil)
	out := c.fire(t, "", false)
	assert.Equal(t, string(core.TriggerEventLaunched), out.Outcome)
	assert.Empty(t, c.notices.keys)
}

// The params the trigger sets are what is judged, a group's included.
func TestPayabilityJudgesTheEffectiveValues(t *testing.T) {
	c := newPayCase(t, twoModels, &sources{drivers: []models.DriverID{"openai"}}, func(tr *core.Trigger) {
		tr.Params = map[string]any{"review": map[string]any{"model": map[string]any{"id": "claude-4.6-opus"}}}
	})
	assert.Equal(t, string(core.TriggerEventSkipped), c.fire(t, "", false).Outcome)
}

func TestPayabilityLeavesTheRunToDecide(t *testing.T) {
	for name, tc := range map[string]struct {
		workflow string
		has      *sources
		mutate   func(*core.Trigger)
		manual   bool
		reads    int
	}{
		"no model inputs":          {workflow: noModels, has: &sources{}},
		"a model only on a node":   {workflow: literalOnNode, has: &sources{}},
		"a failed lookup":          {workflow: twoModels, has: &sources{err: errors.New("store down")}, reads: 1},
		"a manual fire":            {workflow: twoModels, has: &sources{}, manual: true},
		"an org-only trigger":      {workflow: twoModels, has: &sources{}, mutate: func(tr *core.Trigger) { tr.UnattendedFunding = core.UnattendedFundingOrgOnly }},
		"a preset may set a model": {workflow: strings.Replace(twoModels, "default: {id: gpt-5.5}", "description: no default", 1), has: &sources{}, mutate: func(tr *core.Trigger) { tr.Presets = map[string]string{"review": "cheap"} }},
		// No account pays for one, so none is even read.
		"a local model": {workflow: twoModels, has: &sources{}, mutate: func(tr *core.Trigger) {
			tr.Params = map[string]any{"model": map[string]any{"id": "llama@local"}}
		}},
		"a model no registry knows": {workflow: twoModels, has: &sources{}, reads: 1, mutate: func(tr *core.Trigger) {
			tr.Params = map[string]any{"model": map[string]any{"id": "no-such-model"}}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			c := newPayCase(t, tc.workflow, tc.has, tc.mutate)
			out := c.fire(t, "", tc.manual)
			assert.Equal(t, string(core.TriggerEventLaunched), out.Outcome)
			assert.Len(t, c.launcher.snapshot(), 1)
			assert.Empty(t, c.notices.keys)
			assert.Equal(t, tc.reads, tc.has.reads, "account lookups")
		})
	}
}
