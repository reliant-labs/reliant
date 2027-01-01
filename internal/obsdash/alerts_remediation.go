package obsdash

import (
	"fmt"
	"strings"
)

// The ML remediation defaults (docs/proposals/ml-remediation.md §7.4): an env
// that declares forge.Remediation in a mode other than off is told when the
// control plane proposes an action, when one fails, and when the budget
// halted the executor. They read the log records the control plane writes for
// each transition (control-plane internal/mlremediationstore, emit): one
// otel_logs row whose LogAttributes carry event.name and the activity
// event's detail keys (rule, action, subject, cluster_id, reason, …).
//
// They are env-scoped (the env's render declares the policy, nothing in the
// project's generated metadata does) and gated on AlertInput.Remediation, so
// an env without the block resolves exactly what it did before, and the
// generated catalog, built from no env, never lists them.

// The remediation default ids, tunable in forge.Alerts.defaults.
const (
	MLRemediationProposed = "ml-remediation-proposed"
	MLRemediationFailed   = "ml-remediation-failed"
	MLRemediationStorm    = "ml-remediation-storm"
)

// MLRemediationAlertNames are the rule names the remediation defaults take,
// which Remediation.notify routes to its receivers.
var MLRemediationAlertNames = []string{"MlRemediationProposed", "MlRemediationFailed", "MlRemediationStorm"}

const pMinEvents = "min_events"

func hasRemediation(in AlertInput) bool { return in.Remediation }

var remediationAlertDefs = []alertDef{
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: MLRemediationProposed, Alert: "MlRemediationProposed", Title: "An ML remediation action was proposed and waits for a person",
			Severity: SeverityInfo, For: "0s", Interval: "1m", Signal: "logs",
			Params: []AlertParam{
				{pMinEvents, 1, "proposals of one action in the window that fire"},
				{pWindow, 15, "minutes of proposals considered (a proposal expires after 30 by default)"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.cluster_id }}: {{ $labels.action }} on {{ $labels.subject }} proposed ({{ $labels.rule }}); review it with `forge ml remediations`"},
		applies:     hasRemediation,
		envScoped:   true,
		sql:         remediationEventSQL("ml.remediation.proposed", "", true),
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: MLRemediationFailed, Alert: "MlRemediationFailed", Title: "An ML remediation action was attempted and did not take effect",
			Severity: SeverityWarning, For: "0s", Interval: "1m", Signal: "logs",
			Params: []AlertParam{
				{pMinEvents, 1, "failures of one action in the window that fire"},
				{pWindow, 30, "minutes of failures considered"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.cluster_id }}: {{ $labels.action }} on {{ $labels.subject }} failed ({{ $labels.rule }})"},
		applies:     hasRemediation,
		envScoped:   true,
		sql:         remediationEventSQL("ml.remediation.failed", "", true),
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: MLRemediationStorm, Alert: "MlRemediationStorm", Title: "The remediation budget halted the executor until a person resumes it",
			Severity: SeverityCritical, For: "0s", Interval: "1m", Signal: "logs",
			Params: []AlertParam{
				{pMinEvents, 1, "budget suppressions on one cluster in the window that fire"},
				{pWindow, 60, "minutes of suppressions considered"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.cluster_id }}: max_actions_per_hour was reached and the executor halted ({{ $value }} actions suppressed); resume it once the cause is understood"},
		applies:     hasRemediation,
		envScoped:   true,
		sql:         remediationEventSQL("ml.remediation.suppressed", "budget", false),
	},
}

func init() { alertDefs = append(alertDefs, remediationAlertDefs...) }

// remediationEventSQL counts one event's records in the window: per action
// (cluster, rule, action, subject) when perAction, else per cluster, and only
// those whose reason is reason when it is set.
func remediationEventSQL(event, reason string, perAction bool) func(string, AlertInput, map[string]float64) string {
	return func(_ string, in AlertInput, p map[string]float64) string {
		cols := "LogAttributes['cluster_id'] AS cluster_id"
		group := "cluster_id"
		if perAction {
			cols += ",\n       LogAttributes['rule'] AS rule,\n       LogAttributes['action'] AS action,\n       LogAttributes['subject'] AS subject"
			group += ", rule, action, subject"
		}
		cond := "LogAttributes['event.name'] = " + sqlQuote(event)
		var clusters []string
		for _, cluster := range in.RemediationClusters {
			clusters = append(clusters, sqlQuote(cluster))
		}
		if len(clusters) == 0 {
			cond += "\n  AND 0 = 1"
		} else {
			cond += "\n  AND LogAttributes['cluster_id'] IN (" + strings.Join(clusters, ", ") + ")"
		}
		if reason != "" {
			cond += "\n  AND LogAttributes['reason'] = " + sqlQuote(reason)
		}
		return fmt.Sprintf(`SELECT %[1]s,
       count() AS value
FROM otel_logs
WHERE Timestamp >= now() - INTERVAL %[2]s MINUTE
  AND %[3]s
GROUP BY %[4]s
HAVING value >= %[5]s
ORDER BY %[4]s`, cols, num(p[pWindow]), cond, group, num(p[pMinEvents]))
	}
}
