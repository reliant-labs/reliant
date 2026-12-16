// Copyright (c) 2026 Reliant Labs

/**
 * The review inbox (ReviewInboxView) over ScoresService's queue rpcs: the
 * queues the reader reviews with their counts; opening one takes the next
 * item and shows a rubric control per criterion type; Submit sends the
 * checked values (SCORED) and Skip none (SKIPPED), each then taking the next
 * item until none is left; the target's content only through the GenAI
 * lens's obs:content:read read, and only once a step is selected; and the
 * empty, unsupported and refused states.
 */

import { afterEach, describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import type { MessageInitShape } from "@bufbuild/protobuf";

import {
  AnnotationOutcome,
  ScoreType,
  ScoresService,
  type AnnotationItemSchema,
  type AnnotationQueueSchema,
  type DecideAnnotationItemRequest,
  type ListAnnotationQueuesRequest,
  type NextAnnotationItemRequest,
} from "@/gen/controlplane/services/scores/v1/scores_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport, type MockHandlers } from "@/lib/test-utils";
import type { GenAIContent } from "@/services/controlPlane/observability/genaiContentApi";

import { createFixtureApi } from "../../__fixtures__/fixtureApi";
import { renderPanel } from "../../__tests__/obsTestUtils";
import { AGENT_TRACE_ID, agentTraceSpans } from "../__fixtures__/agentTrace";

vi.mock("uplot", async () => (await import("../../__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@tanstack/react-virtual", async () => (await import("../../__tests__/obsMocks")).obsMocks.virtual());

const NOW = Date.parse("2026-11-27T10:30:00Z");

const QUEUE: MessageInitShape<typeof AnnotationQueueSchema> = {
  id: "aq_1",
  orgId: "org-1",
  environmentId: "env-prod",
  name: "Support replies",
  description: "Answers customers rated down",
  instructions: "Judge the **final answer**.",
  criteria: [
    { scoreName: "helpfulness", type: ScoreType.NUMERIC, min: 0, max: 1, description: "How fully it helps." },
    { scoreName: "resolved", type: ScoreType.BOOLEAN },
    { scoreName: "tone", type: ScoreType.CATEGORICAL, categories: ["friendly", "neutral", "curt"] },
    { scoreName: "notes", type: ScoreType.TEXT },
  ],
  reviewerIds: ["user-1"],
  counts: { pending: 2n, assigned: 0n, done: 1n, total: 3n },
};

const TRACE_ITEM: MessageInitShape<typeof AnnotationItemSchema> = {
  id: "ai_1",
  queueId: "aq_1",
  target: { traceId: AGENT_TRACE_ID, spanId: "m1" },
  sourceNote: "user_feedback=0",
};

const CONVERSATION_ITEM: MessageInitShape<typeof AnnotationItemSchema> = {
  id: "ai_2",
  queueId: "aq_1",
  target: { conversationId: "conv-42" },
};

interface Served {
  lists: ListAnnotationQueuesRequest[];
  nexts: NextAnnotationItemRequest[];
  decisions: DecideAnnotationItemRequest[];
}

/**
 * ScoresService as a test needs it: the inbox's queues, the items Next hands
 * out in order (then none), and Decide's answer. Every other rpc (ListScores)
 * is Unimplemented, an older control plane's answer, so the lens shows no scores.
 */
function serve({
  queues = [QUEUE],
  items = [TRACE_ITEM],
  list,
  next,
  decide,
}: {
  queues?: MessageInitShape<typeof AnnotationQueueSchema>[];
  items?: MessageInitShape<typeof AnnotationItemSchema>[];
  list?: () => unknown;
  next?: () => unknown;
  decide?: () => unknown;
} = {}): Served {
  const served: Served = { lists: [], nexts: [], decisions: [] };
  const queue = [...items];
  const handlers = {
    [`${ScoresService.typeName}/ListAnnotationQueues`]: async (req: ListAnnotationQueuesRequest) => {
      served.lists.push(req);
      return list ? list() : { queues };
    },
    [`${ScoresService.typeName}/NextAnnotationItem`]: async (req: NextAnnotationItemRequest) => {
      served.nexts.push(req);
      if (next) return next();
      const item = queue.shift();
      return { item, counts: { pending: BigInt(queue.length + (item ? 1 : 0)), done: 1n, total: 3n } };
    },
    [`${ScoresService.typeName}/DecideAnnotationItem`]: async (req: DecideAnnotationItemRequest) => {
      served.decisions.push(req);
      return decide ? decide() : { decision: { id: "ad_1", itemId: req.itemId, outcome: req.outcome } };
    },
  };
  setTransport(mockTransport(handlers as unknown as MockHandlers));
  return served;
}

function agentApi(content: () => Promise<GenAIContent> = async () => ({ state: "capture-off", items: [], truncated: false })) {
  const api = createFixtureApi();
  const getTrace = vi.spyOn(api, "getTrace").mockImplementation(async (req) => ({ traceId: req.traceId, truncated: false, spans: agentTraceSpans(NOW - 60_000) }));
  const getContent = vi.spyOn(api, "getGenAIContent").mockImplementation(content);
  return { api, getTrace, getContent };
}

const refusal = (code: Code, reason: string) => new ConnectError(reason, code, { "x-forge-error-reason": reason });

async function openQueue(user: ReturnType<typeof userEvent.setup>) {
  await user.click(await screen.findByTestId("obs-review-queue-aq_1"));
  return screen.findByTestId("obs-review-item");
}

afterEach(() => setTransport(null));

describe("review inbox", () => {
  it("lists the queues the reader reviews, with their counts, in the environment in scope", async () => {
    const served = serve();
    renderPanel(agentApi().api, { view: "review" });
    const row = await screen.findByTestId("obs-review-queue-aq_1");
    expect(row).toHaveTextContent("Support replies");
    expect(row).toHaveTextContent("2 left");
    expect(row).toHaveTextContent("1 of 3 done");
    expect(served.lists[0]).toMatchObject({ reviewing: true, environmentId: "env-prod" });
  });

  it("opens a queue on its next item, with its instructions and a control per criterion type", async () => {
    const user = userEvent.setup();
    const served = serve();
    const harness = renderPanel(agentApi().api, { view: "review" });
    const pane = await openQueue(user);
    expect(harness.current()).toMatchObject({ queue: "aq_1" });
    expect(served.nexts).toEqual([expect.objectContaining({ queueId: "aq_1" })]);
    expect(within(pane).getByTestId("obs-review-instructions")).toHaveTextContent("Judge the final answer.");
    expect(within(pane).getByTestId("obs-review-source-note")).toHaveTextContent("user_feedback=0");

    const numeric = within(pane).getByTestId("obs-review-criterion-helpfulness");
    expect(numeric).toHaveAttribute("data-kind", "numeric");
    expect(numeric).toHaveTextContent("0 to 1");
    expect(within(numeric).getByRole("spinbutton")).toHaveAttribute("max", "1");
    const boolean = within(pane).getByTestId("obs-review-criterion-resolved");
    expect(within(boolean).getAllByRole("button").map((b) => b.textContent)).toEqual(["Yes", "No"]);
    const categorical = within(pane).getByTestId("obs-review-criterion-tone");
    expect(within(categorical).getAllByRole("button").map((b) => b.textContent)).toEqual(["friendly", "neutral", "curt"]);
    expect(within(within(pane).getByTestId("obs-review-criterion-notes")).getByRole("textbox")).toBeInTheDocument();
  });

  it("submits the values entered as SCORED with the comment, then takes the next item until none is left", async () => {
    const user = userEvent.setup();
    const served = serve();
    renderPanel(agentApi().api, { view: "review" });
    const pane = await openQueue(user);
    await user.type(within(pane).getByTestId("obs-review-criterion-helpfulness-input"), "0.8");
    await user.click(within(pane).getByTestId("obs-review-criterion-resolved-choice-0"));
    await user.click(within(pane).getByTestId("obs-review-criterion-tone-choice-curt"));
    await user.type(within(pane).getByTestId("obs-review-criterion-notes-input"), "Refused without saying why");
    await user.type(within(pane).getByTestId("obs-review-comment"), "Escalate refunds");
    await user.click(within(pane).getByTestId("obs-review-submit"));

    await waitFor(() => expect(served.decisions).toHaveLength(1));
    expect(served.decisions[0]).toMatchObject({
      queueId: "aq_1",
      itemId: "ai_1",
      outcome: AnnotationOutcome.SCORED,
      comment: "Escalate refunds",
    });
    expect(served.decisions[0]!.values.map((v) => [v.scoreName, v.value, v.label, v.text])).toEqual([
      ["helpfulness", 0.8, "", ""],
      ["resolved", 0, "", ""],
      ["tone", undefined, "curt", ""],
      ["notes", undefined, "", "Refused without saying why"],
    ]);
    // The next item: none is left.
    expect(await screen.findByTestId("obs-review-done")).toHaveTextContent("Nothing left for you in Support replies");
    expect(served.nexts).toHaveLength(2);
  });

  it("refuses a submit with nothing scored or a number out of bounds, sending nothing", async () => {
    const user = userEvent.setup();
    const served = serve();
    renderPanel(agentApi().api, { view: "review" });
    const pane = await openQueue(user);
    await user.click(within(pane).getByTestId("obs-review-submit"));
    expect(within(pane).getByTestId("obs-review-form-error")).toHaveTextContent("Score at least one criterion, or skip this item.");
    await user.type(within(pane).getByTestId("obs-review-criterion-helpfulness-input"), "4");
    await user.click(within(pane).getByTestId("obs-review-submit"));
    expect(within(pane).getByTestId("obs-review-criterion-helpfulness-error")).toHaveTextContent("Enter between 0 and 1.");
    expect(served.decisions).toHaveLength(0);
  });

  it("opens a rubric whose score names are Object.prototype's own (constructor, toString), and submits only what was entered", async () => {
    const user = userEvent.setup();
    const served = serve({
      queues: [{ ...QUEUE, criteria: [{ scoreName: "constructor", type: ScoreType.NUMERIC, min: 0, max: 1 }, { scoreName: "toString", type: ScoreType.TEXT }] }],
    });
    renderPanel(agentApi().api, { view: "review" });
    const pane = await openQueue(user);
    expect(within(pane).getByTestId("obs-review-criterion-constructor-input")).toHaveValue(null);
    expect(within(pane).getByTestId("obs-review-criterion-toString-input")).toHaveValue("");
    await user.click(within(pane).getByTestId("obs-review-submit"));
    expect(within(pane).getByTestId("obs-review-form-error")).toHaveTextContent("Score at least one criterion, or skip this item.");
    expect(within(pane).queryByTestId("obs-review-criterion-constructor-error")).toBeNull();
    await user.type(within(pane).getByTestId("obs-review-criterion-constructor-input"), "1");
    await user.click(within(pane).getByTestId("obs-review-submit"));
    await waitFor(() => expect(served.decisions).toHaveLength(1));
    expect(served.decisions[0].values.map((v) => [v.scoreName, v.value])).toEqual([["constructor", 1]]);
  });

  it("skips with no values (SKIPPED), then shows the next item", async () => {
    const user = userEvent.setup();
    const served = serve({ items: [TRACE_ITEM, CONVERSATION_ITEM] });
    renderPanel(agentApi().api, { view: "review" });
    const pane = await openQueue(user);
    await user.click(within(pane).getByTestId("obs-review-skip"));
    await waitFor(() => expect(served.decisions).toHaveLength(1));
    expect(served.decisions[0]).toMatchObject({ itemId: "ai_1", outcome: AnnotationOutcome.SKIPPED, values: [] });
    const next = await screen.findByTestId("obs-review-conversation");
    expect(next).toHaveTextContent("conv-42");
    expect(screen.getByTestId("obs-review-item")).toHaveAttribute("data-item", "ai_2");
  });

  it("reads no content when an item opens, and none of the step's content without obs:content:read", async () => {
    const user = userEvent.setup();
    serve();
    const { api, getContent } = agentApi(async () => {
      throw new ConnectError("missing scope", Code.PermissionDenied, { "x-forge-error-reason": "scope_missing", "x-forge-error-scopes": "obs:content:read" });
    });
    renderPanel(api, { view: "review" });
    const pane = await openQueue(user);
    await within(pane).findByTestId("genai-steps");
    expect(within(pane).getByTestId("obs-review-select-step")).toHaveTextContent("obs:content:read");
    expect(getContent).not.toHaveBeenCalled();

    await user.click(within(pane).getByTestId("obs-review-target-step"));
    expect(await within(pane).findByTestId("genai-messages-denied")).toHaveTextContent("(obs:content:read)");
    expect(within(pane).queryByTestId("genai-message")).toBeNull();
    // The metadata stays: the steps, and never the content a span's attributes carry.
    expect(within(pane).getByTestId("genai-steps")).toBeInTheDocument();
    expect(document.body).not.toHaveTextContent("SSN");
  });

  it("shows the selected step's captured content with obs:content:read, read through GenAIContentService", async () => {
    const user = userEvent.setup();
    serve();
    const { api, getContent } = agentApi(async () => ({
      state: "captured",
      truncated: false,
      items: [{ spanId: "m1", timeMs: NOW, category: "messages", kind: "input", key: "gen_ai.input.messages", role: "user", index: 0, body: "Where is my refund?", truncated: false }],
    }));
    renderPanel(api, { view: "review" });
    const pane = await openQueue(user);
    await user.click(await within(pane).findByTestId("obs-review-target-step"));
    const messages = await within(pane).findAllByTestId("genai-message");
    expect(messages[0]).toHaveTextContent("Where is my refund?");
    expect(getContent).toHaveBeenCalledTimes(1);
    expect(getContent.mock.calls[0]![0]).toEqual({ orgId: expect.any(String), envId: "env-prod", traceId: AGENT_TRACE_ID });
  });

  it("says when no queue names the reader", async () => {
    serve({ queues: [] });
    renderPanel(agentApi().api, { view: "review" });
    expect(await screen.findByTestId("obs-review-empty")).toHaveTextContent("No queues to review");
  });

  it("says an older control plane cannot list queues, and never asks again", async () => {
    const served = serve({
      list: () => {
        throw new ConnectError("unimplemented", Code.Unimplemented);
      },
    });
    renderPanel(agentApi().api, { view: "review" });
    expect(await screen.findByTestId("obs-review-unsupported")).toHaveTextContent("This control plane can't list annotation queues");
    // The query shows its error only once it has stopped retrying, so a retry
    // of the Unimplemented answer would already be a second list here.
    expect(served.lists).toHaveLength(1);
  });

  it.each([
    ["not_a_reviewer", "You aren't a reviewer of this queue."],
    ["reviewer_only", "an API token or other machine credential can't take or decide items"],
  ])("says why taking an item is refused as %s, with the way back and no retry or content", async (reason, sentence) => {
    const user = userEvent.setup();
    const { api, getContent } = agentApi();
    serve({
      next: () => {
        throw refusal(Code.PermissionDenied, reason);
      },
    });
    const harness = renderPanel(api, { view: "review" });
    await user.click(await screen.findByTestId("obs-review-queue-aq_1"));
    const refused = await screen.findByTestId("obs-review-refused");
    expect(refused).toHaveTextContent(sentence);
    expect(within(refused).queryByTestId("obs-review-retry")).toBeNull();
    expect(screen.queryByTestId("obs-review-target-step")).toBeNull();
    expect(getContent).not.toHaveBeenCalled();
    await user.click(within(refused).getByTestId("obs-review-back"));
    expect(harness.current().queue).toBeUndefined();
  });

  it.each([
    ["item_held", "Another reviewer holds this item now.", true],
    ["item_decided", "Another reviewer has already scored this item.", true],
    ["item_scored_by_you", "You've already scored this item.", false],
    ["queue_archived", "This queue is archived", false],
  ])("says a decision refused as %s plainly", async (reason, sentence, offersNext) => {
    const user = userEvent.setup();
    serve({
      decide: () => {
        throw refusal(Code.FailedPrecondition, reason);
      },
    });
    renderPanel(agentApi().api, { view: "review" });
    const pane = await openQueue(user);
    await user.click(within(pane).getByTestId("obs-review-skip"));
    const refused = await within(pane).findByTestId("obs-review-decide-refused");
    expect(refused).toHaveAttribute("data-reason", reason);
    expect(refused).toHaveTextContent(sentence);
    expect(!!within(refused).queryByTestId("obs-review-decide-next")).toBe(offersNext);
  });
});
