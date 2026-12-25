# Real KubeRay recording (k3d e2e)

protojson of `ListMlRuns` / `GetMlRun` recorded by control-plane#5119
(`control-plane/e2e/ml_ray`, `testdata/recorded/`), copied verbatim: KubeRay
1.8.0 and Ray 2.52.0 on CPU, under Kueue (local queue `ray-queue`, flavor
`cpu`).

- `ray-standalone`: a standalone RayCluster, RUNNING, one attempt (world
  size 1: the head only), its own Kueue Workload.
- `ray-retry`: a RayJob that SUCCEEDED after a retry: Ray cluster 1 ended
  UNKNOWN ("KubeRay retried rayjob ray-retry on a new RayCluster"), Ray
  cluster 2 COMPLETED; one Workload for both.

`get_ml_run_raycluster.json` is `GetMlRun` of `ray-standalone` once the
suite's collector scraped every Ray node as forge's deploy/ray skill declares
(port 8080, `ray_.*`): its `summary` carries Ray's own metrics under the
`ray.*` keys (CPU utilisation, memory, object store, nodes, Ray's CPUs), as
the list row does. Re-recorded by the Ray-metrics follow-up of
control-plane#5119 (`ML_RAY_E2E=1 go test -tags e2e ./e2e/ml_ray/ -update`).

Unset, as control-plane derives them: accelerators (CPU only), the
Workload's GPUs and priority, node ids, pod start, steps, cost, goodput,
recovery. The two files were anonymised apart, so `get_ml_run.json`'s run id
differs from the list's `ray-retry` id; the test answers GetMlRun by name.
