// Copyright (c) 2026 Reliant Labs

/**
 * control-plane `GenAIContentService.GetGenAIContent`: the captured prompts,
 * completions and tool I/O of one trace in one environment. The only file
 * that knows its wire shape.
 *
 * Content lives in its own store under its own grant (obs:content:read, per
 * environment), never on the spans: the gateway strips it from them, and the
 * console never reads it from span attributes. Every authorized read is
 * audited server-side, so the console reads only on a person's action (a
 * selected AI step), once per trace, never on trace open.
 *
 * It is a Postgres read, not a ClickHouse one: GenAIContentService is not a
 * read-slot service (readSlots.ts), so it never queues behind telemetry reads.
 */

import type { Transport } from "@connectrpc/connect";
import {
  GenAIContentService,
  GenAIContentState as WireState,
  type GetGenAIContentResponse,
} from "@/gen/controlplane/services/genai_content/v1/genai_content_pb";

import { getControlPlaneClient } from "../client";
import { relativeWindow, wireScope } from "./api";
import type { ObsScope } from "./types";

/**
 *   captured     the trace has content (items may still be empty for one span).
 *   capture-off  the environment does not capture content (not declared, invalid, or the org's kill switch).
 *   not-captured capture is on but nothing is kept for this trace (unsampled, past retention).
 *   unknown      a state this build does not know (a newer server).
 */
export type GenAIContentState = "captured" | "capture-off" | "not-captured" | "unknown";

export interface GenAIContentItem {
  spanId: string;
  timeMs: number;
  /** "messages" or "tool_io". */
  category: string;
  /** input | output | system | tool_arguments | tool_result | other. */
  kind: string;
  /** The attribute or event the value came from. */
  key: string;
  role: string;
  /** Its position within its span. */
  index: number;
  /** The captured (redacted) value. */
  body: string;
  /** Cut at the environment's max_attribute_bytes. */
  truncated: boolean;
}

export interface GenAIContent {
  state: GenAIContentState;
  items: GenAIContentItem[];
  /** More items exist than one read returns. */
  truncated: boolean;
}

/** The trace in exactly one environment: a content read never spans several. */
export interface GenAIContentRequest {
  orgId: string;
  envId: string;
  traceId: string;
}

const STATE_OF: Partial<Record<WireState, GenAIContentState>> = {
  [WireState.GEN_AI_CONTENT_STATE_CAPTURED]: "captured",
  [WireState.GEN_AI_CONTENT_STATE_CAPTURE_OFF]: "capture-off",
  [WireState.GEN_AI_CONTENT_STATE_NOT_CAPTURED]: "not-captured",
};

export function toGenAIContent(res: GetGenAIContentResponse): GenAIContent {
  return {
    state: STATE_OF[res.state] ?? "unknown",
    truncated: res.truncated,
    items: res.items.map((item) => ({
      spanId: item.spanId,
      timeMs: item.timestamp ? Number(item.timestamp.seconds) * 1000 + Math.floor(item.timestamp.nanos / 1e6) : 0,
      category: item.category,
      kind: item.kind,
      key: item.key,
      role: item.role,
      index: item.index,
      body: item.body,
      truncated: item.truncated,
    })),
  };
}

/** The scope's window, which a content read ignores: traces' 7 days, like a GetTrace by id. */
const TRACE_RETENTION_MS = 7 * 24 * 3_600_000;

export async function getGenAIContent(req: GenAIContentRequest, options: { signal?: AbortSignal } = {}, transport?: Transport): Promise<GenAIContent> {
  const scope: ObsScope = { orgId: req.orgId, envIds: [req.envId], filters: [] };
  const res = await getControlPlaneClient(GenAIContentService, transport).getGenAIContent(
    { scope: wireScope(scope, relativeWindow(TRACE_RETENTION_MS)), traceId: req.traceId, reason: "GenAI lens: a person opened an AI step's messages" },
    { signal: options.signal },
  );
  return toGenAIContent(res);
}
