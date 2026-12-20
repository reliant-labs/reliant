// Copyright (c) 2025 Reliant Labs
package validation

import (
	"fmt"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// A trigger can be retired without breaking anyone who turned it on: it stays
// declared, marked `deprecated:` with what to use instead, and `replaced_by:`
// names the trigger that replaces it. Activations of it keep firing, enabling
// the workflow skips it, and an activation is moved onto the replacement once
// it can follow it (triggers.Upgrader).

// webhookSourceAlerting is core.WebhookSourceAlerting.
const webhookSourceAlerting = "alerting"

// alertingDeprecation is the warning on a `webhook: {source: alerting}`
// trigger that is not itself marked deprecated.
const alertingDeprecation = "webhook source \"alerting\" (Alertmanager notifications) is deprecated: alerts and errors are Reliant Cloud platform events now"

// alertingReplacement is how to write the same trigger on platform events.
const alertingReplacement = "listen with integration: {integration: reliant_cloud, events: [alert.firing, issue.new, issue.regressed, issue.spiking], match: {project: {input: forge_projects}}} and filter on trigger.payload.data (severity, silenced); keep the old trigger declared with deprecated: and replaced_by: so existing activations move over"

// validateTriggerDeprecations checks every trigger's deprecated/replaced_by,
// and warns on a `source: alerting` webhook that is still current.
func validateTriggerDeprecations(wf *reliantv1.Workflow, result *Result) {
	declared := map[string]*reliantv1.WorkflowTrigger{}
	for _, wt := range wf.GetTriggers() {
		declared[strings.TrimSpace(wt.GetName())] = wt
	}
	for i, wt := range wf.GetTriggers() {
		name := strings.TrimSpace(wt.GetName())
		path := []string{wf.GetName(), fmt.Sprintf("triggers[%d](%s)", i, name)}
		deprecated := strings.TrimSpace(wt.GetDeprecated()) != ""
		replacedBy := strings.TrimSpace(wt.GetReplacedBy())

		if wt.GetWebhook().GetSource() == webhookSourceAlerting && !deprecated {
			result.Add(&Error{Severity: SeverityWarning, Category: CategoryTrigger, Path: path, Field: "webhook.source",
				Message: alertingDeprecation, Suggestion: alertingReplacement})
		}
		if replacedBy == "" {
			continue
		}
		if !deprecated {
			result.AddErrorWithSuggestion(CategoryTrigger, path, "replaced_by",
				"replaced_by is set on a trigger that is not deprecated",
				"add deprecated: with what to use instead, or remove replaced_by")
			continue
		}
		target, ok := declared[replacedBy]
		switch {
		case replacedBy == name:
			result.AddError(CategoryTrigger, path, "replaced_by", "a trigger cannot replace itself")
		case !ok:
			result.AddErrorWithSuggestion(CategoryTrigger, path, "replaced_by",
				fmt.Sprintf("%q is not a trigger this workflow declares", replacedBy),
				"name the trigger that replaces this one, declared in the same workflow")
		case strings.TrimSpace(target.GetDeprecated()) != "":
			result.AddErrorWithSuggestion(CategoryTrigger, path, "replaced_by",
				fmt.Sprintf("%q is deprecated too", replacedBy),
				"name the current trigger: an activation is moved once, onto a trigger that stays")
		}
	}
}
