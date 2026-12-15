// Copyright (c) 2026 Reliant Labs

/**
 * ChatTraceService's spans (the wire's ChatTraceSpan) as the console's `Span`,
 * so the GenAI steps lens (Forge/Observability/genai) draws a chat's trace
 * exactly as it draws a forge app's. Pure: no React, no fetching.
 *
 * A viewer's spans carry no trace id and no links (ChatTraceService), so a
 * mapped span never invents either; it carries no resource and no status text
 * either, because the wire has none.
 */

import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";

import type { ChatTraceSpan } from "@/gen/reliant/v1/chat_trace_pb";
import { statusOf } from "@/services/controlPlane/observability/api";
import type { Span } from "@/services/controlPlane/observability/types";

function msOf(ts: Timestamp | undefined): number {
  return ts ? timestampMs(ts) : 0;
}

export function chatTraceSpanToSpan(s: ChatTraceSpan): Span {
  const span: Span = {
    source: "",
    operatorData: false,
    spanId: s.spanId,
    parentSpanId: s.parentSpanId,
    name: s.name,
    service: s.serviceName,
    // Stored as `Internal`, `Client`, ...; the console's kinds are lower case.
    kind: s.kind.toLowerCase().replace(/^span_kind_/, ""),
    startMs: msOf(s.startTime),
    durationMs: Number(s.durationNs) / 1e6,
    status: statusOf(s.statusCode),
    statusMessage: "",
    attributes: { ...s.attributes },
    resource: {},
    events: s.events.map((e) => ({
      timeMs: msOf(e.time),
      name: e.name,
      attributes: { ...e.attributes },
    })),
  };
  if (s.links.length > 0) {
    span.links = s.links.map((l) => ({ traceId: l.traceId, spanId: l.spanId }));
  }
  return span;
}

export function chatTraceSpansToSpans(spans: readonly ChatTraceSpan[]): Span[] {
  return spans.map(chatTraceSpanToSpan);
}
