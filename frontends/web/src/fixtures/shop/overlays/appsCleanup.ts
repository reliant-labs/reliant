// Copyright (c) 2026 Reliant Labs

/**
 * The `projects-apps-cleanup` overlays: Acme's Projects page shaped like an
 * org that deployed a lot and cleaned up little. On top of the catalog's
 * eight projects, its app-only rows are
 *
 *   16 live            status-page (the pack's) and 15 more, each with prod
 *   45 not deployed    no live environment: with the live ones in the "Apps
 *                      without a project" fold, after them
 *    2 scheduled       deleted, purged in 3 and 6 days: "Recently deleted"
 *
 * `projects-apps-cleanup` is Alex as the pack has them, an org admin (who
 * sees Recently deleted and can select every undeployed app to delete);
 * `projects-apps-cleanup-member` is the same org as an invited member.
 */

import { create } from "@bufbuild/protobuf";

import { ListMyOrganizationsResponseSchema, OrganizationService } from "@/gen/controlplane/services/organization/v1/organization_pb";
import { ListProjectsWithAppsResponseSchema, ProjectService } from "@/gen/reliant/v1/project_pb";

import { defineFixturePack, type FixturePack } from "../../transport";
import catalogJson from "../data/catalog.json?raw";
import { serve } from "../handlers/serve";
import { DATA_ANCHOR, packJson } from "../packJson";
import { DEMO_ORG } from "../shopStory";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;
/** An instant as data/*.json writes it: relative to DATA_ANCHOR, shifted onto the pack clock by packJson. */
const at = (offset: number) => new Date(DATA_ANCHOR + offset).toISOString();

const LIVE = ["checkout-api", "search", "notifications", "auth-gateway", "media-cdn", "pricing", "orders-worker", "reports", "admin-portal", "webhooks", "geo-lookup", "recs-engine", "audit-log", "help-center", "partner-api"];
const SCHEDULED = [
  { name: "legacy-storefront", purgeIn: 3 * DAY },
  { name: "promo-2025", purgeIn: 6 * DAY },
];
const KINDS = ["demo", "spike", "preview", "test", "sandbox"];
/** 45 apps once deployed (or never), with no live environment now. */
const UNDEPLOYED = Array.from({ length: 45 }, (_, i) => `${KINDS[i % KINDS.length]}-${String(i + 1).padStart(2, "0")}`);

const source = (name: string, ago: number) => [{ remote: `github.com/acme/${name}`, subpath: "", commit: "1a2b3c4", lastSeenAt: at(-ago) }];

function appsCleanupCatalog() {
  const catalog = JSON.parse(catalogJson) as { unlinkedApps: unknown[] };
  LIVE.forEach((name, i) => {
    const ago = (i + 1) * 9 * HOUR;
    catalog.unlinkedApps.push({ name, createdAt: at(-60 * DAY), environments: ["prod"], hasStaticSite: i % 4 === 0, warning: "", lastDeployedAt: at(-ago), sources: source(name, ago) });
  });
  UNDEPLOYED.forEach((name, i) => {
    catalog.unlinkedApps.push({ name, createdAt: at(-(20 + i) * DAY), environments: [], hasStaticSite: false, warning: "", sources: i % 3 === 0 ? [] : source(name, (20 + i) * DAY) });
  });
  for (const { name, purgeIn } of SCHEDULED) {
    catalog.unlinkedApps.push({ name, createdAt: at(-120 * DAY), environments: [], hasStaticSite: false, warning: "", sources: source(name, 30 * DAY), purgeAfter: at(purgeIn) });
  }
  return packJson(ListProjectsWithAppsResponseSchema, catalog);
}

function appsCleanup(name: string, role: "admin" | "member"): FixturePack {
  const member = serve(OrganizationService, {
    listMyOrganizations: () =>
      create(ListMyOrganizationsResponseSchema, {
        organizations: [{ id: DEMO_ORG, name: "Acme", slug: "acme", role: "member", isOwner: false, isDefault: true }],
        defaultOrgId: DEMO_ORG,
      }),
  });
  return defineFixturePack({
    name,
    scenario: { ...serve(ProjectService, { listProjectsWithApps: appsCleanupCatalog }), ...(role === "member" ? member : {}) },
  });
}

export const appsCleanupOverlay = () => appsCleanup("projects-apps-cleanup", "admin");
export const appsCleanupMemberOverlay = () => appsCleanup("projects-apps-cleanup-member", "member");
