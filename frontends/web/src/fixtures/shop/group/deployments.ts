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
 *   bundles   each app's workloads are declared in its own repository
 *             (github.com/acme/<app>, as the catalog says), so a workload's
 *             Scale links to its own app's code.
 */

import { clone } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { DeployEnvironmentLifetime, DeployLiveEnvironmentSchema } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { DeployService, type GetDeployLiveViewResponse } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { ObservabilityService } from "@/gen/controlplane/services/observability/v1/observability_pb";

import type { FixturePack } from "../../transport";
import { groupTweak } from "../multiApp";
import { DAY, DEMO_REPO, demoNow, HOUR } from "../shopStory";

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

/** `value` with every `sourceRepo` naming shop's repository renamed to `repo`, in place, at any depth. */
function ownRepo(value: unknown, repo: string, depth = 0): void {
  if (depth > 10 || value === null || typeof value !== "object") return;
  if (Array.isArray(value)) {
    for (const item of value) ownRepo(item, repo, depth + 1);
    return;
  }
  const record = value as Record<string, unknown>;
  for (const [field, inner] of Object.entries(record)) {
    if (field === "sourceRepo" && inner === DEMO_REPO) record[field] = repo;
    else ownRepo(inner, repo, depth + 1);
  }
}

// Each app's bundle is declared in its own repository (groupWorld.ts: github.com/acme/<app>), not shop's.
for (const method of ["ListWorkloads", "GetWorkload"]) {
  groupTweak(
    ObservabilityService,
    method,
    (app, answer) => {
      ownRepo(answer, `github.com/acme/${app.app}`);
      return answer;
    },
    (app) => app.app !== "shop",
  );
}

export function overlays(_opts: { split: boolean }): FixturePack[] {
  return [];
}
