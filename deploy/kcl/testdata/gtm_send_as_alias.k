# control-plane's lib/reliant_process.k inherits ServerProcessConfig.gtm
# defaults for prod. Exercise that shared projection for both sending roles,
# including an operator's explicit false override.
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
        gtm.send_as_alias_enabled = False
    }
    database_config = config_gen.DatabaseConfig {}
}

shared_prod_api = config_gen.workloadEnvMap(_default, workloads.api_server)
shared_prod_worker = config_gen.workloadEnvMap(_default, workloads.temporal_worker)
disabled_api = config_gen.workloadEnvMap(_disabled, workloads.api_server)
disabled_worker = config_gen.workloadEnvMap(_disabled, workloads.temporal_worker)
