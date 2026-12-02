# Recorded ML training responses

protojson of control-plane `MlEarlyAccessService.ListMlRuns` / `GetMlRun`, copied
from control-plane `internal/mltraining/testdata/recorded/` (the handler unit
tests' synthetic pair, slice-T contract §6): resnet SUCCEEDED untracked with one
attempt, llama-ft RUNNING with two attempts (attempt 1 UNKNOWN "pod … deleted
(exit 137)", attempt 2 resumed from step 1000 after a 7-stage, 95 s recovery,
`automatic = false`), gpt QUEUED behind Kueue. Unset in phase 1: ranks, cost,
health, config, key numbers, experiment, cohort, ETA.

Replace with the k3d e2e recording
(`control-plane/e2e/ml_training/testdata/recorded/`) when it exists. The
UNTRACKED-detail case is a synthetic variant built in the test.
