// Copyright (c) 2026 Reliant Labs

/**
 * GenAIContentService on the wire, as control-plane answers the shop's
 * environments: none of them declares genai_content, so every read says
 * capture is off (CAPTURE_OFF) and carries no content. Without this the read
 * would fall through to a generated default whose state is UNSPECIFIED, which
 * the lens shows as unavailable rather than the honest "not captured".
 */

import { create } from "@bufbuild/protobuf";

import {
  GenAIContentService,
  GenAIContentState as WireState,
  GetGenAIContentResponseSchema,
  type GetGenAIContentRequest,
} from "@/gen/controlplane/services/genai_content/v1/genai_content_pb";
import type { GenAIContentState } from "@/services/controlPlane/observability/genaiContentApi";
import type { ObservabilityApi } from "@/services/controlPlane/observability/ObservabilityApiContext";

const WIRE_STATE: Record<GenAIContentState, WireState> = {
  captured: WireState.GEN_AI_CONTENT_STATE_CAPTURED,
  "capture-off": WireState.GEN_AI_CONTENT_STATE_CAPTURE_OFF,
  "not-captured": WireState.GEN_AI_CONTENT_STATE_NOT_CAPTURED,
  unknown: WireState.GEN_AI_CONTENT_STATE_UNSPECIFIED,
};

export function genaiContentHandlers(fixtures: ObservabilityApi) {
  return {
    [`${GenAIContentService.typeName}/GetGenAIContent`]: async (req: GetGenAIContentRequest) => {
      const res = await fixtures.getGenAIContent({ orgId: req.scope?.orgId ?? "", envId: req.scope?.envIds[0] ?? "", traceId: req.traceId });
      return create(GetGenAIContentResponseSchema, {
        state: WIRE_STATE[res.state],
        truncated: res.truncated,
        items: res.items.map((item) => ({
          spanId: item.spanId,
          timestamp: { seconds: BigInt(Math.floor(item.timeMs / 1000)), nanos: (item.timeMs % 1000) * 1e6 },
          category: item.category,
          kind: item.kind,
          key: item.key,
          role: item.role,
          index: item.index,
          body: item.body,
          truncated: item.truncated,
        })),
      });
    },
  };
}
