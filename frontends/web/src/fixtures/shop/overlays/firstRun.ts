// Copyright (c) 2026 Reliant Labs

/**
 * Alex on day one: past the wizard, nothing made yet (no project, app,
 * environment or chat), nobody else in the org, and the Setup Guide open as a
 * new account finds it. `computer`: whether one is connected.
 *
 * What the guide would detect is saved as done already, so the page has
 * nothing to heal and writes nothing back (overlays.ts setupGuide, the same).
 */

import { CatalogService } from "@/gen/reliant/v1/catalog_pb";
import { ChatService } from "@/gen/reliant/v1/chat_pb";
import { DaemonRegistryService } from "@/gen/reliant/v1/daemon_registry_pb";
import { HostedAppsState, ProjectService } from "@/gen/reliant/v1/project_pb";
import { SettingsService, type ListSettingsResponse } from "@/gen/reliant/v1/settings_pb";
import { DeployHoldKind, DeployHoldSchema } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { BillingService, HostedUsageRateSchema, HostingLaunchCreditSchema } from "@/gen/controlplane/services/billing/v1/billing_pb";
import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { DomainService } from "@/gen/controlplane/services/domain/v1/domain_pb";
import { OrganizationService, type ListMembersResponse } from "@/gen/controlplane/services/organization/v1/organization_pb";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { refining } from "../../overlay";
import { defineFixturePack, type FixturePack } from "../../transport";
import { accountScenarioHandlers } from "../handlers/account";
import { billingScenarioHandlers } from "../handlers/billing";
import { consoleScenarioHandlers } from "../handlers/console";
import { settingsHandlers } from "../handlers/reliant/settings";
import { serve } from "../handlers/serve";
import { demoNow, MINUTE } from "../shopStory";
import { APP_USER } from "../workspace";

const LIST_SETTINGS = `${SettingsService.typeName}/ListSettings`;
const LIST_MEMBERS = `${OrganizationService.typeName}/ListMembers`;

export function firstRunOverlay(computer: boolean): FixturePack {
  const done = computer ? ["connect-machine", "add-api-key"] : ["add-api-key"];
  const replace: Record<string, string> = {
    "onboarding.checklist.panel_state": "expanded",
    "onboarding.checklist.completed_items": JSON.stringify(done),
  };
  return defineFixturePack({
    name: computer ? "first-run-computer" : "first-run",
    scenario: {
      ...serve(ProjectService, {
        listProjects: () => ({ projects: [], total: 0 }),
        listProjectsWithApps: () => ({ projects: [], unlinkedApps: [], hostedAppsState: HostedAppsState.OK }),
        listProjectDaemons: () => ({ projectDaemons: [] }),
      }),
      ...serve(ChatService, { listChats: () => ({ chats: [] }) }),
      ...serve(DeployService, { listEnvironments: () => ({ environments: [] }) }),
      ...serve(DomainService, { listDomains: () => ({ domains: [] }) }),
      ...serve(SettingsService, {
        listSettings: async (req) => {
          const saved = (await settingsHandlers()[LIST_SETTINGS]!(req)) as ListSettingsResponse;
          const settings = saved.settings.map((s) => (s.key in replace ? { ...s, value: replace[s.key] } : s));
          return { settings, total: settings.length };
        },
      }),
      ...serve(OrganizationService, {
        listMembers: async (req) => {
          const roster = (await accountScenarioHandlers()[LIST_MEMBERS]!(req)) as ListMembersResponse;
          const members = roster.members.filter((m) => m.userId === APP_USER.id);
          return { members, nextPageToken: "", seats: { members: members.length, pendingInvitations: 0, limit: roster.seats?.limit ?? 0 } };
        },
      }),
      ...(computer ? {} : serve(DaemonRegistryService, { listDaemons: () => ({ daemons: [] }) })),
    },
  });
}

/** shop's prod deploy accepted and waiting for billing, which Alex may turn on. */
export const deployWaitingOverlay = (): FixturePack =>
  refining("deploy-waiting", DeployService.method.listEnvironments, consoleScenarioHandlers, (answer) => {
    for (const env of answer.environments) {
      if (env.name !== "prod" || env.project !== "shop") continue;
      env.holds = [
        create(DeployHoldSchema, {
          kind: DeployHoldKind.BILLING,
          reason: "this runs compute (3 workloads) and the organization has no Reliant Cloud billing",
          fix: "Turn on Reliant Cloud billing. Nothing needs to be re-run.",
          callerCanResolve: true,
          heldSince: timestampFromMs(demoNow() - 6 * MINUTE),
        }),
      ];
    }
  });

/** Reliant Cloud billing not turned on yet: the rates, the minimum and the launch credit an owner agrees to. */
export const hostingBillingOffOverlay = (): FixturePack =>
  refining("hosting-billing-off", BillingService.method.getCurrentUserUsageBilling, billingScenarioHandlers, (answer) => {
    answer.agreement = undefined;
    answer.minimumMonthlyCents = 500n;
    answer.includedUsageCents = 500n;
    answer.launchCredit = create(HostingLaunchCreditSchema, { offerCents: 1000n });
    answer.rates = [
      { resourceKind: "cpu_milli", displayName: "Hosted CPU", unit: "vCPU-hour", priceCents: "7.0" },
      { resourceKind: "mem_mib", displayName: "Hosted memory", unit: "GiB-hour", priceCents: "1.2" },
      { resourceKind: "storage_gib", displayName: "Hosted storage", unit: "GiB-hour", priceCents: "0.0342465753424658" },
      { resourceKind: "egress_gib", displayName: "Internet egress", unit: "GiB", priceCents: "15" },
    ].map((rate) => create(HostedUsageRateSchema, rate));
  });

/** No AI connected and no model to pick: the new chat's prompt to connect one. */
export const noAiOverlay = (): FixturePack =>
  defineFixturePack({
    name: "no-ai",
    scenario: {
      ...serve(SettingsService, { getProviderStatuses: () => ({ providers: [] }) }),
      ...serve(CatalogService, { listModels: () => ({ models: [], total: 0, tiers: [] }), listAvailableModels: () => ({ models: [] }) }),
    },
  });
