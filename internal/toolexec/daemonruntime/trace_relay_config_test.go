// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/forgetest"
)

func TestTraceRelayDeploymentEnvironment(t *testing.T) {
	if testing.Short() {
		t.Skip("executes forge reading the deployment KCL files")
	}
	forge := forgetest.Pinned(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := forge.Command(ctx, "env", "kcl", "eval", "deploy/kcl/trace_relay_test.k")
	cmd.Dir = "../../.."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("KCL daemon trace relay environment mapping: %v\n%s", err, out)
	}
}
