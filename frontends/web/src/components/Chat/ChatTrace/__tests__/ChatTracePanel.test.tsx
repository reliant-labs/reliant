// Copyright (c) 2026 Reliant Labs

/**
 * The chat's Trace tab over GetChatTrace: an owner sees the GenAI steps, each
 * model call's cost on its basis and totals that never add reported and
 * estimated; a viewer sees no cost and is told why; a PARTIAL answer names
 * each reason; an empty one says so; a failed read says so with a retry.
 */

import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  ChatTraceCompleteness,
  ChatTracePartialReason,
} from "@/gen/reliant/v1/chat_trace_pb";
import { mockTransport, renderWithTransport } from "@/lib/test-utils";

import { ChatTracePanel } from "../ChatTracePanel";

const T0 = Date.parse("2026-11-27T10:00:00Z");

const ownerSpans = [
  {
    traceId: "t1",
    spanId: "agent",
    name: "invoke_agent coder",
    kind: "Internal",
    startTime: timestampFromMs(T0),
    durationNs: 3_000_000_000n,
    statusCode: "Ok",
    attributes: { "gen_ai.operation.name": "invoke_agent", "gen_ai.agent.name": "coder" },
  },
  {
    traceId: "t1",
    spanId: "model",
    parentSpanId: "agent",
    name: "chat claude-sonnet-5",
    kind: "Client",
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
  },
];

const ownerCalls = [
  {
    id: "c1",
    attempt: 1,
    time: timestampFromMs(T0 + 100),
    purpose: "chat",
    provider: "anthropic",
    model: "claude-sonnet-5",
    outcome: "success",
    inputTokens: 1000n,
    outputTokens: 200n,
    latencyMs: 1000n,
    ttftMs: 300n,
    costUsdNanos: 20_000_000n,
    costBasis: "reported",
  },
  {
    id: "c2",
    attempt: 2,
    time: timestampFromMs(T0 + 2000),
    purpose: "compaction",
    model: "gpt-5",
    outcome: "error",
    errorClass: "rate_limit",
    inputTokens: 50n,
    latencyMs: 40n,
    costUsdNanos: 1_500_000n,
    costBasis: "estimated",
  },
  { id: "c3", attempt: 1, purpose: "title", model: "local-llama", outcome: "success", costBasis: "unpriced" },
  { id: "c4", attempt: 1, purpose: "chat", model: "claude-sonnet-5", outcome: "cancelled" },
];

const ownerTotals = {
  calls: 4n,
  errorCalls: 1n,
  inputTokens: 1050n,
  outputTokens: 200n,
  latencyMsTotal: 1040n,
  reportedCostUsdNanos: 20_000_000n,
  reportedCalls: 1n,
  estimatedCostUsdNanos: 1_500_000n,
  estimatedCalls: 1n,
  unpricedCalls: 1n,
  unknownCostCalls: 1n,
};

function renderPanel(response: unknown, chatId: string | null = "chat-1") {
  const handler = vi.fn(() => response);
  renderWithTransport(<ChatTracePanel chatId={chatId} />, {
    transport: mockTransport({ "ChatTraceService.GetChatTrace": handler }),
  });
  return handler;
}

afterEach(() => vi.restoreAllMocks());

describe("ChatTracePanel", () => {
  it("shows an owner the steps lens, each call's cost on its basis, and totals that never add bases", async () => {
    const user = userEvent.setup();
    const handler = renderPanel({
      chatId: "chat-1",
      completeness: ChatTraceCompleteness.COMPLETE,
      spans: ownerSpans,
      modelCalls: ownerCalls,
      totals: ownerTotals,
      asOf: timestampFromMs(T0 + 5000),
    });

    const steps = await screen.findByTestId("genai-steps");
    expect(handler).toHaveBeenCalledWith(expect.objectContaining({ chatId: "chat-1" }));
    const rows = within(steps).getAllByTestId("genai-step");
    expect(rows.map((r) => r.getAttribute("data-kind"))).toEqual(["agent", "model"]);
    expect(rows[1]).toHaveTextContent("TTFT 300ms");
    expect(screen.queryByTestId("chat-trace-partial")).toBeNull();
    expect(screen.queryByTestId("chat-trace-viewer")).toBeNull();

    // Selecting a step shows its metadata attributes; selecting it again closes them.
    await user.click(rows[1]);
    const detail = screen.getByTestId("chat-trace-step-detail");
    expect(detail).toHaveTextContent("gen_ai.request.model");
    expect(detail).toHaveTextContent("gen_ai.first_token");
    await user.click(rows[1]);
    expect(screen.queryByTestId("chat-trace-step-detail")).toBeNull();

    const calls = screen.getAllByTestId("chat-trace-call");
    expect(calls).toHaveLength(4);
    const costs = screen.getAllByTestId("chat-trace-call-cost").map((c) => c.textContent);
    // Reported, estimated (labelled), unpriced, and an unknown that is never $0.
    expect(costs).toEqual(["$0.0200", "$0.0015 est.", "unpriced", "cost unknown"]);
    expect(within(calls[0]).getByText("TTFT 300ms")).toBeInTheDocument();
    expect(within(calls[1]).getByTestId("chat-trace-call-outcome")).toHaveTextContent("rate_limit");
    expect(calls[1]).toHaveTextContent("attempt 2");
    expect(within(calls[3]).getByTestId("chat-trace-call-outcome")).toHaveTextContent("cancelled");

    const totals = screen.getByTestId("chat-trace-totals");
    expect(totals).toHaveTextContent("4, 1 failed");
    expect(within(totals).getByTestId("chat-trace-cost-reported")).toHaveTextContent("Reported $0.0200 (1 call)");
    expect(within(totals).getByTestId("chat-trace-cost-estimated")).toHaveTextContent("Estimated $0.0015 est. (1 call)");
    expect(within(totals).getByTestId("chat-trace-cost-unpriced")).toHaveTextContent("Unpriced (1 call)");
    expect(within(totals).getByTestId("chat-trace-cost-unknown")).toHaveTextContent("Cost unknown (1 call)");
    // Never a summed figure across bases.
    expect(totals).not.toHaveTextContent("$0.0215");
  });

  it("reads no scores: a chat's are not in the org's telemetry tenant ListScores reads", async () => {
    const listScores = vi.fn(() => ({ scores: [] }));
    renderWithTransport(<ChatTracePanel chatId="chat-1" />, {
      transport: mockTransport({
        "ChatTraceService.GetChatTrace": { response: { chatId: "chat-1", completeness: ChatTraceCompleteness.COMPLETE, spans: ownerSpans, totals: ownerTotals } },
        "ScoresService.ListScores": listScores,
      }),
    });
    expect(await screen.findByTestId("genai-steps")).toBeInTheDocument();
    expect(screen.queryByTestId("genai-scores")).toBeNull();
    expect(screen.queryByTestId("genai-step-scores")).toBeNull();
    expect(listScores).not.toHaveBeenCalled();
  });

  it("shows a viewer no cost, and says why", async () => {
    renderPanel({
      chatId: "chat-1",
      completeness: ChatTraceCompleteness.COMPLETE,
      viewer: true,
      spans: ownerSpans.map(({ traceId: _t, ...s }) => ({
        ...s,
        attributes: Object.fromEntries(Object.entries(s.attributes).filter(([k]) => k !== "forge.ai.cost.usd")),
      })),
      modelCalls: ownerCalls.map(({ id: _id, costUsdNanos: _c, costBasis: _b, ...c }) => c),
      totals: { calls: 4n, errorCalls: 1n, inputTokens: 1050n, outputTokens: 200n, latencyMsTotal: 1040n },
    });

    expect(await screen.findByTestId("chat-trace-viewer")).toHaveTextContent("chat's owner only");
    expect(screen.getByTestId("genai-steps")).toBeInTheDocument();
    expect(screen.getAllByTestId("chat-trace-call")).toHaveLength(4);
    expect(screen.queryAllByTestId("chat-trace-call-cost")).toHaveLength(0);
    expect(screen.queryByTestId("chat-trace-total-cost")).toBeNull();
    expect(screen.queryByText(/cost unknown/)).toBeNull();
  });

  it("names every PARTIAL reason, and shows the model calls without steps", async () => {
    renderPanel({
      chatId: "chat-1",
      completeness: ChatTraceCompleteness.PARTIAL,
      partialReasons: [ChatTracePartialReason.SPANS_UNAVAILABLE, ChatTracePartialReason.CALLS_TRUNCATED],
      modelCalls: ownerCalls.slice(0, 1),
      totals: { ...ownerTotals, calls: 1n, errorCalls: 0n, estimatedCalls: 0n, unpricedCalls: 0n, unknownCostCalls: 0n },
    });

    const partial = await screen.findByTestId("chat-trace-partial");
    const reasons = within(partial).getAllByTestId("chat-trace-partial-reason").map((r) => r.textContent);
    expect(reasons).toEqual([
      expect.stringContaining("Steps could not be read"),
      expect.stringContaining("the oldest are shown"),
    ]);
    expect(screen.getByTestId("chat-trace-no-steps")).toBeInTheDocument();
    expect(screen.queryByTestId("genai-steps")).toBeNull();
    expect(screen.getAllByTestId("chat-trace-call")).toHaveLength(1);
  });

  it("is never silently empty: PARTIAL with nothing returned still says what is missing", async () => {
    renderPanel({
      chatId: "chat-1",
      completeness: ChatTraceCompleteness.PARTIAL,
      partialReasons: [ChatTracePartialReason.TRACE_EXPIRED, ChatTracePartialReason.CALLS_EXPIRED],
      totals: {},
    });
    const partial = await screen.findByTestId("chat-trace-partial");
    expect(within(partial).getAllByTestId("chat-trace-partial-reason")).toHaveLength(2);
    expect(partial).toHaveTextContent("seven days");
    expect(partial).toHaveTextContent("ninety days");
    expect(screen.getByTestId("chat-trace-no-calls")).toBeInTheDocument();
  });

  it("says when nothing has been recorded yet", async () => {
    renderPanel({ chatId: "chat-1", completeness: ChatTraceCompleteness.COMPLETE, totals: {} });
    expect(await screen.findByText("Nothing recorded yet")).toBeInTheDocument();
    expect(screen.queryByTestId("genai-steps")).toBeNull();
    expect(screen.queryByTestId("chat-trace-partial")).toBeNull();
  });

  it("asks for a chat when none is open", () => {
    const handler = renderPanel({}, null);
    expect(screen.getByText("No chat selected")).toBeInTheDocument();
    expect(handler).not.toHaveBeenCalled();
  });

  it("says a chat the caller may not read is not available, without a retry", async () => {
    renderWithTransport(<ChatTracePanel chatId="chat-x" />, {
      transport: mockTransport({
        "ChatTraceService.GetChatTrace": { error: new ConnectError("chat not found", Code.NotFound) },
      }),
    });
    const error = await screen.findByTestId("chat-trace-error");
    expect(error).toHaveTextContent("not available to you");
    expect(within(error).queryByRole("button", { name: /try again/i })).toBeNull();
  });

  it("says a failed read failed, and retries on request", async () => {
    const user = userEvent.setup();
    let calls = 0;
    renderWithTransport(<ChatTracePanel chatId="chat-1" />, {
      transport: mockTransport({
        "ChatTraceService.GetChatTrace": () => {
          calls += 1;
          if (calls === 1) throw new ConnectError("backend down", Code.Internal);
          return { chatId: "chat-1", completeness: ChatTraceCompleteness.COMPLETE, totals: {} };
        },
      }),
    });
    const error = await screen.findByTestId("chat-trace-error");
    expect(error).toHaveTextContent("Couldn't load this chat's trace.");
    expect(error).toHaveTextContent("backend down");
    await user.click(within(error).getByRole("button", { name: /try again/i }));
    expect(await screen.findByText("Nothing recorded yet")).toBeInTheDocument();
  });
});
