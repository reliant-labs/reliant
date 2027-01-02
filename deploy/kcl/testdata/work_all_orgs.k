"""Fixture for RELIANT_WORK_ALL_ORGS's deployment default and override."""
import config_gen
import workloads

_default = config_gen.ReliantProcess {
    reliant_config = config_gen.ReliantConfig {}
    server_process_config = config_gen.ServerProcessConfig {}
    database_config = config_gen.DatabaseConfig {}
}
_disabled = config_gen.ReliantProcess {
    reliant_config = config_gen.ReliantConfig {}
    server_process_config = config_gen.ServerProcessConfig {
        work.all_orgs = False
    }
    database_config = config_gen.DatabaseConfig {}
}
default_api = config_gen.workloadEnvMap(_default, workloads.api_server)
default_worker = config_gen.workloadEnvMap(_default, workloads.temporal_worker)
disabled_api = config_gen.workloadEnvMap(_disabled, workloads.api_server)
disabled_worker = config_gen.workloadEnvMap(_disabled, workloads.temporal_worker)
