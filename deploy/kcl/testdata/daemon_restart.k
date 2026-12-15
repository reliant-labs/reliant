# Exercise the same command selector used by deployed Reliant processes.
import config_gen

_process = config_gen.ReliantProcess {
    reliant_config = config_gen.ReliantConfig {}
    cli_config = config_gen.CLIConfig {}
    daemon_config = config_gen.DaemonConfig {
        instance = {data_dir = "/daemon-data", account = "daemon-account", workspace = "/daemon-workspace"}
    }
    daemon_restart_config = config_gen.DaemonRestartConfig {
        instance = {data_dir = "/restart-data", account = "restart-account", workspace = "/restart-workspace"}
    }
}

cases = {
    restart = config_gen.reliantProcessEnvMap(_process, ["reliant", "daemon", "restart"], [])
    daemon = config_gen.reliantProcessEnvMap(_process, ["reliant", "daemon", "start"], [])
    daemon_before = config_gen.reliantProcessEnvMap(config_gen.ReliantProcess {
        reliant_config = _process.reliant_config
        cli_config = _process.cli_config
        daemon_config = _process.daemon_config
    }, ["reliant", "daemon", "start"], [])
    server = config_gen.reliantProcessEnvMap(_process, ["reliant", "server", "api"], [])
    server_before = config_gen.reliantProcessEnvMap(config_gen.ReliantProcess {
        reliant_config = _process.reliant_config
        cli_config = _process.cli_config
    }, ["reliant", "server", "api"], [])
}
