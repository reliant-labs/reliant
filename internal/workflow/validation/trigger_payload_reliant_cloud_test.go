// Copyright (c) 2025 Reliant Labs
package validation

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Every control-plane platform event type is a reliant_cloud trigger whose
// payload schema is generated from the vendored platform_events.proto
// (tools/integrationgen), so a filter on one is type-checked exactly like a
// filter on vulnerability.found: the envelope and the payload fields are
// typed, and a field the event does not carry is an error.

func reliantCloudTrigger(events, body string) string {
	return "  - name: cloud\n    integration:\n      integration: reliant_cloud\n      events: [" + events + "]\n" + body
}

func TestReliantCloudPlatformEventPayloadsAcceptWhatRuns(t *testing.T) {
	cases := map[string]struct{ events, body string }{
		"a failed verdict": {"release.health_verdict",
			"    filter: 'trigger.payload.data.verdict == \"fail\"'\n"},
		"a verdict in prod, by its attribute and the envelope": {"release.health_verdict",
			"    filter: 'trigger.payload.attributes.environment == \"prod\" && trigger.payload.data.environment.kind == \"persistent\" && trigger.payload.data.failing_count > 0'\n" +
				"    prompt: \"{{ trigger.payload.data.release.version }} failed: {{ trigger.payload.data.findings[0].summary }}\"\n"},
		"a promotion an agent authored": {"release.promoted",
			"    filter: 'trigger.payload.data.authored_by_agent && trigger.payload.data.changed_workloads.exists(w, w == \"billing\")'\n"},
		"coverage dropped on a pull request": {"test_run.recorded",
			"    filter: 'has(trigger.payload.data.coverage_delta) && trigger.payload.data.coverage_delta < -1.0 && trigger.payload.data.pull_request > 0'\n"},
		"new critical findings": {"vulnerability.scan_completed",
			"    filter: 'trigger.payload.data.new_by_severity.critical > 0'\n"},
		"an unsilenced alert, by label": {"alert.firing",
			"    filter: '!trigger.payload.data.silenced && trigger.payload.data.labels[\"team\"] == \"payments\" && trigger.payload.attributes.severity == \"critical\"'\n"},
		"every issue type of the family": {"issue.*",
			"    filter: 'trigger.payload.event.startsWith(\"issue.\") && trigger.payload.data.platform == \"database\"'\n"},
		"an actor from an automation": {"gate.recorded",
			"    filter: 'trigger.payload.data.result == \"fail\" && !trigger.payload.data.actor.via.startsWith(\"automation:\")'\n"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			wf := triggerWorkflow(t, reliantCloudTrigger(tc.events, tc.body))
			assert.Empty(t, triggerFindings(StaticAnalysisWithOptions(wf, nil), SeverityError))
		})
	}
}

func TestReliantCloudPlatformEventPayloadTypeErrors(t *testing.T) {
	cases := map[string]struct {
		events, body string
		want         []string
	}{
		"a misspelled field": {"release.health_verdict",
			"    filter: 'trigger.payload.data.verdikt == \"fail\"'\n",
			[]string{"filter", "no field 'verdikt'"}},
		"another type's field": {"release.health_verdict",
			"    filter: 'trigger.payload.data.coverage < 50.0'\n",
			[]string{"filter", "no field 'coverage'"}},
		"a verdict is text, not a boolean": {"release.health_verdict",
			"    filter: 'trigger.payload.data.verdict == true'\n",
			[]string{"filter", "no matching overload"}},
		"the release is an object": {"release.promoted",
			"    filter: 'trigger.payload.data.release == \"v1.2.3\"'\n",
			[]string{"filter", "trigger.payload.data.release"}},
		"an envelope object is closed": {"alert.firing",
			"    filter: 'trigger.payload.data.environment.region == \"eu\"'\n",
			[]string{"filter", "no field 'region'"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			wf := triggerWorkflow(t, reliantCloudTrigger(tc.events, tc.body))
			requireTriggerFinding(t, StaticAnalysisWithOptions(wf, nil), SeverityError, tc.want...)
		})
	}
}

// match keys are the attributes the platform events declare.
func TestReliantCloudPlatformEventMatchKeys(t *testing.T) {
	ok := reliantCloudTrigger("release.health_verdict", "") +
		"      match: {project: shop, environment: prod, environment_kind: persistent, workload: api, verdict: fail}\n"
	wf := triggerWorkflow(t, ok)
	assert.Empty(t, triggerFindings(StaticAnalysisWithOptions(wf, nil), SeverityError))

	bad := reliantCloudTrigger("release.health_verdict", "") + "      match: {region: eu}\n"
	requireTriggerFinding(t, StaticAnalysisWithOptions(triggerWorkflow(t, bad), nil), SeverityError,
		"integration.match.region", `carry no "region" attribute`)
}
