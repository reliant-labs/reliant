# control-plane's lib/reliant_process.k composes ApiServerConfig without
# limiter overrides: shared/prod therefore inherit these schema defaults.
import config_gen
import workloads
import dev.config as devcfg

_process = lambda api: config_gen.ApiServerConfig -> config_gen.ReliantProcess {
    config_gen.ReliantProcess {
        reliant_config = config_gen.ReliantConfig {}
        server_process_config = config_gen.ServerProcessConfig {}
        database_config = config_gen.DatabaseConfig {}
        api_server_config = api
    }
}

shared_prod_api = config_gen.workloadEnvMap(_process(config_gen.ApiServerConfig {}), workloads.api_server)
dev_api = config_gen.workloadEnvMap(devcfg.reliant_process, workloads.api_server)
overridden_api = config_gen.workloadEnvMap(_process(config_gen.ApiServerConfig {
    service_account_key_starts_per_minute = 7
    service_account_key_max_active_runs = 8
    service_account_org_starts_per_minute = 9
    service_account_org_max_active_runs = 11
}), workloads.api_server)
