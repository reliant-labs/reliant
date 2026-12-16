// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/llm"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

func TestWithRunAttributionCarriesTheRunsAttribution(t *testing.T) {
	t.Parallel()
	ctx := withRunAttribution(context.Background(), RuntimeContext{Attribution: &activitytypes.RunAttribution{
		OrgID: "org-1", RunID: "run-1", EndUserID: "eu-1", EngineAppID: "app-1", EngineMetered: true,
	}})
	got, ok := llm.RunAttributionFrom(ctx)
	assert.True(t, ok)
	assert.Equal(t, auth.RunAttributionClaims{OrgID: "org-1", RunID: "run-1", EndUserID: "eu-1", EngineAppID: "app-1"}, got)
}

func TestWithRunAttributionUnattributed(t *testing.T) {
	t.Parallel()
	for name, rtx := range map[string]RuntimeContext{
		"workflow predates attribution": {},
		"no run id":                     {Attribution: &activitytypes.RunAttribution{OrgID: "org-1"}},
	} {
		_, ok := llm.RunAttributionFrom(withRunAttribution(context.Background(), rtx))
		assert.False(t, ok, name)
	}
}
