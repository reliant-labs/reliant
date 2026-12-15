// Copyright (c) 2026 Reliant Labs

/**
 * The support assistant over the shop pack's transport
 * (model/aiAssistant.ts, handlers/aiAssistant.ts): ListAISessions by
 * conversation and by user, the failed refund, a cost no model reported;
 * ListScores for a trace and its conversation, the thumbs among them as
 * user_feedback scores; the drill-down's trace list and the trace itself;
 * nothing for another org.
 */

import { createClient, type Transport } from "@connectrpc/connect";
import { afterEach, describe, expect, it } from "vitest";

import { AISessionGrouping, AttributeOp, ObservabilityService } from "@/gen/controlplane/services/observability/v1/observability_pb";
import { ScoreSource, ScoresService } from "@/gen/controlplane/services/scores/v1/scores_pb";

import { createShopTransport, SHOP_PACK_SERVICES } from "../index";
import { aiTraces } from "../model/aiAssistant";
import { DEMO_CUSTOMERS, DEMO_ORG, resetDemoNowForTests } from "../shopStory";

const FIXED_NOW = Date.UTC(2026, 11, 9, 12, 0);
const HOUR = { relative: { last: { seconds: 3600n } } };
const transport = (): Transport => createShopTransport({ now: FIXED_NOW });
const scope = (extra: Record<string, unknown> = {}) => ({ orgId: DEMO_ORG, projectId: "shop", timeRange: HOUR, ...extra });

afterEach(() => resetDemoNowForTests());

describe("the shop pack's support assistant", () => {
  it("answers ScoresService", () => {
    expect(SHOP_PACK_SERVICES.map((s) => s.typeName)).toContain(ScoresService.typeName);
  });

  it("lists the conversations seen last first, with the refund's failed tool and the unreported cost", async () => {
    const obs = createClient(ObservabilityService, transport());
    const res = await obs.listAISessions({ scope: scope() });
    expect(res.sessions.map((s) => s.key)).toEqual([
      "conv_shipping_question",
      "conv_restock_kettle",
      "conv_gift_wrap",
      "conv_tee_sizing",
      "conv_refund_request",
      "conv_where_is_my_order",
    ]);
    const refund = res.sessions.find((s) => s.key === "conv_refund_request")!;
    expect(refund).toMatchObject({ userId: DEMO_CUSTOMERS[1].id, failed: 1n, toolCalls: 2n, modelCalls: 2n });
    // Sam's self-hosted model reported no cost: two of three calls carried one.
    const gift = res.sessions.find((s) => s.key === "conv_gift_wrap")!;
    expect(gift.costCalls).toBe(1n);
    expect(gift.modelCalls).toBe(3n);
    expect(gift.costUsd).toBeCloseTo(0.0062, 6);

    const failed = await obs.listAISessions({ scope: scope(), failedOnly: true });
    expect(failed.sessions.map((s) => s.key)).toEqual(["conv_refund_request"]);
  });

  it("lists users, Lena with two conversations; a user filter narrows the sessions to hers", async () => {
    const obs = createClient(ObservabilityService, transport());
    const users = await obs.listAISessions({ scope: scope(), groupBy: AISessionGrouping.AI_SESSION_GROUPING_USER });
    const lena = users.sessions.find((s) => s.key === DEMO_CUSTOMERS[0].id)!;
    expect(lena.conversations).toBe(2n);
    // The anonymous visitor has no user row.
    expect(users.sessions).toHaveLength(4);

    const hers = await obs.listAISessions({ scope: scope({ filters: [{ key: "span.attr.user.id", op: AttributeOp.EQ, value: DEMO_CUSTOMERS[0].id }] }) });
    expect(hers.sessions.map((s) => s.key)).toEqual(["conv_restock_kettle", "conv_where_is_my_order"]);
  });

  it("drills a session into its traces, each opening on its GenAI spans", async () => {
    const obs = createClient(ObservabilityService, transport());
    const filters = [
      { key: "span.attr.gen_ai.conversation.id", op: AttributeOp.EQ, value: "conv_where_is_my_order" },
      { key: "span.attr.gen_ai.operation.name", op: AttributeOp.EXISTS },
    ];
    const list = await obs.listTraces({ scope: scope({ filters }) });
    expect(list.traces).toHaveLength(2);
    const trace = await obs.getTrace({ scope: scope(), traceId: list.traces[0]!.traceId });
    expect(trace.spans.map((s) => s.attributes["gen_ai.operation.name"] ?? "")).toEqual(["", "invoke_agent", "chat", "execute_tool", "chat"]);
  });

  it("answers a trace's scores and its conversation's: the thumbs are user_feedback", async () => {
    const scores = createClient(ScoresService, transport());
    const refund = aiTraces(FIXED_NOW).find((t) => t.conversationId === "conv_refund_request")!;
    const res = await scores.listScores({
      scope: { orgId: DEMO_ORG, projectId: "shop", timeRange: { relative: { last: { seconds: 604_800n } } } },
      traceId: refund.traceId,
      conversationIds: [refund.conversationId],
    });
    expect(res.scores.map((s) => s.name)).toEqual(["cites_order", "resolved", "user_feedback"]);
    const thumbs = res.scores.find((s) => s.name === "user_feedback")!;
    expect(thumbs).toMatchObject({ source: ScoreSource.USER_FEEDBACK, value: 0, conversationId: refund.conversationId, traceId: "" });
    expect(res.scores.find((s) => s.name === "resolved")!.spanId).toBe(refund.agentSpanId);
  });

  it("answers another org nothing", async () => {
    const obs = createClient(ObservabilityService, transport());
    expect((await obs.listAISessions({ scope: { ...scope(), orgId: "org-someone-else" } })).sessions).toEqual([]);
    const scores = createClient(ScoresService, transport());
    expect((await scores.listScores({ scope: { orgId: "org-someone-else", timeRange: HOUR }, conversationIds: ["conv_refund_request"] })).scores).toEqual([]);
  });
});
