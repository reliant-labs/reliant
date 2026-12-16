// Copyright (c) 2025 Reliant Labs
package toolexec

import (
	"context"

	"github.com/nats-io/nats.go"
	"github.com/reliant-labs/forge/pkg/observe/natsotel"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/reliant-labs/reliant/internal/observability"
)

// Trace context on the gateway → api/worker direction of NATS.
//
// Requests toward the daemon have always carried W3C trace context in their
// headers (natsotel.NewMsg) and the gateway continues it. What comes BACK —
// replies, tool results, terminal and process output, local-model chunks,
// daemon state events, queued commands — used to be published bare, so
// anything that arrived asynchronously (a redelivered tool result, a queued
// command, a stream) was untraced.
//
// Two rules decide what a receiver does with the context it now finds:
//
//   - A request/reply reply is read by the requester, which still holds its
//     own span: it needs nothing from the reply's headers. The headers are
//     there for a reply that arrives in ANOTHER trace — a tool result
//     redelivered by a later stream — which the requester links to
//     (linkForeignReply).
//   - A stream or an event is never adopted as a parent: one terminal session
//     would become one trace of unbounded size. The consumer starts its own
//     span and LINKS it to the producer's (startLinkedConsumerSpan). Streams
//     carry context on their first message only, and the consumer records one
//     span for it: per-chunk spans on a keystroke-rate stream would be most of
//     the trace volume and tell nothing the first one does not.
//
// Every message that carries no trace headers — from a publisher that
// predates this — is handled exactly as before.

// injectTraceHeaders writes ctx's trace context into msg's headers. Unlike
// natsotel.Inject it adds no header map when ctx carries no trace, so a
// publish from an untraced context stays byte-identical on the wire to the
// plain nc.Publish it replaces.
func injectTraceHeaders(ctx context.Context, msg *nats.Msg) {
	if ctx == nil || !trace.SpanContextFromContext(ctx).IsValid() {
		return
	}
	h := nats.Header{}
	natsotel.Inject(ctx, &nats.Msg{Header: h})
	if len(h) == 0 {
		return
	}
	if msg.Header == nil {
		msg.Header = h
		return
	}
	for k, v := range h {
		msg.Header[k] = v
	}
}

// publishTraced is nc.Publish with ctx's trace context in the headers.
func publishTraced(ctx context.Context, nc *nats.Conn, subject string, data []byte) error {
	msg := &nats.Msg{Subject: subject, Data: data}
	injectTraceHeaders(ctx, msg)
	return nc.PublishMsg(msg)
}

// producerLink is the span link to the producer of a message, read ids-only:
// the gateway is trusted, but a link needs nothing else, and a header that
// started on a daemon must never be trusted further (IDsOnlySpanContext).
// ok is false for a message with no trace headers.
func producerLink(header nats.Header) (trace.Link, bool) {
	return observability.LinkFromNATSHeader(header)
}

// startLinkedConsumerSpan starts a CONSUMER span for a message received on
// subject: a child of ctx (the receiver's own work, or a new root when ctx
// has none) with a link to the message's producer. The caller ends it.
func startLinkedConsumerSpan(ctx context.Context, subject string, header nats.Header, name string) (context.Context, trace.Span) {
	opts := []trace.SpanStartOption{
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("messaging.system", "nats"),
			attribute.String("messaging.destination.name", subject),
			attribute.String("messaging.operation.type", "process"),
		),
	}
	if link, ok := producerLink(header); ok {
		opts = append(opts, trace.WithLinks(link))
	}
	return otel.Tracer(natsotel.TracerName).Start(ctx, name, opts...)
}

// recordStreamOpened records the first message of an output stream that
// carried its producer's trace context: one short CONSUMER span under ctx
// (the subscriber's), linked to the producer. A message without trace
// headers (an older gateway) records nothing and reports false, so the
// caller keeps looking.
func recordStreamOpened(ctx context.Context, msg *nats.Msg, name string) bool {
	if _, ok := producerLink(msg.Header); !ok {
		return false
	}
	_, span := startLinkedConsumerSpan(ctx, msg.Subject, msg.Header, name)
	span.SetAttributes(attribute.Bool("reliant.nats.stream.first_message", true))
	span.End()
	return true
}

// linkForeignReply records a reply that arrived from another trace than the
// requester's — a tool result redelivered after the stream it was requested
// on dropped, published by whichever gateway the daemon reached next. It
// starts and ends one CONSUMER span under ctx (the dispatch's trace) linked
// to the publisher's span, so the dispatch and the result's delivery are
// navigable from each other. A reply in the requester's own trace (the
// ordinary synchronous case) or without trace headers records nothing.
func linkForeignReply(ctx context.Context, msg *nats.Msg, name string) {
	if msg == nil {
		return
	}
	link, ok := producerLink(msg.Header)
	if !ok || link.SpanContext.TraceID() == trace.SpanContextFromContext(ctx).TraceID() {
		return
	}
	_, span := startLinkedConsumerSpan(ctx, msg.Subject, msg.Header, name)
	span.End()
}
