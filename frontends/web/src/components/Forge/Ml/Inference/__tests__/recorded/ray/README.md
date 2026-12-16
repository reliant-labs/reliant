# Real Ray Serve recording (k3d e2e)

protojson of `ListMlInferenceServices` / `GetMlInferenceService` recorded by
control-plane's `e2e/ml_ray` `TestMLRayServing` (`testdata/recorded/`, the
KubeRay follow-up stacked on control-plane#5119), copied verbatim: KubeRay
1.8.0 and Ray 2.52.0 on CPU, a RayService `echo` in namespace `serve` serving a
tiny Ray Serve app with no model on a head-only Ray cluster. The cluster
collector ships the RayServices and RayClusters and scrapes the Ray head's
`ray_serve_*` metrics with the pipeline forge's node agent renders for the
serving skill's `forge.Telemetry`; the real handlers answer through the real
observability read gate.

- `get_ml_inference_service_ray_serve_running.json`: the service running on
  Ray cluster `echo-00001` (release `v1`), after 66 requests through the Serve
  proxy, 6 of them answered 500 (error ratio 6/66), e2e p95 measured.
- `get_ml_inference_service_ray_serve.json` and
  `list_ml_inference_services_ray_serve.json`: the same service mid-upgrade to
  release `v2`, whose new Ray cluster (`echo-00002`) asks for 500 CPUs and so
  never schedules: KubeRay's `UpgradeInProgress` reason is
  `BothActivePendingClustersExist`; the active cluster still serves (traffic 1,
  head ready), the pending one takes none (head not ready).

Unset, as control-plane derives them: model, env, promotion and verdict (a
RayService is observed, not on the release ledger), TTFT, ITL, queue, tokens,
KV cache (`"NaN"`: Ray Serve reports none), SLO, busy, GPUs, replicas and cost.
KubeRay reported no Serve application status on the RayService while it was
mid-upgrade, so that recording has no `Serve app` fact. Do not edit by hand.

Regenerate (needs docker, k3d, helm and network):

```bash
cd ../control-plane
ML_RAY_SERVING_E2E=1 go test -tags e2e ./e2e/ml_ray/ -run '^TestMLRayServing$' -v -timeout 30m -update
cp e2e/ml_ray/testdata/recorded/*_ray_serve*.json \
  ../reliant/frontends/web/src/components/Forge/Ml/Inference/__tests__/recorded/ray/
```
