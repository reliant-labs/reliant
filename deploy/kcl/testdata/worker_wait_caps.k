# Exercise the shared worker workload projection used by deployment bindings.
import config_gen as c
import workloads

defaults = c.workloadEnvMap(c.ReliantProcess {}, workloads.temporal_worker)
overrides = c.workloadEnvMap(c.ReliantProcess {
    worker_config = c.WorkerConfig {
        wait_max_open_per_chat = 7
        wait_max_open_per_org = 123
        wait_max_conditions = 4
        wait_max_timeout = "48h"
    }
}, workloads.temporal_worker)
