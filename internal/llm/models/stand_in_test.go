// Copyright (c) 2026 Reliant Labs
package models

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A model disabled with a StandInTag hands the tags that would have picked it
// to that tier, on the same provider only.
func TestResolve_DisabledModelWithAStandIn(t *testing.T) {
	open := MustGetRegistry()
	powerful := ModelSelector{Tags: []string{TagPowerful}}

	// The gateway serves Sonnet and cheaper only, as the free trial does.
	included := map[string]bool{"claude-5.5-sonnet": true, "claude-4.5-haiku": true, "gemini-3.8-flash": true}
	reg := func(standIn string) *ModelRegistry {
		return open.WithAvailability(func(driver, modelID string) ModelAvailability {
			if driver == "reliant" && !included[modelID] {
				return ModelAvailability{Disabled: true, Reason: "not included", StandInTag: standIn}
			}
			return ModelAvailability{}
		})
	}

	without, err := reg("").Resolve(powerful, []string{"reliant"})
	require.NoError(t, err)
	with, err := reg(TagFlagship).Resolve(powerful, []string{"reliant"})
	require.NoError(t, err)
	assert.Equal(t, "claude-5.5-sonnet", with.Definition.ID)
	assert.NotEqual(t, with.Definition.ID, without.Definition.ID, "the tier's own next entry is another model")

	// Another account that serves the tier's first choice still does.
	want, err := open.Resolve(powerful, []string{"reliant", "anthropic"})
	require.NoError(t, err)
	kept, err := reg(TagFlagship).Resolve(powerful, []string{"reliant", "anthropic"})
	require.NoError(t, err)
	assert.Equal(t, "anthropic", kept.Provider.Driver)
	assert.Equal(t, want.Definition.ID, kept.Definition.ID)

	// An explicit id is never stood in for.
	_, err = reg(TagFlagship).Resolve(ModelSelector{ID: "claude-5.5-opus"}, []string{"reliant"})
	assert.Error(t, err)
}
