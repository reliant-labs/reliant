// Copyright (c) 2026 Reliant Labs

/**
 * GtmService's ads (gtm_ads.proto), answered in the page: one ad in each
 * state on the Weekly Box campaign, the org's ad caps, and the presses. A
 * press checks the hash it names (a stale one is Aborted, as on the server),
 * then moves the ad on (Create paused to PAUSED, Activate to ACTIVE, Pause to
 * PAUSED) with a new hash. Nothing reaches a platform. Activate is refused
 * while the caps are unset, as the server refuses it.
 */

import { create } from "@bufbuild/protobuf";
import type { Timestamp } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";

import {
  GtmAdCallSchema,
  GtmAdCapsSchema,
  GtmAdPlatform,
  GtmAdPressKind,
  GtmAdPressSchema,
  GtmAdSchema,
  GtmAdSpendSchema,
  GtmAdStatus,
  type GtmAd,
  type GtmAdCaps,
} from "@/gen/reliant/v1/gtm_ads_pb";

import { GTM_CAMPAIGN_IDS, GTM_SAMPLE_PERSON } from "../../data/gtm";

const json = (v: unknown) => JSON.stringify(v, null, 2);

const createCall = (customer: string, name: string, daily: number) =>
  create(GtmAdCallSchema, {
    action: "cogny/google_ads_create_campaign@1",
    tool: "cogny__google_ads_create_campaign",
    argumentsJson: json({ customer_id: customer, name, status: "PAUSED", daily_budget_micros: daily * 10_000, advertising_channel_type: "SEARCH" }),
  });

const statusCall = (customer: string, campaignId: string, status: "ENABLED" | "PAUSED") =>
  create(GtmAdCallSchema, {
    action: "cogny/google_ads_update_campaign_status@1",
    tool: "cogny__google_ads_update_campaign_status",
    argumentsJson: json({ customer_id: customer, campaign_id: campaignId, status }),
  });

/** The press an ad in this state waits for, with a hash that changes with the ad's revision. */
function pressOf(ad: GtmAd, capsSet: boolean) {
  const hash = `sha256:${ad.id}:${ad.revision}`;
  switch (ad.status) {
    case GtmAdStatus.DRAFT:
      return create(GtmAdPressSchema, {
        kind: GtmAdPressKind.CREATE_PAUSED, calls: [ad.create!], hash,
        blockedReason: capsSet ? "" : "The org's ad caps are not set: an owner or admin sets them in GTM settings.",
      });
    case GtmAdStatus.PAUSED:
      return create(GtmAdPressSchema, {
        kind: GtmAdPressKind.ACTIVATE, calls: [statusCall(ad.accountId, ad.platformCampaignId, "ENABLED")], hash, needsAdmin: true,
        note: "Also approves one pause of this campaign when its spend reaches the lifetime cap.",
        blockedReason: capsSet ? "" : "The org's ad caps are not set: an owner or admin sets them in GTM settings.",
      });
    case GtmAdStatus.ACTIVE:
      return create(GtmAdPressSchema, { kind: GtmAdPressKind.PAUSE, calls: [statusCall(ad.accountId, ad.platformCampaignId, "PAUSED")], hash });
    case GtmAdStatus.FAILED:
      return ad.platformCampaignId
        ? create(GtmAdPressSchema, { kind: GtmAdPressKind.PAUSE, calls: [statusCall(ad.accountId, ad.platformCampaignId, "PAUSED")], hash })
        : undefined;
    default:
      return undefined;
  }
}

/** The sample ads, newest first: one in each state. */
export function sampleAds(orgId: string, at: (minutesAgo: number) => Timestamp): GtmAd[] {
  const customer = "123-456-7890";
  const base = (id: string, minutesAgo: number, status: GtmAdStatus, extra: Omit<Partial<GtmAd>, "$typeName" | "$unknown"> = {}) =>
    create(GtmAdSchema, {
      id, itemId: `gtm-item-${id}`, campaignId: GTM_CAMPAIGN_IDS.weeklyBox, platform: GtmAdPlatform.GOOGLE_ADS, accountId: customer,
      connectionId: "conn-cogny", create: createCall(customer, `Weekly Box: ${id}`, 2000), currency: "USD",
      dailyCapMinor: 2000n, lifetimeCapMinor: 30000n, startsOn: "2026-11-20", endsOn: "2026-12-20",
      finalUrl: "https://beans.example.com/weekly-box?utm_source=google&utm_medium=cpc&utm_campaign=weekly-box",
      status, revision: 1, createdBy: GTM_SAMPLE_PERSON, createdAt: at(minutesAgo), updatedAt: at(minutesAgo), ...extra,
    });
  void orgId;
  return [
    base("ad-draft", 10, GtmAdStatus.DRAFT, { finalUrl: "https://beans.example.com/weekly-box?utm_source=google&utm_content=ad-draft" }),
    base("ad-creating", 20, GtmAdStatus.CREATING),
    base("ad-paused", 30, GtmAdStatus.PAUSED, { platformCampaignId: "2100001" }),
    base("ad-updating", 40, GtmAdStatus.UPDATING, { platformCampaignId: "2100002" }),
    base("ad-active", 50, GtmAdStatus.ACTIVE, {
      platformCampaignId: "2100003", autoPauseArmed: true, activatedBy: GTM_SAMPLE_PERSON, activatedAt: at(45),
      spend: create(GtmAdSpendSchema, { spendMinor: 8_420n, impressions: 12_400n, clicks: 310n, firstDay: "2026-11-20", lastDay: "2026-11-24", fetchedAt: at(5) }),
    }),
    base("ad-ended", 60, GtmAdStatus.ENDED, {
      platformCampaignId: "2100004",
      spend: create(GtmAdSpendSchema, { spendMinor: 30_000n, impressions: 41_000n, clicks: 980n, firstDay: "2026-10-01", lastDay: "2026-10-31", fetchedAt: at(60) }),
    }),
    base("ad-failed", 70, GtmAdStatus.FAILED, { platformCampaignId: "2100005", lastError: "Google Ads refused the status change: the account's billing is not set up." }),
  ];
}

/** The ad rpcs of gtmHandlers: `org` is its org gate, `nowTs` its clock. */
export function gtmAdHandlers({ org, nowTs, person = GTM_SAMPLE_PERSON }: { org: (orgId: string) => unknown; nowTs: () => Timestamp; person?: string }) {
  let ads: GtmAd[] | null = null;
  let caps: GtmAdCaps | undefined = create(GtmAdCapsSchema, { currency: "USD", maxDailyMinor: 5000n, maxLifetimeMinor: 100000n, updatedBy: person });
  const capsSet = () => !!caps && (caps.maxDailyMinor > 0n || caps.maxLifetimeMinor > 0n);
  const now = nowTs;
  const all = () =>
    (ads ??= sampleAds("", (m) => ({ ...now(), seconds: now().seconds - BigInt(m * 60) }) as Timestamp).map((a) => withPress(a)));
  const withPress = (a: GtmAd) => create(GtmAdSchema, { ...a, nextPress: pressOf(a, capsSet()) });
  const ad = (orgId: string, id: string) => {
    org(orgId);
    const found = all().find((a) => a.id === id);
    if (!found) throw new ConnectError("ad not found", Code.NotFound);
    return found;
  };
  const press = (orgId: string, id: string, hash: string, kind: GtmAdPressKind, to: GtmAdStatus, extra: Omit<Partial<GtmAd>, "$typeName" | "$unknown"> = {}) => {
    const current = ad(orgId, id);
    if (!current.nextPress || current.nextPress.hash !== hash) throw new ConnectError(`ad ${id} changed since it was read`, Code.Aborted);
    if (current.nextPress.kind !== kind) throw new ConnectError("this ad does not wait for that press", Code.FailedPrecondition);
    if (current.nextPress.blockedReason && kind !== GtmAdPressKind.PAUSE) throw new ConnectError(current.nextPress.blockedReason, Code.FailedPrecondition);
    const next = withPress(create(GtmAdSchema, { ...current, ...extra, status: to, revision: current.revision + 1, lastError: "", updatedAt: nowTs() }));
    ads = all().map((a) => (a.id === id ? next : a));
    return { ad: next };
  };
  return {
    listAds: (req: { orgId: string; campaignId?: string; itemId?: string }) => {
      org(req.orgId);
      const rows = all().filter((a) => (!req.campaignId || a.campaignId === req.campaignId) && (!req.itemId || a.itemId === req.itemId));
      return { ads: rows, caps };
    },
    saveAdDraft: (req: { orgId: string; itemId: string }) => {
      org(req.orgId);
      throw new ConnectError("the preview has no Cogny connection to draft an ad on", Code.FailedPrecondition);
    },
    createAdPaused: (req: { orgId: string; id: string; expectedHash: string }) =>
      press(req.orgId, req.id, req.expectedHash, GtmAdPressKind.CREATE_PAUSED, GtmAdStatus.PAUSED, { platformCampaignId: `2199${req.id.length}${req.expectedHash.length}` }),
    activateAd: (req: { orgId: string; id: string; expectedHash: string }) =>
      press(req.orgId, req.id, req.expectedHash, GtmAdPressKind.ACTIVATE, GtmAdStatus.ACTIVE, { activatedBy: person, activatedAt: nowTs(), autoPauseArmed: true }),
    pauseAd: (req: { orgId: string; id: string; expectedHash: string }) =>
      press(req.orgId, req.id, req.expectedHash, GtmAdPressKind.PAUSE, GtmAdStatus.PAUSED, { autoPauseArmed: false }),
    setAdCaps: (req: { orgId: string; currency: string; maxDailyMinor: bigint; maxLifetimeMinor: bigint }) => {
      org(req.orgId);
      if (!/^[A-Z]{3}$/.test(req.currency)) throw new ConnectError("currency: must be an ISO 4217 code", Code.InvalidArgument);
      if (req.maxDailyMinor < 0n || req.maxLifetimeMinor < 0n) throw new ConnectError("caps may not be negative", Code.InvalidArgument);
      caps = create(GtmAdCapsSchema, { currency: req.currency, maxDailyMinor: req.maxDailyMinor, maxLifetimeMinor: req.maxLifetimeMinor, updatedBy: person, updatedAt: nowTs() });
      ads = all().map(withPress);
      return { caps };
    },
  };
}
