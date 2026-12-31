// Copyright (c) 2025 Reliant Labs

// Package usercmd holds the commands that need nothing from the server graph.
// cmd/reliant/cmd links internal/app, so a test there builds the whole server;
// a command here imports only the clients it uses, never cmd or internal/app,
// and is tested on its own. Commands move here one family at a time
// (dev-docs/forge-backend-migration.md).
//
//forge:exclude-contract: cobra command constructors the command tree adds; there is no collaborator to fake
package usercmd

import (
	"github.com/spf13/cobra"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
)

// Commands builds the commands to add to the binary's tree. Each call returns
// fresh ones, so their flags and state belong to the tree they are added to.
func Commands() []*cobra.Command {
	// These reach a Reliant server, so each group carries CLIConfig.
	connected := []*cobra.Command{
		newChatCmd(), newIntegrationsCmd(), newMachineCmd(), newMCPCmd(), newModelsCmd(), newPreviewCmd(), newProjectCmd(), newProvidersCmd(), newTaskCmd(), newTriggerCmd(), newWaitCmd(), newWorktreeCmd(),
	}
	cliconn.BindCLIConfig(connected...)
	return append(connected, newPreviewURLCmd())
}
