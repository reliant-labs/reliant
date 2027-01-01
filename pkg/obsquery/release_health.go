package obsquery

// The health evidence release health judges a quiet service by
// (pkg/releasehealth health.go): what each uptime check answered over one
// window, and what the node agent saw of each workload's containers. Both say
// when they saw nothing: a check or a workload with no sample is absent from
// the result, never a zero that reads as healthy.

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

const (
	// MaxUptimeProbeRows bounds the probes one UptimeProbes read returns: a
	// hundred checks at the shortest interval over the longest health
	// window. More is an error, never a partial answer.
	MaxUptimeProbeRows = 75_000

	// restartBaselineLookback is how far before the window a container's
	// restart count is looked for. A pod with no sample there was born
	// since, so every restart it reports happened in the window; a gap in
	// collection longer than this would count an old pod's earlier ones.
	restartBaselineLookback = time.Hour
	// sameCollectionSkew is how far apart the samples of one collection may
	// be: a pod whose newest is older than that is gone, and its readiness
	// says nothing about the end of the window.
	sameCollectionSkew = 30 * time.Second
	// reasonOOMKilled is the kubelet's last-terminated reason of an
	// out-of-memory kill.
	reasonOOMKilled = "OOMKilled"
)

// The readiness of a workload's containers ([ContainerFigures.Readiness]):
// pkg/releasehealth's Readiness* values.
const (
	// ContainerReadinessUnreported means no container still reporting at the
	// end sent k8s.container.ready: an agent may send restarts without it.
	ContainerReadinessUnreported = ""
	// ContainerReady means every container that reported it was ready.
	ContainerReady = "ready"
	// ContainerNotReady means a container reported that it was not.
	ContainerNotReady = "not_ready"
)

// UptimeProbes builds the statement over the prober's samples in the scope's
// range: one row per probe of each check of the scope's environment. Run it
// once per window. The scope must name exactly one environment, where a
// check's name is unique. The scope's services and attribute filters do not apply: the
// samples are the prober's, not a workload's. Columns: check, at (Unix
// seconds), up, status (the HTTP status, "" with none), error (the error
// type, "" with none), maintenance, duration_ms (-1 when not timed). Parse it
// with ScanUptimeProbes.
func (q Overview) UptimeProbes() (Stmt, error) {
	if err := q.Scope.validate(MaxRangeOverview); err != nil {
		return Stmt{}, err
	}
	if len(q.GroupBy) > 0 {
		return Stmt{}, invalid("uptime probes take no group_by")
	}
	if !q.Scope.EnvRestricted || len(q.Scope.EnvIDs) != 1 {
		return Stmt{}, invalid("uptime probes are read for exactly one environment")
	}
	b := newBuilder(q.Scope)
	up, duration := b.str(release.UptimeMetricUp), b.str(release.UptimeMetricDuration)
	check := "Attributes['" + release.UptimeAttrCheck + "']"
	conds := []string{
		b.rangeCondSec("TimeUnix", q.Scope),
		"MetricName IN (" + up + ", " + duration + ")",
		check + " != ''",
	}
	conds = append(conds, b.envCond(q.Scope))
	isUp := "MetricName = " + up
	return b.stmt("SELECT " + check + " AS check, toUInt64(toUnixTimestamp(TimeUnix)) AS at,\n" +
		"       toUInt8(maxIf(Value, " + isUp + ") >= 1) AS up,\n" +
		"       anyIf(Attributes['" + release.UptimeAttrStatus + "'], " + isUp + ") AS status,\n" +
		"       anyIf(Attributes['" + release.UptimeAttrError + "'], " + isUp + ") AS error,\n" +
		"       toUInt8(countIf(" + isUp + " AND Attributes['" + release.UptimeAttrMaintenance + "'] = 'true') > 0) AS maintenance,\n" +
		"       if(countIf(MetricName = " + duration + ") = 0, -1, maxIf(Value, MetricName = " + duration + ") * 1000) AS duration_ms\n" +
		"FROM " + b.table(q.Scope, MetricGauge.table()) + "\n" + where(conds) + "\n" +
		"GROUP BY check, TimeUnix HAVING countIf(" + isUp + ") > 0\n" +
		"ORDER BY check, at\nLIMIT " + strconv.Itoa(MaxUptimeProbeRows+1)), nil
}

// CheckFigures are one check's probes in one window: the fields of
// pkg/releasehealth.CheckWindow, in its order, so one converts to the other.
// Probes made inside a maintenance window count in Probes alone.
type CheckFigures struct {
	Probes         int
	Samples        int
	Passed         int
	FailureRun     int
	NewestPasses   int
	NewestFailures int
	FailingSince   time.Time
	Answered4xx    int
	Or4xxRun       int
	NewestNon4xx   int
	PassStatus     string
	LastStatus     string
	P50Ms          float64
}

// ScanUptimeProbes folds UptimeProbes' rows, which are in time order within
// each check, into the figures of each check by name. A check with no probe in
// the window is absent. The caller closes rows.
func ScanUptimeProbes(rows Rows) (map[string]CheckFigures, error) {
	out := map[string]CheckFigures{}
	timed := map[string][]float64{}
	or4xx := map[string]int{}
	n := 0
	for rows.Next() {
		var (
			check, status, errType string
			at                     uint64
			up, maintenance        uint8
			ms                     float64
		)
		if err := rows.Scan(&check, &at, &up, &status, &errType, &maintenance, &ms); err != nil {
			return nil, err
		}
		if n++; n > MaxUptimeProbeRows {
			return nil, invalid("more than %d uptime probes in the window: narrow the range or the environments", MaxUptimeProbeRows)
		}
		f := out[check]
		f.Probes++
		if maintenance != 0 {
			out[check] = f
			continue
		}
		f.Samples++
		if ms >= 0 {
			timed[check] = append(timed[check], ms)
		}
		f.LastStatus = status
		if errType != "" && status == "" {
			f.LastStatus = errType
		}
		if up != 0 {
			f.Passed++
			f.PassStatus = status
			f.NewestPasses, f.NewestFailures, f.FailingSince = f.NewestPasses+1, 0, time.Time{}
		} else {
			if f.NewestFailures == 0 {
				f.FailingSince = time.Unix(int64(at), 0).UTC()
			}
			f.NewestPasses, f.NewestFailures = 0, f.NewestFailures+1
			f.FailureRun = max(f.FailureRun, f.NewestFailures)
		}
		is4xx := len(status) == 3 && strings.HasPrefix(status, "4")
		if is4xx {
			f.Answered4xx++
		}
		if up == 0 || is4xx {
			or4xx[check]++
			f.NewestNon4xx = 0
			f.Or4xxRun = max(f.Or4xxRun, or4xx[check])
		} else {
			or4xx[check] = 0
			f.NewestNon4xx++
		}
		out[check] = f
	}
	for check, ms := range timed {
		slices.Sort(ms)
		f := out[check]
		f.P50Ms = ms[(len(ms)-1)/2]
		out[check] = f
	}
	return out, rows.Err()
}

// ContainerStates builds the statement saying which workloads' containers were
// measured in the scope's range and how they fared. A workload with no restart
// sample in the range has no row: it was not measured, which Restarts, a list
// of restarts alone, cannot say. Restarts counts, per pod and container, the
// rise of k8s.container.restarts over the last count before the range (zero
// for a pod born since), so a new pod's restarts before its first sample are
// counted too; max_container_restarts is the most of them one container of one
// pod had. Readiness is over the containers of the pods still reporting at the
// end that sent k8s.container.ready: not_ready when one was not, ready when
// all were, "" when none sent it. Columns: env, workload, last_seen (Unix
// seconds), restarts, max_container_restarts, oom_killed, readiness. Parse it
// with ScanContainerStates.
func (q Workloads) ContainerStates() (Stmt, error) {
	if err := q.validate(); err != nil {
		return Stmt{}, err
	}
	b := newBuilder(q.Scope)
	read := q
	read.Scope.Start = q.Scope.Start.Add(-restartBaselineLookback)
	conds, err := read.metricConds(b, []string{MetricRestarts, MetricContainerReady})
	if err != nil {
		return Stmt{}, err
	}
	reason, _, err := b.keyExpr(SigMetrics, attrLastTerminated)
	if err != nil {
		return Stmt{}, err
	}
	start := b.secTime(q.Scope.Start)
	restarts := "MetricName = " + b.str(MetricRestarts)
	ready := "MetricName = " + b.str(MetricContainerReady)
	in := "TimeUnix >= " + start
	current := "seen >= latest - " + b.u32(uint32(sameCollectionSkew.Seconds()))
	// A last-terminated reason persists until the next restart. Count an OOM
	// only when its restart sample exceeds the pre-window baseline, not when
	// an unrelated restart grows the count later in the window.
	return b.stmt("SELECT env, workload, toUInt64(toUnixTimestamp(max(counted))) AS last_seen,\n" +
		"       toUInt64(sum(grew)) AS restarts, toUInt64(max(grew)) AS max_container_restarts, toUInt8(max(oom)) AS oom_killed,\n" +
		"       multiIf(countIf(" + current + " AND reported AND NOT is_ready) > 0, " + b.str(ContainerNotReady) + ",\n" +
		"               countIf(" + current + " AND reported) > 0, " + b.str(ContainerReady) + ", " + b.str(ContainerReadinessUnreported) + ") AS readiness\n" +
		"FROM (\n" +
		"  SELECT *, max(seen) OVER (PARTITION BY env, workload) AS latest FROM (\n" +
		"    SELECT " + wlEnv + " AS env, " + wlWorkload + " AS workload, " + wlContainer + " AS container, " + wlPod + " AS pod,\n" +
		"           maxIf(TimeUnix, " + in + ") AS seen,\n" +
		"           maxIf(TimeUnix, " + restarts + " AND " + in + ") AS counted,\n" +
		"           countIf(" + restarts + " AND " + in + ") > 0 AS measured,\n" +
		"           argMaxIf(Value, TimeUnix, " + restarts + " AND TimeUnix < " + start + ") AS baseline,\n" +
		"           greatest(maxIf(Value, " + restarts + " AND " + in + ") - baseline, 0) AS grew,\n" +
		"           maxIf(Value, " + restarts + " AND " + in + " AND " + reason + " = " + b.str(reasonOOMKilled) + ") > baseline AS oom,\n" +
		"           countIf(" + ready + " AND " + in + ") > 0 AS reported,\n" +
		"           reported AND argMaxIf(Value, TimeUnix, " + ready + " AND " + in + ") >= 1 AS is_ready\n" +
		"    FROM " + b.table(q.Scope, MetricGauge.table()) + "\n    " + where(conds) + "\n" +
		"    GROUP BY env, workload, container, pod\n" +
		"    HAVING countIf(" + in + ") > 0\n" +
		"  )\n" +
		") GROUP BY env, workload HAVING countIf(measured) > 0\n" +
		"ORDER BY env, workload LIMIT " + strconv.Itoa(MaxWorkloadRows)), nil
}

// ContainerFigures are one workload's containers over a window: the fields of
// pkg/releasehealth.ContainerState, in its order, so one converts to the other.
type ContainerFigures struct {
	LastSeen             time.Time
	Restarts             int64
	MaxContainerRestarts int64
	OOMKilled            bool
	Readiness            string
}

// ScanContainerStates reads ContainerStates' rows by workload. A workload
// absent from the map was not measured. Over several environments a name's
// rows fold to the worst of them. The caller closes rows.
func ScanContainerStates(rows Rows) (map[string]ContainerFigures, error) {
	out := map[string]ContainerFigures{}
	for rows.Next() {
		var (
			env, workload, readiness string
			lastSeen, n, most        uint64
			oomKilled                uint8
		)
		if err := rows.Scan(&env, &workload, &lastSeen, &n, &most, &oomKilled, &readiness); err != nil {
			return nil, err
		}
		f := ContainerFigures{LastSeen: time.Unix(int64(lastSeen), 0).UTC(), Restarts: int64(n),
			MaxContainerRestarts: int64(most), OOMKilled: oomKilled != 0, Readiness: readiness}
		if had, ok := out[workload]; ok {
			f.Restarts += had.Restarts
			f.MaxContainerRestarts = max(f.MaxContainerRestarts, had.MaxContainerRestarts)
			f.OOMKilled = f.OOMKilled || had.OOMKilled
			f.Readiness = worseReadiness(had.Readiness, f.Readiness)
			if had.LastSeen.Before(f.LastSeen) {
				f.LastSeen = had.LastSeen
			}
		}
		out[workload] = f
	}
	return out, rows.Err()
}

// worseReadiness is the readiness of two sets of containers: not ready if
// either is, else ready if either reported it.
func worseReadiness(a, b string) string {
	switch {
	case a == ContainerNotReady || b == ContainerNotReady:
		return ContainerNotReady
	case a == ContainerReady || b == ContainerReady:
		return ContainerReady
	}
	return ContainerReadinessUnreported
}
