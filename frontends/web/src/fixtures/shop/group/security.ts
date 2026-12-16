// Copyright (c) 2026 Reliant Labs

/**
 * The group world's security story (fixtures/shop/groupWorld.ts): per-app
 * tweaks (multiApp.ts groupTweak, registered when this module loads) and
 * overlays for reads the multi-app scenario does not route (`overlays`).
 * Both worlds load it: one app (shop, all its services) and the split group.
 *
 *   advisory ids   an advisory is the scanner's (GHSA-…, CVE-…), the same in
 *                  every app it is found in: never minted with an app's id
 *                  prefix, so a group finds GHSA-4v7x-pqm2-hc8w in each app
 *                  that holds golang.org/x/net v0.35.0, as the server would;
 *   split world    each app's SBOMs are its own artifacts' (multiApp.ts
 *                  SPLIT_KEEP: shop api and the storefront, billing
 *                  inventory, search worker), its findings, counts, gate
 *                  verdicts and exemptions computed from them by the same
 *                  engine shop alone is answered with (Security/vulnDataset.ts).
 */

import { isMessage, type DescMessage, type Message } from "@bufbuild/protobuf";
import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";

import { VulnerabilityService } from "@/gen/controlplane/services/vulnerability/v1/vulnerability_pb";
import { vulnDatasetEngine, type VulnDataset } from "@/components/Forge/Security/vulnDataset";
import { vulnerabilityHandlers } from "@/components/Forge/Security/vulnService";

import { defineFixturePack, type FixturePack } from "../../transport";
import { withMessageRequests } from "../handlers/defaults";
import { withIdPrefix } from "../handlers/idPrefix";
import { shopVulnDataset } from "../model/security";
import { GROUP_APPS, groupTweak, SPLIT_KEEP, type GroupApp } from "../multiApp";
import { DEMO_ORG, demoNow } from "../shopStory";

/** `msg` with every advisory id (an advisory's `id`, any `advisory_id`) freed of `prefix`, in place, at any depth. */
function scannerIds(desc: DescMessage, msg: Message, prefix: string, depth = 0): void {
  if (depth > 8) return;
  const m = msg as unknown as Record<string, unknown>;
  const advisory = desc.typeName.endsWith(".VulnerabilityAdvisory");
  for (const field of desc.fields) {
    const value = m[field.localName];
    if (field.fieldKind === "scalar" && typeof value === "string" && value.startsWith(prefix) && (field.name === "advisory_id" || (advisory && field.name === "id"))) {
      m[field.localName] = value.slice(prefix.length);
    } else if (field.fieldKind === "message" && isMessage(value)) {
      scannerIds(field.message, value, prefix, depth + 1);
    } else if (field.fieldKind === "list" && field.listKind === "message" && Array.isArray(value)) {
      for (const item of value) if (isMessage(item)) scannerIds(field.message, item, prefix, depth + 1);
    }
  }
}

for (const method of VulnerabilityService.methods) {
  if (method.methodKind !== "unary") continue;
  groupTweak(VulnerabilityService, method.name, (app, answer) => (scannerIds(method.output, answer, app.prefix), answer));
}

/** shop's dataset cut to what `app` builds in the split world: its artifacts, and the findings and promotions of those. */
function splitDataset(app: GroupApp, now: number): VulnDataset {
  const keep = SPLIT_KEEP[app.app] ?? (() => true);
  const base = shopVulnDataset(now);
  return {
    ...base,
    releases: base.releases.map((release) => ({
      ...release,
      artifacts: release.artifacts.filter((artifact) => keep(artifact.artifactName)),
      findings: release.findings.map((finding) => ({ ...finding, artifactNames: finding.artifactNames.filter(keep) })).filter((finding) => finding.artifactNames.length > 0),
    })),
    envs: base.envs.map((env) => ({
      ...env,
      // A promotion of some artifacts only is the app's when one of them is.
      promotions: env.promotions.filter((p) => p.targets.length === 0 || p.targets.some(keep)).map((p) => ({ ...p, targets: p.targets.filter(keep) })),
    })),
  };
}

/** One app's VulnerabilityService in the split world: its own dataset, on the wire with its ids (idPrefix.ts) and scanner ids as they are. */
function appHandlers(app: GroupApp): MockHandlers {
  let engine: ReturnType<typeof vulnDatasetEngine> | null = null;
  const answers = () => (engine ??= vulnDatasetEngine(splitDataset(app, demoNow())));
  const handlers = withIdPrefix(
    vulnerabilityHandlers({
      getVulnerabilitySummary: (req) => answers().getVulnerabilitySummary(req),
      listVulnerabilities: (req) => answers().listVulnerabilities(req),
      getVulnerability: (req) => answers().getVulnerability(req),
      getReleaseVulnerabilities: (req) => answers().getReleaseVulnerabilities(req),
      getVulnerabilityPortfolio: () => {
        throw new Error("the group world answers no vulnerability portfolio");
      },
    }),
    [VulnerabilityService],
    app.prefix,
    new Set([app.app, DEMO_ORG])
  );
  return Object.fromEntries(
    Object.entries(handlers).map(([key, handle]) => {
      const method = VulnerabilityService.methods.find((m) => `${VulnerabilityService.typeName}/${m.name}` === key)!;
      return [
        key,
        async (req: unknown) => {
          const answer = (await (handle as (req: unknown) => unknown)(req)) as Message;
          if (isMessage(answer)) scannerIds(method.output, answer, app.prefix);
          return answer;
        },
      ];
    })
  ) as MockHandlers;
}

/** The split world's reads, each answered by the app its request names (shop's portfolio as the scenario answers it). */
function splitVulnerabilityService(): MockHandlers {
  const perApp = new Map(GROUP_APPS.map((app) => [app.app, appHandlers(app)]));
  const keys = [...new Set([...perApp.values()].flatMap((handlers) => Object.keys(handlers)))].filter((key) => !key.endsWith("/GetVulnerabilityPortfolio"));
  const handlers: MockHandlers = {};
  for (const key of keys) {
    handlers[key] = (req: unknown) => {
      const project = (req as { project?: string } | null)?.project ?? "";
      const own = perApp.get(project);
      if (!own) throw new Error(`no app ${project} in the group world`);
      return (own[key] as (req: unknown) => unknown)(req) as never;
    };
  }
  return withMessageRequests(handlers, [VulnerabilityService]);
}

export function overlays({ split }: { split: boolean }): FixturePack[] {
  if (!split) return [];
  return [defineFixturePack({ name: "group-world-security", scenario: splitVulnerabilityService() })];
}
