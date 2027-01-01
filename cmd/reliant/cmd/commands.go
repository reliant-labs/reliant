// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"github.com/spf13/cobra"

	"github.com/reliant-labs/reliant/cmd/reliant/usercmd"
)

// userCommands is the commands that need nothing from the server graph; add
// one in usercmd.
func userCommands(_ Deps) []*cobra.Command {
	return usercmd.Commands()
}
