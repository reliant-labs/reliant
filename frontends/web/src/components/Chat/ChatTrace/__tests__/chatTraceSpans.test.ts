// Copyright (c) 2026 Reliant Labs

/**
 * ChatTraceSpan (wire) → the console's Span: the GenAI lens reads the result
 * unchanged, so the mapping is the whole contract between the two.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { ChatTraceSpanSchema } from "@/gen/reliant/v1/chat_trace_pb";
import { buildGenAITrace } from "@/components/Forge/Observability/genai/genaiTrace";

import { chatTraceSpanToSpan, chatTraceSpansToSpans } from "../chatTraceSpans";

const T0 = Date.parse("2026-11-27T10:00:00Z");

describe("chatTraceSpanToSpan", () => {
  it("maps an owner's span: times to ms, kind lower-cased, status, events and links", () => {
    const span = chatTraceSpanToSpan(
      create(ChatTraceSpanSchema, {
        traceId: "t1",
        spanId: "s2",
        parentSpanId: "s1",
        name: "chat claude-sonnet-5",
        kind: "Client",
        serviceName: "reliant-worker",
        startTime: timestampFromMs(T0 + 250),
        durationNs: 1_500_000_000n,
        statusCode: "Error",
        attributes: { "gen_ai.operation.name": "chat", "forge.ai.cost.usd": "0.0123" },
        events: [{ name: "gen_ai.first_token", time: timestampFromMs(T0 + 650), attributes: { a: "b" } }],
        links: [{ traceId: "t0", spanId: "s0" }],
      }),
    );
    expect(span).toEqual({
      source: "",
      operatorData: false,
      spanId: "s2",
      parentSpanId: "s1",
      name: "chat claude-sonnet-5",
      service: "reliant-worker",
      kind: "client",
      startMs: T0 + 250,
      durationMs: 1500,
      status: "error",
      statusMessage: "",
      attributes: { "gen_ai.operation.name": "chat", "forge.ai.cost.usd": "0.0123" },
      resource: {},
      events: [{ timeMs: T0 + 650, name: "gen_ai.first_token", attributes: { a: "b" } }],
      links: [{ traceId: "t0", spanId: "s0" }],
    });
  });

  it("maps a viewer's span without inventing a trace id or links", () => {
    const span = chatTraceSpanToSpan(
      create(ChatTraceSpanSchema, {
        spanId: "s1",
        name: "execute_tool shell",
        kind: "Internal",
        startTime: timestampFromMs(T0),
        durationNs: 2_000_000n,
        statusCode: "Ok",
        events: [{ name: "gen_ai.first_token", time: timestampFromMs(T0 + 1) }],
      }),
    );
    expect(span.links).toBeUndefined();
    expect(span.parentSpanId).toBe("");
    expect(span.kind).toBe("internal");
    expect(span.status).toBe("ok");
    expect(span.durationMs).toBe(2);
    expect(span.events).toEqual([{ timeMs: T0 + 1, name: "gen_ai.first_token", attributes: {} }]);
  });

  it("reads Unset as unset and a missing start as 0", () => {
    const span = chatTraceSpanToSpan(create(ChatTraceSpanSchema, { spanId: "s", statusCode: "Unset" }));
    expect(span.status).toBe("unset");
    expect(span.startMs).toBe(0);
  });

  it("feeds the GenAI lens: model call TTFT from the first-token event, reported cost", () => {
    const spans = chatTraceSpansToSpans([
      create(ChatTraceSpanSchema, {
        spanId: "agent",
        name: "invoke_agent coder",
        startTime: timestampFromMs(T0),
        durationNs: 3_000_000_000n,
        statusCode: "Ok",
        attributes: { "gen_ai.operation.name": "invoke_agent", "gen_ai.agent.name": "coder" },
      }),
      create(ChatTraceSpanSchema, {
        spanId: "model",
        parentSpanId: "agent",
        name: "chat claude-sonnet-5",
        startTime: timestampFromMs(T0 + 100),
        durationNs: 1_000_000_000n,
        statusCode: "Ok",
        attributes: {
          "gen_ai.operation.name": "chat",
          "gen_ai.request.model": "claude-sonnet-5",
          "gen_ai.usage.input_tokens": "1000",
          "gen_ai.usage.output_tokens": "200",
          "forge.ai.cost.usd": "0.02",
        },
        events: [{ name: "gen_ai.first_token", time: timestampFromMs(T0 + 400) }],
      }),
    ]);
    const trace = buildGenAITrace(spans);
    expect(trace.roots).toHaveLength(1);
    const model = trace.roots[0].children[0];
    expect(model.kind).toBe("model");
    expect(model.ttftMs).toBe(300);
    expect(model.cost).toEqual({ usd: 0.02, source: "reported" });
    expect(trace.totals.modelCalls).toBe(1);
  });
});
