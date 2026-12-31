// Copyright (c) 2025 Reliant Labs
package cliconn

import (
	"github.com/spf13/cobra"

	"github.com/reliant-labs/reliant/internal/auth/oauthhelper"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/instanceid"
	userconfig "github.com/reliant-labs/reliant/internal/projectconfig"
)

// BindCLIConfig makes each end-user command group a CLIConfig subtree
// (proto/reliant/config/v1/cli_config.proto): its flags (--server, --gateway) are
// persistent on the group, and every command in it configures this machine's
// Reliant state from the loaded config before it runs. The groups must match
// the message's `subtrees`; LoadCLIConfig refuses a command outside them.
func BindCLIConfig(groups ...*cobra.Command) {
	for _, group := range groups {
		config.RegisterCLIConfigFlags(group)
		group.PersistentPreRunE = configureCLIMachine
	}
}

// configureCLIMachine hands CLIConfig's machine block to the packages that
// resolve this machine's Reliant state lazily, far below any command: where
// ~/.reliant and the app data live (internal/projectconfig) and the pinned instance
// id (internal/instanceid). They are set once, here, rather than threaded to
// every reader, as the root config's environment tier is (loadRootConfig).
func configureCLIMachine(cmd *cobra.Command, _ []string) error {
	cfg, err := config.LoadCLIConfig(cmd)
	if err != nil {
		return err
	}
	machine := cfg.GetMachine()
	userconfig.ConfigureDirs(machine.GetUserConfigDir(), machine.GetAppDataDir())
	instanceid.Pin(machine.GetInstanceId())
	return nil
}

// IsManagedMachine reports a Reliant cloud machine (AuthConfig's daemon_type,
// RELIANT_DAEMON_TYPE=managed, which the workspace operator sets on the pods
// it creates): its daemon sign-in is a Secret the platform mounts read-only,
// which no login of this machine's owns, and no browser on it can reach a
// loopback listener. cmd is a `reliant auth` or `reliant update` command, the
// subtrees AuthConfig binds.
func IsManagedMachine(cmd *cobra.Command) (bool, error) {
	cfg, err := config.LoadAuthConfig(cmd)
	if err != nil {
		return false, err
	}
	return cfg.GetDaemonType() == "managed", nil
}

// CLIWebOrigins is the web origins CLIConfig names (RELIANT_WEB_ORIGIN and
// FRONTEND_PORT's loopback origins), which every localhost OAuth helper this
// process opens accepts.
func CLIWebOrigins(cmd *cobra.Command) ([]string, error) {
	cfg, err := config.LoadCLIConfig(cmd)
	if err != nil {
		return nil, err
	}
	web := cfg.GetWeb()
	return oauthhelper.WebOrigins(web.GetOrigins(), web.GetFrontendPort()), nil
}
