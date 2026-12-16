// Copyright (c) 2026 Reliant Labs

/**
 * The group world's deployments story (fixtures/shop/groupWorld.ts): per-app
 * tweaks (multiApp.ts groupTweak, registered when this module loads) and
 * overlays for reads the multi-app scenario does not route (`overlays`).
 * Both worlds load it: one app (shop, all its services) and the split group.
 *
 *   previews  shop runs a preview of pull request #412 and billing one of
 *             #88 (GetLiveView: Deployments › Previews and the scope's
 *             previews menu), each on its app's staging release.
 */

import { clone } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { DeployEnvironmentLifetime, DeployLiveEnvironmentSchema } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { DeployService, type GetDeployLiveViewResponse } from "@/gen/controlplane/services/deploy/v1/deploy_pb";

import type { FixturePack } from "../../transport";
import { groupTweak } from "../multiApp";
import { DAY, demoNow, HOUR } from "../shopStory";

/** Each app's preview environment, by its pull request (module comment). */
export const PREVIEWS: Readonly<Record<string, string>> = { shop: "pr-412", billing: "pr-88" };

groupTweak(
  DeployService,
  "GetLiveView",
  (app, answer) => {
    const res = answer as GetDeployLiveViewResponse;
    const name = PREVIEWS[app.app]!;
    const staging = res.environments.find((env) => env.environment?.name === "staging");
    if (!staging?.environment || res.environments.some((env) => env.environment?.name === name)) return answer;
    const preview = clone(DeployLiveEnvironmentSchema, staging);
    Object.assign(preview.environment!, {
      id: `${app.prefix}env-${name}`,
      name,
      lifetime: DeployEnvironmentLifetime.PREVIEW,
      protected: false,
      namespace: `${app.app}-${name}`,
      expiresAt: timestampFromMs(demoNow() + 3 * DAY),
      sourceRef: `#${name.slice(3)}`,
      createdAt: timestampFromMs(demoNow() - 5 * HOUR),
    });
    if (preview.currentPromotion) preview.currentPromotion.environmentId = preview.environment!.id;
    res.environments.push(preview);
    return answer;
  },
  (app) => !!PREVIEWS[app.app],
);

export function overlays(_opts: { split: boolean }): FixturePack[] {
  return [];
}
