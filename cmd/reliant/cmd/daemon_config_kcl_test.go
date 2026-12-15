// Copyright (c) 2026 Reliant Labs

package cmd

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/forgetest"
)

// A deployed daemon gets its auto-update install bound from the shared KCL
// DaemonConfig and daemonConfigEnvMap: 30m by default, an explicit 0 and a
// custom duration kept as written (deploy/kcl/auto_update_within_test.k).
func TestKCLDaemonAutoUpdateWithinEnvironment(t *testing.T) {
	forge := forgetest.Pinned(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// Forge resolves KCL inputs from the project root, not cmd.Dir.
	cmd := forge.Command(ctx, "env", "kcl", "eval", "deploy/kcl/auto_update_within_test.k")
	cmd.Dir = "../../.."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("KCL daemon auto_update_within mapping: %v\n%s", err, out)
	}
}
