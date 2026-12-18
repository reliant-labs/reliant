// Copyright (c) 2026 Reliant Labs

/**
 * The GTM pack's ads (handlers/reliant/gtmAds.ts): one ad in each state, a
 * press that names the hash it was shown moves the ad on, and a stale hash is
 * Aborted.
 */
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import { GtmAdPressKind, GtmAdStatus } from "@/gen/reliant/v1/gtm_ads_pb";

import { gtmAdHandlers } from "../handlers/reliant/gtmAds";

const ORG = "org";
const handlers = () => gtmAdHandlers({ org: (o) => { if (o !== ORG) throw new ConnectError("org not found", Code.NotFound); }, nowTs: () => timestampFromMs(1_800_000_000_000) });

describe("the GTM pack's ads", () => {
  it("has an ad in each state, with the press each waits for", () => {
    const { ads, caps } = handlers().listAds({ orgId: ORG });
    expect(new Set(ads.map((a) => a.status))).toEqual(new Set([GtmAdStatus.DRAFT, GtmAdStatus.CREATING, GtmAdStatus.PAUSED, GtmAdStatus.UPDATING, GtmAdStatus.ACTIVE, GtmAdStatus.ENDED, GtmAdStatus.FAILED]));
    expect(ads.find((a) => a.status === GtmAdStatus.DRAFT)?.nextPress?.kind).toBe(GtmAdPressKind.CREATE_PAUSED);
    expect(ads.find((a) => a.status === GtmAdStatus.PAUSED)?.nextPress?.needsAdmin).toBe(true);
    expect(ads.find((a) => a.status === GtmAdStatus.CREATING)?.nextPress).toBeUndefined();
    expect(caps?.currency).toBe("USD");
  });

  it("moves an ad on a press with the hash shown, and refuses a stale one", () => {
    const h = handlers();
    const draft = h.listAds({ orgId: ORG }).ads.find((a) => a.status === GtmAdStatus.DRAFT)!;
    const { ad } = h.createAdPaused({ orgId: ORG, id: draft.id, expectedHash: draft.nextPress!.hash });
    expect(ad.status).toBe(GtmAdStatus.PAUSED);
    expect(ad.nextPress?.kind).toBe(GtmAdPressKind.ACTIVATE);
    expect(() => h.activateAd({ orgId: ORG, id: draft.id, expectedHash: draft.nextPress!.hash })).toThrow(expect.objectContaining({ code: Code.Aborted }));
    expect(h.activateAd({ orgId: ORG, id: ad.id, expectedHash: ad.nextPress!.hash }).ad.status).toBe(GtmAdStatus.ACTIVE);
  });

  it("blocks Activate while the caps are 0, and sets them", () => {
    const h = handlers();
    h.setAdCaps({ orgId: ORG, currency: "USD", maxDailyMinor: 0n, maxLifetimeMinor: 0n });
    const paused = h.listAds({ orgId: ORG }).ads.find((a) => a.status === GtmAdStatus.PAUSED)!;
    expect(paused.nextPress?.blockedReason).not.toBe("");
    expect(h.setAdCaps({ orgId: ORG, currency: "JPY", maxDailyMinor: 3000n, maxLifetimeMinor: 50000n }).caps.currency).toBe("JPY");
  });
});
