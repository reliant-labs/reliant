// Copyright (c) 2025 Reliant Labs
package triggerspec

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

func TestFromWorkflowTriggerAgreesWithFromDefinition(t *testing.T) {
	// One rule set: a declaration is valid exactly when the same source on a
	// stored trigger would be.
	every := "1h"
	cases := []struct {
		name string
		wt   *reliantv1.WorkflowTrigger
		def  *reliantv1.TriggerDefinition
		kind core.TriggerKind
		err  string
	}{
		{
			name: "schedule",
			wt:   &reliantv1.WorkflowTrigger{Source: &reliantv1.WorkflowTrigger_Schedule{Schedule: &reliantv1.ScheduleSource{Cron: []string{"0 9 * * *"}}}},
			def:  &reliantv1.TriggerDefinition{Source: &reliantv1.TriggerDefinition_Schedule{Schedule: &reliantv1.ScheduleSource{Cron: []string{"0 9 * * *"}}}},
			kind: core.TriggerKindSchedule,
		},
		{
			name: "bad cron",
			wt:   &reliantv1.WorkflowTrigger{Source: &reliantv1.WorkflowTrigger_Schedule{Schedule: &reliantv1.ScheduleSource{Cron: []string{"0 9 * *"}}}},
			def:  &reliantv1.TriggerDefinition{Source: &reliantv1.TriggerDefinition_Schedule{Schedule: &reliantv1.ScheduleSource{Cron: []string{"0 9 * *"}}}},
			err:  "want 5 fields",
		},
		{
			name: "bad timezone",
			wt:   &reliantv1.WorkflowTrigger{Source: &reliantv1.WorkflowTrigger_Schedule{Schedule: &reliantv1.ScheduleSource{Interval: &every, Timezone: "Mars/Olympus"}}},
			def:  &reliantv1.TriggerDefinition{Source: &reliantv1.TriggerDefinition_Schedule{Schedule: &reliantv1.ScheduleSource{Interval: &every, Timezone: "Mars/Olympus"}}},
			err:  "unknown IANA time zone",
		},
		{
			name: "webhook",
			wt:   &reliantv1.WorkflowTrigger{Source: &reliantv1.WorkflowTrigger_Webhook{Webhook: &reliantv1.WebhookSource{}}},
			def:  &reliantv1.TriggerDefinition{Source: &reliantv1.TriggerDefinition_Webhook{Webhook: &reliantv1.WebhookSource{}}},
			kind: core.TriggerKindWebhook,
		},
		{
			name: "integration without events",
			wt:   &reliantv1.WorkflowTrigger{Source: &reliantv1.WorkflowTrigger_Integration{Integration: &reliantv1.IntegrationSource{Integration: "github"}}},
			def:  &reliantv1.TriggerDefinition{Source: &reliantv1.TriggerDefinition_Integration{Integration: &reliantv1.IntegrationSource{Integration: "github"}}},
			err:  "at least one event",
		},
		{
			name: "workflow event",
			wt:   &reliantv1.WorkflowTrigger{Source: &reliantv1.WorkflowTrigger_WorkflowEvent{WorkflowEvent: &reliantv1.WorkflowEventSource{Outcomes: []string{"failed"}}}},
			def:  &reliantv1.TriggerDefinition{Source: &reliantv1.TriggerDefinition_WorkflowEvent{WorkflowEvent: &reliantv1.WorkflowEventSource{Outcomes: []string{"failed"}}}},
			kind: core.TriggerKindWorkflowEvent,
		},
		{
			name: "no source",
			wt:   &reliantv1.WorkflowTrigger{},
			def:  &reliantv1.TriggerDefinition{},
			err:  "a source is required",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fromWT, wtErr := FromWorkflowTrigger(tc.wt)
			fromDef, defErr := FromDefinition(tc.def)
			if tc.err != "" {
				require.Error(t, wtErr)
				require.Error(t, defErr)
				assert.Contains(t, wtErr.Error(), tc.err)
				assert.Contains(t, defErr.Error(), tc.err)
				var cfgErr *ConfigError
				assert.ErrorAs(t, wtErr, &cfgErr)
				return
			}
			require.NoError(t, wtErr)
			require.NoError(t, defErr)
			assert.Equal(t, tc.kind, fromWT.Kind)
			assert.Equal(t, fromDef, fromWT)
		})
	}
}

func TestFromDefinitionRefusesAnUnresolvedWorkflowTrigger(t *testing.T) {
	_, err := FromDefinition(&reliantv1.TriggerDefinition{Source: &reliantv1.TriggerDefinition_WorkflowTrigger{WorkflowTrigger: "nightly"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "resolve it against the workflow")
}

func TestValidateScheduleAppliesDefaults(t *testing.T) {
	spec, err := ResolveSchedule(core.ScheduleConfig{Cron: []string{" 0 9 * * 1-5 "}}, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"0 9 * * 1-5"}, spec.Cron)
	assert.Equal(t, "UTC", spec.Location.String())
	assert.Equal(t, core.ScheduleOverlapSkip, spec.Overlap)
	assert.Equal(t, DefaultCatchupWindow, spec.CatchupWindow)
}

func TestCompileInputs(t *testing.T) {
	errs := CompileInputs(map[string]string{
		"literal": "main",
		"number":  "{{ trigger.payload.data.issue.number }}",
		"mixed":   "PR #{{ trigger.payload.data.number }} on {{ trigger.payload.data.repo }}",
		"bad":     "{{ trigger.payload.x == }}",
		"scope":   "{{ inputs.other }}",
	})
	require.Len(t, errs, 2)
	assert.Equal(t, "bad", errs[0].Input)
	assert.Equal(t, "scope", errs[1].Input, "only `trigger` exists when inputs are mapped")
	assert.Contains(t, errs[1].Reason, "inputs")
}

func TestLooksLikeBareExpression(t *testing.T) {
	assert.True(t, LooksLikeBareExpression("trigger.payload.data.issue.number"))
	assert.False(t, LooksLikeBareExpression("{{ trigger.payload.data.issue.number }}"))
	assert.False(t, LooksLikeBareExpression("main"))
	assert.False(t, LooksLikeBareExpression("triggered by a robot"))
}

func TestEvaluateInputs(t *testing.T) {
	root := map[string]any{
		"kind": "integration",
		"payload": map[string]any{
			"data": map[string]any{"issue": map[string]any{"number": int64(42), "title": "Crash"}},
		},
	}
	got, err := EvaluateInputs(map[string]string{
		"issue_number": "{{ trigger.payload.data.issue.number }}",
		"summary":      "#{{ trigger.payload.data.issue.number }}: {{ trigger.payload.data.issue.title }}",
		"branch":       "main",
		"source":       "{{ trigger.kind }}",
	}, Scope{Trigger: root})
	require.NoError(t, err)
	assert.Equal(t, int64(42), got["issue_number"], "a pure expression keeps its native type")
	assert.Equal(t, "#42: Crash", got["summary"])
	assert.Equal(t, "main", got["branch"])
	assert.Equal(t, "integration", got["source"])

	_, err = EvaluateInputs(map[string]string{"missing": "{{ trigger.payload.data.pull_request.number }}"}, Scope{Trigger: root})
	var inErr *InputsError
	require.ErrorAs(t, err, &inErr)
	assert.Equal(t, "missing", inErr.Input)
}

func TestFilterMatchRoot(t *testing.T) {
	f, err := CompileFilter("trigger.payload.action == 'opened'")
	require.NoError(t, err)
	hit, err := f.MatchScope(Scope{Trigger: map[string]any{"payload": map[string]any{"action": "opened"}}})
	require.NoError(t, err)
	assert.True(t, hit)

	_, err = CompileFilter("{{ trigger.payload.action }}")
	var fe *FilterError
	require.ErrorAs(t, err, &fe)
}

func TestUnclosedTemplatesAreErrorsNotLiterals(t *testing.T) {
	errs := CompileInputs(map[string]string{"a": "{{ trigger.payload.x", "b": "ok {{ trigger.payload.y }}"})
	require.Len(t, errs, 1)
	assert.Equal(t, "a", errs[0].Input)
	assert.Contains(t, errs[0].Reason, `no closing "}}"`)

	err := CompilePrompt("Triage {{ trigger.payload.data.issue.number")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "line 1, column 8")

	_, err = EvaluateInputs(map[string]string{"a": "{{ trigger.payload.x"}, Scope{Trigger: map[string]any{"payload": map[string]any{"x": 1}}})
	require.Error(t, err)

	_, err = RenderPrompt("p {{ trigger.kind", Scope{Trigger: map[string]any{"kind": "k"}})
	require.Error(t, err)
}

func TestBracesInStringLiteralsAreEvaluatedInInputs(t *testing.T) {
	root := map[string]any{"payload": map[string]any{"body": "{\"a\":1}"}}
	out, err := EvaluateInputs(map[string]string{
		"is_json": "{{ trigger.payload.body.startsWith('{') }}",
		"folded":  "{{ trigger.payload.body\n  + '}' }}",
	}, Scope{Trigger: root})
	require.NoError(t, err)
	assert.Equal(t, true, out["is_json"])
	assert.Equal(t, "{\"a\":1}}", out["folded"])
}

// A declared webhook may name the sender Reliant wires (alerting); anything
// else is refused, and an ad hoc definition may name none.
func TestWebhookSource(t *testing.T) {
	src, err := FromWorkflowTrigger(&reliantv1.WorkflowTrigger{Source: &reliantv1.WorkflowTrigger_Webhook{Webhook: &reliantv1.WebhookSource{Source: " Alerting "}}})
	if err != nil || string(src.Config) != `{"source":"alerting"}` {
		t.Fatalf("alerting: %s, %v", src.Config, err)
	}
	if _, err := FromWorkflowTrigger(&reliantv1.WorkflowTrigger{Source: &reliantv1.WorkflowTrigger_Webhook{Webhook: &reliantv1.WebhookSource{Source: "pagerduty"}}}); err == nil {
		t.Fatal("an unknown source was accepted")
	}
	if _, err := FromDefinition(&reliantv1.TriggerDefinition{Source: &reliantv1.TriggerDefinition_Webhook{Webhook: &reliantv1.WebhookSource{Source: "alerting"}}}); err == nil {
		t.Fatal("an ad hoc webhook named a source")
	}
}

// An alerting webhook chooses its severities: stored lowercase, sorted and
// unique; "*" alone is every severity; anything else is refused, as are
// severities on a webhook the control plane does not deliver to.
func TestWebhookSourceSeverities(t *testing.T) {
	declared := func(src *reliantv1.WebhookSource) (*Source, error) {
		return FromWorkflowTrigger(&reliantv1.WorkflowTrigger{Source: &reliantv1.WorkflowTrigger_Webhook{Webhook: src}})
	}
	for name, tc := range map[string]struct {
		in   []string
		want string
	}{
		"normalized": {in: []string{" Warning", "critical", "", "warning", "error"}, want: `{"source":"alerting","severities":["critical","error","warning"]}`},
		"every":      {in: []string{"*"}, want: `{"source":"alerting","severities":["*"]}`},
		"default":    {in: nil, want: `{"source":"alerting"}`},
	} {
		src, err := declared(&reliantv1.WebhookSource{Source: "alerting", Severities: tc.in})
		require.NoError(t, err, name)
		assert.JSONEq(t, tc.want, string(src.Config), name)
	}
	tooMany := make([]string, maxAlertSeverities+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("s%d", i)
	}
	for name, src := range map[string]*reliantv1.WebhookSource{
		"no source":         {Severities: []string{"warning"}},
		"star with others":  {Source: "alerting", Severities: []string{"*", "warning"}},
		"not a label value": {Source: "alerting", Severities: []string{"warn ing"}},
		"too long":          {Source: "alerting", Severities: []string{strings.Repeat("w", 33)}},
		"too many":          {Source: "alerting", Severities: tooMany},
	} {
		_, err := declared(src)
		var cfgErr *ConfigError
		require.ErrorAs(t, err, &cfgErr, name)
		assert.Equal(t, "webhook.severities", cfgErr.Field, name)
	}
}
