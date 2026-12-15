# API workload projection consumed by TestWorkspaceUploadConfigFromKCL.
import config_gen
import workloads

_process = lambda api: config_gen.ApiServerConfig -> config_gen.ReliantProcess {
    config_gen.ReliantProcess {
        reliant_config = config_gen.ReliantConfig {}
        server_process_config = config_gen.ServerProcessConfig {}
        database_config = config_gen.DatabaseConfig {}
        api_server_config = api
        worker_config = config_gen.WorkerConfig {}
        gateway_config = config_gen.GatewayConfig {}
    }
}

cases = {
    default = config_gen.workloadEnvMap(_process(config_gen.ApiServerConfig {}), workloads.api_server)
    configured = config_gen.workloadEnvMap(_process(config_gen.ApiServerConfig {
        max_workspace_upload_size = 3145728
        max_folder_archive_size = 4194304
    }), workloads.api_server)
}
