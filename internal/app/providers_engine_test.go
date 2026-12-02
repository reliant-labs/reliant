// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/featuregate"
)

// RequireEngine is the Engine switch the engine handlers other than
// engine_run ask: on only for a granted org, and closed on everything else.
func TestEngineGateRequireEngine(t *testing.T) {
	gate := &EngineGate{&featuregate.MockGate{AllowedFunc: func(_ context.Context, f featuregate.Feature, user, org string) (bool, error) {
		if org == "broken" {
			return false, errors.New("control plane down")
		}
		return f == featuregate.Engine && user == "svc-acme" && org == "acme", nil
	}}}
	ctx := auth.WithUser(context.Background(), "svc-acme", "authenticated", "")

	require.NoError(t, gate.RequireEngine(ctx, "acme"))
	for name, tc := range map[string]struct {
		ctx context.Context
		org string
	}{
		"another org":  {ctx, "globex"},
		"no org":       {ctx, ""},
		"no caller":    {context.Background(), "acme"},
		"another user": {auth.WithUser(context.Background(), "someone", "authenticated", ""), "acme"},
	} {
		err := gate.RequireEngine(tc.ctx, tc.org)
		reason, _ := svcerr.ReasonOf(err)
		require.Equal(t, errreason.EngineNotEnabled, reason, "%s: %v", name, err)
	}
	require.Equal(t, svcerr.Code(svcerr.Unavailable("")), svcerr.Code(gate.RequireEngine(ctx, "broken")))

	var unset *EngineGate
	reason, _ := svcerr.ReasonOf(unset.RequireEngine(ctx, "acme"))
	require.Equal(t, errreason.EngineNotEnabled, reason)
}
