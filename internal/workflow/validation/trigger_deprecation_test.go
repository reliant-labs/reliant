// Copyright (c) 2025 Reliant Labs
package validation

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAlertingWebhookIsDeprecatedWithAWarning(t *testing.T) {
	wf := triggerWorkflow(t, `
  - name: alerts
    webhook: {source: alerting}
`)
	result := StaticAnalysisWithOptions(wf, nil)
	assert.False(t, result.HasErrors(), "deprecated is a warning, never an error: %v", result.All())
	requireTriggerFinding(t, result, SeverityWarning, "alerts", `"alerting"`, "deprecated", "platform events")
}

// A trigger already marked deprecated, kept for its activations, is the
// author's acknowledgement: no second warning.
func TestDeprecatedAlertingTriggerIsNotWarnedTwice(t *testing.T) {
	wf := triggerWorkflow(t, `
  - name: events
    webhook: {}
  - name: alerts
    deprecated: Alerts are platform events now.
    replaced_by: events
    webhook: {source: alerting}
`)
	result := StaticAnalysisWithOptions(wf, nil)
	assert.Empty(t, triggerFindings(result, SeverityError))
	assert.Empty(t, triggerFindings(result, SeverityWarning))
}

func TestReplacedByRules(t *testing.T) {
	for name, tc := range map[string]struct {
		triggers string
		want     []string
	}{
		"replaced_by without deprecated": {`
  - name: a
    webhook: {}
    replaced_by: b
  - name: b
    webhook: {}
`, []string{"replaced_by", "not deprecated"}},
		"replaced_by naming no trigger": {`
  - name: a
    webhook: {}
    deprecated: use c
    replaced_by: c
`, []string{"replaced_by", `"c" is not a trigger`}},
		"replaced_by naming itself": {`
  - name: a
    webhook: {}
    deprecated: use a
    replaced_by: a
`, []string{"replaced_by", "itself"}},
		"replaced_by naming a deprecated trigger": {`
  - name: a
    webhook: {}
    deprecated: use b
    replaced_by: b
  - name: b
    webhook: {}
    deprecated: use something
`, []string{"replaced_by", `"b" is deprecated too`}},
	} {
		t.Run(name, func(t *testing.T) {
			result := StaticAnalysisWithOptions(triggerWorkflow(t, tc.triggers), nil)
			requireTriggerFinding(t, result, SeverityError, tc.want...)
		})
	}
}
