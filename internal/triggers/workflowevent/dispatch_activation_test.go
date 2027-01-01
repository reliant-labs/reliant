// Copyright (c) 2025 Reliant Labs
package workflowevent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// reactorYAML declares a workflow_event trigger on code-review failures and
// maps the failed run's chat id into an input.
const reactorYAML = `name: reactor
inputs:
  failed_chat:
    type: string
    default: ""
triggers:
  - name: on-review-failure
    workflow_event: {workflows: [code-review], outcomes: [failed]}
    filter: "trigger.payload.workflow_name == 'code-review'"
    inputs:
      failed_chat: "{{ trigger.payload.chat_id }}"
entry: [echo]
nodes:
  - id: echo
    type: run
    command: "echo hi"
`

func (f *fixture) saveDeclaringWorkflow(slug, yaml string) {
	f.t.Helper()
	ctx := context.Background()
	if existing, err := workflowdraftstest.New(f.t, f.repo).GetWorkflowDraftBySlug(ctx, f.userID, slug); err == nil && existing != nil {
		require.NoError(f.t, workflowdraftstest.New(f.t, f.repo).UpdateWorkflowDraftDefinition(ctx, existing.ID, slug, slug, yaml, db.WorkflowDraftStatusComplete))
		return
	}
	now := time.Now().UTC()
	require.NoError(f.t, workflowdraftstest.New(f.t, f.repo).CreateWorkflowDraft(ctx, &db.WorkflowDraft{
		ID: uuid.NewString(), UserID: f.userID, Name: slug, Slug: slug, Definition: yaml,
		Status: db.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now, Version: 1,
	}))
}

// addActivation stores an activation of a declared workflow_event trigger,
// with the projection activation would have written.
func (f *fixture) addActivation(workflow, declared string, src Source) *core.Trigger {
	f.t.Helper()
	return f.addNamedActivation("my "+declared, workflow, declared, src, nil)
}

// addNamedActivation is addActivation for a second activation of the same
// declaration: names are unique per user and project.
func (f *fixture) addNamedActivation(name, workflow, declared string, src Source, params map[string]any) *core.Trigger {
	f.t.Helper()
	config, err := json.Marshal(src)
	require.NoError(f.t, err)
	now := time.Now().UTC()
	tr := &core.Trigger{
		ID: uuid.NewString(), UserID: f.userID, ProjectID: f.projectID, Name: name,
		Kind: core.TriggerKindWorkflowEvent, Enabled: true, Workflow: workflow, WorkflowTrigger: &declared,
		Message: "react to the failure", DaemonID: f.daemonID, Config: config, Params: params,
		CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(f.t, triggertest.Create(context.Background(), f.repo, tr))
	return tr
}

func TestDispatch_ActivationFiresWithItsDeclaredInputs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.dispatcher.WithWorkflows(pinnedWorkflows(t, f.repo))
	f.saveDeclaringWorkflow("reactor", reactorYAML)
	tr := f.addActivation("reactor", "on-review-failure", Source{Workflows: []string{"code-review"}, Outcomes: []string{"failed"}})

	source := f.humanRun("code-review")
	results, err := f.dispatcher.Dispatch(ctx, f.finish(source, core.RunEventFailed))
	require.NoError(t, err)
	launched := launchedChat(t, results, tr.ID)

	launchEv, err := store.GetTriggerEventByChatID(ctx, f.repo.ORM(), launched)
	require.NoError(t, err)
	start, _ := launchEv.Payload["start"].(map[string]any)
	params, _ := start["params"].(map[string]any)
	assert.Equal(t, source, params["failed_chat"], "the declared input carries the failed run's chat id")
}

// The declaration's source is what matches, read now: an edit narrowing the
// outcomes takes effect on the next event without touching the row.
func TestDispatch_ActivationMatchesTheDeclarationNotItsProjection(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.dispatcher.WithWorkflows(pinnedWorkflows(t, f.repo))
	f.saveDeclaringWorkflow("reactor", reactorYAML)
	// A stale projection that would match "finished" too.
	tr := f.addActivation("reactor", "on-review-failure", Source{Workflows: []string{"code-review"}})

	results, err := f.dispatcher.Dispatch(ctx, f.finish(f.humanRun("code-review"), core.RunEventFinished))
	require.NoError(t, err)
	for _, r := range results {
		assert.NotEqual(t, tr.ID, r.TriggerID, "the declaration listens to failures only")
	}
	assert.Equal(t, 0, f.starter.count())
}

// A widened declaration must reach Dispatch even before its projection catches up.
func TestMayReach_StaleActivationProjectionCannotDiscardAMatch(t *testing.T) {
	for _, projection := range []Source{
		{Workflows: []string{"old-workflow"}, Outcomes: []string{"failed"}},
		{Workflows: []string{"code-review"}, Outcomes: []string{"finished"}},
	} {
		f := newFixture(t)
		f.dispatcher.WithWorkflows(pinnedWorkflows(t, f.repo))
		f.saveDeclaringWorkflow("reactor", reactorYAML)
		tr := f.addActivation("reactor", "on-review-failure", projection)
		ev := f.finish(f.humanRun("code-review"), core.RunEventFailed)
		require.True(t, MayReach([]*core.Trigger{tr}, ev))
		results, err := f.dispatcher.Dispatch(context.Background(), ev)
		require.NoError(t, err)
		assert.NotEmpty(t, launchedChat(t, results, tr.ID))
	}
}

// A declaration removed from the workflow: the activation records why on the
// events it used to match, and launches nothing.
func TestDispatch_BrokenActivationIsRecordedNotFired(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.dispatcher.WithWorkflows(pinnedWorkflows(t, f.repo))
	f.saveDeclaringWorkflow("reactor", reactorYAML)
	tr := f.addActivation("reactor", "on-review-failure", Source{Workflows: []string{"code-review"}, Outcomes: []string{"failed"}})
	f.saveDeclaringWorkflow("reactor", "name: reactor\nentry: [echo]\nnodes:\n  - id: echo\n    type: run\n    command: \"echo hi\"\n")

	results, err := f.dispatcher.Dispatch(ctx, f.finish(f.humanRun("code-review"), core.RunEventFailed))
	require.NoError(t, err)
	assert.Equal(t, 0, f.starter.count())
	var found bool
	for _, r := range results {
		if r.TriggerID == tr.ID {
			found = true
			assert.Equal(t, core.TriggerEventFailed, r.Outcome)
			assert.Contains(t, r.Detail, `no longer declares a trigger named "on-review-failure"`)
		}
	}
	assert.True(t, found, "the broken activation's verdict is recorded")
}

// A workflow_event declaration may read its activation's params in the
// filter and the inputs mapping: two activations of one declaration each
// react only to the workflows in their own list.
const scopedReactorYAML = `name: scoped-reactor
inputs:
  watch:
    type: array
    default: []
  failed_chat:
    type: string
    default: ""
  label:
    type: string
    default: ""
triggers:
  - name: on-failure
    workflow_event: {outcomes: [failed]}
    filter: "trigger.payload.workflow_name in trigger.activation.params.watch"
    inputs:
      failed_chat: "{{ trigger.payload.chat_id }}"
      label: "{{ trigger.activation.id }}"
entry: [echo]
nodes:
  - id: echo
    type: run
    command: "echo hi"
`

func TestDispatch_ActivationFilterAndInputsReadItsParams(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.dispatcher.WithWorkflows(pinnedWorkflows(t, f.repo))
	f.saveDeclaringWorkflow("scoped-reactor", scopedReactorYAML)

	failed := Source{Outcomes: []string{"failed"}}
	reviews := f.addNamedActivation("reviews", "scoped-reactor", "on-failure", failed, map[string]any{"watch": []any{"code-review"}})
	builds := f.addNamedActivation("builds", "scoped-reactor", "on-failure", failed, map[string]any{"watch": []any{"nightly-build"}})

	source := f.humanRun("code-review")
	results, err := f.dispatcher.Dispatch(ctx, f.finish(source, core.RunEventFailed))
	require.NoError(t, err)

	byTrigger := map[string]core.TriggerEventOutcome{}
	for _, r := range results {
		byTrigger[r.TriggerID] = r.Outcome
	}
	assert.Equal(t, core.TriggerEventLaunched, byTrigger[reviews.ID], "code-review is in this activation's own list")
	assert.Equal(t, core.TriggerEventSkipped, byTrigger[builds.ID], "and not in the other's")

	launchEv, err := store.GetTriggerEventByChatID(ctx, f.repo.ORM(), launchedChat(t, results, reviews.ID))
	require.NoError(t, err)
	start, _ := launchEv.Payload["start"].(map[string]any)
	params, _ := start["params"].(map[string]any)
	assert.Equal(t, reviews.ID, params["label"], "an inputs mapping reads trigger.activation.id")
	assert.Equal(t, source, params["failed_chat"])
}

// The setting is the declaration's, not the copy the activation's row holds.
func TestDispatch_ActivationTakesEndUserRunsFromItsDeclaration(t *testing.T) {
	for name, declared := range map[string]bool{"declared on": true, "declared off": false} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.dispatcher.WithWorkflows(pinnedWorkflows(t, f.repo))
			// A run for an end user has no machine: its workflow needs none.
			definition := strings.Replace(reactorYAML, "type: run\n    command: \"echo hi\"",
				"type: save_message\n    args: {role: assistant, content: noted}", 1)
			if declared {
				definition = strings.Replace(definition, "outcomes: [failed]}", "outcomes: [failed], end_user_runs: true}", 1)
			}
			f.saveDeclaringWorkflow("reactor", definition)
			tr := f.addActivation("reactor", "on-review-failure",
				Source{Workflows: []string{"code-review"}, Outcomes: []string{"failed"}, EndUserRuns: !declared})
			// It also fires only a trigger with no machine.
			tr.DaemonID, tr.NoMachine = "", true
			require.NoError(t, triggertest.Update(context.Background(), f.repo, tr))
			ev := f.finish(f.humanRun("code-review"), core.RunEventFailed)
			runevents.MarkEndUserRun(ev.Payload, true)

			res := dispatchOne(t, f.dispatcher, ev, tr)

			if declared {
				assert.Equal(t, core.TriggerEventLaunched, res.Outcome, res.Detail)
				return
			}
			assert.Equal(t, core.TriggerEventSkipped, res.Outcome)
			assert.Equal(t, endUserRunSkipped, res.Detail)
		})
	}
}
