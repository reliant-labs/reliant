# Real ML training recording (k3d e2e)

protojson of `ListMlRuns` / `GetMlRun` recorded by control-plane#4657
(`control-plane/e2e/ml_training`, `testdata/recorded/`): a CPU gloo TrainJob
under Kueue on fake GPUs, with a pod killed mid-run. Attempt 1 ended UNKNOWN
("pod … deleted (exit 1)", 13 steps lost); attempt 2 resumed from step 59 after
a 10.7 s recovery (sub-second and 0 s stages) and completed.
