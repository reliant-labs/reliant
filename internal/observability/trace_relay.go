// Copyright (c) 2025 Reliant Labs
package observability

import (
	"context"
	"sync"

	forgeobserve "github.com/reliant-labs/forge/pkg/observe"

	"github.com/reliant-labs/reliant/internal/logging"
)

// traceRelay is the process's forwarder for spans an edge relays to it (a
// managed daemon, over its gateway stream), and the config it is built from:
// the one Init handed forge's Setup, so relayed spans reach the same collector
// with the same credential as the process's own.
var traceRelay struct {
	mu        sync.Mutex
	cfg       *forgeobserve.Config
	forwarder *forgeobserve.TraceForwarder
}

// setTraceRelayConfig records the config Init set the process up with. A
// forwarder built under an earlier one is left to Shutdown.
func setTraceRelayConfig(cfg forgeobserve.Config) {
	traceRelay.mu.Lock()
	defer traceRelay.mu.Unlock()
	traceRelay.cfg = &cfg
}

// TraceForwarder is this process's forwarder for relayed spans, built on first
// use: only the daemon gateway takes them, so no other role pays for one. Nil
// before Init, or when it cannot be built (logged; the spans are lost, nothing
// else is). When trace export is off it forwards nothing (Enabled is false).
func TraceForwarder() *forgeobserve.TraceForwarder {
	traceRelay.mu.Lock()
	defer traceRelay.mu.Unlock()
	if traceRelay.forwarder != nil || traceRelay.cfg == nil {
		return traceRelay.forwarder
	}
	forwarder, err := forgeobserve.NewTraceForwarder(context.Background(), *traceRelay.cfg)
	if err != nil {
		logging.Warn("observability: relayed spans cannot be forwarded", "error", err)
		return nil
	}
	traceRelay.forwarder = forwarder
	return forwarder
}

// shutdownTraceForwarder stops the forwarder, if one was built.
func shutdownTraceForwarder(ctx context.Context) error {
	traceRelay.mu.Lock()
	forwarder := traceRelay.forwarder
	traceRelay.forwarder = nil
	traceRelay.mu.Unlock()
	if forwarder == nil {
		return nil
	}
	return forwarder.Shutdown(ctx)
}
