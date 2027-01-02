// Copyright (c) 2026 Reliant Labs

package config_test

import (
	"testing"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/reliant/internal/config"
)

// Every org has Tasks unless an operator turns it off
// (RELIANT_WORK_ALL_ORGS=false), which needs no code change.
func TestWorkAllOrgsOnByDefault(t *testing.T) {
	load := func(t *testing.T) bool {
		t.Helper()
		root := &cobra.Command{Use: "reliant"}
		server := &cobra.Command{Use: "server"}
		root.AddCommand(server)
		config.RegisterServerProcessConfigFlags(server)
		cfg, err := config.LoadServerProcessConfigReach(server, []string{"work.all_orgs"})
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		return cfg.GetWork().GetAllOrgs()
	}
	t.Run("unset is on", func(t *testing.T) {
		t.Setenv("RELIANT_WORK_ALL_ORGS", "")
		if !load(t) {
			t.Error("unset: off; want on")
		}
	})
	t.Run("an operator turns it off", func(t *testing.T) {
		t.Setenv("RELIANT_WORK_ALL_ORGS", "false")
		if load(t) {
			t.Error("RELIANT_WORK_ALL_ORGS=false: on; want off")
		}
	})
}
