// Copyright (c) 2025 Reliant Labs
package builtin_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Autopilot on-call and runbook ingest run on Reliant Cloud platform events
// (platform-events, platform-issue-resolved). Their Alertmanager triggers stay
// declared, deprecated, for the activations made of them. These run the new
// triggers through celeval.DryRunTrigger and the routing gate, as a real
// delivery would, and check they keep today's severity filtering.

func oncallAlert(event, rule, severity string, silenced bool) map[string]any {
	return map[string]any{
		"event": event,
		"attributes": map[string]any{
			"project": "shop", "environment": "prod", "environment_id": "env-prod", "environment_kind": "persistent",
			"workload": "api", "release_version": "v1.5.0", "rule": rule, "severity": severity,
		},
		"data": map[string]any{
			"id": "5c1d0e2f-0000-4000-8000-000000000009", "type": event, "agent_eligible": true,
			"alert_id": "469e6b810b31bcc6", "rule": rule, "severity": severity, "summary": "api errors 12%",
			"silenced": silenced, "labels": map[string]any{"service": "api", "severity": severity},
			"annotations": map[string]any{"runbook": "x"}, "started_at": "2026-12-18T09:00:00Z", "console_url": "https://app.example.test/a",
		},
	}
}

// oncallIssue is an issue.* event as the poller delivers it: every field of
// implicit presence there, the envelope's id among them.
func oncallIssue(event string) map[string]any {
	ev := issueEvent(event, "shop", "prod", "persistent")
	data := ev["data"].(map[string]any)
	data["id"], data["type"], data["fingerprint"], data["occurred_at"] = "5c1d0e2f-0000-4000-8000-000000000008", event, "fp-web-1", "2026-12-18T10:00:00Z"
	return ev
}

func TestOnCallPlatformEvents_KeepsTodaysSeverityFiltering(t *testing.T) {
	t.Parallel()
	wf := packWorkflow(t, "autopilot-oncall")
	params := map[string]any{"forge_projects": []any{"shop"}}

	for _, tc := range []struct {
		name    string
		payload map[string]any
		params  map[string]any
		want    bool
	}{
		{"a critical alert", oncallAlert("alert.firing", "ServiceErrorRateHigh", "critical", false), params, true},
		{"an error alert", oncallAlert("alert.firing", "ServiceErrorRateHigh", "error", false), params, true},
		{"its resolve", oncallAlert("alert.resolved", "ServiceErrorRateHigh", "critical", false), params, true},
		{"a warning, below the default severities", oncallAlert("alert.firing", "ServiceLatencyHigh", "warning", false), params, false},
		{"a severity in a differently cased label", oncallAlert("alert.firing", "ServiceErrorRateHigh", "Critical", false), params, true},
		{"a silenced alert", oncallAlert("alert.firing", "ServiceErrorRateHigh", "critical", true), params, false},
		{"the platform's ReleaseRegressed, whatever its severity", oncallAlert("alert.firing", "ReleaseRegressed", "warning", false), params, true},
		{"an IssueSpike alert: its issue.spiking event is the run", oncallAlert("alert.firing", "IssueSpike", "critical", false), params, false},
		{"an IssueResolved alert: runbook ingest's", oncallAlert("alert.firing", "IssueResolved", "info", false), params, false},
		{"a warning, with every severity followed", oncallAlert("alert.firing", "ServiceLatencyHigh", "warning", false),
			map[string]any{"forge_projects": []any{"shop"}, "alert_severities": []any{"*"}}, true},
		{"a warning, with warning followed", oncallAlert("alert.firing", "ServiceLatencyHigh", "warning", false),
			map[string]any{"forge_projects": []any{"shop"}, "alert_severities": []any{"warning"}}, true},
		{"a new error", oncallIssue("issue.new"), params, true},
		{"a spiking error", oncallIssue("issue.spiking"), params, true},
	} {
		assert.Equal(t, tc.want, matched(t, fire(t, wf, "platform-events", tc.payload, cloudSender, tc.params)), tc.name)
	}

	ineligible := oncallIssue("issue.new")
	ineligible["data"].(map[string]any)["agent_eligible"] = false
	assert.False(t, matched(t, fire(t, wf, "platform-events", ineligible, cloudSender, params)),
		"an event forge.AgentEvents keeps from automations starts nothing")

	attrs := map[string]string{"project": "shop", "environment": "prod"}
	assert.True(t, routed(t, wf, "platform-events", params, "alert.firing", attrs))
	assert.True(t, routed(t, wf, "platform-events", params, "issue.regressed", attrs))
	assert.False(t, routed(t, wf, "platform-events", params, "alert.firing", map[string]string{"project": "blog"}))
	assert.False(t, routed(t, wf, "platform-events", params, "release.promoted", attrs), "only alerts and issues")
	assert.False(t, routed(t, wf, "platform-events", map[string]any{"forge_projects": []any{}}, "alert.firing", attrs),
		"following no project admits nothing, never everything")
}

// The event becomes the one alert of an Alertmanager notification, the shape
// the rest of the workflow reads.
func TestOnCallPlatformEvents_MapsTheEventToOneAlert(t *testing.T) {
	t.Parallel()
	wf := packWorkflow(t, "autopilot-oncall")
	params := map[string]any{"forge_projects": []any{"shop"}}

	alert := fire(t, wf, "platform-events", oncallAlert("alert.firing", "ServiceErrorRateHigh", "critical", false), cloudSender, params)
	require.True(t, matched(t, alert))
	require.Empty(t, alert.InputErrors)
	assert.Equal(t, "alert.firing:469e6b810b31bcc6", alert.DedupeKey)
	assert.Equal(t, "5c1d0e2f-0000-4000-8000-000000000009", alert.Inputs["group_key"])
	alerts, ok := alert.Inputs["alerts"].([]any)
	require.True(t, ok, "%T", alert.Inputs["alerts"])
	require.Len(t, alerts, 1)
	a := alerts[0].(map[string]any)
	assert.Equal(t, "469e6b810b31bcc6", a["fingerprint"])
	assert.Equal(t, "firing", a["status"])
	labels := a["labels"].(map[string]any)
	assert.Equal(t, "ServiceErrorRateHigh", labels["alertname"])
	assert.Equal(t, "critical", labels["severity"])
	assert.Equal(t, "api", labels["service"], "the alert's own labels are kept")
	assert.Equal(t, "env-prod", labels["reliant_env_id"])
	assert.Equal(t, "prod", labels["env"])
	annotations := a["annotations"].(map[string]any)
	assert.Equal(t, "api errors 12%", annotations["summary"])
	assert.Equal(t, "shop", annotations["reliant_project"])

	resolved := fire(t, wf, "platform-events", oncallAlert("alert.resolved", "ServiceErrorRateHigh", "critical", false), cloudSender, params)
	require.Empty(t, resolved.InputErrors)
	assert.Equal(t, "resolved", resolved.Inputs["alerts"].([]any)[0].(map[string]any)["status"])
	assert.NotEqual(t, alert.DedupeKey, resolved.DedupeKey, "a resolve is its own event")

	for event, alertname := range map[string]string{"issue.new": "NewIssue", "issue.regressed": "IssueRegressed", "issue.spiking": "IssueSpike"} {
		run := fire(t, wf, "platform-events", oncallIssue(event), cloudSender, params)
		require.True(t, matched(t, run), event)
		require.Empty(t, run.InputErrors, event)
		assert.Equal(t, event+":0b0c6d7e-1f2a-4b3c-8d9e-0f1a2b3c4d5e", run.DedupeKey, event)
		issue := run.Inputs["alerts"].([]any)[0].(map[string]any)
		assert.Equal(t, "0b0c6d7e-1f2a-4b3c-8d9e-0f1a2b3c4d5e", issue["fingerprint"], event)
		l := issue["labels"].(map[string]any)
		assert.Equal(t, alertname, l["alertname"], event)
		assert.Equal(t, "0b0c6d7e-1f2a-4b3c-8d9e-0f1a2b3c4d5e", l["issue_id"], event)
		assert.Equal(t, "v1.4.0", l["first_build"], event)
	}
}

func TestOnCallPlatformEvents_StormControlAndDeprecation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ workflow, current, deprecated string }{
		{"autopilot-oncall", "platform-events", "alertmanager"},
		{"autopilot-runbook-ingest", "platform-issue-resolved", "issue-resolved"},
	} {
		wf := packWorkflow(t, tc.workflow)
		wt := triggerNamed(t, wf, tc.current)
		require.NotNil(t, wt.GetRateLimit(), tc.workflow)
		assert.Equal(t, "1h", wt.GetRateLimit().GetPer(), tc.workflow)
		assert.NotEmpty(t, wt.GetDedupeKey(), tc.workflow)
		assert.Equal(t, "4h", wt.GetDedupeWindow(), tc.workflow)
		assert.Empty(t, wt.GetDeprecated(), tc.workflow)
		assert.Equal(t, "reliant_cloud", wt.GetIntegration().GetIntegration(), tc.workflow)

		old := triggerNamed(t, wf, tc.deprecated)
		assert.NotEmpty(t, old.GetDeprecated(), tc.workflow)
		assert.Equal(t, tc.current, old.GetReplacedBy(), tc.workflow)
		assert.Equal(t, "alerting", old.GetWebhook().GetSource(), "%s: the old trigger keeps working as it was", tc.workflow)
	}
}

func TestRunbookIngestPlatformEvent_OnlyAPersonsResolve(t *testing.T) {
	t.Parallel()
	wf := packWorkflow(t, "autopilot-runbook-ingest")
	params := map[string]any{"forge_projects": []any{"shop"}}
	resolved := func(actorKind string) map[string]any {
		ev := oncallIssue("issue.resolved")
		data := ev["data"].(map[string]any)
		data["id"], data["occurred_at"], data["resolved_by"] = "5c1d0e2f-0000-4000-8000-00000000000a", "2026-12-10T09:30:00Z", "user-7"
		data["actor"] = map[string]any{"kind": actorKind, "id": "user-7", "name": "Dana", "via": "console"}
		return ev
	}

	run := fire(t, wf, "platform-issue-resolved", resolved("user"), cloudSender, params)
	require.True(t, matched(t, run))
	require.Empty(t, run.InputErrors)
	a := run.Inputs["alerts"].([]any)[0].(map[string]any)
	l := a["labels"].(map[string]any)
	assert.Equal(t, "IssueResolved", l["alertname"])
	assert.Equal(t, "2026-12-10T09:30:00Z", l["resolved_at"])
	assert.Equal(t, "user-7", l["resolved_by"])
	assert.Equal(t, "shop", l["project"])

	assert.False(t, matched(t, fire(t, wf, "platform-issue-resolved", resolved("machine"), cloudSender, params)),
		"an automation token resolving on its own starts no ingest")
	assert.False(t, matched(t, fire(t, wf, "platform-issue-resolved", resolved("system"), cloudSender, params)))
}
