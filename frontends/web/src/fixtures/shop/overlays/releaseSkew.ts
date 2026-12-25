// Copyright (c) 2026 Reliant Labs

/**
 * The console's version-skew states (GetReleaseSkew) beside the story's own
 * ("settling": a tail of tabs one release behind, a few the floor turns away):
 *
 *   skew-none        every tab reloaded onto the running release.
 *   skew-sustained   a third of the traffic still comes from older pages long
 *                    after the promotion, and shop-worker answers from the
 *                    previous release: what ReleaseSkewSustained fires on.
 *
 *   /forge-pane-preview?scenario=skew-sustained&path=/forge/p/shop/environments/prod
 */

import { create } from "@bufbuild/protobuf";

import { GetReleaseSkewResponseSchema, ObservabilityService, type GetReleaseSkewRequest } from "@/gen/controlplane/services/observability/v1/observability_pb";

import { answering } from "../../overlay";
import type { FixturePack } from "../../transport";
import { wireReleaseSkew } from "../handlers/observability";
import { shopReleaseSkew, type ShopSkewStory } from "../model/delivery";
import { demoNow, HOUR } from "../shopStory";

function skew(story: ShopSkewStory): FixturePack {
  return answering(`console.skew-${story}`, ObservabilityService.method.getReleaseSkew, (_method, request) => {
    const scope = (request as GetReleaseSkewRequest).scope;
    const last = scope?.timeRange?.relative?.last;
    const lastMs = last ? Number(last.seconds) * 1000 : HOUR;
    return create(GetReleaseSkewResponseSchema, wireReleaseSkew(shopReleaseSkew(demoNow(), scope?.envIds[0] ?? "", lastMs, story)));
  });
}

export const releaseSkewOverlays = {
  "skew-none": skew("none"),
  "skew-sustained": skew("sustained"),
} satisfies Record<string, FixturePack>;
