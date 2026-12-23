package obsdash

import (
	"fmt"
	"strconv"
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
// behind 30 routes has 30 checks that fail together when it is down. What an
// instance is about is therefore what failed, not which probe noticed:
//
//   - a route check is judged with the other route checks of its backend, the
//     Service its HTTPRoute sends to (AlertInput.UptimeBackends): one instance
//     per backend, labelled `backend`. It has no `check` label, because no one
//     check is what it is about, and a label naming the failing checks would
//     change the alert's identity, and page again, whenever that set moved.
//     Its summary and its why findings name them instead (alerting.Why.Summary),
//     so one broken route still reads by its own name;
//   - a url or target check has no backend forge knows: one instance per
//     check, labelled `check`.
//
// The backend is the identity from the first failure on, so checks that start
// failing a probe or more apart, or recover apart, are one instance per level.
//
// A STANDING FAILURE MUST NOT HIDE AN OUTAGE. A route left broken keeps its
// backend's UptimeCheckDown firing, and an alert that already fires does not
// page again. So UptimeCheckDown also carries `scope`: "backend" when most of
// the backend's judged checks are down, "route" when fewer are. A backend going
// down behind a standing broken route is then a new alert, and a silence of the
// broken route (scope = "route") leaves the backend watched. Most, not all: one
// route the gateway answers itself would otherwise hold the scope at "route"
// through every outage.
//
// The scope is part of the identity, so it must move only when the outage does.
// It is judged over the whole outage (`began` on), not on the newest probes: a
// check is down once it has failed since then, until it has passed more probes
// than it failed, having failed fewer than `failures`. So the scope holds still
// while checks start failing apart, recover apart, or pass one probe in the
// middle. The outage begins at the earliest run of failures connected to one
// still going: when the first checks to fail recover first, a slowly probed one
// still failing must not make the outage look as if it began with it.
//
// A check with no probe since the outage began keeps its last answer, a pass (a
// failing one's run would be part of the outage). Counting it down instead would
// page the whole backend for one broken route whose siblings are probed every 10
// minutes, and again as "route" when they next pass. The other side of that: in
// a real outage, a route probed every 30 seconds can be down before most of its
// siblings have been probed, which fires "route" and then "backend" when they
// fail. Until they are probed the two cases have the same samples, so only
// delaying the first page could tell them apart.
//
// The scope goes back to "route" once the outage's failures have left the
// window, if a route is still broken: half an hour on, that is news, and the
// next outage must be able to page. UptimeCheckFailing needs no scope: its band
// is too short for a failure to be standing.
//
// AN OUTAGE KEEPS ITS WORST LEVEL. The level is read from the longest run of
// failures in the outage, not only from the runs still going: when the first
// check to fail is the first to recover, the others' shorter runs would
// otherwise turn UptimeCheckDown back into a new UptimeCheckFailing, a page for
// an outage that is ending.
//
// PROBES UNDER MAINTENANCE ARE SKIPPED (release.UptimeAttrMaintenance): a check
// is judged on the probes since its last marked one, so a covered check neither
// alerts nor counts, its siblings on the same backend are still judged, and its
// run starts afresh when the window ends.
//
// CertificateExpiring/Soon follow the same rule with the host of a route
// check's URL for the backend: one host serves one certificate (label `host`).
//
// `grouped_by` ("backend", "host") is DEPRECATED (removal: v2): v1.50.0 set it on
// the alerts it grouped. It says nothing `backend` and `host` do not, and is
// still written so that a route or silence matching it keeps matching.

// uptimeStaleMinutes is how old the newest probe may be before UptimeCheckFailing
// stops judging: a prober that died is the heartbeat's alert, not every check's.
// It is above the longest interval a check may declare (release.MaxUptimeInterval).
const uptimeStaleMinutes = 15

// uptimeSeries is the scan both defaults share: every sample of the three
// gauges for the env's checks over the window, one row per check (`name`), the
// samples in time order, split per metric. A sample is (metric, time, value,
// http status, error type, maintenance mark). `subject` is what key says the
// check is judged with (its backend, or its host), ” for a check judged alone.
// `ups` holds only the probes since the last one made under maintenance.
//
// The check names are written once and the subjects by index, because the
// whole rule must stay under alerting.MaxExprBytes for an env with hundreds of
// routes.
func uptimeSeries(env string, in AlertInput, window float64, key func(AlertUptimeBackend) string) string {
	subjects, index := []string{""}, map[string]int{"": 1}
	of := make([]string, len(in.UptimeChecks))
	for i, c := range in.UptimeChecks {
		k := key(in.UptimeBackends[c])
		if index[k] == 0 {
			subjects = append(subjects, k)
			index[k] = len(subjects)
		}
		of[i] = strconv.Itoa(index[k])
	}
	return fmt.Sprintf(`WITH probes AS (
    SELECT Attributes['%[1]s'] AS name,
           indexOf(%[2]s, name) AS k,
           (MetricName, TimeUnix, Value, Attributes['%[3]s'], Attributes['%[4]s'], Attributes['%[5]s']) AS sample
    FROM otel_metrics_gauge
    WHERE MetricName IN ('%[6]s', '%[7]s', '%[8]s')
      AND TimeUnix >= now() - INTERVAL %[9]s MINUTE
      AND ResourceAttributes['deployment.environment.name'] = %[10]s
      AND k > 0
), series AS (
    SELECT name,
           any(%[11]s[[%[12]s][k]]) AS subject,
           arraySort(x -> x.2, groupArray(sample)) AS pts
    FROM probes
    GROUP BY name
), judged AS (
    SELECT name, subject,
           arrayFilter(p -> p.1 = '%[6]s', pts) AS probed,
           arraySlice(probed, arrayLastIndex(p -> p.6 = 'true', probed) + 1) AS ups,
           arrayFilter(p -> p.1 = '%[7]s', pts) AS durs,
           arrayFilter(p -> p.1 = '%[8]s', pts) AS certs,
           length(ups) AS n
    FROM series
)`, release.UptimeAttrCheck, sqlArray(in.UptimeChecks),
		release.UptimeAttrStatus, release.UptimeAttrError, release.UptimeAttrMaintenance,
		release.UptimeMetricUp, release.UptimeMetricDuration, release.UptimeMetricCertExpiry,
		num(window), sqlQuote(env), sqlArray(subjects), strings.Join(of, ", "))
}

func sqlArray(vs []string) string {
	q := make([]string, len(vs))
	for i, v := range vs {
		q[i] = sqlQuote(v)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// uptimeFindings is the SQL of the why payload's context.findings: the last
// probe's status (or how it failed), its latency and the certificate's days to
// expiry, each present only when the check reported it. It needs `ups`, `durs`
// and `certs` in scope, and `n`, the number of probes in `ups`. A finding is
// (code, ref, value, limit, message).
func uptimeFindings(warnDays float64) string {
	const tuple = `tuple(%s, name, %s, %s, %s)`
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

// uptimeGroupFindings bounds the failing checks one instance lists, so its why
// payload stays far below alerting.MaxWhyBytes (an oversized one is refused,
// and the alert with it). The summary names at most uptimeSummaryChecks.
const (
	uptimeGroupFindings = 25
	uptimeSummaryChecks = 3
)

// uptimeFailingSQL fires per backend, and per check that has none, on the
// longest run of failed probes in the outage its checks are having: N in a row
// (warning, UptimeCheckFailing) up to M (critical, UptimeCheckDown, from M in a
// row). `value` is the length of that run; for a check alerting alone it is the
// run at the end of its series. Only a check probed within uptimeStaleMinutes is
// judged. See the file comment for what is one instance.
func uptimeFailingSQL(env string, in AlertInput, p map[string]float64) string {
	band, scope := fmt.Sprintf("value >= %s AND value < %s", num(p[pFailures]), num(p[pCriticalFailures])), ""
	if p[pCritical] == 1 {
		band = fmt.Sprintf("value >= %s", num(p[pCriticalFailures]))
		scope = fmt.Sprintf(`
       multiIf(backend = '', '', countIf(fresh AND failed_since > 0 AND (failed_since >= passed_since OR failed_since >= %s)) * 2 > countIf(fresh), 'backend', 'route') AS scope,`, num(p[pFailures]))
	}
	whyType := fmt.Sprintf("Tuple(detector String, signal String, summary String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(%s Float64, %s Float64), window String, since String, context Tuple(findings %s), next Array(String))",
		pFailures, pCriticalFailures, uptimeFindingType)
	return fmt.Sprintf(`%[1]s, counted AS (
    SELECT *,
           if(subject = '', name, '') AS alone,
           arrayLastIndex(p -> p.3 > 0, ups) AS last_up,
           n - last_up AS failures,
           n > 0 AND ups[n].2 >= now() - INTERVAL %[2]d MINUTE AS fresh,
           fresh AND failures > 0 AS failing,
           arrayMap(i -> (ups[i].2,
                          arrayFirstIndex((p, k) -> k > i AND p.3 > 0, ups, arrayEnumerate(ups)) AS up_again,
                          if(up_again = 0, now(), ups[up_again].2),
                          toInt64(if(up_again = 0, n + 1, up_again)) - i),
                    arrayFilter(i -> ups[i].3 = 0 AND (i = 1 OR ups[i - 1].3 > 0), arrayEnumerate(ups))) AS runs
    FROM judged
), outage AS (
    SELECT *,
           arrayFold((b, r) -> if(r.3 >= b, least(b, r.1), b),
                     arrayReverseSort(r -> r.3, groupArrayArrayIf(runs, fresh) OVER (PARTITION BY subject, alone)),
                     minIf(ups[last_up + 1].2, failing) OVER (PARTITION BY subject, alone)) AS began
    FROM counted
), found AS (
    SELECT *,
           arrayCount(p -> p.3 = 0 AND p.2 >= began, ups) AS failed_since,
           arrayCount(p -> p.3 > 0 AND p.2 >= began, ups) AS passed_since,
           arrayMax(arrayPushBack(arrayMap(r -> if(r.3 >= began, r.4, 0), runs), 0)) AS longest,
           %[3]s AS findings
    FROM outage
)
SELECT alone AS check,
       subject AS backend,
       if(backend = '', '', 'backend') AS grouped_by,%[4]s
       maxIf(longest, fresh) AS value,
       toJSONString(CAST(tuple(
           '%[5]s', 'consecutive_failures',
           if(backend = '', '', concat(
               if(length(worst) = 1,
                  concat(worst[1].2, ' has failed ', toString(worst[1].1), ' probes in a row (1 of ', toString(countIf(fresh)), ' route checks of ', backend, ')'),
                  concat(toString(length(worst)), ' of ', toString(countIf(fresh)), ' route checks of ', backend, ' are failing, the longest for ', toString(worst[1].1), ' probes in a row: ',
                         arrayStringConcat(arrayMap(w -> w.2, arraySlice(worst, 1, %[6]d)), ', '),
                         if(length(worst) > %[6]d, concat(' and ', toString(length(worst) - %[6]d), ' more'), ''))))),
           concat('%[5]s/', if(backend = '', check, concat('backend:', backend)), '/-'),
           toFloat64(value), 'probes',
           'the longest run of failed probes in the outage, read from the up gauge',
           tuple(toFloat64(%[7]s), toFloat64(%[8]s)),
           '%[9]sm',
           formatDateTime(min(began), '%%Y-%%m-%%dT%%H:%%i:%%SZ', 'UTC'),
           tuple(arrayFlatten(arrayMap(w -> w.3, arraySlice(worst, 1, %[10]d)))),
           %[11]s
       ), '%[12]s')) AS why
FROM (
    SELECT *,
           arraySort(w -> (-w.1, w.2), groupArrayIf((failures, name, findings), failing) OVER (PARTITION BY subject, alone)) AS worst
    FROM found
)
GROUP BY subject, alone, worst
HAVING countIf(failing) > 0 AND %[13]s
ORDER BY backend, check`,
		uptimeSeries(env, in, p[pWindow], func(b AlertUptimeBackend) string { return b.Backend }),
		uptimeStaleMinutes, uptimeCheckFindings(), scope,
		alerting.DetectorUptimeCheck, uptimeSummaryChecks,
		num(p[pFailures]), num(p[pCriticalFailures]), num(p[pWindow]),
		uptimeGroupFindings, uptimeNext(env), whyType, band)
}

// uptimeCheckFindings is a failing check's findings: all of them for a check
// that alerts alone; for one of a backend's, its last status and its own run.
func uptimeCheckFindings() string {
	return fmt.Sprintf(`if(subject = '', %s, [tuple('last_status', name, toFloat64OrZero(ups[n].4), toFloat64(0),
                   concat(if(ups[n].5 != '', concat('the last probe failed: ', ups[n].5), concat('the last response was HTTP ', ups[n].4)),
                          ', ', toString(failures), ' failed probes in a row'))])`, uptimeFindings(0))
}

// certificateExpiringSQL fires per host its route checks share, and per check
// that has none, on the certificate with CriticalDays or fewer left (critical,
// CertificateExpiringSoon, an expired one included), or WarnDays or fewer
// (warning, CertificateExpiring). `value` is the days left, the fewest any of
// the host's checks saw.
func certificateExpiringSQL(env string, in AlertInput, p map[string]float64) string {
	band := fmt.Sprintf("value <= %s AND value > %s", num(p[pWarnDays]), num(p[pCriticalDays]))
	if p[pCritical] == 1 {
		band = fmt.Sprintf("value <= %s", num(p[pCriticalDays]))
	}
	whyType := fmt.Sprintf("Tuple(detector String, signal String, dedupe_key String, observed Float64, unit String, method String, thresholds Tuple(%s Float64, %s Float64), window String, context Tuple(findings %s), next Array(String))",
		pWarnDays, pCriticalDays, uptimeFindingType)
	return fmt.Sprintf(`%[1]s, expiring AS (
    SELECT *,
           if(subject = '', name, '') AS alone,
           round(certs[length(certs)].3 / 86400, 1) AS days,
           %[2]s AS findings
    FROM judged
    WHERE length(certs) > 0
)
SELECT alone AS check,
       subject AS host,
       if(host = '', '', 'host') AS grouped_by,
       min(days) AS value,
       toJSONString(CAST(tuple(
           '%[3]s', 'tls_expiry', concat('%[3]s/', if(host = '', check, concat('host:', host)), '/-'),
           value, 'days',
           'days until the certificate the last probe saw expires',
           tuple(toFloat64(%[4]s), toFloat64(%[5]s)),
           '%[6]sm',
           tuple(argMin(findings, (days, name))),
           %[7]s
       ), '%[8]s')) AS why
FROM expiring
GROUP BY subject, alone
HAVING %[9]s
ORDER BY host, check`,
		uptimeSeries(env, in, p[pWindow], func(b AlertUptimeBackend) string { return b.Host }),
		uptimeFindings(p[pWarnDays]), alerting.DetectorCertificateExpiring,
		num(p[pWarnDays]), num(p[pCriticalDays]), num(p[pWindow]),
		uptimeNext(env), whyType, band)
}
