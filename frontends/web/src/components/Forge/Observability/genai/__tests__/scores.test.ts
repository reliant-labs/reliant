// Copyright (c) 2026 Reliant Labs

/**
 * Scores as the lens reads them: each type's value in words (a thumbs score
 * reads as one), each source named, and every score filed under the step,
 * the trace or the conversation it targets, leaving out another trace's.
 */

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { ScoreSchema, ScoreSource, ScoreType } from "@/gen/controlplane/services/scores/v1/scores_pb";
import type { Span } from "@/services/controlPlane/observability/types";

import { agentScoresResponse } from "../__fixtures__/agentScores";
import { AGENT_TRACE_ID, agentTraceSpans } from "../__fixtures__/agentTrace";
import { conversationIdsOf, groupTraceScores, listTraceScoresRequest, MAX_SCORE_CONVERSATIONS, toScoreView } from "../scores";

const T0 = Date.parse("2026-11-27T10:00:00Z");

const score = (init: MessageInitShape<typeof ScoreSchema>) => toScoreView(create(ScoreSchema, init));

describe("toScoreView", () => {
  it("reads each type's value as a person reads it", () => {
    expect(score({ type: ScoreType.NUMERIC, value: 0.8234 }).display).toBe("0.82");
    expect(score({ type: ScoreType.NUMERIC, value: 4 }).display).toBe("4");
    expect(score({ type: ScoreType.BOOLEAN, value: 1, source: ScoreSource.CODE }).display).toBe("true");
    expect(score({ type: ScoreType.BOOLEAN, value: 0, source: ScoreSource.LLM_JUDGE }).display).toBe("false");
    expect(score({ type: ScoreType.CATEGORICAL, label: "friendly" }).display).toBe("friendly");
    expect(score({ type: ScoreType.TEXT, text: "Cite the policy." }).display).toBe("Cite the policy.");
    expect(score({ type: ScoreType.NUMERIC }).display).toBe("no value");
  });

  it("reads an end user's thumbs as thumbs: ai_feedback arrives as a boolean user_feedback score", () => {
    const up = score({ name: "user_feedback", type: ScoreType.BOOLEAN, value: 1, source: ScoreSource.USER_FEEDBACK, conversationId: "c" });
    expect(up).toMatchObject({ display: "Thumbs up", source: "user_feedback", target: "conversation" });
    expect(score({ type: ScoreType.BOOLEAN, value: 0, source: ScoreSource.USER_FEEDBACK }).display).toBe("Thumbs down");
  });

  it("names what a score targets, and keeps an unknown type or source readable", () => {
    expect(score({ traceId: "t", spanId: "s" }).target).toBe("span");
    expect(score({ traceId: "t" }).target).toBe("trace");
    expect(score({ responseId: "r" }).target).toBe("response");
    expect(score({ sampleId: "e" }).target).toBe("sample");
    const newer = score({ type: 9 as ScoreType, source: 9 as ScoreSource, label: "x" });
    expect(newer).toMatchObject({ kind: "unknown", source: "unknown", display: "x" });
  });
});

describe("groupTraceScores", () => {
  it("files each score under its step, the trace or the conversation, and leaves out another trace's", () => {
    const spans = agentTraceSpans(T0);
    const grouped = groupTraceScores(agentScoresResponse(T0), AGENT_TRACE_ID, spans);
    expect([...grouped.bySpan.keys()].sort()).toEqual(["a1", "t2"]);
    expect(grouped.bySpan.get("a1")!.map((s) => s.name)).toEqual(["helpfulness"]);
    expect(grouped.trace.map((s) => s.name)).toEqual(["tone", "reviewer_note"]);
    expect(grouped.conversation.map((s) => s.display)).toEqual(["Thumbs down"]);
    expect(grouped.all.map((s) => s.id)).toEqual(["fb-1", "judge-1", "code-1", "review-1", "note-1"]);
  });

  it("files a span score of a span the trace does not hold under the trace", () => {
    const res = { scores: [create(ScoreSchema, { name: "x", traceId: AGENT_TRACE_ID, spanId: "gone" })], truncated: true };
    const grouped = groupTraceScores(res, AGENT_TRACE_ID, agentTraceSpans(T0));
    expect(grouped.trace.map((s) => s.name)).toEqual(["x"]);
    expect(grouped.truncated).toBe(true);
  });
});

describe("the ListScores request", () => {
  it("asks for the trace and its conversations over the last seven days, in the console's scope", () => {
    const req = listTraceScoresRequest({ orgId: "org-1", projectId: "shop", envIds: ["env-prod"], filters: [] }, AGENT_TRACE_ID, ["conv-42"]);
    expect(req).toMatchObject({
      traceId: AGENT_TRACE_ID,
      conversationIds: ["conv-42"],
      scope: { orgId: "org-1", projectId: "shop", envIds: ["env-prod"], timeRange: { relative: { last: { seconds: 604_800n } } } },
    });
  });

  it("names at most 50 distinct conversations", () => {
    const spans = Array.from({ length: 60 }, (_, i) => ({ attributes: { "gen_ai.conversation.id": `c${i}` } }) as unknown as Span);
    expect(conversationIdsOf(spans)).toHaveLength(MAX_SCORE_CONVERSATIONS);
    expect(conversationIdsOf(agentTraceSpans(T0))).toEqual(["conv-42"]);
  });
});
