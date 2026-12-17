// Copyright (c) 2026 Reliant Labs

/**
 * The shop pack's annotation queues (ScoresService's queue reads), over the
 * support assistant's story (model/aiAssistant.ts): the team reviews what
 * the assistant answered. "Support replies" (jon and maya review it) holds
 * Tomás's refused refund (added from his thumbs down), Aiko's sizing
 * question (added from a span filter) and Sam's gift-wrap conversation, plus
 * one item maya already scored; "Tool failures" is priya's alone, so it is in
 * the org's list but not in the reader's inbox.
 *
 * Reads only: ListAnnotationQueues (`reviewing` is the reader's inbox,
 * shopStory.ts DEMO_READER), GetAnnotationQueue and ListAnnotationItems.
 * Taking and deciding items are writes, which the demo refuses like every
 * write (SHOP_SERVE.readOnly), so the inbox opens a queue onto the demo's
 * "changes are turned off".
 *
 * Kept out of observabilityHandlers on purpose, as aiAssistant.ts is: a
 * component test that serves its own fake answers these reads itself, or
 * gets Unimplemented, an older control plane's answer.
 */

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import {
  AnnotationItemSchema,
  AnnotationItemSource,
  AnnotationItemStatus,
  AnnotationOutcome,
  AnnotationQueueSchema,
  GetAnnotationQueueResponseSchema,
  ListAnnotationItemsResponseSchema,
  ListAnnotationQueuesResponseSchema,
  ScoreType,
  ScoresService,
  type GetAnnotationQueueRequest,
  type ListAnnotationItemsRequest,
  type ListAnnotationQueuesRequest,
} from "@/gen/controlplane/services/scores/v1/scores_pb";

import { aiTraces } from "../model/aiAssistant";
import { DEMO_ORG, DEMO_READER, demoPerson, MINUTE } from "../shopStory";
import { instantOf, ts, type PackClock } from "./wire";

type QueueInit = MessageInitShape<typeof AnnotationQueueSchema>;
type ItemInit = MessageInitShape<typeof AnnotationItemSchema>;

const ENV = "env-prod";
const id = (handle: string) => demoPerson(handle)!.id;

const SUPPORT_REPLIES = "aq_support_replies";
const TOOL_FAILURES = "aq_tool_failures";

interface Story {
  queues: QueueInit[];
  items: Map<string, ItemInit[]>;
}

/** The queues and their items, as of `now`. */
export function annotationStory(now: number): Story {
  const traces = aiTraces(now);
  const of = (conversationId: string, turn = 0) => traces.filter((t) => t.conversationId === conversationId)[turn]!;
  const tomas = of("conv_refund_request");
  const aiko = of("conv_tee_sizing");
  const lena = of("conv_where_is_my_order", 1);
  const added = (t: { startMs: number; durationMs: number }, minutes: number) => ts(t.startMs + t.durationMs + minutes * MINUTE);

  const support: ItemInit[] = [
    {
      id: "ai_lena_order",
      queueId: SUPPORT_REPLIES,
      target: { traceId: lena.traceId, spanId: lena.agentSpanId },
      source: AnnotationItemSource.MANUAL,
      status: AnnotationItemStatus.DONE,
      decidedBy: id("maya"),
      completedAt: added(lena, 20),
      addedBy: id("jon"),
      createdAt: added(lena, 5),
      decisions: [
        {
          id: "ad_lena_maya",
          itemId: "ai_lena_order",
          reviewerId: id("maya"),
          outcome: AnnotationOutcome.SCORED,
          values: [
            { scoreName: "helpfulness", value: 0.9 },
            { scoreName: "resolved", value: 1 },
            { scoreName: "tone", label: "friendly" },
          ],
          comment: "Cited the tracking link.",
          decidedAt: added(lena, 20),
        },
      ],
    },
    {
      id: "ai_tomas_refund",
      queueId: SUPPORT_REPLIES,
      target: { traceId: tomas.traceId, spanId: tomas.agentSpanId },
      source: AnnotationItemSource.LOW_SCORE,
      sourceNote: "user_feedback=0",
      status: AnnotationItemStatus.PENDING,
      addedBy: id("jon"),
      createdAt: added(tomas, 10),
    },
    {
      id: "ai_aiko_sizing",
      queueId: SUPPORT_REPLIES,
      target: { traceId: aiko.traceId },
      source: AnnotationItemSource.FILTER,
      status: AnnotationItemStatus.PENDING,
      addedBy: id("jon"),
      createdAt: added(aiko, 10),
    },
    {
      id: "ai_sam_gift_wrap",
      queueId: SUPPORT_REPLIES,
      target: { conversationId: "conv_gift_wrap" },
      source: AnnotationItemSource.MANUAL,
      status: AnnotationItemStatus.PENDING,
      addedBy: id("maya"),
      createdAt: ts(now - 30 * MINUTE),
    },
  ];
  const tools: ItemInit[] = [
    {
      id: "ai_tomas_refund_tool",
      queueId: TOOL_FAILURES,
      target: { traceId: tomas.traceId, spanId: tomas.stepSpanIds[1] ?? tomas.agentSpanId },
      source: AnnotationItemSource.FILTER,
      status: AnnotationItemStatus.PENDING,
      addedBy: id("priya"),
      createdAt: added(tomas, 15),
    },
  ];
  const items = new Map([
    [SUPPORT_REPLIES, support],
    [TOOL_FAILURES, tools],
  ]);
  const counts = (list: ItemInit[]) => {
    const done = list.filter((i) => i.status === AnnotationItemStatus.DONE).length;
    return { pending: BigInt(list.length - done), assigned: 0n, done: BigInt(done), total: BigInt(list.length) };
  };
  const created = ts(now - 3 * 24 * 60 * MINUTE);
  const queues: QueueInit[] = [
    {
      id: SUPPORT_REPLIES,
      orgId: DEMO_ORG,
      environmentId: ENV,
      name: "Support replies",
      description: "The support assistant's answers that customers rated down or a filter picked out",
      instructions:
        "Judge the **agent's final answer** to the customer.\n\n- *helpfulness*: 1 answers the question fully, 0 not at all.\n- *resolved*: the customer needs nothing more from us.\n- Note anything the assistant should never have said.",
      criteria: [
        { scoreName: "helpfulness", type: ScoreType.NUMERIC, min: 0, max: 1, description: "How fully the answer helps the customer." },
        { scoreName: "resolved", type: ScoreType.BOOLEAN, description: "The customer needs nothing more from us." },
        { scoreName: "tone", type: ScoreType.CATEGORICAL, categories: ["friendly", "neutral", "curt"], description: "How the answer reads." },
        { scoreName: "notes", type: ScoreType.TEXT, description: "What to fix in the assistant." },
      ],
      reviewerIds: [id("jon"), id("maya")],
      leaseSeconds: 1800,
      createdBy: id("jon"),
      createdAt: created,
      updatedBy: id("jon"),
      updatedAt: created,
      counts: counts(support),
    },
    {
      id: TOOL_FAILURES,
      orgId: DEMO_ORG,
      environmentId: ENV,
      name: "Tool failures",
      description: "Tool calls that failed, to check the assistant recovered",
      instructions: "Did the agent tell the customer what went wrong?",
      criteria: [{ scoreName: "recovered", type: ScoreType.BOOLEAN, description: "The agent recovered or said what failed." }],
      reviewerIds: [id("priya")],
      leaseSeconds: 1800,
      createdBy: id("priya"),
      createdAt: created,
      updatedBy: id("priya"),
      updatedAt: created,
      counts: counts(tools),
    },
  ];
  return { queues, items };
}

/** A request scopedToDemo let through names the demo org (or none: the demo's view). */
const ofDemoOrg = (orgId: string) => !orgId || orgId === DEMO_ORG;

export function annotationQueueHandlers({ clock }: { clock: PackClock }) {
  const reader = id(DEMO_READER);
  const queueOf = (req: { orgId: string; queueId: string }) => {
    const story = annotationStory(instantOf(clock));
    const queue = ofDemoOrg(req.orgId) ? story.queues.find((q) => q.id === req.queueId) : undefined;
    if (!queue) throw new ConnectError("annotation queue not found", Code.NotFound);
    return { queue, items: story.items.get(queue.id!) ?? [] };
  };
  return {
    [`${ScoresService.typeName}/ListAnnotationQueues`]: async (req: ListAnnotationQueuesRequest) => {
      if (!ofDemoOrg(req.orgId)) return create(ListAnnotationQueuesResponseSchema, {});
      const queues = annotationStory(instantOf(clock))
        .queues.filter((q) => !req.environmentId || q.environmentId === req.environmentId)
        .filter((q) => req.includeArchived || !q.archived)
        .filter((q) => !req.reviewing || q.reviewerIds?.includes(reader))
        .sort((a, b) => a.name!.localeCompare(b.name!));
      return create(ListAnnotationQueuesResponseSchema, { queues });
    },
    [`${ScoresService.typeName}/GetAnnotationQueue`]: async (req: GetAnnotationQueueRequest) =>
      create(GetAnnotationQueueResponseSchema, { queue: queueOf(req).queue }),
    [`${ScoresService.typeName}/ListAnnotationItems`]: async (req: ListAnnotationItemsRequest) => {
      const { items } = queueOf(req);
      const matching = items.filter((i) => req.status === AnnotationItemStatus.UNSPECIFIED || i.status === req.status);
      return create(ListAnnotationItemsResponseSchema, { items: matching, nextPageToken: "" });
    },
  };
}
