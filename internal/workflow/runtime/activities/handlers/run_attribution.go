// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/llm"
)

// withRunAttribution is ctx for an activity's model calls, attributed to the
// run rtx belongs to (RuntimeContext.Attribution), so the gateway stamps each
// call's charge with the run. Every run is attributed, an Engine run or not;
// a workflow that predates the attribution (nil) makes its calls
// unattributed, as before.
func withRunAttribution(ctx context.Context, rtx RuntimeContext) context.Context {
	a := rtx.Attribution
	if a == nil {
		return ctx
	}
	return llm.WithRunAttribution(ctx, auth.RunAttributionClaims{
		OrgID:       a.OrgID,
		RunID:       a.RunID,
		EndUserID:   a.EndUserID,
		EngineAppID: a.EngineAppID,
	})
}
