package obsdash

import (
	"fmt"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/pkg/alerting"
	"github.com/reliant-labs/forge/pkg/release"
)

// ── uptime checks ────────────────────────────────────────────────────────────
//
// The control plane's prober writes three gauges per check into the env's
// telemetry (release.UptimeMetric*), one sample per probe, tagged with the check's
// name and the env (deployment.environment.name, like every other rule's
// data). Both defaults read the env's own checks only (AlertInput.UptimeChecks),
// so a check the env opted out of can never alert, and both carry the
// alerting.Why payload: the last status, the latency, the certificate's expiry
// and when the failure began, as findings of the shared document.
//
// Each default is two rules (warning, then critical) whose bands do not
// overlap, so an escalation resolves the warning and raises the critical one,
// which is a new notification, as it should be.
//
// ONE OUTAGE, ONE ALERT. forge derives a check per public route, so a backend
// behind 30 routes has 30 checks that fail together when it is down. A route
// check records the backend its route sends to (AlertInput.UptimeBackends),
// and both defaults can opt in via min_grouped_checks (0 disables grouping).
// Per-check labels are unchanged by default. When enabled, grouping is in
// the rule, so every sink (the inbox,
// email, Autopilot, a customer's PagerDuty, the alert history) sees one alert:
//
//   - UptimeCheckFailing/Down: once min_grouped_checks checks of a backend are
//     failing together they are one instance, labelled backend, grouped_by =
//     "backend" and check = the backend's representative (its first armed
//     check by name, fixed at render so the instance's identity never moves),
//     with each failing check a finding. A check failing alone keeps its own
//     instance (check = itself, plus backend), so a single broken route still
//     alerts by name.
//   - Staggered failures: a backend's checks do not fail on the same probe.
//     A check is counted with its backend's group when it has failed ANY probe
//     since the earliest current run of failures among them began, not only
//     when it is failing now. The first check to fail therefore never alerts
//     alone while its siblings are a probe or two behind (it needs `failures`
//     probes to alert; they need one to join), and one passing probe of a
//     sibling does not split the group again while the run lasts.
//   - Membership is history, judgement is now: a member whose newest probe is
//     older than uptimeStaleMinutes (a prober that stopped writing it) keeps
//     the group together but never sets its severity, its value or its
//     findings; only the fresh failing members are judged, as a lone check is.
//   - CertificateExpiring/Soon: route checks on one host see one certificate,
//     so when min_grouped_checks of them share a host they are one instance
//     per host (labels host, grouped_by = "host", check = the representative).
//   - A check with no backend (a url or target check) alerts as it always has,
//     and an env with no route check renders the per-check SQL unchanged.

// uptimeStaleMinutes is how old the newest probe may be before UptimeCheckFailing
// stops judging: a prober that died is the heartbeat's alert, not every check's.
// It is above the longest interval a check may declare (release.MaxUptimeInterval).
const uptimeStaleMinutes = 15

func uptimeCheckList(in AlertInput) string {
	q := make([]string, len(in.UptimeChecks))
	for i, c := range in.UptimeChecks {
		q[i] = sqlQuote(c)
	}
	return strings.Join(q, ", ")
}

// uptimeSeries is the scan both defaults share: every sample of the three
// gauges for the env's checks over the window, one row per check, the samples
// in time order, split per metric. A sample is (metric, time, value, http
// status, error type).
func uptimeSeries(env string, in AlertInput, window float64) string {
	return fmt.Sprintf(`WITH series AS (
    SELECT Attributes['%[1]s'] AS check,
           arraySort(x -> x.2, groupArray((MetricName, TimeUnix, Value, Attributes['%[2]s'], Attributes['%[3]s']))) AS pts
    FROM otel_metrics_gauge
    WHERE MetricName IN ('%[4]s', '%[5]s', '%[6]s')
      AND TimeUnix >= now() - INTERVAL %[7]s MINUTE
      AND ResourceAttributes['deployment.environment.name'] = %[8]s
      AND Attributes['%[1]s'] IN (%[9]s)
    GROUP BY check
), judged AS (
    SELECT check,
           arrayFilter(p -> p.1 = '%[4]s', pts) AS ups,
           arrayFilter(p -> p.1 = '%[5]s', pts) AS durs,
           arrayFilter(p -> p.1 = '%[6]s', pts) AS certs
    FROM series
)`, release.UptimeAttrCheck, release.UptimeAttrStatus, release.UptimeAttrError,
		release.UptimeMetricUp, release.UptimeMetricDuration, release.UptimeMetricCertExpiry,
		num(window), sqlQuote(env), uptimeCheckList(in))
}

// uptimeFindings is the SQL of the why payload's context.findings: the last
// probe's status (or how it failed), its latency and the certificate's days to
// expiry, each present only when the check reported it. It needs `ups`, `durs`
// and `certs` in scope, and `n`, the number of probes in `ups`. A finding is
// (code, ref, value, limit, message).
func uptimeFindings(warnDays float64) string {
	const tuple = `tuple(%s, check, %s, %s, %s)`
	status := fmt.Sprintf(tuple, `'last_status'`, `toFloat64OrZero(ups[n].4)`, `toFloat64(0)`,
		`if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4))`)
	latency := fmt.Sprintf(tuple, `'latency_seconds'`, `durs[length(durs)].3`, `toFloat64(0)`,
		`concat('the last probe took ', toString(round(durs[length(durs)].3, 3)), 's')`)
	expiry := fmt.Sprintf(tuple, `'tls_expiry_days'`, `round(certs[length(certs)].3 / 86400, 1)`, fmt.Sprintf("toFloat64(%s)", num(warnDays)),
		`concat('the certificate expires in ', toString(round(certs[length(certs)].3 / 86400, 1)), ' days')`)
	return fmt.Sprintf(`arrayConcat(
                   if(n > 0 AND (ups[n].4 != '' OR ups[n].5 != ''), [%s], []),
                   if(length(durs) > 0, [%s], []),
                   if(length(certs) > 0, [%s], []))`, status, latency, expiry)
}

const uptimeFindingType = "Array(Tuple(code String, ref String, value Float64, `limit` Float64, message String))"

func uptimeNext(env string) string {
	return fmt.Sprintf("['forge obs metrics query %[1]s %[2]s --group-by %[4]s --since 3h', 'forge obs metrics query %[1]s %[3]s --group-by %[4]s --since 3h']",
		env, release.UptimeMetricUp, release.UptimeMetricDuration, release.UptimeAttrCheck)
}

// uptimeFailingSQL fires per check on the run of failed probes at the end of
// its series: N in a row (warning, UptimeCheckFailing) up to M (critical,
// UptimeCheckDown, from M in a row). `value` is the length of the run.
func uptimeFailingSQL(env string, in AlertInput, p map[string]float64) string {
	if g := uptimeGroupsOf(in, func(b AlertUptimeBackend) string { return b.Backend }); p[PMinGroupedChecks] > 0 && len(g.checks) > 0 {
		return uptimeFailingGroupedSQL(env, in, p, g)
	}
	band := uptimeFailingBand(p, "failures")
	whyType := fmt.Sprintf("Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(%s Float64, %s Float64), window String, since String, context Tuple(findings %s), next Array(String))",
		pFailures, pCriticalFailures, uptimeFindingType)
	return fmt.Sprintf(`%s, counted AS (
    SELECT check, ups, durs, certs,
           length(ups) AS n,
           arrayLastIndex(p -> p.3 > 0, ups) AS last_up,
           n - last_up AS failures
    FROM judged
)
SELECT check,
       failures AS value,
       toJSONString(CAST(tuple(
           '%s', 'consecutive_failures', concat('%s/', check, '/-'),
           toFloat64(failures), 'probes',
           'probes since the last passing one, read from the up gauge',
           tuple(toFloat64(%s), toFloat64(%s)),
           '%sm',
           formatDateTime(ups[last_up + 1].2, '%%Y-%%m-%%dT%%H:%%i:%%SZ', 'UTC'),
           tuple(%s),
           %s
       ), '%s')) AS why
FROM counted
WHERE n > 0 AND %s
  AND ups[n].2 >= now() - INTERVAL %d MINUTE
ORDER BY check`,
		uptimeSeries(env, in, p[pWindow]),
		alerting.DetectorUptimeCheck, alerting.DetectorUptimeCheck,
		num(p[pFailures]), num(p[pCriticalFailures]), num(p[pWindow]),
		uptimeFindings(0), uptimeNext(env), whyType, band, uptimeStaleMinutes)
}

// certificateExpiringSQL fires per check whose certificate has CriticalDays or
// fewer left (critical, CertificateExpiringSoon, an expired one included), or
// WarnDays or fewer (warning, CertificateExpiring). `value` is the days left.
func certificateExpiringSQL(env string, in AlertInput, p map[string]float64) string {
	if g := uptimeGroupsOf(in, func(b AlertUptimeBackend) string { return b.Host }); p[PMinGroupedChecks] > 0 && len(g.checks) > 0 {
		if g = g.atLeast(int(p[PMinGroupedChecks])); len(g.checks) > 0 {
			return certificateExpiringGroupedSQL(env, in, p, g)
		}
	}
	band := certificateBand(p, "days")
	whyType := fmt.Sprintf("Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(%s Float64, %s Float64), window String, context Tuple(findings %s), next Array(String))",
		pWarnDays, pCriticalDays, uptimeFindingType)
	return fmt.Sprintf(`%s, expiring AS (
    SELECT check, ups, durs, certs,
           length(ups) AS n,
           round(certs[length(certs)].3 / 86400, 1) AS days
    FROM judged
    WHERE length(certs) > 0
)
SELECT check,
       days AS value,
       toJSONString(CAST(tuple(
           '%s', 'tls_expiry', concat('%s/', check, '/-'),
           days, 'days',
           'days until the certificate the last probe saw expires',
           tuple(toFloat64(%s), toFloat64(%s)),
           '%sm',
           tuple(%s),
           %s
       ), '%s')) AS why
FROM expiring
WHERE %s
ORDER BY check`,
		uptimeSeries(env, in, p[pWindow]),
		alerting.DetectorCertificateExpiring, alerting.DetectorCertificateExpiring,
		num(p[pWarnDays]), num(p[pCriticalDays]), num(p[pWindow]),
		uptimeFindings(p[pWarnDays]), uptimeNext(env), whyType, band)
}

func uptimeFailingBand(p map[string]float64, col string) string {
	if p[pCritical] == 1 {
		return fmt.Sprintf("%s >= %s", col, num(p[pCriticalFailures]))
	}
	return fmt.Sprintf("%[1]s >= %[2]s AND %[1]s < %[3]s", col, num(p[pFailures]), num(p[pCriticalFailures]))
}

func certificateBand(p map[string]float64, col string) string {
	if p[pCritical] == 1 {
		return fmt.Sprintf("%s <= %s", col, num(p[pCriticalDays]))
	}
	return fmt.Sprintf("%[1]s <= %[2]s AND %[1]s > %[3]s", col, num(p[pWarnDays]), num(p[pCriticalDays]))
}

// uptimeGroups is how an env's armed checks group: each grouped check's key
// (a backend or a host), and each key's representative, its first check by
// name. Checks absent from it alert alone.
type uptimeGroups struct {
	checks, keys []string // parallel: checks[i] groups under keys[i]
	reps         map[string]string
	size         map[string]int
}

func uptimeGroupsOf(in AlertInput, key func(AlertUptimeBackend) string) uptimeGroups {
	g := uptimeGroups{reps: map[string]string{}, size: map[string]int{}}
	for _, c := range in.UptimeChecks { // sorted by name, as the render resolves them
		k := key(in.UptimeBackends[c])
		if k == "" {
			continue
		}
		g.checks, g.keys = append(g.checks, c), append(g.keys, k)
		if r, ok := g.reps[k]; !ok || c < r {
			g.reps[k] = c
		}
		g.size[k]++
	}
	return g
}

// atLeast keeps the keys with at least n checks.
func (g uptimeGroups) atLeast(n int) uptimeGroups {
	out := uptimeGroups{reps: map[string]string{}, size: map[string]int{}}
	for i, c := range g.checks {
		if k := g.keys[i]; g.size[k] >= n {
			out.checks, out.keys = append(out.checks, c), append(out.keys, k)
			out.reps[k], out.size[k] = g.reps[k], g.size[k]
		}
	}
	return out
}

func sqlArray(vs []string) string {
	q := make([]string, len(vs))
	for i, v := range vs {
		q[i] = sqlQuote(v)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// keyOf is the SQL mapping a check column to its group key (” alone).
func (g uptimeGroups) keyOf(col string) string {
	return fmt.Sprintf("transform(%s, %s, %s, '')", col, sqlArray(g.checks), sqlArray(g.keys))
}

// repOf is the SQL mapping a key column to its representative check.
func (g uptimeGroups) repOf(col string) string {
	keys := make([]string, 0, len(g.reps))
	for k := range g.reps {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	reps := make([]string, len(keys))
	for i, k := range keys {
		reps[i] = g.reps[k]
	}
	return fmt.Sprintf("transform(%s, %s, %s, '')", col, sqlArray(keys), sqlArray(reps))
}

// uptimeGroupFindings bounds the failing checks one grouped instance lists,
// so the why payload stays far below alerting.MaxWhyBytes.
const uptimeGroupFindings = 25

// uptimeFailingGroupedSQL is uptimeFailingSQL for an env with route checks:
// a check alone fires as before (now also labelled backend); the checks of a
// backend failing together fire once for it. See the file comment for the
// grouping rule.
func uptimeFailingGroupedSQL(env string, in AlertInput, p map[string]float64, g uptimeGroups) string {
	whyType := fmt.Sprintf("Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(%s Float64, %s Float64), window String, since String, context Tuple(findings %s), next Array(String))",
		pFailures, pCriticalFailures, uptimeFindingType)
	thresholds := fmt.Sprintf("tuple(toFloat64(%s), toFloat64(%s))", num(p[pFailures]), num(p[pCriticalFailures]))
	const ts = "'%Y-%m-%dT%H:%i:%SZ'"
	return fmt.Sprintf(`%[1]s, counted AS (
    SELECT check, ups, durs, certs,
           length(ups) AS n,
           arrayLastIndex(p -> p.3 > 0, ups) AS last_up,
           n - last_up AS failures,
           %[2]s AS backend,
           n > 0 AND failures > 0 AND ups[n].2 >= now() - INTERVAL %[3]d MINUTE AS failing,
           ups[last_up + 1].2 AS run_start
    FROM judged
), spanned AS (
    SELECT *,
           minIf(run_start, failing) OVER (PARTITION BY backend) AS b_start,
           countIf(failing) OVER (PARTITION BY backend) AS b_failing
    FROM counted
), joined AS (
    SELECT *,
           backend != '' AND b_failing > 0 AND arrayExists(p -> p.3 = 0 AND p.2 >= b_start, ups) AS member
    FROM spanned
), keyed AS (
    SELECT *,
           check AS member_check,
           member AND countIf(member) OVER (PARTITION BY backend) >= %[4]s AS grouped
    FROM joined
)
SELECT check, backend, '' AS grouped_by,
       failures AS value,
       toJSONString(CAST(tuple(
           '%[5]s', 'consecutive_failures', concat('%[5]s/', check, '/-'),
           toFloat64(failures), 'probes',
           'probes since the last passing one, read from the up gauge',
           %[6]s,
           '%[7]sm',
           formatDateTime(ups[last_up + 1].2, %[8]s, 'UTC'),
           tuple(%[9]s),
           %[10]s
       ), '%[11]s')) AS why
FROM keyed
WHERE NOT grouped AND n > 0 AND %[12]s
  AND ups[n].2 >= now() - INTERVAL %[3]d MINUTE
UNION ALL
SELECT %[13]s AS check, backend, 'backend' AS grouped_by,
       maxIf(failures, failing) AS value,
       toJSONString(CAST(tuple(
           '%[5]s', 'consecutive_failures', concat('%[5]s/backend:', backend, '/-'),
           toFloat64(maxIf(failures, failing)), 'probes',
           'the longest run of failed probes among the failing checks of the backend, read from the up gauge',
           %[6]s,
           '%[7]sm',
           formatDateTime(min(b_start), %[8]s, 'UTC'),
           tuple(arrayConcat(
               [tuple('failing_checks', backend, toFloat64(countIf(failing)), toFloat64(%[4]s),
                      concat(toString(countIf(failing)), ' checks of ', backend, ' are failing'))],
               arraySlice(arraySort(f -> f.2, groupArrayIf(tuple('last_status', member_check, toFloat64OrZero(ups[n].4), toFloat64(0),
                   concat(if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)),
                          ', ', toString(failures), ' failed probes in a row')), failing)), 1, %[14]d))),
           %[10]s
       ), '%[11]s')) AS why
FROM keyed
WHERE grouped
GROUP BY backend
HAVING countIf(failing) > 0 AND %[15]s`,
		uptimeSeries(env, in, p[pWindow]),
		g.keyOf("check"), uptimeStaleMinutes, num(p[PMinGroupedChecks]),
		alerting.DetectorUptimeCheck, thresholds, num(p[pWindow]), ts,
		uptimeFindings(0), uptimeNext(env), whyType, uptimeFailingBand(p, "failures"),
		g.repOf("backend"), uptimeGroupFindings, uptimeFailingBand(p, "maxIf(failures, failing)"))
}

// certificateExpiringGroupedSQL is certificateExpiringSQL for an env whose
// route checks share a host: one certificate, one instance per host. The
// other checks fire as before.
func certificateExpiringGroupedSQL(env string, in AlertInput, p map[string]float64, g uptimeGroups) string {
	whyType := fmt.Sprintf("Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(%s Float64, %s Float64), window String, context Tuple(findings %s), next Array(String))",
		pWarnDays, pCriticalDays, uptimeFindingType)
	thresholds := fmt.Sprintf("tuple(toFloat64(%s), toFloat64(%s))", num(p[pWarnDays]), num(p[pCriticalDays]))
	return fmt.Sprintf(`%[1]s, expiring AS (
    SELECT check, ups, durs, certs,
           length(ups) AS n,
           round(certs[length(certs)].3 / 86400, 1) AS days,
           %[2]s AS cert_host
    FROM judged
    WHERE length(certs) > 0
)
SELECT check, '' AS host, '' AS grouped_by,
       days AS value,
       toJSONString(CAST(tuple(
           '%[3]s', 'tls_expiry', concat('%[3]s/', check, '/-'),
           days, 'days',
           'days until the certificate the last probe saw expires',
           %[4]s,
           '%[5]sm',
           tuple(%[6]s),
           %[7]s
       ), '%[8]s')) AS why
FROM expiring
WHERE cert_host = '' AND %[9]s
UNION ALL
SELECT %[10]s AS check, cert_host AS host, 'host' AS grouped_by,
       min(days) AS value,
       toJSONString(CAST(tuple(
           '%[3]s', 'tls_expiry', concat('%[3]s/host:', cert_host, '/-'),
           min(days), 'days',
           'days until the certificate the host serves expires, the soonest any of its checks saw',
           %[4]s,
           '%[5]sm',
           tuple([tuple('tls_expiry_days', cert_host, min(days), toFloat64(%[11]s),
                        concat('the certificate ', cert_host, ' serves expires in ', toString(min(days)), ' days (seen by ', toString(count()), ' checks)'))]),
           %[7]s
       ), '%[8]s')) AS why
FROM expiring
WHERE cert_host != ''
GROUP BY cert_host
HAVING %[12]s`,
		uptimeSeries(env, in, p[pWindow]),
		g.keyOf("check"),
		alerting.DetectorCertificateExpiring, thresholds, num(p[pWindow]),
		uptimeFindings(p[pWarnDays]), uptimeNext(env), whyType, certificateBand(p, "days"),
		g.repOf("cert_host"), num(p[pWarnDays]), certificateBand(p, "min(days)"))
}
