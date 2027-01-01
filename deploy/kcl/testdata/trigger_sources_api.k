# API deployment projection consumed by TestTriggerSourcesFromKCL.
import config_gen
import workloads

_process = lambda sources: str -> config_gen.ReliantProcess {
    config_gen.ReliantProcess {
        reliant_config = config_gen.ReliantConfig {}
        server_process_config = config_gen.ServerProcessConfig {}
        database_config = config_gen.DatabaseConfig {}
        api_server_config = config_gen.ApiServerConfig {control_plane_trigger_sources = sources}
        worker_config = config_gen.WorkerConfig {}
        gateway_config = config_gen.GatewayConfig {}
    }
}

cases = {
    default = config_gen.workloadEnvMap(_process(""), workloads.api_server)
    configured = config_gen.workloadEnvMap(_process("contact=trigger-contact,feedback=trigger-feedback"), workloads.api_server)
    malformed = config_gen.workloadEnvMap(_process("contact"), workloads.api_server)
    missing_target = config_gen.workloadEnvMap(_process("contact="), workloads.api_server)
    missing_source = config_gen.workloadEnvMap(_process("=trigger-contact"), workloads.api_server)
    duplicate = config_gen.workloadEnvMap(_process("contact=trigger-contact,contact=trigger-feedback"), workloads.api_server)
}
