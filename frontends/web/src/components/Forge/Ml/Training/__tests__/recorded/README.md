# Recorded ML training responses

protojson of control-plane `MlEarlyAccessService.ListMlRuns` / `GetMlRun`, copied
from control-plane `internal/mltraining/testdata/recorded/` (the handler unit
tests' synthetic pair, slice-T contract §6): resnet SUCCEEDED untracked with one
attempt, llama-ft RUNNING with two attempts (attempt 1 UNKNOWN "pod … deleted
(exit 137)", attempt 2 resumed from step 1000 after a 7-stage, 95 s recovery,
`automatic = false`), gpt QUEUED behind Kueue. Unset in phase 1: ranks, cost,
health, config, key numbers, experiment, cohort, ETA.

The real k3d e2e recording is in `e2e/`; this pair stays for
QUEUED, UNTRACKED and PARTIAL. The
UNTRACKED-detail case is a synthetic variant built in the test.

The real KubeRay recording (a RayJob retried on a new RayCluster, and a
standalone RayCluster; control-plane#5119) is in `ray/`, rendered by
`../ray.render.test.tsx`.

The real Ray Train recording (a RayJob whose workers report through forge's
SDK, `reliant_forge.train.ray`; control-plane `e2e/ml_ray` TestMLRayTrainSDK)
is in `ray-sdk/`, rendered by `../raySdk.render.test.tsx`.
