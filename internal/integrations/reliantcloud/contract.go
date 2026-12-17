// Copyright (c) 2025 Reliant Labs

// Package reliantcloud is the Go half of the Reliant Cloud integration
// (catalog/reliant_cloud/manifest.yaml): the poller that delivers the
// vulnerability.found trigger from control-plane's feed of new findings
// (controlplane.v1.VulnerabilityService.ListVulnerabilityEvents).
//
// forge:outbound-io
//
// The poller calls Reliant Cloud's public API at the manifest's base_url, as
// the trigger's connection (an access token carrying vuln:read), through the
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

// Service is Reliant Cloud's new-vulnerability trigger poller. It satisfies
// triggers.Poller.
type Service interface {
	// Poll returns the new findings of the trigger's forge projects after
	// req.Cursor, one item per (environment, advisory), and the cursor to
	// poll from next. An empty cursor is a baseline: each project's current
	// position and no items.
	Poll(ctx context.Context, req triggers.PollRequest) (*triggers.PollResult, error)
	// DeliveredEvents is the event types this poller delivers: fewer than
	// the manifest declares, whose platform-event triggers are generated
	// ahead of their delivery. It satisfies triggers.PartialDelivery, so a
	// trigger on any other type is refused at activation.
	DeliveredEvents() []string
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
