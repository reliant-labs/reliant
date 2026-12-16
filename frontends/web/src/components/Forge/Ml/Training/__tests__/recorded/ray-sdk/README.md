# Real Ray Train recording (k3d e2e, forge's SDK)

protojson of `ListMlRuns` / `GetMlRun` recorded by control-plane's
`e2e/ml_ray` `TestMLRayTrainSDK` (`testdata/recorded/train_sdk_*.json`),
copied verbatim: KubeRay 1.8.0 and Ray 2.52.0 on CPU, a RayJob running forge's
Ray Train example (`sdk/python/examples/Dockerfile.ray`) with two Ray Train
workers reporting through `reliant_forge.train.ray`.

- `ray-train`: a RayJob that SUCCEEDED after a retry, NOT untracked. Ray
  cluster 1 trained steps 1-30, published its checkpoint at step 10, then its
  driver failed (20 steps lost); Ray cluster 2 trained steps 1-30 with its
  checkpoint at step 15 and COMPLETED. Both clusters' workers reported
  `ml.attempt` 1: control-plane put each cluster's rows on its own attempt.
  Summary scalars `loss`, `w`, `b`; step breakdown `forward`, `optimizer`.

Unset, as control-plane derives them for a Ray run: accelerators (CPU only),
node ids, pod start, ranks, recovery stages, cost; no Kueue Workload (the
RayJob is not queued).
