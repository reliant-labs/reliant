import config_gen

rejected = config_gen.reliantProcessEnvMap(config_gen.ReliantProcess {
    reliant_config = config_gen.ReliantConfig {}
    cli_config = config_gen.CLIConfig {}
    daemon_restart_config = config_gen.DaemonRestartConfig {}
}, ["reliant", "daemon", "restart"], ["UNDECLARED_RESTART_SECRET"])
