// Copyright (c) 2026 Reliant Labs

/**
 * The shop pack's annotation queues over its transport
 * (handlers/annotationQueues.ts): the reader's inbox is the queue jon
 * reviews, with its counts and rubric; the org's list has priya's too; a
 * queue's items name the support assistant's traces and a conversation;
 * another org gets nothing; and taking an item is a write the demo refuses.
 */

import { createClient, type Transport } from "@connectrpc/connect";
import { afterEach, describe, expect, it } from "vitest";

import { AnnotationItemStatus, ScoreType, ScoresService } from "@/gen/controlplane/services/scores/v1/scores_pb";

import { createShopTransport, SHOP_READ_ONLY_MESSAGE } from "../index";
import { aiTraces } from "../model/aiAssistant";
import { DEMO_ORG, resetDemoNowForTests } from "../shopStory";

const FIXED_NOW = Date.UTC(2026, 11, 9, 12, 0);
const transport = (): Transport => createShopTransport({ now: FIXED_NOW });

afterEach(() => resetDemoNowForTests());

describe("the shop pack's annotation queues", () => {
  it("lists the reader's inbox: the queue jon reviews, with its rubric and counts", async () => {
    const scores = createClient(ScoresService, transport());
    const inbox = await scores.listAnnotationQueues({ orgId: DEMO_ORG, reviewing: true });
    expect(inbox.queues.map((q) => q.name)).toEqual(["Support replies"]);
    const [queue] = inbox.queues;
    expect(queue!.criteria.map((c) => [c.scoreName, c.type])).toEqual([
      ["helpfulness", ScoreType.NUMERIC],
      ["resolved", ScoreType.BOOLEAN],
      ["tone", ScoreType.CATEGORICAL],
      ["notes", ScoreType.TEXT],
    ]);
    expect(queue!.criteria[0]).toMatchObject({ min: 0, max: 1 });
    expect(queue!.counts).toMatchObject({ pending: 3n, done: 1n, total: 4n });

    const all = await scores.listAnnotationQueues({ orgId: DEMO_ORG });
    expect(all.queues.map((q) => q.name)).toEqual(["Support replies", "Tool failures"]);
  });

  it("lists a queue's items, targeting the assistant's traces and a conversation", async () => {
    const scores = createClient(ScoresService, transport());
    const pending = await scores.listAnnotationItems({ orgId: DEMO_ORG, queueId: "aq_support_replies", status: AnnotationItemStatus.PENDING });
    const refund = aiTraces(FIXED_NOW).find((t) => t.conversationId === "conv_refund_request")!;
    expect(pending.items.map((i) => i.id)).toEqual(["ai_tomas_refund", "ai_aiko_sizing", "ai_sam_gift_wrap"]);
    expect(pending.items[0]!.target).toMatchObject({ traceId: refund.traceId, spanId: refund.agentSpanId });
    expect(pending.items[2]!.target).toMatchObject({ traceId: "", conversationId: "conv_gift_wrap" });
    const queue = await scores.getAnnotationQueue({ orgId: DEMO_ORG, queueId: "aq_support_replies" });
    expect(queue.queue?.instructions).toContain("helpfulness");
  });

  it("answers another org nothing", async () => {
    const scores = createClient(ScoresService, transport());
    expect((await scores.listAnnotationQueues({ orgId: "org-someone-else", reviewing: true })).queues).toEqual([]);
  });

  it("refuses taking an item: the demo turns writes off", async () => {
    const scores = createClient(ScoresService, transport());
    await expect(scores.nextAnnotationItem({ orgId: DEMO_ORG, queueId: "aq_support_replies" })).rejects.toThrow(SHOP_READ_ONLY_MESSAGE);
  });
});
