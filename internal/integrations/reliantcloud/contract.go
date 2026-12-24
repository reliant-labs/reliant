// Copyright (c) 2025 Reliant Labs

// Package reliantcloud is the Go half of the Reliant Cloud integration
// (catalog/reliant_cloud/manifest.yaml): the poller that delivers its
// triggers, vulnerability.found from control-plane's feed of new findings
// (controlplane.v1.VulnerabilityService.ListVulnerabilityEvents) and every
// platform event type from the org's platform event log
// (controlplane.v1.PlatformEventsService.ListPlatformEvents), and the
// doorbell (Doorbell) through which control-plane asks for an early poll of
// that log.
//
// forge:outbound-io
//
// The poller calls Reliant Cloud's public API at the manifest's base_url, as
// the trigger's connection (an access token carrying vuln:read, and the read
// scopes of the platform event families its owner holds), through the
// guarded runner's HTTP client, with the generated control-plane Connect
// client (gen/controlplane, vendored from control-plane).
//
//forge:not-a-component: built by internal/integrations/webhook's poller registry, one client per connection — never a node of the composition graph
package reliantcloud

import (
	"context"
	"net/http"

	"github.com/reliant-labs/reliant/internal/triggers"
)

// Service is Reliant Cloud's trigger poller. It satisfies triggers.Poller.
type Service interface {
	// Poll returns what is new after req.Cursor for the trigger's events:
	// the new findings of its forge projects, one item per (environment,
	// advisory), and the platform events its types and match select, one
	// item per event; and the cursor to poll from next. An empty cursor is a
	// baseline: each followed position's head and no items.
	Poll(ctx context.Context, req triggers.PollRequest) (*triggers.PollResult, error)
	// DeliveredEvents is the event types this poller delivers:
	// vulnerability.found and every platform event type of the vendored
	// proto. It satisfies triggers.PartialDelivery, so a trigger on a type
	// the manifest declares ahead of its delivery is refused at activation.
	DeliveredEvents() []string
	// RecentEvents reads the newest platform events of the trigger's types,
	// whatever its cursor, oldest first: the sample a match preview judges
	// (recent.go). It satisfies triggers.RecentEventsReader. A trigger that
	// follows no platform type is triggers.ErrRecentEventsUnsupported.
	RecentEvents(ctx context.Context, req triggers.RecentEventsRequest) (*triggers.RecentEventsResult, error)
}

// HTTPRunner supplies the guarded HTTP client every call goes through.
// httpaction's Runner satisfies it.
type HTTPRunner interface {
	Client() *http.Client
}

// Deps are the poller's collaborators.
type Deps struct {
	// BaseURL is the reliant_cloud manifest connection's base_url: Reliant
	// Cloud's public API origin.
	BaseURL string
	// Runner supplies the guarded HTTP client.
	Runner HTTPRunner
}
