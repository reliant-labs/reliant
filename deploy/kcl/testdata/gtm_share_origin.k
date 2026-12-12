# Exercise the actual workload projection with sharing enabled and default off.
import config_gen
import workloads

_default = config_gen.ReliantProcess {
    reliant_config = config_gen.ReliantConfig {}
    server_process_config = config_gen.ServerProcessConfig {}
    database_config = config_gen.DatabaseConfig {}
    api_server_config = config_gen.ApiServerConfig {}
    worker_config = config_gen.WorkerConfig {}
    gateway_config = config_gen.GatewayConfig {}
}
_enabled = _default | {server_process_config.gtm.share_origin = "https://share.example.com"}

cases = {
    enabled_api = config_gen.workloadEnvMap(_enabled, workloads.api_server)
    enabled_worker = config_gen.workloadEnvMap(_enabled, workloads.temporal_worker)
    enabled_gateway = config_gen.workloadEnvMap(_enabled, workloads.daemon_gateway)
    default_api = config_gen.workloadEnvMap(_default, workloads.api_server)
    default_worker = config_gen.workloadEnvMap(_default, workloads.temporal_worker)
}
