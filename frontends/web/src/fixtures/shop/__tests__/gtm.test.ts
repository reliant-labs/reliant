// Copyright (c) 2026 Reliant Labs

/**
 * The GTM sample pack (handlers/reliant/gtm.ts, data/gtm.ts), over the same
 * read-only fixture transport the preview serves: the volumes the preview
 * promises, the reads' filters, the in-memory writes and their revision rule,
 * the org gate, and the deterministic claim check.
 */
import { timestampFromMs, timestampMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, createClient } from "@connectrpc/connect";
import { beforeEach, describe, expect, it } from "vitest";

import { ChatService } from "@/gen/reliant/v1/chat_pb";
import { GtmActorKind } from "@/gen/reliant/v1/gtm_common_pb";
import { GtmEventSourceKind, GtmEventStatus } from "@/gen/reliant/v1/gtm_events_pb";
import { GtmEmailDirection } from "@/gen/reliant/v1/gtm_outcomes_pb";
import { GtmSignalDraftKind, GtmSignalMonitorStatus, GtmSignalSource, GtmSignalStatus } from "@/gen/reliant/v1/gtm_signals_pb";
import { GtmAngleStatus, GtmStyleScope } from "@/gen/reliant/v1/gtm_voice_pb";
import {
  GtmAssetStatus,
  GtmAutoRuleKind,
  GtmBusinessModel,
  GtmBusinessType,
  GtmCampaignStatus,
  GtmChannelMode,
  GtmChannelSource,
  GtmClaimCategory,
  GtmClaimFindingKind,
  GtmClaimSourceKind,
  GtmClaimStatus,
  GtmConnectionState,
  GtmItemFormat,
  GtmItemStatus,
  GtmRevisionConflictSchema,
  GtmService,
  GtmStrategyCategory,
  GtmStrategySource,
  GtmStrategyStatus,
} from "@/gen/reliant/v1/gtm_pb";
import { GtmWorkflowPurpose } from "@/gen/reliant/v1/gtm_workflows_pb";
import { TriggerService } from "@/gen/reliant/v1/trigger_pb";
import { GtmCampaignStepKind, GtmCampaignStepStatus, GtmCampaignTemplateSource } from "@/gen/reliant/v1/gtm_steps_pb";
import { GtmProspectOutcome, GtmProspectStatus, GtmWorkSubjectKind } from "@/gen/reliant/v1/gtm_prospects_pb";

import { createFixtureTransport, defineFixturePack } from "../../transport";
import { shopAppPack } from "../app";
import { SHOP_OVERLAYS } from "../overlays";
import { GTM_CAMPAIGN_IDS, GTM_CATEGORY_LABELS, GTM_CHANNEL_IDS } from "../data/gtm";
import { GTM_BANK_SOURCE, GTM_BANK_SUBSET } from "../data/gtmLibrary.gen";
import { InboxItemKind, InboxService } from "@/gen/reliant/v1/inbox_pb";
import { GTM_ANSWERS } from "../handlers/reliant/gtmAccess";
import { SHOP_READ_ONLY_MESSAGE } from "../index";
import { DEMO_ORG, demoNow, resetDemoNowForTests } from "../shopStory";

// The 15th of a 31-day month, noon: the calendar's month is July 2026.
const NOW = new Date(2026, 6, 15, 12, 0, 0).getTime();

/** A fresh pack (and so a fresh in-memory store), served as the preview serves it. */
function gtmClient() {
  const transport = createFixtureTransport({ pack: shopAppPack({ now: NOW }), now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE });
  return createClient(GtmService, transport);
}

const org = { orgId: DEMO_ORG };
const WEEKLY_BOX = GTM_CAMPAIGN_IDS.weeklyBox;

/** Whole calendar days from the day `now` falls on to the day `at` falls on (negative: before). */
function daysFromToday(now: number, at: number): number {
  const day = (ms: number) => {
    const d = new Date(ms);
    return Date.UTC(d.getFullYear(), d.getMonth(), d.getDate());
  };
  return Math.round((day(at) - day(now)) / 86_400_000);
}

async function rejection(promise: Promise<unknown>): Promise<ConnectError> {
  try {
    await promise;
  } catch (e) {
    return ConnectError.from(e);
  }
  throw new Error("expected a rejection");
}

beforeEach(() => resetDemoNowForTests(NOW));

describe("the GTM sample pack", () => {
  it("answers every GtmService write the pack lists, and lists every write", () => {
    const writes = GtmService.methods.filter((m) => m.idempotency !== 1 /* NO_SIDE_EFFECTS */).map((m) => `reliant.v1.GtmService/${m.name}`);
    expect([...GTM_ANSWERS].sort()).toEqual(writes.sort());
  });

  it("keeps GTM, an early-access area, off in the shop world; the early-access overlay enables it for the shop user's org only", async () => {
    const client = gtmClient();
    expect((await client.getGtmAccess(org)).enabled).toBe(false);
    const pack = defineFixturePack({ name: "shop+early-access", extends: [shopAppPack({ now: NOW }), SHOP_OVERLAYS["early-access"]()] });
    const granted = createClient(GtmService, createFixtureTransport({ pack, now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE }));
    expect((await granted.getGtmAccess(org)).enabled).toBe(true);
    expect((await granted.getGtmAccess({ orgId: "org-someone-else" })).enabled).toBe(false);
    const inbox = createClient(InboxService, createFixtureTransport({ pack, now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE }));
    const waiting = (await inbox.listInbox({})).items.find((item) => item.kind === InboxItemKind.GTM_REVIEW);
    const attention = await client.getGtmAttention(org);
    expect(waiting?.payload.value).toMatchObject({ orgId: org.orgId, count: attention.inReview + attention.sendsInDoubt });
    // The rows are there either way: the gate is GetGtmAccess's alone.
    expect((await client.listStrategies(org)).strategies.length).toBeGreaterThan(0);
    expect((await rejection(client.listStrategies({ orgId: "org-someone-else" }))).code).toBe(Code.NotFound);
  });

  it("holds the sample volumes: 15 strategies, 2 campaigns, 9 channels, about 15-18 items around today, 2 assets, 25 bank entries, 8 claims", async () => {
    const client = gtmClient();
    const { strategies } = await client.listStrategies(org);
    expect(strategies.length).toBeGreaterThanOrEqual(15);
    // Every status a strategy can be in but ARCHIVED, and never the deprecated DRAFT; both sources.
    expect(new Set(strategies.map((s) => s.status))).toEqual(new Set([GtmStrategyStatus.PROPOSED, GtmStrategyStatus.ACTIVE, GtmStrategyStatus.DONE, GtmStrategyStatus.REJECTED]));
    expect(new Set(strategies.map((s) => s.source))).toEqual(new Set([GtmStrategySource.AGENT, GtmStrategySource.HUMAN]));
    // Newest first.
    expect(strategies.map((s) => timestampMs(s.createdAt!))).toEqual(strategies.map((s) => timestampMs(s.createdAt!)).sort((a, b) => b - a));
    const { campaigns } = await client.listCampaigns(org);
    expect(campaigns).toHaveLength(2);
    expect(campaigns.every((c) => strategies.some((s) => s.id === c.strategyId))).toBe(true);

    const { items } = await client.listItems(org);
    expect(items.length).toBeGreaterThanOrEqual(15);
    expect(items.length).toBeLessThanOrEqual(18);
    const scheduled = items.filter((i) => i.scheduledAt);
    expect(scheduled.length).toBeGreaterThanOrEqual(13);
    // From 10 days before today to 20 days after it.
    for (const i of scheduled) expect(daysFromToday(NOW, timestampMs(i.scheduledAt!))).toBeGreaterThanOrEqual(-10);
    for (const i of scheduled) expect(daysFromToday(NOW, timestampMs(i.scheduledAt!))).toBeLessThanOrEqual(20);
    expect(new Set(items.map((i) => i.format))).toContain(GtmItemFormat.EMAIL);

    expect((await client.listAssets({ ...org, itemId: "gtm-item-show-hn" })).assets).toHaveLength(1);
    expect((await client.listAssets({ ...org, campaignId: campaigns[0]!.id })).assets.length + (await client.listAssets({ ...org, campaignId: campaigns[1]!.id })).assets.length).toBe(1);

    const { entries } = await client.listStrategyLibrary(org);
    expect(entries).toHaveLength(25);
    expect(entries.every((e) => !/placeholder/i.test(e.name))).toBe(true);

    const { claims } = await client.listClaims(org);
    expect(claims).toHaveLength(8);
    expect(new Set(claims.map((c) => c.status))).toEqual(new Set([GtmClaimStatus.VERIFIED, GtmClaimStatus.UNVERIFIED, GtmClaimStatus.RETIRED]));

    const { positioning } = await client.getPositioning(org);
    expect(positioning?.positioningMd).not.toBe("");
    expect(positioning?.audiences.length).toBeGreaterThan(0);
  });

  it("has the seven default channels plus a second Gmail one and two agent-added manual ones", async () => {
    const { channels } = await gtmClient().listChannels(org);
    expect(channels.map((c) => c.key)).toEqual(["blog", "brewing-forums", "email", "hacker-news", "linkedin", "outreach", "podcast-guests", "reddit", "x", "youtube"]);
    const seeded = channels.filter((c) => c.source === GtmChannelSource.SEED).map((c) => c.key);
    expect(seeded).toEqual(["blog", "email", "hacker-news", "linkedin", "reddit", "x", "youtube"]);
    const gmail = channels.filter((c) => c.mode === GtmChannelMode.INTEGRATED);
    expect(gmail.map((c) => [c.key, c.integrationKind, c.connectionState])).toEqual([
      ["email", "gmail", GtmConnectionState.CONNECTED], ["outreach", "gmail", GtmConnectionState.NOT_CONNECTED],
    ]);
    expect(channels.filter((c) => c.source === GtmChannelSource.AGENT).map((c) => [c.key, c.mode])).toEqual([["brewing-forums", GtmChannelMode.MANUAL], ["podcast-guests", GtmChannelMode.MANUAL]]);
    expect(channels.filter((c) => c.mode === GtmChannelMode.MANUAL).every((c) => !c.integrationKind && !c.connectionId)).toBe(true);
  });

  it("has an approved manual item awaiting its URL, a published one with a URL, and a held email", async () => {
    const client = gtmClient();
    const hn = (await client.getItem({ ...org, id: "gtm-item-show-hn" })).item!;
    expect([hn.status, hn.channelId, hn.publishedUrl]).toEqual([GtmItemStatus.APPROVED, GTM_CHANNEL_IDS.hackerNews, ""]);
    const published = (await client.listItems({ ...org, status: GtmItemStatus.PUBLISHED })).items;
    expect(published.length).toBeGreaterThan(0);
    expect(published.every((i) => /^https?:\/\//.test(i.publishedUrl))).toBe(true);
    const held = (await client.listItems(org)).items.filter((i) => i.approvalHash !== "" && i.status !== GtmItemStatus.SENT);
    expect(held.map((i) => [i.id, i.status, i.format])).toEqual([["gtm-item-grind-guide-email", GtmItemStatus.APPROVED, GtmItemFormat.EMAIL]]);
    const sent = (await client.listItems({ ...org, status: GtmItemStatus.SENT })).items;
    expect(sent.every((i) => i.gmailMessageId !== "" && i.sentAt)).toBe(true);
  });

  it("has sample strategies that cite real bank entries and answer each of that entry's tailor questions", async () => {
    const client = gtmClient();
    const cited = (await client.listStrategies(org)).strategies.filter((s) => s.tailorAnswers.length > 0);
    expect(cited.map((i) => i.libraryKey).sort()).toEqual([
      "double-sided-referral-rewards", "founder-led-sales-first-customers", "founder-long-form-blog", "host-local-meetup-series", "own-newsletter", "win-back-campaign",
    ]);
    for (const idea of cited) {
      const entry = (await client.getStrategyLibraryEntry({ ...org, key: idea.libraryKey })).entry!;
      expect(idea.tailorAnswers.map((a) => a.question), idea.id).toEqual(entry.tailorQuestions);
      expect(idea.tailorAnswers.every((a) => a.answer.trim().length > 0), idea.id).toBe(true);
    }
    // Some carry a suggested workflow, tailored to the business; an in-person and a founder-led strategy are among them.
    expect(cited.filter((i) => i.suggestedWorkflowMd).length).toBeGreaterThanOrEqual(4);
    expect(cited.some((i) => i.libraryKey === "host-local-meetup-series" && i.suggestedWorkflowMd)).toBe(true);
    expect(cited.some((i) => i.libraryKey === "founder-led-sales-first-customers")).toBe(true);
  });

  it("has email-type items that are never scheduled or published, whatever the clock says", async () => {
    for (const at of [new Date(2026, 6, 1, 8), new Date(2026, 6, 15, 12), new Date(2026, 6, 30, 23)]) {
      resetDemoNowForTests(at.getTime());
      const { items } = await createFixtureClient(at.getTime()).listItems(org);
      for (const i of items.filter((x) => x.format === GtmItemFormat.EMAIL || x.format === GtmItemFormat.COLD_OUTREACH)) {
        expect([GtmItemStatus.DRAFT, GtmItemStatus.REVIEW, GtmItemStatus.APPROVED, GtmItemStatus.SENT, GtmItemStatus.PAUSED], `${i.id} at ${at.toISOString()}`).toContain(i.status);
      }
    }
  });

  it("places items from 10 days ago to 20 days ahead of today, so the calendar and the phone's agenda are never empty", async () => {
    // Month ends, year ends, a leap day, and the day the preview showed nothing on (27 Nov).
    const clocks = [new Date(2026, 10, 27, 9), new Date(2026, 11, 31, 23), new Date(2028, 1, 29, 1), new Date(2026, 1, 3, 9), new Date(2026, 0, 1, 0, 5), new Date(2026, 6, 31, 12)];
    for (const at of clocks) {
      resetDemoNowForTests(at.getTime());
      const { items } = await createFixtureClient(at.getTime()).listItems(org);
      const dated = items.filter((x) => x.scheduledAt);
      const days = dated.map((x) => daysFromToday(at.getTime(), timestampMs(x.scheduledAt!)));
      expect(Math.min(...days), at.toISOString()).toBeGreaterThanOrEqual(-10);
      expect(Math.max(...days), at.toISOString()).toBeLessThanOrEqual(20);
      // The phone's agenda is what is dated from the start of today on.
      const startOfToday = new Date(at.getFullYear(), at.getMonth(), at.getDate()).getTime();
      const upcoming = dated.filter((x) => timestampMs(x.scheduledAt!) >= startOfToday);
      expect(upcoming.length, `${at.toISOString()}: agenda`).toBeGreaterThanOrEqual(8);
      expect(dated.length - upcoming.length, `${at.toISOString()}: already out`).toBeGreaterThanOrEqual(4);
      // The Show HN item is dated today, so it leads the agenda.
      expect(upcoming.sort((p, q) => timestampMs(p.scheduledAt!) - timestampMs(q.scheduledAt!))[0]?.id).toBe("gtm-item-show-hn");
    }
  });

  it("is generic: nothing in the sample copy names, or restates a fact of, a real product", async () => {
    const client = gtmClient();
    const downloads = await Promise.all(["gtm-asset-hn-hero", "gtm-asset-brand-sheet"].map(async (assetId) => decodeURIComponent((await client.getAssetDownload({ ...org, assetId })).downloadUrl)));
    const text = JSON.stringify([
      (await client.listItems(org)).items, (await client.listClaims(org)).claims, (await client.getPositioning(org)).positioning,
      (await client.listStrategies(org)).strategies, (await client.listChannels(org)).channels, (await client.listCampaigns(org)).campaigns, (await client.listStrategyLibrary(org)).entries,
      (await client.listAssets({ ...org, itemId: "gtm-item-show-hn" })).assets,
      (await client.listAssets({ ...org, campaignId: "gtm-cmp-weekly-box" })).assets, downloads,
    ], (key, value) => (key === "$typeName" ? undefined : typeof value === "bigint" ? value.toString() : value));
    // The fiction is a coffee company, so none of the real company's own words or facts has a place in it.
    const DENYLIST: [string, RegExp][] = [
      ["a product's own name", /reliant|forge/i],
      ["a free static site per organization", /static site|static hosting|per organization is free|one site per/i],
      ["the CDN and custom-domain pitch", /\bcdn\b|custom domain/i],
      ["releases promoted by digest", /promoted by digest|built once|by digest/i],
      ["runs without a dedicated machine", /dedicated machine|without a machine|no machine|machine-free/i],
      ["a credential the author never sees", /saved credential|never sees/i],
      ["approval before anything sends, publishes or spends", /sends, publishes or spends|waits for your approval/i],
      ["scheduled flows and their steps", /\bflows?\b|scheduled job|cron/i],
      ["a real plan name", /\b(starter|enterprise)\b|\b(pro|team) (plan|tier)\b/i],
      ["the launch-week play", /launch week|launch-week/i],
    ];
    for (const [what, pattern] of DENYLIST) expect(text, what).not.toMatch(pattern);
  });
});

function createFixtureClient(now: number) {
  return createClient(GtmService, createFixtureTransport({ pack: shopAppPack({ now }), now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE }));
}

describe("the reads' filters", () => {
  it("filters strategies by status, reading the deprecated DRAFT as PROPOSED", async () => {
    const client = gtmClient();
    const proposed = (await client.listStrategies({ ...org, status: GtmStrategyStatus.PROPOSED })).strategies;
    expect(proposed.length).toBeGreaterThan(0);
    expect(proposed.every((s) => s.status === GtmStrategyStatus.PROPOSED)).toBe(true);
    expect((await client.listStrategies({ ...org, status: GtmStrategyStatus.DRAFT })).strategies.map((s) => s.id)).toEqual(proposed.map((s) => s.id));
    const rejected = (await client.listStrategies({ ...org, status: GtmStrategyStatus.REJECTED })).strategies;
    expect(rejected.length).toBeGreaterThan(0);
    expect(rejected.every((s) => s.status === GtmStrategyStatus.REJECTED)).toBe(true);
  });

  it("pages strategies by token", async () => {
    const client = gtmClient();
    const first = await client.listStrategies({ ...org, pageSize: 5 });
    expect(first.strategies).toHaveLength(5);
    expect(first.nextPageToken).not.toBe("");
    const second = await client.listStrategies({ ...org, pageSize: 100, pageToken: first.nextPageToken });
    expect(second.nextPageToken).toBe("");
    expect(new Set([...first.strategies, ...second.strategies].map((s) => s.id)).size).toBe((await client.listStrategies(org)).strategies.length);
  });

  it("filters campaigns by status and strategy, and strategies by status", async () => {
    const client = gtmClient();
    expect((await client.listCampaigns({ ...org, status: GtmCampaignStatus.ACTIVE })).campaigns.map((c) => c.status)).toEqual([GtmCampaignStatus.ACTIVE]);
    const active = (await client.listStrategies({ ...org, status: GtmStrategyStatus.ACTIVE })).strategies;
    expect(active.every((s) => s.status === GtmStrategyStatus.ACTIVE)).toBe(true);
    const lead = active.find((s) => s.id === "gtm-str-subscriber-led")!;
    expect((await client.listCampaigns({ ...org, strategyId: lead.id })).campaigns).toHaveLength(2);
    const proposal = (await client.listStrategies({ ...org, status: GtmStrategyStatus.PROPOSED })).strategies[0]!;
    expect((await client.listCampaigns({ ...org, strategyId: proposal.id })).campaigns).toHaveLength(0);
    const detail = await client.getStrategy({ ...org, id: lead.id });
    expect([detail.campaigns.length, detail.truncated]).toEqual([2, false]);
  });

  it("filters the library as PR-5 does: categories, business types and models, stage, objective, effort, cost and every word of a query", async () => {
    const client = gtmClient();
    const list = async (req: object) => (await client.listStrategyLibrary({ ...org, ...req })).entries;
    const two = await list({ categories: [GtmStrategyCategory.COMMUNITY_EVENTS, GtmStrategyCategory.LAUNCHES_PR] });
    expect(two.map((e) => e.key).sort()).toEqual(["conference-speaking", "founder-hosted-dinners", "host-local-meetup-series", "launch-directory-day", "trade-press-pitch"]);
    // A repeated value counts once; more than 13 categories is refused.
    expect(await list({ categories: [GtmStrategyCategory.COMMUNITY_EVENTS, GtmStrategyCategory.COMMUNITY_EVENTS] })).toHaveLength(3);
    expect((await rejection(list({ categories: [...Array(14)].map(() => GtmStrategyCategory.LAUNCHES_PR) }))).code).toBe(Code.InvalidArgument);
    expect((await rejection(list({ categories: [GtmStrategyCategory.UNSPECIFIED] }))).code).toBe(Code.InvalidArgument);
    // A model or type filter keeps the entries that name it, and those that name none (they fit any business).
    const usage = await list({ businessModels: [GtmBusinessModel.USAGE_BASED] });
    expect(usage).toHaveLength(20);
    expect(usage.every((e) => e.businessModels.length === 0 || e.businessModels.includes(GtmBusinessModel.USAGE_BASED))).toBe(true);
    const local = await list({ businessTypes: [GtmBusinessType.LOCAL_BUSINESS] });
    expect(local).toHaveLength(14);
    expect(local.every((e) => e.businessTypes.length === 0 || e.businessTypes.includes(GtmBusinessType.LOCAL_BUSINESS))).toBe(true);
    // The bank's lowercase vocabularies; an entry with no stages suits any stage.
    expect((await list({ stage: "launch" })).every((e) => e.stages.length === 0 || e.stages.includes("launch"))).toBe(true);
    expect((await list({ objective: "retention" })).map((e) => e.key).sort()).toEqual(["annual-prepay-discount", "failed-payment-recovery", "win-back-campaign"]);
    expect((await list({ effort: "high" })).map((e) => e.key).sort()).toEqual(["conference-speaking", "founder-led-sales-first-customers", "open-core-paid-tier"]);
    expect((await list({ cost: "medium" })).every((e) => e.cost === "medium")).toBe(true);
    for (const bad of [{ stage: "EARLY" }, { objective: "fame" }, { effort: "huge" }, { cost: "FREE" }]) expect((await rejection(list(bad))).code, JSON.stringify(bad)).toBe(Code.InvalidArgument);
    // Every word of the query, in any order, in the name or the summary.
    expect((await list({ query: "MEETUP" })).map((e) => e.key)).toEqual(["host-local-meetup-series"]);
    expect((await list({ query: "dinner founder" })).map((e) => e.key)).toEqual(["founder-hosted-dinners"]);
    // Words, not a phrase: "such" and "nothing" are both in one summary.
    expect((await list({ query: "no such thing" })).length).toBe(1);
    expect(await list({ query: "zebra quokka" })).toHaveLength(0);
    expect((await rejection(list({ query: "x".repeat(201) }))).code).toBe(Code.InvalidArgument);
  });

  it("orders the library by category, then name, and pages it", async () => {
    const client = gtmClient();
    const all = (await client.listStrategyLibrary(org)).entries;
    const order = all.map((e) => [e.category, e.name] as const);
    expect(order).toEqual([...order].sort(([ca, na], [cb, nb]) => ca - cb || (na < nb ? -1 : na > nb ? 1 : 0)));
    const first = await client.listStrategyLibrary({ ...org, pageSize: 20 });
    expect([first.entries.length, first.nextPageToken !== ""]).toEqual([20, true]);
    const rest = await client.listStrategyLibrary({ ...org, pageSize: 20, pageToken: first.nextPageToken });
    expect([rest.entries.length, rest.nextPageToken]).toEqual([5, ""]);
    expect([...first.entries, ...rest.entries].map((e) => e.key)).toEqual(all.map((e) => e.key));
    expect((await client.getStrategyLibraryEntry({ ...org, key: "own-newsletter" })).entry?.category).toBe(GtmStrategyCategory.ORGANIC_CONTENT_SEO);
    expect((await rejection(client.getStrategyLibraryEntry({ ...org, key: "nope" }))).code).toBe(Code.NotFound);
    expect((await rejection(client.getStrategyLibraryEntry({ ...org, key: "Not A Key" }))).code).toBe(Code.InvalidArgument);
  });

  it("fits my business against the org's positioning, and a cleared profile fits everything", async () => {
    const client = gtmClient();
    const { positioning } = await client.getPositioning(org);
    expect([positioning?.businessType, positioning?.businessModels]).toEqual([GtmBusinessType.ECOMMERCE, [GtmBusinessModel.SUBSCRIPTION]]);
    const fitting = (await client.listStrategyLibrary({ ...org, fitsMyBusiness: true })).entries;
    expect(fitting).toHaveLength(12);
    expect(fitting[0]?.name).toBe("Annual prepay discount");
    for (const e of fitting) {
      expect(e.businessModels.length === 0 || e.businessModels.includes(GtmBusinessModel.SUBSCRIPTION), e.key).toBe(true);
      expect(e.businessTypes.length === 0 || e.businessTypes.includes(GtmBusinessType.ECOMMERCE), e.key).toBe(true);
    }
    // A usage-based-only entry and an in-person entry for other business types are out.
    expect(fitting.some((e) => e.key === "usage-free-allowance-and-commit-discount" || e.key === "host-local-meetup-series")).toBe(false);
    // It combines with the other filters.
    expect((await client.listStrategyLibrary({ ...org, fitsMyBusiness: true, objective: "retention" })).entries.map((e) => e.key).sort()).toEqual(["annual-prepay-discount", "failed-payment-recovery", "win-back-campaign"]);
    // An org with no type or models: every entry fits.
    await client.updatePositioning({ ...org, expectedRevision: positioning!.revision, positioningMd: positioning!.positioningMd, audiences: positioning!.audiences });
    expect((await client.listStrategyLibrary({ ...org, fitsMyBusiness: true })).entries).toHaveLength(25);
  });

  it("spreads a diverse list round-robin across categories, with no pages", async () => {
    const client = gtmClient();
    const thirteen = await client.listStrategyLibrary({ ...org, diverse: true, pageSize: 13 });
    expect(thirteen.entries.map((e) => e.category)).toEqual([...Array(13)].map((_, i) => i + 1));
    expect(thirteen.nextPageToken).toBe("");
    // Each category's first entry in bank order, in category order.
    const five = await client.listStrategyLibrary({ ...org, diverse: true, pageSize: 5 });
    expect(five.entries.map((e) => e.key)).toEqual(["annual-prepay-discount", "double-sided-referral-rewards", "sponsor-niche-newsletters", "founder-long-form-blog", "founder-led-sales-first-customers"]);
    // The page token is ignored, and page_size 0 is 50 (here, every entry, each once).
    expect((await client.listStrategyLibrary({ ...org, diverse: true, pageSize: 5, pageToken: "10" })).entries.map((e) => e.key)).toEqual(five.entries.map((e) => e.key));
    const all = (await client.listStrategyLibrary({ ...org, diverse: true })).entries;
    expect([all.length, new Set(all.map((e) => e.key)).size]).toEqual([25, 25]);
    // Deterministic, and it spreads only what the other filters left.
    expect((await client.listStrategyLibrary({ ...org, diverse: true, pageSize: 13 })).entries.map((e) => e.key)).toEqual(thirteen.entries.map((e) => e.key));
    const fit = (await client.listStrategyLibrary({ ...org, diverse: true, fitsMyBusiness: true, pageSize: 13 })).entries;
    // The 12 fitting entries span 8 categories: one of each first, then the second round.
    expect(fit).toHaveLength(12);
    const firstRound = fit.slice(0, 8).map((e) => e.category);
    expect([new Set(firstRound).size, new Set(fit.map((e) => e.category)).size]).toEqual([8, 8]);
    expect(firstRound).toEqual([...firstRound].sort((x, y) => x - y));
  });

  it("serves real bank entries, generated from the bank's YAML, across all 13 categories", () => {
    expect(GTM_BANK_SOURCE).toMatch(/^[0-9a-f]{40}$/);
    expect(GTM_BANK_SUBSET.length).toBeGreaterThanOrEqual(20);
    expect(GTM_BANK_SUBSET.length).toBeLessThanOrEqual(25);
    expect(new Set(GTM_BANK_SUBSET.map((e) => e.category)).size).toBe(13);
    expect(new Set(GTM_BANK_SUBSET.map((e) => e.key)).size).toBe(GTM_BANK_SUBSET.length);
    // In person and community, founder-led and high-touch, model-specific pricing and retention, and several workflows.
    expect(GTM_BANK_SUBSET.filter((e) => e.category === "community_events").length).toBeGreaterThanOrEqual(3);
    expect(GTM_BANK_SUBSET.filter((e) => /founder/i.test(e.key)).length).toBeGreaterThanOrEqual(3);
    const modelSpecific = (cat: string) => new Set(GTM_BANK_SUBSET.filter((e) => e.category === cat).flatMap((e) => e.business_models));
    expect([...modelSpecific("pricing_offers_incentives")].sort()).toEqual(["free_oss", "one_time", "subscription", "usage_based"]);
    expect(modelSpecific("retention_expansion").size).toBeGreaterThanOrEqual(2);
    expect(GTM_BANK_SUBSET.filter((e) => e.suggested_workflow).length).toBeGreaterThanOrEqual(5);
    // Each entry is whole: a summary, why it works, and 2 to 5 tailor questions.
    for (const e of GTM_BANK_SUBSET) {
      expect(e.summary && e.why_it_works, e.key).toBeTruthy();
      expect(e.tailor_questions.length, e.key).toBeGreaterThanOrEqual(2);
      expect(e.tailor_questions.length, e.key).toBeLessThanOrEqual(5);
    }
  });

  it("names all 13 library categories", () => {
    const real = Object.values(GtmStrategyCategory).filter((v): v is number => typeof v === "number" && v !== GtmStrategyCategory.UNSPECIFIED);
    expect(real).toHaveLength(13);
    expect(real.every((c) => GTM_CATEGORY_LABELS[c])).toBe(true);
  });

  it("answers channel filters and channel reads", async () => {
    const client = gtmClient();
    expect((await client.listChannels({ ...org, mode: GtmChannelMode.INTEGRATED })).channels).toHaveLength(2);
    expect((await client.listChannels({ ...org, status: 1 })).channels).toHaveLength(10);
    expect((await client.getChannel({ ...org, id: GTM_CHANNEL_IDS.email })).channel?.integrationKind).toBe("gmail");
  });

  it("filters items by campaign, format, channel, status and a half-open scheduled range, soonest first", async () => {
    const client = gtmClient();
    const all = (await client.listItems(org)).items;
    const campaignId = all.find((i) => i.campaignId)!.campaignId;
    const mine = (await client.listItems({ ...org, campaignId })).items;
    expect(mine.length).toBeGreaterThan(0);
    expect(mine.every((i) => i.campaignId === campaignId)).toBe(true);
    const emails = (await client.listItems({ ...org, format: GtmItemFormat.EMAIL })).items;
    expect(emails.length).toBeGreaterThan(0);
    expect(emails.every((i) => i.format === GtmItemFormat.EMAIL)).toBe(true);
    const onHn = (await client.listItems({ ...org, channelId: GTM_CHANNEL_IDS.hackerNews })).items;
    expect(onHn.map((i) => i.id)).toEqual(["gtm-item-show-hn"]);
    expect((await client.listItems({ ...org, status: GtmItemStatus.SENT })).items.every((i) => i.status === GtmItemStatus.SENT)).toBe(true);

    const from = new Date(2026, 6, 10).getTime();
    const to = new Date(2026, 6, 20).getTime();
    const week = (await client.listItems({ ...org, scheduledFrom: timestampFromMs(from), scheduledTo: timestampFromMs(to) })).items;
    expect(week.length).toBeGreaterThan(0);
    const times = week.map((i) => timestampMs(i.scheduledAt!));
    expect(times.every((t) => t >= from && t < to)).toBe(true);
    expect(times).toEqual([...times].sort((a, b) => a - b));
    // The upper bound is exclusive: a range ending exactly at an item's time leaves it out.
    const edge = timestampMs(week[0].scheduledAt!);
    const upToEdge = (await client.listItems({ ...org, scheduledFrom: timestampFromMs(from), scheduledTo: timestampFromMs(edge) })).items;
    expect(upToEdge.some((i) => i.id === week[0].id)).toBe(false);
    // A range lists scheduled items only; the backlog item has no date.
    const ranged = (await client.listItems({ ...org, scheduledFrom: timestampFromMs(0) })).items;
    expect(ranged.length).toBe(all.filter((i) => i.scheduledAt).length);
  });

  it("filters claims by status, category and search", async () => {
    const client = gtmClient();
    expect((await client.listClaims({ ...org, status: GtmClaimStatus.RETIRED })).claims).toHaveLength(1);
    expect((await client.listClaims({ ...org, category: GtmClaimCategory.PRICING })).claims.every((c) => c.category === GtmClaimCategory.PRICING)).toBe(true);
    expect((await client.listClaims({ ...org, search: "FREE" })).claims.map((c) => c.text)).toEqual(["Shipping on every Weekly Box is free."]);
  });

  it("returns a campaign with its linked items", async () => {
    const client = gtmClient();
    const { campaigns } = await client.listCampaigns(org);
    for (const c of campaigns) {
      const res = await client.getCampaign({ ...org, id: c.id });
      expect(res.campaign?.id).toBe(c.id);
      expect(res.ideas).toHaveLength(0);
      expect(res.items.every((i) => i.campaignId === c.id)).toBe(true);
      expect(res.items.length).toBe((await client.listItems({ ...org, campaignId: c.id })).items.length);
    }
    const sites = campaigns.find((c) => c.status === GtmCampaignStatus.ACTIVE)!;
    const detail = await client.getCampaign({ ...org, id: sites.id });
    expect(detail.items.length).toBeGreaterThan(0);
    // Coverage: Reddit is planned and nothing is drafted for it; a pair with items counts them by status.
    const reddit = detail.coverage.filter((r) => r.channelId === "gtm-ch-reddit");
    expect(reddit.length).toBeGreaterThan(0);
    expect(reddit.every((r) => r.planned && r.total === 0 && r.counts.length === 0)).toBe(true);
    const hn = detail.coverage.find((r) => r.channelId === GTM_CHANNEL_IDS.hackerNews && r.format === GtmItemFormat.SHORT_POST)!;
    expect([hn.planned, hn.total, hn.counts.map((c) => [c.status, c.count])]).toEqual([true, 1, [[GtmItemStatus.APPROVED, 1]]]);
    // An item on a pair the campaign did not plan still shows, as not planned.
    const unplanned = detail.coverage.find((r) => !r.planned && r.total > 0);
    expect(unplanned).toBeDefined();
    expect(detail.coverage.reduce((n, r) => n + r.total, 0)).toBe(detail.items.length);
    const times = detail.items.filter((i) => i.scheduledAt).map((i) => timestampMs(i.scheduledAt!));
    expect(times).toEqual([...times].sort((a, b) => a - b));
    expect((await rejection(client.getCampaign({ ...org, id: "nope" }))).code).toBe(Code.NotFound);
  });
});

describe("the writes", () => {
  it("activates a proposed strategy and bumps its revision, in memory", async () => {
    const client = gtmClient();
    const proposal = (await client.listStrategies({ ...org, status: GtmStrategyStatus.PROPOSED })).strategies[0]!;
    const res = await client.updateStrategy({ ...org, id: proposal.id, expectedRevision: proposal.revision, status: GtmStrategyStatus.ACTIVE });
    expect(res.strategy?.status).toBe(GtmStrategyStatus.ACTIVE);
    expect(res.strategy?.revision).toBe(proposal.revision + 1);
    expect((await client.getStrategy({ ...org, id: proposal.id })).strategy?.status).toBe(GtmStrategyStatus.ACTIVE);
    // A reload (a new pack) forgets it.
    expect((await gtmClient().getStrategy({ ...org, id: proposal.id })).strategy?.status).toBe(GtmStrategyStatus.PROPOSED);
  });

  it("edits a strategy, leaving unset fields alone and replacing evidence only when set", async () => {
    const client = gtmClient();
    const s = (await client.listStrategies(org)).strategies.find((x) => x.evidence.length > 0)!;
    const edited = (await client.updateStrategy({ ...org, id: s.id, expectedRevision: s.revision, name: "A better name" })).strategy!;
    expect([edited.name, edited.bodyMd, edited.evidence.length]).toEqual(["A better name", s.bodyMd, s.evidence.length]);
    const cleared = (await client.updateStrategy({ ...org, id: s.id, expectedRevision: edited.revision, evidence: { evidence: [] } })).strategy!;
    expect(cleared.evidence).toHaveLength(0);
  });

  it("rejects a stale expected_revision with Aborted and a revision-conflict detail", async () => {
    const client = gtmClient();
    const s = (await client.listStrategies(org)).strategies[0]!;
    await client.updateStrategy({ ...org, id: s.id, expectedRevision: s.revision, name: "First edit" });
    const err = await rejection(client.updateStrategy({ ...org, id: s.id, expectedRevision: s.revision, name: "Second edit, from the old copy" }));
    expect(err.code).toBe(Code.Aborted);
    const detail = err.findDetails(GtmRevisionConflictSchema);
    expect(detail).toHaveLength(1);
    expect(detail[0]).toMatchObject({ id: s.id, expectedRevision: s.revision, currentRevision: s.revision + 1 });
    // The row did not change.
    expect((await client.getStrategy({ ...org, id: s.id })).strategy?.name).toBe("First edit");
  });

  it("reschedules an item (drag on the calendar) and can take it off the calendar", async () => {
    const client = gtmClient();
    const item = (await client.listItems({ ...org, status: GtmItemStatus.DRAFT })).items.find((i) => i.scheduledAt)!;
    const target = new Date(2026, 6, 30, 9).getTime();
    const moved = (await client.updateItem({ ...org, id: item.id, expectedRevision: item.revision, scheduledAt: timestampFromMs(target) })).item!;
    expect(timestampMs(moved.scheduledAt!)).toBe(target);
    expect(moved.revision).toBe(item.revision + 1);
    expect(moved.title).toBe(item.title);
    const off = (await client.updateItem({ ...org, id: item.id, expectedRevision: moved.revision, clearScheduledAt: true })).item!;
    expect(off.scheduledAt).toBeUndefined();
    const window = await client.listItems({ ...org, scheduledFrom: timestampFromMs(target - 1000), scheduledTo: timestampFromMs(target + 1000) });
    expect(window.items.some((i) => i.id === item.id)).toBe(false);
  });

  it("approves an item, never sends one, and never edits a sent one", async () => {
    const client = gtmClient();
    const review = (await client.listItems({ ...org, status: GtmItemStatus.REVIEW })).items[0];
    const approved = (await client.updateItem({ ...org, id: review.id, expectedRevision: review.revision, status: GtmItemStatus.APPROVED })).item!;
    expect(approved.status).toBe(GtmItemStatus.APPROVED);
    expect((await rejection(client.updateItem({ ...org, id: approved.id, expectedRevision: approved.revision, status: GtmItemStatus.SENT }))).code).toBe(Code.InvalidArgument);
    const sent = (await client.listItems({ ...org, status: GtmItemStatus.SENT })).items[0];
    expect((await rejection(client.updateItem({ ...org, id: sent.id, expectedRevision: sent.revision, title: "Edited after sending" }))).code).toBe(Code.FailedPrecondition);
  });

  it("creates campaigns and items, linking only the org's own records", async () => {
    const client = gtmClient();
    const strategyId = "gtm-str-subscriber-led";
    // A campaign may stand alone.
    expect((await client.createCampaign({ ...org, name: "No strategy" })).campaign?.strategyId).toBe("");
    expect((await rejection(client.createCampaign({ ...org, name: "Other org's strategy", strategyId: "nope" }))).code).toBe(Code.NotFound);
    const campaign = (await client.createCampaign({ ...org, name: "Autumn push", goal: "sample", strategyId, plannedChannelIds: [GTM_CHANNEL_IDS.blog], plannedFormats: [GtmItemFormat.LONG_POST] })).campaign!;
    expect([campaign.status, campaign.strategyId, campaign.plannedChannelIds]).toEqual([GtmCampaignStatus.DRAFT, strategyId, [GTM_CHANNEL_IDS.blog]]);
    expect((await rejection(client.createCampaign({ ...org, name: "Bad plan", strategyId, plannedChannelIds: ["nope"] }))).code).toBe(Code.NotFound);
    const item = (await client.createItem({ ...org, format: GtmItemFormat.LONG_POST, channelId: GTM_CHANNEL_IDS.blog, title: "New post", campaignId: campaign.id, scheduledAt: timestampFromMs(NOW) })).item!;
    expect(item.status).toBe(GtmItemStatus.DRAFT);
    const linked = await client.getCampaign({ ...org, id: campaign.id });
    expect(linked.items.map((i) => i.id)).toEqual([item.id]);
    expect((await rejection(client.createItem({ ...org, format: GtmItemFormat.LONG_POST, title: "Orphan", campaignId: "not-a-campaign" }))).code).toBe(Code.NotFound);
    const renamed = (await client.updateCampaign({ ...org, id: campaign.id, expectedRevision: campaign.revision, name: "Autumn launch", status: GtmCampaignStatus.ACTIVE })).campaign!;
    expect([renamed.name, renamed.status, renamed.revision]).toEqual(["Autumn launch", GtmCampaignStatus.ACTIVE, 2]);
    // Move it to the other strategy, and replace its plan only when the list is set.
    const other = (await client.listStrategies({ ...org, status: GtmStrategyStatus.PROPOSED })).strategies[0]!.id;
    const moved = (await client.updateCampaign({ ...org, id: campaign.id, expectedRevision: renamed.revision, strategyId: other, plannedFormats: { formats: [GtmItemFormat.EMAIL] } })).campaign!;
    expect([moved.strategyId, moved.plannedChannelIds, moved.plannedFormats]).toEqual([other, [GTM_CHANNEL_IDS.blog], [GtmItemFormat.EMAIL]]);
    // An empty strategy takes it off any strategy.
    expect((await client.updateCampaign({ ...org, id: campaign.id, expectedRevision: moved.revision, strategyId: "" })).campaign?.strategyId).toBe("");
  });

  it("updates positioning by revision", async () => {
    const client = gtmClient();
    const { positioning } = await client.getPositioning(org);
    const next = (await client.updatePositioning({
      ...org, expectedRevision: positioning!.revision, positioningMd: "New statement.", audiences: ["Founders"],
      businessType: GtmBusinessType.LOCAL_BUSINESS, businessModels: [GtmBusinessModel.SUBSCRIPTION, GtmBusinessModel.ONE_TIME],
    })).positioning!;
    expect([next.positioningMd, next.audiences, next.revision]).toEqual(["New statement.", ["Founders"], positioning!.revision + 1]);
    // The business profile is written and read back, not dropped.
    expect([next.businessType, next.businessModels]).toEqual([GtmBusinessType.LOCAL_BUSINESS, [GtmBusinessModel.SUBSCRIPTION, GtmBusinessModel.ONE_TIME]]);
    const read = (await client.getPositioning(org)).positioning!;
    expect([read.businessType, read.businessModels]).toEqual([GtmBusinessType.LOCAL_BUSINESS, [GtmBusinessModel.SUBSCRIPTION, GtmBusinessModel.ONE_TIME]]);
    // An update replaces the whole record: one that sends no profile clears it.
    const cleared = (await client.updatePositioning({ ...org, expectedRevision: read.revision, positioningMd: read.positioningMd, audiences: read.audiences })).positioning!;
    expect([cleared.businessType, cleared.businessModels]).toEqual([GtmBusinessType.UNSPECIFIED, []]);
    expect((await rejection(client.updatePositioning({ ...org, expectedRevision: cleared.revision, businessModels: [GtmBusinessModel.FREEMIUM, GtmBusinessModel.FREEMIUM] }))).code).toBe(Code.InvalidArgument);
    expect((await rejection(client.updatePositioning({ ...org, expectedRevision: positioning!.revision, positioningMd: "Stale." }))).code).toBe(Code.Aborted);
  });

  it("records every positioning revision, newest first, and restores one as a new revision", async () => {
    const client = gtmClient();
    const before = (await client.getPositioning(org)).positioning!;
    expect((await client.listPositioningRevisions(org)).revisions.map((r) => r.revision)).toEqual([before.revision]);
    const edited = (await client.updatePositioning({ ...org, expectedRevision: before.revision, positioningMd: "Edited.", audiences: before.audiences })).positioning!;
    expect(edited.updatedByKind).toBe(GtmActorKind.PERSON);
    const { revisions } = await client.listPositioningRevisions(org);
    expect(revisions.map((r) => [r.revision, r.positioningMd])).toEqual([[edited.revision, "Edited."], [before.revision, before.positioningMd]]);

    const restored = (await client.restorePositioningRevision({ ...org, revision: before.revision, expectedRevision: edited.revision })).positioning!;
    expect([restored.revision, restored.positioningMd]).toEqual([edited.revision + 1, before.positioningMd]);
    expect((await client.listPositioningRevisions(org)).revisions[0]).toMatchObject({ revision: restored.revision, restoredFromRevision: before.revision, actorKind: GtmActorKind.PERSON });
    expect((await rejection(client.restorePositioningRevision({ ...org, revision: before.revision, expectedRevision: edited.revision }))).code).toBe(Code.Aborted);
    expect((await rejection(client.restorePositioningRevision({ ...org, revision: 99, expectedRevision: restored.revision }))).code).toBe(Code.NotFound);
  });

  it("holds SOURCED evidence to the org's first-party sources, which a person sets", async () => {
    const client = gtmClient();
    const { sources } = await client.getFirstPartySources(org);
    expect([sources?.domains, sources?.repos]).toEqual([["example.com"], ["github.com/example/"]]);
    const fact = { ...org, category: GtmClaimCategory.CAPABILITY, status: GtmClaimStatus.SOURCED, excerpt: "Grinds on request." };
    const pinned = "https://github.com/example/shop/blob/0123456789abcdef0123456789abcdef01234567/grind.ts#L4-L9";
    expect((await client.upsertClaim({ ...fact, text: "Sample grinds on request.", sourceKind: GtmClaimSourceKind.CODE, sourceUrl: pinned })).claim?.status).toBe(GtmClaimStatus.SOURCED);
    for (const [why, sourceUrl, sourceKind] of [
      ["an unlisted repo", "https://github.com/other/shop/blob/0123456789abcdef0123456789abcdef01234567/grind.ts#L4", GtmClaimSourceKind.CODE],
      ["a third-party site", "https://blog.other.example/grind", GtmClaimSourceKind.DOCS],
      ["userinfo before the host", "https://example.com@evil.example/grind", GtmClaimSourceKind.DOCS],
      ["an IP literal", "https://192.0.2.1/grind", GtmClaimSourceKind.DOCS],
      ["a blame link", "https://github.com/example/shop/blame/0123456789abcdef0123456789abcdef01234567/grind.ts#L4", GtmClaimSourceKind.CODE],
    ] as const) {
      expect((await rejection(client.upsertClaim({ ...fact, text: `Sample claim ${why}.`, sourceKind, sourceUrl }))).code, why).toBe(Code.InvalidArgument);
    }
    const cleared = (await client.updateFirstPartySources({ ...org, expectedRevision: sources!.revision, domains: [], repos: [] })).sources!;
    const none = await rejection(client.upsertClaim({ ...fact, text: "Sample docs fact.", sourceKind: GtmClaimSourceKind.DOCS, sourceUrl: "https://example.com/docs" }));
    expect([none.code, none.rawMessage]).toEqual([Code.FailedPrecondition, "set your first-party domains and repos in Positioning & facts first"]);
    const set = (await client.updateFirstPartySources({ ...org, expectedRevision: cleared.revision, domains: ["https://Docs.Example.com/"], repos: ["GitHub.com/Example"] })).sources!;
    expect([set.domains, set.repos, set.revision]).toEqual([["docs.example.com"], ["github.com/example/"], cleared.revision + 1]);
    expect((await rejection(client.updateFirstPartySources({ ...org, expectedRevision: set.revision, domains: ["github.com"] }))).code).toBe(Code.InvalidArgument);
  });

  it("holds a SOURCED fact to its evidence, and checks it as first-party only", async () => {
    const client = gtmClient();
    const fact = { ...org, text: "Sample exports finish in 47 minutes.", category: GtmClaimCategory.LIMIT, status: GtmClaimStatus.SOURCED, sourceKind: GtmClaimSourceKind.DOCS };
    expect((await rejection(client.upsertClaim({ ...fact, sourceUrl: "https://example.com/sample/limits" }))).code, "no excerpt").toBe(Code.InvalidArgument);
    expect((await rejection(client.upsertClaim({ ...fact, sourceUrl: "http://example.com/sample/limits", excerpt: "47 minutes" }))).code, "not https").toBe(Code.InvalidArgument);
    const branch = { ...fact, sourceKind: GtmClaimSourceKind.CODE, sourceUrl: "https://github.com/acme/app/blob/main/export.go#L10", excerpt: "47" };
    expect((await rejection(client.upsertClaim(branch))).code, "a branch link").toBe(Code.InvalidArgument);
    const made = (await client.upsertClaim({ ...fact, sourceUrl: "https://example.com/sample/limits", excerpt: "An export finishes in 47 minutes." })).claim!;
    expect([made.status, made.excerpt, made.createdByKind]).toEqual([GtmClaimStatus.SOURCED, "An export finishes in 47 minutes.", GtmActorKind.PERSON]);

    const [finding] = (await client.checkClaims({ ...org, text: "Your export is done in 47 minutes." })).findings.filter((f) => f.claimId === made.id);
    expect(finding).toMatchObject({ kind: GtmClaimFindingKind.MATCHED_SOURCED, blocking: false, claimClass: "first_party" });
  });

  it("verifies a claim only with its evidence, and a comparison claim only with a third party's", async () => {
    const client = gtmClient();
    const claims = (await client.listClaims(org)).claims;
    const unverified = claims.find((c) => c.status === GtmClaimStatus.UNVERIFIED && c.category !== GtmClaimCategory.COMPARISON)!;
    expect((await rejection(client.upsertClaim({ ...org, id: unverified.id, expectedRevision: unverified.revision, status: GtmClaimStatus.VERIFIED }))).code).toBe(Code.InvalidArgument);
    const verified = (await client.upsertClaim({
      ...org, id: unverified.id, expectedRevision: unverified.revision, status: GtmClaimStatus.VERIFIED, sourceUrl: "https://example.com/sample/docs", sourceKind: GtmClaimSourceKind.DOCS,
    })).claim!;
    expect([verified.status, verified.verifiedBy, verified.revision, verified.verifiedAt !== undefined]).toEqual([GtmClaimStatus.VERIFIED, "Alex Demo", unverified.revision + 1, true]);

    const comparison = claims.find((c) => c.category === GtmClaimCategory.COMPARISON)!;
    const own = { ...org, id: comparison.id, expectedRevision: comparison.revision, status: GtmClaimStatus.VERIFIED, sourceUrl: "https://example.com/sample/ours" };
    expect((await rejection(client.upsertClaim({ ...own, sourceKind: GtmClaimSourceKind.DOCS }))).code).toBe(Code.InvalidArgument);
    expect((await client.upsertClaim({ ...own, sourceKind: GtmClaimSourceKind.PRIMARY_THIRD_PARTY })).claim?.status).toBe(GtmClaimStatus.VERIFIED);

    const created = await client.upsertClaim({ ...org, text: "Sample claim about limits.", category: GtmClaimCategory.LIMIT });
    expect([created.created, created.claim?.status]).toEqual([true, GtmClaimStatus.UNVERIFIED]);
    expect((await rejection(client.upsertClaim({ ...org, text: "sample  CLAIM about limits.", category: GtmClaimCategory.LIMIT }))).code).toBe(Code.AlreadyExists);
    const stale = await rejection(client.upsertClaim({ ...org, id: unverified.id, expectedRevision: unverified.revision, notes: "stale" }));
    expect(stale.code).toBe(Code.Aborted);
  });

  it("creates and edits strategies, validates their dates, and conflicts on a stale revision", async () => {
    const client = gtmClient();
    const made = (await client.createStrategy({ ...org, name: "New plan", goalMd: "g", periodStart: "2026-08-01", periodEnd: "2026-09-30", category: GtmStrategyCategory.PAID_ACQUISITION })).strategy!;
    expect([made.status, made.revision, made.category, made.source]).toEqual([GtmStrategyStatus.PROPOSED, 1, GtmStrategyCategory.PAID_ACQUISITION, GtmStrategySource.HUMAN]);
    expect((await rejection(client.createStrategy({ ...org, name: "Backwards", periodStart: "2026-09-30", periodEnd: "2026-08-01" }))).code).toBe(Code.InvalidArgument);
    expect((await rejection(client.createStrategy({ ...org, name: "Impossible", periodStart: "2026-02-30" }))).code).toBe(Code.InvalidArgument);
    const active = (await client.updateStrategy({ ...org, id: made.id, expectedRevision: 1, status: GtmStrategyStatus.ACTIVE, targetMetric: "100 sample teams" })).strategy!;
    expect([active.status, active.targetMetric, active.name, active.revision]).toEqual([GtmStrategyStatus.ACTIVE, "100 sample teams", "New plan", 2]);
    expect((await rejection(client.updateStrategy({ ...org, id: made.id, expectedRevision: 1, name: "Stale" }))).code).toBe(Code.Aborted);
  });

  it("records the URL and publishes a manual-channel item in one update, and refuses publishing without it", async () => {
    const client = gtmClient();
    const hn = (await client.getItem({ ...org, id: "gtm-item-show-hn" })).item!;
    const refused = await rejection(client.updateItem({ ...org, id: hn.id, expectedRevision: hn.revision, status: GtmItemStatus.PUBLISHED }));
    expect([refused.code, refused.rawMessage]).toEqual([Code.FailedPrecondition, expect.stringContaining("published URL")]);
    expect((await rejection(client.updateItem({ ...org, id: hn.id, expectedRevision: hn.revision, publishedUrl: "news.example/item" }))).code).toBe(Code.InvalidArgument);
    // Recording the URL alone is not a content edit and changes no status.
    const recorded = (await client.updateItem({ ...org, id: hn.id, expectedRevision: hn.revision, publishedUrl: "https://news.example/item?id=1" })).item!;
    expect([recorded.status, recorded.publishedUrl]).toEqual([GtmItemStatus.APPROVED, "https://news.example/item?id=1"]);
    const published = (await client.updateItem({ ...org, id: hn.id, expectedRevision: recorded.revision, status: GtmItemStatus.PUBLISHED })).item!;
    expect(published.status).toBe(GtmItemStatus.PUBLISHED);
    // The same in one call, on a new manual item: record the URL and mark it published together.
    const post = (await client.createItem({ ...org, format: GtmItemFormat.SHORT_POST, channelId: GTM_CHANNEL_IDS.linkedin, title: "A post" })).item!;
    const approved = (await client.updateItem({ ...org, id: post.id, expectedRevision: 1, status: GtmItemStatus.APPROVED })).item!;
    const both = (await client.updateItem({ ...org, id: post.id, expectedRevision: approved.revision, status: GtmItemStatus.PUBLISHED, publishedUrl: "https://linkedin.example/p/1" })).item!;
    expect([both.status, both.publishedUrl]).toEqual([GtmItemStatus.PUBLISHED, "https://linkedin.example/p/1"]);
    // An item with no channel needs no URL to be marked published.
    const loose = (await client.createItem({ ...org, format: GtmItemFormat.SHORT_POST, title: "No channel" })).item!;
    const looseApproved = (await client.updateItem({ ...org, id: loose.id, expectedRevision: 1, status: GtmItemStatus.APPROVED })).item!;
    expect((await client.updateItem({ ...org, id: loose.id, expectedRevision: looseApproved.revision, status: GtmItemStatus.PUBLISHED })).item?.status).toBe(GtmItemStatus.PUBLISHED);
  });

  it("never schedules or publishes an email-type item, and keeps its recipients to email-type formats", async () => {
    const client = gtmClient();
    const email = (await client.createItem({ ...org, format: GtmItemFormat.EMAIL, channelId: GTM_CHANNEL_IDS.email, title: "Hello", emailTo: ["a@lists.example.com"], emailSubject: "Hi" })).item!;
    const review = (await client.updateItem({ ...org, id: email.id, expectedRevision: email.revision, status: GtmItemStatus.REVIEW })).item!;
    const approved = (await client.updateItem({ ...org, id: email.id, expectedRevision: review.revision, status: GtmItemStatus.APPROVED })).item!;
    for (const status of [GtmItemStatus.SCHEDULED, GtmItemStatus.PUBLISHED]) {
      const err = await rejection(client.updateItem({ ...org, id: email.id, expectedRevision: approved.revision, status }));
      expect([err.code, err.rawMessage]).toEqual([Code.FailedPrecondition, expect.stringContaining("never scheduled or published")]);
    }
    // A cold-outreach item is email-type too.
    const cold = (await client.createItem({ ...org, format: GtmItemFormat.COLD_OUTREACH, channelId: GTM_CHANNEL_IDS.outreach, title: "Intro", emailTo: ["b@lists.example.com"], emailSubject: "Hello" })).item!;
    await client.updateItem({ ...org, id: cold.id, expectedRevision: cold.revision, status: GtmItemStatus.APPROVED });
    expect((await rejection(client.updateItem({ ...org, id: cold.id, expectedRevision: cold.revision + 1, status: GtmItemStatus.PUBLISHED }))).code).toBe(Code.FailedPrecondition);
    // But a person may date an approved email; it stays APPROVED.
    const dated = (await client.updateItem({ ...org, id: email.id, expectedRevision: approved.revision, scheduledAt: timestampFromMs(NOW) })).item!;
    expect([dated.status, timestampMs(dated.scheduledAt!)]).toEqual([GtmItemStatus.APPROVED, NOW]);
    // A non-email item takes no recipients.
    expect((await rejection(client.createItem({ ...org, format: GtmItemFormat.SHORT_POST, title: "Post", emailTo: ["a@lists.example.com"] }))).code).toBe(Code.InvalidArgument);
    // SENT is never set here.
    expect((await rejection(client.updateItem({ ...org, id: email.id, expectedRevision: dated.revision, status: GtmItemStatus.SENT }))).code).toBe(Code.InvalidArgument);
  });

  it("returns an approved item to review when its content changes, but not when it is only dated", async () => {
    const client = gtmClient();
    const hn = (await client.getItem({ ...org, id: "gtm-item-show-hn" })).item!;
    const dated = (await client.updateItem({ ...org, id: hn.id, expectedRevision: hn.revision, scheduledAt: timestampFromMs(NOW + 86_400_000) })).item!;
    expect(dated.status).toBe(GtmItemStatus.APPROVED);
    const edited = (await client.updateItem({ ...org, id: hn.id, expectedRevision: dated.revision, bodyMd: "A new body." })).item!;
    expect(edited.status).toBe(GtmItemStatus.REVIEW);
    const channelChange = (await client.updateItem({ ...org, id: hn.id, expectedRevision: edited.revision, status: GtmItemStatus.APPROVED })).item!;
    expect((await client.updateItem({ ...org, id: hn.id, expectedRevision: channelChange.revision, channelId: GTM_CHANNEL_IDS.reddit })).item?.status).toBe(GtmItemStatus.REVIEW);
    expect((await rejection(client.updateItem({ ...org, id: hn.id, expectedRevision: channelChange.revision + 1, channelId: "nope" }))).code).toBe(Code.NotFound);
  });

  it("freezes a held email, and resolves it as sent or releases the hold", async () => {
    const client = gtmClient();
    const held = (await client.getItem({ ...org, id: "gtm-item-grind-guide-email" })).item!;
    expect([held.status, held.approvalHash !== ""]).toEqual([GtmItemStatus.APPROVED, true]);
    const frozen = await rejection(client.updateItem({ ...org, id: held.id, expectedRevision: held.revision, title: "Edited while held" }));
    expect([frozen.code, frozen.rawMessage]).toEqual([Code.FailedPrecondition, expect.stringContaining("resolve the send")]);
    expect((await rejection(client.resolveItemSend({ ...org, id: held.id, approvalHash: "not-its-hash" }))).code).toBe(Code.FailedPrecondition);
    expect((await rejection(client.resolveItemSend({ ...org, id: "gtm-item-show-hn", approvalHash: "x" }))).code).toBe(Code.FailedPrecondition);

    // The email did not go out: the hold is released and the item stays APPROVED, editable again.
    const released = (await client.resolveItemSend({ ...org, id: held.id, approvalHash: held.approvalHash })).item!;
    expect([released.status, released.approvalHash, released.revision]).toEqual([GtmItemStatus.APPROVED, "", held.revision + 1]);
    expect((await client.updateItem({ ...org, id: held.id, expectedRevision: released.revision, title: "Edited after release" })).item?.status).toBe(GtmItemStatus.REVIEW);

    // On a fresh pack: the person found it in Gmail, so it is SENT with that id and is final.
    const fresh = gtmClient();
    const sent = (await fresh.resolveItemSend({ ...org, id: held.id, approvalHash: held.approvalHash, gmailMessageId: "gmail-abc" })).item!;
    expect([sent.status, sent.gmailMessageId, sent.sentBy, sent.sentAt !== undefined]).toEqual([GtmItemStatus.SENT, "gmail-abc", "Alex Demo", true]);
    expect((await rejection(fresh.updateItem({ ...org, id: held.id, expectedRevision: sent.revision, title: "Too late" }))).code).toBe(Code.FailedPrecondition);
    expect((await rejection(fresh.resolveItemSend({ ...org, id: held.id, approvalHash: held.approvalHash }))).code).toBe(Code.FailedPrecondition);
  });

  it("creates and edits channels: slugs, unique keys, mode rules and types", async () => {
    const client = gtmClient();
    const made = (await client.createChannel({ ...org, key: "newsletter", name: "Newsletter", mode: GtmChannelMode.MANUAL, manualInstructionsMd: "Send by hand.", channelTypes: ["email-list"] })).channel!;
    expect([made.key, made.status, made.revision, made.connectionState]).toEqual(["newsletter", 1, 1, GtmConnectionState.UNSPECIFIED]);
    expect((await rejection(client.createChannel({ ...org, key: "Bad Key", name: "x", mode: GtmChannelMode.MANUAL }))).code).toBe(Code.InvalidArgument);
    expect((await rejection(client.createChannel({ ...org, key: "newsletter", name: "again", mode: GtmChannelMode.MANUAL }))).code).toBe(Code.AlreadyExists);
    expect((await rejection(client.createChannel({ ...org, key: "gmail-two", name: "x", mode: GtmChannelMode.INTEGRATED }))).code).toBe(Code.InvalidArgument);
    expect((await rejection(client.createChannel({ ...org, key: "manual-gmail", name: "x", mode: GtmChannelMode.MANUAL, integrationKind: "gmail" }))).code).toBe(Code.InvalidArgument);
    const integrated = (await client.createChannel({ ...org, key: "second-inbox", name: "Second inbox", mode: GtmChannelMode.INTEGRATED, integrationKind: "gmail" })).channel!;
    expect(integrated.connectionState).toBe(GtmConnectionState.CONNECTED);
    const renamed = (await client.updateChannel({ ...org, id: made.id, expectedRevision: 1, key: "news", name: "News", channelTypes: { types: ["email-list", "digest"] } })).channel!;
    expect([renamed.key, renamed.name, renamed.channelTypes, renamed.revision]).toEqual(["news", "News", ["email-list", "digest"], 2]);
    expect((await rejection(client.updateChannel({ ...org, id: made.id, expectedRevision: 2, key: "blog" }))).code).toBe(Code.AlreadyExists);
    expect((await rejection(client.updateChannel({ ...org, id: made.id, expectedRevision: 1, name: "Stale" }))).code).toBe(Code.Aborted);
    const archived = (await client.updateChannel({ ...org, id: made.id, expectedRevision: 2, status: 3 })).channel!;
    expect(archived.status).toBe(3);
  });

  it("uses a library strategy: a proposed strategy, and optionally a first campaign planning the channels that fit", async () => {
    const client = gtmClient();
    const plain = await client.useLibraryStrategy({ ...org, libraryKey: "host-local-meetup-series" });
    expect(plain.campaign).toBeUndefined();
    expect([plain.strategy?.status, plain.strategy?.libraryKey, plain.strategy?.category, plain.strategy?.name]).toEqual([
      GtmStrategyStatus.PROPOSED, "host-local-meetup-series", GtmStrategyCategory.COMMUNITY_EVENTS, "Host a recurring local meetup",
    ]);
    // The goal is the entry's summary and its objective; the target metric its kpis.
    expect(plain.strategy?.goalMd).toMatch(/^Run a monthly or bimonthly in-person meetup[\s\S]*\n\nObjective: awareness$/);
    expect(plain.strategy?.targetMetric).toBe("attendees per event, returning attendees, sign-ups from attendees");

    const both = await client.useLibraryStrategy({ ...org, libraryKey: "host-local-meetup-series", createFirstCampaign: true, campaignName: "Cupping nights" });
    expect([both.campaign?.name, both.campaign?.status, both.campaign?.strategyId]).toEqual(["Cupping nights", GtmCampaignStatus.DRAFT, both.strategy?.id]);
    // channel_types events, community, email: matched to the org's ACTIVE channels by key or by type, in that order.
    expect(both.campaign?.plannedChannelIds).toEqual([GTM_CHANNEL_IDS.brewingForums, GTM_CHANNEL_IDS.email, GTM_CHANNEL_IDS.outreach]);
    const unnamed = await client.useLibraryStrategy({ ...org, libraryKey: "annual-prepay-discount", createFirstCampaign: true });
    expect(unnamed.campaign?.name).toBe("Annual prepay discount");
    expect(unnamed.campaign?.plannedChannelIds).toEqual([GTM_CHANNEL_IDS.email, GTM_CHANNEL_IDS.outreach]);
    expect((await client.getStrategy({ ...org, id: both.strategy!.id })).campaigns.map((c) => c.id)).toEqual([both.campaign!.id]);
    expect((await rejection(client.useLibraryStrategy({ ...org, libraryKey: "nope" }))).code).toBe(Code.NotFound);
    expect((await rejection(client.useLibraryStrategy({ ...org, libraryKey: "host-local-meetup-series", campaignName: "x" }))).code).toBe(Code.InvalidArgument);
  });

  it("cites a bank entry on a strategy: a key the bank holds, its tailor answers and a suggested workflow", async () => {
    const client = gtmClient();
    const entry = (await client.getStrategyLibraryEntry({ ...org, key: "founder-hosted-dinners" })).entry!;
    const tailorAnswers = entry.tailorQuestions.map((question) => ({ question, answer: "Sample answer." }));
    const made = (await client.createStrategy({ ...org, name: "Dinner for café owners", libraryKey: entry.key, tailorAnswers, suggestedWorkflowMd: "Draft the invitations." })).strategy!;
    expect([made.status, made.libraryKey, made.tailorAnswers.map((a) => a.question), made.suggestedWorkflowMd]).toEqual([GtmStrategyStatus.PROPOSED, entry.key, entry.tailorQuestions, "Draft the invitations."]);
    expect((await rejection(client.createStrategy({ ...org, name: "x", libraryKey: "not-in-the-bank" }))).code).toBe(Code.InvalidArgument);
    const tooMany = [...Array(21)].map(() => ({ question: "q", answer: "a" }));
    expect((await rejection(client.createStrategy({ ...org, name: "x", tailorAnswers: tooMany }))).code).toBe(Code.InvalidArgument);
    expect((await rejection(client.createStrategy({ ...org, name: "x", tailorAnswers: [{ question: "", answer: "a" }] }))).code).toBe(Code.InvalidArgument);
    expect((await rejection(client.createStrategy({ ...org, name: "x", suggestedWorkflowMd: "w".repeat(20001) }))).code).toBe(Code.InvalidArgument);

    // Update: unset leaves the citation alone, set replaces it, empty clears it.
    const renamed = (await client.updateStrategy({ ...org, id: made.id, expectedRevision: made.revision, name: "Dinner for café owners, monthly" })).strategy!;
    expect([renamed.libraryKey, renamed.tailorAnswers.length, renamed.suggestedWorkflowMd]).toEqual([entry.key, entry.tailorQuestions.length, "Draft the invitations."]);
    const cleared = (await client.updateStrategy({ ...org, id: made.id, expectedRevision: renamed.revision, libraryKey: "", tailorAnswers: { answers: [] }, suggestedWorkflowMd: "" })).strategy!;
    expect([cleared.libraryKey, cleared.tailorAnswers, cleared.suggestedWorkflowMd]).toEqual(["", [], ""]);
    expect((await rejection(client.updateStrategy({ ...org, id: made.id, expectedRevision: cleared.revision, libraryKey: "not-in-the-bank" }))).code).toBe(Code.InvalidArgument);
  });

  it("keeps the CRM outbox empty, refuses a connector, and keeps the body opt-in off until a person turns it on", async () => {
    const client = gtmClient();
    expect((await client.listCrmOutbox(org)).rows).toHaveLength(0);
    expect((await rejection(client.upsertCrmConnector({ ...org, name: "Attio" }))).code).toBe(Code.FailedPrecondition);
    const before = (await client.getGtmSettings(org)).settings!;
    expect([before.crmIncludeBodies, before.revision]).toEqual([false, 0]);
    const after = (await client.updateGtmSettings({ ...org, expectedRevision: 0, crmIncludeBodies: true })).settings!;
    expect([after.crmIncludeBodies, after.revision]).toEqual([true, 1]);
    expect((await rejection(client.updateGtmSettings({ ...org, expectedRevision: 0 }))).code).toBe(Code.Aborted);
  });

  it("answers the deprecated idea rpcs Unimplemented, as the server does", async () => {
    const client = gtmClient();
    for (const call of [
      () => client.listIdeas(org), () => client.getIdea({ ...org, id: "x" }), () => client.createIdea({ ...org, title: "x" }),
      () => client.updateIdea({ ...org, id: "x", expectedRevision: 1 }), () => client.setIdeaStatus({ ...org, id: "x", expectedRevision: 1 }),
    ]) {
      expect((await rejection(call())).code).toBe(Code.Unimplemented);
    }
  });

  it("has no bucket: an upload is Unavailable, and a READY asset downloads as an inline image", async () => {
    const client = gtmClient();
    const target = { ...org, target: { case: "itemId" as const, value: "gtm-item-show-hn" }, filename: "a.png", contentType: "image/png", sizeBytes: 10n };
    expect((await rejection(client.createAssetUpload(target))).code).toBe(Code.Unavailable);
    expect((await rejection(client.confirmAssetUpload({ ...org, assetId: "gtm-asset-hn-hero" }))).code).toBe(Code.Unavailable);
    const { assets } = await client.listAssets({ ...org, itemId: "gtm-item-show-hn" });
    expect(assets[0]).toMatchObject({ id: "gtm-asset-hn-hero", status: GtmAssetStatus.READY, filename: "grind-calculator-hero.png" });
    expect((await client.getAsset({ ...org, id: "gtm-asset-hn-hero" })).asset?.itemId).toBe("gtm-item-show-hn");
    const download = await client.getAssetDownload({ ...org, assetId: "gtm-asset-hn-hero" });
    expect(download.downloadUrl.startsWith("data:image/svg+xml")).toBe(true);
    expect(timestampMs(download.expiresAt!)).toBeGreaterThan(NOW);
    // An asset is on an item or a campaign, never both or neither.
    expect((await rejection(client.listAssets(org))).code).toBe(Code.InvalidArgument);
    expect((await rejection(client.listAssets({ ...org, itemId: "x", campaignId: "y" }))).code).toBe(Code.InvalidArgument);
    await client.deleteAsset({ ...org, assetId: "gtm-asset-hn-hero" });
    expect((await client.listAssets({ ...org, itemId: "gtm-item-show-hn" })).assets).toHaveLength(0);
    expect((await rejection(client.getAsset({ ...org, id: "gtm-asset-hn-hero" }))).code).toBe(Code.NotFound);
  });

  it("refuses a step edit or a direction save on a revision that moved, naming the current one", async () => {
    const client = gtmClient();
    const [first] = (await client.listCampaignSteps({ ...org, campaignId: WEEKLY_BOX })).steps;
    const noted = (await client.updateCampaignStep({ ...org, id: first!.id, expectedRevision: first!.revision, note: "First note." })).step!;
    expect(noted.revision).toBe(first!.revision + 1);
    const stale = await rejection(client.updateCampaignStep({ ...org, id: first!.id, expectedRevision: first!.revision, note: "From the old copy." }));
    expect(stale.code).toBe(Code.Aborted);
    expect(stale.findDetails(GtmRevisionConflictSchema)[0]).toMatchObject({ id: first!.id, expectedRevision: first!.revision, currentRevision: noted.revision });
    expect((await client.listCampaignSteps({ ...org, campaignId: WEEKLY_BOX })).steps[0]?.note).toBe("First note.");

    const { campaign } = await client.getCampaign({ ...org, id: WEEKLY_BOX });
    const saved = (await client.updateCampaign({ ...org, id: WEEKLY_BOX, expectedRevision: campaign!.revision, directionMd: "Cafés first." })).campaign!;
    const late = await rejection(client.updateCampaign({ ...org, id: WEEKLY_BOX, expectedRevision: campaign!.revision, directionMd: "Offices first." }));
    expect(late.code).toBe(Code.Aborted);
    expect(late.findDetails(GtmRevisionConflictSchema)[0]).toMatchObject({ id: WEEKLY_BOX, expectedRevision: campaign!.revision, currentRevision: saved.revision });
    expect((await client.getCampaign({ ...org, id: WEEKLY_BOX })).campaign?.directionMd).toBe("Cafés first.");
  });

  it("keeps an MCP workflow template on a machine when an edit leaves its MCP flag out", async () => {
    const client = gtmClient();
    const { template } = await client.getWorkflowTemplate({ ...org, key: "crm-sync" });
    expect([template?.needsMcp, template?.needsMachine]).toEqual([true, true]);
    const edited = (await client.upsertWorkflowTemplate({ ...org, id: template!.id, expectedRevision: template!.revision, name: "CRM sync, renamed" })).template!;
    expect([edited.name, edited.needsMcp, edited.needsMachine]).toEqual(["CRM sync, renamed", true, true]);
  });

  it("answers every GtmService rpc, and refuses every one for another org but GetGtmAccess", async () => {
    const client = gtmClient();
    const other = { orgId: "org-someone-else" };
    const calls: Record<string, () => Promise<unknown>> = {
      getGtmAttention: () => client.getGtmAttention(other),
      listStrategies: () => client.listStrategies(other), getStrategy: () => client.getStrategy({ ...other, id: "x" }), listChannels: () => client.listChannels(other),
      getChannel: () => client.getChannel({ ...other, id: "x" }), listAssets: () => client.listAssets({ ...other, itemId: "x" }), getAsset: () => client.getAsset({ ...other, id: "x" }),
      getAssetDownload: () => client.getAssetDownload({ ...other, assetId: "x" }), listStrategyLibrary: () => client.listStrategyLibrary(other),
      getStrategyLibraryEntry: () => client.getStrategyLibraryEntry({ ...other, key: "x" }), listIdeas: () => client.listIdeas(other), getIdea: () => client.getIdea({ ...other, id: "x" }),
      listCampaigns: () => client.listCampaigns(other), getCampaign: () => client.getCampaign({ ...other, id: "x" }),
      getCampaignAttribution: () => client.getCampaignAttribution({ ...other, campaignId: "x" }), listItems: () => client.listItems(other),
      getItem: () => client.getItem({ ...other, id: "x" }), getPositioning: () => client.getPositioning(other), listClaims: () => client.listClaims(other),
      listMetricSnapshots: () => client.listMetricSnapshots(other), upsertMetricSnapshot: () => client.upsertMetricSnapshot({ ...other, metricKey: "mau", periodStart: "2026-11-01", periodEnd: "2026-11-30", value: 1 }),
      renderDeck: () => client.renderDeck({ ...other, bodyMd: "# x" }),
      checkClaims: () => client.checkClaims({ ...other, text: "x" }), createStrategy: () => client.createStrategy({ ...other, name: "x" }),
      updateItem: () => client.updateItem({ ...other, id: "x", expectedRevision: 1 }), resolveItemSend: () => client.resolveItemSend({ ...other, id: "x", approvalHash: "x" }),
      useLibraryStrategy: () => client.useLibraryStrategy({ ...other, libraryKey: "host-local-meetup-series" }),
      updatePositioning: () => client.updatePositioning({ ...other, expectedRevision: 0 }),
      listPositioningRevisions: () => client.listPositioningRevisions(other),
      getFirstPartySources: () => client.getFirstPartySources(other),
      updateFirstPartySources: () => client.updateFirstPartySources({ ...other, expectedRevision: 0 }),
      restorePositioningRevision: () => client.restorePositioningRevision({ ...other, revision: 1, expectedRevision: 1 }),
      createAssetUpload: () => client.createAssetUpload({ ...other, target: { case: "itemId", value: "x" }, filename: "a", contentType: "image/png", sizeBytes: 1n }), deleteAsset: () => client.deleteAsset({ ...other, assetId: "x" }),
      getApprovalSettings: () => client.getApprovalSettings(other), setAutoRulesPaused: () => client.setAutoRulesPaused({ ...other, paused: true }),
      setAutoSendCaps: () => client.setAutoSendCaps({ ...other, hourlyCap: 1, dailyCap: 1 }),
      createAutoRule: () => client.createAutoRule({ ...other, kind: GtmAutoRuleKind.ITEM_APPROVE, settings: { name: "x", allCampaigns: true, formats: [GtmItemFormat.SHORT_POST] } }),
      updateAutoRule: () => client.updateAutoRule({ ...other, id: "x", expectedRevision: 1, settings: { name: "x", allCampaigns: true, formats: [GtmItemFormat.SHORT_POST] } }),
      deleteAutoRule: () => client.deleteAutoRule({ ...other, id: "x" }), listSuppressions: () => client.listSuppressions(other),
      addSuppression: () => client.addSuppression({ ...other, entry: "a@example.com" }), removeSuppression: () => client.removeSuppression({ ...other, entry: "a@example.com" }),
      listAutoActions: () => client.listAutoActions(other), listGmailSendAs: () => client.listGmailSendAs(other),
      listCampaignWorkflows: () => client.listCampaignWorkflows({ ...other, campaignId: "x" }),
      listGtmWorkflows: () => client.listGtmWorkflows(other),
      linkCampaignWorkflow: () => client.linkCampaignWorkflow({ ...other, campaignId: "x", workflowId: "x", purpose: GtmWorkflowPurpose.OTHER }),
      unlinkCampaignWorkflow: () => client.unlinkCampaignWorkflow({ ...other, campaignId: "x", workflowId: "x" }),
      listWorkflowTemplates: () => client.listWorkflowTemplates(other), getWorkflowTemplate: () => client.getWorkflowTemplate({ ...other, key: "drafter" }),
      upsertWorkflowTemplate: () => client.upsertWorkflowTemplate({ ...other, key: "x", name: "x", purpose: GtmWorkflowPurpose.OTHER, definition: "x" }),
      // Campaign steps and templates (N5).
      listCampaignTemplates: () => client.listCampaignTemplates(other),
      upsertCampaignTemplate: () => client.upsertCampaignTemplate({ ...other, key: "launch", name: "Launch", steps: [{ title: "Announce", kind: GtmCampaignStepKind.PUBLISH }] }),
      applyCampaignTemplate: () => client.applyCampaignTemplate({ ...other, campaignId: "gtm-cmp-weekly-box", templateKey: "outreach" }),
      listCampaignSteps: () => client.listCampaignSteps({ ...other, campaignId: "gtm-cmp-tasting-club" }),
      updateCampaignStep: () => client.updateCampaignStep({ ...other, id: "x", expectedRevision: 1, status: GtmCampaignStepStatus.DONE }),
      reorderCampaignSteps: () => client.reorderCampaignSteps({ ...other, campaignId: "gtm-cmp-tasting-club", steps: [{ id: "x", expectedRevision: 1 }] }),
      addCampaignStep: () => client.addCampaignStep({ ...other, campaignId: "gtm-cmp-tasting-club", title: "x" }),
      // Prospects (N4).
      listAccounts: () => client.listAccounts(other), upsertAccount: () => client.upsertAccount({ ...other, name: "x" }),
      listContacts: () => client.listContacts(other), upsertContact: () => client.upsertContact({ ...other, name: "x" }),
      deleteContact: () => client.deleteContact({ ...other, id: "gtm-contact-rosa" }),
      addContactsToCampaign: () => client.addContactsToCampaign({ ...other, campaignId: "gtm-cmp-tasting-club", contactIds: ["gtm-contact-rosa"] }),
      setCampaignContactStatus: () => client.setCampaignContactStatus({ ...other, campaignId: "gtm-cmp-tasting-club", contactId: "gtm-contact-rosa", expectedRevision: 1, status: GtmProspectStatus.MEETING }),
      importContactsCSV: () => client.importContactsCSV({ ...other, csv: "email\nann@example.com" }),
      // Voice and messaging (N3).
      getStyleGuides: () => client.getStyleGuides(other), updateStyleGuide: () => client.updateStyleGuide({ ...other, scope: GtmStyleScope.ORG, guideMd: "x" }),
      listAngles: () => client.listAngles(other), getAngle: () => client.getAngle({ ...other, id: "x" }), createAngle: () => client.createAngle({ ...other, key: "x", name: "x" }),
      updateAngle: () => client.updateAngle({ ...other, id: "x", expectedRevision: 1 }), getCampaignDefaultAngle: () => client.getCampaignDefaultAngle({ ...other, campaignId: "x" }),
      setCampaignDefaultAngle: () => client.setCampaignDefaultAngle({ ...other, campaignId: "x" }), getDraftingBrief: () => client.getDraftingBrief(other),
      // Outcomes (N1).
      getItemThread: () => client.getItemThread({ ...other, itemId: "x" }), dismissItemResponse: () => client.dismissItemResponse({ ...other, itemId: "x" }),
      // CRM sync (N12).
      listCrmOutbox: () => client.listCrmOutbox(other), ackCrmSync: () => client.ackCrmSync({ ...other, id: "x" }),
      retryCrmSync: () => client.retryCrmSync({ ...other, id: "x" }), listCrmConnectors: () => client.listCrmConnectors(other),
      upsertCrmConnector: () => client.upsertCrmConnector({ ...other, name: "x" }), testCrmConnector: () => client.testCrmConnector(other),
      getGtmSettings: () => client.getGtmSettings(other), updateGtmSettings: () => client.updateGtmSettings(other),
      recordItemPublication: () => client.recordItemPublication({ ...other, id: "x", channelId: GTM_CHANNEL_IDS.x, postUrl: "https://x.com/me/status/123" }),
      // Signals (gtm_signals.proto).
      listSignalMonitors: () => client.listSignalMonitors(other), upsertSignalMonitor: () => client.upsertSignalMonitor({ ...other, name: "x" }),
      deleteSignalMonitor: () => client.deleteSignalMonitor({ ...other, id: "x" }), listSignals: () => client.listSignals(other),
      getSignal: () => client.getSignal({ ...other, id: "x" }), updateSignal: () => client.updateSignal({ ...other, id: "x", expectedRevision: 1 }),
      createSignal: () => client.createSignal({ ...other, url: "https://example.com/t/1" }),
      // Share links (gtm_share.proto).
      createShareLink: () => client.createShareLink({ ...other, target: { case: "itemId", value: "x" } }),
      activateShareLink: () => client.activateShareLink({ ...other, id: "x", expectedRevision: 1 }),
      revokeShareLink: () => client.revokeShareLink({ ...other, id: "x", expectedRevision: 1 }),
      updateShareLink: () => client.updateShareLink({ ...other, id: "x", expectedRevision: 1 }),
      listShareLinks: () => client.listShareLinks({ ...other, itemId: "x" }),
      listShareViews: () => client.listShareViews({ ...other, linkId: "x" }),
      // The org switch.
      getGtmOrgEnablement: () => client.getGtmOrgEnablement(other), setGtmOrgEnabled: () => client.setGtmOrgEnabled({ ...other, enabled: true }),
      markItemEmailSent: () => client.markItemEmailSent({ ...other, id: "x", expectedRevision: 1 }),
      // Events (gtm_events.proto).
      updateGtmEventPreferences: () => client.updateGtmEventPreferences({ ...other, preferences: {} }),
      listEvents: () => client.listEvents(other), getEvent: () => client.getEvent({ ...other, id: "x" }),
      upsertEvent: () => client.upsertEvent({ ...other, name: "x", startsOn: "2026-03-05" }),
      setEventStatus: () => client.setEventStatus({ ...other, id: "x", expectedRevision: 1, status: GtmEventStatus.CONSIDERING }),
      deleteEvent: () => client.deleteEvent({ ...other, id: "x" }),
      addEventContacts: () => client.addEventContacts({ ...other, eventId: "x", contacts: [{ contactId: "x" }] }),
      removeEventContact: () => client.removeEventContact({ ...other, eventId: "x", contactId: "x" }),
      listEventSources: () => client.listEventSources(other),
      upsertEventSource: () => client.upsertEventSource({ ...other, kind: GtmEventSourceKind.ICAL, url: "https://x.example/a.ics" }),
      deleteEventSource: () => client.deleteEventSource({ ...other, id: "x" }),
      // Hosted blog.
      getGtmBlog: () => client.getGtmBlog(other), saveGtmBlog: () => client.saveGtmBlog({ ...other, title: "x", channelId: "x" }),
      publishItemToBlog: () => client.publishItemToBlog({ ...other, id: "x" }), unpublishItemFromBlog: () => client.unpublishItemFromBlog({ ...other, id: "x" }),
      resetWorkAttempt: () => client.resetWorkAttempt({ ...other, workflowKey: "teardown-outreach", subjectKind: GtmWorkSubjectKind.CONTACT, subjectId: "x" }),
    };
    for (const [name, call] of Object.entries(calls)) expect((await rejection(call())).code, name).toBe(Code.NotFound);
    // r4 dropped the five import, prune and audit rpcs; N5 added seven
    // campaign steps and templates rpcs, N3 nine voice rpcs, N6 six linked-workflow rpcs,
    // wave 5 the positioning's revisions and restore, and the first-party sources;
    // approvals added ten, send-as aliases one, threads two, N4 the eight
    // prospects rpcs (gtm_prospects.proto), and N12 the eight CRM sync and
    // settings rpcs (gtm_crm.proto), compose added RecordItemPublication,
    // share links six (gtm_share.proto), events eleven
    // (gtm_events.proto and UpdateGtmEventPreferences), the
    // signal inbox seven (gtm_signals.proto), the org switch its read and its write,
    // the hosted blog four (gtm_blog.proto), the mail app MarkItemEmailSent,
    // recorded metrics their list and upsert (gtm_metrics.proto),
    // RenderDeck renders a DECK item's preview (gtm_deck.proto),
    // link tagging GetCampaignAttribution, and the work ledger ResetWorkAttempt;
    // ads (gtm_ads.proto) add six, the nav's counts (gtm_attention.proto) one,
    // and every GTM workflow ListGtmWorkflows.
    expect(GtmService.methods.length).toBe(137);
  });

  it("serves the schedule of each of the shop user's GTM workflows, as the list shows it", async () => {
    const transport = createFixtureTransport({ pack: shopAppPack({ now: NOW }), now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE });
    const { workflows } = await createClient(GtmService, transport).listGtmWorkflows(org);
    const schedules = workflows.flatMap((w) => w.triggers.filter((t) => t.triggerId).map((t) => ({ slug: w.workflowSlug, t })));
    expect(schedules.length).toBeGreaterThan(0);
    for (const { slug, t } of schedules) {
      const { trigger } = await createClient(TriggerService, transport).getTrigger({ id: t.triggerId });
      expect(trigger).toMatchObject({ workflow: slug, enabled: t.enabled, source: { case: "schedule", value: { cron: t.schedule!.cron, timezone: t.schedule!.timezone } } });
      expect(trigger!.workflowTrigger).toBeTruthy();
    }
  });

  it("serves a signal inbox: best score first, a paste stored once, and a person's decisions", async () => {
    const client = gtmClient();
    const list = await client.listSignals(org);
    expect(list.signals.map((s) => s.source)).toEqual([GtmSignalSource.HN, GtmSignalSource.LOBSTERS, GtmSignalSource.MANUAL]);
    expect(list.signals[0]!.draftKind).toBe(GtmSignalDraftKind.TALKING_POINTS);
    expect(list.signals[2]!.score).toBeUndefined();
    expect(list.newCount).toBe(3n);
    const [monitor] = (await client.listSignalMonitors(org)).monitors;
    expect([monitor!.status, Object.keys(monitor!.queries)]).toEqual([GtmSignalMonitorStatus.ACTIVE, ["hn"]]);
    expect((await rejection(client.upsertSignalMonitor({ ...org, name: "x", queries: { lobsters: { queries: ["go"] } } }))).code).toBe(Code.InvalidArgument);

    const paste = { ...org, url: "https://www.reddit.com/r/Coffee/comments/abc/", title: "Light roast subscriptions?" };
    const made = await client.createSignal(paste);
    expect([made.created, made.signal!.source, made.signal!.status]).toEqual([true, GtmSignalSource.MANUAL, GtmSignalStatus.NEW]);
    expect((await client.createSignal(paste)).created).toBe(false);

    const hn = list.signals[0]!;
    expect((await rejection(client.updateSignal({ ...org, id: hn.id, expectedRevision: hn.revision, status: GtmSignalStatus.REPLIED }))).code).toBe(Code.InvalidArgument);
    const replied = (await client.updateSignal({ ...org, id: hn.id, expectedRevision: hn.revision, status: GtmSignalStatus.REPLIED, repliedUrl: "https://news.ycombinator.com/item?id=41230100" })).signal!;
    expect([replied.status, replied.revision]).toEqual([GtmSignalStatus.REPLIED, hn.revision + 1]);
    expect((await rejection(client.updateSignal({ ...org, id: hn.id, expectedRevision: hn.revision, status: GtmSignalStatus.NEW }))).code).toBe(Code.Aborted);
    expect((await client.listSignals({ ...org, statuses: [GtmSignalStatus.NEW] })).newCount).toBe(3n);
  });

  it("records a compose publication in memory, validates its URL and refuses a second publication", async () => {
    const client = gtmClient();
    const { item: draft } = await client.createItem({ ...org, title: "Sample post", bodyMd: "Hello", format: GtmItemFormat.SHORT_POST, channelId: GTM_CHANNEL_IDS.x });
    const { item: review } = await client.updateItem({ ...org, id: draft!.id, expectedRevision: draft!.revision, status: GtmItemStatus.REVIEW });
    const { item: approved } = await client.updateItem({ ...org, id: draft!.id, expectedRevision: review!.revision, status: GtmItemStatus.APPROVED });
    const req = { ...org, id: draft!.id, channelId: GTM_CHANNEL_IDS.x, expectedRevision: approved!.revision, postUrl: "https://x.com/shop/status/123" };
    expect((await rejection(client.recordItemPublication({ ...req, postUrl: "https://example.com/post" }))).code).toBe(Code.InvalidArgument);
    expect((await rejection(client.recordItemPublication({ ...req, expectedRevision: 99 }))).code).toBe(Code.Aborted);
    const { item, publication } = await client.recordItemPublication(req);
    expect(item!.status).toBe(GtmItemStatus.PUBLISHED);
    expect(item!.publishedUrl).toBe(req.postUrl);
    expect(item!.revision).toBe(approved!.revision + 1);
    expect(publication).toMatchObject({ itemId: item!.id, channelId: req.channelId, postUrl: req.postUrl, integrationKind: "x", itemRevision: approved!.revision });
    expect((await client.getItem({ ...org, id: item!.id })).item).toEqual(item);
    expect((await rejection(client.recordItemPublication({ ...req, expectedRevision: item!.revision }))).code).toBe(Code.FailedPrecondition);
  });

  it("shows a sent email's stored thread, never reads Gmail, lets only its sender refresh, and dismisses its reply state", async () => {
    const client = gtmClient();
    const { items } = await client.listItems(org);
    // The launch email: the send, an auto-reply and a real reply, so it needs a response.
    const launch = items.find((i) => i.id === "gtm-item-launch-email")!;
    expect(launch.status).toBe(GtmItemStatus.SENT);
    expect(launch.needsResponse).toBe(true);
    const thread = await client.getItemThread({ ...org, itemId: launch.id, refresh: true });
    expect(thread.refreshed).toBe(false);
    expect(thread.canRefresh).toBe(true);
    expect(thread.refreshNote).not.toBe("");
    expect(thread.messages.map((m) => [m.direction, m.autoReply])).toEqual([[GtmEmailDirection.OUTBOUND, false], [GtmEmailDirection.INBOUND, true], [GtmEmailDirection.INBOUND, false]]);
    expect(thread.messages[0]!.subject).toBe(launch.emailSubject);
    // GTM does not mail-merge: what went out has no {placeholder} left in it.
    expect(launch.bodyMd).not.toMatch(/\{\w+\}/);
    expect(thread.messages[0]!.bodyText).toBe(launch.bodyMd);
    expect(timestampMs(launch.lastInboundAt!)).toBe(timestampMs(thread.messages[2]!.sentAt!));
    // A teammate's send: the shop user reads the stored copy only.
    const theirs = items.find((i) => i.id === "gtm-item-office-intro-northside")!;
    expect(theirs.needsResponse).toBe(true);
    const stored = await client.getItemThread({ ...org, itemId: theirs.id, refresh: true });
    expect(stored.canRefresh).toBe(false);
    expect(stored.refreshNote).toMatch(/only the person who sent/i);
    // Answered with a no and already dismissed.
    const dismissed = items.find((i) => i.id === "gtm-item-office-intro-harbor")!;
    expect(dismissed.needsResponse).toBe(false);
    expect(dismissed.responseDismissedBy).not.toBe("");
    const { state } = await client.dismissItemResponse({ ...org, itemId: launch.id });
    expect(state?.needsResponse).toBe(false);
    expect(state?.responseDismissedBy).not.toBe("");
    expect((await client.getItem({ ...org, id: launch.id })).item?.needsResponse).toBe(false);
    const draft = items.find((i) => i.status !== GtmItemStatus.SENT)!;
    expect((await rejection(client.dismissItemResponse({ ...org, itemId: draft.id }))).code).toBe(Code.FailedPrecondition);
    expect((await client.getItemThread({ ...org, itemId: draft.id })).messages).toHaveLength(0);
  });

  it("stores every sent email as it went out: no SENT item, and no outbound message, holds a {placeholder}", async () => {
    const client = gtmClient();
    const sent = (await client.listItems({ ...org, status: GtmItemStatus.SENT })).items;
    expect(sent.length).toBeGreaterThan(0);
    for (const i of sent) {
      expect(i.bodyMd, i.id).not.toMatch(/\{\w+\}/);
      const { messages } = await client.getItemThread({ ...org, itemId: i.id });
      for (const m of messages.filter((m) => m.direction === GtmEmailDirection.OUTBOUND)) expect(m.bodyText, `${i.id}/${m.id}`).not.toMatch(/\{\w+\}/);
    }
  });

  it("lists the preview mailbox's send-as addresses and keeps a gmail channel's alias", async () => {
    const client = gtmClient();
    const { addresses } = await client.listGmailSendAs(org);
    expect(addresses.map((a) => [a.email, a.sendable])).toEqual([
      ["founder@grindhouse.example", true],
      ["hello@grindhouse.example", true],
      ["press@grindhouse.example", false],
    ]);
    const made = (await client.createChannel({ ...org, key: "news", name: "News", mode: GtmChannelMode.INTEGRATED, integrationKind: "gmail", fromAddress: "Hello@Grindhouse.example" })).channel!;
    expect(made.fromAddress).toBe("hello@grindhouse.example");
    const cleared = (await client.updateChannel({ ...org, id: made.id, expectedRevision: made.revision, fromAddress: "" })).channel!;
    expect(cleared.fromAddress).toBe("");
    expect((await rejection(client.createChannel({ ...org, key: "blogx", name: "Blog", mode: GtmChannelMode.MANUAL, fromAddress: "a@b.example" }))).code).toBe(Code.InvalidArgument);
  });

  it("keeps approvals in memory: the kill switch, rules by revision and the suppression list; no rule ever acts", async () => {
    const client = gtmClient();
    // The sample: a rule on, and a send rule the system paused, saying why.
    const sample = await client.getApprovalSettings(org);
    expect(sample.paused).toBe(false);
    expect(sample.rules.map((r) => [r.name, r.enabled, r.pausedReason !== ""])).toEqual([
      ["Weekly Box short posts", true, false],
      ["Subscriber follow-ups", false, true],
    ]);
    expect(sample.rules[1]?.pausedItemId).toBe("gtm-item-grind-guide-email");
    expect((await client.setAutoRulesPaused({ ...org, paused: true })).paused).toBe(true);
    expect((await client.getApprovalSettings(org)).paused).toBe(true);

    const settings = {
      name: "Launch list", enabled: true, allCampaigns: true, formats: [GtmItemFormat.EMAIL], allowedDomains: ["example.com"],
      connectionId: "conn-1", senderAddress: "me@example.com", sendFromReview: true,
    };
    const made = (await client.createAutoRule({ ...org, kind: GtmAutoRuleKind.EMAIL_SEND, settings })).rule!;
    expect(made).toMatchObject({ kind: GtmAutoRuleKind.EMAIL_SEND, hourlyCap: 0, dailyCap: 0, sendFromReview: true, revision: 1 });
    expect(await client.getApprovalSettings(org)).toMatchObject({ hourlyCap: 5, dailyCap: 20 });
    expect(await client.setAutoSendCaps({ ...org, hourlyCap: 2, dailyCap: 10 })).toMatchObject({ hourlyCap: 2, dailyCap: 10 });
    expect((await rejection(client.setAutoSendCaps({ ...org, hourlyCap: 11, dailyCap: 10 }))).code).toBe(Code.InvalidArgument);
    expect((await rejection(client.createAutoRule({ ...org, kind: GtmAutoRuleKind.EMAIL_SEND, settings: { ...settings, formats: [GtmItemFormat.LONG_POST] } }))).code).toBe(Code.InvalidArgument);
    const edited = (await client.updateAutoRule({ ...org, id: made.id, expectedRevision: 1, settings: { ...settings, sendFromReview: false } })).rule!;
    expect([edited.revision, edited.sendFromReview]).toEqual([2, false]);
    expect((await rejection(client.updateAutoRule({ ...org, id: made.id, expectedRevision: 1, settings }))).code).toBe(Code.Aborted);
    await client.deleteAutoRule({ ...org, id: made.id });
    expect((await client.getApprovalSettings(org)).rules).toHaveLength(sample.rules.length);

    await client.addSuppression({ ...org, entry: "Ann@Example.com" });
    // The list starts with the sample prospect's address (the prospects below).
    expect((await client.listSuppressions(org)).suppressions.map((s) => s.entry)).toEqual(["ann@example.com", "ines@oldmill.example"]);
    await client.removeSuppression({ ...org, entry: "ann@example.com" });
    expect((await rejection(client.removeSuppression({ ...org, entry: "ann@example.com" }))).code).toBe(Code.NotFound);
    expect((await client.listAutoActions(org)).actions).toHaveLength(0);
  });

  it("answers campaign steps and templates: seeds, apply, the derived counters, edits and reorder, and the direction stamp", async () => {
    const client = gtmClient();
    const { templates } = await client.listCampaignTemplates(org);
    expect(templates.map((t) => t.key)).toEqual(["blog-post", "outreach"]);
    const outreach = templates.find((t) => t.key === "outreach")!;
    expect([outreach.steps.length, outreach.source, outreach.defaultFormats]).toEqual([11, GtmCampaignTemplateSource.SEED, ["GTM_ITEM_FORMAT_COLD_OUTREACH"]]);

    // The tasting club is mid-way through outreach; counters come from its items.
    const sample = (await client.listCampaignSteps({ ...org, campaignId: "gtm-cmp-tasting-club" })).steps;
    expect(sample.map((st) => st.position)).toEqual([...Array(11).keys()].map((i) => i + 1));
    expect(sample.filter((st) => st.status === GtmCampaignStepStatus.DONE)).toHaveLength(3);
    expect(sample.find((st) => st.kind === GtmCampaignStepKind.DRAFT)?.progress?.unit).toBe("drafted");
    // FIND and RESEARCH count the campaign's sample prospects: three found, one researched.
    expect(sample.find((st) => st.kind === GtmCampaignStepKind.RESEARCH)?.progress).toMatchObject({ done: 1, total: 3, unit: "researched" });
    expect(sample.find((st) => st.kind === GtmCampaignStepKind.FIND)?.progress).toMatchObject({ done: 3, total: 0, unit: "found" });

    // A campaign made from a template starts with its steps and default formats, and its direction is stamped.
    const strategyId = (await client.listStrategies(org)).strategies[0]!.id;
    const made = (await client.createCampaign({ ...org, name: "Post", strategyId, templateKey: "blog-post", directionMd: "Lead with the tasting notes." })).campaign!;
    expect(made.plannedFormats).toEqual([GtmItemFormat.LONG_POST, GtmItemFormat.SHORT_POST]);
    expect([made.directionUpdatedByKind, made.directionUpdatedAt !== undefined]).toEqual([GtmActorKind.PERSON, true]);
    const steps = (await client.listCampaignSteps({ ...org, campaignId: made.id })).steps;
    expect(steps.map((st) => st.title)).toEqual(templates.find((t) => t.key === "blog-post")!.steps.map((st) => st.title));
    expect((await rejection(client.applyCampaignTemplate({ ...org, campaignId: made.id, templateKey: "outreach" }))).code).toBe(Code.FailedPrecondition);
    expect((await rejection(client.createCampaign({ ...org, name: "x", strategyId, templateKey: "no-such" }))).code).toBe(Code.NotFound);

    // DONE carries who and when; a stale revision is Aborted.
    const first = steps[0]!;
    const done = (await client.updateCampaignStep({ ...org, id: first.id, expectedRevision: first.revision, status: GtmCampaignStepStatus.DONE, note: "Outlined." })).step!;
    expect([done.status, done.note, done.doneBy !== "", done.doneAt !== undefined, done.revision]).toEqual([GtmCampaignStepStatus.DONE, "Outlined.", true, true, first.revision + 1]);
    expect((await rejection(client.updateCampaignStep({ ...org, id: first.id, expectedRevision: first.revision, status: GtmCampaignStepStatus.DOING }))).code).toBe(Code.Aborted);

    // Add goes last; reorder takes every step, once.
    const added = (await client.addCampaignStep({ ...org, campaignId: made.id, title: "Retro" })).step!;
    expect([added.position, added.kind, added.status]).toEqual([steps.length + 1, GtmCampaignStepKind.CUSTOM, GtmCampaignStepStatus.TODO]);
    const now = (await client.listCampaignSteps({ ...org, campaignId: made.id })).steps;
    const reversed = [...now].reverse().map((st) => ({ id: st.id, expectedRevision: st.revision }));
    expect((await rejection(client.reorderCampaignSteps({ ...org, campaignId: made.id, steps: reversed.slice(1) }))).code).toBe(Code.InvalidArgument);
    const reordered = (await client.reorderCampaignSteps({ ...org, campaignId: made.id, steps: reversed })).steps;
    expect(reordered[0]!.title).toBe("Retro");

    // A person's own template, then a stale upsert of it.
    const tpl = await client.upsertCampaignTemplate({ ...org, key: "launch", name: "Launch", steps: [{ title: "Announce", kind: GtmCampaignStepKind.PUBLISH }], defaultFormats: ["GTM_ITEM_FORMAT_SHORT_POST"] });
    expect([tpl.created, tpl.template?.source, tpl.template?.revision]).toEqual([true, GtmCampaignTemplateSource.PERSON, 1]);
    expect((await rejection(client.upsertCampaignTemplate({ ...org, key: "launch", name: "Launch", steps: [{ title: "Announce", kind: GtmCampaignStepKind.PUBLISH }] }))).code).toBe(Code.Aborted);
    expect((await client.listCampaignTemplates(org)).templates).toHaveLength(3);
  });

  it("answers prospects: the sample accounts and contacts, the computed suppression, the campaign statuses, drafting to a contact and the CSV import", async () => {
    const client = gtmClient();
    const campaignId = "gtm-cmp-tasting-club";
    const { accounts } = await client.listAccounts(org);
    expect(accounts.map((a) => a.domain).sort()).toEqual([
      "bluebell.example", "copperline.example", "cornerbakery.example", "harbordeli.example", "lanternbooks.example", "northside.example", "oldmill.example",
    ]);
    expect(accounts.every((a) => !a.suppressed)).toBe(true);

    // The campaign's contacts, each with its status there; one is on the suppression list.
    const { contacts } = await client.listContacts({ ...org, campaignId });
    expect(contacts).toHaveLength(3);
    expect(contacts.filter((c) => c.suppressed).map((c) => c.email)).toEqual(["ines@oldmill.example"]);
    expect(contacts.find((c) => c.id === "gtm-contact-rosa")?.campaign?.status).toBe(GtmProspectStatus.RESEARCHED);
    expect((await client.listContacts({ ...org, campaignId, status: GtmProspectStatus.NEW })).contacts).toHaveLength(2);
    // The launch has a prospect at every status, each moved by its last item where one moved it; one is suppressed.
    const launch = (await client.listContacts({ ...org, campaignId: "gtm-cmp-weekly-box" })).contacts;
    expect(new Set(launch.map((c) => c.campaign?.status))).toEqual(new Set(Object.values(GtmProspectStatus).filter((v) => typeof v === "number" && v !== 0)));
    expect(launch.find((c) => c.id === "gtm-contact-sam")?.campaign?.lastItemId).toBe("gtm-item-outreach");
    expect(launch.filter((c) => c.suppressed).map((c) => c.id)).toEqual(["gtm-contact-ines"]);
    expect((await rejection(client.listContacts({ ...org, status: GtmProspectStatus.NEW }))).code).toBe(Code.InvalidArgument);

    // A domain and an address are the org's once.
    expect((await rejection(client.upsertAccount({ ...org, name: "Copy", domain: "harbordeli.example" }))).code).toBe(Code.AlreadyExists);
    expect((await rejection(client.upsertContact({ ...org, name: "Copy", email: "Theo@HarborDeli.example" }))).code).toBe(Code.AlreadyExists);
    const made = await client.upsertContact({ ...org, name: "Pia Brandt", email: "Pia@Cornerbakery.example", accountId: "gtm-acct-corner-bakery" });
    expect([made.created, made.contact?.email, made.contact?.accountName]).toEqual([true, "pia@cornerbakery.example", "Corner Bakery Co."]);

    // An email for a contact goes to their address and moves them to DRAFTED; a suppressed one is refused.
    const drafted = (await client.createItem({ ...org, format: GtmItemFormat.COLD_OUTREACH, title: "Hello Theo", campaignId, contactId: "gtm-contact-theo" })).item!;
    expect([drafted.emailTo, drafted.contactId]).toEqual([["theo@harbordeli.example"], "gtm-contact-theo"]);
    const theo = (await client.listContacts({ ...org, campaignId, q: "theo" })).contacts[0]!;
    expect(theo.campaign?.status).toBe(GtmProspectStatus.DRAFTED);
    expect((await rejection(client.createItem({ ...org, format: GtmItemFormat.EMAIL, title: "Hello Ines", campaignId, contactId: "gtm-contact-ines" }))).code).toBe(Code.FailedPrecondition);

    // A person sets any status; a stale revision is Aborted.
    const met = await client.setCampaignContactStatus({ ...org, campaignId, contactId: "gtm-contact-theo", expectedRevision: theo.campaign!.revision, status: GtmProspectStatus.MEETING });
    expect(met.campaignContact?.status).toBe(GtmProspectStatus.MEETING);
    expect((await rejection(client.setCampaignContactStatus({ ...org, campaignId, contactId: "gtm-contact-theo", expectedRevision: theo.campaign!.revision, status: GtmProspectStatus.SENT }))).code).toBe(Code.Aborted);

    // Adding is idempotent; deleting removes the contact's campaign rows and can suppress the address.
    const added = await client.addContactsToCampaign({ ...org, campaignId, contactIds: [made.contact!.id, "gtm-contact-rosa"] });
    expect([added.added.map((a) => a.contactId), added.alreadyInCampaign]).toEqual([[made.contact!.id], 1]);
    expect((await client.deleteContact({ ...org, id: made.contact!.id, suppress: true })).suppressedEntry).toBe("pia@cornerbakery.example");
    expect((await client.listContacts({ ...org, campaignId })).contacts).toHaveLength(3);
    expect((await client.listSuppressions(org)).suppressions.map((s) => s.entry)).toContain("pia@cornerbakery.example");

    // The import: per-row outcomes, a re-run unchanged, a malformed file refused whole.
    const csv = "email,name,company,domain\nzoe@newroast.example,Zoe Park,New Roast,newroast.example\nnot-an-address,Bad Row,,\nrosa@cornerbakery.example,Rosa Lindqvist,,";
    const first = await client.importContactsCSV({ ...org, csv, campaignId });
    expect(first.rows.map((r) => r.outcome)).toEqual([GtmProspectOutcome.CREATED, GtmProspectOutcome.FAILED, GtmProspectOutcome.UNCHANGED]);
    expect([first.created, first.failed, first.unchanged, first.rows[1]!.line]).toEqual([1, 1, 1, 3]);
    const again = await client.importContactsCSV({ ...org, csv, campaignId });
    expect(again.rows.map((r) => r.outcome)).toEqual([GtmProspectOutcome.UNCHANGED, GtmProspectOutcome.FAILED, GtmProspectOutcome.UNCHANGED]);
    expect((await rejection(client.importContactsCSV({ ...org, csv: "email,phone\na@b.example,1" }))).code).toBe(Code.InvalidArgument);
    expect((await rejection(client.importContactsCSV({ ...org, csv: "email,name\na@b.example" }))).code).toBe(Code.InvalidArgument);
  });

  it("caps GetCampaign's items at 200 and says when it cut them", async () => {
    const client = gtmClient();
    const campaignId = "gtm-cmp-tasting-club";
    const before = await client.getCampaign({ ...org, id: campaignId });
    expect(before.truncated).toBe(false);
    // Coverage counts every item, whatever the cap.
    for (let i = before.items.length; i < 201; i++) await client.createItem({ ...org, format: GtmItemFormat.SHORT_POST, channelId: GTM_CHANNEL_IDS.x, title: `Post ${i}`, campaignId });
    const both = await client.getCampaign({ ...org, id: campaignId });
    expect([both.ideas.length, both.items.length, both.truncated]).toEqual([0, 200, true]);
    expect(both.coverage.reduce((n, r) => n + r.total, 0)).toBe(201);
    // Exactly 200 is not a cut.
    const fresh = gtmClient();
    for (let i = before.items.length; i < 200; i++) await fresh.createItem({ ...org, format: GtmItemFormat.SHORT_POST, title: `Post ${i}`, campaignId });
    const exact = await fresh.getCampaign({ ...org, id: campaignId });
    expect([exact.items.length, exact.truncated]).toEqual([200, false]);
  });

  it("lets the listed GTM writes through a read-only transport, and still refuses any other write", async () => {
    const transport = createFixtureTransport({ pack: shopAppPack({ now: NOW }), now: demoNow, readOnly: true, readOnlyMessage: SHOP_READ_ONLY_MESSAGE });
    expect((await createClient(GtmService, transport).createStrategy({ ...org, name: "ok" })).strategy?.name).toBe("ok");
    await expect(createClient(ChatService, transport).deleteChat({ chatId: "shop-chat-cart-totals" })).rejects.toThrow(SHOP_READ_ONLY_MESSAGE);
  });
});

describe("CheckClaims", () => {
  it("flags a price with no matching claim, and passes one matching a verified claim", async () => {
    const client = gtmClient();
    const res = await client.checkClaims({ ...org, text: "The Sipper plan costs $19 per month, billed monthly. Our Estate tier is $49 per month." });
    const price = (m: string) => res.findings.find((f) => f.mention === m)!;
    expect(price("$19")).toMatchObject({ kind: GtmClaimFindingKind.MATCHED_VERIFIED, blocking: false, claimId: "gtm-claim-sipper-price", mentionKind: "price" });
    expect(price("$49")).toMatchObject({ kind: GtmClaimFindingKind.UNMATCHED_RISKY, blocking: true, claimId: "" });
    expect(price("$49").context).toBe("Our Estate tier is $49 per month.");
    expect(res.blocking).toBe(true);
  });

  it("blocks on a retired claim and on an overdue recheck, and reports why", async () => {
    const client = gtmClient();
    const old = (await client.checkClaims({ ...org, text: "The Sipper plan costs $15 per month." })).findings;
    expect(old).toHaveLength(1);
    expect(old[0]).toMatchObject({ kind: GtmClaimFindingKind.MATCHED_UNVERIFIED, reason: "retired", blocking: true });
    const slow = (await client.checkClaims({ ...org, text: "Orders arrive within 4 days." })).findings;
    expect(slow.find((f) => f.mention.includes("4 days"))).toMatchObject({ kind: GtmClaimFindingKind.MATCHED_UNVERIFIED, reason: "recheck overdue", blocking: true });
  });

  it("passes a text with no risky mention, and is deterministic", async () => {
    const client = gtmClient();
    const clean = await client.checkClaims({ ...org, text: "Hello from the team." });
    expect([clean.findings.length, clean.blocking]).toEqual([0, false]);
    const text = "Shipping on every Weekly Box is free. The Sipper plan costs $19 per month. We are 100% reliable.";
    const a = await client.checkClaims({ ...org, text });
    const b = await client.checkClaims({ ...org, text });
    expect(a.findings.map((f) => [f.mentionKind, f.mention, f.kind])).toEqual(b.findings.map((f) => [f.mentionKind, f.mention, f.kind]));
    expect(a.findings.find((f) => f.mention === "100%")?.kind).toBe(GtmClaimFindingKind.UNMATCHED_RISKY);
    expect(a.findings.find((f) => f.mentionKind === "free")?.kind).toBe(GtmClaimFindingKind.MATCHED_VERIFIED);
  });

  it("flags the sample items' own drafts as the UI would show them", async () => {
    const client = gtmClient();
    const items = (await client.listItems(org)).items;
    const pricing = items.find((i) => i.id === "gtm-item-pricing-explained")!;
    const res = await client.checkClaims({ ...org, text: `${pricing.title}\n\n${pricing.bodyMd}` });
    expect(res.blocking).toBe(true);
    expect(res.findings.some((f) => f.kind === GtmClaimFindingKind.MATCHED_UNVERIFIED && f.reason === "retired")).toBe(true);
    expect(res.findings.some((f) => f.kind === GtmClaimFindingKind.MATCHED_VERIFIED)).toBe(true);
  });
});

describe("voice and messaging", () => {
  it("keeps guides broadest first, angles by key, and briefs a draft from them", async () => {
    const client = gtmClient();
    const guides = (await client.getStyleGuides(org)).guides;
    expect(guides.map((g) => g.scope)).toEqual([GtmStyleScope.ORG, GtmStyleScope.FORMAT]);
    const blog = guides[1]!;
    expect((await rejection(client.updateStyleGuide({ ...org, scope: blog.scope, scopeRef: blog.scopeRef, guideMd: "x" }))).code).toBe(Code.Aborted);
    const edited = await client.updateStyleGuide({ ...org, scope: blog.scope, scopeRef: blog.scopeRef, expectedRevision: blog.revision, guideMd: "Short." });
    expect([edited.created, edited.guide?.revision]).toEqual([false, 2]);
    await client.updateStyleGuide({ ...org, scope: GtmStyleScope.CHANNEL, scopeRef: GTM_CHANNEL_IDS.x, guideMd: "Punchy." });

    const draft = (await client.createAngle({ ...org, key: "a-gift", name: "A gift", keyPoints: ["Wrapped"] })).angle!;
    expect(draft.status).toBe(GtmAngleStatus.DRAFT);
    expect((await rejection(client.createAngle({ ...org, key: "a-gift", name: "Again" }))).code).toBe(Code.AlreadyExists);
    expect((await rejection(client.createAngle({ ...org, key: "b", name: "B", claimIds: ["no-such-claim"] }))).code).toBe(Code.NotFound);
    expect((await client.listAngles(org)).angles.map((a) => a.key)).toEqual(["a-gift", "roast-date", "small-batch"]);

    // A DRAFT campaign (being set up) drafts under a DRAFT angle.
    await client.setCampaignDefaultAngle({ ...org, campaignId: "gtm-cmp-tasting-club", angleId: draft.id });
    expect((await client.getDraftingBrief({ ...org, campaignId: "gtm-cmp-tasting-club" })).brief?.angle?.id).toBe(draft.id);

    const campaignId = "gtm-cmp-weekly-box";
    const set = await client.setCampaignDefaultAngle({ ...org, campaignId, angleId: draft.id });
    expect(set.revision).toBe(1);
    expect((await rejection(client.setCampaignDefaultAngle({ ...org, campaignId, angleId: draft.id }))).code).toBe(Code.Aborted);
    expect((await client.getCampaignDefaultAngle({ ...org, campaignId })).revision).toBe(1);

    const brief = (await client.getDraftingBrief({ ...org, campaignId, channelId: GTM_CHANNEL_IDS.x, format: "GTM_ITEM_FORMAT_LONG_POST" })).brief!;
    expect(brief.guides.map((g) => g.scope)).toEqual([GtmStyleScope.ORG, GtmStyleScope.CHANNEL, GtmStyleScope.FORMAT]);
    expect(brief.note).toContain("data");
    // The sample campaign is live: a DRAFT angle is left out, with the reason.
    expect([brief.angle, brief.angleNote]).toEqual([undefined, expect.stringContaining("not active")]);
    await client.updateAngle({ ...org, id: draft.id, expectedRevision: draft.revision, status: GtmAngleStatus.ACTIVE });
    const live = (await client.getDraftingBrief({ ...org, campaignId })).brief!;
    expect([live.angle?.id, live.angleFrom]).toEqual([draft.id, "campaign"]);
    const cleared = await client.setCampaignDefaultAngle({ ...org, campaignId, expectedRevision: set.revision });
    expect(cleared.revision).toBe(2);
    expect((await client.getCampaignDefaultAngle({ ...org, campaignId })).angle).toBeUndefined();
    expect((await client.getDraftingBrief({ ...org, campaignId })).brief?.angle).toBeUndefined();
    const recreated = await client.setCampaignDefaultAngle({ ...org, campaignId, angleId: draft.id, expectedRevision: cleared.revision });
    expect(recreated.revision).toBe(3);
    expect((await rejection(client.setCampaignDefaultAngle({ ...org, campaignId, angleId: draft.id, expectedRevision: set.revision }))).code).toBe(Code.Aborted);
    expect((await rejection(client.setCampaignDefaultAngle({ ...org, campaignId, expectedRevision: set.revision }))).code).toBe(Code.Aborted);
  });
});
