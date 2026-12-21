package obsbuiltin

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

// raySeed is an hour of Ray telemetry, one scrape a minute from 00:00, shaped
// like a live Ray 2.52 cluster's (labels as the head and a worker export
// them, the pod as the pod scrape stamps it):
//
//	every node's ray_node_cpu_count is the host's 48 (no CPU limit), its
//	    Ray CPUs (ray_resources Name=CPU, used + available) its own;
//	ml/train (k3d-gpu, session s1): head train-head-abcde (2 CPUs at 10%,
//	    1 of 4 GiB, 100 MB of 500 MB object store) and worker
//	    train-cpu-group-worker-fghij (4 CPUs at 50%, 3 of 8 GiB, 300 MB of
//	    1000 MB): a group name with a dash, joined to the head by session;
//	session s2: a worker whose head is not scraped (1 CPU at 90%).
//	tasks: f finished 20 (its owner), 2 running (its executor), and one
//	    SUBMITTED_TO_WORKER the owner counts +1 and the executor -1 (nets 0);
//	actors: 3 ALIVE by the GCS, 3 ALIVE_IDLE by their executor (not counted).
//	KubeRay: RayJob ml/pj Running until :30, then Complete after 41.2s;
//	    RayJob ml/bad Failed after 10s on its second try; RayCluster ml/train
//	    owned by a RayJob, provisioned in 36.4s.
//	Serve: app hello at 1 request/s and a 500 every 10 s from :00 (counters
//	    start at :55 the hour before, in the lookback), each minute's 60
//	    requests half under 1 ms and half under 2 ms; replicas r1 healthy,
//	    r2 not.
func raySeed(db string) string {
	base := time.Date(2026, 3, 16, 0, 0, 0, 0, time.UTC)
	at := func(m int) string { return base.Add(time.Duration(m) * time.Minute).Format("2006-01-02 15:04:05") }
	res := func(pod string) string {
		return fmt.Sprintf("{'service.name': 'ray', 'k8s.cluster.name': 'k3d-gpu', 'k8s.namespace.name': 'ml', 'service.instance.id': '%s:8080'}", pod)
	}
	attrs := func(pod string, kv ...string) string {
		parts := []string{"'pod': '" + pod + "'"}
		for i := 0; i < len(kv); i += 2 {
			parts = append(parts, "'"+kv[i]+"': '"+kv[i+1]+"'")
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	var gauge, sum, hist []string
	g := func(pod, metric string, m int, v float64, kv ...string) {
		gauge = append(gauge, fmt.Sprintf("(%s, 'ray', '%s', %s, '%s', %g)", res(pod), metric, attrs(pod, kv...), at(m), v))
	}
	type node struct {
		pod, ip, session, head                  string
		cpus, util, used, total, osUsed, osFree float64
	}
	nodes := []node{
		{"train-head-abcde", "10.0.0.1", "s1", "true", 2, 10, 1 << 30, 4 << 30, 100e6, 400e6},
		{"train-cpu-group-worker-fghij", "10.0.0.2", "s1", "false", 4, 50, 3 << 30, 8 << 30, 300e6, 700e6},
		{"other-cpu-worker-klmno", "10.0.0.9", "s2", "false", 1, 90, 1 << 30, 2 << 30, 0, 100e6},
	}
	for m := 0; m < 60; m++ {
		for _, n := range nodes {
			node := []string{"SessionName", n.session, "ip", n.ip, "IsHeadNode", n.head}
			g(n.pod, "ray_node_cpu_count", m, 48, node...) // the host's: no CPU limit
			res := []string{"SessionName", n.session, "NodeAddress", n.ip, "Component", "raylet", "Name", "CPU"}
			g(n.pod, "ray_resources", m, n.cpus-1, append(res, "State", "AVAILABLE")...)
			g(n.pod, "ray_resources", m, 1, append(res, "State", "USED")...)
			g(n.pod, "ray_resources", m, 1e9, "SessionName", n.session, "NodeAddress", n.ip, "Name", "memory", "State", "AVAILABLE")
			g(n.pod, "ray_node_cpu_utilization", m, n.util, node...)
			g(n.pod, "ray_node_mem_used", m, n.used, node...)
			g(n.pod, "ray_node_mem_total", m, n.total, node...)
			store := []string{"SessionName", n.session, "NodeAddress", n.ip, "Component", "raylet"}
			g(n.pod, "ray_object_store_used_memory", m, n.osUsed, store...)
			g(n.pod, "ray_object_store_available_memory", m, n.osFree, store...)
			g(n.pod, "ray_object_store_memory", m, n.osUsed, append(store, "Location", "MMAP_SHM", "ObjectState", "SEALED")...)
		}
		head, worker := nodes[0], nodes[1]
		task := func(n node, src, state, name string, v float64) {
			g(n.pod, "ray_tasks", m, v, "SessionName", "s1", "NodeAddress", n.ip, "Source", src, "State", state, "Name", name, "WorkerId", n.ip+src)
		}
		task(head, "owner", "FINISHED", "f", 20)
		task(head, "owner", "SUBMITTED_TO_WORKER", "f", 1)
		task(worker, "executor", "SUBMITTED_TO_WORKER", "f", -1)
		task(worker, "executor", "RUNNING", "f", 2)
		g(head.pod, "ray_actors", m, 3, "SessionName", "s1", "Source", "gcs", "State", "ALIVE", "Name", "Counter")
		g(worker.pod, "ray_actors", m, 3, "SessionName", "s1", "Source", "executor", "State", "ALIVE_IDLE", "Name", "Counter")
		g(head.pod, "ray_serve_deployment_replica_healthy", m, 1, "SessionName", "s1", "application", "hello", "deployment", "Hello", "replica", "r1")
		g(head.pod, "ray_serve_deployment_replica_healthy", m, 0, "SessionName", "s1", "application", "hello", "deployment", "Hello", "replica", "r2")

		op := "kuberay-operator-5fdc"
		if m < 30 {
			g(op, "kuberay_job_deployment_status", m, 1, "namespace", "ml", "name", "pj", "uid", "u-pj", "deployment_status", "Running")
		} else {
			g(op, "kuberay_job_deployment_status", m, 1, "namespace", "ml", "name", "pj", "uid", "u-pj", "deployment_status", "Complete")
			g(op, "kuberay_job_execution_duration_seconds", m, 41.2, "namespace", "ml", "name", "pj", "uid", "u-pj", "job_deployment_status", "Complete", "retry_count", "0")
		}
		g(op, "kuberay_job_deployment_status", m, 1, "namespace", "ml", "name", "bad", "uid", "u-bad", "deployment_status", "Failed")
		g(op, "kuberay_job_execution_duration_seconds", m, 10, "namespace", "ml", "name", "bad", "uid", "u-bad", "job_deployment_status", "Failed", "retry_count", "1")
		g(op, "kuberay_cluster_info", m, 1, "namespace", "ml", "name", "train", "uid", "u-train", "owner_kind", "RayJob")
		g(op, "kuberay_cluster_condition_provisioned", m, 1, "namespace", "ml", "name", "train", "uid", "u-train", "condition", "true")
		g(op, "kuberay_cluster_provisioned_duration_seconds", m, 36.4, "namespace", "ml", "name", "train", "uid", "u-train")
	}
	start := base.Add(-5 * time.Minute).Format("2006-01-02 15:04:05")
	for m := -5; m < 60; m++ {
		n := float64(m + 6) // requests so far, a minute's worth per scrape
		pod := nodes[0].pod
		srv := []string{"SessionName", "s1", "application", "hello", "route", "/hello", "method", "GET"}
		sum = append(sum,
			fmt.Sprintf("(%s, 'ray', 'ray_serve_num_http_requests_total', %s, '%s', '%s', %g, 2, true)", res(pod), attrs(pod, append(srv, "status_code", "200")...), start, at(m), 60*n),
			fmt.Sprintf("(%s, 'ray', 'ray_serve_num_http_error_requests_total', %s, '%s', '%s', %g, 2, true)", res(pod), attrs(pod, append(srv, "error_code", "500")...), start, at(m), 6*n))
		hist = append(hist, fmt.Sprintf("(%s, 'ray', 'ray_serve_http_request_latency_ms', %s, '%s', '%s', %d, %g, [%d, %d, 0, 0, 0], [1, 2, 5, 10], 2)",
			res(pod), attrs(pod, srv...), start, at(m), int(60*n), 90*n, int(30*n), int(30*n)))
	}
	return "INSERT INTO " + db + ".otel_metrics_gauge (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value) VALUES\n" +
		strings.Join(gauge, ",\n") + ";\n" +
		"INSERT INTO " + db + ".otel_metrics_sum (ResourceAttributes, ServiceName, MetricName, Attributes, StartTimeUnix, TimeUnix, Value, AggregationTemporality, IsMonotonic) VALUES\n" +
		strings.Join(sum, ",\n") + ";\n" +
		"INSERT INTO " + db + ".otel_metrics_histogram (ResourceAttributes, ServiceName, MetricName, Attributes, StartTimeUnix, TimeUnix, Count, Sum, BucketCounts, ExplicitBounds, AggregationTemporality) VALUES\n" +
		strings.Join(hist, ",\n") + ";\n"
}

// TestRayOnAnHour pins every Ray statement over raySeed, worked by hand.
func TestRayOnAnHour(t *testing.T) {
	ch := newClickHouse(t, "forge_obsbuiltin_ray", raySeed("forge_obsbuiltin_ray"))
	start := time.Date(2026, 3, 16, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	d := Ray(Input{Project: "shop"})
	const step = 1800
	for _, c := range []struct{ panel, want string }{
		{"ray-clusters", "2"},
		{"ray-nodes", "3"},
		// (10 + 50 + 90) / 3 nodes.
		{"ray-cpu", "0.5"},
		{"ray-object-store", "400000000"},
		// train: 2 nodes, 6 CPUs at (10 + 50) / 2, 4 of 12 GiB, 0.4 GB of
		// 1.5 GB object store; s2 has no head scraped, so it is its session.
		{"ray-cluster-table", strings.Join([]string{
			"ml/train\tk3d-gpu\t2\t6\t30\t4\t12\t\\N\t\\N\t0.373\t1.397\t2026-03-16 00:59:00",
			"session s2\tk3d-gpu\t1\t1\t90\t1\t2\t\\N\t\\N\t0\t0.093\t2026-03-16 00:59:00",
		}, "\n")},
		{"ray-cpu-utilization", strings.Join([]string{
			"2026-03-16 00:00:00\tml/train (k3d-gpu)\t0.3", "2026-03-16 00:00:00\tsession s2 (k3d-gpu)\t0.9",
			"2026-03-16 00:30:00\tml/train (k3d-gpu)\t0.3", "2026-03-16 00:30:00\tsession s2 (k3d-gpu)\t0.9",
		}, "\n")},
		// SUBMITTED_TO_WORKER nets out (+1 owner, -1 executor); FINISHED is
		// in the table.
		{"ray-tasks-active", "2026-03-16 00:00:00\tRUNNING\t2\n2026-03-16 00:30:00\tRUNNING\t2"},
		{"ray-actors", "2026-03-16 00:00:00\tALIVE\t3\n2026-03-16 00:30:00\tALIVE\t3"},
		{"ray-tasks-by-name", "f\t2\t20\t0"},
		{"ray-object-store-location", "2026-03-16 00:00:00\tMMAP_SHM\t400000000\n2026-03-16 00:30:00\tMMAP_SHM\t400000000"},
		{"ray-jobs", strings.Join([]string{
			"ml/bad\tk3d-gpu\tFailed\t10\t1\t2026-03-16 00:59:00",
			"ml/pj\tk3d-gpu\tComplete\t41.2\t0\t2026-03-16 00:59:00",
		}, "\n")},
		{"ray-job-status", "Complete\t1\nFailed\t1"},
		{"ray-cluster-status", "ml/train\tk3d-gpu\tRayJob\ttrue\t36.4\t2026-03-16 00:59:00"},
		// 60 requests and 6 errors a minute; the first sample in the range
		// counts against the lookback's.
		{"ray-serve-requests", "2026-03-16 00:00:00\thello\t1\n2026-03-16 00:30:00\thello\t1"},
		{"ray-serve-errors", "2026-03-16 00:00:00\t500\t0.1\n2026-03-16 00:30:00\t500\t0.1"},
		// Half of each minute's requests in (0, 1] ms and half in (1, 2]:
		// the p50 is 1 ms, the p95 1 + (0.95·N − N/2)/(N/2) = 1.9 ms.
		{"ray-serve-latency", "2026-03-16 00:00:00\t1\t1.9\n2026-03-16 00:30:00\t1\t1.9"},
		{"ray-serve-replicas", "hello\tHello\t2\t1\t2026-03-16 00:59:00"},
	} {
		p := panel(t, d, c.panel)
		got, err := ch.tryScoped(p.SQL, obsquery.Scope{Start: start, End: end}, step, "e1")
		if err != nil {
			t.Errorf("%s: %v", c.panel, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s =\n%s\nwant\n%s", c.panel, got, c.want)
		}
	}
}

// rayClustersSeed is six minutes of two RayClusters both named ml/train, one
// in each of the Kubernetes clusters east and west, scraped every minute
// from 00:00:
//
//	east, session sA (head train-head-aaaaa, minutes 0-3): two GPUs on the
//	    one node at 20% and 80%, 1 GiB in use; then restarted as session
//	    sA2 (head train-head-ccccc, minutes 4-5): GPUs at 60% and 100%,
//	    5 GiB in use;
//	west, session sB (head train-head-bbbbb, minutes 0-5): one GPU at 40%,
//	    2 GiB in use.
func rayClustersSeed(db string) string {
	base := time.Date(2026, 3, 16, 0, 0, 0, 0, time.UTC)
	var rows []string
	type head struct {
		k8s, session, pod string
		from, to          int
		gpus              []float64
		mem               float64
	}
	for _, h := range []head{
		{"east", "sA", "train-head-aaaaa", 0, 3, []float64{20, 80}, 1 << 30},
		{"east", "sA2", "train-head-ccccc", 4, 5, []float64{60, 100}, 5 << 30},
		{"west", "sB", "train-head-bbbbb", 0, 5, []float64{40}, 2 << 30},
	} {
		res := fmt.Sprintf("{'service.name': 'ray', 'k8s.cluster.name': '%s', 'k8s.namespace.name': 'ml'}", h.k8s)
		g := func(m int, metric string, v float64, kv ...string) {
			attrs := []string{"'pod': '" + h.pod + "'", "'SessionName': '" + h.session + "'", "'ip': '10.0.0.1'", "'IsHeadNode': 'true'"}
			for i := 0; i < len(kv); i += 2 {
				attrs = append(attrs, "'"+kv[i]+"': '"+kv[i+1]+"'")
			}
			rows = append(rows, fmt.Sprintf("(%s, 'ray', '%s', {%s}, '%s', %g)", res, metric, strings.Join(attrs, ", "),
				base.Add(time.Duration(m)*time.Minute).Format("2006-01-02 15:04:05"), v))
		}
		for m := h.from; m <= h.to; m++ {
			g(m, "ray_node_cpu_count", 8)
			g(m, "ray_node_mem_used", h.mem)
			for i, u := range h.gpus {
				g(m, "ray_node_gpus_utilization", u, "GpuIndex", fmt.Sprint(i))
			}
		}
	}
	return "INSERT INTO " + db + ".otel_metrics_gauge (ResourceAttributes, ServiceName, MetricName, Attributes, TimeUnix, Value) VALUES\n" +
		strings.Join(rows, ",\n") + ";\n"
}

// TestRayClusterSeriesKeepGPUsAndKubernetesClusters pins the per-cluster
// gauge series over rayClustersSeed in two three-minute buckets: a node's
// GPUs are averaged one by one, a RayCluster of the same name in two
// Kubernetes clusters is two series, and a restart inside a bucket reads only
// the session that reported last.
func TestRayClusterSeriesKeepGPUsAndKubernetesClusters(t *testing.T) {
	ch := newClickHouse(t, "forge_obsbuiltin_ray_clusters", rayClustersSeed("forge_obsbuiltin_ray_clusters"))
	start := time.Date(2026, 3, 16, 0, 0, 0, 0, time.UTC)
	end := start.Add(6 * time.Minute)
	d := Ray(Input{Project: "shop"})
	const step = 180
	for _, c := range []struct{ panel, want string }{
		// east: (20 + 80) / 2 in the first bucket, then sA2's (60 + 100) / 2.
		{"ray-gpu-utilization", strings.Join([]string{
			"2026-03-16 00:00:00\tml/train (east)\t0.5", "2026-03-16 00:00:00\tml/train (west)\t0.4",
			"2026-03-16 00:03:00\tml/train (east)\t0.8", "2026-03-16 00:03:00\tml/train (west)\t0.4",
		}, "\n")},
		// east's second bucket is sA2's 5 GiB alone, not sA's 1 GiB added.
		{"ray-memory", strings.Join([]string{
			"2026-03-16 00:00:00\tml/train (east)\t1073741824", "2026-03-16 00:00:00\tml/train (west)\t2147483648",
			"2026-03-16 00:03:00\tml/train (east)\t5368709120", "2026-03-16 00:03:00\tml/train (west)\t2147483648",
		}, "\n")},
		{"ray-clusters", "3"},
	} {
		p := panel(t, d, c.panel)
		got, err := ch.tryScoped(p.SQL, obsquery.Scope{Start: start, End: end}, step, "e1")
		if err != nil {
			t.Errorf("%s: %v", c.panel, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s =\n%s\nwant\n%s", c.panel, got, c.want)
		}
	}
}
