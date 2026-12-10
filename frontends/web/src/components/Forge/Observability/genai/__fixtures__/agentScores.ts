// Copyright (c) 2026 Reliant Labs

/**
 * Scores of the recorded agent run (agentTrace.ts), one of each way a score
 * arrives: the end user's thumbs down on the conversation (the ai_feedback
 * product event), an LLM judge on the agent turn, a code evaluator on the
 * failed tool, a reviewer's label on the whole trace, a text score, and a
 * score of another trace of the same conversation, which this trace's view
 * leaves out.
 */

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { ListScoresResponseSchema, ScoreSource, ScoreType, type ListScoresResponse } from "@/gen/controlplane/services/scores/v1/scores_pb";

import { AGENT_TRACE_ID } from "./agentTrace";

export function agentScores(t0: number): MessageInitShape<typeof ListScoresResponseSchema>["scores"] {
  return [
    {
      id: "fb-1",
      name: "user_feedback",
      type: ScoreType.BOOLEAN,
      value: 0,
      source: ScoreSource.USER_FEEDBACK,
      author: "u_8812",
      conversationId: "conv-42",
      timestamp: timestampFromMs(t0 + 60_000),
    },
    {
      id: "judge-1",
      name: "helpfulness",
      type: ScoreType.NUMERIC,
      value: 0.4,
      source: ScoreSource.LLM_JUDGE,
      author: "evaluator:support-quality@v3",
      traceId: AGENT_TRACE_ID,
      spanId: "a1",
      conversationId: "conv-42",
      comment: "The answer ignored the failed lookup.",
      timestamp: timestampFromMs(t0 + 70_000),
    },
    {
      id: "code-1",
      name: "query_ok",
      type: ScoreType.BOOLEAN,
      value: 0,
      source: ScoreSource.CODE,
      author: "check:query-ok",
      traceId: AGENT_TRACE_ID,
      spanId: "t2",
      timestamp: timestampFromMs(t0 + 71_000),
    },
    {
      id: "review-1",
      name: "tone",
      type: ScoreType.CATEGORICAL,
      label: "curt",
      source: ScoreSource.HUMAN,
      author: "maya@acme.dev",
      traceId: AGENT_TRACE_ID,
      comment: "Needs an apology.",
      timestamp: timestampFromMs(t0 + 80_000),
    },
    {
      id: "note-1",
      name: "reviewer_note",
      type: ScoreType.TEXT,
      text: "Escalate to billing next time.",
      source: ScoreSource.API,
      author: "token:tok_9",
      traceId: AGENT_TRACE_ID,
      timestamp: timestampFromMs(t0 + 90_000),
    },
    {
      id: "other-trace",
      name: "helpfulness",
      type: ScoreType.NUMERIC,
      value: 0.9,
      source: ScoreSource.LLM_JUDGE,
      author: "evaluator:support-quality@v3",
      traceId: "ffffffffffffffffffffffffffffffff",
      spanId: "x1",
      conversationId: "conv-42",
      timestamp: timestampFromMs(t0 + 95_000),
    },
  ];
}

export function agentScoresResponse(t0: number): ListScoresResponse {
  return create(ListScoresResponseSchema, { scores: agentScores(t0) });
}
