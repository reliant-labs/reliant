# Recorded ML training responses

protojson of control-plane `MlEarlyAccessService.ListMlRuns` / `GetMlRun`, shaped
by the slice-T contract §5: one implicit `train` phase (CUSTOM, orchestrator
TrainJob), two attempts (attempt 1 UNKNOWN "pod … deleted (exit 137)", attempt 2
with a 7-stage recovery, `automatic = false`), the Kueue workload, DURABLE and
PARTIAL checkpoints, `launchedVia = "observed"`, goodput NaN (not collected), no
cost, experiment, insights, layer stats, tokens, hooks or spares.

Replace with the control-plane e2e recording
(`control-plane/e2e/ml_training/testdata/recorded/`) when it exists.
