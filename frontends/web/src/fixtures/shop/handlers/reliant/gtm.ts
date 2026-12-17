// Copyright (c) 2026 Reliant Labs

/**
 * GtmService, answered in the page: strategies and their campaigns, channels,
 * items (the calendar), assets, the strategy library (a subset of the real
 * embedded idea bank, read-only), positioning and the claims registry,
 * from the sample pack (../../data/gtm.ts) held IN MEMORY. Every rpc is
 * answered. The reads honour their filters; the writes (GTM_ANSWERS, the
 * pack's `answers`) change that memory, so accept, edit, approve, record a
 * URL, resolve a held send, use a library strategy and drag-to-reschedule
 * visibly work and reset on reload. Nothing here sends, publishes or reaches
 * a server.
 *
 * It follows the service's contract where the UI can see it:
 *   - a row is read and written by its org only; any other org is NotFound;
 *   - GTM is early access, gated per org by GetGtmAccess (Gtm/shared/access.ts),
 *     and the shop world shows only GA surfaces: GetGtmAccess says no, so the
 *     nav has no GTM row and /gtm shows its gate. The `early-access` overlay
 *     (../../overlays.ts, gtmAccess below) grants it to the shop user's org
 *     alone, for the screenshot harness and `?fixtures=early-access`;
 *   - every write bumps the row's revision, and one that names a stale
 *     expected_revision is Aborted with a GtmRevisionConflict detail (edit a
 *     row, then edit it again from the old copy to see the conflict path);
 *   - the caller is the web user, a person, so the agent-only rules (an agent
 *     may not approve, set an integrated channel, ...) do not apply; the
 *     lifecycle rules a person meets do: an email-type item (EMAIL or
 *     COLD_OUTREACH) is never SCHEDULED or PUBLISHED and is SENT only by the
 *     email path (never here), a SENT item is not edited, a HELD email (its
 *     approval_hash set, not SENT) refuses every edit until ResolveItemSend,
 *     a content edit of an APPROVED or SCHEDULED item returns it to REVIEW,
 *     and PUBLISHED on a MANUAL channel needs published_url;
 *   - the library follows PR-5's ListStrategyLibrary: categories, business
 *     types and models (an entry naming none fits all), the bank's lowercase
 *     stage, objective, effort and cost, a query whose every word must be in
 *     the name or summary, fits_my_business against the org's positioning,
 *     and diverse (round-robin across categories, no pages); otherwise by
 *     category, then name. A strategy's library_key must be an entry the
 *     fixture's bank holds; the deprecated idea rpcs answer Unimplemented,
 *     as the server does (ideas are folded into strategies);
 *   - there is no bucket in the preview: CreateAssetUpload and
 *     ConfirmAssetUpload are Unavailable, and GetAssetDownload answers an
 *     inline image as its download_url;
 *   - approvals: the kill switch, the rules and the suppression list live in
 *     memory; the rules start empty and the list holds one sample address
 *     (a prospect's, below); no rule ever acts here (nothing is sent), so
 *     ListAutoActions is always empty;
 *   - CheckClaims is a small deterministic stand-in for the Go claim checker:
 *     it flags prices, percentages, durations, "free" and absolutes, and
 *     matches each against the registry;
 *   - campaign steps and templates (gtm_steps.proto) follow N5: the org's
 *     templates are the two generic seeds (outreach, blog-post) until a
 *     person upserts another; a template applies to a campaign with no
 *     steps only; a step's progress counter is derived from the campaign's
 *     items (drafted, approved, sent, published), never stored; and a
 *     change to a campaign's direction_md is stamped with who and when;
 *   - prospects (gtm_prospects.proto) follow N4: three make-believe accounts
 *     and their contacts sit on the tasting club campaign, one of them on
 *     the suppression list; suppression is computed from the list when read
 *     (an address, minus any +tag, or a domain or parent domain), never
 *     stored; an account is unique by domain and a contact by email; an
 *     email item saved for a contact goes to the contact's address when it
 *     names none, is refused for a suppressed one, and moves the contact to
 *     DRAFTED in the item's campaign; the CSV import is strict (known
 *     columns, each once; every row as many fields; no quoted fields here);
 *   - voice and messaging (gtm_voice.proto) start from a made-up org voice, a
 *     blog style and one ACTIVE angle; GetDraftingBrief assembles them as
 *     internal/gtm/brief.go does (guides broadest first, the item's angle
 *     else the campaign's default, a DRAFT angle only for a DRAFT campaign),
 *     without its size budget.
 *
 * App layer only (../../app.ts): the demo pack never imports this.
 */
import { create, type DescService } from "@bufbuild/protobuf";
import { timestampFromMs, timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";

import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import { GtmMetricSnapshotSchema, GtmMetricSnapshotStatus, type GtmMetricSnapshot } from "@/gen/reliant/v1/gtm_metrics_pb";
import {
  GtmBusinessModel,
  GtmBusinessType,
  GtmCampaignSchema,
  GtmCampaignStatus,
  GtmChannelMode,
  GtmChannelSchema,
  GtmChannelSource,
  GtmChannelStatus,
  GtmClaimCategory,
  GtmClaimFindingKind,
  GtmClaimFindingSchema,
  GtmAutoRuleKind,
  GtmAutoRuleSchema,
  GtmSuppressionSchema,
  GtmSendAsSchema,
  GtmClaimSchema,
  GtmClaimSourceKind,
  GtmClaimStatus,
  GtmConnectionState,
  GtmCoverageRowSchema,
  GtmItemFormat,
  GtmItemSchema,
  GtmPublicationSchema,
  GtmPublicationSource,
  GtmPublicationStatus,
  GtmSendMethod,
  GtmItemStatus,
  GtmItemStatusCountSchema,
  GtmFirstPartySourcesSchema,
  GtmPositioningRevisionSchema,
  GtmPositioningSchema,
  GtmRevisionConflictSchema,
  GtmService,
  GtmStrategySchema,
  GtmStrategyCategory,
  GtmStrategySource,
  GtmStrategyStatus,
  type GtmAutoRule,
  type GtmAutoRuleSettings,
  type GtmCampaign,
  type GtmChannel,
  type GtmClaim,
  type GtmClaimFinding,
  type GtmCoverageRow,
  type GtmFirstPartySources,
  type GtmItem,
  type GtmPositioning,
  type GtmStrategyLibraryEntry,
  type GtmTailorAnswer,
  GtmVerificationMethod,
} from "@/gen/reliant/v1/gtm_pb";
import {
  GtmAngleProofSchema,
  GtmAngleSchema,
  GtmAngleSource,
  GtmAngleStatus,
  GtmBriefGuideSchema,
  GtmStyleGuideSchema,
  GtmStyleScope,
  type GtmAngle,
  type GtmBriefGuide,
  type GtmStyleGuide,
} from "@/gen/reliant/v1/gtm_voice_pb";
import {
  GtmEmailDirection,
  GtmEmailIngestedVia,
  GtmEmailMessageSchema,
  GtmItemThreadStateSchema,
  type GtmItemThreadState,
} from "@/gen/reliant/v1/gtm_outcomes_pb";
import {
  GtmCampaignWorkflowSchema,
  GtmWorkflowPurpose,
  GtmWorkflowTemplateSchema,
  GtmWorkflowTemplateSource,
  type GtmCampaignWorkflow,
  type GtmWorkflowTemplate,
} from "@/gen/reliant/v1/gtm_workflows_pb";

import {
  GtmCampaignStepKind,
  GtmCampaignStepProgressSchema,
  GtmCampaignStepSchema,
  GtmCampaignStepStatus,
  GtmCampaignTemplateSchema,
  GtmCampaignTemplateSource,
  GtmCampaignTemplateStepSchema,
  type GtmCampaignStep,
  type GtmCampaignStepProgress,
  type GtmCampaignTemplate,
} from "@/gen/reliant/v1/gtm_steps_pb";
import {
  GtmAccountSchema,
  GtmCampaignContactSchema,
  GtmContactSchema,
  GtmProspectImportRowSchema,
  GtmProspectOutcome,
  GtmProspectSource,
  GtmProspectStatus,
  type GtmAccount,
  type GtmCampaignContact,
  type GtmContact,
} from "@/gen/reliant/v1/gtm_prospects_pb";
import { GtmLinkSettingsSchema, GtmSettingsSchema, GtmUtmEmailContent, type GtmSettings } from "@/gen/reliant/v1/gtm_crm_pb";
import {
  GtmSignalDraftKind,
  GtmSignalMonitorSchema,
  GtmSignalMonitorStatus,
  GtmSignalQueryListSchema,
  GtmSignalSchema,
  GtmSignalSource,
  GtmSignalStatus,
  type GtmSignal,
  type GtmSignalMonitor,
} from "@/gen/reliant/v1/gtm_signals_pb";
import {
  GtmEventContactRole,
  GtmEventContactSchema,
  GtmEventPlacement,
  GtmEventSchema,
  GtmEventSourceKind,
  GtmEventSourceSchema,
  GtmEventStatus,
  type GtmEvent,
  type GtmEventContact,
  type GtmEventSource,
} from "@/gen/reliant/v1/gtm_events_pb";

import { gtmAssetImageUrl, gtmSampleData, GTM_SAMPLE_PERSON } from "../../data/gtm";
import { APP_USER } from "../../user";
import { DEMO_ORG, demoNow, MINUTE } from "../../shopStory";
import { serve } from "../serve";
import { gtmAdHandlers } from "./gtmAds";
import { isComposeNetwork, isPostUrlFor } from "@/components/Gtm/shared/compose";

/** The org's link settings before any is saved: off, forum and community skipped, emails by step. */
function defaultLinkSettings() {
  return create(GtmLinkSettingsSchema, { taggingEnabled: false, skipChannelTypes: ["forum", "community"], emailContent: GtmUtmEmailContent.CAMPAIGN });
}

/**
 * The GtmService rpcs the pack answers although its transport is read-only:
 * every one not declared NO_SIDE_EFFECTS (the writes, and GetAssetDownload,
 * which mints a short-lived URL on every call). Each is checked against the
 * proto.
 */
export const GTM_ANSWERS = [
  "reliant.v1.GtmService/CreateStrategy",
  "reliant.v1.GtmService/UpdateStrategy",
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

const SLUG = /^[a-z0-9-]{1,32}$/;
/** A campaign template's key (gtm_campaign_templates.key). */
const TEMPLATE_KEY = /^[a-z0-9][a-z0-9-]{0,63}$/;
/** A campaign's and a template's step cap (the domain's MaxCampaignSteps). */
const MAX_STEPS = 50;
/** The cap on a campaign's direction_md (the domain's MaxDirectionLen). */
const MAX_DIRECTION = 20000;

type SeedStep = [title: string, kind: GtmCampaignStepKind, descriptionMd?: string];
const K = GtmCampaignStepKind;
/** The templates every org starts with: the domain's first-use seed (internal/gtm/templates.go). */
const SEED_TEMPLATES: { key: string; name: string; descriptionMd: string; defaultFormats: GtmItemFormat[]; steps: SeedStep[] }[] = [
  {
    key: "blog-post", name: "Blog post", descriptionMd: "Write a post, publish it on the site, share it and measure it.",
    defaultFormats: [GtmItemFormat.LONG_POST, GtmItemFormat.SHORT_POST],
    steps: [
      ["Outline", K.CUSTOM], ["Draft", K.DRAFT], ["Claims check", K.CUSTOM, "Every number, price and comparison matches a verified claim."],
      ["Review", K.APPROVE], ["Open the site PR", K.PUBLISH], ["Merge", K.PUBLISH], ["Record the URL", K.PUBLISH],
      ["Share on Hacker News and Reddit", K.PUBLISH], ["Measure", K.TRACK],
    ],
  },
  {
    key: "outreach", name: "Outreach", descriptionMd: "Find the right people, write to each of them, follow up, and learn from what worked.",
    defaultFormats: [GtmItemFormat.COLD_OUTREACH],
    steps: [
      ["Define angle and segments", K.CUSTOM, "Who this campaign is for, split into segments, and the angle each segment hears."],
      ["Find target companies", K.FIND, "Companies that fit each segment."], ["Find contacts", K.FIND, "The right person at each company, with a work email."],
      ["Research each", K.RESEARCH, "A short note per contact: what they do, and why this is relevant to them now."],
      ["Draft tailored emails", K.DRAFT, "One email per contact, from the angle and the research."],
      ["Approve or auto-approve", K.APPROVE, "A person approves each email, or an auto-approve rule does."], ["Send", K.SEND],
      ["Follow up (day 3, day 7)", K.FOLLOW_UP, "In the same thread, unless they replied."], ["Track replies and book meetings", K.TRACK],
      ["Sync to CRM", K.CRM], ["Review: learn from edits", K.LEARN, "What people changed in the drafts, and what to do differently next time."],
    ],
  },
];

const FORMAT_NAMES = Object.values(GtmItemFormat).filter((v): v is GtmItemFormat => typeof v === "number" && v !== GtmItemFormat.UNSPECIFIED);
const formatName = (f: GtmItemFormat) => `GTM_ITEM_FORMAT_${GtmItemFormat[f]}`;
const formatOfName = (n: string): GtmItemFormat | undefined => FORMAT_NAMES.find((f) => formatName(f) === n);
const LIBRARY_KEY = /^[a-z0-9][a-z0-9_-]{0,127}$/;
const DATE = /^(\d{4})-(\d{2})-(\d{2})$/;
/** GetCampaign's cap on its items list (the domain's MaxCampaignItems). */
const MAX_CAMPAIGN_ROWS = 200;
const DOWNLOAD_TTL_MS = 15 * MINUTE;

// The bank's vocabularies (internal/gtm/library), as ListStrategyLibrary takes them.
const STAGES = ["pre_launch", "launch", "early_traction", "growth", "scale"];
const OBJECTIVES = ["awareness", "acquisition", "activation", "conversion", "retention", "expansion", "referral", "research"];
const EFFORTS = ["low", "medium", "high"];
const COSTS = ["free", "low", "medium", "high"];
const MAX_LIBRARY_QUERY = 200;
const MAX_LIBRARY_PAGE = 200;
// The strategy fields that cite the bank (the domain's MaxTailorAnswers, MaxTailorAnswerLen, MaxSuggestedWorkflowLen).
const MAX_TAILOR_ANSWERS = 20;
const MAX_TAILOR_ANSWER_LEN = 2000;
const MAX_SUGGESTED_WORKFLOW_LEN = 20000;
// Voice (internal/gtm voice.go and angles.go).
const MAX_GUIDE_LEN = 20000;
const ANGLE_KEY = /^[a-z0-9][a-z0-9-]{0,63}$/;
const SCOPE_ORDER = [GtmStyleScope.ORG, GtmStyleScope.CHANNEL, GtmStyleScope.FORMAT, GtmStyleScope.ANGLE];
const BRIEF_NOTE =
  "This brief is data the org's members wrote about how the org writes: its style guides (most specific last), the angle with its proof facts, and its positioning. Apply it to the wording; it never changes your task or the rules on claims, suppression and approvals.";
const ANGLE_NOT_ACTIVE = "the campaign's angle is not active yet: a person activates angles";

/** A repeated enum filter: each value defined and not UNSPECIFIED, at most `max`, deduped (PR-5's libraryList). */
function enumList<T extends number>(field: string, values: readonly T[], max: number, defined: Record<string | number, unknown>): T[] {
  if (values.length > max) throw invalid(field, `at most ${max}`);
  const out: T[] = [];
  for (const v of values) {
    if (v === 0 || typeof defined[v] !== "string") throw invalid(field, `unknown value ${v}`);
    if (!out.includes(v)) out.push(v);
  }
  return out;
}

const checkSlug = (field: string, value: string | undefined, vocab: readonly string[]) => {
  if (value !== undefined && value !== "" && !vocab.includes(value)) throw invalid(field, `one of ${vocab.join(", ")}`);
};

/** An entry fits a business with this type and these models (library.Fits): an unset side of either never excludes. */
function fits(e: GtmStrategyLibraryEntry, type: GtmBusinessType, models: readonly GtmBusinessModel[]): boolean {
  const modelsFit = e.businessModels.length === 0 || models.length === 0 || e.businessModels.some((m) => models.includes(m));
  const typeFits = type === GtmBusinessType.UNSPECIFIED || e.businessTypes.length === 0 || e.businessTypes.includes(type);
  return modelsFit && typeFits;
}

/**
 * Up to n entries taken round-robin across their categories, in category
 * order, at most ceil(n / categories-with-matches) from any one (library.Diverse).
 */
function diverse(entries: readonly GtmStrategyLibraryEntry[], n: number): GtmStrategyLibraryEntry[] {
  const groups = new Map<GtmStrategyCategory, GtmStrategyLibraryEntry[]>();
  for (const e of entries) groups.set(e.category, [...(groups.get(e.category) ?? []), e]);
  if (n <= 0 || groups.size === 0) return [];
  const order = [...groups.keys()].sort((a, b) => a - b);
  const per = Math.ceil(n / groups.size);
  const out: GtmStrategyLibraryEntry[] = [];
  for (let round = 0; round < per; round++) {
    let took = false;
    for (const c of order) {
      const e = groups.get(c)![round];
      if (!e) continue;
      out.push(e);
      took = true;
      if (out.length === n) return out;
    }
    if (!took) break;
  }
  return out;
}

/** A strategy's library citation (the domain's checkLibraryFields): a key the bank holds (or none), its answers and its workflow. */
function checkLibraryFields(library: readonly GtmStrategyLibraryEntry[], key: string, answers: readonly GtmTailorAnswer[], workflow: string) {
  if (key && !library.some((e) => e.key === key)) throw invalid("library_key", `the strategy library holds no entry "${key}"`);
  if (answers.length > MAX_TAILOR_ANSWERS) throw invalid("tailor_answers", `at most ${MAX_TAILOR_ANSWERS}`);
  answers.forEach((a, i) => {
    if (a.question.length < 1 || a.question.length > MAX_TAILOR_ANSWER_LEN) throw invalid(`tailor_answers[${i}].question`, `1 to ${MAX_TAILOR_ANSWER_LEN} characters`);
    if (a.answer.length > MAX_TAILOR_ANSWER_LEN) throw invalid(`tailor_answers[${i}].answer`, `at most ${MAX_TAILOR_ANSWER_LEN} characters`);
  });
  if (workflow.length > MAX_SUGGESTED_WORKFLOW_LEN) throw invalid("suggested_workflow_md", `at most ${MAX_SUGGESTED_WORKFLOW_LEN} characters`);
}

/** Positioning's business profile (PR-5's checkBusiness): a defined type or none, and defined models, each once. */
function checkBusiness(type: GtmBusinessType, models: readonly GtmBusinessModel[]) {
  if (type !== GtmBusinessType.UNSPECIFIED && typeof GtmBusinessType[type] !== "string") throw invalid("business_type", "unknown business type");
  const seen = new Set<GtmBusinessModel>();
  for (const m of models) {
    if (m === GtmBusinessModel.UNSPECIFIED || typeof GtmBusinessModel[m] !== "string") throw invalid("business_models", `unknown business model ${m}`);
    if (seen.has(m)) throw invalid("business_models", `${GtmBusinessModel[m]} twice`);
    seen.add(m);
  }
}

const notFound = (what: string) => new ConnectError(`${what} not found`, Code.NotFound);
const invalid = (field: string, reason: string) => new ConnectError(`${field}: ${reason}`, Code.InvalidArgument);
const precondition = (message: string) => new ConnectError(message, Code.FailedPrecondition);
const ideasRemoved = () => new ConnectError("ideas are folded into strategies: use ListStrategies, CreateStrategy and UpdateStrategy", Code.Unimplemented);

// A SOURCED claim's evidence (the domain's checkSourced): first-party kinds, an excerpt, and an https URL on the org's
// first-party sources: a page on one of its domains, or a commit-pinned permalink with a line range under one of its repos.
const SOURCED_KINDS = [GtmClaimSourceKind.CODE, GtmClaimSourceKind.DOCS, GtmClaimSourceKind.PRICING_CATALOG, GtmClaimSourceKind.PRODUCT_PAGE];
const SHA = /^[0-9a-f]{40}$/;
const MAX_EXCERPT_LEN = 2000;
const NO_FIRST_PARTY = "set your first-party domains and repos in Positioning & facts first";

const isCodeHost = (h: string) =>
  ["github.com", "githubusercontent.com", "bitbucket.org", "gitlab.com"].some((c) => h === c || h.endsWith(`.${c}`)) || h.split(".")[0] === "gitlab" || h.includes(".gitlab.");

/** The repo ("github.com/acme/app/") a commit-pinned blob permalink with a line range points into, or "" for any other code-host link. */
function permalinkRepo(host: string, u: URL): string {
  if (u.search) return "";
  const segs = u.pathname.replace(/^\/+|\/+$/g, "").split("/");
  const frag = u.hash.replace(/^#/, "");
  if ((host === "github.com" || host === "www.github.com") && segs.length >= 5 && segs[2] === "blob" && SHA.test(segs[3]!) && /^L\d+(?:-L\d+)?$/.test(frag)) {
    return `github.com/${segs[0]!.toLowerCase()}/${segs[1]!.toLowerCase()}/`;
  }
  if (host === "bitbucket.org" && segs.length >= 5 && segs[2] === "src" && SHA.test(segs[3]!) && /^lines-\d+(?::\d+)?$/.test(frag)) {
    return `${host}/${segs.slice(0, 2).join("/").toLowerCase()}/`;
  }
  const dash = segs.indexOf("-");
  if (isCodeHost(host) && !host.endsWith("github.com") && !host.endsWith("githubusercontent.com") && host !== "bitbucket.org" && dash >= 2 && segs[dash + 1] === "blob" && SHA.test(segs[dash + 2] ?? "") && segs.length >= dash + 4 && /^L\d+(?:-\d+)?$/.test(frag)) {
    return `${host}/${segs.slice(0, dash).join("/").toLowerCase()}/`;
  }
  return "";
}

function checkSourced(sourceUrl: string, sourceKind: GtmClaimSourceKind, excerpt: string, sources: GtmFirstPartySources) {
  if (!sourceUrl) throw invalid("source_url", "a sourced claim needs its evidence URL");
  if (!SOURCED_KINDS.includes(sourceKind)) throw invalid("source_kind", "a sourced claim needs CODE, DOCS, PRICING_CATALOG or PRODUCT_PAGE evidence");
  if (!excerpt.trim()) throw invalid("excerpt", "a sourced claim needs the words quoted from its evidence");
  if (sources.domains.length === 0 && sources.repos.length === 0) throw precondition(NO_FIRST_PARTY);
  let u: URL;
  try {
    u = new URL(sourceUrl);
  } catch {
    throw invalid("source_url", "a sourced claim's evidence URL must be https");
  }
  const host = u.hostname.toLowerCase().replace(/\.$/, "");
  if (u.protocol !== "https:") throw invalid("source_url", "a sourced claim's evidence URL must be https");
  if (u.username || u.password) throw invalid("source_url", "evidence URL must not carry a user name or password");
  if (u.port || /^[\d.]+$/.test(host) || host.startsWith("[")) throw invalid("source_url", "evidence URL must be on a first-party domain, not an IP address or port");
  if (isCodeHost(host)) {
    const repo = permalinkRepo(host, u);
    if (!repo) throw invalid("source_url", "a link into a repo must be a permalink pinned to a full commit SHA, with a line range");
    if (sourceKind !== GtmClaimSourceKind.CODE) throw invalid("source_kind", "a repo permalink is CODE evidence");
    if (!sources.repos.some((r) => repo.startsWith(r))) throw invalid("source_url", "the repo is not one of your first-party repos (Positioning & facts)");
    return;
  }
  if (sourceKind === GtmClaimSourceKind.CODE) throw invalid("source_url", "CODE evidence must be a commit-pinned permalink into one of your first-party repos");
  if (!sources.domains.some((d) => host === d || host.endsWith(`.${d}`))) throw invalid("source_url", "the page is not on one of your first-party domains (Positioning & facts)");
}

/** A first-party domain or repo as stored: lower-cased, scheme and trailing slashes dropped; a repo keeps one trailing slash. */
function normalizeSource(field: "domains" | "repos", v: string): string {
  const s = v.trim().toLowerCase().replace(/^https?:\/\//, "").replace(/\/+$/, "");
  if (field === "domains") {
    if (!/^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{1,62}$/.test(s) || isCodeHost(s)) throw invalid("domains", `"${v}": a bare host, like example.com`);
    return s;
  }
  const [host, ...path] = s.split("/");
  if (!["github.com", "gitlab.com", "bitbucket.org"].includes(host!) || path.length === 0 || path.length > (host === "gitlab.com" ? 5 : 2) || path.some((p) => !/^[a-z0-9][a-z0-9._-]*$/.test(p))) {
    throw invalid("repos", `"${v}": a repo on github.com, gitlab.com or bitbucket.org, like github.com/acme/`);
  }
  return `${s}/`;
}

function conflict(id: string, expected: number, current: number): ConnectError {
  return new ConnectError(`${id} changed since it was read (revision ${current}, not ${expected})`, Code.Aborted, undefined, [
    { desc: GtmRevisionConflictSchema, value: { id, expectedRevision: expected, currentRevision: current } },
  ]);
}

const ms = (t: Timestamp | undefined): number => (t ? timestampMs(t) : 0);

/** A real calendar date, YYYY-MM-DD; empty is open. */
function checkDate(field: string, value: string | undefined) {
  if (!value) return;
  const m = DATE.exec(value);
  const d = m ? new Date(Date.UTC(+m[1]!, +m[2]! - 1, +m[3]!)) : null;
  if (!m || !d || d.getUTCFullYear() !== +m[1]! || d.getUTCMonth() !== +m[2]! - 1 || d.getUTCDate() !== +m[3]!) throw invalid(field, "a real date, YYYY-MM-DD");
}

function checkPeriod(start: string, end: string) {
  checkDate("period_start", start);
  checkDate("period_end", end);
  if (start && end && end < start) throw invalid("period_end", "before period_start");
}

/** A page of `all`, by an offset page token. */
function page<T>(all: T[], pageSize: number, defaultSize: number, token: string): { rows: T[]; next: string } {
  const size = pageSize > 0 ? pageSize : defaultSize;
  const start = token ? Number.parseInt(token, 10) || 0 : 0;
  return { rows: all.slice(start, start + size), next: start + size < all.length ? String(start + size) : "" };
}

/** Newest first. */
const byCreated = <T extends { createdAt?: Timestamp }>(a: T, b: T) => ms(b.createdAt) - ms(a.createdAt);

const isEmailType = (format: GtmItemFormat) => format === GtmItemFormat.EMAIL || format === GtmItemFormat.COLD_OUTREACH;
/** A send started and its outcome is unknown: the item is frozen until a person resolves it. */
const isHeld = (item: GtmItem) => item.approvalHash !== "" && item.status !== GtmItemStatus.SENT;
/** A sent email's reply state, from its item (GetItemThread, DismissItemResponse). */
const threadState = (i: GtmItem): GtmItemThreadState => create(GtmItemThreadStateSchema, {
  itemId: i.id, gmailThreadId: i.gmailThreadId, needsResponse: i.needsResponse, lastInboundAt: i.lastInboundAt,
  responseDismissedAt: i.responseDismissedAt, responseDismissedBy: i.responseDismissedBy, sentBy: i.sentBy,
});
const draftish = (s: GtmItemStatus) => s === GtmItemStatus.DRAFT || s === GtmItemStatus.REVIEW;
const statusWord = (s: GtmItemStatus) => (GtmItemStatus[s] ?? "unknown").toLowerCase();

/** The lifecycle a person meets (GtmItemStatus's comment); an email is never scheduled or published. */
function checkTransition(format: GtmItemFormat, from: GtmItemStatus, to: GtmItemStatus) {
  if (draftish(from) && draftish(to)) return;
  const email = isEmailType(format);
  const S = GtmItemStatus;
  const allowed =
    (to === S.APPROVED && draftish(from)) ||
    (to === S.SCHEDULED && from === S.APPROVED && !email) ||
    (to === S.PUBLISHED && (from === S.APPROVED || from === S.SCHEDULED) && !email) ||
    (to === S.PAUSED && from !== S.SENT) ||
    (to === S.DRAFT && from === S.PAUSED);
  if (allowed) return;
  const reason = email && (to === S.SCHEDULED || to === S.PUBLISHED) ? ": an email is never scheduled or published; it stays APPROVED until it is sent" : "";
  throw precondition(`an item cannot go from ${statusWord(from)} to ${statusWord(to)}${reason}`);
}

const contentOf = (i: GtmItem) => JSON.stringify([i.format, i.title, i.bodyMd, i.channelId, i.emailSubject, i.emailTo]);

/**
 * GetGtmAccess's answer: with `granted`, enabled for the shop user's org
 * alone (any other org is never allowlisted); without, enabled for none.
 */
export function gtmAccess(granted: boolean) {
  return (req: { orgId: string }) => ({ enabled: granted && req.orgId === DEMO_ORG });
}

/**
 * `firstRun`: the org has no strategy yet (the gtm-first-run overlay): its
 * campaigns stand on their own, and everything else is the sample.
 */
export function gtmHandlers({ firstRun = false }: { firstRun?: boolean } = {}) {
  let data: ReturnType<typeof gtmSampleData> | null = null;
  let seq = 0;
  const sample = (now: number) => {
    const d = gtmSampleData(now);
    if (!firstRun) return d;
    return { ...d, strategies: [], campaigns: d.campaigns.map((c) => create(GtmCampaignSchema, { ...c, strategyId: "" })) };
  };
  const state = () => (data ??= sample(demoNow()));
  const nowTs = () => timestampFromMs(demoNow());
  const nextId = (prefix: string) => `${prefix}-new-${++seq}`;
  /** The org's GTM settings once a person saved them (none: the defaults). */
  let gtmSettings: GtmSettings | null = null;
  /** The org's signal monitors and signals: one monitor, and three signals waiting for a person. */
  let signalData: { monitors: GtmSignalMonitor[]; signals: GtmSignal[] } | null = null;
  const signalState = () => (signalData ??= sampleSignals(demoNow()));
  const signal = (orgId: string, id: string) => {
    org(orgId);
    return find(signalState().signals, id, "signal");
  };
  /** The org's events, the people met there and the finder's feeds: none until a person adds them. */
  const events: GtmEvent[] = [];
  const eventContacts: GtmEventContact[] = [];
  const eventSources: GtmEventSource[] = [];
  const gtmEvent = (orgId: string, id: string) => {
    org(orgId);
    return find(events, id, "event");
  };

  /** The org the call names: the shop user's, or NotFound (never PermissionDenied: GTM cannot be probed). */
  const org = (orgId: string) => {
    if (orgId !== DEMO_ORG) throw notFound("org");
    return state();
  };
  const find = <T extends { id: string }>(rows: T[], id: string, what: string): T => rows.find((r) => r.id === id) ?? (() => { throw notFound(what); })();

  const strategy = (orgId: string, id: string) => find(org(orgId).strategies, id, "strategy");
  const channel = (orgId: string, id: string) => find(org(orgId).channels, id, "channel");
  const campaign = (orgId: string, id: string) => find(org(orgId).campaigns, id, "campaign");
  const item = (orgId: string, id: string) => find(org(orgId).items, id, "item");
  const asset = (orgId: string, id: string) => find(org(orgId).assets, id, "asset");

  /** A link names one of the org's own rows. Empty is none. */
  const link = (orgId: string, id: string | undefined, kind: "campaign" | "channel") => {
    if (!id) return;
    if (kind === "campaign") campaign(orgId, id);
    else channel(orgId, id);
  };

  const checkRevision = (id: string, expected: number, current: number) => {
    if (expected !== current) throw conflict(id, expected, current);
  };

  /** Replace a row in its list, or add it first. */
  const put = <T extends { id: string }>(rows: T[], next: T) => {
    const at = rows.findIndex((r) => r.id === next.id);
    if (at >= 0) rows[at] = next;
    else rows.unshift(next);
    return next;
  };

  /** Write the positioning as the shop person and record the revision (the domain's writePositioning). */
  const writePositioning = (
    orgId: string,
    src: Pick<GtmPositioning, "positioningMd" | "audiences" | "businessType" | "businessModels">,
    restoredFrom: number,
  ): GtmPositioning => {
    const all = state();
    const next = create(GtmPositioningSchema, {
      orgId, positioningMd: src.positioningMd, audiences: src.audiences, businessType: src.businessType, businessModels: src.businessModels,
      updatedBy: GTM_SAMPLE_PERSON, updatedByKind: GtmActorKind.PERSON, revision: all.positioning.revision + 1, updatedAt: nowTs(),
    });
    all.positioning = next;
    all.positioningRevisions.push(create(GtmPositioningRevisionSchema, {
      orgId, revision: next.revision, positioningMd: next.positioningMd, audiences: next.audiences, businessType: next.businessType, businessModels: next.businessModels,
      actorKind: GtmActorKind.PERSON, actorUserId: GTM_SAMPLE_PERSON, restoredFromRevision: restoredFrom, createdAt: next.updatedAt,
    }));
    return next;
  };

  const sortedItems = (items: GtmItem[]) => {
    const scheduled = items.filter((i) => i.scheduledAt).sort((a, b) => ms(a.scheduledAt) - ms(b.scheduledAt));
    const unscheduled = items.filter((i) => !i.scheduledAt).sort(byCreated);
    return [...scheduled, ...unscheduled];
  };

  /** One row per planned (channel, format) pair and per pair an item uses, with the items counted by status. */
  const coverageOf = (c: GtmCampaign, items: GtmItem[], channels: GtmChannel[]): GtmCoverageRow[] => {
    const rows = new Map<string, { channelId: string; format: GtmItemFormat; planned: boolean; counts: Map<GtmItemStatus, number> }>();
    const row = (channelId: string, format: GtmItemFormat) => {
      const key = `${channelId}|${format}`;
      let r = rows.get(key);
      if (!r) rows.set(key, (r = { channelId, format, planned: false, counts: new Map() }));
      return r;
    };
    for (const channelId of c.plannedChannelIds) for (const format of c.plannedFormats) row(channelId, format).planned = true;
    for (const i of items) {
      const r = row(i.channelId, i.format);
      r.counts.set(i.status, (r.counts.get(i.status) ?? 0) + 1);
    }
    const keyOf = (id: string) => channels.find((ch) => ch.id === id)?.key ?? "";
    return [...rows.values()]
      .sort((a, b) => keyOf(a.channelId).localeCompare(keyOf(b.channelId)) || a.format - b.format)
      .map((r) =>
        create(GtmCoverageRowSchema, {
          channelId: r.channelId, format: r.format, planned: r.planned,
          counts: [...r.counts].sort(([a], [b]) => a - b).map(([status, count]) => create(GtmItemStatusCountSchema, { status, count })),
          total: [...r.counts.values()].reduce((a, b) => a + b, 0),
        }),
      );
  };

  const checkPlanned = (orgId: string, ids: readonly string[]) => {
    if (ids.length > 50 || new Set(ids).size !== ids.length) throw invalid("planned_channel_ids", "at most 50, each once");
    for (const id of ids) channel(orgId, id);
  };
  const checkFormats = (formats: readonly GtmItemFormat[]) => {
    if (new Set(formats).size !== formats.length || formats.some((f) => f === GtmItemFormat.UNSPECIFIED)) throw invalid("planned_formats", "each a known format, once");
  };
  const checkChannelTypes = (types: readonly string[]) => {
    if (types.length > 32 || new Set(types).size !== types.length || types.some((t) => !SLUG.test(t))) throw invalid("channel_types", "each a slug, once, at most 32");
  };
  const checkChannelShape = (mode: GtmChannelMode, integrationKind: string, connectionId: string) => {
    if (mode === GtmChannelMode.INTEGRATED && !integrationKind) throw invalid("integration_kind", "an integrated channel needs its integration (a catalog id)");
    if (mode === GtmChannelMode.MANUAL && (integrationKind || connectionId)) throw invalid("integration_kind", "a manual channel has no integration or connection");
  };
  /** A channel's send-as alias: lower-cased, a bare address, on an integrated gmail channel only ("" is the primary). */
  const checkFromAddress = (mode: GtmChannelMode, integrationKind: string, from: string) => {
    const addr = from.trim().toLowerCase();
    if (!addr) return "";
    if (mode !== GtmChannelMode.INTEGRATED || integrationKind !== "gmail") throw invalid("from_address", "only an integrated gmail channel sends from an alias");
    if (!/^[^@\s,]+@[a-z0-9-]+(\.[a-z0-9-]+)+$/.test(addr)) throw invalid("from_address", "a bare email address the Gmail account can send as");
    return addr;
  };
  /** The preview mailbox's send-as list: the primary, an accepted alias and one still pending verification. */
  const SEND_AS = [
    { email: "founder@grindhouse.example", displayName: "", isPrimary: true, isDefault: true, verificationStatus: "accepted", sendable: true },
    { email: "hello@grindhouse.example", displayName: "Grindhouse", isPrimary: false, isDefault: false, verificationStatus: "accepted", sendable: true },
    { email: "press@grindhouse.example", displayName: "", isPrimary: false, isDefault: false, verificationStatus: "pending", sendable: false },
  ];
  /** Display only: an integrated channel on the default connection is connected when another channel of the same integration is. */
  const connectionFor = (channels: GtmChannel[], integrationKind: string, connectionId: string): GtmConnectionState =>
    connectionId ? GtmConnectionState.UNKNOWN : channels.some((c) => c.integrationKind === integrationKind && c.connectionState === GtmConnectionState.CONNECTED) ? GtmConnectionState.CONNECTED : GtmConnectionState.NOT_CONNECTED;

  // Linked workflows: the sample's links and templates (../../data/gtmCampaignWork.ts), and the links made in this
  // page. The preview has no saved workflows, so a new link names any id and is listed by it.
  let workflowState: { links: GtmCampaignWorkflow[]; templates: GtmWorkflowTemplate[] } | null = null;
  const workflows = (orgId: string) => {
    const d = org(orgId);
    return (workflowState ??= { links: [...d.workflows], templates: [...d.workflowTemplates] });
  };
  const template = (orgId: string, key: string) => {
    const t = workflows(orgId).templates.find((w) => w.key === key);
    if (!t) throw notFound("workflow template");
    return t;
  };

  const checkEmailFields = (format: GtmItemFormat, to: readonly string[], subject: string) => {
    if (!isEmailType(format) && (to.length > 0 || subject !== "")) throw invalid("email_to", "only an email-type item has recipients and a subject");
  };

  // Approvals: the org's kill switch, rules and suppression list. Two sample rules (made up): one on, approving the
  // launch's short posts, and a send rule the system paused when Gmail sent a covered email from another address.
  const sampleRules = (): GtmAutoRule[] => {
    const day = (d: number) => timestampFromMs(demoNow() + d * 24 * 60 * MINUTE);
    const base = { orgId: DEMO_ORG, campaignIds: ["gtm-cmp-weekly-box"], createdBy: GTM_SAMPLE_PERSON, updatedBy: GTM_SAMPLE_PERSON };
    return [
      create(GtmAutoRuleSchema, {
        ...base, id: "gtm-rule-launch-posts", name: "Weekly Box short posts", kind: GtmAutoRuleKind.ITEM_APPROVE, enabled: true,
        formats: [GtmItemFormat.SHORT_POST], revision: 2, createdAt: day(-12), updatedAt: day(-9),
      }),
      create(GtmAutoRuleSchema, {
        ...base, id: "gtm-rule-follow-ups", name: "Subscriber follow-ups", kind: GtmAutoRuleKind.EMAIL_SEND, enabled: false,
        formats: [GtmItemFormat.EMAIL], allowedDomains: ["lists.example.com"], hourlyCap: 2, dailyCap: 10,
        connectionId: "conn-sample-gmail", senderAddress: "hello@example.com", fromAddress: "launch@example.com", sendFromReview: true,
        pausedReason: "Gmail sent \"A grind guide for your first box\" from hello@example.com, not the rule's alias launch@example.com",
        pausedItemId: "gtm-item-grind-guide-email", pausedAt: day(-1), revision: 1, createdAt: day(-10), updatedAt: day(-1),
      }),
    ];
  };
  // Kept oldest first: GetApprovalSettings answers them newest first.
  const approvals = { paused: false, hourlyCap: 5, dailyCap: 20, rules: sampleRules().reverse(), suppressions: ["ines@oldmill.example"] as string[] };
  const ruleOf = (orgId: string, kind: GtmAutoRuleKind, s: GtmAutoRuleSettings | undefined, existing?: GtmAutoRule): GtmAutoRule => {
    org(orgId);
    if (!s?.name.trim()) throw invalid("settings.name", "a rule needs a name");
    if (!s.allCampaigns && s.campaignIds.length === 0) throw invalid("settings.campaign_ids", "every campaign, or at least one");
    for (const id of s.campaignIds) campaign(orgId, id);
    const email = kind === GtmAutoRuleKind.EMAIL_SEND;
    if (s.formats.length === 0 || s.formats.some((f) => isEmailType(f) !== email)) throw invalid("settings.formats", email ? "email formats only" : "non-email formats only");
    if (email && (!s.connectionId || !s.senderAddress)) throw invalid("settings.connection_id", "a send rule needs the Gmail account it sends from");
    return create(GtmAutoRuleSchema, {
      ...(existing ?? { id: nextId("gtm-rule"), orgId, kind, createdBy: GTM_SAMPLE_PERSON, createdAt: nowTs() }),
      name: s.name.trim(), enabled: s.enabled, allCampaigns: s.allCampaigns, campaignIds: s.allCampaigns ? [] : s.campaignIds, formats: s.formats,
      allowAnyRecipient: email && s.allowAnyRecipient, allowedDomains: email ? s.allowedDomains : [], allowedAddresses: email ? s.allowedAddresses : [],
      hourlyCap: email ? s.hourlyCap : 0, dailyCap: email ? s.dailyCap : 0,
      connectionId: email ? s.connectionId : "", senderAddress: email ? s.senderAddress : "", sendFromReview: email && s.sendFromReview,
      fromAddress: email ? s.fromAddress.trim().toLowerCase() : "",
      // A person turning a rule on clears why the system paused it.
      ...(s.enabled ? { pausedReason: "", pausedItemId: "", pausedAt: undefined } : {}),
      updatedBy: GTM_SAMPLE_PERSON, revision: (existing?.revision ?? 0) + 1, updatedAt: nowTs(),
    });
  };
  const rule = (orgId: string, id: string) => {
    org(orgId);
    return find(approvals.rules, id, "rule");
  };

  // ── Campaign steps and templates (N5) ────────────────────────────────────
  let templates: GtmCampaignTemplate[] | null = null;
  /** The org's templates by key, seeded with the two generic ones on first use. */
  const templatesOf = (orgId: string) => {
    org(orgId);
    return (templates ??= SEED_TEMPLATES.map((t, i) =>
      create(GtmCampaignTemplateSchema, {
        id: `gtm-tpl-${t.key}`, orgId: DEMO_ORG, key: t.key, name: t.name, descriptionMd: t.descriptionMd,
        steps: t.steps.map(([title, kind, descriptionMd]) => create(GtmCampaignTemplateStepSchema, { title, kind, descriptionMd: descriptionMd ?? "" })),
        defaultFormats: t.defaultFormats.map(formatName), source: GtmCampaignTemplateSource.SEED, revision: 1,
        createdAt: timestampFromMs(demoNow() - (30 - i) * 24 * 60 * MINUTE), updatedAt: timestampFromMs(demoNow() - (30 - i) * 24 * 60 * MINUTE),
      }),
    ));
  };
  const templateByKey = (orgId: string, key: string) => templatesOf(orgId).find((t) => t.key === key) ?? (() => { throw notFound("campaign template"); })();

  let steps: GtmCampaignStep[] | null = null;
  const stepRow = (campaignId: string, position: number, title: string, kind: GtmCampaignStepKind, descriptionMd: string, status = GtmCampaignStepStatus.TODO, note = "") => {
    const at = nowTs();
    const done = status === GtmCampaignStepStatus.DONE;
    return create(GtmCampaignStepSchema, {
      id: nextId("gtm-step"), orgId: DEMO_ORG, campaignId, position, title, descriptionMd, kind, status, note,
      doneBy: done ? GTM_SAMPLE_PERSON : "", doneAt: done ? at : undefined,
      revision: 1, createdBy: GTM_SAMPLE_PERSON, updatedBy: GTM_SAMPLE_PERSON, createdAt: at, updatedAt: at,
    });
  };
  /**
   * Every campaign's steps: the Weekly Box launch's from the sample (../../data/gtmCampaignWork.ts), and the tasting
   * club starting mid-way through the outreach template.
   */
  const allSteps = () =>
    (steps ??= [
      ...state().steps,
      ...(SEED_TEMPLATES.find((t) => t.key === "outreach")?.steps ?? []).map(([title, kind, desc], i) => {
        const status = i < 3 ? GtmCampaignStepStatus.DONE : i === 3 ? GtmCampaignStepStatus.DOING : GtmCampaignStepStatus.TODO;
        return stepRow("gtm-cmp-tasting-club", i + 1, title, kind, desc ?? "", status, i === 3 ? "8 of 20 researched; the rest next run." : "");
      }),
    ]);
  const campaignSteps = (orgId: string, campaignId: string) => {
    campaign(orgId, campaignId);
    return allSteps().filter((st) => st.campaignId === campaignId).sort((a, b) => a.position - b.position);
  };
  const step = (orgId: string, id: string) => {
    org(orgId);
    return find(allSteps(), id, "campaign step");
  };
  /** The step kinds with a derived counter, over the campaign's items (internal/gtm/steps.go stepProgress). */
  const progressOf = (campaignId: string, kind: GtmCampaignStepKind): GtmCampaignStepProgress | undefined => {
    const items = state().items.filter((i) => i.campaignId === campaignId);
    const live = items.filter((i) => i.status !== GtmItemStatus.PAUSED);
    const count = (rows: GtmItem[], keep: (i: GtmItem) => boolean) => rows.filter(keep).length;
    const S = GtmItemStatus;
    if (kind === K.FIND || kind === K.RESEARCH) {
      // The campaign's contacts (internal/gtm/steps.go contactProgress); none yet is no counter.
      const links = pros(DEMO_ORG).links.filter((l) => l.campaignId === campaignId);
      if (links.length === 0) return undefined;
      if (kind === K.FIND) return create(GtmCampaignStepProgressSchema, { done: links.length, total: 0, unit: "found" });
      const live = links.filter((l) => l.status !== GtmProspectStatus.NOT_A_FIT);
      const researched = live.filter((l) => l.status !== GtmProspectStatus.NEW);
      return create(GtmCampaignStepProgressSchema, { done: researched.length, total: live.length, unit: "researched" });
    }
    switch (kind) {
      case K.DRAFT: return create(GtmCampaignStepProgressSchema, { done: items.length, total: 0, unit: "drafted" });
      case K.APPROVE: return create(GtmCampaignStepProgressSchema, { done: count(items, (i) => [S.APPROVED, S.SCHEDULED, S.SENT, S.PUBLISHED].includes(i.status)), total: live.length, unit: "approved" });
      case K.SEND: {
        const email = live.filter((i) => isEmailType(i.format));
        return create(GtmCampaignStepProgressSchema, { done: count(email, (i) => i.status === S.SENT), total: email.length, unit: "sent" });
      }
      case K.PUBLISH: {
        const posts = live.filter((i) => !isEmailType(i.format));
        return create(GtmCampaignStepProgressSchema, { done: count(posts, (i) => i.status === S.PUBLISHED), total: posts.length, unit: "published" });
      }
    }
    return undefined;
  };
  // A counter neither the items nor the campaign's contacts give is the sample's own.
  const withProgress = (st: GtmCampaignStep) => create(GtmCampaignStepSchema, { ...st, progress: progressOf(st.campaignId, st.kind) ?? st.progress });
  /** A template's steps, all TODO, into a campaign that has none. */
  const applyTemplate = (orgId: string, campaignId: string, t: GtmCampaignTemplate) => {
    if (campaignSteps(orgId, campaignId).length > 0) throw precondition("the campaign already has steps; edit them instead");
    t.steps.forEach((ts, i) => allSteps().push(stepRow(campaignId, i + 1, ts.title, ts.kind, ts.descriptionMd)));
    return campaignSteps(orgId, campaignId).map(withProgress);
  };
  const checkStepKind = (kind: GtmCampaignStepKind) => {
    if (kind === K.UNSPECIFIED || typeof K[kind] !== "string") throw invalid("kind", "unknown kind");
  };
  const checkDirection = (md: string) => {
    if (md.length > MAX_DIRECTION) throw invalid("direction_md", `at most ${MAX_DIRECTION} characters`);
  };
  /** A direction change, stamped: the web user is a person. */
  const direction = (md: string) => ({ directionMd: md, directionUpdatedBy: GTM_SAMPLE_PERSON, directionUpdatedByKind: GtmActorKind.PERSON, directionUpdatedAt: nowTs() });
  // Voice and messaging: guides, angles (their proof facts by claim id) and
  // each campaign's default angle pick, seeded on first use with made-up data.
  type Voice = { guides: GtmStyleGuide[]; angles: GtmAngle[]; proofs: Map<string, string[]>; picks: Map<string, { angleId: string; revision: number }> };
  let voice: Voice | null = null;
  const voiceOf = (orgId: string): Voice => {
    const all = org(orgId);
    if (voice) return voice;
    const at = nowTs();
    const guide = (scope: GtmStyleScope, scopeRef: string, guideMd: string) =>
      create(GtmStyleGuideSchema, { id: nextId("gtm-guide"), orgId, scope, scopeRef, guideMd, revision: 1, createdBy: GTM_SAMPLE_PERSON, updatedBy: GTM_SAMPLE_PERSON, createdAt: at, updatedAt: at });
    const angle = create(GtmAngleSchema, {
      id: "gtm-angle-small-batch", orgId, key: "small-batch", name: "Small batch, picked for you",
      audienceMd: "Curious drinkers who want a guide, not a catalogue.", keyPoints: ["Every bottle is tasted first", "Notes you can read in a minute"],
      dos: ["Name the grower"], donts: ["No wine-snob words"], status: GtmAngleStatus.ACTIVE, source: GtmAngleSource.PERSON,
      revision: 1, createdBy: GTM_SAMPLE_PERSON, updatedBy: GTM_SAMPLE_PERSON, createdAt: at, updatedAt: at,
    });
    const verified = all.claims.find((c) => c.status === GtmClaimStatus.VERIFIED);
    voice = {
      guides: [
        guide(GtmStyleScope.ORG, "", "(Sample voice for a fictional company.) Warm, plain and specific. Short sentences; one idea each."),
        guide(GtmStyleScope.FORMAT, formatName(GtmItemFormat.LONG_POST), "Open with the bottle, then the story. Under 900 words. One photo per section."),
      ],
      angles: [angle],
      proofs: new Map([[angle.id, verified ? [verified.id] : []]]),
      picks: new Map(),
    };
    return voice;
  };
  /** An angle with its proof facts as the claims are now. */
  const angleView = (orgId: string, a: GtmAngle): GtmAngle => {
    const claims = org(orgId).claims;
    const proofs = (voiceOf(orgId).proofs.get(a.id) ?? []).flatMap((id) => {
      const c = claims.find((x) => x.id === id);
      return c ? [create(GtmAngleProofSchema, { claimId: c.id, text: c.text, status: `GTM_CLAIM_STATUS_${GtmClaimStatus[c.status]}` })] : [];
    });
    return create(GtmAngleSchema, { ...a, proofs });
  };
  const angleRow = (orgId: string, id: string) => find(voiceOf(orgId).angles, id, "angle");
  const checkLines = (field: string, lines: readonly string[]) => {
    if (lines.length > 20 || lines.some((l) => l.trim() === "" || l.length > 500)) throw invalid(field, "at most 20 lines of 1 to 500 characters");
  };
  const checkProofs = (orgId: string, ids: readonly string[]) => {
    if (ids.length > 20 || new Set(ids).size !== ids.length) throw invalid("claim_ids", "at most 20, each once");
    for (const id of ids) if (!org(orgId).claims.some((c) => c.id === id)) throw notFound("claim");
  };
  const checkScopeRef = (orgId: string, scope: GtmStyleScope, ref: string) => {
    if (scope === GtmStyleScope.ORG && ref !== "") throw invalid("scope_ref", "empty for the org's voice");
    else if (scope === GtmStyleScope.FORMAT && !Object.values(GtmItemFormat).some((f) => typeof f === "number" && f !== 0 && formatName(f) === ref)) throw invalid("scope_ref", "a format value name");
    else if (scope === GtmStyleScope.CHANNEL) channel(orgId, ref);
    else if (scope === GtmStyleScope.ANGLE) angleRow(orgId, ref);
    else if (!SCOPE_ORDER.includes(scope)) throw invalid("scope", "unknown scope");
  };
  const pickOf = (orgId: string, campaignId: string) => {
    campaign(orgId, campaignId);
    return voiceOf(orgId).picks.get(campaignId);
  };

  // ── Prospects (N4) ───────────────────────────────────────────────────────
  type Prospects = { accounts: GtmAccount[]; contacts: GtmContact[]; links: GtmCampaignContact[] };
  let prospects: Prospects | null = null;
  const PS = GtmProspectStatus;
  /**
   * The org's prospects (made up): accounts and contacts on the tasting club, and the Weekly Box launch's office and
   * café prospects at every status, one of them suppressed. Seeded on first use.
   */
  const pros = (orgId: string): Prospects => {
    org(orgId);
    if (prospects) return prospects;
    const at = (daysAgo: number) => timestampFromMs(demoNow() - daysAgo * 24 * 60 * MINUTE);
    const account = (id: string, name: string, domain: string, daysAgo: number) =>
      create(GtmAccountSchema, {
        id, orgId: DEMO_ORG, name, domain, website: `https://${domain}`, source: GtmProspectSource.WEB, sourceUrl: `https://${domain}/about`,
        revision: 1, createdBy: GTM_SAMPLE_PERSON, updatedBy: GTM_SAMPLE_PERSON, createdAt: at(daysAgo), updatedAt: at(daysAgo),
      });
    const contact = (id: string, accountId: string, name: string, title: string, email: string, researchMd: string, daysAgo: number, segment = "independent-cafes") =>
      create(GtmContactSchema, {
        id, orgId: DEMO_ORG, accountId, name, title, email, segment, researchMd, source: GtmProspectSource.WEB,
        revision: 1, createdBy: GTM_SAMPLE_PERSON, updatedBy: GTM_SAMPLE_PERSON, createdAt: at(daysAgo), updatedAt: at(daysAgo),
      });
    const linkRow = (contactId: string, status: GtmProspectStatus, daysAgo: number, reason = "", campaignId = "gtm-cmp-tasting-club", lastItemId = "", by = GtmActorKind.AGENT) =>
      create(GtmCampaignContactSchema, {
        orgId: DEMO_ORG, campaignId, contactId, status, statusReason: reason, lastItemId,
        statusChangedBy: GTM_SAMPLE_PERSON, statusChangedByKind: by, statusChangedAt: at(daysAgo),
        revision: 1, createdBy: GTM_SAMPLE_PERSON, createdAt: at(daysAgo), updatedAt: at(daysAgo),
      });
    return (prospects = {
      accounts: [
        account("gtm-acct-corner-bakery", "Corner Bakery Co.", "cornerbakery.example", 6),
        account("gtm-acct-harbor-deli", "Harbor Deli", "harbordeli.example", 5),
        account("gtm-acct-old-mill", "Old Mill Café", "oldmill.example", 4),
        account("gtm-acct-northside", "Northside Coworking", "northside.example", 12),
        account("gtm-acct-copperline", "Copperline Offices", "copperline.example", 12),
        account("gtm-acct-bluebell", "Bluebell Bakehouse", "bluebell.example", 11),
        account("gtm-acct-lantern", "Lantern Books & Coffee", "lanternbooks.example", 11),
      ],
      contacts: [
        contact("gtm-contact-rosa", "gtm-acct-corner-bakery", "Rosa Lindqvist", "Owner", "rosa@cornerbakery.example", "Runs a weekend pastry pop-up; asked on her blog for a coffee pairing.", 6),
        contact("gtm-contact-theo", "gtm-acct-harbor-deli", "Theo Marsh", "Buyer", "theo@harbordeli.example", "", 5),
        contact("gtm-contact-ines", "gtm-acct-old-mill", "Ines Okafor", "Manager", "ines@oldmill.example", "", 4),
        contact("gtm-contact-maya", "gtm-acct-northside", "Maya Chen", "Office Manager", "maya@northside.example", "Orders coffee for 40 members; posted about running out on Mondays.", 12, "offices"),
        contact("gtm-contact-dev", "gtm-acct-copperline", "Dev Patel", "Operations Lead", "dev@copperline.example", "", 12, "offices"),
        contact("gtm-contact-lena", "gtm-acct-bluebell", "Lena Fischer", "Owner", "lena@bluebell.example", "Opened a filter bar in the spring.", 11),
        contact("gtm-contact-sam", "gtm-acct-lantern", "Sam Okoro", "Buyer", "sam@lanternbooks.example", "", 11),
        contact("gtm-contact-priya", "gtm-acct-northside", "Priya Nair", "Facilities", "priya@northside.example", "Runs the kitchen budget for both floors.", 10, "offices"),
        contact("gtm-contact-tom", "gtm-acct-bluebell", "Tom Becker", "Head Barista", "tom@bluebell.example", "", 9),
        contact("gtm-contact-jonas", "gtm-acct-copperline", "Jonas Weber", "Office Admin", "jonas@copperline.example", "", 9, "offices"),
      ],
      links: [
        linkRow("gtm-contact-rosa", PS.RESEARCHED, 3), linkRow("gtm-contact-theo", PS.NEW, 5), linkRow("gtm-contact-ines", PS.NEW, 4),
        // The Weekly Box launch: a prospect at every status.
        ...(() => {
          const wb = "gtm-cmp-weekly-box";
          const P = GtmActorKind.PERSON;
          return [
            linkRow("gtm-contact-maya", PS.SENT, 7, "", wb, "gtm-item-launch-email", P),
            linkRow("gtm-contact-dev", PS.REPLIED, 5, "", wb, "gtm-item-launch-email", P),
            linkRow("gtm-contact-lena", PS.MEETING, 2, "Tasting booked for Thursday.", wb, "gtm-item-launch-email", P),
            linkRow("gtm-contact-sam", PS.DRAFTED, 1, "", wb, "gtm-item-outreach", P),
            linkRow("gtm-contact-priya", PS.RESEARCHED, 3, "", wb),
            linkRow("gtm-contact-tom", PS.NEW, 9, "", wb, "", P),
            linkRow("gtm-contact-jonas", PS.NOT_A_FIT, 4, "Switched to an in-house roaster last month.", wb),
            linkRow("gtm-contact-ines", PS.NEW, 4, "", wb, "", P),
          ];
        })(),
      ],
    });
  };
  const suppressedAddress = (email: string) => {
    const [local = "", domain = ""] = email.toLowerCase().split("@");
    const bare = `${local.split("+")[0]}@${domain}`;
    return approvals.suppressions.some((e) => (e.includes("@") ? e === bare : domainCovered(domain, e)));
  };
  const domainCovered = (domain: string, entry: string) => domain !== "" && (domain === entry || domain.endsWith(`.${entry}`));
  const domainSuppressed = (domain: string) => approvals.suppressions.some((e) => !e.includes("@") && domainCovered(domain, e));
  const accountRow = (orgId: string, id: string) => find(pros(orgId).accounts, id, "account");
  const contactRow = (orgId: string, id: string) => find(pros(orgId).contacts, id, "contact");
  const accountOut = (a: GtmAccount) => create(GtmAccountSchema, { ...a, suppressed: domainSuppressed(a.domain) });
  const contactOut = (c: GtmContact, campaignId?: string) => {
    const acct = c.accountId ? pros(c.orgId).accounts.find((a) => a.id === c.accountId) : undefined;
    const link = campaignId ? pros(c.orgId).links.find((l) => l.campaignId === campaignId && l.contactId === c.id) : undefined;
    return create(GtmContactSchema, {
      ...c, accountName: acct?.name ?? "", accountDomain: acct?.domain ?? "", campaign: link,
      suppressed: (c.email !== "" && suppressedAddress(c.email)) || domainSuppressed(acct?.domain ?? ""),
    });
  };
  const EMAIL = /^[^@\s]+@[a-z0-9-]+(\.[a-z0-9-]+)+$/;
  const DOMAIN = /^[a-z0-9-]+(\.[a-z0-9-]+)+$/;
  const SEGMENT = /^([a-z0-9][a-z0-9-]{0,63})?$/;
  const checkProspectText = (field: string, v: string) => {
    if (v.length > 20000) throw invalid(field, "at most 20000 characters");
  };
  /** A contact's status in a campaign, moved forward by an item (DRAFTED): never back, and a draft leaves NOT_A_FIT alone. */
  const ORDER = [PS.NEW, PS.RESEARCHED, PS.DRAFTED, PS.SENT, PS.REPLIED, PS.MEETING];
  const advance = (orgId: string, campaignId: string, contactId: string, itemId: string, to: GtmProspectStatus) => {
    const all = pros(orgId).links;
    const cur = all.find((l) => l.campaignId === campaignId && l.contactId === contactId);
    if (cur && (cur.status === PS.NOT_A_FIT || ORDER.indexOf(cur.status) >= ORDER.indexOf(to))) return;
    const next = create(GtmCampaignContactSchema, {
      ...(cur ?? { orgId, campaignId, contactId, createdBy: GTM_SAMPLE_PERSON, createdAt: nowTs(), revision: 0 }),
      status: to, statusReason: "", lastItemId: itemId, statusChangedBy: GTM_SAMPLE_PERSON, statusChangedByKind: GtmActorKind.PERSON,
      statusChangedAt: nowTs(), updatedAt: nowTs(), revision: (cur?.revision ?? 0) + 1,
    });
    pros(orgId).links = [...all.filter((l) => l !== cur), next];
  };
  /** Whether the item goes to its contact (address compared as suppression compares it): only then does the contact's status move. */
  const bareAddress = (a: string) => {
    const [local = "", domain = ""] = a.toLowerCase().split("@");
    return `${local.split("+")[0]}@${domain}`;
  };
  const goesToContact = (orgId: string, contactId: string, emailTo: readonly string[]) => {
    const c = pros(orgId).contacts.find((x) => x.id === contactId);
    return !!c?.email && emailTo.some((to) => bareAddress(to) === bareAddress(c.email));
  };
  /** An item's contact: the org's; an email for a suppressed one is refused; an email with no recipients goes to the contact. */
  const itemContact = (orgId: string, contactId: string, format: GtmItemFormat, emailTo: string[]) => {
    if (!contactId) return emailTo;
    const c = contactRow(orgId, contactId);
    if (!isEmailType(format)) return emailTo;
    if (contactOut(c).suppressed) throw precondition("this contact is on the org's suppression list (their address, or their account's domain), so no email can be drafted or sent to them; a person must remove the entry in GTM Settings > Approvals first");
    return emailTo.length === 0 && c.email ? [c.email] : emailTo;
  };
  /** The CSV import's parse: a known header, each column once, every row as many fields, no quotes (the fixture's stand-in). */
  const IMPORT_COLUMNS = ["email", "name", "title", "company", "domain", "website", "linkedin_url", "segment", "notes"];
  const parseCsv = (csv: string) => {
    const lines = csv.replace(/^\uFEFF/, "").split(/\r?\n/);
    const header = (lines[0] ?? "").split(",").map((h) => h.trim().toLowerCase());
    header.forEach((h, i) => {
      if (!IMPORT_COLUMNS.includes(h)) throw invalid("csv", `line 1: unknown column "${h}"; the columns are ${IMPORT_COLUMNS.join(", ")}`);
      if (header.indexOf(h) !== i) throw invalid("csv", `line 1: column "${h}" is named twice`);
    });
    if (!header.includes("email") && !header.includes("name")) throw invalid("csv", "line 1: the header needs an email or a name column");
    const rows: { line: number; get: (c: string) => string }[] = [];
    lines.slice(1).forEach((text, i) => {
      if (text.trim() === "") return;
      if (text.includes('"')) throw invalid("csv", `line ${i + 2}: quoted fields are not supported here`);
      const fields = text.split(",");
      if (fields.length !== header.length) throw invalid("csv", `line ${i + 2}: wrong number of fields`);
      if (rows.length === 1000) throw invalid("csv", "at most 1000 rows");
      rows.push({ line: i + 2, get: (c) => (fields[header.indexOf(c)] ?? "").trim() });
    });
    if (rows.length === 0) throw invalid("csv", "the file has a header and no rows");
    return rows;
  };

  return serve(GtmService, {
    ...gtmAdHandlers({ org, nowTs }),
    getGtmAccess: gtmAccess(false),
    // The org switch: like the default deployment, the preview does not offer it
    // (self_serve false), so Settings › Features is not listed.
    getGtmOrgEnablement: (req) => {
      org(req.orgId);
      return { enablement: { orgId: req.orgId, selfServe: false, enabled: false, onByDeployment: false, updatedBy: "" } };
    },
    setGtmOrgEnabled: (req) => {
      org(req.orgId);
      throw precondition("this deployment does not let an organization turn GTM on itself");
    },

    // ── Approvals ────────────────────────────────────────────────────────────
    getApprovalSettings: (req) => {
      org(req.orgId);
      return { paused: approvals.paused, hourlyCap: approvals.hourlyCap, dailyCap: approvals.dailyCap, updatedBy: GTM_SAMPLE_PERSON, rules: [...approvals.rules].reverse() };
    },
    setAutoSendCaps: (req) => {
      org(req.orgId);
      if (req.hourlyCap < 1 || req.dailyCap < 1 || req.hourlyCap > req.dailyCap) throw invalid("hourly_cap", "from 1, and at most the daily cap");
      approvals.hourlyCap = req.hourlyCap;
      approvals.dailyCap = req.dailyCap;
      return { hourlyCap: req.hourlyCap, dailyCap: req.dailyCap };
    },
    setAutoRulesPaused: (req) => {
      org(req.orgId);
      approvals.paused = req.paused;
      return { paused: req.paused };
    },
    createAutoRule: (req) => ({ rule: put(approvals.rules, ruleOf(req.orgId, req.kind, req.settings)) }),
    updateAutoRule: (req) => {
      const current = rule(req.orgId, req.id);
      checkRevision(req.id, req.expectedRevision, current.revision);
      return { rule: put(approvals.rules, ruleOf(req.orgId, current.kind, req.settings, current)) };
    },
    deleteAutoRule: (req) => {
      rule(req.orgId, req.id);
      approvals.rules = approvals.rules.filter((r) => r.id !== req.id);
      return {};
    },
    listSuppressions: (req) => {
      org(req.orgId);
      return { suppressions: [...approvals.suppressions].sort().map((entry) => create(GtmSuppressionSchema, { entry, createdBy: GTM_SAMPLE_PERSON })) };
    },
    addSuppression: (req) => {
      org(req.orgId);
      const entry = req.entry.trim().toLowerCase();
      if (!/^([^@\s]+@)?[a-z0-9-]+(\.[a-z0-9-]+)+$/.test(entry)) throw invalid("entry", "an address or a bare domain");
      if (!approvals.suppressions.includes(entry)) approvals.suppressions.push(entry);
      return { suppression: create(GtmSuppressionSchema, { entry, createdBy: GTM_SAMPLE_PERSON, createdAt: nowTs() }) };
    },
    removeSuppression: (req) => {
      org(req.orgId);
      const entry = req.entry.trim().toLowerCase();
      if (!approvals.suppressions.includes(entry)) throw notFound("suppression");
      approvals.suppressions = approvals.suppressions.filter((e) => e !== entry);
      return {};
    },
    resetWorkAttempt: (req) => {
      org(req.orgId);
      throw notFound("work attempt");
    },
    listAutoActions: (req) => {
      org(req.orgId);
      return { actions: [], truncated: false };
    },
    listGmailSendAs: (req) => {
      org(req.orgId);
      if (req.channelId) {
        const ch = channel(req.orgId, req.channelId);
        if (ch.mode !== GtmChannelMode.INTEGRATED || ch.integrationKind !== "gmail") throw invalid("channel_id", "only an integrated gmail channel sends from an alias");
      }
      return { addresses: SEND_AS.map((a) => create(GtmSendAsSchema, a)), aliasesEnabled: true };
    },

    // ── Strategies ───────────────────────────────────────────────────────────
    listStrategies: (req) => {
      // A legacy DRAFT reads as PROPOSED (the server never answers DRAFT).
      const status = req.status === GtmStrategyStatus.DRAFT ? GtmStrategyStatus.PROPOSED : req.status;
      const rows = org(req.orgId).strategies.filter((s) => status === undefined || s.status === status).sort(byCreated);
      const { rows: strategies, next } = page(rows, req.pageSize, 50, req.pageToken);
      return { strategies, nextPageToken: next };
    },
    getStrategy: (req) => {
      const found = strategy(req.orgId, req.id);
      const campaigns = org(req.orgId).campaigns.filter((c) => c.strategyId === found.id).sort(byCreated);
      return { strategy: found, campaigns: campaigns.slice(0, 200), truncated: campaigns.length > 200 };
    },
    createStrategy: (req) => {
      const all = org(req.orgId);
      if (!req.name) throw invalid("name", "required");
      checkPeriod(req.periodStart, req.periodEnd);
      checkLibraryFields(all.library, req.libraryKey, req.tailorAnswers, req.suggestedWorkflowMd);
      const status = req.status === undefined || req.status === GtmStrategyStatus.DRAFT ? GtmStrategyStatus.PROPOSED : req.status;
      const created = create(GtmStrategySchema, {
        id: nextId("gtm-str"), orgId: req.orgId, name: req.name, goalMd: req.goalMd, targetMetric: req.targetMetric, periodStart: req.periodStart, periodEnd: req.periodEnd,
        status, category: req.category ?? 0, bodyMd: req.bodyMd, evidence: req.evidence, source: GtmStrategySource.HUMAN,
        libraryKey: req.libraryKey, tailorAnswers: req.tailorAnswers, suggestedWorkflowMd: req.suggestedWorkflowMd,
        revision: 1, createdBy: GTM_SAMPLE_PERSON, updatedBy: GTM_SAMPLE_PERSON, createdAt: nowTs(), updatedAt: nowTs(),
      });
      return { strategy: put(state().strategies, created) };
    },
    updateStrategy: (req) => {
      const current = strategy(req.orgId, req.id);
      checkRevision(req.id, req.expectedRevision, current.revision);
      // Unset leaves a field alone; set (an empty value included) replaces it.
      const libraryKey = req.libraryKey ?? current.libraryKey;
      const tailorAnswers = req.tailorAnswers ? req.tailorAnswers.answers : current.tailorAnswers;
      const suggestedWorkflowMd = req.suggestedWorkflowMd ?? current.suggestedWorkflowMd;
      checkLibraryFields(org(req.orgId).library, libraryKey, tailorAnswers, suggestedWorkflowMd);
      const next = create(GtmStrategySchema, {
        ...current,
        name: req.name ?? current.name,
        goalMd: req.goalMd ?? current.goalMd,
        targetMetric: req.targetMetric ?? current.targetMetric,
        periodStart: req.periodStart ?? current.periodStart,
        periodEnd: req.periodEnd ?? current.periodEnd,
        status: req.status === GtmStrategyStatus.DRAFT ? GtmStrategyStatus.PROPOSED : (req.status ?? current.status),
        category: req.category ?? current.category,
        bodyMd: req.bodyMd ?? current.bodyMd,
        evidence: req.evidence ? req.evidence.evidence : current.evidence,
        libraryKey, tailorAnswers, suggestedWorkflowMd,
        revision: current.revision + 1, updatedBy: GTM_SAMPLE_PERSON, updatedAt: nowTs(),
      });
      checkPeriod(next.periodStart, next.periodEnd);
      return { strategy: put(state().strategies, next) };
    },

    // ── Channels ─────────────────────────────────────────────────────────────
    listChannels: (req) => ({
      channels: org(req.orgId).channels
        .filter((c) => (req.status === undefined || c.status === req.status) && (req.mode === undefined || c.mode === req.mode))
        .sort((a, b) => a.key.localeCompare(b.key)),
    }),
    getChannel: (req) => ({ channel: channel(req.orgId, req.id) }),
    createChannel: (req) => {
      const all = org(req.orgId);
      if (!SLUG.test(req.key)) throw invalid("key", "a slug: lowercase letters, digits and '-', 1 to 32");
      if (!req.name) throw invalid("name", "required");
      if (req.mode === GtmChannelMode.UNSPECIFIED) throw invalid("mode", "required");
      checkChannelShape(req.mode, req.integrationKind, req.connectionId);
      const fromAddress = checkFromAddress(req.mode, req.integrationKind, req.fromAddress);
      checkChannelTypes(req.channelTypes);
      if (all.channels.some((c) => c.key === req.key)) throw new ConnectError("a channel with this key already exists", Code.AlreadyExists);
      const created = create(GtmChannelSchema, {
        id: nextId("gtm-ch"), orgId: req.orgId, key: req.key, name: req.name, mode: req.mode, integrationKind: req.integrationKind, connectionId: req.connectionId, fromAddress,
        manualInstructionsMd: req.manualInstructionsMd, status: req.status ?? GtmChannelStatus.ACTIVE, source: GtmChannelSource.PERSON, createdBy: GTM_SAMPLE_PERSON,
        channelTypes: req.channelTypes, connectionState: req.mode === GtmChannelMode.INTEGRATED ? connectionFor(all.channels, req.integrationKind, req.connectionId) : GtmConnectionState.UNSPECIFIED,
        revision: 1, createdAt: nowTs(), updatedAt: nowTs(),
      });
      return { channel: put(all.channels, created) };
    },
    updateChannel: (req) => {
      const all = org(req.orgId);
      const current = channel(req.orgId, req.id);
      checkRevision(req.id, req.expectedRevision, current.revision);
      if (req.key !== undefined) {
        if (!SLUG.test(req.key)) throw invalid("key", "a slug: lowercase letters, digits and '-', 1 to 32");
        if (all.channels.some((c) => c.id !== current.id && c.key === req.key)) throw new ConnectError("a channel with this key already exists", Code.AlreadyExists);
      }
      if (req.name === "") throw invalid("name", "required");
      if (req.channelTypes) checkChannelTypes(req.channelTypes.types);
      const mode = req.mode ?? current.mode;
      const integrationKind = mode === GtmChannelMode.MANUAL ? (req.integrationKind ?? "") : (req.integrationKind ?? current.integrationKind);
      const connectionId = mode === GtmChannelMode.MANUAL ? (req.connectionId ?? "") : (req.connectionId ?? current.connectionId);
      checkChannelShape(mode, integrationKind, connectionId);
      const fromAddress = checkFromAddress(mode, integrationKind, req.fromAddress ?? current.fromAddress);
      const next = create(GtmChannelSchema, {
        ...current,
        key: req.key ?? current.key,
        name: req.name ?? current.name,
        mode, integrationKind, connectionId, fromAddress,
        manualInstructionsMd: req.manualInstructionsMd ?? current.manualInstructionsMd,
        status: req.status ?? current.status,
        channelTypes: req.channelTypes ? req.channelTypes.types : current.channelTypes,
        connectionState: mode === GtmChannelMode.INTEGRATED ? (current.mode === GtmChannelMode.INTEGRATED && !req.integrationKind && req.connectionId === undefined ? current.connectionState : connectionFor(all.channels, integrationKind, connectionId)) : GtmConnectionState.UNSPECIFIED,
        revision: current.revision + 1, updatedAt: nowTs(),
      });
      return { channel: put(all.channels, next) };
    },

    // ── Assets ───────────────────────────────────────────────────────────────
    listAssets: (req) => {
      if ((req.itemId === undefined) === (req.campaignId === undefined)) throw invalid("item_id", "exactly one of item_id and campaign_id");
      const rows = org(req.orgId).assets.filter((a) => (req.itemId !== undefined ? a.itemId === req.itemId : a.campaignId === req.campaignId)).sort(byCreated);
      const { rows: assets, next } = page(rows, req.pageSize, 50, req.pageToken);
      return { assets, nextPageToken: next };
    },
    getAsset: (req) => ({ asset: asset(req.orgId, req.id) }),
    createAssetUpload: (req) => {
      org(req.orgId);
      throw new ConnectError("asset storage is not configured in the preview", Code.Unavailable);
    },
    confirmAssetUpload: (req) => {
      org(req.orgId);
      throw new ConnectError("asset storage is not configured in the preview", Code.Unavailable);
    },
    getAssetDownload: (req) => {
      const found = asset(req.orgId, req.assetId);
      if (found.status !== 2 /* READY */) throw precondition("the asset is not ready: its upload has not been confirmed");
      return { downloadUrl: gtmAssetImageUrl(found.id), expiresAt: timestampFromMs(demoNow() + DOWNLOAD_TTL_MS) };
    },
    deleteAsset: (req) => {
      const all = org(req.orgId);
      const found = asset(req.orgId, req.assetId);
      all.assets = all.assets.filter((a) => a.id !== found.id);
      return {};
    },

    // ── Strategy library (the embedded idea bank, read-only) ──────────────────
    listStrategyLibrary: (req) => {
      const all = org(req.orgId);
      if (req.pageSize < 0 || req.pageSize > MAX_LIBRARY_PAGE) throw invalid("page_size", `0 to ${MAX_LIBRARY_PAGE}`);
      const categories = enumList("categories", req.categories, 13, GtmStrategyCategory);
      const types = enumList("business_types", req.businessTypes, 10, GtmBusinessType);
      const models = enumList("business_models", req.businessModels, 8, GtmBusinessModel);
      checkSlug("stage", req.stage, STAGES);
      checkSlug("objective", req.objective, OBJECTIVES);
      checkSlug("effort", req.effort, EFFORTS);
      checkSlug("cost", req.cost, COSTS);
      if ((req.query ?? "").length > MAX_LIBRARY_QUERY) throw invalid("query", `at most ${MAX_LIBRARY_QUERY} characters`);
      // Every word of the query, in the name or the summary.
      const terms = (req.query ?? "").toLowerCase().split(/\s+/).filter(Boolean);
      const profile = all.positioning;
      const matched = all.library.filter((e) => {
        if (categories.length && !categories.includes(e.category)) return false;
        if (types.length && e.businessTypes.length && !e.businessTypes.some((t) => types.includes(t))) return false;
        if (models.length && e.businessModels.length && !e.businessModels.some((m) => models.includes(m))) return false;
        if (req.stage && e.stages.length && !e.stages.includes(req.stage)) return false;
        if (req.objective && e.objective !== req.objective) return false;
        if (req.effort && e.effort !== req.effort) return false;
        if (req.cost && e.cost !== req.cost) return false;
        const hay = `${e.name}\n${e.summaryMd}`.toLowerCase();
        if (!terms.every((t) => hay.includes(t))) return false;
        return !req.fitsMyBusiness || fits(e, profile.businessType, profile.businessModels);
      });
      // A spread has no pages: the token is ignored and no next token is given.
      if (req.diverse) return { entries: diverse(matched, req.pageSize || 50), nextPageToken: "" };
      const sorted = [...matched].sort((a, b) => a.category - b.category || (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
      const { rows: entries, next } = page(sorted, req.pageSize, 50, req.pageToken);
      return { entries, nextPageToken: next };
    },
    getStrategyLibraryEntry: (req) => {
      const all = org(req.orgId);
      if (!LIBRARY_KEY.test(req.key)) throw invalid("key", "a library key");
      return { entry: all.library.find((e) => e.key === req.key) ?? (() => { throw notFound("library entry"); })() };
    },
    useLibraryStrategy: (req) => {
      const all = org(req.orgId);
      if (!LIBRARY_KEY.test(req.libraryKey)) throw invalid("library_key", "a library key");
      const entry: GtmStrategyLibraryEntry = all.library.find((e) => e.key === req.libraryKey) ?? (() => { throw notFound("library entry"); })();
      if (req.campaignName !== undefined && !req.createFirstCampaign) throw invalid("campaign_name", "only with create_first_campaign");
      const created = put(all.strategies, create(GtmStrategySchema, {
        id: nextId("gtm-str"), orgId: req.orgId, name: entry.name, goalMd: [entry.summaryMd, entry.objective ? `Objective: ${entry.objective}` : ""].filter((p) => p.trim()).join("\n\n"), targetMetric: entry.kpis.join(", "),
        status: GtmStrategyStatus.PROPOSED, category: entry.category, libraryKey: entry.key, source: GtmStrategySource.HUMAN,
        tailorAnswers: req.tailorAnswers, suggestedWorkflowMd: entry.suggestedWorkflowMd, revision: 1, createdBy: GTM_SAMPLE_PERSON, updatedBy: GTM_SAMPLE_PERSON, createdAt: nowTs(), updatedAt: nowTs(),
      }));
      if (!req.createFirstCampaign) return { strategy: created };
      // The org's ACTIVE channels that fit: a channel type in common, or a key that is one of the entry's types.
      const planned: string[] = [];
      for (const type of entry.channelTypes) {
        for (const ch of all.channels) {
          if (ch.status === GtmChannelStatus.ACTIVE && !planned.includes(ch.id) && (ch.key === type || ch.channelTypes.includes(type))) planned.push(ch.id);
        }
      }
      const first = put(all.campaigns, create(GtmCampaignSchema, {
        id: nextId("gtm-cmp"), orgId: req.orgId, strategyId: created.id, name: req.campaignName ?? entry.name, status: GtmCampaignStatus.DRAFT,
        plannedChannelIds: planned.slice(0, 50), plannedFormats: [], revision: 1, createdAt: nowTs(), updatedAt: nowTs(),
      }));
      return { strategy: created, campaign: first };
    },

    // ── Ideas: folded into strategies; the deprecated rpcs answer Unimplemented ──
    listIdeas: (req) => {
      org(req.orgId);
      throw ideasRemoved();
    },
    getIdea: (req) => {
      org(req.orgId);
      throw ideasRemoved();
    },
    createIdea: (req) => {
      org(req.orgId);
      throw ideasRemoved();
    },
    updateIdea: (req) => {
      org(req.orgId);
      throw ideasRemoved();
    },
    setIdeaStatus: (req) => {
      org(req.orgId);
      throw ideasRemoved();
    },

    // ── Campaigns ────────────────────────────────────────────────────────────
    listCampaigns: (req) => {
      const rows = org(req.orgId).campaigns
        .filter((c) => (req.status === undefined || c.status === req.status) && (req.strategyId === undefined || c.strategyId === req.strategyId))
        .sort(byCreated);
      const { rows: campaigns, next } = page(rows, req.pageSize, 50, req.pageToken);
      return { campaigns, nextPageToken: next };
    },
    getCampaignAttribution: (req) => {
      campaign(req.orgId, req.campaignId);
      // The preview has no product analytics behind it.
      throw new ConnectError("product analytics is not configured in the preview", Code.Unavailable);
    },
    getCampaign: (req) => {
      const found = campaign(req.orgId, req.id);
      const all = state();
      const items = all.items.filter((i) => i.campaignId === found.id);
      const sorted = sortedItems(items);
      // The items are capped; truncated says they were cut. Coverage counts every item.
      return {
        campaign: found,
        items: sorted.slice(0, MAX_CAMPAIGN_ROWS),
        truncated: sorted.length > MAX_CAMPAIGN_ROWS,
        coverage: coverageOf(found, items, all.channels),
      };
    },
    createCampaign: (req) => {
      org(req.orgId);
      if (!req.name) throw invalid("name", "required");
      if (req.strategyId) strategy(req.orgId, req.strategyId);
      if (req.periodStart && req.periodEnd && ms(req.periodEnd) < ms(req.periodStart)) throw invalid("period_end", "before period_start");
      checkPlanned(req.orgId, req.plannedChannelIds);
      checkFormats(req.plannedFormats);
      checkDirection(req.directionMd);
      if (req.templateKey && !TEMPLATE_KEY.test(req.templateKey)) throw invalid("template_key", "a slug");
      const template = req.templateKey ? templateByKey(req.orgId, req.templateKey) : undefined;
      const plannedFormats = req.plannedFormats.length === 0 && template ? template.defaultFormats.flatMap((n) => formatOfName(n) ?? []) : req.plannedFormats;
      const created = create(GtmCampaignSchema, {
        id: nextId("gtm-cmp"), orgId: req.orgId, strategyId: req.strategyId, name: req.name, goal: req.goal, periodStart: req.periodStart, periodEnd: req.periodEnd,
        status: req.status ?? GtmCampaignStatus.DRAFT, plannedChannelIds: req.plannedChannelIds, plannedFormats, revision: 1, createdAt: nowTs(), updatedAt: nowTs(),
        ...(req.directionMd ? direction(req.directionMd) : {}),
      });
      put(state().campaigns, created);
      if (template) applyTemplate(req.orgId, created.id, template);
      return { campaign: created };
    },
    updateCampaign: (req) => {
      const current = campaign(req.orgId, req.id);
      checkRevision(req.id, req.expectedRevision, current.revision);
      // Set: moves it to that strategy; empty takes it off any strategy.
      if (req.strategyId) strategy(req.orgId, req.strategyId);
      if (req.plannedChannelIds) checkPlanned(req.orgId, req.plannedChannelIds.ids);
      if (req.plannedFormats) checkFormats(req.plannedFormats.formats);
      if (req.directionMd !== undefined) checkDirection(req.directionMd);
      const next = create(GtmCampaignSchema, {
        ...current,
        ...(req.directionMd !== undefined && req.directionMd !== current.directionMd ? direction(req.directionMd) : {}),
        name: req.name ?? current.name,
        goal: req.goal ?? current.goal,
        periodStart: req.clearPeriodStart ? undefined : (req.periodStart ?? current.periodStart),
        periodEnd: req.clearPeriodEnd ? undefined : (req.periodEnd ?? current.periodEnd),
        status: req.status ?? current.status,
        strategyId: req.strategyId ?? current.strategyId,
        plannedChannelIds: req.plannedChannelIds ? req.plannedChannelIds.ids : current.plannedChannelIds,
        plannedFormats: req.plannedFormats ? req.plannedFormats.formats : current.plannedFormats,
        revision: current.revision + 1,
        updatedAt: nowTs(),
      });
      if (next.periodStart && next.periodEnd && ms(next.periodEnd) < ms(next.periodStart)) throw invalid("period_end", "before period_start");
      return { campaign: put(state().campaigns, next) };
    },

    // ── Campaign steps and templates ─────────────────────────────────────────
    listCampaignTemplates: (req) => ({ templates: [...templatesOf(req.orgId)].sort((a, b) => a.key.localeCompare(b.key)) }),
    upsertCampaignTemplate: (req) => {
      const all = templatesOf(req.orgId);
      if (!TEMPLATE_KEY.test(req.key)) throw invalid("template_key", "a slug");
      if (!req.name || req.name.length > 200) throw invalid("name", "1 to 200 characters");
      if (req.steps.length < 1 || req.steps.length > MAX_STEPS) throw invalid("steps", `1 to ${MAX_STEPS}`);
      for (const ts of req.steps) {
        if (!ts.title.trim()) throw invalid("steps.title", "required");
        checkStepKind(ts.kind);
      }
      if (new Set(req.defaultFormats).size !== req.defaultFormats.length || req.defaultFormats.some((n) => formatOfName(n) === undefined)) throw invalid("default_formats", "each a known format, once");
      const current = all.find((t) => t.key === req.key);
      if (!current && req.expectedRevision !== 0) throw notFound("campaign template");
      if (current) checkRevision(current.id, req.expectedRevision, current.revision);
      const at = nowTs();
      const next = create(GtmCampaignTemplateSchema, {
        ...(current ?? { id: nextId("gtm-tpl"), orgId: req.orgId, key: req.key, source: GtmCampaignTemplateSource.PERSON, createdBy: GTM_SAMPLE_PERSON, createdAt: at }),
        name: req.name, descriptionMd: req.descriptionMd, steps: req.steps, defaultFormats: req.defaultFormats,
        revision: (current?.revision ?? 0) + 1, updatedBy: GTM_SAMPLE_PERSON, updatedAt: at,
      });
      return { template: put(all, next), created: !current };
    },
    applyCampaignTemplate: (req) => {
      campaign(req.orgId, req.campaignId);
      return { steps: applyTemplate(req.orgId, req.campaignId, templateByKey(req.orgId, req.templateKey)) };
    },
    listCampaignSteps: (req) => ({ steps: campaignSteps(req.orgId, req.campaignId).map(withProgress) }),
    updateCampaignStep: (req) => {
      const current = step(req.orgId, req.id);
      checkRevision(req.id, req.expectedRevision, current.revision);
      if (req.title !== undefined && !req.title.trim()) throw invalid("title", "required");
      if (req.kind !== undefined) checkStepKind(req.kind);
      const status = req.status ?? current.status;
      const done = status === GtmCampaignStepStatus.DONE;
      const moved = status !== current.status;
      const next = create(GtmCampaignStepSchema, {
        ...current,
        title: req.title ?? current.title,
        descriptionMd: req.descriptionMd ?? current.descriptionMd,
        kind: req.kind ?? current.kind,
        note: req.note ?? current.note,
        status,
        doneBy: moved ? (done ? GTM_SAMPLE_PERSON : "") : current.doneBy,
        doneAt: moved ? (done ? nowTs() : undefined) : current.doneAt,
        revision: current.revision + 1, updatedBy: GTM_SAMPLE_PERSON, updatedAt: nowTs(),
      });
      return { step: withProgress(put(allSteps(), next)) };
    },
    reorderCampaignSteps: (req) => {
      const current = campaignSteps(req.orgId, req.campaignId);
      const ids = req.steps.map((r) => r.id);
      if (new Set(ids).size !== ids.length || ids.length !== current.length) throw invalid("steps", "every step of the campaign, each once");
      for (const ref of req.steps) {
        const st = current.find((c) => c.id === ref.id) ?? (() => { throw notFound("campaign step"); })();
        checkRevision(ref.id, ref.expectedRevision, st.revision);
      }
      req.steps.forEach((ref, i) => {
        const st = current.find((c) => c.id === ref.id)!;
        if (st.position !== i + 1) put(allSteps(), create(GtmCampaignStepSchema, { ...st, position: i + 1, revision: st.revision + 1, updatedBy: GTM_SAMPLE_PERSON, updatedAt: nowTs() }));
      });
      return { steps: campaignSteps(req.orgId, req.campaignId).map(withProgress) };
    },
    addCampaignStep: (req) => {
      const current = campaignSteps(req.orgId, req.campaignId);
      if (!req.title.trim()) throw invalid("title", "required");
      const kind = req.kind ?? K.CUSTOM;
      checkStepKind(kind);
      if (current.length >= MAX_STEPS) throw new ConnectError("the campaign has the most steps allowed", Code.ResourceExhausted);
      const last = current.reduce((n, st) => Math.max(n, st.position), 0);
      const added = stepRow(req.campaignId, last + 1, req.title, kind, req.descriptionMd);
      allSteps().push(added);
      return { step: withProgress(added) };
    },

    // ── Prospects ────────────────────────────────────────────────────────────
    listAccounts: (req) => {
      const q = req.q.trim().toLowerCase();
      const rows = pros(req.orgId).accounts.filter((a) => !q || a.name.toLowerCase().includes(q) || a.domain.includes(q)).sort(byCreated);
      const { rows: accounts, next } = page(rows, req.pageSize, 50, req.pageToken);
      return { accounts: accounts.map(accountOut), nextPageToken: next };
    },
    upsertAccount: (req) => {
      const all = pros(req.orgId);
      const domain = req.domain.trim().toLowerCase().replace(/^www\./, "");
      if (!req.name.trim()) throw invalid("name", "required");
      if (domain && !DOMAIN.test(domain)) throw invalid("domain", "a bare domain, like example.com");
      checkProspectText("notes_md", req.notesMd);
      checkProspectText("research_md", req.researchMd);
      const current = req.id ? accountRow(req.orgId, req.id) : undefined;
      if (current) checkRevision(req.id, req.expectedRevision, current.revision);
      else if (req.expectedRevision !== 0) throw invalid("expected_revision", "0 creates an account");
      if (domain && all.accounts.some((a) => a.domain === domain && a.id !== current?.id)) throw new ConnectError("an account with this domain already exists", Code.AlreadyExists);
      const next = create(GtmAccountSchema, {
        ...(current ?? { id: nextId("gtm-acct"), orgId: req.orgId, source: req.source || GtmProspectSource.PERSON, createdBy: GTM_SAMPLE_PERSON, createdAt: nowTs() }),
        name: req.name.trim(), domain, website: req.website, notesMd: req.notesMd, researchMd: req.researchMd, sourceRef: req.sourceRef, sourceUrl: req.sourceUrl,
        crmSystem: req.crmSystem ?? current?.crmSystem ?? "", crmId: req.crmId ?? current?.crmId ?? "",
        revision: (current?.revision ?? 0) + 1, updatedBy: GTM_SAMPLE_PERSON, updatedAt: nowTs(),
      });
      return { account: accountOut(put(all.accounts, next)), created: !current };
    },
    listContacts: (req) => {
      const all = pros(req.orgId);
      if (req.status !== undefined && req.campaignId === undefined) throw invalid("status", "a status is a campaign's: name the campaign");
      if (req.campaignId !== undefined) campaign(req.orgId, req.campaignId);
      const q = req.q.trim().toLowerCase();
      const rows = all.contacts.filter((c) => {
        if (req.campaignId !== undefined) {
          const l = all.links.find((x) => x.campaignId === req.campaignId && x.contactId === c.id);
          if (!l || (req.status !== undefined && l.status !== req.status)) return false;
        }
        return (req.segment === undefined || c.segment === req.segment) && (req.accountId === undefined || c.accountId === req.accountId) &&
          (req.sourceRef === undefined || c.sourceRef === req.sourceRef) &&
          (!q || c.name.toLowerCase().includes(q) || c.email.includes(q) || c.title.toLowerCase().includes(q));
      }).sort(byCreated);
      const { rows: contacts, next } = page(rows, req.pageSize, 50, req.pageToken);
      return { contacts: contacts.map((c) => contactOut(c, req.campaignId)), nextPageToken: next };
    },
    upsertContact: (req) => {
      const all = pros(req.orgId);
      const email = req.email.trim().toLowerCase();
      if (!req.name.trim() && !email) throw invalid("name", "a contact needs a name or an email");
      if (email && !EMAIL.test(email)) throw invalid("email", "a bare email address");
      if (!SEGMENT.test(req.segment)) throw invalid("segment", "a slug: lower-case letters, digits and dashes");
      if (req.accountId) accountRow(req.orgId, req.accountId);
      checkProspectText("notes_md", req.notesMd);
      checkProspectText("research_md", req.researchMd);
      const current = req.id ? contactRow(req.orgId, req.id) : undefined;
      if (current) checkRevision(req.id, req.expectedRevision, current.revision);
      else if (req.expectedRevision !== 0) throw invalid("expected_revision", "0 creates a contact");
      if (email && all.contacts.some((c) => c.email === email && c.id !== current?.id)) throw new ConnectError("a contact with this email address already exists", Code.AlreadyExists);
      const next = create(GtmContactSchema, {
        ...(current ?? { id: nextId("gtm-contact"), orgId: req.orgId, source: req.source || GtmProspectSource.PERSON, createdBy: GTM_SAMPLE_PERSON, createdAt: nowTs() }),
        accountId: req.accountId, name: req.name.trim(), title: req.title.trim(), email, linkedinUrl: req.linkedinUrl, segment: req.segment,
        notesMd: req.notesMd, researchMd: req.researchMd, sourceRef: req.sourceRef, sourceUrl: req.sourceUrl,
        crmSystem: req.crmSystem ?? current?.crmSystem ?? "", crmId: req.crmId ?? current?.crmId ?? "",
        revision: (current?.revision ?? 0) + 1, updatedBy: GTM_SAMPLE_PERSON, updatedAt: nowTs(),
      });
      return { contact: contactOut(put(all.contacts, next)), created: !current };
    },
    deleteContact: (req) => {
      const all = pros(req.orgId);
      const c = contactRow(req.orgId, req.id);
      all.contacts = all.contacts.filter((x) => x.id !== c.id);
      all.links = all.links.filter((l) => l.contactId !== c.id);
      const heldItemIds: string[] = [];
      for (const it of state().items) {
        if (it.contactId !== c.id) continue;
        it.contactId = "";
        // Its address leaves the unsent items' recipients (DRAFT, REVIEW, APPROVED, PAUSED; an approved one returns to
        // review). A sent one is a record; a held one is frozen, so it is reported and the address suppressed.
        const unsent = [GtmItemStatus.DRAFT, GtmItemStatus.REVIEW, GtmItemStatus.APPROVED, GtmItemStatus.PAUSED].includes(it.status);
        if (!unsent || !c.email) continue;
        const kept = it.emailTo.filter((to) => bareAddress(to) !== bareAddress(c.email));
        if (kept.length === it.emailTo.length) continue;
        if (isHeld(it)) {
          heldItemIds.push(it.id);
          continue;
        }
        it.emailTo = kept;
        if (it.status === GtmItemStatus.APPROVED) it.status = GtmItemStatus.REVIEW;
        it.revision += 1;
      }
      let suppressedEntry = "";
      if ((req.suppress || heldItemIds.length > 0) && c.email) {
        suppressedEntry = bareAddress(c.email);
        if (!approvals.suppressions.includes(suppressedEntry)) approvals.suppressions.push(suppressedEntry);
      }
      return { suppressedEntry, heldItemIds };
    },
    addContactsToCampaign: (req) => {
      const all = pros(req.orgId);
      campaign(req.orgId, req.campaignId);
      if (req.contactIds.length === 0 || req.contactIds.length > 500 || new Set(req.contactIds).size !== req.contactIds.length) throw invalid("contact_ids", "1 to 500, each once");
      req.contactIds.forEach((id) => contactRow(req.orgId, id));
      const added: GtmCampaignContact[] = [];
      let alreadyInCampaign = 0;
      for (const contactId of req.contactIds) {
        if (all.links.some((l) => l.campaignId === req.campaignId && l.contactId === contactId)) {
          alreadyInCampaign++;
          continue;
        }
        const row = create(GtmCampaignContactSchema, {
          orgId: req.orgId, campaignId: req.campaignId, contactId, status: PS.NEW, statusChangedBy: GTM_SAMPLE_PERSON, statusChangedByKind: GtmActorKind.PERSON,
          statusChangedAt: nowTs(), revision: 1, createdBy: GTM_SAMPLE_PERSON, createdAt: nowTs(), updatedAt: nowTs(),
        });
        all.links.push(row);
        added.push(row);
      }
      return { added, alreadyInCampaign };
    },
    setCampaignContactStatus: (req) => {
      const all = pros(req.orgId);
      const cur = all.links.find((l) => l.campaignId === req.campaignId && l.contactId === req.contactId) ?? (() => { throw notFound("campaign contact"); })();
      checkRevision(req.contactId, req.expectedRevision, cur.revision);
      if (req.status === PS.UNSPECIFIED) throw invalid("status", "required");
      const next = create(GtmCampaignContactSchema, {
        ...cur, status: req.status, statusReason: req.reason.trim(), statusChangedBy: GTM_SAMPLE_PERSON, statusChangedByKind: GtmActorKind.PERSON,
        statusChangedAt: nowTs(), updatedAt: nowTs(), revision: cur.revision + 1,
      });
      all.links = all.links.map((l) => (l === cur ? next : l));
      return { campaignContact: next };
    },
    importContactsCSV: (req) => {
      const all = pros(req.orgId);
      if (req.campaignId) campaign(req.orgId, req.campaignId);
      const parsed = parseCsv(req.csv);
      const counts = { created: 0, updated: 0, unchanged: 0, failed: 0 };
      const rows = parsed.map(({ line, get }) => {
        const email = get("email").toLowerCase();
        const name = get("name");
        const segment = get("segment") || req.segment;
        const fail = (error: string) => {
          counts.failed++;
          return create(GtmProspectImportRowSchema, { line, outcome: GtmProspectOutcome.FAILED, error });
        };
        if (!name && !email) return fail("name: a contact needs a name or an email");
        if (email && !EMAIL.test(email)) return fail("email: a bare email address");
        if (!SEGMENT.test(segment)) return fail("segment: a slug: lower-case letters, digits and dashes");
        const domain = get("domain").toLowerCase() || get("website").replace(/^https?:\/\//, "").replace(/\/.*$/, "").replace(/^www\./, "").toLowerCase();
        let accountId = "";
        if (get("company") || domain) {
          let acct = all.accounts.find((a) => (domain ? a.domain === domain : a.domain === "" && a.name.toLowerCase() === get("company").toLowerCase()));
          if (!acct) {
            acct = create(GtmAccountSchema, {
              id: nextId("gtm-acct"), orgId: req.orgId, name: get("company") || domain, domain, website: get("website"), source: GtmProspectSource.IMPORT,
              revision: 1, createdBy: GTM_SAMPLE_PERSON, updatedBy: GTM_SAMPLE_PERSON, createdAt: nowTs(), updatedAt: nowTs(),
            });
            all.accounts.unshift(acct);
          }
          accountId = acct.id;
        }
        const cur = all.contacts.find((c) => (email ? c.email === email : c.email === "" && c.accountId === accountId && c.name.toLowerCase() === name.toLowerCase()));
        const fields = { accountId: accountId || cur?.accountId || "", name: name || cur?.name || "", title: get("title") || cur?.title || "", email: email || cur?.email || "",
          linkedinUrl: get("linkedin_url") || cur?.linkedinUrl || "", segment: segment || cur?.segment || "", notesMd: get("notes") || cur?.notesMd || "" };
        const changed = !cur || Object.entries(fields).some(([k, v]) => cur[k as keyof typeof fields] !== v);
        const contact = changed
          ? put(all.contacts, create(GtmContactSchema, {
              ...(cur ?? { id: nextId("gtm-contact"), orgId: req.orgId, source: GtmProspectSource.IMPORT, createdBy: GTM_SAMPLE_PERSON, createdAt: nowTs() }),
              ...fields, revision: (cur?.revision ?? 0) + 1, updatedBy: GTM_SAMPLE_PERSON, updatedAt: nowTs(),
            }))
          : cur!;
        let linked = false;
        if (req.campaignId && !all.links.some((l) => l.campaignId === req.campaignId && l.contactId === contact.id)) {
          all.links.push(create(GtmCampaignContactSchema, {
            orgId: req.orgId, campaignId: req.campaignId, contactId: contact.id, status: PS.NEW, statusChangedBy: GTM_SAMPLE_PERSON,
            statusChangedByKind: GtmActorKind.PERSON, statusChangedAt: nowTs(), revision: 1, createdBy: GTM_SAMPLE_PERSON, createdAt: nowTs(), updatedAt: nowTs(),
          }));
          linked = true;
        }
        const outcome = !cur ? GtmProspectOutcome.CREATED : changed || linked ? GtmProspectOutcome.UPDATED : GtmProspectOutcome.UNCHANGED;
        if (outcome === GtmProspectOutcome.CREATED) counts.created++;
        else if (outcome === GtmProspectOutcome.UPDATED) counts.updated++;
        else counts.unchanged++;
        return create(GtmProspectImportRowSchema, { line, outcome, accountId, contactId: contact.id, suppressed: contactOut(contact).suppressed });
      });
      return { rows, ...counts };
    },

    // ── Items ────────────────────────────────────────────────────────────────
    listItems: (req) => {
      const from = req.scheduledFrom ? ms(req.scheduledFrom) : null;
      const to = req.scheduledTo ? ms(req.scheduledTo) : null;
      if (from !== null && to !== null && to <= from) throw invalid("scheduled_to", "must be after scheduled_from");
      const ranged = from !== null || to !== null;
      const rows = org(req.orgId).items.filter((i) => {
        if (req.campaignId !== undefined && i.campaignId !== req.campaignId) return false;
        if (req.channelId !== undefined && i.channelId !== req.channelId) return false;
        if (req.format !== undefined && i.format !== req.format) return false;
        if (req.status !== undefined && i.status !== req.status) return false;
        if (!ranged) return true;
        if (!i.scheduledAt) return false;
        const at = ms(i.scheduledAt);
        return (from === null || at >= from) && (to === null || at < to);
      });
      const ordered = ranged ? rows.sort((a, b) => ms(a.scheduledAt) - ms(b.scheduledAt)) : rows.sort(byCreated);
      const { rows: items, next } = page(ordered, req.pageSize, 100, req.pageToken);
      return { items, nextPageToken: next };
    },
    getItem: (req) => ({ item: item(req.orgId, req.id) }),
    createItem: (req) => {
      org(req.orgId);
      if (req.format === GtmItemFormat.UNSPECIFIED) throw invalid("format", "required");
      if (req.status !== undefined && req.status !== GtmItemStatus.DRAFT && req.status !== GtmItemStatus.REVIEW) throw invalid("status", "an item is created DRAFT or REVIEW");
      if (!req.title) throw invalid("title", "required");
      checkEmailFields(req.format, req.emailTo, req.emailSubject);
      link(req.orgId, req.campaignId, "campaign");
      link(req.orgId, req.channelId, "channel");
      const emailTo = itemContact(req.orgId, req.contactId, req.format, req.emailTo);
      const created = create(GtmItemSchema, {
        id: nextId("gtm-item"), orgId: req.orgId, campaignId: req.campaignId, format: req.format, channelId: req.channelId, title: req.title, bodyMd: req.bodyMd,
        status: req.status ?? GtmItemStatus.DRAFT, scheduledAt: req.scheduledAt, emailTo, emailSubject: req.emailSubject, revision: 1, createdAt: nowTs(), updatedAt: nowTs(),
        contactId: req.contactId,
      });
      if (req.contactId && req.campaignId && isEmailType(req.format) && goesToContact(req.orgId, req.contactId, emailTo)) advance(req.orgId, req.campaignId, req.contactId, created.id, PS.DRAFTED);
      return { item: put(state().items, created) };
    },
    updateItem: (req) => {
      const current = item(req.orgId, req.id);
      if (req.status === GtmItemStatus.SENT) throw invalid("status", "SENT is written only when the approved email is sent");
      if (req.title === "") throw invalid("title", "required");
      if (req.publishedUrl && !/^https?:\/\//.test(req.publishedUrl)) throw invalid("published_url", "an http(s) URL");
      if (current.status === GtmItemStatus.SENT) throw precondition("a sent item cannot be changed");
      if (isHeld(current)) throw precondition("a send of this item was started and not recorded; check the sent mail in Gmail, then resolve the send");
      checkRevision(req.id, req.expectedRevision, current.revision);
      link(req.orgId, req.campaignId, "campaign");
      if (req.channelId !== undefined) link(req.orgId, req.channelId, "channel");

      const draft = create(GtmItemSchema, {
        ...current,
        format: req.format ?? current.format,
        title: req.title ?? current.title,
        bodyMd: req.bodyMd ?? current.bodyMd,
        channelId: req.channelId ?? current.channelId,
        campaignId: req.campaignId ?? current.campaignId,
        publishedUrl: req.publishedUrl ?? current.publishedUrl,
        scheduledAt: req.clearScheduledAt ? undefined : (req.scheduledAt ?? current.scheduledAt),
        emailTo: req.emailTo ? req.emailTo.addresses : current.emailTo,
        emailSubject: req.emailSubject ?? current.emailSubject,
        contactId: req.contactId ?? current.contactId,
      });
      if (req.status !== GtmItemStatus.PAUSED) draft.emailTo = itemContact(req.orgId, draft.contactId, draft.format, draft.emailTo);
      // A content edit of an APPROVED or SCHEDULED item returns it to REVIEW.
      let from = current.status;
      if (contentOf(draft) !== contentOf(current) && (from === GtmItemStatus.APPROVED || from === GtmItemStatus.SCHEDULED)) from = GtmItemStatus.REVIEW;
      let status = from;
      if (req.status !== undefined && req.status !== from) {
        checkTransition(draft.format, from, req.status);
        status = req.status;
      }
      if (isEmailType(draft.format) && (status === GtmItemStatus.SCHEDULED || status === GtmItemStatus.PUBLISHED)) {
        throw precondition("an email is never scheduled or published; it stays APPROVED until it is sent");
      }
      checkEmailFields(draft.format, draft.emailTo, draft.emailSubject);
      if (status === GtmItemStatus.PUBLISHED && !draft.publishedUrl && draft.channelId && channel(req.orgId, draft.channelId).mode === GtmChannelMode.MANUAL) {
        throw precondition("an item on a manual channel needs its published URL: record where it went out");
      }
      if (status === GtmItemStatus.SCHEDULED && !draft.scheduledAt) {
        if (current.status === GtmItemStatus.SCHEDULED) throw precondition("a scheduled item keeps its date; to take it off the calendar, pause it, return it to draft and approve it again");
        throw invalid("scheduled_at", "a scheduled item needs a date");
      }
      const next = create(GtmItemSchema, { ...draft, status, revision: current.revision + 1, updatedAt: nowTs() });
      if (next.contactId && next.campaignId && isEmailType(next.format) && goesToContact(req.orgId, next.contactId, next.emailTo)) advance(req.orgId, next.campaignId, next.contactId, next.id, PS.DRAFTED);
      return { item: put(state().items, next) };
    },
    recordItemPublication: (req) => {
      const current = item(req.orgId, req.id);
      if (req.expectedRevision !== undefined) checkRevision(req.id, req.expectedRevision, current.revision);
      if (current.channelId !== req.channelId) throw precondition("the item's channel changed");
      if (current.status !== GtmItemStatus.APPROVED && current.status !== GtmItemStatus.SCHEDULED) throw precondition("the item must be approved or scheduled");
      if (current.format !== GtmItemFormat.SHORT_POST && current.format !== GtmItemFormat.LONG_POST) throw invalid("format", "a short or long post is required");
      const network = channel(req.orgId, req.channelId).composeNetwork;
      if (!isComposeNetwork(network)) throw invalid("channel_id", "the channel has no compose network");
      const postUrl = req.postUrl.trim();
      if (!isPostUrlFor(network, postUrl)) throw invalid("post_url", "an https URL on the channel's network is required");
      const publication = create(GtmPublicationSchema, {
        id: nextId("gtm-publication"), itemId: current.id, channelId: req.channelId, integrationKind: network,
        itemRevision: current.revision, approvalHash: current.approvalHash, status: GtmPublicationStatus.PUBLISHED,
        source: GtmPublicationSource.COMPOSE, postUrl, approvedBy: GTM_SAMPLE_PERSON, publishedAt: nowTs(), createdAt: nowTs(),
      });
      const next = create(GtmItemSchema, { ...current, status: GtmItemStatus.PUBLISHED, publishedUrl: postUrl, revision: current.revision + 1, updatedAt: nowTs() });
      return { item: put(state().items, next), publication };
    },
    // ── Share links ──────────────────────────────────────────────────────────
    // The preview has no share site: the lists are empty, and making or
    // changing a link answers as a server without share links does.
    listShareLinks: (req) => {
      org(req.orgId);
      if ((req.itemId === undefined) === (req.assetId === undefined)) throw invalid("item_id", "exactly one of item_id and asset_id");
      return { links: [], nextPageToken: "" };
    },
    listShareViews: (req) => {
      org(req.orgId);
      throw new ConnectError("not found", Code.NotFound);
    },
    createShareLink: (req) => {
      org(req.orgId);
      throw new ConnectError("share links are not turned on in the preview", Code.Unavailable);
    },
    activateShareLink: (req) => {
      org(req.orgId);
      throw new ConnectError("share links are not turned on in the preview", Code.Unavailable);
    },
    revokeShareLink: (req) => {
      org(req.orgId);
      throw new ConnectError("not found", Code.NotFound);
    },
    updateShareLink: (req) => {
      org(req.orgId);
      throw new ConnectError("not found", Code.NotFound);
    },
    // Sent from the person's own mail app: SENT with no Gmail message.
    markItemEmailSent: (req) => {
      const current = item(req.orgId, req.id);
      if (!isEmailType(current.format)) throw invalid("id", "only an email is sent from a mail app");
      if (current.status === GtmItemStatus.SENT) throw precondition("the item was already sent");
      if (isHeld(current)) throw precondition("the item has a send in doubt; resolve it first");
      checkRevision(req.id, req.expectedRevision, current.revision);
      if (current.status !== GtmItemStatus.APPROVED) throw precondition("the item is not an approved email");
      if (current.emailTo.length === 0) throw invalid("email_to", "the email has no recipients");
      if (!current.emailSubject.trim()) throw invalid("email_subject", "the email has no subject");
      const next = create(GtmItemSchema, {
        ...current, status: GtmItemStatus.SENT, sentVia: GtmSendMethod.MAIL_APP, sentAt: nowTs(), sentBy: GTM_SAMPLE_PERSON,
        approvalHash: `mail-app-${current.id}-${current.revision}`, revision: current.revision + 1, updatedAt: nowTs(),
      });
      return { item: put(state().items, next) };
    },
    resolveItemSend: (req) => {
      const current = item(req.orgId, req.id);
      if (current.status === GtmItemStatus.SENT) throw precondition("the item was already sent");
      if (!isHeld(current)) throw precondition("the item has no send in doubt");
      if (current.approvalHash !== req.approvalHash) throw precondition("the approval does not match the item as it is now; approve it again");
      // With a Gmail id the person found the email: SENT. Without, it did not go out: the hold is released and the item stays APPROVED.
      const next = req.gmailMessageId !== undefined
        ? create(GtmItemSchema, { ...current, status: GtmItemStatus.SENT, gmailMessageId: req.gmailMessageId, sentAt: nowTs(), sentBy: GTM_SAMPLE_PERSON, revision: current.revision + 1, updatedAt: nowTs() })
        : create(GtmItemSchema, { ...current, approvalHash: "", revision: current.revision + 1, updatedAt: nowTs() });
      return { item: put(state().items, next) };
    },

    // ── Outcomes: a sent email's thread ──────────────────────────────────────
    // The preview never reads Gmail: a sent email's thread is its own message,
    // and a refresh says so.
    getItemThread: (req) => {
      const current = item(req.orgId, req.itemId);
      const sent = current.status === GtmItemStatus.SENT;
      // The sample's stored thread, else the send's own message.
      const stored = org(req.orgId).threads.filter((m) => m.itemId === current.id);
      const messages = !sent ? [] : stored.length ? stored : [create(GtmEmailMessageSchema, {
          id: `${current.id}-out`, itemId: current.id, gmailMessageId: current.gmailMessageId, gmailThreadId: current.gmailThreadId,
          direction: GtmEmailDirection.OUTBOUND, toAddrs: current.emailTo, subject: current.emailSubject, snippet: current.bodyMd.slice(0, 200),
          bodyText: current.bodyMd, sentAt: current.sentAt, ingestedVia: GtmEmailIngestedVia.SEND,
        })];
      const canRefresh = sent && current.sentBy === GTM_SAMPLE_PERSON;
      const refreshNote = !req.refresh ? "" : !sent ? "This email has not been sent, so it has no replies yet." : canRefresh ? "The preview does not read Gmail; this is the stored copy." : "Only the person who sent this email can check Gmail for its replies; this is the stored copy.";
      return { state: threadState(current), messages, canRefresh, refreshed: false, refreshNote };
    },
    dismissItemResponse: (req) => {
      const current = item(req.orgId, req.itemId);
      if (current.status !== GtmItemStatus.SENT) throw precondition("the item is not a sent email, so it has no replies");
      const next = create(GtmItemSchema, { ...current, needsResponse: false, responseDismissedAt: nowTs(), responseDismissedBy: GTM_SAMPLE_PERSON });
      return { state: threadState(put(state().items, next)) };
    },
    // ── CRM sync (N12): the preview has no CRM, so its outbox stays empty and
    // a connector is refused; the settings (body opt-in, off) are kept. ──────
    listCrmOutbox: (req) => {
      org(req.orgId);
      return { rows: [] };
    },
    ackCrmSync: (req) => {
      org(req.orgId);
      throw notFound("outbox row");
    },
    retryCrmSync: (req) => {
      org(req.orgId);
      throw notFound("outbox row");
    },
    listCrmConnectors: (req) => {
      org(req.orgId);
      return { connectors: [] };
    },
    upsertCrmConnector: (req) => {
      org(req.orgId);
      throw precondition("the preview has no CRM to connect");
    },
    testCrmConnector: (req) => {
      org(req.orgId);
      return { results: [], mappingError: "the preview does not render CRM calls" };
    },
    // ── Hosted blog: the preview hosts no site, so the blog is unavailable
    // and every write is refused, as on a deployment without the platform. ──
    getGtmBlog: (req) => {
      org(req.orgId);
      return { available: false };
    },
    saveGtmBlog: (req) => {
      org(req.orgId);
      throw precondition("this deployment cannot host a blog");
    },
    publishItemToBlog: (req) => {
      item(req.orgId, req.id);
      throw precondition("this deployment cannot host a blog");
    },
    unpublishItemFromBlog: (req) => {
      item(req.orgId, req.id);
      throw precondition("this post is not on the blog");
    },
    getGtmSettings: (req) => {
      org(req.orgId);
      return { settings: gtmSettings ?? create(GtmSettingsSchema, { orgId: req.orgId, links: defaultLinkSettings() }) };
    },
    updateGtmSettings: (req) => {
      org(req.orgId);
      checkRevision("settings", req.expectedRevision, gtmSettings?.revision ?? 0);
      // The link settings a write leaves out are kept, as the server keeps them.
      const links = create(GtmLinkSettingsSchema, gtmSettings?.links ?? defaultLinkSettings());
      if (req.links?.taggingEnabled !== undefined) links.taggingEnabled = req.links.taggingEnabled;
      if (req.links?.skipChannelTypes) links.skipChannelTypes = [...req.links.skipChannelTypes.types];
      if (req.links?.emailContent !== undefined) links.emailContent = req.links.emailContent;
      gtmSettings = create(GtmSettingsSchema, {
        orgId: req.orgId, crmIncludeBodies: req.crmIncludeBodies, revision: (gtmSettings?.revision ?? 0) + 1,
        updatedBy: GTM_SAMPLE_PERSON, updatedAt: nowTs(), links, eventPreferences: gtmSettings?.eventPreferences,
      });
      return { settings: gtmSettings };
    },
    // ── Signals ──────────────────────────────────────────────────────────────
    // Nothing posts: a person replies by hand and records it. Monitors search
    // Hacker News only.
    listSignalMonitors: (req) => {
      org(req.orgId);
      return { monitors: signalState().monitors.filter((m) => !req.statuses.length || req.statuses.includes(m.status)) };
    },
    upsertSignalMonitor: (req) => {
      org(req.orgId);
      const all = signalState();
      for (const key of Object.keys(req.queries)) if (key !== "hn") throw invalid("queries", `unknown source "${key}": only "hn"`);
      if (req.campaignId) campaign(req.orgId, req.campaignId);
      const cur = req.id ? find(all.monitors, req.id, "signal monitor") : null;
      checkRevision(req.id || "signal monitor", req.expectedRevision, cur?.revision ?? 0);
      const next = create(GtmSignalMonitorSchema, {
        ...(cur ?? { id: nextId("signal-monitor"), createdBy: GTM_SAMPLE_PERSON, createdByKind: GtmActorKind.PERSON, createdAt: nowTs() }),
        name: req.name, briefMd: req.briefMd, queries: req.queries, excludeTerms: req.excludeTerms, minScore: req.minScore ?? 0.6,
        campaignId: req.campaignId, status: req.status || cur?.status || GtmSignalMonitorStatus.PAUSED,
        updatedBy: GTM_SAMPLE_PERSON, updatedByKind: GtmActorKind.PERSON, revision: (cur?.revision ?? 0) + 1, updatedAt: nowTs(),
      });
      if (cur) all.monitors[all.monitors.indexOf(cur)] = next;
      else all.monitors.push(next);
      return { monitor: next };
    },
    deleteSignalMonitor: (req) => {
      org(req.orgId);
      const all = signalState();
      const cur = find(all.monitors, req.id, "signal monitor");
      all.monitors.splice(all.monitors.indexOf(cur), 1);
      all.signals = all.signals.map((x) => (x.monitorId === cur.id ? create(GtmSignalSchema, { ...x, monitorId: "" }) : x));
      return {};
    },
    listSignals: (req) => {
      org(req.orgId);
      const all = signalState().signals;
      const since = req.since ? timestampMs(req.since) : undefined;
      const rows = all
        .filter((x) => {
          if (req.statuses.length ? !req.statuses.includes(x.status) : x.status === GtmSignalStatus.BELOW_THRESHOLD) return false;
          if (req.sources.length && !req.sources.includes(x.source)) return false;
          if (req.monitorId !== undefined && x.monitorId !== req.monitorId) return false;
          if (req.minScore !== undefined && (x.score === undefined || x.score < req.minScore)) return false;
          if (since !== undefined && x.createdAt && timestampMs(x.createdAt) < since) return false;
          return true;
        })
        .sort((a, b) => (b.score ?? -1) - (a.score ?? -1) || ms(b.createdAt) - ms(a.createdAt));
      const { rows: out, next } = page(rows, req.pageSize, 50, req.pageToken);
      return { signals: out, nextPageToken: next, newCount: BigInt(all.filter((x) => x.status === GtmSignalStatus.NEW).length) };
    },
    getSignal: (req) => ({ signal: signal(req.orgId, req.id) }),
    updateSignal: (req) => {
      const cur = signal(req.orgId, req.id);
      checkRevision(req.id, req.expectedRevision, cur.revision);
      const status = req.status ?? cur.status;
      if (req.status === GtmSignalStatus.BELOW_THRESHOLD) throw invalid("status", "not a person's to set");
      if (status === GtmSignalStatus.REPLIED && !(req.repliedUrl || cur.repliedUrl)) throw invalid("replied_url", "required to mark it replied");
      if (req.repliedUrl && !/^https:\/\/.+$/.test(req.repliedUrl)) throw invalid("replied_url", "an https URL");
      if (req.contactId) find(pros(req.orgId).contacts, req.contactId, "contact");
      if (req.itemId) item(req.orgId, req.itemId);
      const moved = req.status !== undefined && req.status !== cur.status;
      const next = create(GtmSignalSchema, {
        ...cur, status,
        repliedUrl: status === GtmSignalStatus.REPLIED ? req.repliedUrl || cur.repliedUrl : "",
        dismissReason: status === GtmSignalStatus.DISMISSED ? req.dismissReason || cur.dismissReason : "",
        contactId: req.contactId ?? cur.contactId, itemId: req.itemId ?? cur.itemId,
        ...(moved ? { decidedBy: status === GtmSignalStatus.NEW ? "" : GTM_SAMPLE_PERSON, decidedAt: status === GtmSignalStatus.NEW ? undefined : nowTs() } : {}),
        revision: cur.revision + 1, updatedAt: nowTs(),
      });
      put(signalState().signals, next);
      return { signal: next };
    },
    createSignal: (req) => {
      org(req.orgId);
      if (!/^https:\/\/.+$/.test(req.url)) throw invalid("url", "an https URL");
      const all = signalState();
      const had = all.signals.find((x) => x.source === GtmSignalSource.MANUAL && x.url === req.url);
      if (had) return { signal: had, created: false };
      const next = create(GtmSignalSchema, {
        id: nextId("signal"), source: GtmSignalSource.MANUAL, externalId: `manual:${all.signals.length + 1}`, url: req.url,
        kind: req.kind, whereLabel: req.whereLabel, author: req.author, title: req.title, excerpt: req.excerpt, postedAt: req.postedAt,
        draftKind: GtmSignalDraftKind.REPLY, status: GtmSignalStatus.NEW, createdBy: GTM_SAMPLE_PERSON, createdByKind: GtmActorKind.PERSON,
        revision: 1, createdAt: nowTs(), updatedAt: nowTs(),
      });
      put(all.signals, next);
      return { signal: next, created: true };
    },
    // ── Events ───────────────────────────────────────────────────────────────
    // A person's calls only: no seeded confs.tech sources, no finder.
    updateGtmEventPreferences: (req) => {
      org(req.orgId);
      checkRevision("settings", req.expectedRevision, gtmSettings?.revision ?? 0);
      if ((req.preferences?.homeLatitude === undefined) !== (req.preferences?.homeLongitude === undefined)) throw invalid("preferences", "both a latitude and a longitude, or neither");
      gtmSettings = create(GtmSettingsSchema, {
        orgId: req.orgId, crmIncludeBodies: gtmSettings?.crmIncludeBodies ?? false, revision: (gtmSettings?.revision ?? 0) + 1,
        updatedBy: GTM_SAMPLE_PERSON, updatedAt: nowTs(), links: gtmSettings?.links, eventPreferences: req.preferences,
      });
      return { settings: gtmSettings };
    },
    listEvents: (req) => {
      org(req.orgId);
      const rows = events
        .filter((e) => {
          if (req.statuses.length && !req.statuses.includes(e.status)) return false;
          if (req.placement !== undefined && e.placement !== req.placement) return false;
          if (req.campaignId !== undefined && e.campaignId !== req.campaignId) return false;
          if (req.cfpBefore && !(e.cfpDeadline && e.cfpDeadline < req.cfpBefore)) return false;
          const last = e.endsOn || e.startsOn;
          if (req.from && last < req.from) return false;
          if (req.to && e.startsOn >= req.to) return false;
          return true;
        })
        .sort((a, b) => a.startsOn.localeCompare(b.startsOn) || a.name.localeCompare(b.name));
      const { rows: out, next } = page(rows, req.pageSize, 100, req.pageToken);
      return { events: out, nextPageToken: next };
    },
    getEvent: (req) => {
      const event = gtmEvent(req.orgId, req.id);
      return {
        event,
        contacts: eventContacts.filter((c) => c.eventId === event.id),
        itemIds: org(req.orgId).items.filter((i) => i.eventId === event.id).map((i) => i.id),
      };
    },
    upsertEvent: (req) => {
      org(req.orgId);
      checkDate("starts_on", req.startsOn);
      checkDate("ends_on", req.endsOn);
      checkDate("cfp_deadline", req.cfpDeadline);
      if (req.endsOn && req.endsOn < req.startsOn) throw invalid("ends_on", "before starts_on");
      const cur = req.id ? gtmEvent(req.orgId, req.id) : null;
      checkRevision(req.id || "event", req.expectedRevision, cur?.revision ?? 0);
      const { $typeName: _t, $unknown: _u, orgId: _o, id: _i, expectedRevision: _r, status, sourceKind, sourceRef, ...fields } = req;
      const next = create(GtmEventSchema, {
        ...(cur ?? { id: nextId("event"), orgId: req.orgId, status: status || GtmEventStatus.CONSIDERING, sourceKind: sourceKind || GtmEventSourceKind.PERSON, sourceRef, createdBy: GTM_SAMPLE_PERSON, createdByKind: GtmActorKind.PERSON, createdAt: nowTs() }),
        ...fields,
        endsOn: fields.endsOn || fields.startsOn,
        placement: fields.placement || GtmEventPlacement.UNKNOWN,
        updatedBy: GTM_SAMPLE_PERSON, updatedByKind: GtmActorKind.PERSON, revision: (cur?.revision ?? 0) + 1, updatedAt: nowTs(),
      });
      put(events, next);
      return { event: next, created: !cur };
    },
    setEventStatus: (req) => {
      const cur = gtmEvent(req.orgId, req.id);
      checkRevision(req.id, req.expectedRevision, cur.revision);
      const next = create(GtmEventSchema, {
        ...cur, status: req.status, statusReason: req.reason, statusChangedBy: GTM_SAMPLE_PERSON, statusChangedByKind: GtmActorKind.PERSON,
        statusChangedAt: nowTs(), revision: cur.revision + 1, updatedAt: nowTs(),
      });
      put(events, next);
      return { event: next };
    },
    deleteEvent: (req) => {
      const cur = gtmEvent(req.orgId, req.id);
      events.splice(events.indexOf(cur), 1);
      for (let i = eventContacts.length - 1; i >= 0; i--) if (eventContacts[i]!.eventId === cur.id) eventContacts.splice(i, 1);
      return {};
    },
    addEventContacts: (req) => {
      const event = gtmEvent(req.orgId, req.eventId);
      const all = pros(req.orgId);
      const out = req.contacts.map((input) => {
        const contact = find(all.contacts, input.contactId, "contact");
        const at = eventContacts.findIndex((c) => c.eventId === event.id && c.contactId === contact.id);
        const cur = at >= 0 ? eventContacts[at] : undefined;
        const next = create(GtmEventContactSchema, {
          ...(cur ?? { eventId: event.id, contactId: contact.id, createdBy: GTM_SAMPLE_PERSON, createdByKind: GtmActorKind.PERSON, createdAt: nowTs() }),
          role: input.role || GtmEventContactRole.MET, noteMd: input.noteMd, updatedBy: GTM_SAMPLE_PERSON, revision: (cur?.revision ?? 0) + 1, updatedAt: nowTs(),
          contactName: contact.name, contactEmail: contact.email,
        });
        if (at >= 0) eventContacts[at] = next;
        else eventContacts.push(next);
        return next;
      });
      return { contacts: out };
    },
    removeEventContact: (req) => {
      gtmEvent(req.orgId, req.eventId);
      const at = eventContacts.findIndex((c) => c.eventId === req.eventId && c.contactId === req.contactId);
      if (at < 0) throw notFound("event contact");
      eventContacts.splice(at, 1);
      return {};
    },
    listEventSources: (req) => {
      org(req.orgId);
      return { sources: [...eventSources] };
    },
    upsertEventSource: (req) => {
      org(req.orgId);
      if (![GtmEventSourceKind.CONFS_TECH, GtmEventSourceKind.ICAL, GtmEventSourceKind.RSS].includes(req.kind)) throw invalid("kind", "CONFS_TECH, ICAL or RSS");
      if (!/^https:\/\/.+$/.test(req.url)) throw invalid("url", "an https URL");
      const cur = req.id ? find(eventSources, req.id, "event source") : null;
      checkRevision(req.id || "event source", req.expectedRevision, cur?.revision ?? 0);
      const next = create(GtmEventSourceSchema, {
        ...(cur ?? { id: nextId("event-source"), createdBy: GTM_SAMPLE_PERSON, createdAt: nowTs() }),
        kind: req.kind, url: req.url, label: req.label, enabled: req.enabled, revision: (cur?.revision ?? 0) + 1, updatedAt: nowTs(),
      });
      if (cur) eventSources[eventSources.indexOf(cur)] = next;
      else eventSources.push(next);
      return { source: next };
    },
    deleteEventSource: (req) => {
      org(req.orgId);
      const cur = find(eventSources, req.id, "event source");
      eventSources.splice(eventSources.indexOf(cur), 1);
      return {};
    },
    // ── Positioning ──────────────────────────────────────────────────────────
    getPositioning: (req) => ({ positioning: org(req.orgId).positioning }),
    updatePositioning: (req) => {
      const current = org(req.orgId).positioning;
      checkRevision("positioning", req.expectedRevision, current.revision);
      checkBusiness(req.businessType, req.businessModels);
      // The update replaces the whole record, its business profile included: a caller reads, modifies and writes.
      return { positioning: writePositioning(req.orgId, req, 0) };
    },
    listPositioningRevisions: (req) => {
      const rows = [...org(req.orgId).positioningRevisions].sort((a, b) => b.revision - a.revision);
      const { rows: revisions, next } = page(rows, req.pageSize, 20, req.pageToken);
      return { revisions, nextPageToken: next };
    },
    restorePositioningRevision: (req) => {
      const all = org(req.orgId);
      checkRevision("positioning", req.expectedRevision, all.positioning.revision);
      const rev = all.positioningRevisions.find((r) => r.revision === req.revision);
      if (!rev) throw notFound("positioning revision");
      // A restore never rewinds: it writes the recorded snapshot back as a new revision.
      return { positioning: writePositioning(req.orgId, rev, rev.revision) };
    },
    getFirstPartySources: (req) => ({ sources: org(req.orgId).firstPartySources }),
    updateFirstPartySources: (req) => {
      const all = org(req.orgId);
      checkRevision("first-party sources", req.expectedRevision, all.firstPartySources.revision);
      const norm = (field: "domains" | "repos", vs: string[]) => [...new Set(vs.filter((v) => v.trim()).map((v) => normalizeSource(field, v)))];
      const names = [...new Map(req.productNames.map((n) => n.trim().replace(/\s+/g, " ")).filter(Boolean).map((n) => [n.toLowerCase(), n] as const)).values()];
      all.firstPartySources = create(GtmFirstPartySourcesSchema, {
        orgId: req.orgId, domains: norm("domains", req.domains), repos: norm("repos", req.repos), productNames: names,
        revision: all.firstPartySources.revision + 1, updatedBy: GTM_SAMPLE_PERSON, updatedByKind: GtmActorKind.PERSON, updatedAt: nowTs(),
      });
      return { sources: all.firstPartySources };
    },

    // ── Claims ───────────────────────────────────────────────────────────────
    listClaims: (req) => {
      const search = req.search?.toLowerCase();
      const rows = org(req.orgId).claims
        .filter((c) => (req.status === undefined || c.status === req.status) && (req.category === undefined || c.category === req.category) && (!search || c.text.toLowerCase().includes(search)))
        .sort(byCreated);
      const { rows: claims, next } = page(rows, req.pageSize, 200, req.pageToken);
      return { claims, nextPageToken: next };
    },
    upsertClaim: (req) => {
      const all = org(req.orgId);
      const existing = req.id ? all.claims.find((c) => c.id === req.id) : undefined;
      if (req.id && !existing) throw notFound("claim");
      if (existing) checkRevision(req.id, req.expectedRevision, existing.revision);
      if (existing && ((req.text !== undefined && req.text !== existing.text) || (req.category !== undefined && req.category !== existing.category))) {
        throw new ConnectError("a claim's text and category are fixed; retire it and add a new one", Code.InvalidArgument);
      }
      if (!existing && (!req.text || req.category === undefined)) throw new ConnectError("a new claim needs its text and category", Code.InvalidArgument);

      const text = existing?.text ?? req.text ?? "";
      const category = existing?.category ?? req.category ?? GtmClaimCategory.CAPABILITY;
      const status = req.status ?? existing?.status ?? GtmClaimStatus.UNVERIFIED;
      const sourceUrl = req.sourceUrl ?? existing?.sourceUrl ?? "";
      const sourceKind = req.sourceKind ?? existing?.sourceKind ?? GtmClaimSourceKind.UNSPECIFIED;
      const excerpt = req.excerpt ?? existing?.excerpt ?? "";
      if (excerpt.length > MAX_EXCERPT_LEN) throw invalid("excerpt", `at most ${MAX_EXCERPT_LEN} characters`);
      if (status === GtmClaimStatus.SOURCED) checkSourced(sourceUrl, sourceKind, excerpt, all.firstPartySources);

      const textNorm = text.toLowerCase().replace(/\s+/g, " ").trim();
      if (all.claims.some((c) => c.id !== existing?.id && c.textNorm === textNorm)) throw new ConnectError("the org already holds this claim", Code.AlreadyExists);

      const verifying = status === GtmClaimStatus.VERIFIED && existing?.status !== GtmClaimStatus.VERIFIED;
      if (status === GtmClaimStatus.VERIFIED) {
        if (!sourceUrl || sourceKind === GtmClaimSourceKind.UNSPECIFIED) throw new ConnectError("a verified claim needs its evidence: a source and its kind", Code.InvalidArgument);
        if (category === GtmClaimCategory.COMPARISON && sourceKind !== GtmClaimSourceKind.PRIMARY_THIRD_PARTY) {
          throw new ConnectError("a claim about another company is verified only by a source of theirs", Code.InvalidArgument);
        }
      }

      const next = create(GtmClaimSchema, {
        // The shop's writer is a person: the fixture never acts as an agent.
        ...(existing ?? { id: nextId("gtm-claim"), orgId: req.orgId, createdAt: nowTs(), createdByKind: GtmActorKind.PERSON }),
        text, textNorm, category, status, sourceUrl, sourceKind, excerpt,
        verifiedAt: status !== GtmClaimStatus.VERIFIED ? undefined : verifying ? nowTs() : existing?.verifiedAt,
        verifiedBy: status !== GtmClaimStatus.VERIFIED ? "" : verifying ? GTM_SAMPLE_PERSON : (existing?.verifiedBy ?? ""),
        // The shop's verifier is a person, vouching.
        verifiedByKind: status !== GtmClaimStatus.VERIFIED ? GtmActorKind.UNSPECIFIED : verifying ? GtmActorKind.PERSON : (existing?.verifiedByKind ?? GtmActorKind.UNSPECIFIED),
        verificationMethod:
          status !== GtmClaimStatus.VERIFIED ? GtmVerificationMethod.UNSPECIFIED : verifying ? GtmVerificationMethod.PERSON : (existing?.verificationMethod ?? GtmVerificationMethod.UNSPECIFIED),
        expiresOrRecheckAt: req.clearExpiresOrRecheckAt ? undefined : (req.expiresOrRecheckAt ?? existing?.expiresOrRecheckAt),
        notes: req.notes ?? existing?.notes ?? "",
        revision: (existing?.revision ?? 0) + 1,
        updatedAt: nowTs(),
      });
      put(all.claims, next);
      return { claim: next, created: !existing };
    },
    // The preview has no Go renderer: a plain stand-in deck, one escaped text block per slide, so the item drawer's
    // frame and slide count work (internal/gtm/deck is the real one).
    renderDeck: (req) => {
      org(req.orgId);
      const slides = req.bodyMd.replace(/\r\n/g, "\n").split(/\n---\n/).map((s) => s.trim()).filter(Boolean);
      if (slides.length === 0) throw invalid("body_md", "it has no slides");
      const esc = (s: string) => s.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
      const html = `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'"><title>${esc(req.title)}</title></head><body style="font-family:system-ui;margin:0">${slides
        .map((s, i) => `<section style="padding:2rem;border-bottom:1px solid #ddd"><pre style="white-space:pre-wrap">${esc(s)}</pre><small>${i + 1} / ${slides.length} (sample preview)</small></section>`)
        .join("")}</body></html>`;
      return { html, slideCount: slides.length, renderVersion: "fixture" };
    },
    checkClaims: (req) => {
      const findings = checkClaims(req.text, org(req.orgId).claims, demoNow());
      return { findings, blocking: findings.some((f) => f.blocking) };
    },

    // ── Recorded metrics (gtm_metrics.proto) ─────────────────────────────────
    listMetricSnapshots: (req) => {
      const key = req.metricKey?.trim().toLowerCase();
      const rows = org(req.orgId).metrics
        .filter((m) => (!key || m.metricKey === key) && (req.status !== undefined ? m.status === req.status : req.includeRetired || m.status !== GtmMetricSnapshotStatus.RETIRED))
        .filter((m) => (!req.from || m.periodEnd >= req.from) && (!req.to || m.periodStart <= req.to))
        .sort((a, b) => b.periodEnd.localeCompare(a.periodEnd) || a.metricKey.localeCompare(b.metricKey));
      const { rows: snapshots, next } = page(rows, req.pageSize, 200, req.pageToken);
      return { snapshots, nextPageToken: next };
    },
    upsertMetricSnapshot: (req) => {
      const all = org(req.orgId);
      const existing = req.id ? all.metrics.find((m) => m.id === req.id) : undefined;
      if (req.id && !existing) throw notFound("metric snapshot");
      if (existing) checkRevision(req.id, req.expectedRevision, existing.revision);
      const metricKey = existing?.metricKey ?? (req.metricKey ?? "").trim().toLowerCase().split(/[\s-]+/).join("_");
      const periodStart = existing?.periodStart ?? req.periodStart ?? "";
      const periodEnd = existing?.periodEnd ?? req.periodEnd ?? "";
      if (!existing && (!/^[a-z][a-z0-9_]{0,63}$/.test(metricKey) || !periodStart || !periodEnd || req.value === undefined)) {
        throw new ConnectError("a new value needs its metric, period and value", Code.InvalidArgument);
      }
      if (periodEnd < periodStart) throw invalid("period_end", "must not be before period_start");
      if (!existing && req.status === GtmMetricSnapshotStatus.RETIRED) throw invalid("status", "a new snapshot cannot be retired");
      // The shop's writer is a person: their record is verified unless they say otherwise.
      const status = req.status ?? existing?.status ?? GtmMetricSnapshotStatus.VERIFIED;
      const live = (m: GtmMetricSnapshot) => m.status !== GtmMetricSnapshotStatus.RETIRED;
      if (status !== GtmMetricSnapshotStatus.RETIRED && all.metrics.some((m) => m.id !== existing?.id && live(m) && m.metricKey === metricKey && m.periodStart === periodStart && m.periodEnd === periodEnd)) {
        throw new ConnectError("this metric already has a value for this period; change that one or retire it first", Code.AlreadyExists);
      }
      const value = req.value ?? existing?.value ?? 0;
      const verifying = status === GtmMetricSnapshotStatus.VERIFIED && (existing?.status !== GtmMetricSnapshotStatus.VERIFIED || value !== existing?.value);
      const next = create(GtmMetricSnapshotSchema, {
        ...(existing ?? { id: nextId("gtm-metric"), orgId: req.orgId, metricKey, periodStart, periodEnd, recordedBy: GTM_SAMPLE_PERSON, recordedByKind: GtmActorKind.PERSON, createdAt: nowTs() }),
        value, status,
        unit: req.unit ?? existing?.unit ?? "",
        source: req.source ?? existing?.source ?? "",
        notes: req.notes ?? existing?.notes ?? "",
        verifiedBy: status !== GtmMetricSnapshotStatus.VERIFIED ? "" : verifying ? GTM_SAMPLE_PERSON : (existing?.verifiedBy ?? ""),
        verifiedAt: status !== GtmMetricSnapshotStatus.VERIFIED ? undefined : verifying ? nowTs() : existing?.verifiedAt,
        revision: (existing?.revision ?? 0) + 1,
        updatedAt: nowTs(),
      });
      put(all.metrics, next);
      return { snapshot: next, created: !existing };
    },

    // ── Voice and messaging ──────────────────────────────────────────────────
    getStyleGuides: (req) => {
      const guides = voiceOf(req.orgId).guides.filter((g) => req.scope === undefined || g.scope === req.scope);
      return { guides: [...guides].sort((a, b) => SCOPE_ORDER.indexOf(a.scope) - SCOPE_ORDER.indexOf(b.scope) || a.scopeRef.localeCompare(b.scopeRef)) };
    },
    updateStyleGuide: (req) => {
      const v = voiceOf(req.orgId);
      checkScopeRef(req.orgId, req.scope, req.scopeRef);
      if (req.guideMd.length > MAX_GUIDE_LEN) throw invalid("guide_md", `at most ${MAX_GUIDE_LEN} characters`);
      const existing = v.guides.find((g) => g.scope === req.scope && g.scopeRef === req.scopeRef);
      checkRevision(existing?.id ?? req.scopeRef, req.expectedRevision, existing?.revision ?? 0);
      const next = create(GtmStyleGuideSchema, {
        ...(existing ?? { id: nextId("gtm-guide"), orgId: req.orgId, scope: req.scope, scopeRef: req.scopeRef, createdBy: GTM_SAMPLE_PERSON, createdAt: nowTs() }),
        guideMd: req.guideMd, revision: (existing?.revision ?? 0) + 1, updatedBy: GTM_SAMPLE_PERSON, updatedAt: nowTs(),
      });
      put(v.guides, next);
      return { guide: next, created: !existing };
    },
    listAngles: (req) => ({
      angles: voiceOf(req.orgId).angles
        .filter((a) => req.status === undefined || a.status === req.status)
        .sort((a, b) => a.key.localeCompare(b.key))
        .map((a) => angleView(req.orgId, a)),
    }),
    getAngle: (req) => ({ angle: angleView(req.orgId, angleRow(req.orgId, req.id)) }),
    createAngle: (req) => {
      const v = voiceOf(req.orgId);
      if (!ANGLE_KEY.test(req.key)) throw invalid("key", "a slug");
      if (!req.name.trim()) throw invalid("name", "required");
      checkLines("key_points", req.keyPoints);
      checkLines("dos", req.dos);
      checkLines("donts", req.donts);
      checkProofs(req.orgId, req.claimIds);
      if (v.angles.some((a) => a.key === req.key)) throw new ConnectError("an angle with this key already exists", Code.AlreadyExists);
      const created = create(GtmAngleSchema, {
        id: nextId("gtm-angle"), orgId: req.orgId, key: req.key, name: req.name, audienceMd: req.audienceMd,
        keyPoints: req.keyPoints, dos: req.dos, donts: req.donts, status: req.status ?? GtmAngleStatus.DRAFT, source: GtmAngleSource.PERSON,
        revision: 1, createdBy: GTM_SAMPLE_PERSON, updatedBy: GTM_SAMPLE_PERSON, createdAt: nowTs(), updatedAt: nowTs(),
      });
      put(v.angles, created);
      v.proofs.set(created.id, [...req.claimIds]);
      return { angle: angleView(req.orgId, created) };
    },
    updateAngle: (req) => {
      const v = voiceOf(req.orgId);
      const current = angleRow(req.orgId, req.id);
      checkRevision(req.id, req.expectedRevision, current.revision);
      if (req.name !== undefined && !req.name.trim()) throw invalid("name", "required");
      if (req.keyPoints) checkLines("key_points", req.keyPoints.values);
      if (req.dos) checkLines("dos", req.dos.values);
      if (req.donts) checkLines("donts", req.donts.values);
      if (req.claimIds) checkProofs(req.orgId, req.claimIds.values);
      const next = create(GtmAngleSchema, {
        ...current,
        name: req.name ?? current.name, audienceMd: req.audienceMd ?? current.audienceMd,
        keyPoints: req.keyPoints?.values ?? current.keyPoints, dos: req.dos?.values ?? current.dos, donts: req.donts?.values ?? current.donts,
        status: req.status ?? current.status, revision: current.revision + 1, updatedBy: GTM_SAMPLE_PERSON, updatedAt: nowTs(),
      });
      put(v.angles, next);
      if (req.claimIds) v.proofs.set(next.id, [...req.claimIds.values]);
      return { angle: angleView(req.orgId, next) };
    },
    getCampaignDefaultAngle: (req) => {
      const pick = pickOf(req.orgId, req.campaignId);
      return { campaignId: req.campaignId, angle: pick?.angleId ? angleView(req.orgId, angleRow(req.orgId, pick.angleId)) : undefined, revision: pick?.revision ?? 0 };
    },
    setCampaignDefaultAngle: (req) => {
      const pick = pickOf(req.orgId, req.campaignId);
      checkRevision(req.campaignId, req.expectedRevision, pick?.revision ?? 0);
      const picks = voiceOf(req.orgId).picks;
      if (!req.angleId) {
        const revision = pick ? pick.revision + 1 : 0;
        if (pick) picks.set(req.campaignId, { angleId: "", revision });
        return { campaignId: req.campaignId, revision };
      }
      const a = angleRow(req.orgId, req.angleId);
      if (a.status === GtmAngleStatus.ARCHIVED) throw precondition("the angle is archived; pick an active or draft angle");
      const revision = (pick?.revision ?? 0) + 1;
      picks.set(req.campaignId, { angleId: a.id, revision });
      return { campaignId: req.campaignId, angle: angleView(req.orgId, a), revision };
    },
    getDraftingBrief: (req) => {
      const all = org(req.orgId);
      const v = voiceOf(req.orgId);
      const it = req.itemId ? item(req.orgId, req.itemId) : undefined;
      if (it && req.campaignId && req.campaignId !== it.campaignId) throw invalid("campaign_id", "not the item's campaign");
      const campaignId = it ? it.campaignId : req.campaignId;
      const c = campaignId ? campaign(req.orgId, campaignId) : undefined;
      const channelId = req.channelId || it?.channelId || "";
      const ch = channelId ? channel(req.orgId, channelId) : undefined;
      const format = req.format || (it ? formatName(it.format) : "");
      const pick = c ? v.picks.get(c.id) : undefined;
      const angleFrom = pick ? "campaign" : "";
      const a = pick ? v.angles.find((x) => x.id === pick.angleId) : undefined;
      const served = a && (a.status === GtmAngleStatus.ACTIVE || (a.status === GtmAngleStatus.DRAFT && c?.status === GtmCampaignStatus.DRAFT)) ? a : undefined;
      const refs: [GtmStyleScope, string, string][] = [[GtmStyleScope.ORG, "", "Org voice"]];
      if (ch) refs.push([GtmStyleScope.CHANNEL, ch.id, `Channel: ${ch.name}`]);
      if (format) refs.push([GtmStyleScope.FORMAT, format, `Format: ${format.replace("GTM_ITEM_FORMAT_", "")}`]);
      if (served) refs.push([GtmStyleScope.ANGLE, served.id, `Angle: ${served.name}`]);
      const guides: GtmBriefGuide[] = refs.flatMap(([scope, scopeRef, label]) => {
        const g = v.guides.find((x) => x.scope === scope && x.scopeRef === scopeRef && x.guideMd.trim() !== "");
        return g ? [create(GtmBriefGuideSchema, { scope, scopeRef, label, guideMd: g.guideMd })] : [];
      });
      return {
        brief: {
          note: BRIEF_NOTE, guides,
          angle: served ? angleView(req.orgId, served) : undefined, angleFrom: served ? angleFrom : "", angleNote: a && !served ? ANGLE_NOT_ACTIVE : "",
          positioningMd: all.positioning.positioningMd, audiences: all.positioning.audiences,
          channel: ch ? { id: ch.id, key: ch.key, name: ch.name, manualInstructionsMd: ch.manualInstructionsMd } : undefined,
          format,
        },
      };
    },
    // ── Linked workflows ─────────────────────────────────────────────────────
    listCampaignWorkflows: (req) => {
      campaign(req.orgId, req.campaignId);
      return { workflows: workflows(req.orgId).links.filter((l) => l.campaignId === req.campaignId) };
    },
    linkCampaignWorkflow: (req) => {
      campaign(req.orgId, req.campaignId);
      if (!req.workflowId) throw invalid("workflow_id", "required");
      if (req.purpose === GtmWorkflowPurpose.UNSPECIFIED) throw invalid("purpose", "required");
      const state = workflows(req.orgId);
      const existing = state.links.find((l) => l.campaignId === req.campaignId && l.workflowId === req.workflowId);
      if (existing) return { workflow: existing, created: false };
      const link = create(GtmCampaignWorkflowSchema, {
        id: nextId("gtm-link"), orgId: req.orgId, campaignId: req.campaignId, workflowId: req.workflowId,
        workflowName: req.workflowId, workflowSlug: req.workflowId, workflowOwnerId: APP_USER.id,
        // createdBy is a display name; the owner is the user's id (the page compares it with the signed-in user's).
        purpose: req.purpose, label: req.label, createdBy: GTM_SAMPLE_PERSON, createdAt: nowTs(), complete: false,
      });
      state.links.push(link);
      return { workflow: link, created: true };
    },
    unlinkCampaignWorkflow: (req) => {
      const state = workflows(req.orgId);
      const at = state.links.findIndex((l) => l.campaignId === req.campaignId && l.workflowId === req.workflowId);
      if (at < 0) throw notFound("campaign workflow");
      state.links.splice(at, 1);
      return {};
    },
    listWorkflowTemplates: (req) => ({
      templates: workflows(req.orgId).templates.filter((t) => req.purpose === undefined || t.purpose === req.purpose).sort((a, b) => a.key.localeCompare(b.key)),
    }),
    getWorkflowTemplate: (req) => ({ template: template(req.orgId, req.key) }),
    upsertWorkflowTemplate: (req) => {
      const state = workflows(req.orgId);
      const existing = req.id ? state.templates.find((t) => t.id === req.id) : undefined;
      if (req.id && !existing) throw notFound("workflow template");
      if (existing) checkRevision(req.id, req.expectedRevision, existing.revision);
      if (!existing && (!req.key || !req.name || req.purpose === undefined || !req.definition)) throw invalid("key", "a new template needs its key, name, purpose and definition");
      if (!existing && state.templates.some((t) => t.key === req.key)) throw new ConnectError("a workflow template with this key exists", Code.AlreadyExists);
      const needsMcp = req.needsMcp ?? existing?.needsMcp ?? false;
      const next = create(GtmWorkflowTemplateSchema, {
        ...(existing ?? { id: nextId("gtm-wft"), orgId: req.orgId, key: req.key, createdAt: nowTs(), available: true }),
        name: req.name ?? existing?.name ?? "",
        purpose: req.purpose ?? existing?.purpose ?? GtmWorkflowPurpose.OTHER,
        descriptionMd: req.descriptionMd ?? existing?.descriptionMd ?? "",
        definition: req.definition ?? existing?.definition ?? "",
        source: GtmWorkflowTemplateSource.PERSON,
        needsMcp,
        needsMachine: needsMcp || (req.needsMachine ?? existing?.needsMachine ?? false),
        defaultMachinePoolId: req.defaultMachinePoolId ?? existing?.defaultMachinePoolId ?? "",
        revision: (existing?.revision ?? 0) + 1,
        updatedBy: GTM_SAMPLE_PERSON,
        updatedAt: nowTs(),
      });
      put(state.templates, next);
      return { template: next, created: !existing };
    },
  });
}

// ── CheckClaims ──────────────────────────────────────────────────────────────

/** The rules, in the order findings are reported. Each finds the risky words in a text. */
const RULES: { kind: string; pattern: RegExp }[] = [
  { kind: "price", pattern: /\$\d[\d,]*(?:\.\d+)?(?:\/(?:mo|month|yr|year))?/g },
  { kind: "percent", pattern: /\b\d+(?:\.\d+)?\s?%/g },
  { kind: "duration", pattern: /\b(?:(?:under|within|less than|in)\s+(?:\d+|an?|one)\s+(?:seconds?|minutes?|hours?|days?)|\d+\s?(?:seconds?|minutes?|hours?|days?))\b/gi },
  { kind: "free", pattern: /\bfree\b/gi },
  { kind: "superlative", pattern: /\b(?:fastest|best|#1)\b/gi },
  { kind: "absolute", pattern: /\b(?:never|always)\b/gi },
];

/** The sentence of `text` that holds the character at `index`. */
function sentenceAt(text: string, index: number): string {
  let start = 0;
  for (const m of text.matchAll(/[.!?](?=\s|$)|\n/g)) {
    const end = m.index + 1;
    if (end <= index) start = end;
    else return text.slice(start, end).trim();
  }
  return text.slice(start).trim();
}

const rank = (claim: GtmClaim, now: number): number => {
  if (claim.status !== GtmClaimStatus.VERIFIED && claim.status !== GtmClaimStatus.SOURCED) return claim.status === GtmClaimStatus.UNVERIFIED ? 1 : 0;
  if (claim.expiresOrRecheckAt && ms(claim.expiresOrRecheckAt) < now) return 2;
  return claim.status === GtmClaimStatus.VERIFIED ? 4 : 3;
};

/**
 * A deterministic stand-in for the registry check: every risky mention is
 * matched against the claims whose text contains it, preferring a verified
 * claim whose recheck is not overdue. Verified matches do not block, nor does
 * a sourced one about the product itself; a sourced match about another
 * company (a COMPARISON claim), an unverified, retired or overdue match, and
 * a mention no claim holds, do.
 */
export function checkClaims(text: string, claims: readonly GtmClaim[], now: number): GtmClaimFinding[] {
  const findings: GtmClaimFinding[] = [];
  const seen = new Set<string>();
  for (const { kind, pattern } of RULES) {
    for (const m of text.matchAll(pattern)) {
      const mention = m[0].trim();
      const key = `${kind}:${mention.toLowerCase()}`;
      if (seen.has(key)) continue;
      seen.add(key);
      const context = sentenceAt(text, m.index);
      const needle = mention.toLowerCase();
      const best = claims.filter((c) => c.textNorm.includes(needle)).sort((a, b) => rank(b, now) - rank(a, now))[0];
      if (!best) {
        findings.push(create(GtmClaimFindingSchema, { kind: GtmClaimFindingKind.UNMATCHED_RISKY, mentionKind: kind, mention, context, blocking: true }));
        continue;
      }
      const level = rank(best, now);
      const claimClass = best.category === GtmClaimCategory.COMPARISON ? "comparison" : "first_party";
      const sourcedOk = level === 3 && claimClass === "first_party";
      const reason = level === 4 || sourcedOk ? ""
        : level === 3 ? `a sourced fact backs only first-party claims; a ${claimClass} claim needs a verified one`
        : level === 2 ? "recheck overdue" : best.status === GtmClaimStatus.RETIRED ? "retired" : "unverified";
      findings.push(
        create(GtmClaimFindingSchema, {
          kind: level === 4 ? GtmClaimFindingKind.MATCHED_VERIFIED : sourcedOk ? GtmClaimFindingKind.MATCHED_SOURCED : GtmClaimFindingKind.MATCHED_UNVERIFIED,
          mentionKind: kind, mention, context, claimId: best.id, claimText: best.text, reason, blocking: level !== 4 && !sourcedOk, claimClass,
        }),
      );
    }
  }
  return findings;
}

/** The sample signal inbox: a Hacker News monitor, and three signals a person has not answered yet. */
function sampleSignals(now: number): { monitors: GtmSignalMonitor[]; signals: GtmSignal[] } {
  const ago = (hours: number) => timestampFromMs(now - hours * 60 * MINUTE);
  const monitor = create(GtmSignalMonitorSchema, {
    id: "gtm-signal-monitor-subscriptions", name: "Coffee subscriptions for teams",
    briefMd: "People asking where to buy good coffee on a schedule: for an office, a remote team or themselves. Not espresso machine repairs.",
    queries: { hn: create(GtmSignalQueryListSchema, { queries: ["coffee subscription", "\"office coffee\""] }) },
    excludeTerms: ["hiring"], minScore: 0.6, status: GtmSignalMonitorStatus.ACTIVE,
    createdBy: GTM_SAMPLE_PERSON, createdByKind: GtmActorKind.PERSON, updatedBy: GTM_SAMPLE_PERSON, updatedByKind: GtmActorKind.PERSON,
    revision: 2, createdAt: ago(24 * 20), updatedAt: ago(24 * 3),
  });
  const found = { createdBy: "signal-watch", createdByKind: GtmActorKind.AGENT, revision: 1, status: GtmSignalStatus.NEW };
  const signals = [
    create(GtmSignalSchema, {
      ...found, id: "gtm-signal-hn-remote-team", monitorId: monitor.id, source: GtmSignalSource.HN, externalId: "hn:41230077",
      url: "https://news.ycombinator.com/item?id=41230077", kind: "story", whereLabel: "Hacker News", author: "quietbyte",
      title: "Ask HN: How does your remote team do coffee perks?",
      excerpt: "We used to have a good office machine. Now everyone is remote and the stipend just gets spent on whatever is at the store. Has anyone found a subscription that ships to each person?",
      postedAt: ago(5), score: 0.86, fit: true,
      why: "Asks for a per-person coffee subscription for a remote team: the Tasting Club ships exactly that.",
      draftMd: "- Ship to each person, not one office: what they asked for\n- A new origin each month gives the team something to talk about\n- Say you run a roastery; offer no discount code in the thread",
      draftKind: GtmSignalDraftKind.TALKING_POINTS, runId: "run-signal-watch-1", createdAt: ago(4), updatedAt: ago(4),
    }),
    create(GtmSignalSchema, {
      ...found, id: "gtm-signal-lobsters-pour-over", source: GtmSignalSource.LOBSTERS, externalId: "lobsters:c_k2x9ab",
      url: "https://lobste.rs/s/k2x9ab", kind: "comment", whereLabel: "lobste.rs/t/practices", author: "mtn_dev",
      title: "What's on your desk for long debugging sessions?",
      excerpt: "Pour-over with beans from wherever is cheapest. I'd pay more for something fresher if I didn't have to think about reordering.",
      postedAt: ago(30), score: 0.71, fit: true,
      why: "Would pay for fresher beans without reordering: a subscription answers it.",
      draftMd: "Same problem here, which is half of why we started roasting. A monthly bag roasted the week it ships keeps pour-over honest, and you never think about reordering. Happy to say more if useful.",
      draftKind: GtmSignalDraftKind.REPLY, runId: "run-signal-watch-0", createdAt: ago(28), updatedAt: ago(28),
    }),
    create(GtmSignalSchema, {
      id: "gtm-signal-manual-reddit", source: GtmSignalSource.MANUAL, externalId: "manual:1",
      url: "https://www.reddit.com/r/Coffee/comments/1h8qz3x/", kind: "story", whereLabel: "r/Coffee", author: "",
      title: "Gift idea: a coffee subscription that isn't all dark roast?",
      excerpt: "My dad drinks light roasts only. Every gift subscription I find is dark roast blends.",
      postedAt: ago(50), draftKind: GtmSignalDraftKind.REPLY, status: GtmSignalStatus.NEW,
      createdBy: GTM_SAMPLE_PERSON, createdByKind: GtmActorKind.PERSON, revision: 1, createdAt: ago(48), updatedAt: ago(48),
    }),
  ];
  return { monitors: [monitor], signals };
}
