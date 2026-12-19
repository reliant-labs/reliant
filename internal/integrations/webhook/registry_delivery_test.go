// Copyright (c) 2025 Reliant Labs
package webhook

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// partialPoller delivers only the types it names.
type partialPoller struct{ types []string }

func (partialPoller) Poll(context.Context, triggers.PollRequest) (*triggers.PollResult, error) {
	return &triggers.PollResult{}, nil
}
func (p partialPoller) DeliveredEvents() []string { return p.types }

func TestRegistryDeliveredEventsIsPartialOnlyWhenEveryReceiverSaysSo(t *testing.T) {
	r := NewRegistry()
	_, partial := r.DeliveredEvents("nothing")
	assert.False(t, partial, "no receiver: not a partial one (HasInboundSource refuses it)")

	require.NoError(t, r.RegisterPoller("cloud", partialPoller{types: []string{"b.two", "a.one", "a.one"}}))
	got, partial := r.DeliveredEvents("cloud")
	assert.True(t, partial)
	assert.Equal(t, []string{"a.one", "b.two"}, got, "sorted, once each")

	require.NoError(t, r.RegisterPoller("test", NewTestPoller()))
	_, partial = r.DeliveredEvents("test")
	assert.False(t, partial, "a receiver that does not say delivers every declared type")
}

// The deployment's registry says reliant_cloud delivers vulnerability.found
// and every platform event type of the vendored proto; a type it does not
// know is still refused at activation.
func TestRegistryReliantCloudDeliversEveryPlatformEventType(t *testing.T) {
	r, err := RegistryFor(RegistryConfig{})
	require.NoError(t, err)
	got, partial := r.DeliveredEvents(reliantcloud.ID)
	require.True(t, partial)
	assert.ElementsMatch(t, append([]string{reliantcloud.EventVulnerabilityFound}, reliantcloud.PlatformEventTypes()...), got)
	assert.Equal(t, []string{"release.frobnicated", "github.*"},
		triggers.UndeliveredEvents([]string{"vulnerability.found", "release.health_verdict", "alert.*", "vulnerability.*", "release.frobnicated", "github.*"}, got))
}
