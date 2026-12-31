package config_test

import (
	"testing"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/reliant/internal/config"
)

// Send-as aliases are on by default (every release since #4178 enforces
// them when sending), and an operator can still turn them off.
func TestGtmSendAsAliasesOnByDefault(t *testing.T) {
	if !config.DefaultsServerProcessConfig().GetGtm().GetSendAsAliasEnabled() {
		t.Fatal("GTM_SEND_AS_ALIAS_ENABLED defaults to off; want on")
	}
	load := func(t *testing.T) bool {
		t.Helper()
		root := &cobra.Command{Use: "reliant"}
		server := &cobra.Command{Use: "server"}
		root.AddCommand(server)
		config.RegisterServerProcessConfigFlags(server)
		cfg, err := config.LoadServerProcessConfigReach(server, []string{"gtm.send_as_alias_enabled"})
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		return cfg.GetGtm().GetSendAsAliasEnabled()
	}
	t.Run("unset is on", func(t *testing.T) {
		t.Setenv("GTM_SEND_AS_ALIAS_ENABLED", "")
		if !load(t) {
			t.Error("unset: off; want on")
		}
	})
	t.Run("an operator turns it off", func(t *testing.T) {
		t.Setenv("GTM_SEND_AS_ALIAS_ENABLED", "false")
		if load(t) {
			t.Error("GTM_SEND_AS_ALIAS_ENABLED=false: on; want off")
		}
	})
}
