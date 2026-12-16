// Copyright (c) 2026 Reliant Labs
package tools

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

// An integration whose manifest names a feature gates every tool it exposes
// behind that feature, beside the hand-listed gated tools; one that names
// none, and an action it does not expose, stay ungated.
func TestWithManifestFeatures(t *testing.T) {
	t.Parallel()
	exposed := &reliantv1.ToolSpec{Expose: true}
	ads := &reliantv1.IntegrationManifest{Id: "ads", Feature: manifest.FeatureGTM, Actions: []*reliantv1.ActionSpec{
		{Id: "create_campaign", Tool: exposed},
		{Id: "internal_only"},
	}}
	open := &reliantv1.IntegrationManifest{Id: "open", Actions: []*reliantv1.ActionSpec{{Id: "ping", Tool: exposed}}}

	got := withManifestFeatures(map[string]featuregate.Feature{ToolSendGtmEmail: featuregate.GTM}, []*reliantv1.IntegrationManifest{ads, open})

	assert.Equal(t, map[string]featuregate.Feature{
		ToolSendGtmEmail:       featuregate.GTM,
		"ads__create_campaign": featuregate.GTM,
	}, got)
}

// manifest.Features names the gated features a manifest may name, which are
// featuregate's (the manifest package cannot import it).
func TestManifestFeaturesAreFeatureGates(t *testing.T) {
	t.Parallel()
	assert.Equal(t, string(featuregate.GTM), manifest.FeatureGTM)
	for _, f := range manifest.Features {
		assert.Contains(t, []featuregate.Feature{featuregate.GTM}, featuregate.Feature(f))
	}
}

// Every exposed tool of a built-in manifest that names a feature is gated.
func TestBuiltinManifestFeaturesAreGated(t *testing.T) {
	t.Parallel()
	cat, err := catalog.Builtin()
	require.NoError(t, err)
	for _, m := range cat.Manifests() {
		if m.GetFeature() == "" {
			continue
		}
		for _, a := range m.GetActions() {
			if !a.GetTool().GetExpose() {
				continue
			}
			f, gated := FeatureGate(manifest.ToolName(m, a))
			assert.True(t, gated, "%s is not gated", manifest.ToolName(m, a))
			assert.Equal(t, featuregate.Feature(m.GetFeature()), f)
		}
	}
}
