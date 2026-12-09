// Copyright (c) 2025 Reliant Labs

package connections

import (
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

var (
	unpinnedOnce sync.Once
	unpinnedCtr  metric.Int64Counter
)

// unpinnedUses is the connections.unpinned_use counter: uses of a connection
// that should carry allowed hosts but does not. It is built on first use from
// the process's meter provider (otel's global delegates to the one observe.Setup
// installs, even when that runs later).
func unpinnedUses() metric.Int64Counter {
	unpinnedOnce.Do(func() {
		var err error
		unpinnedCtr, err = otel.GetMeterProvider().Meter("github.com/reliant-labs/reliant/internal/connections").
			Int64Counter("connections.unpinned_use",
				metric.WithUnit("{use}"),
				metric.WithDescription("Uses of a connection that has no allowed hosts although its integration requires them."))
		// An instrument the SDK refuses still comes back usable (a no-op).
		otel.Handle(err)
	})
	return unpinnedCtr
}
