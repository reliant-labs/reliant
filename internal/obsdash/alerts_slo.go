package obsdash

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// AlertSlo is one SLO the burn-rate alerts are derived from: the objective
// as the release shape records it, the burn windows it alerts on
// (forge.SloAlerts; none when its alerts are off) and the labels it copies
// onto them.
type AlertSlo struct {
	Slo     release.ShapeSlo
	Windows []AlertSloWindow
	Labels  map[string]string
}

// AlertSloWindow is one forge.SloBurnWindow: fire while the budget burns
// faster than Factor times the sustainable rate over both Long and Short (Go
// durations, as KCL checked them).
type AlertSloWindow struct {
	Long     string
	Short    string
	Factor   float64
	Severity string
}

// SloBurnAlertPrefix starts every SLO burn-rate alert's name.
const SloBurnAlertPrefix = "SloBurn_"

// The labels every SLO burn-rate alert carries beside severity and service:
// the SLO's key ("<workload>/<name>"), the long window it fired on, and
// release_health = "exclude" (a budget spans releases, so a burn is never
// attributed to the newest one; release health judges releases itself).
const (
	SloLabel       = "slo"
	SloWindowLabel = "slo_window"
)

// SloBurnAlertName is the alert of one SLO's burn window:
// SloBurn_<workload>_<slo>_<long>, '-' read as '_'.
func SloBurnAlertName(workload, slo, long string) string {
	under := func(s string) string { return strings.ReplaceAll(s, "-", "_") }
	return SloBurnAlertPrefix + under(workload) + "_" + under(slo) + "_" + long
}

// SloBurnRules derives every SLO's multi-window burn-rate alerts (the
// Google SRE workbook, chapter 5) for env: one ordinary rule per burn
// window, whose expr computes the SLI straight from the rpc.server.*
// metrics every forge server emits (never from sampled spans). A rule
// returns one row, its long window's burn rate, while the burn rate over
// both windows exceeds the factor and the long window holds at least the
// SLO's min_requests.
//
// Two SLOs whose names collapse to one alert name (api/a-b and api-a/b) are
// refused: rename one.
func SloBurnRules(env string, slos []AlertSlo) ([]AlertRule, error) {
	var out []AlertRule
	owner := map[string]string{}
	for _, in := range slos {
		s := in.Slo
		for _, w := range in.Windows {
			long, err := time.ParseDuration(w.Long)
			if err != nil {
				return nil, fmt.Errorf("slo %q: burn window long %q: %w", s.Key(), w.Long, err)
			}
			short, err := time.ParseDuration(w.Short)
			if err != nil {
				return nil, fmt.Errorf("slo %q: burn window short %q: %w", s.Key(), w.Short, err)
			}
			if short < time.Minute || short >= long || long > s.Window() || w.Factor <= 0 {
				return nil, fmt.Errorf("slo %q: burn window %s/%s x%v: short must be at least 1m and shorter than long, long at most the %dd window, and the factor positive", s.Key(), w.Long, w.Short, w.Factor, s.WindowDays)
			}
			name := SloBurnAlertName(s.Workload, s.Name, w.Long)
			if prev, taken := owner[name]; taken {
				return nil, fmt.Errorf("slo %q and slo %q both name the alert %s: rename one", prev, s.Key(), name)
			}
			owner[name] = s.Key()
			labels := map[string]string{}
			for k, v := range in.Labels {
				labels[k] = v
			}
			labels["severity"] = w.Severity
			labels["service"] = s.Service
			labels[SloLabel] = s.Key()
			labels[SloWindowLabel] = w.Long
			labels["release_health"] = "exclude"
			out = append(out, AlertRule{
				ID:          s.Key(),
				Alert:       name,
				Expr:        sloBurnSQL(env, s, long, short, w.Factor),
				For:         "0s",
				Interval:    sloBurnInterval(short),
				Labels:      labels,
				Annotations: sloBurnAnnotations(s, w),
			})
		}
	}
	return out, nil
}

// sloBurnInterval re-evaluates a burn window ten times per short window,
// at most once a minute: 1m for the 5m page, 3m for the 30m one, 36m for
// the 6h ticket. The short window is what makes the alert clear, so a
// tenth of it is how late a clear may be noticed.
func sloBurnInterval(short time.Duration) string {
	m := int(short / 10 / time.Minute)
	if m < 1 {
		m = 1
	}
	return strconv.Itoa(m) + "m"
}

func sloBurnAnnotations(s release.ShapeSlo, w AlertSloWindow) map[string]string {
	what := "succeed"
	if s.Kind == release.SloKindLatency {
		what = "finish within " + s.LatencyThreshold
	}
	pct := strconv.FormatFloat(math.Round(s.Target*1e6)/1e4, 'f', -1, 64)
	// At a burn rate of Factor the whole budget lasts window / Factor.
	lasts := time.Duration(float64(s.Window()) / w.Factor)
	return map[string]string{
		"summary": "{{ $labels.slo }} is burning its error budget {{ printf \"%.1f\" $value }}x faster than sustainable over " + w.Long + " (and " + w.Short + ")",
		"description": fmt.Sprintf("Objective: %s%% of %s's requests %s over %d days. This alert holds while the burn rate exceeds %vx over both %s and %s; at %vx the whole budget is spent in %s.",
			pct, s.Service, what, s.WindowDays, w.Factor, w.Long, w.Short, w.Factor, humanSpan(lasts)),
	}
}

// humanSpan is d in the largest unit that keeps one decimal meaningful.
func humanSpan(d time.Duration) string {
	if d >= 48*time.Hour {
		return strconv.FormatFloat(math.Round(d.Hours()/24*10)/10, 'f', -1, 64) + " days"
	}
	return strconv.FormatFloat(math.Round(d.Hours()*10)/10, 'f', -1, 64) + " hours"
}

// sloSeriesFilter scopes a metric query to the SLO's env, service and
// selected procedures.
func sloSeriesFilter(env string, s release.ShapeSlo) string {
	match := func(ps []string) string {
		var or []string
		for _, p := range ps {
			if prefix, ok := strings.CutSuffix(p, "*"); ok {
				or = append(or, "startsWith(Attributes['procedure'], "+sqlQuote(prefix)+")")
			} else {
				or = append(or, "Attributes['procedure'] = "+sqlQuote(p))
			}
		}
		return "(" + strings.Join(or, " OR ") + ")"
	}
	f := "ResourceAttributes['deployment.environment.name'] = " + sqlQuote(env) + "\n      AND ServiceName = " + sqlQuote(s.Service)
	if len(s.Procedures) > 0 {
		f += "\n      AND " + match(s.Procedures)
	}
	if len(s.ExcludeProcedures) > 0 {
		f += "\n      AND NOT " + match(s.ExcludeProcedures)
	}
	return f
}

// sloWindowFilter keeps the points the long window's increase needs: a
// cumulative series also its point before the window, to difference
// against (two minutes back, as windowFilter).
func sloWindowFilter(long time.Duration) string {
	sec := int64(long / time.Second)
	return fmt.Sprintf("((AggregationTemporality = 1 AND TimeUnix >= now() - INTERVAL %d SECOND) OR (AggregationTemporality != 1 AND TimeUnix >= now() - INTERVAL %d SECOND))", sec, sec+120)
}

// sloBurnSQL is one burn window's expr. Each series becomes per-point
// increases (`tot` requests, of which `bad`), a cumulative series
// differenced point to point with a counter reset read as a restart from 0,
// a delta series as it is; the long window sums every point, the short
// window the points inside it.
func sloBurnSQL(env string, s release.ShapeSlo, long, short time.Duration, factor float64) string {
	var counted string
	filter := sloSeriesFilter(env, s)
	switch s.Kind {
	case release.SloKindLatency:
		// A request is good when it landed in a bucket whose upper bound is
		// at most the threshold (a bound itself, so exact).
		counted = fmt.Sprintf(`series AS (
    SELECT arraySort(x -> x.1, groupArray((TimeUnix, arrayMap(c -> toFloat64(c), BucketCounts)))) AS pts,
           any(ExplicitBounds) AS bounds,
           any(AggregationTemporality) AS temporality
    FROM otel_metrics_histogram
    WHERE MetricName = 'rpc.server.duration'
      AND %s
      AND %s
    GROUP BY ServiceName, ResourceAttributes, Attributes, ExplicitBounds
), steps AS (
    SELECT arrayMap(p -> p.1, pts) AS ts,
           arrayMap(p -> p.2, pts) AS snaps,
           arrayCount(b -> b <= %s, bounds) AS good_buckets,
           if(temporality = 1, snaps,
              arrayMap((cur, prev) -> arrayMap((c, q) -> if(c < q, c, c - q), cur, prev),
                       snaps, arrayPushFront(arrayPopBack(snaps), snaps[1]))) AS incs
    FROM series
), counted AS (
    SELECT ts,
           arrayMap(x -> arraySum(x), incs) AS tot,
           arrayMap(x -> arraySum(x) - arraySum(arraySlice(x, 1, good_buckets)), incs) AS bad
    FROM steps
)`, sloWindowFilter(long), filter, num(s.Threshold().Seconds()+1e-9))
	default:
		// A request is bad when it failed with a server fault: the
		// errors ServiceErrorRateHigh counts (not user, not canceled).
		counted = fmt.Sprintf(`series AS (
    SELECT MetricName = 'rpc.server.errors' AS is_bad,
           arraySort(x -> x.1, groupArray((TimeUnix, Value))) AS pts,
           any(AggregationTemporality) AS temporality
    FROM otel_metrics_sum
    WHERE MetricName IN ('rpc.server.calls', 'rpc.server.errors')
      AND (MetricName = 'rpc.server.calls' OR Attributes['error_class'] NOT IN ('user', 'canceled'))
      AND %s
      AND %s
    GROUP BY ServiceName, ResourceAttributes, Attributes, MetricName
), steps AS (
    SELECT is_bad,
           arrayMap(p -> p.1, pts) AS ts,
           arrayMap(p -> p.2, pts) AS vs,
           if(temporality = 1, vs, arrayMap((v, d) -> if(d < 0, v, d), vs, arrayDifference(vs))) AS inc
    FROM series
), counted AS (
    SELECT ts,
           if(is_bad, arrayMap(x -> 0., inc), inc) AS tot,
           if(is_bad, inc, arrayMap(x -> 0., inc)) AS bad
    FROM steps
)`, sloWindowFilter(long), filter)
	}
	shortSec := int64(short / time.Second)
	// 1 - 0.999 is 0.0010000000000000009 in floating point.
	budget := num(math.Round(s.Budget()*1e9) / 1e9)
	return fmt.Sprintf(`WITH %s, totals AS (
    SELECT sum(arraySum(arrayFilter((x, t) -> t >= now() - INTERVAL %[6]d SECOND, tot, ts))) AS total_long,
           sum(arraySum(arrayFilter((x, t) -> t >= now() - INTERVAL %[6]d SECOND, bad, ts))) AS bad_long,
           sum(arraySum(arrayFilter((x, t) -> t >= now() - INTERVAL %[2]d SECOND, tot, ts))) AS total_short,
           sum(arraySum(arrayFilter((x, t) -> t >= now() - INTERVAL %[2]d SECOND, bad, ts))) AS bad_short
    FROM counted
)
SELECT (bad_long / total_long) / %[3]s AS value
FROM totals
WHERE total_long >= %[4]d AND total_short > 0
  AND value > %[5]s
  AND (bad_short / total_short) / %[3]s > %[5]s`, counted, shortSec, budget, s.MinRequests, num(factor), int64(long/time.Second))
}
