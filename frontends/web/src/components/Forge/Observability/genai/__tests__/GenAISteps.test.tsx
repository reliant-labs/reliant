// Copyright (c) 2026 Reliant Labs

/**
 * The GenAI lens in the trace view: a trace with GenAI spans opens on its AI
 * steps, with a way back to the waterfall; any other trace is unchanged.
 * Its scores (ScoresService.ListScores, on the generated mocks) sit on the
 * steps they target and in a Scores list; an older control plane without
 * ScoresService leaves the list out, and a failed read says so.
 */

import { afterEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { mockService } from "@reliantlabs/forge-web-runtime/mock-transport";

import { ScoresService, type ListScoresRequest } from "@/gen/controlplane/services/scores/v1/scores_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport, type MockHandlers } from "@/lib/test-utils";

import {
  createFixtureApi,
  FIXTURE_TRACE_ID,
} from "../../__fixtures__/fixtureApi";
import { renderPanel } from "../../__tests__/obsTestUtils";
import { AGENT_TRACE_ID, agentTraceSpans } from "../__fixtures__/agentTrace";
import { agentScoresResponse } from "../__fixtures__/agentScores";

vi.mock("uplot", async () =>
  (await import("../../__tests__/obsMocks")).obsMocks.uplot(),
);
vi.mock("@tanstack/react-virtual", async () =>
  (await import("../../__tests__/obsMocks")).obsMocks.virtual(),
);
vi.mock("@rrweb/replay", async () => ({
  Replayer: (await import("../../Sessions/__tests__/fakeReplayer"))
    .FakeReplayer,
}));
vi.mock("@rrweb/replay/dist/style.css", () => ({}));

const NOW = Date.parse("2026-11-27T10:30:00Z");

/** Serves ScoresService (the generated mocks' override) on the app transport the lens's read falls through to. */
function serveScores(listScores: (req: ListScoresRequest) => unknown) {
  setTransport(mockTransport(mockService(ScoresService, { listScores: (req) => listScores(req) as never }) as unknown as MockHandlers));
}

afterEach(() => setTransport(null));

function agentApi() {
  const api = createFixtureApi();
  vi.spyOn(api, "getTrace").mockImplementation(async (req) => ({
    traceId: req.traceId,
    truncated: false,
    spans: agentTraceSpans(NOW - 60_000),
  }));
  return api;
}

describe("GenAI lens", () => {
  it("opens an agent trace on its AI steps, with totals, cost and the failed tool", async () => {
    renderPanel(agentApi(), { view: "traces", trace: AGENT_TRACE_ID });
    const steps = await screen.findByTestId("genai-steps");
    const rows = within(steps).getAllByTestId("genai-step");
    expect(rows.map((r) => r.getAttribute("data-kind"))).toEqual([
      "workflow",
      "node",
      "agent",
      "model",
      "tool",
      "tool",
      "model",
      "model",
    ]);
    expect(rows[3]).toHaveTextContent("claude-sonnet-5-20261001");
    expect(rows[3]).toHaveTextContent("1.5k tok");
    expect(rows[3]).toHaveTextContent("$0.0123");
    expect(within(rows[5]!).getByTestId("genai-step-failed")).toHaveTextContent(
      "QueryError",
    );
    expect(rows[7]).toHaveTextContent("cancelled");
    expect(within(steps).getByTestId("genai-total-cost")).toHaveTextContent(
      "$0.0323",
    );
    expect(within(steps).getByTestId("genai-conversation")).toHaveTextContent(
      "conv-42",
    );
    expect(within(steps).getByTestId("genai-no-content")).toBeInTheDocument();
    // The content attribute a misconfigured SDK sent is not in the lens.
    expect(steps).not.toHaveTextContent("SSN");
  });

  it("selects a step's span, and switches to the waterfall and back", async () => {
    const user = userEvent.setup();
    const harness = renderPanel(agentApi(), {
      view: "traces",
      trace: AGENT_TRACE_ID,
    });
    const rows = await screen.findAllByTestId("genai-step");
    await user.click(rows[4]!);
    expect(harness.current()).toMatchObject({ span: "t1" });
    await user.click(screen.getByTestId("trace-lens-waterfall"));
    expect(screen.queryByTestId("genai-steps")).not.toBeInTheDocument();
    expect(screen.getByTestId("trace-lens-waterfall")).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await user.click(screen.getByTestId("trace-lens-steps"));
    expect(screen.getByTestId("genai-steps")).toBeInTheDocument();
  });

  it("leaves a trace with no GenAI spans as it was", async () => {
    renderPanel(createFixtureApi(), {
      view: "traces",
      trace: FIXTURE_TRACE_ID,
    });
    await screen.findByTestId("trace-title");
    expect(screen.queryByTestId("trace-lens")).not.toBeInTheDocument();
    expect(screen.queryByTestId("genai-steps")).not.toBeInTheDocument();
  });
});

describe("Scores in the GenAI lens", () => {
  it("asks for the trace and its conversation, puts each score on its step, and lists them all", async () => {
    const user = userEvent.setup();
    const asked: ListScoresRequest[] = [];
    serveScores((req) => {
      asked.push(req);
      return agentScoresResponse(NOW - 60_000);
    });
    const harness = renderPanel(agentApi(), { view: "traces", trace: AGENT_TRACE_ID });
    const list = await screen.findByTestId("genai-scores");
    expect(asked[0]).toMatchObject({ traceId: AGENT_TRACE_ID, conversationIds: ["conv-42"] });

    const rows = within(screen.getByTestId("genai-steps")).getAllByTestId("genai-step");
    expect(within(rows[2]!).getByTestId("genai-step-scores")).toHaveTextContent("helpfulness 0.4");
    expect(within(rows[5]!).getByTestId("genai-step-scores")).toHaveTextContent("query_ok false");
    expect(within(rows[3]!).queryByTestId("genai-step-scores")).toBeNull();

    // Another trace's score of the same conversation is not this trace's.
    const scores = within(list).getAllByTestId("genai-score");
    expect(scores).toHaveLength(5);
    // The end user's thumbs (ai_feedback) is a user_feedback score on the conversation.
    expect(scores[0]).toHaveAttribute("data-source", "user_feedback");
    expect(within(scores[0]!).getByTestId("genai-score-value")).toHaveTextContent("Thumbs down");
    expect(within(scores[0]!).getByTestId("genai-score-source")).toHaveTextContent("User feedback");
    expect(within(scores[0]!).getByTestId("genai-score-author")).toHaveTextContent("u_8812");
    expect(within(scores[0]!).getByTestId("genai-score-target")).toHaveTextContent("This conversation");
    expect(within(scores[1]!).getByTestId("genai-score-source")).toHaveTextContent("LLM judge");
    expect(within(scores[1]!).getByTestId("genai-score-comment")).toHaveTextContent("ignored the failed lookup");
    expect(within(scores[3]!).getByTestId("genai-score-value")).toHaveTextContent("curt");
    expect(within(scores[3]!).getByTestId("genai-score-target")).toHaveTextContent("This trace");
    expect(within(scores[4]!).getByTestId("genai-score-value")).toHaveTextContent("Escalate to billing next time.");

    // A step's score selects its step.
    await user.click(within(scores[1]!).getByTestId("genai-score-target"));
    expect(harness.current()).toMatchObject({ span: "a1" });
  });

  it("refreshes scores arriving after the initial trace read", async () => {
    const user = userEvent.setup();
    let scores = false;
    serveScores(() => scores ? agentScoresResponse(NOW - 60_000) : { scores: [] });
    renderPanel(agentApi(), { view: "traces", trace: AGENT_TRACE_ID });
    expect(await screen.findByTestId("genai-scores-empty")).toBeInTheDocument();
    scores = true;
    await user.click(screen.getByTestId("obs-refresh"));
    const list = await screen.findByTestId("genai-scores");
    expect(within(list).getAllByTestId("genai-score")).toHaveLength(5);
    expect(list).toHaveTextContent("Escalate to billing next time.");
  });

  it("says when the trace has no scores yet", async () => {
    serveScores(() => ({ scores: [] }));
    renderPanel(agentApi(), { view: "traces", trace: AGENT_TRACE_ID });
    expect(await screen.findByTestId("genai-scores-empty")).toBeInTheDocument();
  });

  it("leaves the list out on a control plane without ScoresService, and the steps stand", async () => {
    setTransport(mockTransport({}));
    renderPanel(agentApi(), { view: "traces", trace: AGENT_TRACE_ID });
    expect(await screen.findAllByTestId("genai-step")).toHaveLength(8);
    await waitFor(() => expect(screen.queryByTestId("genai-scores-loading")).toBeNull());
    expect(screen.queryByTestId("genai-scores")).toBeNull();
  });

  it("says a failed read failed, without hiding the steps", async () => {
    serveScores(() => {
      throw new ConnectError("observability is not set up", Code.FailedPrecondition);
    });
    renderPanel(agentApi(), { view: "traces", trace: AGENT_TRACE_ID });
    expect(await screen.findByTestId("genai-scores-failed")).toHaveTextContent("observability is not set up");
    expect(screen.getAllByTestId("genai-step")).toHaveLength(8);
  });

  it("opens the trace's conversation as an AI session", async () => {
    const user = userEvent.setup();
    serveScores(() => ({ scores: [] }));
    const harness = renderPanel(agentApi(), { view: "traces", trace: AGENT_TRACE_ID });
    await user.click(await screen.findByTestId("genai-conversation-open"));
    expect(harness.current()).toMatchObject({ view: "ai", f: ["span.attr.gen_ai.conversation.id:conv-42"] });
    expect(harness.current().trace).toBeUndefined();
  });
});
