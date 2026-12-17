package obsbuiltin

import (
	"strconv"

	"github.com/reliant-labs/forge/pkg/dashspec"
)

// The Ray dashboard: Ray's own metrics and the KubeRay operator's, for a
// project that declares them as telemetry (the deploy/ray skill's "Metrics":
// a forge.Telemetry "ray" scraping every Ray node's metrics port, and one
// "kuberay" scraping the operator). Every panel is one read-only SELECT over
// the tenant's otel_metrics_gauge, otel_metrics_sum and
// otel_metrics_histogram, reading the names exactly as the Prometheus
// receiver stores them (MetricName: ray_tasks, ray_serve_num_http_requests_total,
// kuberay_job_execution_duration_seconds), verified against a Ray 2.52 head
// and KubeRay 1.8.0.
//
// The telemetry is platform-scoped (it carries no env identity), so the
// dashboard is too (dashspec.ScopePlatform): it reads the org's Ray data
// whichever environment is selected, and draws nothing where none is
// collected.
//
// A Ray cluster is named by its head pod: KubeRay names it
// <cluster>-head-<suffix>, and the scrape carries the pod as the `pod`
// attribute. Ray's metrics carry no cluster name, but every series of one
// cluster carries the same SessionName, so a worker's series join their
// head's name through it. A cluster whose head is not scraped is shown by its
// session. A session is keyed by its Kubernetes cluster too (the
// k8s.cluster.name resource attribute the cluster collector stamps, as the
// tables' "Kubernetes cluster" column reads it): the dashboard reads the org's
// telemetry, so two Kubernetes clusters may each run ml/train.

// The id of the Ray dashboard, and the service names of the telemetry it reads.
const (
	RayID = "ray"
	// RayServiceName is the forge.Telemetry service_name of Ray's nodes
	// (the deploy/ray skill's).
	RayServiceName = "ray"
	// KubeRayServiceName is the forge.Telemetry service_name of the KubeRay
	// operator (the deploy/ray skill's).
	KubeRayServiceName = "kuberay"
)

// RayMetric is one metric the Ray dashboard reads.
type RayMetric struct {
	// Name is the MetricName as the Prometheus receiver stores it.
	Name string
	// Table is the otel_metrics_* table it lands in: "gauge", "sum" or
	// "histogram".
	Table string
	// When says what must run for it to exist: "" any Ray node, "gpu" a GPU
	// node, "serve" Ray Serve with traffic, "operator" the KubeRay operator,
	// "rayjob" a RayJob that finished or is retrying.
	When string
}

// RayMetrics are the metrics the Ray dashboard reads, verified against a
// live Ray 2.52 node and KubeRay 1.8.0 through the pinned collector.
func RayMetrics() []RayMetric {
	return []RayMetric{
		// The node's machine CPUs (its container's limit, else the host's):
		// it marks a node. Ray's own CPUs are its CPU resource.
		{"ray_node_cpu_count", "gauge", ""},
		{"ray_resources", "gauge", ""},
		{"ray_node_cpu_utilization", "gauge", ""},
		{"ray_node_mem_used", "gauge", ""},
		{"ray_node_mem_total", "gauge", ""},
		{"ray_node_gpus_utilization", "gauge", "gpu"},
		{"ray_object_store_used_memory", "gauge", ""},
		{"ray_object_store_available_memory", "gauge", ""},
		{"ray_object_store_memory", "gauge", ""},
		{"ray_tasks", "gauge", ""},
		{"ray_actors", "gauge", ""},
		{"kuberay_job_deployment_status", "gauge", "operator"},
		{"kuberay_job_execution_duration_seconds", "gauge", "rayjob"},
		{"kuberay_cluster_info", "gauge", "operator"},
		{"kuberay_cluster_condition_provisioned", "gauge", "operator"},
		{"kuberay_cluster_provisioned_duration_seconds", "gauge", "operator"},
		{"ray_serve_num_http_requests_total", "sum", "serve"},
		{"ray_serve_num_http_error_requests_total", "sum", "serve"},
		{"ray_serve_http_request_latency_ms", "histogram", "serve"},
		{"ray_serve_deployment_replica_healthy", "gauge", "serve"},
	}
}

// IsRayDashboard reports whether id is the Ray dashboard. Its sql panels read
// metrics a local ClickStack has too, but HyperDX cannot draw a sql panel, so
// it ships in the spec and the release bundle only, like the AI hub.
func IsRayDashboard(id string) bool { return id == RayID }

// IsRayTelemetry reports whether a declared telemetry service is one the Ray
// dashboard reads: a project that declares either gets the dashboard.
func IsRayTelemetry(service string) bool {
	return service == RayServiceName || service == KubeRayServiceName
}

// The scope of a Ray read: the dashboard's range over the scrape's sample
// time. There is no environment predicate (dashspec.ScopePlatform).
const (
	rayRange = "TimeUnix >= " + from + " AND TimeUnix < " + to
	// rayLookback reaches before the range, so a counter's first sample in
	// it has a predecessor to be an increase over.
	rayLookback = "TimeUnix >= " + from + " - INTERVAL 15 MINUTE AND TimeUnix < " + to
	rayBucket   = "toStartOfInterval(TimeUnix, toIntervalSecond({step:UInt32}))"
	// rayNode is a Ray node: ray_node_* name it by ip, the rest by
	// NodeAddress.
	rayNode = "if(Attributes['ip'] != '', Attributes['ip'], Attributes['NodeAddress'])"
	// raySession is the Ray cluster a series belongs to, within its
	// Kubernetes cluster (rayK8sCluster).
	raySession = "Attributes['SessionName']"
	// rayK8sCluster is the Kubernetes cluster a series was scraped in.
	rayK8sCluster = "ResourceAttributes['k8s.cluster.name']"
	// rayPod is the scraped pod: the pod scrape's target label, else a
	// k8s.pod.name an enriching collector stamped.
	rayPod = "if(Attributes['pod'] != '', Attributes['pod'], ResourceAttributes['k8s.pod.name'])"
	// rayHeadPod matches a KubeRay head pod's name; the cluster is what
	// precedes it.
	rayHeadPod = "'-head-[a-z0-9]+$'"
)

// rayClustersCTE names each Ray session of each Kubernetes cluster by its
// head: the RayCluster (from the head pod's name) and its namespace.
const rayClustersCTE = `clusters AS (
  SELECT ` + rayK8sCluster + ` AS k8s_cluster, ` + raySession + ` AS session,
         anyIf(replaceRegexpOne(` + rayPod + `, ` + rayHeadPod + `, ''), match(` + rayPod + `, ` + rayHeadPod + `)) AS name,
         any(ResourceAttributes['k8s.namespace.name']) AS namespace
  FROM otel_metrics_gauge
  WHERE MetricName = 'ray_node_cpu_count' AND Attributes['IsHeadNode'] = 'true' AND ` + rayRange + `
  GROUP BY k8s_cluster, session)`

// rayClustersJoin joins a read s (with k8s_cluster and session columns) to
// clusters AS c.
const rayClustersJoin = "LEFT JOIN clusters AS c ON c.k8s_cluster = s.k8s_cluster AND c.session = s.session"

// rayCluster is the cluster column of a read s joined by rayClustersJoin:
// namespace/name, else the session.
const rayCluster = "if(c.name != '', if(c.namespace != '', concat(c.namespace, '/', c.name), c.name), concat('session ', s.session))"

// rayDeltaCTE is name: each sample of the cumulative counter metric (the
// otel_metrics_sum rows) as its increase over the series' previous sample,
// a reset counting from zero, with the label attr as the column label. The
// first sample of a series has no predecessor and counts nothing.
func rayDeltaCTE(name, metric, attr string) string {
	return name + ` AS (
  SELECT ts, label, if(isNaN(pv), 0, if(v < pv, v, v - pv)) AS inc FROM (
    SELECT TimeUnix AS ts, Attributes[` + lit(attr) + `] AS label, Value AS v,
           lagInFrame(Value, 1, nan) OVER (PARTITION BY cityHash64(ResourceAttributes, Attributes) ORDER BY TimeUnix
                                           ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING) AS pv
    FROM otel_metrics_sum
    WHERE MetricName = ` + lit(metric) + ` AND ` + rayLookback + `)
  WHERE ts >= ` + from + `)`
}

// rayLatencyCTE is the Serve HTTP latency histogram's bucket counts as
// increases per sample, like rayDeltaCTE.
const rayLatencyCTE = `lat AS (
  SELECT ts, app, bounds, if(isNaN(pc), arrayMap(x -> 0., cur), if(c < pc, cur, arrayMap((x, p) -> greatest(x - p, 0), cur, prev))) AS incs FROM (
    SELECT TimeUnix AS ts, Attributes['application'] AS app, ExplicitBounds AS bounds,
           arrayMap(x -> toFloat64(x), BucketCounts) AS cur, toFloat64(Count) AS c,
           lagInFrame(toFloat64(Count), 1, nan) OVER w AS pc,
           lagInFrame(arrayMap(x -> toFloat64(x), BucketCounts), 1, arrayMap(x -> toFloat64(x), BucketCounts)) OVER w AS prev
    FROM otel_metrics_histogram
    WHERE MetricName = 'ray_serve_http_request_latency_ms' AND ` + rayLookback + `
    WINDOW w AS (PARTITION BY cityHash64(ResourceAttributes, Attributes, ExplicitBounds) ORDER BY TimeUnix
                 ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING))
  WHERE ts >= ` + from + `)`

// histQuantile is the q-th quantile of per-bucket counts c over bounds,
// interpolated linearly inside the bucket the rank falls in (the first
// bucket from 0; the open top bucket reports the last bound), as
// obsquery.HistogramQuantile computes it.
func histQuantile(q float64) string {
	qs := strconv.FormatFloat(q, 'f', -1, 64)
	rank := qs + " * arraySum(c)"
	i := "arrayFirstIndex(v -> v >= " + rank + ", arrayCumSum(c))"
	lo := "if(" + i + " = 1, 0, bounds[" + i + " - 1])"
	below := "if(" + i + " = 1, 0, arrayCumSum(c)[" + i + " - 1])"
	return "if(" + i + " > length(bounds), bounds[length(bounds)], " + lo + " + (bounds[" + i + "] - " + lo + ") * (" + rank + " - " + below + ") / c[" + i + "])"
}

// rayGaugeByCluster is a time series of one gauge per Ray cluster: each
// series' level in the bucket (its last sample; a node's, or one GPU's of a
// node for a GpuIndex-labelled gauge), combined across the cluster's series
// by across ("sum" or "avg"), scaled by scale.
//
// A series is one RayCluster in one Kubernetes cluster, labelled
// "namespace/name (k8s cluster)". A RayCluster restarted inside a bucket has
// two sessions there; the bucket reads only the one that reported last, so
// the old session's nodes are not added to the new one's.
func rayGaugeByCluster(metric, across, scale, column string) string {
	return with(rayClustersCTE, `s AS (
  SELECT `+rayBucket+` AS t, `+rayK8sCluster+` AS k8s_cluster, `+raySession+` AS session, `+rayNode+` AS node,
         Attributes['GpuIndex'] AS gpu, argMax(Value, TimeUnix) AS v, max(TimeUnix) AS at
  FROM otel_metrics_gauge
  WHERE MetricName = `+lit(metric)+` AND `+rayRange+`
  GROUP BY t, k8s_cluster, session, node, gpu)`, `named AS (
  SELECT s.t AS t, s.k8s_cluster AS k8s_cluster, s.session AS session, `+rayCluster+` AS cluster, s.v AS v, s.at AS at
  FROM s `+rayClustersJoin+`)`) + `
SELECT t, if(k8s_cluster != '', concat(cluster, ' (', k8s_cluster, ')'), cluster) AS "Cluster",
       round(` + across + `(v)` + scale + `, 4) AS ` + strconv.Quote(column) + `
FROM named
WHERE (t, k8s_cluster, cluster, session) IN (SELECT t, k8s_cluster, cluster, argMax(session, at) FROM named GROUP BY t, k8s_cluster, cluster)
GROUP BY t, k8s_cluster, cluster ORDER BY t, "Cluster"`
}

// rayStatesSQL is a time series of a state-labelled gauge (ray_tasks,
// ray_actors) summed by State: each series' level in the bucket, then the
// sum, so a state reported by its owner and its executor nets out as Ray
// reports it. where narrows the series.
func rayStatesSQL(metric, where, column string) string {
	return `SELECT t, state AS "State", sum(v) AS ` + strconv.Quote(column) + ` FROM (
  SELECT ` + rayBucket + ` AS t, Attributes['State'] AS state, cityHash64(ResourceAttributes, Attributes) AS sid, argMax(Value, TimeUnix) AS v
  FROM otel_metrics_gauge
  WHERE MetricName = ` + lit(metric) + ` AND ` + where + ` AND ` + rayRange + `
  GROUP BY t, state, sid)
GROUP BY t, state HAVING ` + strconv.Quote(column) + ` != 0 ORDER BY t, "State"`
}

// withUnit is p drawn in unit u.
func withUnit(u dashspec.Unit, p dashspec.Panel) dashspec.Panel {
	p.Unit = u
	return p
}

// rayFrame is the Ray dashboard's frame.
func rayFrame(in Input, sections []dashspec.Section) dashspec.Dashboard {
	return dashspec.Dashboard{
		ID: RayID, Title: in.Project + ": Ray",
		Description: "Ray's own metrics and the KubeRay operator's: clusters and nodes with their CPU, GPU and memory use, tasks and actors by state, " +
			"the object store, RayJob executions and RayCluster status, and Ray Serve's requests where Ray Serve runs. From the deploy/ray skill's " +
			"telemetry (forge.Telemetry \"ray\" scraping every Ray node, \"kuberay\" the operator); a panel whose metrics are not collected is empty.",
		Group: dashspec.GroupPlatform, Scope: dashspec.ScopePlatform, Tags: []string{"ray", "ml"}, Sections: sections, DefaultRange: "6h",
	}
}

// Ray is the Ray dashboard.
func Ray(in Input) dashspec.Dashboard {
	d := rayFrame(in, []dashspec.Section{
		{ID: "clusters", Title: "Clusters and nodes", Description: "Ray clusters and their nodes, from each node's own ray_node_* series. A node's figures are its last sample in the range."},
		{ID: "work", Title: "Tasks and actors", Description: "Ray's task and actor state counts, summed over every node that reports them."},
		{ID: "objects", Title: "Object store", Description: "Shared-memory object store use per cluster, and where its objects live."},
		{ID: "operator", Title: "KubeRay operator", Description: "RayJob executions and RayCluster status, from the operator's kuberay_* series."},
		{ID: "serve", Title: "Ray Serve", Description: "Requests through Ray Serve's HTTP proxies, where Ray Serve runs."},
	})
	nodeLast := `last AS (
  SELECT ` + rayK8sCluster + ` AS k8s_cluster, ` + raySession + ` AS session, ` + rayNode + ` AS node, MetricName AS metric, Attributes['GpuIndex'] AS gpu, Attributes['State'] AS state,
         argMax(Value, TimeUnix) AS v, max(TimeUnix) AS at
  FROM otel_metrics_gauge
  WHERE (MetricName IN ('ray_node_cpu_count', 'ray_node_cpu_utilization', 'ray_node_mem_used', 'ray_node_mem_total',
                        'ray_node_gpus_utilization', 'ray_object_store_used_memory', 'ray_object_store_available_memory')
         OR (MetricName = 'ray_resources' AND Attributes['Name'] = 'CPU'))
    AND ` + rayRange + `
  GROUP BY k8s_cluster, session, node, metric, gpu, state)`
	d.Panels = []dashspec.Panel{
		exact(figure("clusters", "ray-clusters", "Ray clusters",
			"Ray clusters (Ray sessions) whose nodes reported in the range.",
			"SELECT uniqExact("+rayK8sCluster+", "+raySession+") AS \"Clusters\" FROM otel_metrics_gauge WHERE MetricName = 'ray_node_cpu_count' AND "+rayRange,
			"", dashspec.UnitCount, dashspec.ColorBlue)),
		exact(figure("clusters", "ray-nodes", "Ray nodes",
			"Ray nodes (head and workers) that reported in the range.",
			"SELECT uniqExact("+rayK8sCluster+", "+raySession+", "+rayNode+") AS \"Nodes\" FROM otel_metrics_gauge WHERE MetricName = 'ray_node_cpu_count' AND "+rayRange,
			"", dashspec.UnitCount, dashspec.ColorBlue)),
		figure("clusters", "ray-cpu", "CPU utilisation",
			"The mean of every node's mean CPU utilisation in the range.",
			"SELECT round(avg(v) / 100, 4) AS \"CPU\" FROM (SELECT avg(Value) AS v FROM otel_metrics_gauge WHERE MetricName = 'ray_node_cpu_utilization' AND "+rayRange+
				" GROUP BY "+rayK8sCluster+", "+raySession+", "+rayNode+")",
			"", dashspec.UnitPercent, dashspec.ColorCyan),
		figure("clusters", "ray-object-store", "Object store used",
			"Object store memory in use at each node's last sample, summed over every node.",
			with(nodeLast)+"\nSELECT sumIf(v, metric = 'ray_object_store_used_memory') AS \"Used\" FROM last",
			"", dashspec.UnitBytes, dashspec.ColorViolet),
		table("clusters", "ray-cluster-table", "Clusters",
			"One row per Ray cluster: its Kubernetes cluster, nodes, the CPUs Ray schedules on (its CPU resource, used and available), the nodes' mean CPU utilisation, "+
				"memory, GPUs and their utilisation (where it has GPUs), and object store use, from each node's last sample in the range.",
			with(rayClustersCTE, nodeLast, `per AS (
  SELECT k8s_cluster, session, uniqExactIf(node, metric = 'ray_node_cpu_count') AS nodes,
         if(countIf(metric = 'ray_resources') = 0, NULL, sumIf(v, metric = 'ray_resources')) AS cpus,
         if(countIf(metric = 'ray_node_cpu_utilization') = 0, NULL, avgIf(v, metric = 'ray_node_cpu_utilization')) AS cpu_util,
         sumIf(v, metric = 'ray_node_mem_used') AS mem_used, sumIf(v, metric = 'ray_node_mem_total') AS mem_total,
         countIf(metric = 'ray_node_gpus_utilization') AS gpus,
         if(gpus = 0, NULL, avgIf(v, metric = 'ray_node_gpus_utilization')) AS gpu_util,
         sumIf(v, metric = 'ray_object_store_used_memory') AS os_used, sumIf(v, metric = 'ray_object_store_available_memory') AS os_free,
         max(at) AS last_seen
  FROM last GROUP BY k8s_cluster, session)`)+`
SELECT `+rayCluster+` AS "Cluster", s.k8s_cluster AS "Kubernetes cluster", s.nodes AS "Nodes", s.cpus AS "CPUs",
       round(s.cpu_util, 1) AS "CPU %", round(s.mem_used / 1073741824, 2) AS "Memory used GiB", round(s.mem_total / 1073741824, 2) AS "Memory GiB",
       if(s.gpus = 0, NULL, s.gpus) AS "GPUs", round(s.gpu_util, 1) AS "GPU %",
       round(s.os_used / 1073741824, 3) AS "Object store used GiB", round((s.os_used + s.os_free) / 1073741824, 3) AS "Object store GiB",
       toDateTime(s.last_seen, 'UTC') AS "Last seen"
FROM per AS s `+rayClustersJoin+`
ORDER BY s.last_seen DESC, "Cluster" LIMIT 500`, 24, 7),
		withUnit(dashspec.UnitPercent, chart("clusters", "ray-cpu-utilization", "CPU utilisation by cluster",
			"Each cluster's mean CPU utilisation over its nodes, per bucket.",
			rayGaugeByCluster("ray_node_cpu_utilization", "avg", " / 100", "CPU"),
			&dashspec.Display{Style: dashspec.StyleLine, TopN: 10}, 12, 7)),
		withUnit(dashspec.UnitBytes, chart("clusters", "ray-memory", "Memory used by cluster",
			"Each cluster's memory in use, summed over its nodes, per bucket.",
			rayGaugeByCluster("ray_node_mem_used", "sum", "", "Memory used"),
			&dashspec.Display{Style: dashspec.StyleArea, TopN: 10}, 12, 7)),
		withUnit(dashspec.UnitPercent, chart("clusters", "ray-gpu-utilization", "GPU utilisation by cluster",
			"Each cluster's mean GPU utilisation over its GPUs, per bucket. Empty on CPU-only clusters.",
			rayGaugeByCluster("ray_node_gpus_utilization", "avg", " / 100", "GPU"),
			&dashspec.Display{Style: dashspec.StyleLine, TopN: 10}, 24, 7)),

		withUnit(dashspec.UnitCount, chart("work", "ray-tasks-active", "Tasks by state",
			"Tasks waiting, scheduled and running, per bucket (finished and failed tasks are in the table). A state Ray reports from both a task's owner and its executor nets out, as Ray counts it.",
			rayStatesSQL("ray_tasks", "Attributes['State'] NOT IN ('FINISHED', 'FAILED')", "Tasks"),
			&dashspec.Display{Style: dashspec.StyleArea, Stack: true, TopN: 10}, 12, 7)),
		withUnit(dashspec.UnitCount, chart("work", "ray-actors", "Actors by state",
			"Actors per state as the cluster's GCS reports them, per bucket.",
			rayStatesSQL("ray_actors", "Attributes['Source'] = 'gcs'", "Actors"),
			&dashspec.Display{Style: dashspec.StyleArea, Stack: true, TopN: 10}, 12, 7)),
		table("work", "ray-tasks-by-name", "Tasks by name",
			"Per task or actor method name: tasks active at the end of the range, and finished and failed ones, as each worker last reported them.",
			`WITH last AS (
  SELECT Attributes['Name'] AS name, Attributes['State'] AS state, argMax(Value, TimeUnix) AS v
  FROM otel_metrics_gauge
  WHERE MetricName = 'ray_tasks' AND `+rayRange+`
  GROUP BY cityHash64(ResourceAttributes, Attributes), name, state)
SELECT name AS "Task", sumIf(v, state NOT IN ('FINISHED', 'FAILED')) AS "Active", sumIf(v, state = 'FINISHED') AS "Finished",
       sumIf(v, state = 'FAILED') AS "Failed"
FROM last GROUP BY name HAVING "Active" + "Finished" + "Failed" > 0
ORDER BY "Failed" DESC, "Finished" DESC, "Task" LIMIT 100`, 24, 7),

		withUnit(dashspec.UnitBytes, chart("objects", "ray-object-store-used", "Object store used by cluster",
			"Each cluster's object store memory in use, summed over its nodes, per bucket.",
			rayGaugeByCluster("ray_object_store_used_memory", "sum", "", "Used"),
			&dashspec.Display{Style: dashspec.StyleArea, TopN: 10}, 12, 7)),
		withUnit(dashspec.UnitBytes, chart("objects", "ray-object-store-location", "Object store by location",
			"Object bytes by where they live: shared memory, the fallback on disk, or spilled.",
			`SELECT t, loc AS "Location", sum(v) AS "Bytes" FROM (
  SELECT `+rayBucket+` AS t, Attributes['Location'] AS loc, cityHash64(ResourceAttributes, Attributes) AS sid, argMax(Value, TimeUnix) AS v
  FROM otel_metrics_gauge
  WHERE MetricName = 'ray_object_store_memory' AND `+rayRange+`
  GROUP BY t, loc, sid)
GROUP BY t, loc ORDER BY t, "Location"`,
			&dashspec.Display{Style: dashspec.StyleArea, Stack: true}, 12, 7)),

		table("operator", "ray-jobs", "RayJobs",
			"One row per RayJob the operator reported in the range: its last deployment status, and the execution duration and retries once it has finished or is retrying (kuberay_job_execution_duration_seconds).",
			`WITH st AS (
  SELECT Attributes['uid'] AS uid, any(Attributes['namespace']) AS ns, any(Attributes['name']) AS name,
         argMax(Attributes['deployment_status'], TimeUnix) AS status, max(TimeUnix) AS seen, any(ResourceAttributes['k8s.cluster.name']) AS k8s_cluster
  FROM otel_metrics_gauge
  WHERE MetricName = 'kuberay_job_deployment_status' AND Value = 1 AND `+rayRange+`
  GROUP BY uid),
dur AS (
  SELECT Attributes['uid'] AS uid, argMax(Value, TimeUnix) AS secs, argMax(Attributes['retry_count'], TimeUnix) AS retries
  FROM otel_metrics_gauge
  WHERE MetricName = 'kuberay_job_execution_duration_seconds' AND `+rayRange+`
  GROUP BY uid)
SELECT concat(st.ns, '/', st.name) AS "RayJob", st.k8s_cluster AS "Kubernetes cluster", st.status AS "Status",
       if(d.uid = '', NULL, round(d.secs, 1)) AS "Execution s", if(d.uid = '', NULL, toUInt32OrZero(d.retries)) AS "Retries",
       toDateTime(st.seen, 'UTC') AS "Last seen"
FROM st LEFT JOIN dur AS d ON d.uid = st.uid
ORDER BY st.seen DESC, "RayJob" LIMIT 500`, 12, 7),
		ranking("operator", "ray-job-status", "RayJobs by status",
			"RayJobs per last deployment status (Complete, Failed, Running, Retrying, …).",
			`SELECT status AS "Status", count() AS "RayJobs" FROM (
  SELECT Attributes['uid'] AS uid, argMax(Attributes['deployment_status'], TimeUnix) AS status
  FROM otel_metrics_gauge
  WHERE MetricName = 'kuberay_job_deployment_status' AND Value = 1 AND `+rayRange+`
  GROUP BY uid)
GROUP BY status ORDER BY "RayJobs" DESC, "Status"`, dashspec.Display{Color: dashspec.ColorBlue}, 12, 7),
		withUnit(dashspec.UnitSeconds, chart("operator", "ray-job-duration", "RayJob execution duration",
			"Each finished (or retrying) RayJob's execution duration, by when the operator last reported it, one series per final status.",
			`SELECT toStartOfInterval(seen, toIntervalSecond({step:UInt32})) AS t, status AS "Status", round(quantileExact(0.5)(secs), 1) AS "p50 duration"
FROM (
  SELECT Attributes['uid'] AS uid, argMax(Attributes['job_deployment_status'], TimeUnix) AS status, argMax(Value, TimeUnix) AS secs, max(TimeUnix) AS seen
  FROM otel_metrics_gauge
  WHERE MetricName = 'kuberay_job_execution_duration_seconds' AND `+rayRange+`
  GROUP BY uid)
GROUP BY t, status ORDER BY t, "Status"`,
			&dashspec.Display{Style: dashspec.StyleBars}, 12, 7)),
		table("operator", "ray-cluster-status", "RayClusters",
			"One row per RayCluster the operator reported in the range: what owns it (a RayJob, a RayService, or None), whether it is provisioned, and how long provisioning took.",
			`SELECT concat(any(Attributes['namespace']), '/', any(Attributes['name'])) AS "RayCluster",
       any(ResourceAttributes['k8s.cluster.name']) AS "Kubernetes cluster",
       argMaxIf(Attributes['owner_kind'], TimeUnix, MetricName = 'kuberay_cluster_info') AS "Owner",
       argMaxIf(Attributes['condition'], TimeUnix, MetricName = 'kuberay_cluster_condition_provisioned' AND Value = 1) AS "Provisioned",
       if(countIf(MetricName = 'kuberay_cluster_provisioned_duration_seconds') = 0, NULL,
          round(argMaxIf(Value, TimeUnix, MetricName = 'kuberay_cluster_provisioned_duration_seconds'), 1)) AS "Provisioning s",
       toDateTime(max(TimeUnix), 'UTC') AS "Last seen"
FROM otel_metrics_gauge
WHERE MetricName IN ('kuberay_cluster_info', 'kuberay_cluster_condition_provisioned', 'kuberay_cluster_provisioned_duration_seconds') AND `+rayRange+`
GROUP BY Attributes['uid']
ORDER BY "Last seen" DESC, "RayCluster" LIMIT 500`, 12, 7),

		chart("serve", "ray-serve-requests", "Serve requests by application",
			"HTTP requests per second through Ray Serve's proxies, one series per application (ray_serve_num_http_requests_total).",
			with(rayDeltaCTE("req", "ray_serve_num_http_requests_total", "application"))+`
SELECT toStartOfInterval(ts, toIntervalSecond({step:UInt32})) AS t, if(label != '', label, '(no route)') AS "Application",
       round(sum(inc) / {step:UInt32}, 3) AS "Requests/s"
FROM req GROUP BY t, "Application" ORDER BY t, "Application"`,
			&dashspec.Display{Style: dashspec.StyleLine, TopN: 10}, 12, 7),
		chart("serve", "ray-serve-errors", "Serve errors by code",
			"Failed HTTP requests per second through Ray Serve's proxies, one series per status code (ray_serve_num_http_error_requests_total).",
			with(rayDeltaCTE("err", "ray_serve_num_http_error_requests_total", "error_code"))+`
SELECT toStartOfInterval(ts, toIntervalSecond({step:UInt32})) AS t, label AS "Code", round(sum(inc) / {step:UInt32}, 3) AS "Errors/s"
FROM err GROUP BY t, label HAVING sum(inc) > 0 ORDER BY t, "Code"`,
			&dashspec.Display{Style: dashspec.StyleBars, Stack: true, Color: dashspec.ColorDanger}, 12, 7),
		{Section: "serve", ID: "ray-serve-latency", Title: "Serve latency",
			Description: "p50 and p95 of Ray Serve's HTTP request latency per bucket, over every application (ray_serve_http_request_latency_ms), interpolated inside its histogram buckets.",
			Kind:        dashspec.KindSQL, Unit: dashspec.UnitMillis, Width: 12, Height: 7,
			Display: &dashspec.Display{Style: dashspec.StyleLine},
			SQL: with(rayLatencyCTE, `b AS (
  SELECT toStartOfInterval(ts, toIntervalSecond({step:UInt32})) AS t, bounds, sumForEach(incs) AS c
  FROM lat GROUP BY t, bounds)`) + `
SELECT t, round(` + histQuantile(0.5) + `, 1) AS "p50", round(` + histQuantile(0.95) + `, 1) AS "p95"
FROM b WHERE arraySum(c) > 0 ORDER BY t`},
		table("serve", "ray-serve-replicas", "Serve replicas",
			"Per application and deployment: its replicas at the end of the range and how many reported healthy (ray_serve_deployment_replica_healthy).",
			`SELECT app AS "Application", deployment AS "Deployment", count() AS "Replicas", countIf(v = 1) AS "Healthy", toDateTime(max(at), 'UTC') AS "Last seen"
FROM (
  SELECT Attributes['application'] AS app, Attributes['deployment'] AS deployment, Attributes['replica'] AS replica,
         argMax(Value, TimeUnix) AS v, max(TimeUnix) AS at
  FROM otel_metrics_gauge
  WHERE MetricName = 'ray_serve_deployment_replica_healthy' AND `+rayRange+`
  GROUP BY app, deployment, replica)
WHERE at >= (SELECT max(TimeUnix) FROM otel_metrics_gauge WHERE MetricName = 'ray_serve_deployment_replica_healthy' AND `+rayRange+`) - INTERVAL 5 MINUTE
GROUP BY app, deployment ORDER BY "Application", "Deployment" LIMIT 500`, 12, 7),
	}
	return d
}
