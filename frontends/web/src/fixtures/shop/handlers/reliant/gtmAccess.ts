// Copyright (c) 2026 Reliant Labs

/**
 * GtmService's fixture answers as the pack boots with them: who has access,
 * and which rpcs it answers. The sample itself (./gtm.ts and data/gtm*.ts, about
 * 60 kB gzipped) is a chunk of its own, loaded by the first rpc that needs it:
 * nothing public links GTM (the early-access overlay grants it), so a visitor
 * of the demo never downloads it, and the first paint never waits for it.
 */
import type { DescService } from "@bufbuild/protobuf";
import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";

import { GtmService } from "@/gen/reliant/v1/gtm_pb";

import { DEMO_ORG } from "../../shopStory";
import { serve } from "../serve";

/**
 * The GtmService rpcs the pack answers although its transport is read-only:
 * every one not declared NO_SIDE_EFFECTS (the writes, and GetAssetDownload,
 * which mints a short-lived URL on every call). Each is checked against the
 * proto.
 */
export const GTM_ANSWERS = [
  "reliant.v1.GtmService/CreateStrategy",
  "reliant.v1.GtmService/UpdateStrategy",
  // Channel reads seed defaults on the server; the fixture serves its seeded rows.
  "reliant.v1.GtmService/ListChannels",
  "reliant.v1.GtmService/GetChannel",
  "reliant.v1.GtmService/CreateChannel",
  "reliant.v1.GtmService/UpdateChannel",
  "reliant.v1.GtmService/CreateAssetUpload",
  "reliant.v1.GtmService/ConfirmAssetUpload",
  "reliant.v1.GtmService/DeleteAsset",
  "reliant.v1.GtmService/GetAssetDownload",
  "reliant.v1.GtmService/UseLibraryStrategy",
  "reliant.v1.GtmService/CreateIdea",
  "reliant.v1.GtmService/UpdateIdea",
  "reliant.v1.GtmService/SetIdeaStatus",
  "reliant.v1.GtmService/CreateCampaign",
  "reliant.v1.GtmService/UpdateCampaign",
  "reliant.v1.GtmService/CreateItem",
  "reliant.v1.GtmService/UpdateItem",
  "reliant.v1.GtmService/ResolveItemSend",
  "reliant.v1.GtmService/RecordItemPublication",
  "reliant.v1.GtmService/SaveGtmBlog",
  "reliant.v1.GtmService/PublishItemToBlog",
  "reliant.v1.GtmService/UnpublishItemFromBlog",
  "reliant.v1.GtmService/MarkItemEmailSent",
  "reliant.v1.GtmService/UpdatePositioning",
  "reliant.v1.GtmService/RestorePositioningRevision",
  "reliant.v1.GtmService/UpdateFirstPartySources",
  "reliant.v1.GtmService/UpsertClaim",
  "reliant.v1.GtmService/UpsertMetricSnapshot",
  "reliant.v1.GtmService/SetAutoRulesPaused",
  "reliant.v1.GtmService/SetAutoSendCaps",
  "reliant.v1.GtmService/CreateAutoRule",
  "reliant.v1.GtmService/UpdateAutoRule",
  "reliant.v1.GtmService/DeleteAutoRule",
  "reliant.v1.GtmService/AddSuppression",
  "reliant.v1.GtmService/RemoveSuppression",
  // The work ledger (gtm_prospects.proto): the sample world has none, so a reset finds no row.
  "reliant.v1.GtmService/ResetWorkAttempt",
  // Linked workflows (gtm_workflows.proto): the template reads seed, so they count as writes.
  "reliant.v1.GtmService/LinkCampaignWorkflow",
  "reliant.v1.GtmService/UnlinkCampaignWorkflow",
  "reliant.v1.GtmService/ListWorkflowTemplates",
  "reliant.v1.GtmService/GetWorkflowTemplate",
  "reliant.v1.GtmService/UpsertWorkflowTemplate",
  // Campaign template reads also seed defaults on the server.
  "reliant.v1.GtmService/ListCampaignTemplates",
  "reliant.v1.GtmService/UpsertCampaignTemplate",
  "reliant.v1.GtmService/ApplyCampaignTemplate",
  "reliant.v1.GtmService/UpdateCampaignStep",
  "reliant.v1.GtmService/ReorderCampaignSteps",
  "reliant.v1.GtmService/AddCampaignStep",
  "reliant.v1.GtmService/UpsertAccount",
  "reliant.v1.GtmService/UpsertContact",
  "reliant.v1.GtmService/DeleteContact",
  "reliant.v1.GtmService/AddContactsToCampaign",
  "reliant.v1.GtmService/SetCampaignContactStatus",
  "reliant.v1.GtmService/ImportContactsCSV",
  "reliant.v1.GtmService/UpdateStyleGuide",
  "reliant.v1.GtmService/CreateAngle",
  "reliant.v1.GtmService/UpdateAngle",
  "reliant.v1.GtmService/SetCampaignDefaultAngle",
  // Outcomes (gtm_outcomes.proto): a refresh stores what it reads, so it counts as a write.
  "reliant.v1.GtmService/GetItemThread",
  "reliant.v1.GtmService/DismissItemResponse",
  // CRM sync (gtm_crm.proto); ListCrmConnectors seeds an org's default connectors, so it counts as a write.
  "reliant.v1.GtmService/AckCrmSync",
  "reliant.v1.GtmService/RetryCrmSync",
  "reliant.v1.GtmService/ListCrmConnectors",
  "reliant.v1.GtmService/UpsertCrmConnector",
  "reliant.v1.GtmService/UpdateGtmSettings",
  // Signals (gtm_signals.proto).
  "reliant.v1.GtmService/UpsertSignalMonitor",
  "reliant.v1.GtmService/DeleteSignalMonitor",
  "reliant.v1.GtmService/UpdateSignal",
  "reliant.v1.GtmService/CreateSignal",
  // Share links (gtm_share.proto).
  "reliant.v1.GtmService/CreateShareLink",
  "reliant.v1.GtmService/ActivateShareLink",
  "reliant.v1.GtmService/RevokeShareLink",
  "reliant.v1.GtmService/UpdateShareLink",
  // The org switch (GtmService.SetGtmOrgEnabled): refused, the preview offers no switch.
  "reliant.v1.GtmService/SetGtmOrgEnabled",
  // Events (gtm_events.proto).
  "reliant.v1.GtmService/UpdateGtmEventPreferences",
  "reliant.v1.GtmService/UpsertEvent",
  "reliant.v1.GtmService/SetEventStatus",
  "reliant.v1.GtmService/DeleteEvent",
  "reliant.v1.GtmService/AddEventContacts",
  "reliant.v1.GtmService/RemoveEventContact",
  "reliant.v1.GtmService/UpsertEventSource",
  "reliant.v1.GtmService/DeleteEventSource",
  // Ads (gtm_ads.proto, ./gtmAds.ts).
  "reliant.v1.GtmService/SaveAdDraft",
  "reliant.v1.GtmService/CreateAdPaused",
  "reliant.v1.GtmService/ActivateAd",
  "reliant.v1.GtmService/PauseAd",
  "reliant.v1.GtmService/SetAdCaps",
] as const;

/** The services GTM_ANSWERS names, for the app pack's check of its answers (../../app.ts). */
export const GTM_SERVICES: readonly DescService[] = [GtmService];

/**
 * GetGtmAccess's answer: with `granted`, enabled for the shop user's org
 * alone (any other org is never allowlisted); without, enabled for none.
 */
export function gtmAccess(granted: boolean) {
  return (req: { orgId: string }) => ({ enabled: granted && req.orgId === DEMO_ORG });
}

/** Every GtmService answer: access at once, the rest from ./gtm.ts, loaded on the first call and kept (its writes are in memory). */
export function lazyGtmHandlers(): MockHandlers {
  let sample: Promise<MockHandlers> | undefined;
  const load = () => (sample ??= import("./gtm").then(({ gtmHandlers }) => gtmHandlers()));
  const lazy = Object.fromEntries(
    GtmService.methods.map((method) => {
      const key = `${GtmService.typeName}/${method.name}`;
      return [key, async (req: unknown) => (await load())[key](req)];
    }),
  );
  return { ...lazy, ...serve(GtmService, { getGtmAccess: gtmAccess(false) }) };
}
