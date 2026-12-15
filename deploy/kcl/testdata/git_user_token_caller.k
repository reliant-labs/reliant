# Exercise the actual workload projection, with a non-default secret reference.
# Not an environment: nothing imports this fixture.
import config_gen
import workloads

_process = config_gen.ReliantProcess {
    reliant_config = config_gen.ReliantConfig {}
    server_process_config = config_gen.ServerProcessConfig {
        control_plane.git_user_token_caller_secret = {name = "caller-signing", key = "assertion-key"}
    }
    database_config = config_gen.DatabaseConfig {}
    api_server_config = config_gen.ApiServerConfig {}
    worker_config = config_gen.WorkerConfig {}
    gateway_config = config_gen.GatewayConfig {}
}

_api = workloads.api_server | {config_secrets = ["GIT_USER_TOKEN_CALLER_SECRET"]}
_worker = workloads.temporal_worker | {config_secrets = ["GIT_USER_TOKEN_CALLER_SECRET"]}

cases = {
    opted_api = config_gen.workloadEnvMap(_process, _api)
    opted_worker = config_gen.workloadEnvMap(_process, _worker)
    unopted_api = config_gen.workloadEnvMap(_process, workloads.api_server)
    unopted_worker = config_gen.workloadEnvMap(_process, workloads.temporal_worker)
    gateway = config_gen.workloadEnvMap(_process, workloads.daemon_gateway)
}
