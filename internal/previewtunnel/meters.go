// Copyright (c) 2026 Reliant Labs
package previewtunnel

import (
	"context"
	"io"
	"log"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/reliant-labs/reliant/internal/logging"
)

// The tunnel's metrics: what billing for previews would be decided from.
// Per replica; sum across replicas for the fleet. Each tunnel's own totals
// are on its "Preview tunnel ended" log line, by daemon.
const (
	// RequestsMetric counts requests forwarded through a tunnel.
	RequestsMetric = "reliant.preview_tunnel.requests"
	// RefusalsMetric counts requests the listener refused itself, by
	// reason: unauthorized and forbidden (the preview grant), bad_request,
	// no_tunnel, limit.
	RefusalsMetric = "reliant.preview_tunnel.refusals"
	// BytesMetric counts the bytes carried, by direction: to_machine
	// (request bodies, WebSocket frames from the browser) and from_machine.
	BytesMetric = "reliant.preview_tunnel.bytes"
	// OpenMetric is the tunnels this replica holds.
	OpenMetric = "reliant.preview_tunnel.open"
)

type refusal string

const (
	refusalUnauthorized refusal = "unauthorized"
	refusalForbidden    refusal = "forbidden"
	refusalBadRequest   refusal = "bad_request"
	refusalNoTunnel     refusal = "no_tunnel"
	refusalLimit        refusal = "limit"
)

const (
	directionToMachine   = "to_machine"
	directionFromMachine = "from_machine"
)

type meters struct {
	requests     metric.Int64Counter
	refusals     metric.Int64Counter
	bytesCounter metric.Int64Counter
	open         metric.Int64UpDownCounter

	toMachine, fromMachine metric.AddOption
}

func newMeters(mp metric.MeterProvider) *meters {
	if mp == nil {
		mp = otel.GetMeterProvider()
	}
	m := mp.Meter("github.com/reliant-labs/reliant/internal/previewtunnel")
	var err error
	out := &meters{
		toMachine:   metric.WithAttributes(attribute.String("direction", directionToMachine)),
		fromMachine: metric.WithAttributes(attribute.String("direction", directionFromMachine)),
	}
	// An instrument the SDK refuses still comes back usable (a no-op).
	out.requests, err = m.Int64Counter(RequestsMetric, metric.WithUnit("{request}"),
		metric.WithDescription("Preview requests forwarded through a self-hosted machine's tunnel."))
	otel.Handle(err)
	out.refusals, err = m.Int64Counter(RefusalsMetric, metric.WithUnit("{request}"),
		metric.WithDescription("Preview requests the tunnel listener refused, by reason (unauthorized, bad_request, no_tunnel, limit)."))
	otel.Handle(err)
	out.bytesCounter, err = m.Int64Counter(BytesMetric, metric.WithUnit("By"),
		metric.WithDescription("Bytes carried through preview tunnels, by direction (to_machine, from_machine)."))
	otel.Handle(err)
	out.open, err = m.Int64UpDownCounter(OpenMetric, metric.WithUnit("{tunnel}"),
		metric.WithDescription("Preview tunnels this gateway replica holds."))
	otel.Handle(err)
	return out
}

func (m *meters) refuse(ctx context.Context, reason refusal) {
	m.refusals.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", string(reason))))
}

func (m *meters) bytes(ctx context.Context, direction string, n int) {
	opt := m.fromMachine
	if direction == directionToMachine {
		opt = m.toMachine
	}
	m.bytesCounter.Add(context.WithoutCancel(ctx), int64(n), opt)
}

// proxyErrorLog is the reverse proxy's own log (a body copy that failed
// mid-stream, mostly a browser that left), at debug in reliant's logger
// rather than on stderr.
var proxyErrorLog = log.New(debugWriter{}, "", 0)

type debugWriter struct{}

func (debugWriter) Write(p []byte) (int, error) {
	logging.Debug(logPrefix + " proxy: " + strings.TrimSpace(string(p)))
	return len(p), nil
}

var _ io.Writer = debugWriter{}
