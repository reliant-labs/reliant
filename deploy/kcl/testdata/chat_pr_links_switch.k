# Fixture for TestChatPRLinksSwitchRenderedEnvironment. Project the real
# workload roots so losing the switch from a root's reach fails the test,
# especially the worker that writes shell PR links.
import config_gen
import workloads
import dev.config as devcfg

_process = lambda reliant: config_gen.ReliantConfig -> config_gen.ReliantProcess {
    config_gen.ReliantProcess {
        reliant_config = reliant
        server_process_config = config_gen.ServerProcessConfig {}
        database_config = config_gen.DatabaseConfig {}
        api_server_config = config_gen.ApiServerConfig {}
        worker_config = config_gen.WorkerConfig {}
        gateway_config = config_gen.GatewayConfig {}
    }
}

_roots = {
    "api" = workloads.api_server
    "worker" = workloads.temporal_worker
    "gateway" = workloads.daemon_gateway
}
_default = _process(config_gen.ReliantConfig {})
_enabled = _process(config_gen.ReliantConfig {chat_pr_links = {enable_shell_pr_links = True}})

gate_default = {root: config_gen.workloadEnvMap(_default, workload) for root, workload in _roots}
gate_on = {root: config_gen.workloadEnvMap(_enabled, workload) for root, workload in _roots}
dev = {root: config_gen.workloadEnvMap(devcfg.reliant_process, workload) for root, workload in _roots}
